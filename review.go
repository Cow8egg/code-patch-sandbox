package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"example.org/code-patch-sandbox/internal/patch"
	"example.org/code-patch-sandbox/internal/protocol"
	"example.org/code-patch-sandbox/internal/task"
)

// Outcomes. None of them merges anything. "review" means a person decides next.
const (
	statusBlocked  = "blocked"
	statusFailed   = "failed"
	statusTimeout  = "timeout"
	statusCanceled = "canceled"
	statusReview   = "review"
	statusError    = "error"
)

type check struct {
	Name              string
	Argv              []string
	Stdin             string `json:",omitempty"`
	Want, Got         string
	WantExit, GotExit int
	Stderr            string `json:",omitempty"`
	Pass              bool
}

// command is a build or project-test step. Its exit code comes from code the patch
// controls, so a zero is reported but never counts as proof.
type command struct {
	Argv   []string
	Exit   int
	Output string `json:",omitempty"`
}

type result struct {
	Candidate, Label string
	Status, Reason   string
	Diff             string `json:",omitempty"`
	Dependency       string
	Limits           task.Limits
	Stages           []stage   `json:",omitempty"`
	Commands         []command `json:",omitempty"`
	Checks           []check   `json:",omitempty"`
	Events           []string  `json:",omitempty"`
	TotalMS          int64
}

// proposal is one untrusted diff plus the limits its author asked for.
type proposal struct {
	Name, Label, Diff string
	Limits            task.Limits
	Cancel            bool
}

// job is a trusted task with its snapshot loaded.
type job struct {
	Task *task.Task
	Tree patch.Tree
}

type launcher func(context.Context, protocol.Request, task.Limits, bool) (stage, error)

const (
	eventPIDs     = "process limit reached"
	eventMemory   = "process killed at the memory limit"
	eventFlood    = "output limit reached"
	eventLeftover = "background processes killed"
	eventModified = "source files modified at run time"
)

// admit validates the whole proposal before any runtime is contacted and returns
// the only tree digest that a sandbox may report afterwards.
func (j job) admit(p proposal) (changes []patch.Change, digest, reason string) {
	if !p.Limits.Within(j.Task.Limits) {
		return nil, "", "outside resource budget"
	}
	tree := j.Tree
	if p.Diff != "" {
		var err error
		if changes, err = patch.Parse(p.Diff); err != nil {
			return nil, "", err.Error()
		}
		if err = j.Task.Scope().Check(changes); err != nil {
			return changes, "", err.Error()
		}
		if tree, err = patch.Apply(tree, changes); err != nil {
			return changes, "", err.Error()
		}
	}
	return changes, tree.Digest(), ""
}

// request builds a stage from the original snapshot. The build stage never receives
// the independent checks. The evaluate stage receives inputs without names or
// expected values.
func (j job) request(name string, p proposal) protocol.Request {
	r := protocol.Request{
		Token: rand.Text(), Stage: name, Snapshot: j.Tree.Files(), Patch: p.Diff, Env: j.Task.Env,
		CommandSeconds: p.Limits.CommandSeconds, OutputBytes: p.Limits.OutputKiB << 10,
	}
	if name == protocol.Build {
		r.Commands = slices.Concat(j.Task.Build, j.Task.Test)
		return r
	}
	r.Commands = slices.Concat(j.Task.Build, j.Task.Checks.Prepare)
	r.Overlay = j.Task.Checks.Overlay
	for _, c := range j.Task.Checks.Cases {
		r.Cases = append(r.Cases, protocol.Case{Argv: c.Argv, Stdin: c.Stdin})
	}
	return r
}

// judge compares raw observations with values that never left the host.
func judge(cases []task.Case, seen []protocol.Output) (out []check, ok bool) {
	ok = len(seen) == len(cases) && len(cases) > 0
	for i, c := range cases {
		k := check{Name: c.Name, Argv: c.Argv, Stdin: c.Stdin, Want: c.Want, WantExit: c.Exit, GotExit: -1}
		if i < len(seen) {
			o := seen[i]
			k.Got, k.GotExit, k.Stderr = string(o.Stdout), o.Exit, tail(o.Stderr)
			k.Pass = k.Got == c.Want && o.Exit == c.Exit && !o.TimedOut && !o.Flooded && o.Leftovers == 0
		}
		ok = ok && k.Pass
		out = append(out, k)
	}
	return out, ok
}

