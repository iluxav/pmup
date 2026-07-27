// Package router is pmup's loopback-only reverse proxy: round-robin with
// passive health marking. It is deliberately small — no TLS, no HTTP/2
// config, no active health checks (AGENTS.md: not a production load
// balancer).
package router

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// downFor is how long a target sits out after a failed attempt.
const downFor = 2 * time.Second

// maxReplayBody bounds what we buffer for retry. Silently re-POSTing a body
// we did not capture whole is worse than a 502 (AGENTS.md).
const maxReplayBody = 1 << 20

// sharedTransport keeps one connection pool across requests and targets.
var sharedTransport = http.DefaultTransport

type target struct {
	port     int
	url      *url.URL
	downTill atomic.Int64 // UnixNano until which this target is skipped
}

// Pool is the round-robin target set. Read on every request, written on
// every scale change — hence the copy-on-read snapshot under RWMutex.
type Pool struct {
	// Name of the app, used to make 503 bodies actionable.
	Name string

	mu      sync.RWMutex
	targets []*target
	next    atomic.Uint64
}

func NewPool() *Pool { return &Pool{} }

// SetPorts replaces the target set. Targets whose port survives keep their
// struct (and their downTill state); new ports start healthy.
func (p *Pool) SetPorts(ports []int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	old := make(map[int]*target, len(p.targets))
	for _, t := range p.targets {
		old[t.port] = t
	}
	next := make([]*target, 0, len(ports))
	for _, port := range ports {
		if t, ok := old[port]; ok {
			next = append(next, t)
			continue
		}
		u, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
		t := &target{port: port, url: u}
		next = append(next, t)
	}
	p.targets = next
}

func (p *Pool) snapshot() []*target {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.targets
}

// tracker records whether any bytes reached the client. It must forward
// Flush and Hijack, or WebSocket upgrades and streaming break with a
// confusing 500 (AGENTS.md).
type tracker struct {
	http.ResponseWriter
	wroteHeader bool
}

func (w *tracker) WriteHeader(code int) {
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(code)
}

func (w *tracker) Write(b []byte) (int, error) {
	w.wroteHeader = true
	return w.ResponseWriter.Write(b)
}

func (w *tracker) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *tracker) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := w.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, errors.New("underlying ResponseWriter does not support hijacking")
}

func (p *Pool) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ts := p.snapshot()
	if len(ts) == 0 {
		http.Error(w, "no instances running"+p.logHint(), http.StatusServiceUnavailable)
		return
	}

	// Retry needs a replayable body: absent, or small enough to buffer.
	// Anything else gets exactly one attempt.
	var replay []byte
	canReplay := r.Body == nil || r.Body == http.NoBody
	if !canReplay && r.ContentLength >= 0 && r.ContentLength <= maxReplayBody {
		b, err := io.ReadAll(io.LimitReader(r.Body, maxReplayBody+1))
		if err == nil && len(b) <= maxReplayBody {
			replay = b
			canReplay = true
		} else {
			r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(b), r.Body))
		}
	}

	// On Upgrade requests the connection is hijacked; skip the tracker
	// wrapper entirely — simplest way to keep http.Hijacker intact
	// (AGENTS.md) — and never retry.
	isUpgrade := r.Header.Get("Upgrade") != ""

	// Modulo in uint64 first: a plain int cast could go negative after
	// wraparound and index ts[-1].
	start, now := int(p.next.Add(1)%uint64(len(ts))), time.Now().UnixNano()
	for i := range ts {
		t := ts[(start+i)%len(ts)]
		if now < t.downTill.Load() {
			continue
		}

		if replay != nil {
			r.Body = io.NopCloser(bytes.NewReader(replay))
		}
		var failed bool
		proxy := &httputil.ReverseProxy{
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(t.url)
				pr.Out.Host = pr.In.Host
			},
			Transport: sharedTransport,
			// Immediate flush: required for SSE and streaming
			// responses (AGENTS.md).
			FlushInterval: -1,
			ErrorHandler: func(http.ResponseWriter, *http.Request, error) {
				// Passive health: mark down, let the loop try
				// the next target. Client disconnects are not
				// the target's fault.
				if r.Context().Err() == nil {
					t.downTill.Store(time.Now().Add(downFor).UnixNano())
				}
				failed = true
			},
		}

		tk := &tracker{ResponseWriter: w}
		if isUpgrade {
			proxy.ServeHTTP(w, r)
		} else {
			proxy.ServeHTTP(tk, r)
		}
		if !failed {
			return
		}
		if r.Context().Err() != nil {
			return // client is gone; nothing to answer
		}
		// Once bytes hit the wire failover is impossible (AGENTS.md);
		// same if the body cannot be replayed.
		if tk.wroteHeader {
			return
		}
		if !canReplay || isUpgrade {
			http.Error(w, "instance unreachable", http.StatusBadGateway)
			return
		}
	}
	// The most common cause by far: the app ignores the PORT env var and
	// binds its own hardcoded port. Say so instead of shrugging.
	var ports []string
	for _, t := range ts {
		ports = append(ports, strconv.Itoa(t.port))
	}
	msg := fmt.Sprintf(
		"all instances down — nothing answered on port(s) %s; the app must listen on the PORT env var pmup sets (or take {{.Port}} as an argument)%s",
		strings.Join(ports, ", "), p.logHint())
	http.Error(w, msg, http.StatusServiceUnavailable)
}

func (p *Pool) logHint() string {
	if p.Name == "" {
		return ""
	}
	return " — see pmup log " + p.Name
}
