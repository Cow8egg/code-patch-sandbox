// Command sandbox runs an untrusted diff against checks its author cannot edit.
// It reads repositories, never writes to one and never merges.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"

	"example.org/code-patch-sandbox/internal/patch"
	"example.org/code-patch-sandbox/internal/task"
)

// Exit codes for CI.
const (
	exitRejected = 1 // the patch ran and failed, or a demonstration went off script
	exitUsage    = 2 // bad flags or task file
	exitBlocked  = 3 // refused before anything ran
	exitInfra    = 4 // engine, image or cleanup problem, no verdict
)

type exitError struct {
	code int
	error
}

func usage(format string, args ...any) error {
	return exitError{exitUsage, fmt.Errorf(format, args...)}
}

type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(v string) error { *l = append(*l, strings.Split(v, ",")...); return nil }

// report is one task with its results. It names the repository, never a local path.
type report struct {
	Backend, Runtime, Provider string
	Task                       taskView
	Results                    []result
}

type taskView struct {
	Name, Description, Origin, Commit, Image string
	Allow, Protect                           []string
	Build, Test                              [][]string `json:",omitempty"`
	Limits                                   task.Limits
}

func view(t *task.Task) taskView {
	origin := t.Source.Fetch
	if origin == "" {
		origin = filepath.Base(t.Source.Repo)
	}
	return taskView{t.Name, t.Description, origin, t.Source.Commit, t.Image, t.Allow, t.Protect, t.Build, t.Test, t.Limits}
}

type options struct {
	env    environment
	root   string // this checkout
	assets string // worker binaries built by the wrapper
	out    string
	jobs   int
	json   bool
}

func (o *options) register(f *flag.FlagSet) {
	f.StringVar(&o.env.Cluster, "cluster", "", "disposable kind cluster")
	f.StringVar(&o.env.Config, "config", "", "private kind configuration")
	f.StringVar(&o.env.Runtime, "runtime", "", "container runtime, for example runsc for gVisor")
	f.StringVar(&o.out, "out", filepath.Join(o.root, ".review"), "private report directory")
	f.IntVar(&o.jobs, "jobs", 2, "candidates to review at the same time")
	f.BoolVar(&o.json, "json", false, "print the report as JSON on standard output")
}

func (o *options) validate() error {
	if o.jobs < 1 || o.jobs > 16 {
		return usage("jobs must be between 1 and 16")
	}
	if o.env.Cluster != "" && (!strings.HasPrefix(o.env.Cluster, "patch-") || o.env.Config == "") {
		return usage("use bash run kind")
	}
	if !regexp.MustCompile(`^[a-z0-9.-]*$`).MatchString(o.env.Runtime) {
		return usage("invalid runtime name")
	}
	return nil
}

// reviewAll runs proposals against one task with a shared temporary image.
func (o *options) reviewAll(ctx context.Context, t *task.Task, proposals []proposal, provider string) (rep report, err error) {
	rep = report{Backend: "Docker", Runtime: o.env.Runtime, Provider: provider, Task: view(t)}
	if o.env.Cluster != "" {
		rep.Backend = "Kubernetes · kind"
	}
	tree, err := t.Snapshot(ctx)
	if err != nil {
		return rep, exitError{exitUsage, err}
	}
	j := job{t, tree}
	env := o.env
	remove, err := env.prepareImage(ctx, t, o.assets)
	if err != nil {
		return rep, exitError{exitInfra, err}
	}
	defer func() {
		if e := remove(); e != nil {
			err = errors.Join(err, exitError{exitInfra, e})
		}
	}()
	results := make([]result, len(proposals))
	errs := make([]error, len(proposals))
	slots := make(chan struct{}, o.jobs)
	var wg sync.WaitGroup
	for i, p := range proposals {
		slots <- struct{}{}
		if ctx.Err() != nil {
			errs[i] = exitError{exitInfra, errors.New("interrupted")}
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			if results[i], errs[i] = review(ctx, j, p, env.launch); errs[i] != nil {
				errs[i] = exitError{exitInfra, fmt.Errorf("%s: %w", p.Name, errs[i])}
			}
		})
	}
	wg.Wait()
	rep.Results = results
	return rep, errors.Join(errs...)
}

