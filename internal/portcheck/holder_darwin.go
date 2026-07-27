package portcheck

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// lookupHolder resolves the listener on port via lsof (AGENTS.md: lsof on
// macOS, /proc on Linux). -F pc emits parseable "p<pid>" / "c<name>" lines.
func lookupHolder(port int) *Holder {
	out, err := exec.Command("lsof", "-nP",
		"-iTCP:"+fmt.Sprint(port), "-sTCP:LISTEN", "-Fpc").Output()
	if err != nil {
		return nil
	}
	var h Holder
	for _, line := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(line, "p"):
			h.PID, _ = strconv.Atoi(line[1:])
		case strings.HasPrefix(line, "c"):
			h.Name = line[1:]
		}
		if h.PID != 0 && h.Name != "" {
			return &h
		}
	}
	if h.PID != 0 {
		return &h
	}
	return nil
}
