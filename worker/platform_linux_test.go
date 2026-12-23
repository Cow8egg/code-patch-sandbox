package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"example.org/code-patch-sandbox/internal/protocol"
)

// These tests signal every process they can see, so they only run as process 1 of
// a disposable container. ci/worker.sh starts one and fails if any is skipped.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "exec" {
		fmt.Fprintln(os.Stderr, launch(os.Args[2:]))
		os.Exit(127)
	}
	if len(os.Args) > 2 && os.Args[1] == "act" {
		act(os.Args[2])
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func act(role string) {
	switch role {
	case "orphan":
		for range 3 {
			c := exec.Command(os.Args[0], "act", "sleep")
			c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if c.Start() != nil {
				os.Exit(9)
			}
		}
		time.Sleep(100 * time.Millisecond)
		fmt.Print("done")
	case "sleep":
		time.Sleep(time.Minute)
	case "flood":
		for {
			fmt.Print(strings.Repeat("x", 4096))
		}
	case "spy":
		parent := os.Getppid()
		for _, name := range []string{"fd/1", "mem", "environ"} {
			flag := os.O_RDONLY
			if name != "environ" {
				flag = os.O_RDWR
			}
			if f, err := os.OpenFile(fmt.Sprintf("/proc/%d/%s", parent, name), flag, 0); err == nil {
				f.Close()
				fmt.Print("open:" + name)
			}
		}
		if syscall.PtraceAttach(parent) == nil {
			fmt.Print("traced")
		}
		fmt.Print("end")
	case "limits":
		var core, files, queue syscall.Rlimit
		_ = syscall.Getrlimit(syscall.RLIMIT_CORE, &core)
		_ = syscall.Getrlimit(syscall.RLIMIT_NOFILE, &files)
		_ = syscall.Getrlimit(rlimitMessageQueue, &queue)
		score, _ := os.ReadFile("/proc/self/oom_score_adj")
		fmt.Print(core.Max, files.Max, queue.Max, " ", strings.TrimSpace(string(score)), " ", os.Getenv("OUTSIDE"))
	}
}

func contained(t *testing.T) *supervisor {
	t.Helper()
	if os.Getpid() != 1 {
		t.Skip("needs its own PID namespace, run ci/worker.sh")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err = hide(); err != nil {
		t.Fatal(err)
	}
	s := &supervisor{self: self, dir: t.TempDir(), req: protocol.Request{CommandSeconds: 2, OutputBytes: 1024}}
	if err = os.Mkdir(s.path("src"), 0700); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *supervisor) act(role string) protocol.Output {
	return s.command([]string{s.self, "act", role}, "")
}

func TestLinuxSweepsOrphans(t *testing.T) {
	s := contained(t)
	if o := s.act("orphan"); o.Leftovers != 3 || o.Exit != 0 || string(o.Stdout) != "done" {
		t.Fatal(o.Leftovers, o.Exit, string(o.Stdout))
	}
	if o := s.act("limits"); o.Leftovers != 0 {
		t.Fatal("processes crossed into the next command")
	}
}

func TestLinuxStopsRunaways(t *testing.T) {
	s := contained(t)
	if o := s.act("sleep"); !o.TimedOut || o.ElapsedMS > 4000 {
		t.Fatal("clock", o.ElapsedMS)
	}
	if o := s.act("flood"); !o.Flooded || len(o.Stdout) != 1024 || o.TimedOut {
		t.Fatal("flood", len(o.Stdout))
	}
}

func TestLinuxSupervisorIsHidden(t *testing.T) {
	if o := contained(t).act("spy"); string(o.Stdout) != "end" {
		t.Fatal(string(o.Stdout))
	}
}

func TestLinuxCommandLimits(t *testing.T) {
	s := contained(t)
	t.Setenv("OUTSIDE", "leaked")
	if o := s.act("limits"); string(o.Stdout) != "0 1024 0 1000 " {
		t.Fatalf("%q", o.Stdout)
	}
	if o := s.command([]string{"/missing"}, ""); o.Exit != 127 {
		t.Fatal(o.Exit)
	}
}

func TestLinuxMeasuresPosture(t *testing.T) {
	contained(t)
	m, err := inspectSelf()
	if err != nil {
		t.Fatal(err)
	}
	if err = m.unsafe(protocol.Request{Networkless: true, HostKernel: true}); err != nil {
		t.Fatal(err)
	}
	if c := counters(); c.CPUSeconds <= 0 {
		t.Fatal("no resource counters")
	}
}
