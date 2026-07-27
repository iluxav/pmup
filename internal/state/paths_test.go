package state

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAppsDirRespectsXDGConfigHome(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/x/cfg")
	got := AppsDir()
	want := filepath.Join("/x/cfg", "pmup", "apps")
	if got != want {
		t.Errorf("AppsDir() = %q, want %q", got, want)
	}
}

func TestConfigDirFallsBackToOSAppDir(t *testing.T) {
	// Without XDG_CONFIG_HOME the spec store lives in the platform's
	// standard per-user app config dir (~/Library/Application Support on
	// macOS, ~/.config on Linux) — one JSON file per app underneath.
	t.Setenv("XDG_CONFIG_HOME", "")
	ucd, err := os.UserConfigDir()
	if err != nil {
		t.Skipf("no user config dir here: %v", err)
	}
	want := filepath.Join(ucd, "pmup")
	if got := ConfigDir(); got != want {
		t.Errorf("ConfigDir() = %q, want %q", got, want)
	}
}

func TestRunDirPrefersXDGRuntimeDir(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	got := RunDir()
	want := filepath.Join("/run/user/1000", "pmup")
	if got != want {
		t.Errorf("RunDir() = %q, want %q", got, want)
	}
}

func TestRunDirFallsBackToTmpdir(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	got := RunDir()
	want := filepath.Join(tmp, "pmup")
	if got != want {
		t.Errorf("RunDir() = %q, want %q", got, want)
	}
}

func TestLogDirRespectsXDGStateHome(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/x/state")
	got := LogDir()
	want := filepath.Join("/x/state", "pmup")
	if got != want {
		t.Errorf("LogDir() = %q, want %q", got, want)
	}
}

func TestInstancePaths(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "/run/u")
	if got, want := InstanceLockPath("api", 2), "/run/u/pmup/api.2.lock"; got != want {
		t.Errorf("InstanceLockPath = %q, want %q", got, want)
	}
	if got, want := RouterLockPath("api"), "/run/u/pmup/api.router.lock"; got != want {
		t.Errorf("RouterLockPath = %q, want %q", got, want)
	}
	t.Setenv("XDG_STATE_HOME", "/s")
	if got, want := LogPath("api", 2), "/s/pmup/api.2.log"; got != want {
		t.Errorf("LogPath = %q, want %q", got, want)
	}
}
