package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"example.org/code-patch-sandbox/internal/task"
)

func docker(ctx context.Context, args ...string) (string, error) {
	return environment{}.command(ctx, nil, args...)
}

// prepareImage adds the static worker to the pinned toolchain image under a random
// tag. The returned function removes the tag and reports whether that worked.
func (e *environment) prepareImage(ctx context.Context, t *task.Task, assets string) (func() error, error) {
	size, err := docker(ctx, "info", "-f", "{{.NCPU}}")
	if err != nil {
		return nil, errors.New("no Docker engine is reachable")
	}
	if e.CPUs, err = strconv.Atoi(size); err != nil {
		return nil, err
	}
	base := t.Image
	if base == task.BundledImage {
		base = "scratch"
	} else if _, err := docker(ctx, "image", "inspect", "-f", "{{.Id}}", base); err != nil {
		if _, err = docker(ctx, "pull", "-q", base); err != nil {
			return nil, errors.New("could not pull the pinned image")
		}
	}
	id, err := randomName("patch-")
	if err != nil {
		return nil, err
	}
	e.Image = "review-local:" + id
	remove := func() error {
		c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if _, err := docker(c, "image", "rm", e.Image); err != nil {
			return fmt.Errorf("temporary image %s was not removed", e.Image)
		}
		return nil
	}
	if _, err = docker(ctx, "build", "-q", "--network=none", "--provenance=false", "--build-arg", "BASE="+base, "-t", e.Image, assets); err != nil {
		return nil, errors.New("could not add the worker to the task image")
	}
	raw, err := docker(ctx, "image", "inspect", "-f", "{{json .Config.Volumes}}", e.Image)
	if err == nil {
		err = noVolumes(raw)
	}
	if err == nil && e.Cluster != "" {
		cmd := exec.CommandContext(ctx, "kind", "load", "docker-image", e.Image, "--name", e.Cluster)
		if cmd.Run() != nil {
			err = errors.New("could not load the image into the cluster")
		}
	}
	if err != nil {
		return nil, errors.Join(err, remove())
	}
	return remove, nil
}

// noVolumes refuses images that declare a VOLUME. Docker would back it with a
// writable host directory outside the disk limit, even on a read-only root.
func noVolumes(raw string) error {
	var volumes map[string]any
	if json.Unmarshal([]byte(strings.TrimSpace(raw)), &volumes) != nil || len(volumes) > 0 {
		return errors.New("the image declares a writable volume, which would bypass the disk limit")
	}
	return nil
}
