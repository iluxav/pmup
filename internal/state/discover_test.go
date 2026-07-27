package state

import (
	"testing"
)

func TestLiveInstancesFindsOnlyHeldLocks(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())

	// Instances 0 and 2 alive, 1 dead (released lock), other app ignored.
	l0, err := Acquire(InstanceLockPath("api", 0))
	if err != nil {
		t.Fatal(err)
	}
	defer l0.Release()
	l0.WriteMeta(Meta{PID: 100, Port: 3001})

	l1, _ := Acquire(InstanceLockPath("api", 1))
	l1.WriteMeta(Meta{PID: 101, Port: 3002})
	l1.Release()

	l2, err := Acquire(InstanceLockPath("api", 2))
	if err != nil {
		t.Fatal(err)
	}
	defer l2.Release()
	l2.WriteMeta(Meta{PID: 102, Port: 3003})

	lo, _ := Acquire(InstanceLockPath("other", 0))
	defer lo.Release()

	got, err := LiveInstances("api")
	if err != nil {
		t.Fatalf("LiveInstances failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d instances, want 2: %+v", len(got), got)
	}
	if got[0].Index != 0 || got[0].Meta.Port != 3001 {
		t.Errorf("first = %+v, want index 0 port 3001", got[0])
	}
	if got[1].Index != 2 || got[1].Meta.Port != 3003 {
		t.Errorf("second = %+v, want index 2 port 3003", got[1])
	}
}
