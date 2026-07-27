package router

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/iluxav/pmup/internal/spec"
	"github.com/iluxav/pmup/internal/state"
)

// Run is the body of the hidden `pmup __router <name>` process. It binds
// the app's base port on loopback and proxies to whatever instances are
// alive, rebuilding the pool by polling the lock files — once a second is
// plenty for a local tool (AGENTS.md).
func Run(name string) error {
	sp, err := spec.Load(name)
	if err != nil {
		return err
	}
	if sp.Port == 0 {
		return fmt.Errorf("app %q has no port; router not needed", name)
	}

	lock, err := state.Acquire(state.RouterLockPath(name))
	if err == state.ErrHeld {
		return fmt.Errorf("router for %q is already running", name)
	}
	if err != nil {
		return err
	}
	defer lock.Release()
	lock.WriteMeta(state.Meta{PID: os.Getpid(), Port: sp.Port, StartedAt: time.Now()})

	pool := NewPool()
	pool.Name = name
	pool.SetPorts(livePorts(name))
	go func() {
		for range time.Tick(time.Second) {
			pool.SetPorts(livePorts(name))
		}
	}()

	// Loopback only. WriteTimeout must stay 0: it covers the whole
	// hijacked connection and would sever every WebSocket and SSE stream
	// at its deadline; ReadHeaderTimeout protects instead (AGENTS.md).
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", sp.Port))
	if err != nil {
		return fmt.Errorf("router cannot bind port %d: %w", sp.Port, err)
	}
	srv := &http.Server{
		Handler:           pool,
		ReadHeaderTimeout: 10 * time.Second,
	}
	return srv.Serve(ln)
}

func livePorts(name string) []int {
	instances, err := state.LiveInstances(name)
	if err != nil {
		return nil
	}
	// Re-read the spec each poll: on scale-down the CLI shrinks Scale
	// first, so instances above it leave the pool before they are
	// signalled (AGENTS.md: drain, never kill mid-request).
	scale := int(^uint(0) >> 1)
	if sp, err := spec.Load(name); err == nil && sp.Scale > 0 {
		scale = sp.Scale
	}
	var ports []int
	for _, in := range instances {
		if in.Index < scale && in.Meta.Port > 0 && in.Meta.Status != "failed" {
			ports = append(ports, in.Meta.Port)
		}
	}
	return ports
}
