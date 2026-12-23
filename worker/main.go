// Command worker supervises one stage inside an ephemeral Linux sandbox.
//
// It rebuilds the approved tree, runs commands and reports what they printed. The
// patched code runs under the same user id, so nothing here trusts file ownership:
// the supervisor hides its own memory and descriptors, keeps commands on separate
// pipes and signs every frame with a token that the commands never see.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"time"

	"example.org/code-patch-sandbox/internal/patch"
	"example.org/code-patch-sandbox/internal/protocol"
)

// maxRequest bounds the snapshot, diff and drivers together, as encoded JSON.
const maxRequest = 48 << 20

type supervisor struct {
	self string // path to this binary, used as the command launcher
	dir  string // private writable directory
	req  protocol.Request
	out  *json.Encoder
	exec func(argv []string, stdin string) protocol.Output
}

func (s *supervisor) send(f protocol.Frame) error {
	f.Token = s.req.Token
	return s.out.Encode(f)
}

func (s *supervisor) path(parts ...string) string {
	return filepath.Join(append([]string{s.dir}, parts...)...)
}

// checkout rebuilds the tree from the original snapshot and re-reads it from disk.
func (s *supervisor) checkout() (patch.Tree, error) {
	tree, err := patch.NewTree(s.req.Snapshot)
	if err != nil {
		return nil, err
	}
	if s.req.Patch != "" {
		changes, e := patch.Parse(s.req.Patch)
		if e != nil {
			return nil, e
		}
		if tree, err = patch.Apply(tree, changes); err != nil {
			return nil, err
		}
	}
	if err = tree.Write(s.path("src")); err != nil {
		return nil, err
	}
	for _, name := range []string{"home", "tmp", "out"} {
		if err = os.Mkdir(s.path(name), 0700); err != nil {
			return nil, errors.New("environment was reused")
		}
	}
	return tree.Reread(s.path("src"))
}

func (s *supervisor) overlay() error {
	for _, f := range s.req.Overlay {
		name := s.path("src", filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return err
		}
		if err := os.RemoveAll(name); err != nil {
			return err
		}
		if err := patch.WriteNew(name, f.Data, 0600); err != nil {
			return err
		}
	}
	return nil
}

// stage runs one request. Anything the commands do is reported, never interpreted.
func (s *supervisor) stage(posture *protocol.Posture) error {
	tree, err := s.checkout()
	if err != nil {
		return err
	}
	digest := tree.Digest()
	s.req.Snapshot = nil
	debug.FreeOSMemory()
	if err = s.send(protocol.Frame{Kind: protocol.Ready, Digest: digest, Posture: posture}); err != nil {
		return err
	}
	stopped := false
	run := func(kind string, argv []string, stdin string) error {
		o := s.exec(argv, stdin)
		stopped = o.TimedOut || o.Flooded
		return s.send(protocol.Frame{Kind: kind, Output: &o})
	}
	if len(s.req.Commands) > 0 && s.req.Stage == protocol.Evaluate {
		if err = s.overlay(); err != nil {
			return err
		}
	}
	for _, argv := range s.req.Commands {
		if !stopped {
			if err = run(protocol.Command, argv, ""); err != nil {
				return err
			}
		}
	}
	for _, c := range s.req.Cases {
		if stopped {
			break
		}
		if err = s.overlay(); err != nil {
			return err
		}
		if err = run(protocol.Check, c.Argv, c.Stdin); err != nil {
			return err
		}
	}
	sum := counters()
	after, err := tree.Reread(s.path("src"))
	sum.SourceModified = err != nil || after.Digest() != digest
	return s.send(protocol.Frame{Kind: protocol.Done, Summary: &sum})
}

func readRequest(r io.Reader) (protocol.Request, error) {
	var req protocol.Request
	dec := json.NewDecoder(io.LimitReader(r, maxRequest))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return req, errors.New("invalid request")
	}
	if len(req.Token) < 20 || (req.Stage != protocol.Build && req.Stage != protocol.Evaluate) || req.CommandSeconds < 1 || req.OutputBytes < 1 {
		return req, errors.New("invalid request")
	}
	if req.Stage == protocol.Build && (len(req.Cases) > 0 || len(req.Overlay) > 0) {
		return req, errors.New("the build stage must not receive independent checks")
	}
	return req, nil
}

