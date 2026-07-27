package integration

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// lsJSON is the shape of `pmup ls --json` the tests care about.
type lsJSON []struct {
	Name      string `json:"name"`
	Router    bool   `json:"router"`
	Instances []struct {
		Index  int    `json:"index"`
		PID    int    `json:"pid"`
		Status string `json:"status"`
	} `json:"instances"`
}

func (e *env) lsJSON() lsJSON {
	e.t.Helper()
	out := e.must("ls", "--json")
	var v lsJSON
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		e.t.Fatalf("bad ls --json output: %v\n%s", err, out)
	}
	return v
}

func running(v lsJSON, name string) int {
	for _, a := range v {
		if a.Name != name {
			continue
		}
		n := 0
		for _, in := range a.Instances {
			if in.Status == "running" {
				n++
			}
		}
		return n
	}
	return -1
}

func whoami(e *env, port int) (string, error) {
	code, body, err := get(fmt.Sprintf("http://127.0.0.1:%d/whoami", port))
	if err != nil {
		return "", err
	}
	if code != 200 {
		return "", fmt.Errorf("status %d: %s", code, body)
	}
	return body, nil
}

func TestUpServesThroughRouterAndDownFreesPort(t *testing.T) {
	e := newEnv(t)
	base := freeBase(t, 1)
	e.must("up", "api", "--port", fmt.Sprint(base), "--", fixtureBin)

	waitFor(t, "router to answer", 10*time.Second, func() bool {
		id, err := whoami(e, base)
		return err == nil && id == "0"
	})
	if n := running(e.lsJSON(), "api"); n != 1 {
		t.Fatalf("ls shows %d running, want 1", n)
	}

	e.must("down", "api")
	waitFor(t, "base port to free", 10*time.Second, func() bool { return portFree(base) })
	if n := running(e.lsJSON(), "api"); n != 0 {
		t.Fatalf("after down, ls shows %d running, want 0", n)
	}
}

func TestDoubleUpDoesNotDoubleStart(t *testing.T) {
	e := newEnv(t)
	base := freeBase(t, 1)
	e.must("up", "api", "--port", fmt.Sprint(base), "--", fixtureBin)
	waitFor(t, "instance up", 10*time.Second, func() bool { return running(e.lsJSON(), "api") == 1 })

	e.must("up", "api") // idempotent ensure
	if n := running(e.lsJSON(), "api"); n != 1 {
		t.Fatalf("after second up: %d running, want 1", n)
	}

	// The flock is the real gate: a directly spawned duplicate supervisor
	// must be rejected (AGENTS.md: double up is rejected by the flock).
	out, code := e.pmup("__supervise", "api", "0")
	if code == 0 {
		t.Fatalf("duplicate __supervise exited 0, want rejection:\n%s", out)
	}
	if !strings.Contains(out, "already running") {
		t.Errorf("rejection message %q should say already running", strings.TrimSpace(out))
	}
}

func TestDownKillsChildBehindShellWrapper(t *testing.T) {
	e := newEnv(t)
	base := freeBase(t, 1)
	// sh does not exec, so the real server is a grandchild. kill(pid)
	// would orphan it; the group kill must not (AGENTS.md).
	e.must("up", "api", "--port", fmt.Sprint(base), "--", "sh", "-c", fixtureBin)
	waitFor(t, "server up", 10*time.Second, func() bool {
		_, err := whoami(e, base)
		return err == nil
	})

	e.must("down", "api")
	waitFor(t, "grandchild to die and free its port", 10*time.Second, func() bool {
		return portFree(base+1) && portFree(base)
	})
}

func TestSigtermIgnorerIsKilledAfterGrace(t *testing.T) {
	e := newEnv(t)
	base := freeBase(t, 1)
	e.must("up", "api", "--port", fmt.Sprint(base), "-e", "FIXTURE_IGNORE_TERM=1", "--", fixtureBin)
	waitFor(t, "server up", 10*time.Second, func() bool {
		_, err := whoami(e, base)
		return err == nil
	})

	start := time.Now()
	e.must("down", "api") // grace is 700ms in this harness
	waitFor(t, "TERM-ignorer to be SIGKILLed", 10*time.Second, func() bool {
		return portFree(base + 1)
	})
	if elapsed := time.Since(start); elapsed > 8*time.Second {
		t.Errorf("teardown took %s — the grace-then-SIGKILL path is not working", elapsed)
	}
}

func TestCrashLoopTripsBreaker(t *testing.T) {
	e := newEnv(t)
	e.pmup("up", "crasher", "-e", "FIXTURE_CRASH=1", "--", fixtureBin) // may exit non-zero once the breaker trips

	waitFor(t, "breaker to mark the instance failed", 15*time.Second, func() bool {
		for _, a := range e.lsJSON() {
			if a.Name != "crasher" {
				continue
			}
			for _, in := range a.Instances {
				if in.Status == "failed" {
					return true
				}
			}
		}
		return false
	})
	// And the supervisor must actually be gone, not spinning.
	v := e.lsJSON()
	if n := running(v, "crasher"); n != 0 {
		t.Fatalf("%d supervisors still running, want 0", n)
	}
}

