package spec

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func isolate(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

func TestValidateNameRejectsReservedWords(t *testing.T) {
	for _, name := range []string{"add", "up", "down", "re", "start", "stop", "restart",
		"scale", "ls", "log", "logs", "rm", "boot", "help", "version", "__supervise", "__anything"} {
		if err := ValidateName(name); err == nil {
			t.Errorf("ValidateName(%q): got nil, want error", name)
		}
	}
}

func TestValidateNameRejectsUnsafeNames(t *testing.T) {
	for _, name := range []string{"", "a/b", "a.b", "a b", ".."} {
		if err := ValidateName(name); err == nil {
			t.Errorf("ValidateName(%q): got nil, want error", name)
		}
	}
}

func TestValidateNameAcceptsNormalNames(t *testing.T) {
	for _, name := range []string{"api", "my-app", "worker_2", "API3"} {
		if err := ValidateName(name); err != nil {
			t.Errorf("ValidateName(%q): got %v, want nil", name, err)
		}
	}
}

func TestNewSnapshotsEnvAndCwd(t *testing.T) {
	isolate(t)
	t.Setenv("PMUP_TEST_SENTINEL", "42")
	dir := t.TempDir()
	s, err := New("api", []string{"sh", "-c", "true"}, dir, []string{"EXTRA=1"}, 3000, 1, "")
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	if !filepath.IsAbs(s.Dir) || s.Dir != dir {
		t.Errorf("Dir = %q, want absolute %q", s.Dir, dir)
	}
	if !slices.Contains(s.Env, "PMUP_TEST_SENTINEL=42") {
		t.Error("env snapshot missing variable from add-time environment")
	}
	if !slices.Contains(s.Env, "EXTRA=1") {
		t.Error("env snapshot missing -e extra variable")
	}
	// AGENTS.md: store an absolute resolved binary path.
	if !filepath.IsAbs(s.Cmd[0]) {
		t.Errorf("Cmd[0] = %q, want absolute resolved path", s.Cmd[0])
	}
}

func TestNewRejectsMissingBinary(t *testing.T) {
	isolate(t)
	_, err := New("api", []string{"definitely-not-a-real-binary-xyz"}, t.TempDir(), nil, 0, 1, "")
	if err == nil {
		t.Fatal("New with missing binary: got nil, want error")
	}
}

func TestSaveLoadRoundtrip(t *testing.T) {
	isolate(t)
	s, err := New("api", []string{"sh", "-c", "true"}, t.TempDir(), nil, 3000, 4, "")
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	if err := s.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	got, err := Load("api")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if got.Name != "api" || got.Port != 3000 || got.Scale != 4 || got.Dir != s.Dir {
		t.Errorf("Load = %+v, want %+v", got, s)
	}
	if !slices.Equal(got.Cmd, s.Cmd) {
		t.Errorf("Cmd = %v, want %v", got.Cmd, s.Cmd)
	}
}

func TestLoadMissingAppSaysSo(t *testing.T) {
	isolate(t)
	_, err := Load("ghost")
	if err == nil || !strings.Contains(err.Error(), "ghost") {
		t.Fatalf("Load(ghost): got %v, want error naming the app", err)
	}
}

func TestListReturnsAllSpecs(t *testing.T) {
	isolate(t)
	for _, n := range []string{"a", "b"} {
		s, err := New(n, []string{"sh", "-c", "true"}, t.TempDir(), nil, 0, 1, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Save(); err != nil {
			t.Fatal(err)
		}
	}
	all, err := List()
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	var names []string
	for _, s := range all {
		names = append(names, s.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"a", "b"}) {
		t.Errorf("List names = %v, want [a b]", names)
	}
}

func TestDeleteRemovesSpec(t *testing.T) {
	isolate(t)
	s, _ := New("api", []string{"sh", "-c", "true"}, t.TempDir(), nil, 0, 1, "")
	s.Save()
	if err := Delete("api"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, err := Load("api"); err == nil {
		t.Fatal("Load after Delete: got nil error, want not-found")
	}
}

func TestPortLayout(t *testing.T) {
	s := &Spec{Port: 3000, Scale: 4}
	// Router owns the base port; instances get a contiguous block above it.
	if got := s.RouterPort(); got != 3000 {
		t.Errorf("RouterPort = %d, want 3000", got)
	}
	for i, want := range []int{3001, 3002, 3003, 3004} {
		if got := s.InstancePort(i); got != want {
			t.Errorf("InstancePort(%d) = %d, want %d", i, got, want)
		}
	}
}

func TestExpandArgsTemplating(t *testing.T) {
	args, err := ExpandArgs([]string{"./bin", "--listen", ":{{.Port}}", "--id", "{{.Instance}}", "plain"}, 3001, 0)
	if err != nil {
		t.Fatalf("ExpandArgs failed: %v", err)
	}
	want := []string{"./bin", "--listen", ":3001", "--id", "0", "plain"}
	if !slices.Equal(args, want) {
		t.Errorf("ExpandArgs = %v, want %v", args, want)
	}
}

func TestExpandArgsLeavesPlainArgsUntouched(t *testing.T) {
	in := []string{"go", "run", "./cmd/api", "$HOME", "{notatemplate}"}
	got, err := ExpandArgs(in, 3001, 0)
	if err != nil {
		t.Fatalf("ExpandArgs failed: %v", err)
	}
	if !slices.Equal(got, in) {
		t.Errorf("ExpandArgs = %v, want unchanged %v", got, in)
	}
}

func TestMain(m *testing.M) {
	os.Exit(m.Run())
}
