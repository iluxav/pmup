// Package spec stores what to run: command, cwd, env, port, scale.
//
// cwd and env are snapshotted at `add` time, not `up` time (AGENTS.md
// invariant): otherwise starting from a different terminal days later
// silently produces a different PATH or a missing DATABASE_URL.
package spec

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/iluxav/pmup/internal/state"
)

// Spec is one app's persisted definition.
type Spec struct {
	Name  string   `json:"name"`
	Cmd   []string `json:"cmd"`            // argv; Cmd[0] is an absolute resolved path
	Dir   string   `json:"dir"`            // absolute cwd, snapshotted at add time
	Env   []string `json:"env"`            // full environment snapshot at add time, plus -e extras
	Port  int      `json:"port,omitempty"` // router port; 0 means no ports, no router
	Scale int      `json:"scale"`
	Log   string   `json:"log,omitempty"` // custom log path base; empty = state dir default
}

var reserved = map[string]bool{
	"add": true, "up": true, "down": true, "re": true, "start": true,
	"stop": true, "restart": true, "scale": true, "ls": true, "log": true,
	"logs": true, "rm": true, "boot": true, "help": true, "version": true,
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// ValidateName rejects reserved verbs, the internal __ prefix, and anything
// unsafe in a filename. Dots are excluded because `pmup log api.2` addresses
// instance 2 of api.
func ValidateName(name string) error {
	if name == "" {
		return fmt.Errorf("app name is empty")
	}
	if reserved[name] {
		return fmt.Errorf("%q is a pmup verb and cannot be an app name — pick another name", name)
	}
	if strings.HasPrefix(name, "__") {
		return fmt.Errorf("names starting with __ are reserved for pmup internals")
	}
	if !nameRe.MatchString(name) {
		return fmt.Errorf("invalid app name %q: use letters, digits, - and _ (dots address instances, e.g. api.2)", name)
	}
	return nil
}

// New builds a Spec, snapshotting the current environment and resolving dir
// and the binary to absolute paths. extraEnv entries (-e K=V) are appended
// after the snapshot so they win on duplicate keys. logPath ("" for the
// default) is resolved against the app dir.
func New(name string, cmd []string, dir string, extraEnv []string, port, scale int, logPath string) (*Spec, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	if len(cmd) == 0 {
		return nil, fmt.Errorf("no command given: pmup up %s -- <cmd...>", name)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	// A path-y command (./bin/server) is relative to the app's dir, not to
	// wherever the CLI happens to run; bare names go through PATH.
	var bin string
	if strings.ContainsRune(cmd[0], '/') {
		bin = cmd[0]
		if !filepath.IsAbs(bin) {
			bin = filepath.Join(absDir, bin)
		}
		if _, err := exec.LookPath(bin); err != nil {
			return nil, fmt.Errorf("command %q not found or not executable (resolved to %s)", cmd[0], bin)
		}
	} else {
		bin, err = exec.LookPath(cmd[0])
		if err != nil {
			return nil, fmt.Errorf("command %q not found in PATH", cmd[0])
		}
		if bin, err = filepath.Abs(bin); err != nil {
			return nil, err
		}
	}
	if logPath != "" && !filepath.IsAbs(logPath) {
		logPath = filepath.Join(absDir, logPath)
	}
	argv := append([]string{bin}, cmd[1:]...)
	return &Spec{
		Name:  name,
		Cmd:   argv,
		Dir:   absDir,
		Env:   append(os.Environ(), extraEnv...),
		Port:  port,
		Scale: scale,
		Log:   logPath,
	}, nil
}

// Save writes the spec to <config>/apps/<name>.json atomically.
func (s *Spec) Save() error {
	if err := os.MkdirAll(state.AppsDir(), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := state.SpecPath(s.Name) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, state.SpecPath(s.Name))
}

// Load reads an app's spec.
func Load(name string) (*Spec, error) {
	b, err := os.ReadFile(state.SpecPath(name))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("no app named %q — see pmup ls, or pmup up %s -- <cmd...>", name, name)
		}
		return nil, err
	}
	var s Spec
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("spec for %q is corrupt: %w", name, err)
	}
	return &s, nil
}

// List returns every saved spec, sorted by name.
func List() ([]*Spec, error) {
	entries, err := os.ReadDir(state.AppsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []*Spec
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			continue
		}
		s, err := Load(name)
		if err != nil {
			continue // a corrupt spec must not hide the healthy ones
		}
		out = append(out, s)
	}
	return out, nil
}

// Delete removes an app's spec file.
func Delete(name string) error {
	return os.Remove(state.SpecPath(name))
}

// RouterPort is the port users hit. It is always the base port, whether
// scale is 1 or 10 — predictable beats clever (AGENTS.md).
func (s *Spec) RouterPort() int { return s.Port }

// InstancePort gives instance i its slot in the contiguous block above the
// base: --port 3000, scale 4 → router 3000, instances 3001–3004. Never
// auto-scan for free ports; predictable beats available (AGENTS.md).
func (s *Spec) InstancePort(i int) int {
	if s.Port == 0 {
		return 0
	}
	return s.Port + 1 + i
}

// LogPath is where instance i's output goes. Default: the state dir. With
// a custom base path, instance 0 gets it verbatim and higher instances get
// ".<i>" inserted before the extension — the files must stay separate for
// per-instance attribution in `pmup log`. A {{.Instance}} template in the
// path takes full control instead.
func (s *Spec) LogPath(i int) string {
	if s.Log == "" {
		return state.LogPath(s.Name, i)
	}
	if strings.Contains(s.Log, "{{") {
		if out, err := ExpandArgs([]string{s.Log}, s.InstancePort(i), i); err == nil {
			return out[0]
		}
		return s.Log
	}
	if i == 0 {
		return s.Log
	}
	ext := filepath.Ext(s.Log)
	return fmt.Sprintf("%s.%d%s", strings.TrimSuffix(s.Log, ext), i, ext)
}

// ValidatePortRange rejects port+scale combinations whose contiguous block
// leaves the valid TCP range — probing port 65537 would otherwise produce a
// nonsense "in use by pid unknown" error.
func (s *Spec) ValidatePortRange() error {
	if s.Port == 0 {
		return nil
	}
	if s.Port < 1 {
		return fmt.Errorf("port %d is not a valid TCP port", s.Port)
	}
	if top := s.InstancePort(s.Scale - 1); top > 65535 {
		return fmt.Errorf("port %d with scale %d needs ports up to %d, past the TCP maximum 65535 — lower the port or the scale",
			s.Port, s.Scale, top)
	}
	return nil
}
