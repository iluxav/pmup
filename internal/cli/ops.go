package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"syscall"
	"time"

	"github.com/iluxav/pmup/internal/portcheck"
	"github.com/iluxav/pmup/internal/spec"
	"github.com/iluxav/pmup/internal/state"
)

// stopWait bounds how long we wait for a supervisor to die after SIGTERM.
// The supervisor enforces its own grace-then-SIGKILL; this is a backstop.
func stopWait() time.Duration {
	if v := os.Getenv("PMUP_GRACE_MS"); v != "" {
		if ms, err := strconv.Atoi(v); err == nil {
			return time.Duration(ms)*time.Millisecond + 3*time.Second
		}
	}
	return 8 * time.Second
}

// spawnDetached re-executes our own binary with a hidden verb, setsid'd so
// it survives the CLI and leads its own process group for teardown.
// Re-exec, never fork: only the calling thread survives fork() under the Go
// runtime (AGENTS.md).
func spawnDetached(logPath string, verb string, args ...string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return err
	}
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()

	cmd := exec.Command(self, append([]string{verb}, args...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Stdin = nil
	cmd.Stdout, cmd.Stderr = logf, logf
	return cmd.Start() // deliberately no Wait: the CLI exits immediately
}

// ensure brings an app to its spec'd scale: spawns missing instances and
// the router, drains extras. It pre-flights every port before spawning
// anything — half-started is the worst outcome (AGENTS.md).
func ensure(sp *spec.Spec) error {
	if err := sp.ValidatePortRange(); err != nil {
		return err
	}
	if err := checkPortOwnership(sp); err != nil {
		return err
	}
	live, err := state.LiveInstances(sp.Name)
	if err != nil {
		return err
	}
	alive := map[int]bool{}
	for _, in := range live {
		alive[in.Index] = true
	}
	routerUp, _ := state.RouterAlive(sp.Name)

	var missing []int
	for i := 0; i < sp.Scale; i++ {
		if !alive[i] {
			missing = append(missing, i)
		}
	}
	var extra []int
	for _, in := range live {
		if in.Index >= sp.Scale {
			extra = append(extra, in.Index)
		}
	}

	// Pre-flight the whole range, then start.
	var ports []int
	if sp.Port > 0 && !routerUp {
		ports = append(ports, sp.RouterPort())
	}
	for _, i := range missing {
		if p := sp.InstancePort(i); p > 0 {
			ports = append(ports, p)
		}
	}
	if err := preflight(sp, ports); err != nil {
		return err
	}

	// Router first, so the base port answers as soon as an instance is up.
	// It runs even at scale 1: "localhost:3000 is always the app" is worth
	// more than the loopback hop (AGENTS.md).
	if sp.Port > 0 && !routerUp {
		// A dead router's stale lock meta would otherwise linger.
		os.Remove(state.RouterLockPath(sp.Name))
		if err := spawnDetached(state.RouterLogPath(sp.Name), "__router", sp.Name); err != nil {
			return err
		}
	}
	for _, i := range missing {
		os.Remove(state.InstanceLockPath(sp.Name, i)) // clear stale "failed" marker
		if err := spawnDetached(sp.LogPath(i), "__supervise", sp.Name, strconv.Itoa(i)); err != nil {
			return err
		}
	}
	if len(extra) > 0 && routerUp {
		// Give the router one poll cycle to drop the drained instances
		// from its pool before they are signalled (AGENTS.md).
		time.Sleep(1500 * time.Millisecond)
	}
	if err := drain(sp.Name, extra); err != nil {
		return err
	}
	return verifyUp(sp, missing)
}

// checkPortOwnership rejects a port range that overlaps another registered
// app's range — even a stopped one. Two apps on one base port can never run
// together, so fail loudly at registration instead of 503ing confusingly at
// runtime when the second one starts.
func checkPortOwnership(sp *spec.Spec) error {
	if sp.Port == 0 {
		return nil
	}
	specs, err := spec.List()
	if err != nil {
		return err
	}
	lo, hi := sp.RouterPort(), sp.InstancePort(sp.Scale-1)
	for _, other := range specs {
		if other.Name == sp.Name || other.Port == 0 {
			continue
		}
		olo, ohi := other.RouterPort(), other.InstancePort(other.Scale-1)
		if lo <= ohi && olo <= hi {
			return fmt.Errorf("ports %d-%d are assigned to app %q (%d-%d) — pick another --port, or pmup rm %s",
				lo, hi, other.Name, olo, ohi, other.Name)
		}
	}
	return nil
}

// preflight wraps portcheck's named-holder error with what the app needed
// and whether pmup itself holds the port.
func preflight(sp *spec.Spec, ports []int) error {
	err := portcheck.CheckRange(ports)
	if err == nil {
		return nil
	}
	msg := err.Error()
	var c *portcheck.Conflict
	if errors.As(err, &c) {
		if owner := pmupOwner(c.Holder.PID); owner != "" {
			msg += fmt.Sprintf("\n  that port belongs to pmup app %q — pmup down %s frees it", owner, owner)
		}
	}
	lo, hi := sp.InstancePort(0), sp.InstancePort(sp.Scale-1)
	return fmt.Errorf("%s\n  %s needs %d-%d; nothing started", msg, sp.Name, min(sp.RouterPort(), lo), hi)
}

// pmupOwner checks whether a port-holding pid is one of our own routers or
// supervised children, so the error can suggest the fixing command. The
// lock metadata stores the supervisor's PID, but the port is held by its
// child — they share a process group with the supervisor as leader, so
// compare against the holder's pgid too.
func pmupOwner(pid int) string {
	if pid <= 1 {
		return ""
	}
	pgid, err := syscall.Getpgid(pid)
	if err != nil {
		pgid = -1
	}
	specs, err := spec.List()
	if err != nil {
		return ""
	}
	for _, s := range specs {
		if rAlive, m := state.RouterAlive(s.Name); rAlive && m.PID == pid {
			return s.Name
		}
		live, _ := state.LiveInstances(s.Name)
		for _, in := range live {
			if in.Meta.PID == pid || in.Meta.PID == pgid {
				return s.Name
			}
		}
	}
	return ""
}

// verifyUp waits for freshly spawned supervisors to take their locks, so
// "pmup up" failing to start something fails loudly instead of silently.
func verifyUp(sp *spec.Spec, started []int) error {
	deadline := time.Now().Add(3 * time.Second)
	if sp.Port > 0 {
		for {
			if alive, _ := state.RouterAlive(sp.Name); alive {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("router for %s did not bind port %d — see %s", sp.Name, sp.Port, state.RouterLogPath(sp.Name))
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	for _, i := range started {
		for {
			alive, meta, _ := state.Probe(state.InstanceLockPath(sp.Name, i))
			if alive && meta.Status != "failed" {
				break
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("%s instance %d did not start — see pmup log %s.%d", sp.Name, i, sp.Name, i)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	return nil
}

// drain stops the given instances, highest index first, and waits for each
// lock to be released. Scale down drains, never kills (AGENTS.md): the
// supervisor turns our SIGTERM into TERM → grace → SIGKILL for its child.
func drain(name string, indices []int) error {
	sort.Sort(sort.Reverse(sort.IntSlice(indices)))
	for _, i := range indices {
		path := state.InstanceLockPath(name, i)
		alive, meta, _ := state.Probe(path)
		if !alive {
			os.Remove(path)
			continue
		}
		if err := killGroup(meta.PID); err != nil {
			return fmt.Errorf("stopping %s instance %d (pid %d): %w", name, i, meta.PID, err)
		}
		if !waitDead(path) {
			// Backstop: the supervisor should have done this itself.
			syscall.Kill(-meta.PID, syscall.SIGKILL)
			if !waitDead(path) {
				return fmt.Errorf("%s instance %d (pid %d) refuses to die", name, i, meta.PID)
			}
		}
		os.Remove(path)
	}
	return nil
}

// killGroup TERMs a supervisor's whole process group. kill(pid) would reap
// a shell wrapper and leave the real server holding the port — the exact
// frustration this tool exists to remove (AGENTS.md).
//
// The PID comes from lock metadata that was live one Probe ago; a
// microscopic Probe→Kill window where the supervisor dies and the pgid is
// recycled remains. Unavoidable without pidfd; flock still guarantees we
// never *consider* a dead supervisor alive.
func killGroup(pid int) error {
	if pid <= 1 {
		return fmt.Errorf("refusing to signal pid %d", pid)
	}
	if err := syscall.Kill(-pid, syscall.SIGTERM); err != nil && err != syscall.ESRCH {
		return err
	}
	return nil
}

func waitDead(lockPath string) bool {
	deadline := time.Now().Add(stopWait())
	for time.Now().Before(deadline) {
		alive, _, _ := state.Probe(lockPath)
		if !alive {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// stopApp downs every instance and the router of one app.
func stopApp(name string) error {
	live, err := state.LiveInstances(name)
	if err != nil {
		return err
	}
	var indices []int
	for _, in := range live {
		indices = append(indices, in.Index)
	}
	if err := drain(name, indices); err != nil {
		return err
	}
	if alive, meta := state.RouterAlive(name); alive {
		if err := killGroup(meta.PID); err != nil {
			return err
		}
		if !waitDead(state.RouterLockPath(name)) {
			syscall.Kill(-meta.PID, syscall.SIGKILL)
		}
	}
	os.Remove(state.RouterLockPath(name))
	return nil
}

// resolveApps returns the named app, or every app when name is empty —
// omitting [name] on up/down/re acts on all (AGENTS.md).
func resolveApps(name string) ([]*spec.Spec, error) {
	if name != "" {
		s, err := spec.Load(name)
		if err != nil {
			return nil, err
		}
		return []*spec.Spec{s}, nil
	}
	specs, err := spec.List()
	if err != nil {
		return nil, err
	}
	if len(specs) == 0 {
		return nil, fmt.Errorf("no apps yet — pmup up <name> [--port N] -- <cmd...>")
	}
	return specs, nil
}
