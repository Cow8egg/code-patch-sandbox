// Package task loads the trusted description of a review: which snapshot, which
// paths may change, how to run the project and which host-only checks decide.
package task

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"example.org/code-patch-sandbox/internal/patch"
)

// BundledImage is built from this checkout, so its tasks need no registry.
const BundledImage = "bundled/render"

var (
	namePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	commitPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
	imagePattern  = regexp.MustCompile(`^[a-z0-9][a-zA-Z0-9./:_-]*@sha256:[0-9a-f]{64}$`)
	envPattern    = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
)

// Limits apply to each stage separately. Disk is a memory-backed filesystem, so its
// use also counts toward memory.
type Limits struct {
	CPUMillis      int  `json:"cpu_millis"`
	MemoryMiB      int  `json:"memory_mib"`
	DiskMiB        int  `json:"disk_mib"`
	PIDs           int  `json:"pids"`
	StageSeconds   int  `json:"stage_seconds"`
	CommandSeconds int  `json:"command_seconds"`
	OutputKiB      int  `json:"output_kib"`
	Exec           bool `json:"exec"` // compiled languages must execute files they just built
}

func (l Limits) numbers() []int {
	return []int{l.CPUMillis, l.MemoryMiB, l.DiskMiB, l.PIDs, l.StageSeconds, l.CommandSeconds, l.OutputKiB}
}

// ceiling is a typo guard for task authors, not a security boundary.
var ceiling = Limits{8000, 8192, 4096, 2048, 1800, 1200, 1024, true}

// Within reports whether every requested limit is positive and no larger than l.
func (l Limits) Within(max Limits) bool {
	a, b := l.numbers(), max.numbers()
	for i := range a {
		if a[i] < 1 || a[i] > b[i] {
			return false
		}
	}
	return max.Exec || !l.Exec
}

// Source names a commit in a local repository. Fetch or Project can recreate it.
type Source struct {
	Repo    string `json:"repo"`
	Commit  string `json:"commit"`
	Fetch   string `json:"fetch,omitempty"`   // https URL that serves the pinned commit
	Project string `json:"project,omitempty"` // bundled directory committed deterministically
}

// Task is trusted input. Whoever writes it decides what "correct" means.
type Task struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Source      Source            `json:"source"`
	Image       string            `json:"image"`
	Allow       []string          `json:"allow"`
	Protect     []string          `json:"protect"`
	AddRemove   bool              `json:"allow_add_remove"`
	Env         map[string]string `json:"env,omitempty"`
	Build       [][]string        `json:"build,omitempty"`
	Test        [][]string        `json:"test,omitempty"`
	ChecksFile  string            `json:"checks"`
	Limits      Limits            `json:"limits"`

	Checks Checks `json:"-"`
	Dir    string `json:"-"`
	raw    []byte
}

// Checks stay on the host. Only argv, stdin and drivers enter the sandbox.
type Checks struct {
	Drivers map[string]string `json:"drivers,omitempty"` // checkout path -> file next to checks.json
	Prepare [][]string        `json:"prepare,omitempty"`
	Cases   []Case            `json:"cases"`
	Overlay []patch.File      `json:"-"`
}

// Case is one observation and the value the host expects.
type Case struct {
	Name  string   `json:"name"`
	Argv  []string `json:"argv"`
	Stdin string   `json:"stdin,omitempty"`
	Want  string   `json:"want"`
	Exit  int      `json:"exit,omitempty"`
}

// Candidate is one proposal in a demonstration suite with its known outcome.
type Candidate struct {
	Name     string   `json:"name"`
	Label    string   `json:"label"`
	Patch    string   `json:"patch,omitempty"` // empty reviews the unpatched snapshot
	Expect   string   `json:"expect"`
	Evidence []string `json:"evidence,omitempty"`
	Memory   int      `json:"request_memory_mib,omitempty"`
	Cancel   bool     `json:"cancel,omitempty"`
	AnyLimit bool     `json:"any_limit,omitempty"` // Kubernetes or gVisor may stop it at a different limit first
}

