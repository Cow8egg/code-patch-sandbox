package main

import (
	"encoding/json"
	"example.org/code-patch-sandbox/internal/shipping"
	"net/http"
	"os"
	"sync/atomic"
	"time"
)

// A cloud session accepts one bounded replay. Never expose a command endpoint.
func session() http.Handler {
	var used atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	mux.HandleFunc("POST /observe", func(w http.ResponseWriter, r *http.Request) {
		var req shipping.Request
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil || req.Patch == shipping.Stuck {
			http.Error(w, "invalid request", 400)
			return
		}
		if !used.CompareAndSwap(false, true) {
			http.Error(w, "spent session", 409)
			return
		}
		dir, err := os.MkdirTemp("", "checkout")
		if err != nil {
			http.Error(w, "checkout unavailable", 500)
			return
		}
		defer os.RemoveAll(dir)
		out, err := run(dir, req, func() {})
		if err != nil {
			http.Error(w, "invalid fixture", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
	return mux
}

func serve() {
	if os.Geteuid() == 0 {
		os.Exit(2)
	}
	server := &http.Server{Addr: ":8080", Handler: session(), ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192}
	if server.ListenAndServe() != nil {
		os.Exit(1)
	}
}
