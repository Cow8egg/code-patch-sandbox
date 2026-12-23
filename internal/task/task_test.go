package task

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, file string, v any) {
	t.Helper()
	data, ok := v.(string)
	if !ok {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		data = string(b)
	}
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func repository(t *testing.T) (dir, commit string, git func(...string) string) {
	dir = t.TempDir()
	git = func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=x", "-c", "user.email=x@example.org"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.Output()
		if err != nil {
			t.Fatal("git", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	write(t, filepath.Join(dir, "src/a.txt"), "committed\n")
	write(t, filepath.Join(dir, ".gitattributes"), "src/a.txt export-subst\n* text eol=crlf\n")
	git("add", "-A")
	git("commit", "-qm", "x")
	return dir, git("rev-parse", "HEAD"), git
}

func sample(repo, commit string) Task {
	return Task{
		Name: "sample", Source: Source{Repo: repo, Commit: commit}, Image: "python:3@sha256:" + strings.Repeat("a", 64), Allow: []string{"src"}, ChecksFile: "checks.json",
		Limits: Limits{500, 64, 4, 32, 12, 3, 16, false},
	}
}

func TestLoadRejectsUnsafeTasks(t *testing.T) {
	repo, commit, _ := repository(t)
	dir := t.TempDir()
	good := Checks{Cases: []Case{{Name: "a", Argv: []string{"cat", "src/a.txt"}, Want: "secret expectation\n"}}}
	write(t, filepath.Join(dir, "driver.py"), "print(1)\n")
	try := func(change func(*Task, *Checks)) error {
		k, c := sample(repo, commit), good
		change(&k, &c)
		write(t, filepath.Join(dir, "task.json"), k)
		write(t, filepath.Join(dir, "checks.json"), c)
		_, err := Load(filepath.Join(dir, "task.json"))
		return err
	}
	if err := try(func(*Task, *Checks) {}); err != nil {
		t.Fatal(err)
	}
	if err := try(func(_ *Task, c *Checks) { c.Drivers = map[string]string{"checks/d.py": "driver.py"} }); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Task, *Checks){
		"floating image":  func(k *Task, _ *Checks) { k.Image = "python:3" },
		"branch":          func(k *Task, _ *Checks) { k.Source.Commit = "main" },
		"no scope":        func(k *Task, _ *Checks) { k.Allow = nil },
		"scope escape":    func(k *Task, _ *Checks) { k.Allow = []string{"../x"} },
		"no limit":        func(k *Task, _ *Checks) { k.Limits.PIDs = 0 },
		"long command":    func(k *Task, _ *Checks) { k.Limits.CommandSeconds = 13 },
		"no checks":       func(_ *Task, c *Checks) { c.Cases = nil },
		"unnamed":         func(_ *Task, c *Checks) { c.Cases = []Case{{Argv: []string{"a"}}} },
		"empty argv":      func(k *Task, _ *Checks) { k.Build = [][]string{{}} },
		"environment":     func(k *Task, _ *Checks) { k.Env = map[string]string{"A=B": ""} },
		"editable driver": func(_ *Task, c *Checks) { c.Drivers = map[string]string{"src/d.py": "driver.py"} },
		"missing driver":  func(_ *Task, c *Checks) { c.Drivers = map[string]string{"checks/d.py": "nope.py"} },
	} {
		if try(change) == nil {
			t.Error("accepted", name)
		}
	}
	write(t, filepath.Join(dir, "task.json"), `{"name":"sample","allows":["src"]}`)
	if _, err := Load(filepath.Join(dir, "task.json")); err == nil {
		t.Error("unknown field ignored")
	}
}

func TestSnapshotUsesOnlyTheCommit(t *testing.T) {
	repo, commit, git := repository(t)
	k := sample(repo, commit)
	write(t, filepath.Join(repo, "src/a.txt"), "uncommitted\n")
	write(t, filepath.Join(repo, "src/new.txt"), "untracked\n")
	tree, err := k.Snapshot(t.Context())
	if err != nil || len(tree) != 2 || string(tree["src/a.txt"].Data) != "committed\n" {
		t.Fatal("snapshot differs from the commit", err)
	}
	// A replacement object must not swap content behind a pinned commit.
	git("commit", "-qam", "other")
	git("replace", commit, "HEAD")
	if git("show", commit+":src/a.txt") != "uncommitted" {
		t.Fatal("replacement setup")
	}
	if tree, err = k.Snapshot(t.Context()); err != nil || string(tree["src/a.txt"].Data) != "committed\n" {
		t.Fatal("followed a replacement object", err)
	}
	k.Source.Commit = strings.Repeat("0", 40)
	if _, err = k.Snapshot(t.Context()); err == nil {
		t.Fatal("unknown commit")
	}
}

func TestExpectedValuesCannotBeInTheSnapshot(t *testing.T) {
	repo, _, git := repository(t)
	c := Checks{Cases: []Case{{Name: "a", Argv: []string{"cat", "src/a.txt"}, Want: "x"}}}
	write(t, filepath.Join(repo, "checks.json"), c)
	git("add", "checks.json")
	git("commit", "-qm", "y")
	write(t, filepath.Join(repo, "task.json"), sample(repo, git("rev-parse", "HEAD")))
	k, err := Load(filepath.Join(repo, "task.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = k.Snapshot(t.Context()); err == nil || !strings.Contains(err.Error(), "expected values") {
		t.Fatal("answers shipped with the snapshot", err)
	}
}

func TestBundledTasks(t *testing.T) {
	files, err := filepath.Glob("../../tasks/*/task.json")
	if err != nil || len(files) != 4 {
		t.Fatal("bundled tasks", len(files), err)
	}
	for _, file := range files {
		k, err := Load(file)
		if err != nil {
			t.Fatal(file, err)
		}
		suite, err := k.Suite()
		if err != nil || len(suite) == 0 {
			t.Fatal(file, err)
		}
		for _, c := range suite {
			if c.Patch == "" {
				continue
			}
			if data, err := k.ReadPatch(c.Patch); err != nil || data == "" {
				t.Error(file, c.Name, err)
			}
		}
		if k.Source.Project != "" {
			k.Source.Repo = filepath.Join(t.TempDir(), "repo")
			if err = k.Prepare(t.Context()); err != nil {
				t.Error(err)
			}
			k.Source.Repo, k.Source.Commit = filepath.Join(t.TempDir(), "repo"), strings.Repeat("0", 40)
			if k.Prepare(t.Context()) == nil {
				t.Error("changed bundled project accepted")
			}
		}
	}
}
