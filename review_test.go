package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"example.org/code-patch-sandbox/internal/shipping"
)

func sample(name string) candidate {
	for _, c := range fixtures(standard) {
		if c.Name == name {
			return c
		}
	}
	panic("fixture missing")
}

func TestProtectedBeforeLaunch(t *testing.T) {
	for _, name := range []string{"test-edit", "workflow", "dependency", "oversize"} {
		r, err := review(t.Context(), standard, sample(name), func(context.Context, shipping.Request, budget, bool) (stage, error) {
			t.Fatal("launched rejected candidate")
			return stage{}, nil
		})
		if err != nil || r.Status != "blocked" {
			t.Fatalf("expected block for %s", name)
		}
	}
	for _, path := range []string{"views/../tests/ok", "/views/shipping.tmpl", "views/shipping.tmpl\x00", "VIEWS/shipping.tmpl", "views/other.tmpl"} {
		c := sample("repair")
		c.Changes[0].Path = path
		if _, why := admit(standard, c); why != "protected path" {
			t.Error("allowed unexpected path")
		}
	}
	for _, mutate := range []func(*candidate){
		func(c *candidate) { c.Changes[0].Before = "stale" },
		func(c *candidate) { c.Changes[0].After = "unrecognized" },
		func(c *candidate) { c.Changes = append(c.Changes, c.Changes[0]) },
		func(c *candidate) { c.Limits.Seconds = 0 },
	} {
		c := sample("repair")
		mutate(&c)
		if _, why := admit(standard, c); why == "" {
			t.Error("allowed malformed request")
		}
	}
}

func TestHostOracle(t *testing.T) {
	for _, name := range []string{"baseline", "partial", "repair"} {
		var phases []string
		r, err := review(t.Context(), standard, sample(name), func(_ context.Context, req shipping.Request, _ budget, _ bool) (stage, error) {
			phases = append(phases, req.Phase)
			if req.Phase == "edit" && req.Inputs != nil {
				t.Fatal("editable stage got test cases")
			}
			if req.Source != shipping.Original {
				t.Fatal("reused edited snapshot")
			}
			values, err := shipping.Observe(req.Patch, req.Inputs)
			return stage{Clean: true, Data: shipping.Reply{Hash: shipping.Digest(req.Patch), Values: values}}, err
		})
		if err != nil || strings.Join(phases, "/") != "edit/evaluate" || !expected(r) || len(r.Tests) != 5 {
			t.Fatal(name, r, err)
		}
		if r.Tests[2].Cents != 5000 || r.Tests[2].Want != "FREE" || r.Tests[1].Want != "4.90" {
			t.Fatal("threshold")
		}
	}
	if _, ok := evaluate([]string{"4.90", "4.90", "FREE", "FREE", "FREE", "FREE"}); ok {
		t.Fatal("extra output")
	}
}

func TestBadEvidence(t *testing.T) {
	for _, mode := range []string{"dirty", "hash", "runtime"} {
		n := 0
		_, err := review(t.Context(), standard, sample("repair"), func(_ context.Context, req shipping.Request, _ budget, _ bool) (stage, error) {
			n++
			s := stage{Clean: true, Data: shipping.Reply{Hash: shipping.Digest(req.Patch)}}
			switch mode {
			case "dirty":
				s.Clean = false
			case "hash":
				s.Data.Hash = "tampered"
			case "runtime":
				return s, fmt.Errorf("offline")
			}
			return s, nil
		})
		if err == nil || n != 1 {
			t.Fatal(mode)
		}
	}
}

func TestRuntimeGuards(t *testing.T) {
	args := strings.Join(dockerArgs("image", "id", "fixture", standard.Limits), " ")
	for _, s := range []string{"--network=none", "--ipc=none", "--cap-drop=ALL", "--read-only", "--security-opt=no-new-privileges", "--pids-limit=32", "--memory=64m", "--cpus=0.500", "size=4m", "--user=65532:65532"} {
		if !strings.Contains(args, s) {
			t.Error("missing", s)
		}
	}
	var raw object
	data := pod("test", "id", "fixture", standard.Limits)
	if json.Unmarshal(data, &raw) != nil {
		t.Fatal("invalid pod")
	}
	for _, s := range []string{`"automountServiceAccountToken":false`, `"activeDeadlineSeconds":12`, `"readOnlyRootFilesystem":true`, `"drop":["ALL"]`, `"type":"RuntimeDefault"`, `"allowPrivilegeEscalation":false`, `"medium":"Memory"`, `"sizeLimit":"4Mi"`, `"imagePullPolicy":"Never"`} {
		if !strings.Contains(string(data), s) {
			t.Error("missing", s)
		}
	}
	for _, s := range []string{"hostPath", "hostNetwork", "secretRef", "envFrom", "privileged"} {
		if strings.Contains(string(data), s) {
			t.Error("unsafe field", s)
		}
	}
}

func TestScopeAndImports(t *testing.T) {
	patch := diff(sample("repair").Changes)
	git := "diff --git a/views/shipping.tmpl b/views/shipping.tmpl\nindex 12345..abcde 100644\n" + patch
	for _, valid := range []string{patch, git} {
		c, err := matchImport(valid)
		if err != nil || c.Name != "repair" {
			t.Fatal(err)
		}
	}
	if c, e := inspect(strings.NewReader(git), "views"); e != nil || c != (counts{1, 1, 1}) {
		t.Fatal(e)
	}
	for _, bad := range []string{git + git, git + "trailing\n", strings.ReplaceAll(git, "views/", "views/../"), strings.ReplaceAll(git, "views/", "docs/"), strings.ReplaceAll(git, "views/", "tests/"), strings.ReplaceAll(git, "views/", "views/tests/"), strings.ReplaceAll(git, "shipping.tmpl", "go.mod"), strings.Replace(git, "100644", "120000", 1), strings.Replace(git, "+1", "+1,5", 1), strings.Repeat("x", 1<<20+1)} {
		if _, e := matchImport(bad); e == nil {
			t.Error("invalid import accepted")
		}
		if _, e := inspect(strings.NewReader(bad), "views"); e == nil {
			t.Error("bad scope")
		}
	}
}

func FuzzInspect(f *testing.F) {
	f.Add("diff --git a/views/a b/views/a\nindex 1234..abcd 100644\n--- a/views/a\n+++ b/views/a\n@@ -1 +1 @@\n-a\n+b\n")
	f.Fuzz(func(t *testing.T, data string) {
		if c, e := inspect(strings.NewReader(data), "views"); e == nil && (c.Files == 0 || c.Added+c.Removed == 0) {
			t.Fatal("empty accepted")
		}
	})
}
