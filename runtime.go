package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"example.org/code-patch-sandbox/internal/protocol"
	"example.org/code-patch-sandbox/internal/task"
)

type environment struct {
	Image, Cluster, Config string
	Runtime                string // Docker runtime or Kubernetes RuntimeClass, empty for the default
	CPUs                   int    // engine size, because Docker rejects a larger limit
}

// stage is what the host recorded. Outputs feed the verdict and are reported there.
type stage struct {
	Name               string
	StartMS, ElapsedMS int64
	Clean              bool
	Digest             string            `json:",omitempty"`
	Posture            *protocol.Posture `json:",omitempty"`
	Summary            *protocol.Summary `json:",omitempty"`
	Canceled           bool              `json:",omitempty"`
	Expired            bool              `json:",omitempty"`
	Broken             string            `json:",omitempty"`
	Commands, Checks   []protocol.Output `json:"-"`
}

var errCanceled = errors.New("canceled")

func (e environment) tool(args []string) (string, []string) {
	if e.Cluster == "" {
		return "docker", args
	}
	return "kubectl", append([]string{"--kubeconfig", e.Config, "--context", "kind-" + e.Cluster, "--namespace", "review"}, args...)
}

func (e environment) command(ctx context.Context, input []byte, args ...string) (string, error) {
	exe, full := e.tool(args)
	cmd := exec.CommandContext(ctx, exe, full...)
	cmd.Stdin = bytes.NewReader(input)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s failed", exe, args[0])
	}
	return strings.TrimSpace(string(out)), nil
}

// dockerArgs holds every local isolation control. Nothing from the host is mounted,
// no log file is written and the image cannot add a writable volume (see image.go).
func dockerArgs(image, id, runtime string, b task.Limits) []string {
	access := "noexec,"
	if b.Exec {
		access = "exec," // Docker adds noexec unless told otherwise
	}
	args := []string{"create", "-i", "--pull=never", "--network=none", "--hostname=sandbox", "--no-healthcheck", "--log-driver=none"}
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "FTP_PROXY"} {
		args = append(args, "--env", key+"=", "--env", strings.ToLower(key)+"=")
	}
	if runtime != "" {
		args = append(args, "--runtime="+runtime)
	}
	return append(args,
		"--ipc=none", "--cgroupns=private", "--cap-drop=ALL", "--read-only", "--security-opt=no-new-privileges", "--user=65532:65532",
		"--name", id, "--label", "review="+id,
		fmt.Sprintf("--cpus=%.3f", float64(b.CPUMillis)/1000),
		fmt.Sprintf("--memory=%dm", b.MemoryMiB), fmt.Sprintf("--memory-swap=%dm", b.MemoryMiB),
		fmt.Sprintf("--pids-limit=%d", b.PIDs), "--ulimit=core=0", "--ulimit=msgqueue=0",
		"--tmpfs", fmt.Sprintf("/work:rw,nosuid,nodev,%ssize=%dm,nr_inodes=%d,uid=65532,gid=65532,mode=0700", access, b.DiskMiB, inodes(b)),
		"--tmpfs", "/tmp:ro,nosuid,nodev,noexec,size=4k,mode=0555", // gVisor would mount a writable one
		"--entrypoint=/worker", image, "run")
}

// sentryPIDs is headroom for a user-space kernel. Its own threads count toward the
// same process limit, and it aborts the whole sandbox when it cannot start one.
const sentryPIDs = 256

// inodes stops a patch from exhausting kernel memory with empty files.
func inodes(b task.Limits) int { return min(1024+b.DiskMiB*128, 65536) }

type object = map[string]any

