package portcheck

import (
	"net"
	"os"
	"strings"
	"testing"
)

// grab binds an ephemeral loopback port and returns it, still held.
func grab(t *testing.T) (int, net.Listener) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return ln.Addr().(*net.TCPAddr).Port, ln
}

func TestProbeFreePort(t *testing.T) {
	port, ln := grab(t)
	ln.Close() // released: now free
	h, err := Probe(port)
	if err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	if h != nil {
		t.Fatalf("Probe(%d) = %+v, want nil (free)", port, h)
	}
}

func TestProbeBusyPortIdentifiesHolder(t *testing.T) {
	port, ln := grab(t)
	defer ln.Close()
	h, err := Probe(port)
	if err != nil {
		t.Fatalf("Probe failed: %v", err)
	}
	if h == nil {
		t.Fatalf("Probe(%d) = nil, want holder (we hold it)", port)
	}
	if h.PID != os.Getpid() {
		t.Errorf("holder PID = %d, want %d", h.PID, os.Getpid())
	}
	if h.Name == "" {
		t.Error("holder Name is empty, want process name")
	}
}

func TestCheckRangeNamesFirstConflict(t *testing.T) {
	port, ln := grab(t)
	defer ln.Close()
	err := CheckRange([]int{port})
	if err == nil {
		t.Fatal("CheckRange on busy port: got nil, want error")
	}
	msg := err.Error()
	// AGENTS.md: "port 3002 in use by pid 4471 (postgres)" — must name
	// port, pid, and process.
	for _, want := range []string{"in use", "pid"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q missing %q", msg, want)
		}
	}
}

func TestCheckRangeAllFree(t *testing.T) {
	port, ln := grab(t)
	ln.Close()
	if err := CheckRange([]int{port}); err != nil {
		t.Fatalf("CheckRange on free port: got %v, want nil", err)
	}
}
