package state

import (
	"os"
	"sort"
	"strconv"
	"strings"
)

// Instance is one live supervisor discovered from its held lock.
type Instance struct {
	Index int
	Meta  Meta
}

// LiveInstances scans the run dir for <name>.<i>.lock files and probes each.
// Only locks held by a live process count — there is no registry to go
// stale; the lock files themselves are the source of truth.
func LiveInstances(name string) ([]Instance, error) {
	entries, err := os.ReadDir(RunDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Instance
	prefix := name + "."
	for _, e := range entries {
		rest, ok := strings.CutPrefix(e.Name(), prefix)
		if !ok {
			continue
		}
		idxStr, ok := strings.CutSuffix(rest, ".lock")
		if !ok {
			continue
		}
		idx, err := strconv.Atoi(idxStr)
		if err != nil {
			continue // e.g. the ".router" lock
		}
		alive, meta, err := Probe(InstanceLockPath(name, idx))
		if err != nil || !alive {
			continue
		}
		out = append(out, Instance{Index: idx, Meta: meta})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out, nil
}

// RouterAlive probes the router lock for an app.
func RouterAlive(name string) (bool, Meta) {
	alive, meta, err := Probe(RouterLockPath(name))
	if err != nil {
		return false, Meta{}
	}
	return alive, meta
}