func main() {
	switch {
	case len(os.Args) > 2 && os.Args[1] == "exec":
		fmt.Fprintln(os.Stderr, launch(os.Args[2:]))
		os.Exit(127)
	case len(os.Args) == 2 && os.Args[1] == "serve":
		serve()
	case len(os.Args) == 2 && os.Args[1] == "run":
		if err := supervise(); err != nil {
			os.Exit(1)
		}
	default:
		os.Exit(2)
	}
}

func supervise() error {
	// Caught signals are drained, so patched code cannot stop its supervisor politely.
	// Children start with default handlers because caught signals reset on exec.
	signals := make(chan os.Signal, 16)
	signal.Notify(signals, syscall.SIGHUP, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGUSR1, syscall.SIGUSR2, syscall.SIGPIPE, syscall.SIGALRM)
	go func() {
		for range signals {
		}
	}()
	self, err := os.Executable()
	if err != nil {
		return err
	}
	s := supervisor{self: self, dir: "/work", out: json.NewEncoder(os.Stdout)}
	s.exec = s.command
	if err = hide(); err != nil {
		return err
	}
	if s.req, err = readRequest(os.Stdin); err != nil {
		return err
	}
	if err = os.Stdin.Close(); err != nil {
		return err
	}
	posture, err := inspectSelf()
	if err == nil {
		err = posture.unsafe(s.req)
	}
	if err == nil {
		err = closed("/tmp", "/dev/shm", "/var/tmp", "/run")
	}
	if err == nil && !s.req.Networkless {
		err = cutOff(net.JoinHostPort(os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")), 10*time.Second)
	}
	if err == nil {
		err = s.stage(&posture.Posture)
	}
	if err != nil {
		_ = s.send(protocol.Frame{Kind: protocol.Problem, Problem: err.Error()})
	}
	// The controller removes the environment after the last frame. Waiting here keeps
	// a remote attach from losing it, and the stage deadline still applies.
	time.Sleep(5 * time.Second)
	return err
}

type measured struct{ protocol.Posture }

// weak names the first isolation control that is missing.
func (m measured) weak(req protocol.Request) error {
	switch {
	case m.UID == 0:
		return errors.New("refusing to run as root")
	case m.Capabilities != "none":
		return errors.New("refusing to run with capabilities")
	case !m.NoNewPrivs:
		return errors.New("refusing to run without no-new-privileges")
	case req.HostKernel && !m.Seccomp:
		return errors.New("refusing to run without a seccomp filter")
	case !m.ReadOnlyRoot:
		return errors.New("refusing to run on a writable root filesystem")
	case req.Networkless && (len(m.Interfaces) > 1 || (len(m.Interfaces) == 1 && m.Interfaces[0] != "lo")):
		return errors.New("refusing to run with a network interface")
	}
	return nil
}

// unsafe refuses to start patched code without isolation or next to something worth
// stealing. It runs before the first command of every stage.
func (m measured) unsafe(req protocol.Request) error {
	if err := m.weak(req); err != nil {
		return err
	}
	for _, file := range []string{"/var/run/docker.sock", "/run/docker.sock", "/run/containerd/containerd.sock", "/var/run/secrets/kubernetes.io/serviceaccount/token"} {
		if _, err := os.Stat(file); err == nil {
			return errors.New("refusing to run next to a runtime socket or service account token")
		}
	}
	for _, key := range []string{"GOOGLE_APPLICATION_CREDENTIALS", "AWS_ACCESS_KEY_ID", "AZURE_CLIENT_SECRET", "GITHUB_TOKEN", "CI_JOB_TOKEN"} {
		if _, ok := os.LookupEnv(key); ok {
			return errors.New("refusing to run with credentials in the environment")
		}
	}
	return nil
}
