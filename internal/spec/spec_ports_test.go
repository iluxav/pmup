package spec

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNewResolvesRelativeCmdAgainstDir(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin", "server")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\ntrue\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// `pmup add api --dir <dir> -- ./bin/server` run from elsewhere must
	// resolve against dir, not the CLI's cwd.
	s, err := New("api", []string{"./bin/server"}, dir, nil, 0, 1, "")
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	if s.Cmd[0] != bin {
		t.Errorf("Cmd[0] = %q, want %q", s.Cmd[0], bin)
	}
}

func TestValidatePortRange(t *testing.T) {
	cases := []struct {
		port, scale int
		ok          bool
	}{
		{0, 4, true},      // no ports at all
		{3000, 4, true},   // 3000-3004
		{65530, 5, true},  // router 65530, instances 65531-65535
		{65531, 5, false}, // instance 5 would be 65536
		{-1, 1, false},
		{70000, 1, false},
	}
	for _, c := range cases {
		s := &Spec{Port: c.port, Scale: c.scale}
		err := s.ValidatePortRange()
		if c.ok && err != nil {
			t.Errorf("port %d scale %d: got %v, want nil", c.port, c.scale, err)
		}
		if !c.ok && err == nil {
			t.Errorf("port %d scale %d: got nil, want error", c.port, c.scale)
		}
	}
}
