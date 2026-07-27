package cli

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/iluxav/pmup/internal/spec"
	"github.com/iluxav/pmup/internal/state"
)

// envFlag collects repeatable -e K=V flags.
type envFlag []string

func (e *envFlag) String() string { return fmt.Sprint(*e) }
func (e *envFlag) Set(v string) error {
	*e = append(*e, v)
	return nil
}

// splitDashDash separates pmup's own args from the opaque command.
func splitDashDash(args []string) (before, after []string) {
	for i, a := range args {
		if a == "--" {
			return args[:i], args[i+1:]
		}
	}
	return args, nil
}

// cmdUp is both registration and start: with a command after --, the app is
// registered (or its definition updated) and started; without one, the
// stored spec is started.
func cmdUp(args []string) error {
	// Everything after -- is the command, opaque to pmup (AGENTS.md).
	pmupArgs, cmdArgs := splitDashDash(args)
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	scale := fs.Int("s", -1, "number of instances")
	fs.IntVar(scale, "scale", -1, "number of instances")
	port := fs.Int("port", 0, "base port (router binds it; instances get port+1..port+N)")
	dir := fs.String("dir", "", "working directory (default: current)")
	logPath := fs.String("log", "", "log file path (default: state dir); {{.Instance}} templates")
	var extraEnv envFlag
	fs.Var(&extraEnv, "e", "extra env var K=V (repeatable)")
	name, err := parseNameAndFlags(fs, pmupArgs)
	if err != nil {
		return err
	}
	if *scale == 0 {
		return fmt.Errorf("scale 0 makes no sense — pmup down %s stops the app", name)
	}
	if *scale < -1 {
		return fmt.Errorf("scale must be at least 1")
	}

	if len(cmdArgs) > 0 {
		return upWithCommand(name, cmdArgs, *port, *dir, extraEnv, *scale, *logPath)
	}
	if defFlagsSet(fs) {
		return fmt.Errorf("--port/--dir/-e define the app — include the command too: pmup up %s [flags] -- <cmd...>", name)
	}
	if *scale != -1 && name == "" {
		return fmt.Errorf("-s needs an app name: pmup up <name> -s %d", *scale)
	}

	apps, err := resolveApps(name)
	if err != nil {
		return err
	}
	for _, sp := range apps {
		if *scale > 0 {
			sp.Scale = *scale
			if err := sp.ValidatePortRange(); err != nil {
				return err
			}
			if err := sp.Save(); err != nil {
				return err
			}
		}
		if err := ensure(sp); err != nil {
			return err
		}
		printUp(sp)
	}
	return nil
}

// defFlagsSet reports whether any app-definition flag was given.
func defFlagsSet(fs *flag.FlagSet) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "port" || f.Name == "dir" || f.Name == "e" || f.Name == "log" {
			set = true
		}
	})
	return set
}

// upWithCommand registers the app if it is new, updates it if the
// definition changed (restarting a running app onto the new definition),
// or just starts it if nothing changed.
func upWithCommand(name string, cmdArgs []string, port int, dir string, extraEnv []string, scale int, logPath string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	if name == "" {
		// No name: infer from the current directory (AGENTS.md DX rule).
		name = filepath.Base(cwd)
	}
	if dir == "" {
		dir = cwd
	}

	old, _ := spec.Load(name) // nil when new (or unreadable — then rewrite it)
	newScale := scale
	if newScale <= 0 {
		newScale = 1
		if old != nil {
			newScale = old.Scale
		}
	}

	s, err := spec.New(name, cmdArgs, dir, extraEnv, port, newScale, logPath)
	if err != nil {
		return err
	}
	if err := s.ValidatePortRange(); err != nil {
		return err
	}
	// Reject before saving, so a conflicting definition is never stored.
	if err := checkPortOwnership(s); err != nil {
		return err
	}

	if old != nil && sameDefinition(old, s, extraEnv) {
		// Unchanged: keep the original add-time env/cwd snapshot and
		// just start (or rescale) it.
		if old.Scale != newScale {
			old.Scale = newScale
			if err := old.Save(); err != nil {
				return err
			}
		}
		if err := ensure(old); err != nil {
			return err
		}
		printUp(old)
		return nil
	}

	if old != nil {
		// Definition changed: a running app is restarted under the new
		// one — silently keeping the old command alive would be worse.
		if appActive(name) {
			if err := stopApp(name); err != nil {
				return err
			}
		}
		fmt.Printf("%s: definition updated\n", name)
	}
	if err := s.Save(); err != nil {
		return err
	}
	if err := ensure(s); err != nil {
		return err
	}
	printUp(s)
	return nil
}

// sameDefinition reports whether the stored spec already matches what the
// user asked for. Env snapshots differ run to run by nature, so only the
// explicitly requested -e entries are compared.
func sameDefinition(old, new *spec.Spec, extraEnv []string) bool {
	if !slices.Equal(old.Cmd, new.Cmd) || old.Dir != new.Dir || old.Port != new.Port || old.Log != new.Log {
		return false
	}
	for _, kv := range extraEnv {
		if !slices.Contains(old.Env, kv) {
			return false
		}
	}
	return true
}

// appActive reports whether anything of the app is running.
func appActive(name string) bool {
	if alive, _ := state.RouterAlive(name); alive {
		return true
	}
	live, _ := state.LiveInstances(name)
	return len(live) > 0
}

func printUp(sp *spec.Spec) {
	if sp.Port > 0 {
		fmt.Printf("%s: running ×%d on localhost:%d\n", sp.Name, sp.Scale, sp.Port)
	} else {
		fmt.Printf("%s: running ×%d\n", sp.Name, sp.Scale)
	}
}

func cmdDown(args []string) error {
	name, err := parseNameAndFlags(flag.NewFlagSet("down", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	apps, err := resolveApps(name)
	if err != nil {
		return err
	}
	// One stubborn app must not leave the rest running.
	var errs []error
	for _, sp := range apps {
		if err := stopApp(sp.Name); err != nil {
			errs = append(errs, err)
			continue
		}
		fmt.Printf("%s: stopped\n", sp.Name)
	}
	return errors.Join(errs...)
}

func cmdRestart(args []string) error {
	name, err := parseNameAndFlags(flag.NewFlagSet("re", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	apps, err := resolveApps(name)
	if err != nil {
		return err
	}
	for _, sp := range apps {
		if err := stopApp(sp.Name); err != nil {
			return err
		}
		if err := ensure(sp); err != nil {
			return err
		}
		printUp(sp)
	}
	return nil
}

func cmdScale(args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: pmup scale <name> <n>")
	}
	n, err := parseInt(args[1])
	if err != nil || n < 1 {
		return fmt.Errorf("scale must be a number ≥ 1")
	}
	sp, err := spec.Load(args[0])
	if err != nil {
		return err
	}
	sp.Scale = n
	if err := sp.ValidatePortRange(); err != nil {
		return err
	}
	if err := sp.Save(); err != nil {
		return err
	}
	if err := ensure(sp); err != nil {
		return err
	}
	printUp(sp)
	return nil
}
