// Package portcheck pre-flights ports and names whoever holds them.
//
// "bind: address already in use" is a bad error; "port 3000 held by pid 8821
// (node)" is a good one. Diagnosing conflicts by name is core, not polish
// (AGENTS.md).
package portcheck

import (
	"fmt"
	"net"
	"time"
)

// Holder identifies the process listening on a probed port.
type Holder struct {
	PID  int
	Name string
}

// Probe reports who holds a TCP port: nil means free. A plain bind probe is
// not enough — with SO_REUSEADDR (which Go always sets) a wildcard bind can
// succeed alongside a live loopback listener, so also try connecting: anything
// accepting on localhost:port makes the port busy for our purposes.
func Probe(port int) (*Holder, error) {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	if c, err := net.DialTimeout("tcp", addr, 250*time.Millisecond); err == nil {
		c.Close()
		return holderOrUnknown(port), nil
	}
	ln, err := net.Listen("tcp", addr)
	if err == nil {
		ln.Close()
		return nil, nil
	}
	return holderOrUnknown(port), nil
}

func holderOrUnknown(port int) *Holder {
	h := lookupHolder(port)
	if h == nil {
		// Busy but unidentifiable (raced, or owned by another user).
		h = &Holder{PID: 0, Name: "unknown"}
	}
	return h
}

// Conflict is a busy port found during pre-flight. It is a typed error so
// callers can inspect the holder instead of parsing the message.
type Conflict struct {
	Port   int
	Holder Holder
}

func (c *Conflict) Error() string {
	if c.Holder.PID == 0 {
		return fmt.Sprintf("port %d in use by pid unknown (run with more privileges to identify it)", c.Port)
	}
	return fmt.Sprintf("port %d in use by pid %d (%s)", c.Port, c.Holder.PID, c.Holder.Name)
}

// CheckRange probes every port before anything is spawned. Half-started is
// the worst outcome (AGENTS.md), so the first conflict aborts the whole
// operation with a named holder.
func CheckRange(ports []int) error {
	for _, p := range ports {
		h, err := Probe(p)
		if err != nil {
			return err
		}
		if h != nil {
			return &Conflict{Port: p, Holder: *h}
		}
	}
	return nil
}
