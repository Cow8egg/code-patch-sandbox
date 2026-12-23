package main

import (
	"context"
	"fmt"
	"time"

	"example.org/code-patch-sandbox/internal/shipping"
)

type check struct {
	Cents     int
	Want, Got string
}
type result struct {
	Candidate  string
	Status     string
	Reason     string
	Diff       string
	Dependency string
	Limits     budget
	Stages     []stage
	Tests      []check
	TotalMS    int64
}

type launcher func(context.Context, shipping.Request, budget, bool) (stage, error)

// evaluate keeps expected results on the controller, independent of both checkouts.
func evaluate(values []string) ([]check, bool) {
	suite := []check{{0, "4.90", ""}, {4999, "4.90", ""}, {5000, "FREE", ""}, {5001, "FREE", ""}, {999999, "FREE", ""}}
	if len(values) != len(suite) {
		return suite, false
	}
	ok := true
	for i, v := range values {
		suite[i].Got = v
		if v != suite[i].Want {
			ok = false
		}
	}
	return suite, ok
}

func review(ctx context.Context, t task, c candidate, start launcher) (r result, err error) {
	begin := time.Now()
	defer func() { r.TotalMS = time.Since(begin).Milliseconds() }()
	r = result{Candidate: c.Name, Diff: diff(c.Changes), Limits: c.Limits, Dependency: "None", Status: "error"}
	for _, change := range c.Changes {
		if change.Path == "go.mod" {
			r.Dependency = "Go toolchain 1.27.5 → 1.28"
		}
	}
	patch, reason := admit(t, c)
	if reason != "" {
		r.Status = "blocked"
		r.Reason = reason
		return r, nil
	}
	suite, _ := evaluate(nil)
	inputs := make([]int, len(suite))
	for i, x := range suite {
		inputs[i] = x.Cents
	}
	for _, phase := range []string{"edit", "evaluate"} {
		req := shipping.Request{Source: t.Snapshot, Patch: patch, Phase: phase}
		if phase == "evaluate" {
			req.Inputs = inputs
		}
		s, e := start(ctx, req, c.Limits, c.Cancel && phase == "evaluate")
		r.Stages = append(r.Stages, s)
		if e != nil {
			return r, e
		}
		if !s.Clean {
			return r, fmt.Errorf("environment still present")
		}
		if s.Data.Canceled && phase == "evaluate" && c.Cancel {
			r.Status = "canceled"
			r.Reason = "Stopped after checkout"
			return r, nil
		}
		if s.Data.Hash != shipping.Digest(patch) {
			return r, fmt.Errorf("checkout hash mismatch")
		}
		if s.Data.TimedOut && phase == "evaluate" {
			r.Status = "timeout"
			r.Reason = "Evaluation exceeded 3 seconds"
			return r, nil
		}
		if phase == "edit" {
			continue
		}
		var ok bool
		r.Tests, ok = evaluate(s.Data.Values)
		if ok {
			r.Status = "review"
			r.Reason = "All checks passed · human decision required"
		} else {
			r.Status = "failed"
			r.Reason = "Shipping fee differs from policy"
		}
	}
	return r, nil
}
