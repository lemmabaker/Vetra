//go:build preview && linux

// Local no-service harness used by the browser tests. This is intentionally
// excluded from macOS builds. It never simulates success or installs a job.
package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	// Exercise the real network error UI without reaching public services.
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) { return nil, net.ErrClosed }}
	dir, err := os.MkdirTemp("", "vetra-ui-")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(dir)
	b := createBridge(dir, "")
	const addr = "127.0.0.1:18744"
	mux := http.NewServeMux()
	mux.HandleFunc("POST /bridge", func(w http.ResponseWriter, r *http.Request) {
		if r.Host != addr || r.Header.Get("Origin") != "http://"+addr || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "local requests only", 403)
			return
		}
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 131073))
		cmd, err := decode(string(raw))
		if err != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch cmd.Op {
		case "ready", "status", "check", "configure", "theme", "remove":
			json.NewEncoder(w).Encode(b.handle(cmd))
		default:
			http.Error(w, "macOS required", 400)
		}
	})
	mux.Handle("/", http.FileServer(http.Dir("packaging/web")))
	server := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 2 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	go func() { <-ctx.Done(); _ = server.Close() }()
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Print("preview server unavailable")
	}
}
