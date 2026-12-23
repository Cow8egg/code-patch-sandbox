package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"

	"example.org/code-patch-sandbox/internal/protocol"
	"example.org/code-patch-sandbox/internal/task"
)

// cloudProbe sends the bundled shipping task through the same reviewer and host
// checks as every local run. Only the baseline and the correct repair are allowed,
// because this probe demonstrates a provider path and not hostile-code containment.
func cloudProbe(ctx context.Context, root string, args []string) error {
	if len(args) < 2 || args[0] != "--accept-charges" || (args[1] != "gke" && args[1] != "azure") {
		return usage("see cloud/README.md for the explicit paid probe")
	}
	t, err := task.Load(filepath.Join(root, "tasks/shipping/task.json"))
	if err == nil {
		err = t.Prepare(ctx)
	}
	if err != nil {
		return err
	}
	tree, err := t.Snapshot(ctx)
	if err != nil {
		return err
	}
	suite, err := t.Suite()
	if err != nil {
		return err
	}
	start := func(parent context.Context, req protocol.Request, _ task.Limits, _ bool) (stage, error) {
		s := stage{Name: req.Stage}
		req.HostKernel = false // both providers interpose their own kernel or hypervisor
		data, _ := json.Marshal(req)
		c, cancel := context.WithTimeout(parent, 7*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(c, "python3", append([]string{"-I", filepath.Join(root, "cloud/probe.py")}, args...)...)
		cmd.Stdin = bytes.NewReader(data)
		cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
		cmd.WaitDelay = 100 * time.Second
		out, err := cmd.Output()
		first, frames, _ := bytes.Cut(out, []byte("\n"))
		if regexp.MustCompile(`^Probe review-[0-9a-f]{20}$`).Match(first) {
			fmt.Println(string(first))
		}
		if err != nil {
			return s, errors.New("provider failed, check cleanup using the probe name")
		}
		if err = s.collect(bytes.NewReader(frames), req, func() error { return nil }); err != nil {
			return s, err
		}
		s.Clean = true
		return s, nil
	}
	for _, c := range suite {
		if c.Name != "baseline" && c.Name != "repair" {
			continue
		}
		p := proposal{Name: c.Name, Label: c.Label, Limits: t.Limits}
		if c.Patch != "" {
			if p.Diff, err = t.ReadPatch(c.Patch); err != nil {
				return err
			}
		}
		r, err := review(ctx, job{t, tree}, p, start)
		if err != nil {
			return err
		}
		if why := unexpected(c, r, false); why != "" {
			return errors.New("unexpected remote result")
		}
		fmt.Println(c.Name, r.Status, r.TotalMS, "ms")
	}
	return nil
}