func TestScaleUpThenDownLeavesNoOrphans(t *testing.T) {
	e := newEnv(t)
	base := freeBase(t, 3)
	e.must("up", "api", "-s", "3", "--port", fmt.Sprint(base), "--", fixtureBin)

	waitFor(t, "3 instances up", 15*time.Second, func() bool { return running(e.lsJSON(), "api") == 3 })
	// All three must answer directly.
	for i := 0; i < 3; i++ {
		waitFor(t, fmt.Sprintf("instance %d to serve", i), 10*time.Second, func() bool {
			id, err := whoami(e, base+1+i)
			return err == nil && id == fmt.Sprint(i)
		})
	}
	// Round-robin through the router reaches more than one instance.
	seen := map[string]bool{}
	waitFor(t, "router to spread requests", 10*time.Second, func() bool {
		id, err := whoami(e, base)
		if err == nil {
			seen[id] = true
		}
		return len(seen) >= 2
	})

	e.must("scale", "api", "1")
	waitFor(t, "instances 1 and 2 to drain", 15*time.Second, func() bool {
		return running(e.lsJSON(), "api") == 1 && portFree(base+2) && portFree(base+3)
	})
	if id, err := whoami(e, base); err != nil || id != "0" {
		t.Fatalf("router after scale-down: %q %v, want instance 0", id, err)
	}

	e.must("down", "api")
	waitFor(t, "everything gone", 10*time.Second, func() bool {
		return portFree(base) && portFree(base+1)
	})
}

func TestRouterFailsOverWhenInstanceDies(t *testing.T) {
	e := newEnv(t)
	base := freeBase(t, 2)
	e.must("up", "api", "-s", "2", "--port", fmt.Sprint(base), "--", fixtureBin)
	waitFor(t, "both instances to serve", 15*time.Second, func() bool {
		a, errA := whoami(e, base+1)
		b, errB := whoami(e, base+2)
		return errA == nil && errB == nil && a == "0" && b == "1"
	})

	// Kill instance 1's supervisor group outright — a crash, not a drain.
	var pid int
	for _, a := range e.lsJSON() {
		for _, in := range a.Instances {
			if in.Index == 1 {
				pid = in.PID
			}
		}
	}
	if pid <= 1 {
		t.Fatal("no pid for instance 1")
	}
	killGroup9(pid)

	// Every request through the router must still succeed: dial failure
	// happens before bytes are written, so failover is safe.
	for i := 0; i < 20; i++ {
		id, err := whoami(e, base)
		if err != nil {
			t.Fatalf("request %d through router failed after instance death: %v", i, err)
		}
		if id != "0" && id != "1" {
			t.Fatalf("unexpected responder %q", id)
		}
	}
}

func TestPortConflictPreflightNamesHolderAndStartsNothing(t *testing.T) {
	e := newEnv(t)
	base := freeBase(t, 2)
	// Squat on an instance port before up.
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", base+2))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	out, code := e.pmup("up", "api", "-s", "2", "--port", fmt.Sprint(base), "--", fixtureBin)
	if code == 0 {
		t.Fatalf("up with conflicting port exited 0:\n%s", out)
	}
	for _, want := range []string{"in use", "pid", "nothing started"} {
		if !strings.Contains(out, want) {
			t.Errorf("error output missing %q:\n%s", want, out)
		}
	}
	if n := running(e.lsJSON(), "api"); n != 0 {
		t.Fatalf("half-started: %d instances running, want 0", n)
	}
}

func TestConflictWithAnotherPmupAppIsAttributed(t *testing.T) {
	e := newEnv(t)
	base := freeBase(t, 3)
	e.must("up", "a", "--port", fmt.Sprint(base), "--", fixtureBin)
	waitFor(t, "app a to serve", 10*time.Second, func() bool {
		_, err := whoami(e, base)
		return err == nil
	})

	// App b's router wants a's instance port (base+1). The spec-level
	// ownership check rejects this at registration, naming the owner —
	// before any runtime conflict can even happen.
	out, code := e.pmup("up", "b", "--port", fmt.Sprint(base+1), "--", fixtureBin)
	if code == 0 {
		t.Fatalf("up b exited 0 despite port conflict:\n%s", out)
	}
	if !strings.Contains(out, `assigned to app "a"`) {
		t.Errorf("conflict not attributed to pmup app a:\n%s", out)
	}
}

func TestUpRejectsTrailingPositional(t *testing.T) {
	e := newEnv(t)
	e.must("up", "api", "--", fixtureBin)
	out, code := e.pmup("up", "api", "4") // the natural typo for -s 4
	if code == 0 {
		t.Fatalf("pmup up api 4 exited 0, want loud failure:\n%s", out)
	}
}

