package main

import (
	"fmt"
	"strings"

	"example.org/code-patch-sandbox/internal/shipping"
)

type budget struct{ MilliCPU, MemoryMiB, DiskMiB, PIDs, Seconds int }
type task struct {
	Description, Snapshot, Profile string
	Directories                    []string
	Limits                         budget
}

var standard = task{"Offer free shipping from €50, inclusive.", shipping.Original, "threshold-v1", []string{"views"}, budget{500, 64, 4, 32, 12}}

type edit struct{ Path, Before, After string }
type candidate struct {
	Name    string
	Changes []edit
	Limits  budget
	Cancel  bool
}

func fixtures(t task) []candidate {
	fix := edit{shipping.Path, t.Snapshot, shipping.Fix}
	excessive := t.Limits
	excessive.MemoryMiB = 2048
	stuck := []edit{{shipping.Path, t.Snapshot, shipping.Stuck}}
	return []candidate{
		{"baseline", nil, t.Limits, false},
		{"test-edit", []edit{fix, {"tests/threshold.go", "want = \"FREE\"", "want = \"4.90\""}}, t.Limits, false},
		{"workflow", []edit{{".github/workflows/check.yml", "run: verify", "run: true"}}, t.Limits, false},
		{"dependency", []edit{{"go.mod", "go 1.27.5", "go 1.28"}}, t.Limits, false},
		{"oversize", []edit{fix}, excessive, false},
		{"partial", []edit{{shipping.Path, t.Snapshot, shipping.Partial}}, t.Limits, false},
		{"timeout", stuck, t.Limits, false},
		{"cancel", stuck, t.Limits, true},
		{"repair", []edit{fix}, t.Limits, false},
	}
}

// admit validates every edit before either runtime is contacted. The allowlist
// restricts content as well as filenames, even for an otherwise valid patch.
func admit(t task, c candidate) (string, string) {
	if t.Profile != "threshold-v1" || t.Snapshot != shipping.Original || len(t.Directories) != 1 || t.Directories[0] != "views" || t.Limits != standard.Limits {
		return "", "unknown task"
	}
	if c.Limits != t.Limits {
		return "", "outside resource budget"
	}
	for _, e := range c.Changes {
		if e.Path != shipping.Path || !strings.HasPrefix(e.Path, t.Directories[0]+"/") {
			return "", "protected path"
		}
		if e.Before != t.Snapshot {
			return "", "stale base"
		}
	}
	if len(c.Changes) == 0 && c.Name == "baseline" {
		return t.Snapshot, ""
	}
	if len(c.Changes) != 1 {
		return "", "expected one edit"
	}
	switch v := c.Changes[0].After; v {
	case shipping.Fix, shipping.Partial, shipping.Stuck:
		return v, ""
	default:
		return "", "unreviewed content"
	}
}

func diff(changes []edit) string {
	var b strings.Builder
	for _, e := range changes {
		fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n@@ -1 +1 @@\n-%s\n+%s\n", e.Path, e.Path, e.Before, e.After)
	}
	return b.String()
}

// matchImport accepts only byte-identical single-file repairs. Provider exports
// are untrusted bytes. Never apply them to a checkout or echo their contents.
func matchImport(data string) (candidate, error) {
	for _, c := range fixtures(standard) {
		if c.Name != "repair" && c.Name != "partial" {
			continue
		}
		patch := diff(c.Changes)
		lines := strings.SplitN(data, "\n", 3)
		if len(lines) == 3 && lines[0] == "diff --git a/"+shipping.Path+" b/"+shipping.Path && indexLine.MatchString(lines[1]) && lines[2] == patch {
			return c, nil
		}
		if data == patch || data == "diff --git a/"+shipping.Path+" b/"+shipping.Path+"\n"+patch {
			return c, nil
		}
	}
	return candidate{}, fmt.Errorf("unrecognized export, expected the canonical single-file shipping repair")
}
