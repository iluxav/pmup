package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/iluxav/pmup/internal/spec"
	"github.com/iluxav/pmup/internal/state"
)

type lsInstance struct {
	Index     int       `json:"index"`
	PID       int       `json:"pid"`
	Port      int       `json:"port,omitempty"`
	StartedAt time.Time `json:"started_at"`
	Status    string    `json:"status"` // running | failed
}

type lsApp struct {
	Name      string       `json:"name"`
	Port      int          `json:"port,omitempty"`
	Scale     int          `json:"scale"`
	Router    bool         `json:"router"`
	Instances []lsInstance `json:"instances"`
}

func cmdLs(args []string) error {
	fs := flag.NewFlagSet("ls", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "machine-readable output")
	if err := fs.Parse(args); err != nil {
		return err
	}

	specs, err := spec.List()
	if err != nil {
		return err
	}
	apps := make([]lsApp, 0, len(specs))
	for _, sp := range specs {
		apps = append(apps, inspect(sp))
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(apps)
	}

	if len(apps) == 0 {
		fmt.Println("no apps — pmup up <name> [--port N] -- <cmd...>")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tSTATUS\tPORT\tUPTIME")
	for _, a := range apps {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", a.Name, statusOf(a), portOf(a), uptimeOf(a))
	}
	return w.Flush()
}

func inspect(sp *spec.Spec) lsApp {
	a := lsApp{Name: sp.Name, Port: sp.Port, Scale: sp.Scale}
	a.Router, _ = state.RouterAlive(sp.Name)
	live, _ := state.LiveInstances(sp.Name)
	seen := map[int]bool{}
	for _, in := range live {
		seen[in.Index] = true
		a.Instances = append(a.Instances, lsInstance{
			Index: in.Index, PID: in.Meta.PID, Port: in.Meta.Port,
			StartedAt: in.Meta.StartedAt, Status: "running",
		})
	}
	// A dead lock whose meta says "failed" is a tripped crash breaker;
	// surface it instead of showing plain "stopped".
	for i := 0; i < sp.Scale; i++ {
		if seen[i] {
			continue
		}
		if m, err := state.ReadMeta(state.InstanceLockPath(sp.Name, i)); err == nil && m.Status == "failed" {
			a.Instances = append(a.Instances, lsInstance{Index: i, Port: m.Port, Status: "failed"})
		}
	}
	return a
}

func statusOf(a lsApp) string {
	running, failed := 0, 0
	for _, in := range a.Instances {
		switch in.Status {
		case "running":
			running++
		case "failed":
			failed++
		}
	}
	switch {
	case failed > 0:
		return fmt.Sprintf("failed (%d/%d up)", running, a.Scale)
	case running == 0:
		return "stopped"
	case running < a.Scale:
		return fmt.Sprintf("partial %d/%d", running, a.Scale)
	default:
		return fmt.Sprintf("running ×%d", running)
	}
}

func portOf(a lsApp) string {
	if a.Port == 0 {
		return "-"
	}
	return fmt.Sprintf(":%d", a.Port)
}

func uptimeOf(a lsApp) string {
	var oldest time.Time
	for _, in := range a.Instances {
		if in.Status == "running" && (oldest.IsZero() || in.StartedAt.Before(oldest)) {
			oldest = in.StartedAt
		}
	}
	if oldest.IsZero() {
		return "-"
	}
	return time.Since(oldest).Truncate(time.Second).String()
}