func pod(image, id, runtime string, b task.Limits) []byte {
	limits := object{"cpu": fmt.Sprintf("%dm", b.CPUMillis), "memory": fmt.Sprintf("%dMi", b.MemoryMiB), "ephemeral-storage": "8Mi"}
	spec := object{
		"automountServiceAccountToken": false, "enableServiceLinks": false, "restartPolicy": "Never", "activeDeadlineSeconds": b.StageSeconds, "terminationGracePeriodSeconds": 1, "hostname": "sandbox",
		"securityContext": object{"runAsNonRoot": true, "runAsUser": 65532, "runAsGroup": 65532, "fsGroup": 65532, "seccompProfile": object{"type": "RuntimeDefault"}},
		"volumes": []object{
			{"name": "checkout", "emptyDir": object{"medium": "Memory", "sizeLimit": fmt.Sprintf("%dMi", b.DiskMiB)}},
			{"name": "closed", "emptyDir": object{"medium": "Memory", "sizeLimit": "1Mi"}}, // hides writable runtime mounts
		},
		"containers": []object{{"name": "worker", "image": image, "command": []string{"/worker"}, "args": []string{"run"}, "stdin": true, "stdinOnce": true, "imagePullPolicy": "Never",
			"securityContext": object{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": object{"drop": []string{"ALL"}}},
			"resources":       object{"limits": limits, "requests": object{"cpu": "250m", "memory": limits["memory"], "ephemeral-storage": "8Mi"}}, "volumeMounts": []object{{"name": "checkout", "mountPath": "/work"}, {"name": "closed", "mountPath": "/tmp", "readOnly": true}, {"name": "closed", "mountPath": "/dev/shm", "readOnly": true}}}},
	}
	if runtime != "" {
		spec["runtimeClassName"] = runtime
	}
	data, _ := json.Marshal(object{"apiVersion": "v1", "kind": "Pod", "metadata": object{"name": id, "labels": object{"review": id}}, "spec": spec})
	return data
}

// remove uses a separate deadline because the job's context may already be canceled.
// Verify absence via a successful listing. A failed runtime query is not evidence.
func (e environment) remove(id string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	var out string
	var err error
	if e.Cluster == "" {
		_, _ = e.command(ctx, nil, "rm", "-f", "-v", id)
		out, err = e.command(ctx, nil, "ps", "-aq", "--filter", "label=review="+id)
	} else {
		_, _ = e.command(ctx, nil, "delete", "pod", id, "--ignore-not-found", "--timeout=30s")
		out, err = e.command(ctx, nil, "get", "pods", "-l", "review="+id, "-o", "name")
	}
	return err == nil && out == ""
}

// collect reads signed frames in their only valid order. A missing token, an extra
// frame or trailing data marks the whole stage as broken. Returning early is safe
// because an incomplete stage can never pass.
func (s *stage) collect(r io.Reader, req protocol.Request, ready func() error) error {
	perOutput := int64(req.OutputBytes)*3 + 4096 // two base64 streams plus framing
	limit := perOutput*int64(len(req.Commands)+len(req.Cases)) + 64<<10
	lines := bufio.NewScanner(io.LimitReader(r, limit))
	lines.Buffer(nil, int(perOutput)+64<<10)
	for lines.Scan() {
		var f protocol.Frame
		if json.Unmarshal(lines.Bytes(), &f) != nil || f.Token != req.Token {
			s.Broken = "unsigned data on the control channel"
			return nil
		}
		if f.Kind == protocol.Problem {
			if s.Digest == "" {
				return fmt.Errorf("sandbox refused to start: %s", f.Problem)
			}
			s.Broken = f.Problem
			return nil
		}
		switch {
		case f.Kind == protocol.Ready && s.Digest == "" && f.Digest != "":
			s.Digest, s.Posture = f.Digest, f.Posture
			if err := ready(); err != nil {
				return err
			}
		case f.Kind == protocol.Command && s.Digest != "" && f.Output != nil && len(s.Commands) < len(req.Commands) && len(s.Checks) == 0:
			s.Commands = append(s.Commands, *f.Output)
		case f.Kind == protocol.Check && s.Digest != "" && f.Output != nil && len(s.Checks) < len(req.Cases) && len(s.Commands) == len(req.Commands):
			s.Checks = append(s.Checks, *f.Output)
		case f.Kind == protocol.Done && s.Digest != "" && f.Summary != nil:
			s.Summary = f.Summary
			return nil
		default:
			s.Broken = "unexpected message on the control channel"
			return nil
		}
	}
	s.Broken = "the sandbox stopped early"
	return nil
}

// killedForMemory asks the runtime why an environment stopped without a result. The
// kernel may have chosen the supervisor, or the whole pod, instead of one process.
func (e environment) killedForMemory(ctx context.Context, id string) bool {
	query, want := []string{"inspect", "-f", "{{.State.OOMKilled}}", id}, "true"
	if e.Cluster != "" {
		query, want = []string{"get", "pod", id, "-o", "jsonpath={.status.containerStatuses[0].state.terminated.reason}"}, "OOMKilled"
	}
	for range 10 {
		state, err := e.command(ctx, nil, query...)
		if err != nil || state != "" {
			return state == want
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

func (e environment) launch(parent context.Context, req protocol.Request, b task.Limits, interrupt bool) (s stage, err error) {
	begin := time.Now()
	s.Name = req.Stage
	req.Networkless = e.Cluster == ""
	req.HostKernel = e.Runtime == ""
	if e.CPUs > 0 {
		b.CPUMillis = min(b.CPUMillis, e.CPUs*1000)
	}
	if e.Runtime != "" {
		b.PIDs += sentryPIDs
	}
	id := "review-" + strings.ToLower(rand.Text()[:16])
	data, err := json.Marshal(req)
	if err != nil {
		return s, err
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(b.StageSeconds)*time.Second)
	defer cancel()
	defer func() {
		s.Clean = e.remove(id)
		s.ElapsedMS = time.Since(begin).Milliseconds()
		if !s.Clean {
			err = fmt.Errorf("cleanup unconfirmed for %s", id)
		}
	}()
	attach := []string{"start", "-a", "-i", id}
	if e.Cluster == "" {
		_, err = e.command(ctx, nil, dockerArgs(e.Image, id, e.Runtime, b)...)
	} else {
		if _, err = e.command(ctx, pod(e.Image, id, e.Runtime, b), "create", "-f", "-"); err == nil {
			_, err = e.command(ctx, nil, "wait", "pod/"+id, "--for=condition=Ready", "--timeout=60s")
		}
		attach = []string{"attach", "-i", "-q", id, "-c", "worker"}
	}
	if err != nil {
		return s, err
	}
	exe, args := e.tool(attach)
	link, unlink := context.WithCancel(ctx)
	defer unlink()
	cmd := exec.CommandContext(link, exe, args...)
	cmd.Stdin = bytes.NewReader(data)
	cmd.WaitDelay = 2 * time.Second
	pipe, writer, err := os.Pipe()
	if err != nil {
		return s, err
	}
	defer pipe.Close()
	cmd.Stdout = writer
	err = cmd.Start()
	writer.Close()
	if err != nil {
		return s, err
	}
	err = s.collect(pipe, req, func() error {
		s.StartMS = time.Since(begin).Milliseconds()
		if interrupt {
			return errCanceled
		}
		return nil
	})
	deadline := ctx.Err() != nil
	unlink()
	_ = cmd.Wait()
	switch {
	case errors.Is(err, errCanceled):
		s.Canceled = true
		return s, nil
	case err != nil:
		return s, err
	case parent.Err() != nil:
		return s, errors.New("interrupted")
	case s.Digest == "":
		return s, errors.New("sandbox produced no result, check the engine and image")
	case s.Summary == nil && deadline:
		s.Expired = true
	case s.Broken != "" && e.killedForMemory(ctx, id):
		s.Broken = eventMemory
	}
	return s, nil
}
