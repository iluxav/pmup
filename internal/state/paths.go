// Package state owns pmup's on-disk layout and liveness model.
//
// Liveness is defined by flock, never by stored PIDs — see AGENTS.md
// "Invariants / Process management". A supervisor holds LOCK_EX on its lock
// file for its entire life; the kernel releases it on death, so there is no
// staleness check and no PID-reuse race.
package state

import (
	"fmt"
	"os"
	"path/filepath"
)

// ConfigDir is where app specs live: the platform's per-user app config
// directory (~/Library/Application Support/pmup on macOS, ~/.config/pmup on
// Linux). $XDG_CONFIG_HOME overrides on any platform — tests and power
// users rely on that.
func ConfigDir() string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "pmup")
	}
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, "pmup")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "pmup")
}

// AppsDir holds one <name>.json spec per app.
func AppsDir() string {
	return filepath.Join(ConfigDir(), "apps")
}

// RunDir holds lock files: $XDG_RUNTIME_DIR/pmup on Linux, $TMPDIR/pmup on
// macOS. Both are per-user and cleared across reboots, so stale state cannot
// survive. Never bare /tmp — it is world-writable and shared (AGENTS.md).
func RunDir() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return filepath.Join(d, "pmup")
	}
	return filepath.Join(os.TempDir(), "pmup")
}

// LogDir holds per-instance log files: $XDG_STATE_HOME/pmup or
// ~/.local/state/pmup.
func LogDir() string {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "pmup")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "pmup")
}

// InstanceLockPath is the flock target for instance i of an app.
func InstanceLockPath(name string, i int) string {
	return filepath.Join(RunDir(), fmt.Sprintf("%s.%d.lock", name, i))
}

// RouterLockPath is the flock target for an app's router process.
func RouterLockPath(name string) string {
	return filepath.Join(RunDir(), name+".router.lock")
}

// LogPath is the log file for instance i of an app.
func LogPath(name string, i int) string {
	return filepath.Join(LogDir(), fmt.Sprintf("%s.%d.log", name, i))
}

// RouterLogPath is the log file for an app's router process.
func RouterLogPath(name string) string {
	return filepath.Join(LogDir(), name+".router.log")
}

// SpecPath is the JSON spec file for an app.
func SpecPath(name string) string {
	return filepath.Join(AppsDir(), name+".json")
}
