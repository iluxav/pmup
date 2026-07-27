// Package cli is pmup's verb dispatch. Hand-rolled on the flag package: a
// CLI framework is not required for ~10 verbs, and this keeps the binary
// small and the help output exactly as designed (AGENTS.md).
package cli

import (
	"flag"
	"fmt"
	"os"
	"strconv"

	"github.com/iluxav/pmup/internal/router"
	"github.com/iluxav/pmup/internal/supervise"
)

// Main dispatches argv and returns the process exit code.
func Main(args []string, version string) int {
	// Verb-first, always: `pmup <verb> [name] [flags]`. The `pmup <name>
	// <verb>` shape cannot distinguish an app named "stop" from the stop
	// verb (AGENTS.md).
	if len(args) == 0 {
		return report(cmdLs(nil))
	}
	verb, rest := args[0], args[1:]
	switch verb {
	case "add":
		return report(fmt.Errorf("add was merged into up — pmup up <name> [--port N] [--dir PATH] [-e K=V] -- <cmd...> registers and starts in one go"))
	case "up", "start":
		return report(cmdUp(rest))
	case "down", "stop":
		return report(cmdDown(rest))
	case "re", "restart":
		return report(cmdRestart(rest))
	case "scale":
		return report(cmdScale(rest))
	case "ls":
		return report(cmdLs(rest))
	case "log", "logs":
		return report(cmdLog(rest))
	case "rm":
		return report(cmdRm(rest))
	case "boot":
		return report(fmt.Errorf("boot is not in this release yet — start apps manually with pmup up"))
	case "help", "-h", "--help":
		usage(os.Stdout)
		return 0
	case "version", "--version":
		fmt.Println("pmup " + version)
		return 0

	// Hidden re-exec targets. The Go runtime cannot fork safely, so
	// detaching means re-executing our own binary (AGENTS.md).
	case "__supervise":
		if len(rest) != 2 {
			return report(fmt.Errorf("__supervise needs <name> <instance>"))
		}
		i, err := parseInt(rest[1])
		if err != nil {
			return report(err)
		}
		return report(supervise.Run(rest[0], i))
	case "__router":
		if len(rest) != 1 {
			return report(fmt.Errorf("__router needs <name>"))
		}
		return report(router.Run(rest[0]))

	default:
		fmt.Fprintf(os.Stderr, "error: unknown command %q\n\n", verb)
		usage(os.Stderr)
		return 1
	}
}

// report prints an error as advice — lowercase, no stack traces at the CLI
// boundary (AGENTS.md) — and converts it to an exit code.
func report(err error) int {
	if err == nil {
		return 0
	}
	fmt.Fprintln(os.Stderr, "error: "+err.Error())
	return 1
}

// parseNameAndFlags parses "[name] [flags]" in either order. The stdlib
// flag package stops at the first positional, which would silently drop
// flags in the documented `pmup up api -s 4` shape — so parse, pull the
// name, and parse the remainder again.
func parseNameAndFlags(fs *flag.FlagSet, args []string) (string, error) {
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	if fs.NArg() == 0 {
		return "", nil
	}
	name := fs.Arg(0)
	if rest := fs.Args()[1:]; len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return "", err
		}
		if fs.NArg() > 0 {
			return "", fmt.Errorf("unexpected argument %q after %q", fs.Arg(0), name)
		}
	}
	return name, nil
}

func parseInt(s string) (int, error) {
	i, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number", s)
	}
	return i, nil
}

func usage(w *os.File) {
	fmt.Fprint(w, `pmup — tiny process supervisor for local development

usage:
  pmup up   [name] [-s N] [--port N] [--dir PATH] [-e K=V] [-- <cmd...>]
            with a command: registers (or updates) the app, then starts it
            without one: starts what is stored; no name = all apps
            (alias: start)
  pmup down    [name]             stop    (alias: stop); no name = all apps
  pmup re      [name]             restart (alias: restart)
  pmup scale   <name> <n>
  pmup ls      [--json]
  pmup log     <name>[.i] [-f] [-n N]   (alias: logs)
  pmup rm      <name>
  pmup version

examples:
  pmup up api --port 3000 -- go run ./cmd/api
  pmup up api -s 4        # localhost:3000 round-robins across 4 instances
  pmup log api -f
`)
}
