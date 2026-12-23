// Command sandbox reviews trusted synthetic patches. It never writes to a repository.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"example.org/code-patch-sandbox/internal/shipping"
)

//go:embed index.html
var page string

type report struct {
	Backend, Provider, Snapshot string
	Task                        task
	Results                     []result
}

func dashboard(ctx context.Context, data []byte) error {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		_, _ = io.WriteString(w, page)
	})
	mux.HandleFunc("GET /report", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	})
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != l.Addr().String() {
			http.Error(w, "invalid origin", 403)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	}), ReadTimeout: 4 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); _ = server.Close() }()
	fmt.Printf("Review at http://%s/ · stop with Ctrl+C\n", l.Addr())
	if err = server.Serve(l); err == http.ErrServerClosed {
		return nil
	}
	return err
}

func expected(r result) bool {
	if r.Candidate == "" || r.Status == "" {
		return false
	}
	return r.Status == map[string]string{"baseline": "failed", "partial": "failed", "repair": "review", "test-edit": "blocked", "workflow": "blocked", "oversize": "blocked", "dependency": "blocked", "timeout": "timeout", "cancel": "canceled"}[r.Candidate]
}

func execute(ctx context.Context) error {
	var env environment
	var serve, scope, paid bool
	var allow string
	var provider, only, dir string
	flag.BoolVar(&serve, "serve", false, "serve the saved local report read-only")
	flag.StringVar(&env.Image, "image", "", "disposable worker image")
	flag.StringVar(&env.Cluster, "cluster", "", "disposable kind cluster")
	flag.StringVar(&env.Config, "config", "", "private kind configuration")
	flag.StringVar(&provider, "provider", "", "match an automation or pull-request canonical patch from stdin")
	flag.StringVar(&only, "case", "", "review one named fixture")
	flag.StringVar(&dir, "out", ".review", "private report directory")
	flag.BoolVar(&scope, "inspect", false, "check Git diff paths and line counts from stdin")
	flag.StringVar(&allow, "allow", "", "allowed relative directory for inspect")
	flag.BoolVar(&paid, "cloud", false, "paid synthetic smoke only, see cloud/README.md")
	flag.Parse()
	if paid && env.Image == "" && !serve && !scope {
		return cloudProbe(ctx, flag.Args())
	}
	if flag.NArg() != 0 {
		return fmt.Errorf("unexpected arguments")
	}
	if scope {
		return inspectReport(os.Stdin, allow)
	}
	path := filepath.Join(dir, "report.json")
	if serve {
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("run the demo before opening review")
		}
		return dashboard(ctx, data)
	}
	if !strings.HasPrefix(env.Image, "review-local:patch-") || (env.Cluster != "" && (!strings.HasPrefix(env.Cluster, "patch-") || env.Config == "")) {
		return fmt.Errorf("use bash run demo or bash run kind")
	}
	summary := report{Backend: "Docker", Provider: "Bundled fixtures", Task: standard, Snapshot: shipping.Digest(standard.Snapshot)}
	if env.Cluster != "" {
		summary.Backend = "Kubernetes · kind"
	}
	cases := fixtures(standard)
	if provider != "" {
		if provider != "automation" && provider != "pull-request" {
			return fmt.Errorf("expected automation or pull-request")
		}
		data, err := io.ReadAll(io.LimitReader(os.Stdin, 4097))
		if err != nil || len(data) > 4096 {
			return fmt.Errorf("invalid export size")
		}
		c, err := matchImport(string(data))
		if err != nil {
			return err
		}
		cases = []candidate{c}
		summary.Provider = provider + " · declared export, origin unverified"
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	for _, candidate := range cases {
		if only != "" && candidate.Name != only {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r, err := review(ctx, standard, candidate, env.launch)
		if err != nil {
			return fmt.Errorf("%s: %w", candidate.Name, err)
		}
		fmt.Printf("%-12s %-9s %5d ms  %s\n", r.Candidate, r.Status, r.TotalMS, r.Reason)
		if !expected(r) {
			return fmt.Errorf("unexpected verdict for %s", r.Candidate)
		}
		summary.Results = append(summary.Results, r)
	}
	if len(summary.Results) == 0 {
		return fmt.Errorf("unknown fixture")
	}
	data, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".report-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(data)
	if closeErr := temp.Close(); err != nil || closeErr != nil {
		return fmt.Errorf("could not write report")
	}
	if err = os.Rename(temp.Name(), path); err != nil {
		return err
	}
	if provider != "" && summary.Results[0].Status != "review" {
		return fmt.Errorf("candidate failed independent checks")
	}
	fmt.Println("All expected outcomes confirmed · no merge performed")
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := execute(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
