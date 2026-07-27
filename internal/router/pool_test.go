package router

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// backend starts an HTTP server that reports its id, and returns its port.
func backend(t *testing.T, id string) int {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		fmt.Fprintf(w, "%s:%s", id, body)
	}))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().(*net.TCPAddr).Port
}

// deadPort returns a port with nothing listening.
func deadPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestRoundRobinSpreadsRequests(t *testing.T) {
	p := NewPool()
	p.SetPorts([]int{backend(t, "a"), backend(t, "b")})
	front := httptest.NewServer(p)
	defer front.Close()

	hits := map[string]int{}
	for range 4 {
		code, body := get(t, front.URL)
		if code != 200 {
			t.Fatalf("status = %d, want 200", code)
		}
		hits[strings.TrimSuffix(body, ":")]++
	}
	if hits["a"] != 2 || hits["b"] != 2 {
		t.Errorf("hits = %v, want a:2 b:2", hits)
	}
}

func TestFailoverSkipsDeadInstance(t *testing.T) {
	p := NewPool()
	p.SetPorts([]int{deadPort(t), backend(t, "alive")})
	front := httptest.NewServer(p)
	defer front.Close()

	// Every request must succeed: dial failure happens before any bytes
	// are written, so retrying the next target is safe.
	for range 4 {
		code, body := get(t, front.URL)
		if code != 200 || !strings.HasPrefix(body, "alive") {
			t.Fatalf("got %d %q, want 200 from alive backend", code, body)
		}
	}
}

func TestNoInstances503(t *testing.T) {
	p := NewPool()
	p.Name = "api"
	front := httptest.NewServer(p)
	defer front.Close()
	code, body := get(t, front.URL)
	if code != 503 {
		t.Errorf("status = %d, want 503", code)
	}
	if !strings.Contains(body, "pmup log api") {
		t.Errorf("503 body should point at the logs, got %q", body)
	}
}

func TestAllInstancesDown503ExplainsPORT(t *testing.T) {
	p := NewPool()
	p.Name = "api"
	p.SetPorts([]int{deadPort(t), deadPort(t)})
	front := httptest.NewServer(p)
	defer front.Close()
	code, body := get(t, front.URL)
	if code != 503 {
		t.Errorf("status = %d, want 503", code)
	}
	// The single most common cause is an app that ignores the PORT env
	// var — the error must say so (AGENTS.md: error quality is a feature).
	for _, want := range []string{"PORT", "pmup log api"} {
		if !strings.Contains(body, want) {
			t.Errorf("503 body missing %q, got %q", want, body)
		}
	}
}

func TestSmallPostBodyIsReplayedOnFailover(t *testing.T) {
	p := NewPool()
	p.SetPorts([]int{deadPort(t), backend(t, "alive")})
	front := httptest.NewServer(p)
	defer front.Close()

	resp, err := http.Post(front.URL, "text/plain", strings.NewReader("payload"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || string(b) != "alive:payload" {
		t.Fatalf("got %d %q, want 200 %q — body must be replayed intact", resp.StatusCode, b, "alive:payload")
	}
}

func TestSetPortsUpdatesPool(t *testing.T) {
	p := NewPool()
	p.SetPorts([]int{backend(t, "a")})
	front := httptest.NewServer(p)
	defer front.Close()

	if _, body := get(t, front.URL); !strings.HasPrefix(body, "a") {
		t.Fatalf("got %q, want a", body)
	}
	p.SetPorts([]int{backend(t, "b")})
	if _, body := get(t, front.URL); !strings.HasPrefix(body, "b") {
		t.Fatalf("after SetPorts, got %q, want b", body)
	}
}
