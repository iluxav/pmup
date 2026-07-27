package spec

import (
	"path/filepath"
	"testing"
)

func TestLogPathDefaultsToStateDir(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/s")
	s := &Spec{Name: "api"}
	if got, want := s.LogPath(2), "/s/pmup/api.2.log"; got != want {
		t.Errorf("LogPath(2) = %q, want %q", got, want)
	}
}

func TestCustomLogPathExactForInstanceZero(t *testing.T) {
	s := &Spec{Name: "api", Log: "/var/log/api.log"}
	if got := s.LogPath(0); got != "/var/log/api.log" {
		t.Errorf("LogPath(0) = %q, want the exact configured path", got)
	}
}

func TestCustomLogPathInsertsIndexForHigherInstances(t *testing.T) {
	s := &Spec{Name: "api", Log: "/var/log/api.log"}
	if got, want := s.LogPath(3), "/var/log/api.3.log"; got != want {
		t.Errorf("LogPath(3) = %q, want %q", got, want)
	}
	// No extension: index is appended.
	s.Log = "/var/log/api"
	if got, want := s.LogPath(3), "/var/log/api.3"; got != want {
		t.Errorf("LogPath(3) = %q, want %q", got, want)
	}
}

func TestCustomLogPathTemplating(t *testing.T) {
	s := &Spec{Name: "api", Log: "/var/log/api-{{.Instance}}.log"}
	if got, want := s.LogPath(2), "/var/log/api-2.log"; got != want {
		t.Errorf("LogPath(2) = %q, want %q", got, want)
	}
}

func TestNewResolvesRelativeLogAgainstDir(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	s, err := New("api", []string{"sh", "-c", "true"}, dir, nil, 0, 1, "logs/api.log")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "logs", "api.log"); s.Log != want {
		t.Errorf("Log = %q, want %q (relative to the app dir)", s.Log, want)
	}
}
