package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"time"

	"example.org/code-patch-sandbox/internal/shipping"
)

// cloudProbe reuses the same host oracle. Provider responses never reach a
// published report. The external adapter prints a synthetic cleanup handle.
func cloudProbe(ctx context.Context, args []string) error {
	if len(args) < 2 || args[0] != "--accept-charges" || (args[1] != "gke" && args[1] != "azure") {
		return fmt.Errorf("see cloud/README.md for the explicit paid probe")
	}
	start := func(parent context.Context, req shipping.Request, _ budget, _ bool) (stage, error) {
		s := stage{Name: req.Phase}
		data, _ := json.Marshal(req)
		c, cancel := context.WithTimeout(parent, 7*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(c, "python3", append([]string{"-I", "cloud/probe.py"}, args...)...)
		cmd.Stdin = bytes.NewReader(data)
		cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
		cmd.WaitDelay = 100 * time.Second
		out, err := cmd.Output()
		first, result, _ := bytes.Cut(out, []byte("\n"))
		if regexp.MustCompile(`^Probe review-[0-9a-f]{20}$`).Match(first) {
			fmt.Println(string(first))
		}
		if err != nil || json.Unmarshal(result, &s.Data) != nil {
			return s, fmt.Errorf("provider failed, check cleanup using the probe name")
		}
		s.Clean = true
		return s, nil
	}
	for _, c := range fixtures(standard) {
		if c.Name != "baseline" && c.Name != "repair" {
			continue
		}
		r, err := review(ctx, standard, c, start)
		if err != nil {
			return err
		}
		if !expected(r) {
			return fmt.Errorf("unexpected remote result")
		}
		fmt.Println(c.Name, r.Status, r.TotalMS, "ms")
	}
	return nil
}
