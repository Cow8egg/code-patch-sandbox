package task

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"example.org/code-patch-sandbox/internal/patch"
)

const (
	maxFiles    = 20000
	maxSnapshot = 24 << 20
)

// git ignores user configuration, hooks, replacement objects and lazy fetches, so a
// local setting cannot change which bytes a commit id stands for.
func git(ctx context.Context, repo string, stdin []byte, extra []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.autocrlf=false", "-c", "protocol.allow=never", "-c", "protocol.https.allow=always"}, args...)...)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C"}, extra...)
	cmd.Stdin = bytes.NewReader(stdin)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s failed", args[0])
	}
	return out, nil
}

// Snapshot reads the pinned commit straight from the object database. Nothing is
// checked out on the host and uncommitted work is never included.
func (t *Task) Snapshot(ctx context.Context) (patch.Tree, error) {
	repo := t.resolve(t.Source.Repo)
	list, err := git(ctx, repo, nil, nil, "ls-tree", "-r", "-z", "--full-tree", t.Source.Commit+"^{commit}")
	if err != nil {
		if t.Source.Fetch != "" || t.Source.Project != "" {
			return nil, errors.New("snapshot not available, run: bash run fetch " + t.Name)
		}
		return nil, errors.New("source.repo does not contain source.commit")
	}
	var files []patch.File
	var ids []string
	var want bytes.Buffer
	for entry := range strings.SplitSeq(strings.TrimSuffix(string(list), "\x00"), "\x00") {
		meta, name, ok := strings.Cut(entry, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 {
			return nil, errors.New("empty or unreadable snapshot")
		}
		if f[1] != "blob" {
			return nil, errors.New("submodules are not supported")
		}
		files = append(files, patch.File{Path: name, Mode: f[0]})
		ids = append(ids, f[2])
		fmt.Fprintln(&want, f[2])
	}
	if len(files) > maxFiles {
		return nil, errors.New("snapshot has too many files")
	}
	blobs, err := git(ctx, repo, want.Bytes(), nil, "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	if len(blobs) > maxSnapshot {
		return nil, errors.New("snapshot exceeds 24 MiB")
	}
	r := bufio.NewReader(bytes.NewReader(blobs))
	for i := range files {
		head, e := r.ReadString('\n')
		f := strings.Fields(head)
		if e != nil || len(f) != 3 || f[0] != ids[i] || f[1] != "blob" {
			return nil, errors.New("snapshot object missing")
		}
		size, e := strconv.Atoi(f[2])
		if e != nil || size < 0 || size > maxSnapshot {
			return nil, errors.New("snapshot object invalid")
		}
		data := make([]byte, size)
		if _, e = io.ReadFull(r, data); e != nil {
			return nil, e
		}
		if _, e = r.Discard(1); e != nil {
			return nil, e
		}
		blob := append(fmt.Appendf(nil, "blob %d\x00", size), data...)
		if id := ids[i]; id != fmt.Sprintf("%x", sha1.Sum(blob)) && id != fmt.Sprintf("%x", sha256.Sum256(blob)) {
			return nil, errors.New("snapshot object is corrupt")
		}
		if bytes.Equal(data, t.raw) {
			return nil, errors.New("the checks file is part of the snapshot, so the patched code could read the expected values")
		}
		files[i].Data = data
	}
	return patch.NewTree(files)
}

// Prepare recreates a fetchable or bundled snapshot. The pinned commit id verifies it.
func (t *Task) Prepare(ctx context.Context) error {
	repo := t.resolve(t.Source.Repo)
	if t.Source.Fetch == "" && t.Source.Project == "" {
		return nil
	}
	if _, err := git(ctx, repo, nil, nil, "cat-file", "-e", t.Source.Commit+"^{commit}"); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(repo), 0700); err != nil {
		return err
	}
	if _, err := git(ctx, filepath.Dir(repo), nil, nil, "init", "-q", "--object-format=sha1", "-b", "snapshot", repo); err != nil {
		return err
	}
	if t.Source.Fetch != "" {
		if !strings.HasPrefix(t.Source.Fetch, "https://") {
			return errors.New("source.fetch must be an https URL")
		}
		if _, err := git(ctx, repo, nil, nil, "fetch", "-q", "--depth=1", "--no-tags", t.Source.Fetch, t.Source.Commit); err != nil {
			return fmt.Errorf("could not fetch %s at the pinned commit", t.Name)
		}
		return nil
	}
	// A fixed identity and date make the fixture's commit id a pure function of its files.
	fixed := []string{"GIT_AUTHOR_NAME=fixture", "GIT_AUTHOR_EMAIL=fixture@example.org", "GIT_COMMITTER_NAME=fixture", "GIT_COMMITTER_EMAIL=fixture@example.org", "GIT_AUTHOR_DATE=1700000000 +0000", "GIT_COMMITTER_DATE=1700000000 +0000"}
	for _, args := range [][]string{{"--work-tree=" + t.resolve(t.Source.Project), "add", "-A", "."}, {"commit", "-q", "--allow-empty", "-m", "Bundled project"}} {
		if _, err := git(ctx, repo, nil, fixed, args...); err != nil {
			return err
		}
	}
	head, err := git(ctx, repo, nil, nil, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if id := strings.TrimSpace(string(head)); id != t.Source.Commit {
		return fmt.Errorf("bundled project commits as %s, but the task pins %s", id, t.Source.Commit)
	}
	return nil
}
