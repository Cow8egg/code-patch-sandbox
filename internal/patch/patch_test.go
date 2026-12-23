package patch

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const valid = "diff --git a/src/a.txt b/src/a.txt\nindex 3367afd..3e75765 100644\n--- a/src/a.txt\n+++ b/src/a.txt\n@@ -1 +1 @@\n-old\n+new\n"

func base() Tree {
	return Tree{"src/a.txt": {"src/a.txt", "100644", []byte("old\n")}, "tests/a.txt": {"tests/a.txt", "100644", []byte("old\n")}}
}

func TestParseRefusals(t *testing.T) {
	if _, err := Parse(valid); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"empty":         "",
		"no newline":    strings.TrimSuffix(valid, "\n"),
		"trailing":      valid + "trailing\n",
		"duplicate":     valid + valid,
		"carriage":      strings.ReplaceAll(valid, "\n", "\r\n"),
		"nul":           strings.Replace(valid, "new", "n\x00w", 1),
		"utf8":          strings.Replace(valid, "new", "\xff", 1),
		"oversize":      valid + strings.Repeat("x", MaxBytes),
		"traversal":     strings.ReplaceAll(valid, "src/", "src/../"),
		"absolute":      strings.ReplaceAll(valid, "src/", "/src/"),
		"hidden":        strings.ReplaceAll(valid, "src/", ".git/"),
		"space":         strings.ReplaceAll(valid, "src/", "s c/"),
		"other name":    strings.Replace(valid, "+++ b/src/a", "+++ b/src/b", 1),
		"other header":  strings.Replace(valid, "diff --git a/src/a", "diff --git a/src/b", 1),
		"symlink":       strings.Replace(valid, "100644", "120000", 1),
		"submodule":     strings.Replace(valid, "100644", "160000", 1),
		"new symlink":   "diff --git a/src/l b/src/l\nnew file mode 120000\nindex 0000000..1234567\n--- /dev/null\n+++ b/src/l\n@@ -0,0 +1 @@\n+/etc\n",
		"mode change":   strings.Replace(valid, "index ", "old mode 100644\nnew mode 100755\nindex ", 1),
		"rename":        "diff --git a/src/a b/src/b\nsimilarity index 100%\nrename from src/a\nrename to src/b\n",
		"binary":        "diff --git a/src/a b/src/a\nindex 1234567..89abcde 100644\nBinary files a/src/a and b/src/a differ\n",
		"short hunk":    strings.Replace(valid, "+1 @@", "+1,5 @@", 1),
		"long hunk":     strings.Replace(valid, "-1 +1", "-0,0 +1", 1),
		"huge count":    strings.Replace(valid, "+1 @@", "+1,99999999999 @@", 1),
		"no change":     strings.Replace(valid, "-old\n+new", " old", 1),
		"stray marker":  strings.Replace(valid, "-old", "\\ No newline at end of file\n-old", 1),
		"mail preamble": "From: someone\n" + valid,
	} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("%s: accepted", name)
		} else if r := new(Refusal); !errors.As(err, &r) || strings.Contains(err.Error(), "old") || strings.Contains(err.Error(), "a.txt") {
			t.Errorf("%s: error repeats diff contents: %v", name, err)
		}
	}
}

func TestApplyRequiresExactBase(t *testing.T) {
	changes, err := Parse(valid)
	if err != nil {
		t.Fatal(err)
	}
	original := base()
	got, err := Apply(original, changes)
	if err != nil || string(got["src/a.txt"].Data) != "new\n" || string(original["src/a.txt"].Data) != "old\n" || got.Digest() == original.Digest() {
		t.Fatal("apply", err)
	}
	plain, err := Parse(strings.Join(strings.SplitAfter(valid, "\n")[2:], ""))
	if err != nil {
		t.Fatal(err)
	}
	if again, err := Apply(original, plain); err != nil || again.Digest() != got.Digest() {
		t.Fatal("plain unified diff", err)
	}
	for name, bad := range map[string]string{
		"old id":   strings.Replace(valid, "3367afd", "1111111", 1),
		"new id":   strings.Replace(valid, "3e75765", "1111111", 1),
		"mode":     strings.Replace(valid, "100644", "100755", 1),
		"missing":  strings.ReplaceAll(valid, "a.txt", "b.txt"),
		"context":  strings.Replace(strings.Replace(valid, "-old", "-odd", 1), "index 3367afd..3e75765 100644\n", "", 1),
		"position": strings.Replace(valid, "@@ -1 +1 @@", "@@ -2 +2 @@", 1),
		"offset":   strings.Replace(valid, "@@ -1 +1 @@", "@@ -1 +2 @@", 1),
	} {
		c, err := Parse(bad)
		if err != nil {
			t.Fatal(name, err)
		}
		if _, err = Apply(original, c); err == nil {
			t.Errorf("%s: applied", name)
		}
	}
}

