package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"example.org/code-patch-sandbox/internal/patch"
	"example.org/code-patch-sandbox/internal/protocol"
)

// A cloud session accepts one bounded replay of the bundled template project. It must
// never become a remote command endpoint, so only the fixed renderer can run.
func replayable(req protocol.Request) bool {
	if len(req.Commands) > 0 || len(req.Overlay) > 0 || len(req.Env) > 0 || len(req.Cases) > 16 || len(req.Patch) > 4096 || req.CommandSeconds > 3 {
		return false
	}
	for _, c := range req.Cases {
		if len(c.Argv) != 3 || c.Argv[0] != "/render" || !patch.ValidDirectory(c.Argv[1]) || c.Stdin != "" {
			return false
		}
	}
	return true
}

func session(run func(*supervisor) func([]string, string) protocol.Output) http.Handler {
	var used atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	mux.HandleFunc("POST /observe", func(w http.ResponseWriter, r *http.Request) {
		req, err := readRequest(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil || !replayable(req) {
			http.Error(w, "invalid request", 400)
			return
		}
		if !used.CompareAndSwap(false, true) {
			http.Error(w, "spent session", 409)
			return
		}
		parent, err := os.MkdirTemp("", "checkout")
		if err != nil {
			http.Error(w, "checkout unavailable", 500)
			return
		}
		defer os.RemoveAll(parent)
		var out bytes.Buffer
		s := &supervisor{self: "/worker", dir: filepath.Clean(parent), req: req, out: json.NewEncoder(&out)}
		s.exec = run(s)
		if err = s.stage(nil); err != nil {
			http.Error(w, "invalid fixture", 400)
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write(out.Bytes())
	})
	return mux
}

func serve() {
	if os.Geteuid() == 0 || hide() != nil {
		os.Exit(2)
	}
	handler := session(func(s *supervisor) func([]string, string) protocol.Output { return s.command })
	server := &http.Server{Addr: ":8080", Handler: handler, ReadTimeout: 5 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192}
	if server.ListenAndServe() != nil {
		os.Exit(1)
	}
}
