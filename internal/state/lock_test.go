package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func lockPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "test.lock")
}

func TestAcquireGivesExclusion(t *testing.T) {
	p := lockPath(t)
	l, err := Acquire(p)
	if err != nil {
		t.Fatalf("first Acquire failed: %v", err)
	}
	defer l.Release()

	// flock is per open-file-description, so a second open of the same
	// path conflicts even within one process.
	if _, err := Acquire(p); err != ErrHeld {
		t.Fatalf("second Acquire: got err %v, want ErrHeld", err)
	}
}

func TestReleaseFreesLock(t *testing.T) {
	p := lockPath(t)
	l, err := Acquire(p)
	if err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}
	if err := l.Release(); err != nil {
		t.Fatalf("Release failed: %v", err)
	}
	l2, err := Acquire(p)
	if err != nil {
		t.Fatalf("Acquire after Release failed: %v", err)
	}
	l2.Release()
}

func TestProbeReportsAliveWithMeta(t *testing.T) {
	p := lockPath(t)
	l, err := Acquire(p)
	if err != nil {
		t.Fatalf("Acquire failed: %v", err)
	}
	defer l.Release()
	meta := Meta{PID: os.Getpid(), Port: 3001, StartedAt: time.Now().Truncate(time.Second)}
	if err := l.WriteMeta(meta); err != nil {
		t.Fatalf("WriteMeta failed: %v", err)
	}

	alive, got, err := Probe(p)
	if err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	if !alive {
		t.Fatal("Probe: got dead, want alive (lock is held)")
	}
	if got.PID != meta.PID || got.Port != meta.Port {
		t.Errorf("Probe meta = %+v, want %+v", got, meta)
	}
}

func TestProbeReportsDeadWhenUnlocked(t *testing.T) {
	p := lockPath(t)
	// A lock file with metadata but no holder: the stored PID must not be
	// trusted — liveness is "can I acquire the lock?".
	l, _ := Acquire(p)
	l.WriteMeta(Meta{PID: 999999, Port: 3001})
	l.Release()

	alive, _, err := Probe(p)
	if err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	if alive {
		t.Fatal("Probe: got alive, want dead (nobody holds the lock)")
	}
}

func TestProbeMissingFileIsDead(t *testing.T) {
	alive, _, err := Probe(filepath.Join(t.TempDir(), "nope.lock"))
	if err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	if alive {
		t.Fatal("Probe of missing file: got alive, want dead")
	}
}