func TestScope(t *testing.T) {
	scope := Scope{Allow: []string{"src", "tool.py"}, Protect: []string{"src/Golden"}}
	try := func(s Scope, path, kind string) error {
		return s.Check([]Change{{Path: "src/fine.py", Kind: Modify}, {Path: path, Kind: kind}})
	}
	for _, ok := range []string{"src/a.py", "tool.py", "src/latest/attest.py"} {
		if err := try(scope, ok, Modify); err != nil {
			t.Error(ok, err)
		}
	}
	for _, bad := range []string{
		"docs/a.py", "srcs/a.py", "tool.py2", "src", "src/golden/a", "src/GOLDEN/a", "src/tests/a.py", "src/Test/a.py", "src/a_test.go", "src/test_a.py",
		"src/a.test.js", "src/a.spec.ts", "src/conftest.py", "src/sitecustomize.py", "src/x.pth", "src/go.mod", "src/package.json", "src/pyproject.toml", "src/Dockerfile", "src/Makefile", "src/ci/run.sh", "src/vendor/x.go",
	} {
		if bad == "src" {
			continue
		}
		if try(scope, bad, Modify) == nil {
			t.Error("allowed", bad)
		}
	}
	for _, kind := range []string{Add, Delete} {
		if try(scope, "src/b.py", kind) == nil {
			t.Error("structural change allowed by default")
		}
		open := scope
		open.AddRemove = true
		if err := try(open, "src/b.py", kind); err != nil {
			t.Error(err)
		}
		if try(open, "src/conftest.py", kind) == nil {
			t.Error("protected addition")
		}
	}
	if (Scope{}).Check(nil) == nil {
		t.Error("empty scope")
	}
}

func TestSnapshotPaths(t *testing.T) {
	for _, bad := range []File{
		{"../a", "100644", nil}, {"/a", "100644", nil}, {"a/../b", "100644", nil}, {"", "100644", nil}, {".git/config", "100644", nil}, {"a/.GIT/x", "100644", nil},
		{"m", "160000", nil}, {"l", "120000", []byte("/etc/passwd")}, {"d/l", "120000", []byte("../../x")}, {"l", "120000", nil},
	} {
		if _, err := NewTree([]File{bad}); err == nil {
			t.Error("accepted", bad.Path, bad.Mode)
		}
	}
	if _, err := NewTree([]File{{"a", "100644", nil}, {"a/b", "100644", nil}}); err == nil {
		t.Error("file and directory")
	}
	link := []File{{"d/l", "120000", []byte("../a")}, {"a", "100644", nil}}
	tree, err := NewTree(link)
	if err != nil {
		t.Fatal(err)
	}
	through := []Change{{Path: "d/l", Kind: Modify, Hunks: []Hunk{{0, 0, 1, 1, []Line{{'+', "x\n"}}}}}}
	if _, err = Apply(tree, through); err == nil {
		t.Error("edited a symlink")
	}
	through[0].Path, through[0].Kind, through[0].Mode = "d/l/x", Add, "100644"
	if _, err = Apply(tree, through); err == nil {
		t.Error("wrote through a symlink")
	}
}