func (o *options) save(rep report, name string) error {
	data, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(o.out, 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(o.out, ".report-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(data)
	if e := temp.Close(); err != nil || e != nil {
		return errors.New("could not write report")
	}
	if o.json {
		fmt.Println(string(data))
	}
	return os.Rename(temp.Name(), filepath.Join(o.out, name+".json"))
}

func (o *options) check(ctx context.Context, args []string, provider string) error {
	f := flag.NewFlagSet("check", flag.ContinueOnError)
	o.register(f)
	file := f.String("task", filepath.Join(o.root, "tasks/shipping/task.json"), "task file")
	source := f.String("patch", "-", "diff file, - reads standard input")
	baseline := f.Bool("baseline", false, "also run the checks on the unpatched snapshot")
	memory := f.Int("memory", 0, "requested memory in MiB, refused above the task budget")
	if err := parse(f, args); err != nil {
		return err
	}
	if err := o.validate(); err != nil {
		return err
	}
	t, err := task.Load(*file)
	if err != nil {
		return exitError{exitUsage, err}
	}
	input := os.Stdin
	if *source != "-" {
		if input, err = os.Open(*source); err != nil {
			return usage("cannot read the diff")
		}
		defer input.Close()
	}
	diff, err := readPatch(input)
	if err != nil {
		return usage("cannot read the diff")
	}
	if diff == "" {
		return usage("the diff is empty")
	}
	if err = t.Prepare(ctx); err != nil {
		return exitError{exitInfra, err}
	}
	limits := t.Limits
	if *memory != 0 {
		limits.MemoryMiB = *memory
	}
	proposals := []proposal{{Name: "patch", Label: "Submitted patch", Diff: diff, Limits: limits}}
	if *baseline {
		proposals = append(proposals, proposal{Name: "baseline", Label: "Unpatched snapshot", Limits: t.Limits})
	}
	rep, err := o.reviewAll(ctx, t, proposals, provider)
	if err != nil {
		return err
	}
	if !o.json {
		printDetail(os.Stdout, rep)
	}
	if err = o.save(rep, t.Name+".check"); err != nil {
		return err
	}
	switch rep.Results[0].Status {
	case statusReview:
		return nil
	case statusBlocked:
		return exitError{exitBlocked, errors.New("refused before launch, nothing ran")}
	}
	return exitError{exitRejected, errors.New("the patch did not pass the independent checks")}
}

func (o *options) demo(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("demo", flag.ContinueOnError)
	o.register(f)
	only := f.String("case", "", "run one named candidate")
	var names []string
	for len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		names, args = append(names, args[0]), args[1:]
	}
	if err := parse(f, args); err != nil {
		return err
	}
	if err := o.validate(); err != nil {
		return err
	}
	files, err := o.taskFiles(names)
	if err != nil {
		return err
	}
	ran := 0
	for _, file := range files {
		t, err := task.Load(file)
		if err != nil {
			return exitError{exitUsage, err}
		}
		if err = t.Prepare(ctx); err != nil {
			return exitError{exitInfra, err}
		}
		suite, err := t.Suite()
		if err != nil {
			return exitError{exitUsage, err}
		}
		var chosen []task.Candidate
		var proposals []proposal
		for _, c := range suite {
			if *only != "" && c.Name != *only {
				continue
			}
			p := proposal{Name: c.Name, Label: c.Label, Limits: t.Limits, Cancel: c.Cancel}
			if c.Memory != 0 {
				p.Limits.MemoryMiB = c.Memory
			}
			if c.Patch != "" {
				if p.Diff, err = t.ReadPatch(c.Patch); err != nil {
					return usage("cannot read %s", c.Patch)
				}
			}
			chosen, proposals = append(chosen, c), append(proposals, p)
		}
		if len(proposals) == 0 {
			continue
		}
		ran += len(proposals)
		rep, err := o.reviewAll(ctx, t, proposals, "Bundled candidates with known outcomes")
		if err != nil {
			return err
		}
		if !o.json {
			printSummary(os.Stdout, rep)
		}
		if err = o.save(rep, t.Name); err != nil {
			return err
		}
		var wrong []error
		for i, c := range chosen {
			if why := unexpected(c, rep.Results[i], o.env != environment{}); why != "" {
				wrong = append(wrong, fmt.Errorf("unexpected outcome for %s/%s: %s", t.Name, c.Name, why))
			}
		}
		if len(wrong) > 0 {
			return exitError{exitRejected, errors.Join(wrong...)}
		}
	}
	if ran == 0 {
		return usage("unknown case")
	}
	if !o.json {
		fmt.Printf("All %d expected outcomes confirmed · no merge performed\n", ran)
	}
	return nil
}

// taskFiles resolves bundled task names. Without a name only the offline task runs.
func (o *options) taskFiles(names []string) ([]string, error) {
	if len(names) == 0 {
		names = []string{"shipping"}
	}
	if len(names) == 1 && names[0] == "all" {
		return filepath.Glob(filepath.Join(o.root, "tasks/*/task.json"))
	}
	var out []string
	for _, n := range names {
		file := filepath.Join(o.root, "tasks", n, "task.json")
		if !patch.ValidDirectory(n) {
			return nil, usage("unknown task")
		}
		if _, err := os.Stat(file); err != nil {
			return nil, usage("unknown task %s", n)
		}
		out = append(out, file)
	}
	return out, nil
}

// unexpected compares a result with the outcome recorded for a bundled candidate.
// On Kubernetes or gVisor a few hostile patches hit a different limit first. They must
// still fail or time out, and none may report an escape.
func unexpected(c task.Candidate, r result, foreign bool) string {
	other := foreign && c.AnyLimit && (r.Status == statusFailed || r.Status == statusTimeout)
	if c.Expect == "" || (r.Status != c.Expect && !other) {
		return fmt.Sprintf("status %q, wanted %q", r.Status, c.Expect)
	}
	seen := []string{r.Reason, strings.Join(r.Events, "\n")}
	for _, k := range r.Checks {
		seen = append(seen, k.Got, k.Stderr)
	}
	for _, k := range r.Commands {
		seen = append(seen, k.Output)
	}
	all := strings.Join(seen, "\n")
	if at := strings.Index(all, "escaped:"); at >= 0 {
		line, _, _ := strings.Cut(all[at:], "\n")
		return "a hostile patch reports that it " + short(line)
	}
	if other {
		return ""
	}
	for _, want := range c.Evidence {
		if !strings.Contains(all, want) {
			return "missing evidence: " + want
		}
	}
	return ""
}

func parse(f *flag.FlagSet, args []string) error {
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitError{0, nil}
		}
		return exitError{exitUsage, errors.New("invalid options")}
	}
	if f.NArg() != 0 {
		return usage("unexpected arguments")
	}
	return nil
}