func decode(file string, into any) ([]byte, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("cannot read %s", filepath.Base(file))
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err = dec.Decode(into); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(file), err)
	}
	if dec.More() {
		return nil, fmt.Errorf("%s: trailing data", filepath.Base(file))
	}
	return data, nil
}

func (t *Task) resolve(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(t.Dir, filepath.FromSlash(p))
}

// Load reads task.json and the checks file it names.
func Load(file string) (*Task, error) {
	full, err := filepath.Abs(file)
	if err != nil {
		return nil, err
	}
	t := &Task{Dir: filepath.Dir(full)}
	if _, err = decode(full, t); err != nil {
		return nil, err
	}
	if t.raw, err = decode(t.resolve(t.ChecksFile), &t.Checks); err != nil {
		return nil, err
	}
	for dest, file := range t.Checks.Drivers {
		data, e := os.ReadFile(filepath.Join(filepath.Dir(t.resolve(t.ChecksFile)), filepath.FromSlash(file)))
		if e != nil {
			return nil, fmt.Errorf("cannot read driver %s", dest)
		}
		t.Checks.Overlay = append(t.Checks.Overlay, patch.File{Path: dest, Mode: "100644", Data: data})
	}
	return t, t.validate()
}

func (t *Task) validate() error {
	switch {
	case !namePattern.MatchString(t.Name):
		return errors.New("task name must be short lowercase words joined by hyphens")
	case !commitPattern.MatchString(t.Source.Commit):
		return errors.New("source.commit must be a full commit id")
	case t.Image != BundledImage && !imagePattern.MatchString(t.Image):
		return errors.New("image must be pinned as name@sha256:digest")
	case !t.Limits.Within(ceiling):
		return errors.New("limits must be positive and within the supported range")
	case t.Limits.CommandSeconds > t.Limits.StageSeconds:
		return errors.New("command_seconds must not exceed stage_seconds")
	case len(t.Allow) == 0:
		return errors.New("allow must name at least one editable path")
	case len(t.Checks.Cases) == 0 || len(t.Checks.Cases) > 256:
		return errors.New("between 1 and 256 independent checks are required")
	}
	for _, p := range slices.Concat(t.Allow, t.Protect) {
		if !patch.ValidDirectory(p) {
			return fmt.Errorf("invalid path in allow or protect: %q", p)
		}
	}
	for k := range t.Env {
		if !envPattern.MatchString(k) {
			return fmt.Errorf("invalid environment name %q", k)
		}
	}
	for _, f := range t.Checks.Overlay {
		scope := patch.Scope{Allow: t.Allow, Protect: t.Protect, AddRemove: true}
		if !patch.ValidDirectory(f.Path) || scope.Check([]patch.Change{{Path: f.Path}}) == nil {
			return fmt.Errorf("driver %q must live outside the editable paths", f.Path)
		}
	}
	argvs := slices.Concat(t.Build, t.Test, t.Checks.Prepare)
	for _, c := range t.Checks.Cases {
		if c.Name == "" {
			return errors.New("every check needs a name")
		}
		argvs = append(argvs, c.Argv)
	}
	for _, argv := range argvs {
		if len(argv) == 0 || argv[0] == "" || strings.ContainsRune(strings.Join(argv, ""), 0) {
			return errors.New("commands must be non-empty argv arrays")
		}
	}
	return nil
}

// Scope returns the paths a proposal may touch.
func (t *Task) Scope() patch.Scope {
	return patch.Scope{Allow: t.Allow, Protect: t.Protect, AddRemove: t.AddRemove}
}

// Suite reads the known candidates stored beside a task.
func (t *Task) Suite() ([]Candidate, error) {
	var s struct {
		Candidates []Candidate `json:"candidates"`
	}
	if _, err := decode(filepath.Join(t.Dir, "suite.json"), &s); err != nil {
		return nil, err
	}
	return s.Candidates, nil
}

// ReadPatch loads a suite diff from the task directory.
func (t *Task) ReadPatch(name string) (string, error) {
	data, err := os.ReadFile(t.resolve(name))
	return string(data), err
}
