package main

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"example.org/code-patch-sandbox/internal/patch"
	"example.org/code-patch-sandbox/internal/protocol"
)

func TestRefusesWeakSandbox(t *testing.T) {
	safe := measured{protocol.Posture{UID: 65532, Capabilities: "none", NoNewPrivs: true, Seccomp: true, ReadOnlyRoot: true, Interfaces: []string{"lo"}}}
	req := protocol.Request{Networkless: true, HostKernel: true}
	if err := safe.weak(req); err != nil {
		t.Fatal(err)
	}
	for name, weaken := range map[string]func(*measured){
		"root":         func(m *measured) { m.UID = 0 },
		"capabilities": func(m *measured) { m.Capabilities = "400" },
		"privileges":   func(m *measured) { m.NoNewPrivs = false },
		"seccomp":      func(m *measured) { m.Seccomp = false },
		"root disk":    func(m *measured) { m.ReadOnlyRoot = false },
		"network":      func(m *measured) { m.Interfaces = []string{"lo", "eth0"} },
	} {
		m := safe
		weaken(&m)
		if m.weak(req) == nil || m.unsafe(req) == nil {
			t.Error("accepted", name)
		}
	}
	t.Setenv("GITHUB_TOKEN", "synthetic")
	if safe.unsafe(req) == nil {
		t.Error("accepted a credential")
	}
}

func TestPreflightMeasuresPathsAndNetwork(t *testing.T) {
	open, locked := t.TempDir(), t.TempDir()
	if err := os.Chmod(locked, 0500); err != nil {
		t.Fatal(err)
	}
	if err := closed(locked, filepath.Join(locked, "missing")); err != nil {
		t.Error(err)
	}
	if closed(locked, open) == nil {
		t.Error("writable directory accepted")
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	target := l.Addr().String()
	if cutOff(target, time.Second) == nil {
		t.Error("reachable listener accepted")
	}
	// The policy arrives late: patched code must wait for it.
	time.AfterFunc(300*time.Millisecond, func() { l.Close() })
	begin := time.Now()
	if err = cutOff(target, 5*time.Second); err != nil || time.Since(begin) < 300*time.Millisecond {
		t.Error("did not wait for the policy", err)
	}
	if cutOff(":", time.Second) == nil {
		t.Error("unverifiable network accepted")
	}
}

func TestStageReportsWithoutJudging(t *testing.T) {
	req := replay()
	req.Overlay = []patch.File{{Path: "checks/driver", Mode: "100644", Data: []byte("driver")}}
	req.Commands = [][]string{{"compile"}}
	req.Cases = append(req.Cases, req.Cases[0])
	for name, tc := range map[string]struct {
		attack   func(s *supervisor)
		modified bool
	}{
		"clean":  {func(*supervisor) {}, false},
		"source": {func(s *supervisor) { os.WriteFile(s.path("src/views/fee.tmpl"), []byte("old\n"), 0600) }, true},
		// The driver is restored before every case, even if it was replaced by a link.
		"driver": {func(s *supervisor) {
			os.Remove(s.path("src/checks/driver"))
			os.Symlink(s.path("src/views/fee.tmpl"), s.path("src/checks/driver"))
		}, false},
	} {
		var out bytes.Buffer
		s := &supervisor{dir: t.TempDir(), req: req, out: json.NewEncoder(&out)}
		s.exec = func(argv []string, _ string) protocol.Output {
			driver, _ := os.ReadFile(s.path("src/checks/driver"))
			tc.attack(s)
			return protocol.Output{Stdout: driver}
		}
		if err := s.stage(nil); err != nil {
			t.Fatal(name, err)
		}
		if s.stage(nil) == nil {
			t.Error("environment reused")
		}
		var frames []protocol.Frame
		for dec := json.NewDecoder(&out); dec.More(); {
			var f protocol.Frame
			if err := dec.Decode(&f); err != nil {
				t.Fatal(err)
			}
			if f.Token != req.Token {
				t.Fatal("unsigned frame")
			}
			frames = append(frames, f)
		}
		if len(frames) != 5 || frames[4].Summary == nil || frames[4].Summary.SourceModified != tc.modified {
			t.Fatal(name, "summary")
		}
		for _, f := range frames[1:4] {
			if string(f.Output.Stdout) != "driver" {
				t.Error(name, "driver not restored")
			}
		}
	}
}

func TestStopsAfterRunawayCommand(t *testing.T) {
	req := replay()
	req.Cases = append(req.Cases, req.Cases[0])
	runs := 0
	s := &supervisor{dir: t.TempDir(), req: req, out: json.NewEncoder(&bytes.Buffer{})}
	s.exec = func([]string, string) protocol.Output { runs++; return protocol.Output{TimedOut: true} }
	if err := s.stage(nil); err != nil || runs != 1 {
		t.Fatal(runs, err)
	}
}

func TestRequestValidation(t *testing.T) {
	encode := func(change func(*protocol.Request)) *bytes.Reader {
		r := replay()
		change(&r)
		data, _ := json.Marshal(r)
		return bytes.NewReader(data)
	}
	if _, err := readRequest(encode(func(*protocol.Request) {})); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*protocol.Request){
		"stage":           func(r *protocol.Request) { r.Stage = "merge" },
		"token":           func(r *protocol.Request) { r.Token = "short" },
		"clock":           func(r *protocol.Request) { r.CommandSeconds = 0 },
		"checks in build": func(r *protocol.Request) { r.Stage = protocol.Build },
	} {
		if _, err := readRequest(encode(change)); err == nil {
			t.Error("accepted", name)
		}
	}
	if _, err := readRequest(strings.NewReader(`{"Expected":"x"}`)); err == nil {
		t.Error("unknown field")
	}
}

func TestCommandsNeedPrivateNamespace(t *testing.T) {
	if confined() {
		t.Skip("running inside a sandbox")
	}
	s := &supervisor{self: "/bin/echo", dir: t.TempDir(), req: replay()}
	if err := os.Mkdir(filepath.Join(s.dir, "src"), 0700); err != nil {
		t.Fatal(err)
	}
	if o := s.command([]string{"echo"}, ""); o.Exit != 127 || len(o.Stdout) != 0 {
		t.Fatal("ran patched code outside a sandbox")
	}
}
