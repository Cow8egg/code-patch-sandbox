// Package protocol is the private message format between controller and worker.
// It carries inputs and observations. Expected values must never appear here.
package protocol

import "example.org/code-patch-sandbox/internal/patch"

// Stages. Each runs in its own environment, which is removed before the next starts.
const (
	Build    = "build"
	Evaluate = "evaluate"
)

// Case is one independent check as the sandbox sees it: how to run it, not what it
// should print. Names are withheld too, because a name can hint at the answer.
type Case struct {
	Argv  []string
	Stdin string `json:",omitempty"`
}

// Request starts one stage from the original snapshot plus the admitted diff.
type Request struct {
	Token          string // must be repeated in every frame, never shown to the patch
	Stage          string
	Snapshot       []patch.File
	Patch          string
	Env            map[string]string
	Commands       [][]string
	Overlay        []patch.File // host-owned drivers, written just before each case
	Cases          []Case
	CommandSeconds int
	OutputBytes    int
	Networkless    bool // only a loopback interface may exist
	HostKernel     bool // the host kernel's seccomp filter must be visible
}

// Posture is what the supervisor measured before any patched code started.
type Posture struct {
	UID          int
	Capabilities string
	NoNewPrivs   bool
	Seccomp      bool
	ReadOnlyRoot bool
	Interfaces   []string
	Kernel       string
}

// Output is one finished command. All of its bytes are attributed to the patch.
type Output struct {
	Exit           int
	Stdout, Stderr []byte
	TimedOut       bool
	Flooded        bool // stopped for exceeding the output budget
	Leftovers      int  // processes that outlived the command and were killed
	ElapsedMS      int64
}

// Frame kinds.
const (
	Ready   = "ready"
	Command = "command"
	Check   = "check"
	Done    = "done"
	Problem = "problem"
)

// Frame is one line on the worker's standard output.
type Frame struct {
	Token, Kind string
	Digest      string   `json:",omitempty"`
	Posture     *Posture `json:",omitempty"`
	Output      *Output  `json:",omitempty"`
	Summary     *Summary `json:",omitempty"`
	Problem     string   `json:",omitempty"`
}

// Summary closes a stage. Counters come from the environment's own cgroup.
type Summary struct {
	CPUSeconds     float64
	PIDLimitHits   int64
	MemoryKills    int64
	PeakMemoryMiB  int64
	SourceModified bool
}
