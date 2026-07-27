package supervise

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/iluxav/pmup/internal/spec"
	"github.com/iluxav/pmup/internal/state"
)

func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("PMUP_RESTART_DELAY_MS", "10")
}

func addApp(t *testing.T, name string, argv []string, port, scale int) {
	t.Helper()
	s, err := spec.New(name, argv, t.TempDir(), nil, port, scale, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
}

func TestCrashLoopTripsBreaker(t *testing.T) {
	isolate(t)
	addApp(t, "crasher", []string{"sh", "-c", "echo started; exit 1"}, 0, 1)

	done := make(chan error, 1)
	go func() { done <- Run("crasher", 0) }()

	var err error
	select {
	case err = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("supervisor did not give up on a crash-looping app")
	}
	if err == nil {
		t.Fatal("Run returned nil, want crash-loop error")
	}

	// The breaker allows 5 starts inside the window, then stops.
	b, rerr := os.ReadFile(state.LogPath("crasher", 0))
	if rerr != nil {
		t.Fatal(rerr)
	}
	if n := strings.Count(string(b), "started"); n != 5 {
		t.Errorf("child started %d times, want exactly 5", n)
	}

	// The lock file records the failure for pmup ls.
	m, rerr := state.ReadMeta(state.InstanceLockPath("crasher", 0))
	if rerr != nil {
		t.Fatal(rerr)
	}
	if m.Status != "failed" {
		t.Errorf("lock meta status = %q, want \"failed\"", m.Status)
	}
}

func TestChildGetsIdentityEnv(t *testing.T) {
	isolate(t)
	addApp(t, "envy", []string{"sh", "-c", `echo "got PORT=$PORT I=$PMUP_INSTANCE N=$PMUP_INSTANCES APP=$PMUP_APP"; exit 1`}, 4000, 3)

	done := make(chan error, 1)
	go func() { done <- Run("envy", 1) }()
	select {
	case <-done: // breaker trips after 5 fast exits; we only need the log
	case <-time.After(10 * time.Second):
		t.Fatal("supervisor did not return")
	}

	b, err := os.ReadFile(state.LogPath("envy", 1))
	if err != nil {
		t.Fatal(err)
	}
	// Instance 1 of a base-4000 app listens on 4002 (router owns 4000).
	want := "got PORT=4002 I=1 N=3 APP=envy"
	if !strings.Contains(string(b), want) {
		t.Errorf("log missing %q; log:\n%s", want, b)
	}
}

func TestSecondSuperviseIsRejectedByFlock(t *testing.T) {
	isolate(t)
	addApp(t, "dup", []string{"sh", "-c", "sleep 60"}, 0, 1)

	lock, err := state.Acquire(state.InstanceLockPath("dup", 0))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()

	if err := Run("dup", 0); err == nil {
		t.Fatal("Run with held lock returned nil, want already-running error")
	}
}
