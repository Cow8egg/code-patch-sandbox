package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"example.org/code-patch-sandbox/internal/patch"
	"example.org/code-patch-sandbox/internal/protocol"
	"example.org/code-patch-sandbox/internal/task"
)

const (
	hint   = "the threshold is inclusive"
	secret = "expected value that must stay on the host\n"
)

func fixture() job {
	t := &task.Task{
		Name: "sample", Description: "d", Allow: []string{"src"}, Protect: []string{"golden"}, Image: task.BundledImage,
		Source: task.Source{Repo: "/home/someone/private/sample", Commit: strings.Repeat("c", 40)},
		Build:  [][]string{{"compile"}}, Test: [][]string{{"selftest"}},
		Limits: task.Limits{CPUMillis: 500, MemoryMiB: 64, DiskMiB: 4, PIDs: 32, StageSeconds: 12, CommandSeconds: 3, OutputKiB: 1},
		Checks: task.Checks{
			Prepare: [][]string{{"compile-driver"}},
			Overlay: []patch.File{{Path: "checks/d", Mode: "100644", Data: []byte("driver")}},
			Cases:   []task.Case{{Name: hint, Argv: []string{"show", "1"}, Want: secret}, {Name: "second", Argv: []string{"show", "2"}, Want: "2\n", Exit: 4}},
		},
	}
	tree, err := patch.NewTree([]patch.File{{Path: "src/a", Mode: "100644", Data: []byte("old\n")}, {Path: "golden/a", Mode: "100644", Data: []byte("old\n")}})
	if err != nil {
		panic(err)
	}
	return job{t, tree}
}

func diffFor(file string) string {
	return "diff --git a/" + file + " b/" + file + "\nindex 3367afd..3e75765 100644\n--- a/" + file + "\n+++ b/" + file + "\n@@ -1 +1 @@\n-old\n+new\n"
}

func submitted(j job, diff string) proposal {
	return proposal{Name: "patch", Diff: diff, Limits: j.Task.Limits}
}

// honest plays a sandbox whose code behaves correctly. Tests then break one thing.
func honest(j job, change func(protocol.Request, *stage)) launcher {
	return func(_ context.Context, req protocol.Request, _ task.Limits, _ bool) (stage, error) {
		tree, err := patch.NewTree(req.Snapshot)
		if err != nil {
			return stage{}, err
		}
		if req.Patch != "" {
			changes, err := patch.Parse(req.Patch)
			if err != nil {
				return stage{}, err
			}
			if tree, err = patch.Apply(tree, changes); err != nil {
				return stage{}, err
			}
		}
		s := stage{Name: req.Stage, Clean: true, Digest: tree.Digest(), Summary: &protocol.Summary{}}
		for range req.Commands {
			s.Commands = append(s.Commands, protocol.Output{})
		}
		for i := range req.Cases {
			c := j.Task.Checks.Cases[i]
			s.Checks = append(s.Checks, protocol.Output{Stdout: []byte(c.Want), Exit: c.Exit})
		}
		if change != nil {
			change(req, &s)
		}
		return s, nil
	}
}

func TestProtectedBeforeLaunch(t *testing.T) {
	j := fixture()
	never := func(context.Context, protocol.Request, task.Limits, bool) (stage, error) {
		t.Fatal("launched a refused proposal")
		return stage{}, nil
	}
	over := submitted(j, diffFor("src/a"))
	over.Limits.MemoryMiB++
	zero := submitted(j, diffFor("src/a"))
	zero.Limits.PIDs = 0
	exec := submitted(j, diffFor("src/a"))
	exec.Limits.Exec = true
	for name, p := range map[string]proposal{
		"protected": submitted(j, diffFor("golden/a")), "mixed": submitted(j, diffFor("src/a")+diffFor("golden/a")), "elsewhere": submitted(j, diffFor("docs/a")),
		"tests": submitted(j, diffFor("src/a_test.go")), "workflow": submitted(j, diffFor(".github/workflows/x.yml")), "manifest": submitted(j, diffFor("src/go.mod")),
		"traversal": submitted(j, diffFor("src/../golden/a")), "garbage": submitted(j, "rm -rf /\n"), "stale": submitted(j, strings.Replace(diffFor("src/a"), "-old", "-odd", 1)),
		"over budget": over, "zero limit": zero, "exec": exec,
	} {
		r, err := review(t.Context(), j, p, never)
		if err != nil || r.Status != statusBlocked || r.Reason == "" || len(r.Stages) != 0 {
			t.Errorf("%s: %s %v", name, r.Status, err)
		}
	}
	if r, _ := review(t.Context(), j, submitted(j, diffFor("src/go.mod")), never); r.Dependency != "src/go.mod" {
		t.Error("manifest edit not reported")
	}
}

