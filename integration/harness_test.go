// Package integration spawns the real pmup binary against a fixture app.
// Every test isolates XDG_CONFIG_HOME, XDG_STATE_HOME, XDG_RUNTIME_DIR and
// TMPDIR into a t.TempDir() — tests must never touch the developer's real
// apps (AGENTS.md).
package integration

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

var (
	pmupBin    string
	fixtureBin string
)

func TestMain(m *testing.M) {
	tmp, err := os.MkdirTemp("", "pmup-int")
	if err != nil {
		panic(err)
	}
	pmupBin = filepath.Join(tmp, "pmup")
	fixtureBin = filepath.Join(tmp, "fixture")
	for bin, pkg := range map[string]string{pmupBin: "../cmd/pmup", fixtureBin: "../testdata/fixture"} {
		out, err := exec.Command("go", "build", "-o", bin, pkg).CombinedOutput()
		if err != nil {
			fmt.Fprintf(os.Stderr, "building %s: %v\n%s", pkg, err, out)
			os.Exit(1)
		}
	}
	code := m.Run()
	os.RemoveAll(tmp)
	os.Exit(code)
}

// env is one test's isolated pmup world.
type env struct {
	t      *testing.T
	cfg    string // XDG_CONFIG_HOME
	run    string // XDG_RUNTIME_DIR
	logs   string // XDG_STATE_HOME
	extras []string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{
		t:    t,
		cfg:  t.TempDir(),
		run:  t.TempDir(),
		logs: t.TempDir(),
	}
	// Fast knobs so restart/grace behaviour is testable in seconds.
	e.extras = []string{"PMUP_RESTART_DELAY_MS=50", "PMUP_GRACE_MS=700"}
	t.Cleanup(e.slaughter)
	return e
}

func (e *env) environ() []string {
	return append([]string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"XDG_CONFIG_HOME=" + e.cfg,
		"XDG_RUNTIME_DIR=" + e.run,
		"XDG_STATE_HOME=" + e.logs,
		"TMPDIR=" + e.t.TempDir(),
	}, e.extras...)
}

// pmup runs a pmup command and returns combined output + exit code.
func (e *env) pmup(args ...string) (string, int) {
	e.t.Helper()
	cmd := exec.Command(pmupBin, args...)
	cmd.Env = e.environ()
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		e.t.Fatalf("pmup %v: %v", args, err)
	}
	return string(out), code
}

// must runs pmup and fails the test on a non-zero exit.
func (e *env) must(args ...string) string {
	e.t.Helper()
	out, code := e.pmup(args...)
	if code != 0 {
		e.t.Fatalf("pmup %v exited %d:\n%s", args, code, out)
	}
	return out
}

// slaughter kills every process whose lock lives in this env's run dir —
// the safety net so a failing test cannot leak detached supervisors.
func (e *env) slaughter() {
	e.pmup("down")
	entries, _ := os.ReadDir(filepath.Join(e.run, "pmup"))
	for _, ent := range entries {
		if !strings.HasSuffix(ent.Name(), ".lock") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(e.run, "pmup", ent.Name()))
		if err != nil {
			continue
		}
		var pid int
		if _, err := fmt.Sscanf(string(b), `{"pid":%d`, &pid); err == nil && pid > 1 {
			syscall.Kill(-pid, syscall.SIGKILL)
			syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}

// freeBase finds a base port with n+1 contiguous free ports.
func freeBase(t *testing.T, n int) int {
	t.Helper()
	for base := 20800 + os.Getpid()%2000; base < 60000; base += n + 3 {
		ok := true
		var lns []net.Listener
		for p := base; p <= base+n; p++ {
			ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
			if err != nil {
				ok = false
				break
			}
			lns = append(lns, ln)
		}
		for _, ln := range lns {
			ln.Close()
		}
		if ok {
			return base
		}
	}
	t.Fatal("no free port range found")
	return 0
}

// get GETs a URL with a short timeout.
func get(url string) (int, string, error) {
	c := &http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get(url)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return resp.StatusCode, sb.String(), nil
}

// waitFor polls until cond is true or the deadline passes.
func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// portFree reports whether nothing answers on 127.0.0.1:port.
func portFree(port int) bool {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 200*time.Millisecond)
	if err == nil {
		c.Close()
		return false
	}
	return true
}