func TestUpRegistersThenPlainUpJustStarts(t *testing.T) {
	e := newEnv(t)
	base := freeBase(t, 1)
	// First up with full params registers the app...
	e.must("up", "api", "--port", fmt.Sprint(base), "--", fixtureBin)
	waitFor(t, "server up", 10*time.Second, func() bool {
		_, err := whoami(e, base)
		return err == nil
	})
	e.must("down", "api")
	waitFor(t, "port free", 10*time.Second, func() bool { return portFree(base) })

	// ...and a later bare up starts it from the stored spec.
	e.must("up", "api")
	waitFor(t, "server back up from stored spec", 10*time.Second, func() bool {
		id, err := whoami(e, base)
		return err == nil && id == "0"
	})
}

func TestUpWithChangedPortRestartsOnNewPort(t *testing.T) {
	e := newEnv(t)
	base := freeBase(t, 3)
	e.must("up", "api", "--port", fmt.Sprint(base), "--", fixtureBin)
	waitFor(t, "server on old port", 10*time.Second, func() bool {
		_, err := whoami(e, base)
		return err == nil
	})

	// Same command, new port: the definition changed, so the app is
	// restarted onto the new port and the old one is freed.
	e.must("up", "api", "--port", fmt.Sprint(base+2), "--", fixtureBin)
	waitFor(t, "server on new port", 15*time.Second, func() bool {
		id, err := whoami(e, base+2)
		return err == nil && id == "0"
	})
	waitFor(t, "old port freed", 10*time.Second, func() bool { return portFree(base) })
}

func TestPortClaimedByAnotherAppIsRejected(t *testing.T) {
	e := newEnv(t)
	base := freeBase(t, 2)
	e.must("up", "a", "--port", fmt.Sprint(base), "--", fixtureBin)
	e.must("down", "a")

	// a is stopped, but it still *owns* the port range in its spec: two
	// apps on one base port can never run together, so reject loudly at
	// registration instead of 503ing confusingly at runtime.
	out, code := e.pmup("up", "b", "--port", fmt.Sprint(base), "--", fixtureBin)
	if code == 0 {
		t.Fatalf("registering b on a's port exited 0:\n%s", out)
	}
	if !strings.Contains(out, `"a"`) {
		t.Errorf("error should name the owning app:\n%s", out)
	}
}

func TestCustomLogPath(t *testing.T) {
	e := newEnv(t)
	base := freeBase(t, 1)
	logFile := filepath.Join(t.TempDir(), "logs", "api.log")
	e.must("up", "api", "--port", fmt.Sprint(base), "--log", logFile, "--", fixtureBin)
	waitFor(t, "server up", 10*time.Second, func() bool {
		_, err := whoami(e, base)
		return err == nil
	})

	// Output lands in the chosen file, and `pmup log` reads it from there.
	waitFor(t, "custom log file to have content", 5*time.Second, func() bool {
		b, err := os.ReadFile(logFile)
		return err == nil && strings.Contains(string(b), "listening")
	})
	out := e.must("log", "api", "-n", "5")
	if !strings.Contains(out, "listening") {
		t.Errorf("pmup log did not read the custom path:\n%s", out)
	}
}

func TestAddVerbIsGone(t *testing.T) {
	e := newEnv(t)
	out, code := e.pmup("add", "api", "--", fixtureBin)
	if code == 0 {
		t.Fatalf("pmup add exited 0, want an error pointing at up:\n%s", out)
	}
	if !strings.Contains(out, "pmup up") {
		t.Errorf("add error should point at the up syntax:\n%s", out)
	}
}

func TestWebSocketSurvivesIdle(t *testing.T) {
	if testing.Short() {
		t.Skip("60s idle test — skipped with -short")
	}
	e := newEnv(t)
	base := freeBase(t, 1)
	e.must("up", "api", "--port", fmt.Sprint(base), "--", fixtureBin)
	waitFor(t, "server up", 10*time.Second, func() bool {
		_, err := whoami(e, base)
		return err == nil
	})

	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", base))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "GET /ws HTTP/1.1\r\nHost: localhost\r\nUpgrade: echo\r\nConnection: Upgrade\r\n\r\n")
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil || !strings.Contains(status, "101") {
		t.Fatalf("upgrade failed: %q %v", status, err)
	}
	for { // drain headers
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}

	// The whole point: WriteTimeout stays 0, so an idle hijacked
	// connection must survive past any accidental deadline (AGENTS.md).
	time.Sleep(61 * time.Second)
	if _, err := conn.Write([]byte("ping\n")); err != nil {
		t.Fatalf("write after 61s idle: %v", err)
	}
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	echo, err := br.ReadString('\n')
	if err != nil || echo != "ping\n" {
		t.Fatalf("echo after 61s idle: %q %v — connection was severed", echo, err)
	}
}