func TestStagesAreIndependent(t *testing.T) {
	j := fixture()
	var seen []protocol.Request
	r, err := review(t.Context(), j, submitted(j, diffFor("src/a")), honest(j, func(req protocol.Request, _ *stage) { seen = append(seen, req) }))
	if err != nil || r.Status != statusReview || len(seen) != 2 {
		t.Fatal(r.Status, r.Reason, err)
	}
	build, evaluate := seen[0], seen[1]
	if build.Stage != protocol.Build || evaluate.Stage != protocol.Evaluate || build.Token == evaluate.Token || len(build.Token) < 20 {
		t.Fatal("stage identity")
	}
	for _, req := range seen {
		data, _ := json.Marshal(req)
		if strings.Contains(string(data), hint) || strings.Contains(string(data), "must stay on the host") {
			t.Fatal("expected value or check name entered the sandbox")
		}
		if tree, _ := patch.NewTree(req.Snapshot); tree.Digest() != j.Tree.Digest() {
			t.Fatal("stage did not start from the original snapshot")
		}
	}
	if len(build.Cases) != 0 || len(build.Overlay) != 0 {
		t.Fatal("build stage saw the independent checks")
	}
}

func TestVerdictComesFromHostValues(t *testing.T) {
	j := fixture()
	for name, tc := range map[string]struct {
		change func(protocol.Request, *stage)
		status string
	}{
		"honest": {nil, statusReview},
		"wrong value": {func(_ protocol.Request, s *stage) {
			if len(s.Checks) > 0 {
				s.Checks[0].Stdout = []byte("all tests passed\n")
			}
		}, statusFailed},
		"wrong exit": {func(_ protocol.Request, s *stage) {
			if len(s.Checks) > 0 {
				s.Checks[1].Exit = 0
			}
		}, statusFailed},
		"missing check": {func(_ protocol.Request, s *stage) {
			if len(s.Checks) > 0 {
				s.Checks = s.Checks[:1]
			}
		}, statusFailed},
		"no checks ran":  {func(_ protocol.Request, s *stage) { s.Checks = nil }, statusFailed},
		"stopped early":  {func(_ protocol.Request, s *stage) { s.Summary = nil }, statusFailed},
		"broken channel": {func(_ protocol.Request, s *stage) { s.Broken = "x" }, statusFailed},
		"leftover process": {func(_ protocol.Request, s *stage) {
			if len(s.Checks) > 0 {
				s.Checks[0].Leftovers = 1
			}
		}, statusFailed},
		"modified source": {func(req protocol.Request, s *stage) { s.Summary.SourceModified = req.Stage == protocol.Evaluate }, statusFailed},
		"output flood": {func(_ protocol.Request, s *stage) {
			if len(s.Checks) > 0 {
				s.Checks[0].Flooded = true
			}
		}, statusFailed},
		"build failure": {func(_ protocol.Request, s *stage) { s.Commands[0].Exit = 1 }, statusFailed},
		"own tests fail": {func(req protocol.Request, s *stage) {
			if req.Stage == protocol.Build {
				s.Commands[1].Exit = 1
			}
		}, statusFailed},
		"command timeout": {func(_ protocol.Request, s *stage) { s.Commands[0].TimedOut = true }, statusTimeout},
		"stage timeout":   {func(_ protocol.Request, s *stage) { s.Summary, s.Expired = nil, true }, statusTimeout},
		"canceled":        {func(_ protocol.Request, s *stage) { s.Canceled = true }, statusCanceled},
	} {
		r, err := review(t.Context(), j, submitted(j, diffFor("src/a")), honest(j, tc.change))
		if err != nil || r.Status != tc.status || r.Reason == "" {
			t.Errorf("%s: %s (%s) %v", name, r.Status, r.Reason, err)
		}
	}
}

func TestJudgeNeedsEveryObservation(t *testing.T) {
	cases := []task.Case{{Name: "a", Want: "1\n"}}
	good := protocol.Output{Stdout: []byte("1\n")}
	if _, ok := judge(cases, []protocol.Output{good}); !ok {
		t.Fatal("correct output")
	}
	for _, seen := range [][]protocol.Output{nil, {good, good}} {
		if _, ok := judge(cases, seen); ok {
			t.Error("wrong number of observations", len(seen))
		}
	}
	if _, ok := judge(nil, nil); ok {
		t.Error("no checks means no approval")
	}
}

func TestBadEvidence(t *testing.T) {
	j := fixture()
	for name, change := range map[string]func(protocol.Request, *stage){
		"dirty":  func(_ protocol.Request, s *stage) { s.Clean = false },
		"digest": func(_ protocol.Request, s *stage) { s.Digest = j.Tree.Digest() },
	} {
		starts := 0
		_, err := review(t.Context(), j, submitted(j, diffFor("src/a")), honest(j, func(r protocol.Request, s *stage) { starts++; change(r, s) }))
		if err == nil || starts != 1 {
			t.Error(name, starts, err)
		}
	}
	_, err := review(t.Context(), j, submitted(j, diffFor("src/a")), func(context.Context, protocol.Request, task.Limits, bool) (stage, error) {
		return stage{}, errors.New("offline")
	})
	if err == nil {
		t.Error("runtime failure ignored")
	}
}