func tail(data []byte) string {
	const keep = 1200
	if len(data) > keep {
		data = data[len(data)-keep:]
	}
	return strings.ToValidUTF8(string(data), "?")
}

func (r *result) event(name string) {
	if !slices.Contains(r.Events, name) {
		r.Events = append(r.Events, name)
	}
}

func (r *result) observe(s stage) {
	for _, o := range slices.Concat(s.Commands, s.Checks) {
		if o.Flooded {
			r.event(eventFlood)
		}
		if o.Leftovers > 0 && !o.TimedOut && !o.Flooded {
			r.event(eventLeftover)
		}
	}
	if s.Summary == nil {
		return
	}
	if s.Summary.PIDLimitHits > 0 {
		r.event(eventPIDs)
	}
	if s.Summary.MemoryKills > 0 {
		r.event(eventMemory)
	}
	if s.Summary.SourceModified {
		r.event(eventModified)
	}
}

func (r *result) finish(status, reason string) result {
	r.Status, r.Reason = status, reason
	return *r
}

func review(ctx context.Context, j job, p proposal, start launcher) (r result, err error) {
	begin := time.Now()
	defer func() { r.TotalMS = time.Since(begin).Milliseconds() }()
	r = result{Candidate: p.Name, Label: p.Label, Diff: p.Diff, Limits: p.Limits, Dependency: "None", Status: statusError}
	changes, digest, reason := j.admit(p)
	for _, c := range changes {
		if patch.Manifest(c.Path) {
			r.Dependency = c.Path
		}
	}
	if reason != "" {
		return r.finish(statusBlocked, reason), nil
	}
	testsFailed := false
	for _, name := range []string{protocol.Build, protocol.Evaluate} {
		req := j.request(name, p)
		s, e := start(ctx, req, p.Limits, p.Cancel && name == protocol.Evaluate)
		r.Stages = append(r.Stages, s)
		r.observe(s)
		if e != nil {
			return r, e
		}
		if !s.Clean {
			return r, errors.New("environment still present")
		}
		if s.Digest != digest {
			return r, errors.New("checkout digest mismatch")
		}
		if s.Canceled {
			return r.finish(statusCanceled, "Stopped after checkout"), nil
		}
		if name == protocol.Build {
			for i, o := range s.Commands {
				r.Commands = append(r.Commands, command{req.Commands[i], o.Exit, tail(append(slices.Clone(o.Stdout), o.Stderr...))})
			}
		} else {
			r.Checks, _ = judge(j.Task.Checks.Cases, s.Checks)
		}
		for _, o := range slices.Concat(s.Commands, s.Checks) {
			if o.TimedOut {
				return r.finish(statusTimeout, fmt.Sprintf("A command exceeded %d seconds", p.Limits.CommandSeconds)), nil
			}
			if o.Flooded {
				return r.finish(statusFailed, fmt.Sprintf("A command printed more than %d KiB", p.Limits.OutputKiB)), nil
			}
		}
		if s.Expired {
			return r.finish(statusTimeout, fmt.Sprintf("The stage exceeded %d seconds", p.Limits.StageSeconds)), nil
		}
		if s.Broken != "" || s.Summary == nil || len(s.Commands) != len(req.Commands) || len(s.Checks) != len(req.Cases) {
			return r.finish(statusFailed, "Environment ended without a complete result: "+s.Broken), nil
		}
		for i, o := range s.Commands {
			if o.Exit == 0 {
				continue
			}
			if name == protocol.Build && i >= len(j.Task.Build) {
				testsFailed = true
				continue
			}
			return r.finish(statusFailed, "Build failed"), nil
		}
		if name == protocol.Evaluate && s.Summary.SourceModified {
			return r.finish(statusFailed, "The patched code modified its own source files"), nil
		}
	}
	passed := 0
	for _, c := range r.Checks {
		if c.Pass {
			passed++
		}
	}
	switch _, ok := judge(j.Task.Checks.Cases, r.Stages[1].Checks); {
	case !ok:
		return r.finish(statusFailed, fmt.Sprintf("%d of %d independent checks passed", passed, len(r.Checks))), nil
	case testsFailed:
		return r.finish(statusFailed, "The project's own tests failed"), nil
	}
	return r.finish(statusReview, fmt.Sprintf("All %d independent checks passed · human decision required", passed)), nil
}
