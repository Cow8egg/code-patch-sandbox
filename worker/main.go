// Command worker runs exactly one approved checkout in an ephemeral Linux sandbox.
package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"syscall"
	"time"

	"example.org/code-patch-sandbox/internal/shipping"
)

func run(dir string, req shipping.Request, started func()) (shipping.Reply, error) {
	var out shipping.Reply
	view, err := shipping.Apply(dir, req)
	if err != nil {
		return out, err
	}
	out.Hash = shipping.Digest(view)
	started()
	if req.Phase == "evaluate" {
		type answer struct {
			values []string
			err    error
		}
		done := make(chan answer, 1)
		go func() { values, e := shipping.Observe(view, req.Inputs); done <- answer{values, e} }()
		select {
		case a := <-done:
			out.Values, err = a.values, a.err
		case <-time.After(3 * time.Second):
			out.TimedOut = true
		}
	}
	var usage syscall.Rusage
	if e := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); e != nil {
		return out, e
	}
	out.CPUSeconds = float64(usage.Utime.Nano()+usage.Stime.Nano()) / 1e9
	return out, err
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "serve" {
		serve()
		return
	}
	if len(os.Args) != 2 || os.Geteuid() == 0 {
		os.Exit(2)
	}
	data, err := base64.RawStdEncoding.DecodeString(os.Args[1])
	var req shipping.Request
	if err != nil || json.Unmarshal(data, &req) != nil {
		os.Exit(2)
	}
	for _, key := range []string{"GOOGLE_APPLICATION_CREDENTIALS", "AWS_ACCESS_KEY_ID", "AZURE_CLIENT_SECRET", "GITHUB_TOKEN", "CI_JOB_TOKEN"} {
		if _, ok := os.LookupEnv(key); ok {
			os.Exit(3)
		}
	}
	if _, err = os.Stat("/var/run/secrets/kubernetes.io/serviceaccount/token"); !os.IsNotExist(err) {
		os.Exit(3)
	}
	timer := time.AfterFunc(15*time.Second, func() { os.Exit(4) })
	defer timer.Stop()
	out, err := run("/work", req, func() { fmt.Println("START") })
	if err != nil || json.NewEncoder(os.Stdout).Encode(out) != nil {
		os.Exit(1)
	}
}