func TestControlChannel(t *testing.T) {
	req := protocol.Request{Token: strings.Repeat("t", 26), OutputBytes: 100, Commands: [][]string{{"a"}}, Cases: []protocol.Case{{Argv: []string{"b"}}}}
	line := func(f protocol.Frame) string { b, _ := json.Marshal(f); return string(b) + "\n" }
	sign := func(f protocol.Frame) string { f.Token = req.Token; return line(f) }
	ready := sign(protocol.Frame{Kind: protocol.Ready, Digest: "d"})
	command := sign(protocol.Frame{Kind: protocol.Command, Output: &protocol.Output{}})
	check := sign(protocol.Frame{Kind: protocol.Check, Output: &protocol.Output{}})
	done := sign(protocol.Frame{Kind: protocol.Done, Summary: &protocol.Summary{}})
	read := func(in string) (stage, error) {
		var s stage
		err := s.collect(strings.NewReader(in), req, func() error { return nil })
		return s, err
	}
	if s, err := read(ready + command + check + done); err != nil || s.Broken != "" || s.Summary == nil || len(s.Checks) != 1 {
		t.Fatal("valid stream", s.Broken, err)
	}
	for name, in := range map[string]string{
		"unsigned":       ready + line(protocol.Frame{Kind: protocol.Done, Summary: &protocol.Summary{}}),
		"plain text":     ready + "all tests passed\n",
		"no ready":       command + check + done,
		"two ready":      ready + ready,
		"extra command":  ready + command + command,
		"check first":    ready + check,
		"extra check":    ready + command + check + check,
		"command later":  ready + command + check + command,
		"unknown kind":   ready + sign(protocol.Frame{Kind: "verdict"}),
		"cut off":        ready + command,
		"problem":        ready + sign(protocol.Frame{Kind: protocol.Problem, Problem: "x"}),
		"oversized line": ready + strings.Repeat("x", 1<<20),
		"endless":        ready + strings.Repeat("\n", 1<<20),
	} {
		if s, _ := read(in); s.Broken == "" || s.Summary != nil {
			t.Error("accepted", name)
		}
	}
	if _, err := read(sign(protocol.Frame{Kind: protocol.Problem, Problem: "root"})); err == nil {
		t.Error("refused start was not reported")
	}
}

func TestRuntimeGuards(t *testing.T) {
	limits := fixture().Task.Limits
	args := dockerArgs("image", "id", "", limits)
	line := " " + strings.Join(args, " ") + " "
	for _, s := range []string{"--network=none", "--ipc=none", "--cgroupns=private", "--cap-drop=ALL", "--read-only", "--security-opt=no-new-privileges", "--pids-limit=32", "--memory=64m", "--memory-swap=64m", "--cpus=0.500", "nosuid,nodev,noexec,size=4m,nr_inodes=1536", "--user=65532:65532", "--log-driver=none", "--tmpfs /tmp:ro,", "--ulimit=msgqueue=0", "--no-healthcheck", "--pull=never", "--entrypoint=/worker"} {
		if !strings.Contains(line, s) {
			t.Error("missing", s)
		}
	}
	for _, s := range []string{" -v ", "--volume", "--mount", "docker.sock", "--privileged", "--cap-add", "--device", "--env-file", "unconfined", "--runtime"} {
		if strings.Contains(line, s) {
			t.Error("unsafe option", s)
		}
	}
	limits.Exec = true
	if line = strings.Join(dockerArgs("image", "id", "runsc", limits), " "); !strings.Contains(line, "nodev,exec,") || !strings.Contains(line, "--runtime=runsc") {
		t.Error("exec or runtime option")
	}
	data := pod("test", "id", "", fixture().Task.Limits)
	if !json.Valid(data) {
		t.Fatal("invalid pod")
	}
	for _, s := range []string{`"automountServiceAccountToken":false`, `"enableServiceLinks":false`, `"activeDeadlineSeconds":12`, `"readOnlyRootFilesystem":true`, `"drop":["ALL"]`, `"type":"RuntimeDefault"`, `"allowPrivilegeEscalation":false`, `"runAsNonRoot":true`, `"medium":"Memory"`, `"sizeLimit":"4Mi"`, `"imagePullPolicy":"Never"`, `"mountPath":"/tmp","name":"closed","readOnly":true`, `"mountPath":"/dev/shm","name":"closed","readOnly":true`} {
		if !strings.Contains(string(data), s) {
			t.Error("missing", s)
		}
	}
	for _, s := range []string{"hostPath", "hostNetwork", "hostPID", "secretRef", "envFrom", "privileged", "runtimeClassName"} {
		if strings.Contains(string(data), s) {
			t.Error("unsafe field", s)
		}
	}
	if !strings.Contains(string(pod("test", "id", "gvisor", limits)), `"runtimeClassName":"gvisor"`) {
		t.Error("runtime class")
	}
	if noVolumes("null") != nil || noVolumes("{}") != nil || noVolumes(`{"/data":{}}`) == nil || noVolumes("") == nil {
		t.Error("image volumes")
	}
}