func TestFreshCheckout(t *testing.T) {
	tree, err := NewTree([]File{{"bin/run", "100755", []byte("x")}, {"a b/.c", "100644", []byte("y\n")}, {"l", "120000", []byte("bin/run")}})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "src")
	if err = tree.Write(dir); err != nil {
		t.Fatal(err)
	}
	if tree.Write(dir) == nil {
		t.Fatal("reused checkout")
	}
	same := func() bool {
		got, err := tree.Reread(dir)
		return err == nil && got.Digest() == tree.Digest()
	}
	if !same() {
		t.Fatal("round trip")
	}
	run := filepath.Join(dir, "bin/run")
	restore := func() { os.RemoveAll(run); os.WriteFile(run, []byte("x"), 0700) }
	for name, tamper := range map[string]func() error{
		"bytes":   func() error { return os.WriteFile(run, []byte("z"), 0700) },
		"longer":  func() error { return os.WriteFile(run, []byte("xx"), 0700) },
		"mode":    func() error { return os.Chmod(run, 0600) },
		"removed": func() error { return os.Remove(run) },
		"linked":  func() error { os.Remove(run); return os.Symlink("/etc/hosts", run) },
		"folder":  func() error { os.Remove(run); return os.Mkdir(run, 0700) },
	} {
		if err := tamper(); err != nil {
			t.Fatal(err)
		}
		if same() {
			t.Error("missed", name)
		}
		restore()
		if !same() {
			t.Fatal("restore")
		}
	}
	other := t.TempDir()
	if err = os.Symlink(other, filepath.Join(other, "src")); err != nil {
		t.Fatal(err)
	}
	if tree.Write(filepath.Join(other, "src")) == nil {
		t.Fatal("followed a link")
	}
}

// TestMatchesGit compares this implementation with Git on random edits, additions
// and deletions, including files that do not end in a newline.
func TestMatchesGit(t *testing.T) {
	dir := t.TempDir()
	r := rand.New(rand.NewPCG(1, 2))
	before, after := Tree{}, Tree{}
	put := func(side string, tree Tree, name string, lines []string) {
		data := strings.Join(lines, "\n")
		if r.IntN(3) > 0 {
			data += "\n"
		}
		file := filepath.Join(dir, side, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
		tree[name] = File{name, "100644", []byte(data)}
	}
	for n := range 400 {
		name := fmt.Sprintf("src/f%d", n)
		var lines []string
		for range 1 + r.IntN(40) {
			lines = append(lines, fmt.Sprint(r.IntN(6)))
		}
		if n%10 != 0 {
			put("a", before, name, lines)
		}
		for range r.IntN(6) {
			at := r.IntN(len(lines))
			if r.IntN(2) == 0 || len(lines) == 1 {
				lines = append(lines[:at:at], append([]string{fmt.Sprint(r.IntN(6))}, lines[at:]...)...)
			} else {
				lines = append(lines[:at:at], lines[at+1:]...)
			}
		}
		if n%10 != 1 {
			put("b", after, name, lines)
		}
	}
	for context := range 4 {
		cmd := exec.Command("git", "-c", "core.autocrlf=false", "diff", "--no-index", "--no-ext-diff", "--no-renames", "--no-prefix", fmt.Sprintf("-U%d", context), "a", "b")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		diff, err := cmd.Output()
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 {
			t.Fatal("git diff", err)
		}
		// Comparing two directories names one side twice for added and deleted files.
		text := regexp.MustCompile(`(?m)^diff --git [ab]/(\S+) [ab]/`).ReplaceAllString(string(diff), "diff --git a/$1 b/")
		changes, err := Parse(text)
		if err != nil || len(changes) < 300 {
			t.Fatal(len(changes), err)
		}
		got, err := Apply(before, changes)
		if err != nil {
			t.Fatal(err)
		}
		if got.Digest() != after.Digest() {
			t.Fatal("tree differs from Git")
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add(valid)
	f.Add("--- a/src/a\n+++ b/src/a\n@@ -1 +1 @@\n-a\n+b\n\\ No newline at end of file\n")
	f.Fuzz(func(t *testing.T, data string) {
		changes, err := Parse(data)
		if err != nil {
			return
		}
		for _, c := range changes {
			added, removed := Totals([]Change{c})
			if added+removed == 0 || !ValidDirectory(c.Path) || strings.Contains(c.Path, "..") && strings.Contains("/"+c.Path+"/", "/../") {
				t.Fatal("accepted an empty or unsafe change")
			}
		}
		_, _ = Apply(base(), changes)
	})
}
