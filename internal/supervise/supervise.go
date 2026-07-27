// Package supervise is the body of the hidden `pmup __supervise` process:
// one supervisor per instance, no central daemon (AGENTS.md).
//
// The supervisor stays dumb on purpose: it waits, restarts, and dies. No
// parsing, no network, no plugins — code that does nothing rarely crashes.
package supervise

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/iluxav/pmup/internal/spec"
	"github.com/iluxav/pmup/internal/state"
)

const (
	// Crash-loop breaker: more than breakerStarts starts inside
	// breakerWindow means give up, mark failed, stop. Without this one
	// bad build pins a core until the user notices the fan (AGENTS.md).
	breakerStarts = 5
	breakerWindow = 10 * time.Second

	maxLogSize = 10 << 20 // truncate past ~10MB; no rotation library for v1
)

// envMs reads a millisecond duration override, for tests and tuning.
func envMs(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if ms, err := strconv.Atoi(v); err == nil {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return def
}

// Run supervises instance index of the named app until told to stop or the
// crash breaker trips.
func Run(name string, index int) error {
	sp, err := spec.Load(name)
	if err != nil {
		return err
	}

	// The flock is held for our entire life; the kernel releases it on
	// death. Liveness == "can the lock be acquired" — never a stored PID
	// (AGENTS.md invariant).
	lock, err := state.Acquire(state.InstanceLockPath(name, index))
	if err == state.ErrHeld {
		return fmt.Errorf("%s instance %d is already running", name, index)
	}
	if err != nil {
		return err
	}
	defer lock.Release()

	// Write metadata immediately: `pmup down` signals whatever PID the
	// lock file names, and until the first write that would be PID 0 —
	// a start-crashing app would otherwise be unstoppable.
	sport := sp.InstancePort(index)
	lock.WriteMeta(state.Meta{PID: os.Getpid(), Port: sport, StartedAt: time.Now()})

	logPath := sp.LogPath(index)
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return err
	}
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()

	port := sport
	restartDelay := envMs("PMUP_RESTART_DELAY_MS", time.Second)
	grace := envMs("PMUP_GRACE_MS", 5*time.Second)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(sigCh)

	var starts []time.Time
	for {
		// Breaker check before every (re)start.
		cutoff := time.Now().Add(-breakerWindow)
		recent := starts[:0:0]
		for _, s := range starts {
			if s.After(cutoff) {
				recent = append(recent, s)
			}
		}
		starts = recent
		if len(starts) >= breakerStarts {
			msg := fmt.Sprintf("%d starts in %s — giving up", len(starts), breakerWindow)
			fmt.Fprintf(logf, "[pmup] %s\n", msg)
			lock.WriteMeta(state.Meta{PID: os.Getpid(), Port: port, StartedAt: time.Now(), Status: "failed"})
			return fmt.Errorf("crash loop: %s instance %d: %s", name, index, msg)
		}

		truncateIfHuge(logf)

		args, err := spec.ExpandArgs(sp.Cmd, port, index)
		if err != nil {
			return err
		}
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = sp.Dir
		cmd.Env = childEnv(sp, port, index)
		cmd.Stdin = nil
		cmd.Stdout, cmd.Stderr = logf, logf
		// No Setpgid: the child shares our process group, so the group
		// SIGTERM sent by `pmup down` reaches it and every grandchild
		// behind a shell wrapper (AGENTS.md).

		starts = append(starts, time.Now())
		if err := cmd.Start(); err != nil {
			fmt.Fprintf(logf, "[pmup] start failed: %v\n", err)
			time.Sleep(restartDelay)
			continue
		}
		lock.WriteMeta(state.Meta{PID: os.Getpid(), Port: port, StartedAt: time.Now()})

		waitCh := make(chan error, 1)
		go func() { waitCh <- cmd.Wait() }()

		// The 10MB cap must also hold for a long-lived chatty child,
		// not just between restarts.
		logCheck := time.NewTicker(30 * time.Second)

		var werr error
	running:
		for {
			select {
			case werr = <-waitCh:
				logCheck.Stop()
				break running
			case <-logCheck.C:
				truncateIfHuge(logf)
			case <-sigCh:
				logCheck.Stop()
				shutdown(cmd, waitCh, grace, logf)
				return nil
			}
		}
		fmt.Fprintf(logf, "[pmup] exited: %v — restarting in %s\n", werr, restartDelay)
		time.Sleep(restartDelay)
	}
}

// shutdown handles SIGTERM: the child (and, via `pmup down`'s group signal,
// every grandchild) has been told to stop; give the whole group the grace
// period, then sweep it with SIGKILL. The sweep kills us too — the flock
// dies with us, which is the design (AGENTS.md).
func shutdown(cmd *exec.Cmd, waitCh chan error, grace time.Duration, logf *os.File) {
	deadline := time.Now().Add(grace)
	// Forwarding is idempotent if `pmup down` already TERM'd the group.
	cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-waitCh:
		// Direct child is gone, but a grandchild behind a fast-exiting
		// shell wrapper still deserves the rest of its grace.
		for time.Now().Before(deadline) && groupHasOthers() {
			time.Sleep(100 * time.Millisecond)
		}
	case <-time.After(time.Until(deadline)):
		fmt.Fprintf(logf, "[pmup] child ignored SIGTERM for %s — SIGKILL\n", grace)
	}
	if syscall.Getpgrp() == os.Getpid() {
		syscall.Kill(-os.Getpid(), syscall.SIGKILL)
	}
	cmd.Process.Kill() // fallback when not a group leader (tests)
}

// groupHasOthers reports whether our process group holds anyone besides us.
func groupHasOthers() bool {
	out, err := exec.Command("pgrep", "-g", strconv.Itoa(os.Getpid())).Output()
	if err != nil {
		return false // pgrep missing or empty group: nothing to wait for
	}
	self := strconv.Itoa(os.Getpid())
	for _, line := range strings.Fields(string(out)) {
		if line != self {
			return true
		}
	}
	return false
}

// childEnv is the add-time snapshot plus the instance identity vars. The
// identity is not cosmetic: at N>1 apps need `if PMUP_INSTANCE == 0` guards
// for crons and migrations, and cannot write them if we do not say
// (AGENTS.md).
func childEnv(sp *spec.Spec, port, index int) []string {
	env := append([]string(nil), sp.Env...)
	if port > 0 {
		env = append(env, "PORT="+strconv.Itoa(port))
	}
	return append(env,
		"PMUP_INSTANCE="+strconv.Itoa(index),
		"PMUP_INSTANCES="+strconv.Itoa(sp.Scale),
		"PMUP_APP="+sp.Name,
	)
}

func truncateIfHuge(f *os.File) {
	if st, err := f.Stat(); err == nil && st.Size() > maxLogSize {
		f.Truncate(0)
		f.Seek(0, 0)
	}
}