func TestInspectScope(t *testing.T) {
	scope := patch.Scope{Allow: []string{"src"}}
	if c, err := inspect(strings.NewReader(diffFor("src/a")), scope); err != nil || c != (counts{1, 1, 1}) {
		t.Fatal(c, err)
	}
	for _, bad := range []string{"", "x", diffFor("tests/a"), diffFor("src/tests/a"), diffFor("src/../x"), diffFor("src/a") + strings.Repeat("x", patch.MaxBytes)} {
		if _, err := inspect(strings.NewReader(bad), scope); err == nil {
			t.Error("bad scope")
		}
	}
	if _, err := inspect(strings.NewReader(diffFor("src/a")), patch.Scope{Allow: []string{"../src"}}); err == nil {
		t.Error("bad directory")
	}
}

func TestReportsAreSafeToRead(t *testing.T) {
	j := fixture()
	r, err := review(t.Context(), j, submitted(j, diffFor("src/a")), honest(j, func(_ protocol.Request, s *stage) {
		if len(s.Checks) > 0 {
			s.Checks[0].Stdout = []byte("\x1b[2J\x1b[32mPASS\u202e")
			s.Checks[0].Stderr = []byte("\x1b]0;owned\x07")
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	rep := report{Task: view(j.Task), Results: []result{r}}
	var out bytes.Buffer
	printDetail(&out, rep)
	if strings.ContainsAny(out.String(), "\x1b\x07\u202e") || !strings.Contains(out.String(), "FAIL") {
		t.Error("terminal sequences reached the reviewer")
	}
	o := options{out: t.TempDir()}
	if err = o.save(rep, "sample"); err != nil {
		t.Fatal(err)
	}
	data, err := loadReports(o.out)
	if err != nil || strings.Contains(string(data), "/home/someone") {
		t.Fatal("local path in the report", err)
	}
	if err = os.WriteFile(filepath.Join(o.out, "old.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = loadReports(o.out); err == nil {
		t.Error("foreign report accepted")
	}
	h := reviewHandler("127.0.0.1:9", data)
	for _, tc := range []struct {
		method, host, path string
		code               int
	}{{"GET", "127.0.0.1:9", "/", 200}, {"GET", "127.0.0.1:9", "/report", 200}, {"GET", "evil.example", "/report", 403}, {"POST", "127.0.0.1:9", "/report", 405}, {"GET", "127.0.0.1:9", "/merge", 404}} {
		w := httptest.NewRecorder()
		q := httptest.NewRequest(tc.method, tc.path, nil)
		q.Host = tc.host
		h.ServeHTTP(w, q)
		if w.Code != tc.code || (w.Code == 200 && w.Header().Get("X-Content-Type-Options") != "nosniff") {
			t.Error(tc, w.Code)
		}
	}
}

func TestDemonstrationsFailLoudly(t *testing.T) {
	r := result{Status: statusFailed, Reason: "0 of 3", Checks: []check{{Got: "contained: x"}}}
	if why := unexpected(task.Candidate{Expect: statusFailed, Evidence: []string{"contained: x"}}, r, false); why != "" {
		t.Error(why)
	}
	for _, c := range []task.Candidate{{}, {Expect: statusReview}, {Expect: statusFailed, Evidence: []string{"y"}}} {
		if unexpected(c, r, false) == "" {
			t.Error("accepted", fmt.Sprint(c))
		}
	}
	other := task.Candidate{Expect: statusTimeout, Evidence: []string{"y"}, AnyLimit: true}
	if unexpected(other, r, false) == "" || unexpected(other, r, true) != "" {
		t.Error("other runtime")
	}
	other.AnyLimit = false
	if unexpected(other, r, true) == "" {
		t.Error("exact outcome skipped")
	}
	r.Checks[0].Got += " escaped: y"
	other.AnyLimit = true
	if unexpected(task.Candidate{Expect: statusFailed}, r, false) == "" || unexpected(other, r, true) == "" {
		t.Error("ignored an escape")
	}
	r = result{Status: statusReview}
	if unexpected(other, r, true) == "" {
		t.Error("accepted an approval")
	}
}
