// Command fixture is the integration-test app: it respects PORT, reports
// its identity on /whoami, echoes on /ws after an Upgrade, and can be told
// via env to crash on start or ignore SIGTERM.
package main

import (
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	if os.Getenv("FIXTURE_CRASH") == "1" {
		fmt.Println("fixture: crashing on purpose")
		os.Exit(1)
	}
	if os.Getenv("FIXTURE_IGNORE_TERM") == "1" {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGTERM)
		go func() {
			for range ch {
				fmt.Println("fixture: ignoring SIGTERM")
			}
		}()
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/whoami", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, os.Getenv("PMUP_INSTANCE"))
	})
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") == "" {
			http.Error(w, "expected Upgrade", http.StatusBadRequest)
			return
		}
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: echo\r\nConnection: Upgrade\r\n\r\n")
		// Echo lines forever; the test checks the pipe still works
		// after sitting idle past any would-be write timeout.
		for {
			line, err := rw.ReadString('\n')
			if err != nil {
				return
			}
			if _, err := conn.Write([]byte(line)); err != nil {
				return
			}
		}
	})

	port := os.Getenv("PORT")
	if port == "" {
		port = "0"
	}
	srv := &http.Server{Addr: "127.0.0.1:" + port, Handler: mux}
	fmt.Printf("fixture: listening on %s as instance %s\n", port, os.Getenv("PMUP_INSTANCE"))
	if err := srv.ListenAndServe(); err != nil {
		fmt.Fprintln(os.Stderr, "fixture:", err)
		os.Exit(1)
	}
}