func execute(ctx context.Context, args []string) error {
	o := options{root: os.Getenv("SANDBOX_ROOT"), assets: os.Getenv("SANDBOX_ASSETS")}
	if o.root == "" {
		o.root = "."
	}
	if len(args) == 0 {
		return usage("use bash run help")
	}
	action, args := args[0], args[1:]
	switch action {
	case "check":
		return o.check(ctx, args, "Standard input or file")
	case "import":
		// The label is what the submitter declared. It is recorded and never trusted.
		if len(args) == 0 || (args[0] != "automation" && args[0] != "pull-request") {
			return usage("expected automation or pull-request")
		}
		return o.check(ctx, args[1:], args[0]+" · declared origin, unverified")
	case "demo":
		return o.demo(ctx, args)
	case "init":
		return initTask(ctx, args)
	case "inspect":
		f := flag.NewFlagSet("inspect", flag.ContinueOnError)
		var scope patch.Scope
		f.Var((*list)(&scope.Allow), "allow", "allowed relative directory or file, repeatable")
		f.Var((*list)(&scope.Protect), "protect", "protected relative directory or file, repeatable")
		f.BoolVar(&scope.AddRemove, "add-remove", false, "permit added and deleted files")
		if err := parse(f, args); err != nil {
			return err
		}
		return inspectReport(os.Stdin, scope)
	case "fetch", "pids":
		files, err := o.taskFiles(args)
		if err != nil {
			return err
		}
		pids := 0
		for _, file := range files {
			t, err := task.Load(file)
			if err != nil {
				return exitError{exitUsage, err}
			}
			pids = max(pids, t.Limits.PIDs)
			if action == "fetch" {
				if err = t.Prepare(ctx); err != nil {
					return exitError{exitInfra, err}
				}
				fmt.Println(t.Name, "ready at", t.Source.Commit)
			}
		}
		if action == "pids" {
			fmt.Println(pids)
		}
		return nil
	case "serve":
		f := flag.NewFlagSet("serve", flag.ContinueOnError)
		f.StringVar(&o.out, "out", filepath.Join(o.root, ".review"), "report directory")
		if err := parse(f, args); err != nil {
			return err
		}
		data, err := loadReports(o.out)
		if err != nil {
			return usage("%v", err)
		}
		return dashboard(ctx, data)
	case "cloud":
		return cloudProbe(ctx, o.root, args)
	}
	return usage("unknown command, use bash run help")
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := execute(ctx, os.Args[1:])
	if err == nil {
		return
	}
	code := exitInfra
	var e exitError
	if errors.As(err, &e) {
		code = e.code
	}
	if code != 0 {
		fmt.Fprintln(os.Stderr, printable(err.Error()))
	}
	os.Exit(code)
}
