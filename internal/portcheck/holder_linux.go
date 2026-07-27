package portcheck

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// lookupHolder resolves the listener on port by walking /proc/net/tcp{,6}
// for a LISTEN socket's inode, then scanning /proc/*/fd for the process
// holding it (AGENTS.md: /proc on Linux, lsof on macOS).
func lookupHolder(port int) *Holder {
	inode := listenInode(port)
	if inode == "" {
		return nil
	}
	pid := pidForSocketInode(inode)
	if pid == 0 {
		return nil
	}
	name := "unknown"
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid)); err == nil {
		name = strings.TrimSpace(string(b))
	}
	return &Holder{PID: pid, Name: name}
}

// listenInode finds the socket inode of a LISTEN (state 0A) entry on port.
func listenInode(port int) string {
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		lines := strings.Split(string(b), "\n")
		for _, line := range lines[1:] {
			fields := strings.Fields(line)
			if len(fields) < 10 || fields[3] != "0A" {
				continue
			}
			_, portHex, ok := strings.Cut(fields[1], ":")
			if !ok {
				continue
			}
			p, err := hex.DecodeString(portHex)
			if err != nil || len(p) != 2 {
				continue
			}
			if int(p[0])<<8|int(p[1]) == port {
				return fields[9]
			}
		}
	}
	return ""
}

// pidForSocketInode scans /proc/*/fd for a symlink to socket:[inode].
func pidForSocketInode(inode string) int {
	target := "socket:[" + inode + "]"
	procs, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	for _, p := range procs {
		pid, err := strconv.Atoi(p.Name())
		if err != nil {
			continue
		}
		fds, err := os.ReadDir(filepath.Join("/proc", p.Name(), "fd"))
		if err != nil {
			continue // not ours to inspect
		}
		for _, fd := range fds {
			link, err := os.Readlink(filepath.Join("/proc", p.Name(), "fd", fd.Name()))
			if err == nil && link == target {
				return pid
			}
		}
	}
	return 0
}
