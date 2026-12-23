package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"example.org/code-patch-sandbox/internal/task"
)

func randomName(prefix string) (string, error) {
	b := make([]byte, 6)
	_, err := rand.Read(b)
	return fmt.Sprintf("%s%x", prefix, b), err
}

// initTask writes a starter task for the reader's own repository. Its only check
// fails on purpose until someone replaces it with a real expectation.
func initTask(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("init", flag.ContinueOnError)
	repo := f.String("repo", ".", "local Git repository")
	rev := f.String("rev", "HEAD", "commit to snapshot")
	image := f.String("image", "", "toolchain image, for example python:3.14-alpine")
	dir := f.String("dir", "", "new directory for the task, outside the repository")
	var allow list
	f.Var(&allow, "allow", "editable relative directory or file, repeatable")
	if err := parse(f, args); err != nil {
		return err
	}
	if *image == "" || *dir == "" || len(allow) == 0 {
		return usage("init needs -repo, -image, -allow and -dir")
	}
	root, err := filepath.Abs(*repo)
	if err != nil {
		return err
	}
	head, err := exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "--verify", *rev+"^{commit}").Output()
	if err != nil {
		return usage("no such commit in -repo")
	}
	if !strings.Contains(*image, "@") {
		digests, e := docker(ctx, "image", "inspect", "-f", "{{join .RepoDigests \" \"}}", *image)
		if e != nil {
			if _, e = docker(ctx, "pull", "-q", *image); e == nil {
				digests, e = docker(ctx, "image", "inspect", "-f", "{{join .RepoDigests \" \"}}", *image)
			}
		}
		_, digest, ok := strings.Cut(strings.Split(digests, " ")[0], "@")
		if e != nil || !ok {
			return usage("could not resolve the image to a digest")
		}
		*image += "@" + digest
	}
	name := strings.ToLower(filepath.Base(root))
	t := task.Task{
		Name: name, Description: "Describe the change you expect.", Source: task.Source{Repo: root, Commit: strings.TrimSpace(string(head))},
		Image: *image, Allow: allow, Protect: []string{}, ChecksFile: "checks.json",
		Limits: task.Limits{CPUMillis: 2000, MemoryMiB: 1024, DiskMiB: 512, PIDs: 256, StageSeconds: 300, CommandSeconds: 120, OutputKiB: 64, Exec: true},
	}
	checks := task.Checks{Cases: []task.Case{{Name: "Replace this with a real expectation", Argv: []string{"echo", "observed"}, Want: "expected\n"}}}
	if err = os.Mkdir(*dir, 0700); err != nil {
		return usage("-dir must be a new directory")
	}
	for file, v := range map[string]any{"task.json": t, "checks.json": checks} {
		data, e := json.MarshalIndent(v, "", "  ")
		if e == nil {
			e = os.WriteFile(filepath.Join(*dir, file), append(data, '\n'), 0600)
		}
		err = errors.Join(err, e)
	}
	if err == nil {
		_, err = task.Load(filepath.Join(*dir, "task.json"))
	}
	if err != nil {
		return err
	}
	fmt.Printf("Wrote %s and %s. Edit both, then: git diff | bash run check -task %s\n", filepath.Join(*dir, "task.json"), filepath.Join(*dir, "checks.json"), filepath.Join(*dir, "task.json"))
	return nil
}
