package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"example.org/code-patch-sandbox/internal/shipping"
)

type environment struct {
	Image, Cluster, Config string
}

type stage struct {
	Name               string
	StartMS, ElapsedMS int64
	Clean              bool
	Data               shipping.Reply
}

func (e environment) command(ctx context.Context, input []byte, args ...string) (string, error) {
	exe := "docker"
	if e.Cluster != "" {
		exe = "kubectl"
		args = append([]string{"--kubeconfig", e.Config, "--context", "kind-" + e.Cluster, "--namespace", "review", "--request-timeout=8s"}, args...)
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Stdin = bytes.NewReader(input)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s failed", exe, args[0])
	}
	if len(out) > 16384 {
		return "", fmt.Errorf("worker output limit exceeded")
	}
	return strings.TrimSpace(string(out)), nil
}

func dockerArgs(image, id, arg string, b budget) []string {
	return []string{"run", "-d", "--pull=never", "--network=none",
		"--env", "HTTP_PROXY=", "--env", "HTTPS_PROXY=", "--env", "ALL_PROXY=", "--env", "NO_PROXY=", "--env", "FTP_PROXY=",
		"--env", "http_proxy=", "--env", "https_proxy=", "--env", "all_proxy=", "--env", "no_proxy=", "--env", "ftp_proxy=",
		"--ipc=none", "--cap-drop=ALL", "--read-only", "--security-opt=no-new-privileges", "--user=65532:65532",
		"--name", id, "--label", "review=" + id, fmt.Sprintf("--cpus=%.3f", float64(b.MilliCPU)/1000), fmt.Sprintf("--memory=%dm", b.MemoryMiB), fmt.Sprintf("--memory-swap=%dm", b.MemoryMiB), fmt.Sprintf("--pids-limit=%d", b.PIDs),
		"--tmpfs", fmt.Sprintf("/work:rw,nosuid,nodev,noexec,size=%dm,uid=65532,gid=65532,mode=0700", b.DiskMiB), "--log-opt", "max-size=64k", "--log-opt", "max-file=1", image, arg}
}

type object = map[string]any

func pod(image, id, arg string, b budget) []byte {
	limits := object{"cpu": fmt.Sprintf("%dm", b.MilliCPU), "memory": fmt.Sprintf("%dMi", b.MemoryMiB), "ephemeral-storage": "8Mi"}
	body := object{"apiVersion": "v1", "kind": "Pod", "metadata": object{"name": id, "labels": object{"review": id}}, "spec": object{
		"automountServiceAccountToken": false, "enableServiceLinks": false, "restartPolicy": "Never", "activeDeadlineSeconds": b.Seconds, "terminationGracePeriodSeconds": 1,
		"securityContext": object{"runAsNonRoot": true, "runAsUser": 65532, "runAsGroup": 65532, "fsGroup": 65532, "seccompProfile": object{"type": "RuntimeDefault"}},
		"volumes":         []object{{"name": "checkout", "emptyDir": object{"medium": "Memory", "sizeLimit": fmt.Sprintf("%dMi", b.DiskMiB)}}},
		"containers": []object{{"name": "worker", "image": image, "args": []string{arg}, "imagePullPolicy": "Never",
			"securityContext": object{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": object{"drop": []string{"ALL"}}},
			"resources":       object{"limits": limits, "requests": limits}, "volumeMounts": []object{{"name": "checkout", "mountPath": "/work"}}}},
	}}
	data, _ := json.Marshal(body)
	return data
}

// remove uses a separate deadline because the job's context may already be canceled.
// Verify absence via a successful listing. A failed runtime query is not evidence.
func (e environment) remove(id string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	var out string
	var err error
	if e.Cluster == "" {
		_, _ = e.command(ctx, nil, "rm", "-f", id)
		out, err = e.command(ctx, nil, "ps", "-aq", "--filter", "label=review="+id)
	} else {
		_, _ = e.command(ctx, nil, "delete", "pod", id, "--ignore-not-found", "--timeout=15s")
		out, err = e.command(ctx, nil, "get", "pods", "-l", "review="+id, "-o", "name")
	}
	return err == nil && out == ""
}

func (e environment) launch(parent context.Context, req shipping.Request, b budget, interrupt bool) (s stage, err error) {
	begin := time.Now()
	s.Name = req.Phase
	id := fmt.Sprintf("review-%x", rand.Text()[:8])
	data, _ := json.Marshal(req)
	arg := base64.RawStdEncoding.EncodeToString(data)
	ctx, cancel := context.WithTimeout(parent, time.Duration(b.Seconds)*time.Second)
	defer cancel()
	defer func() {
		s.Clean = e.remove(id)
		s.ElapsedMS = time.Since(begin).Milliseconds()
		if !s.Clean {
			err = fmt.Errorf("cleanup unconfirmed for %s", id)
		}
	}()
	if e.Cluster == "" {
		_, err = e.command(ctx, nil, dockerArgs(e.Image, id, arg, b)...)
	} else {
		_, err = e.command(ctx, pod(e.Image, id, arg, b), "create", "-f", "-")
	}
	if err != nil {
		return s, err
	}
	for {
		select {
		case <-ctx.Done():
			return s, fmt.Errorf("worker deadline or interrupt before result")
		case <-time.After(75 * time.Millisecond):
		}
		output, logErr := e.command(ctx, nil, "logs", id, "--tail=3")
		if logErr != nil {
			continue
		} // A Kubernetes pod may still be starting.
		first, body, ok := strings.Cut(output, "\n")
		if first != "START" {
			continue
		}
		if s.StartMS == 0 {
			s.StartMS = time.Since(begin).Milliseconds()
		}
		if interrupt && !ok {
			s.Data.Canceled = true
			return s, nil
		}
		if ok {
			if json.Unmarshal([]byte(body), &s.Data) != nil || s.Data.Hash != shipping.Digest(req.Patch) || s.Data.Canceled {
				return s, fmt.Errorf("invalid worker evidence")
			}
			return s, nil
		}
	}
}
