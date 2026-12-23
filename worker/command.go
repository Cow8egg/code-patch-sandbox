package main

import (
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"example.org/code-patch-sandbox/internal/protocol"
)

// command runs one argv array without a shell, then kills everything it left behind.
func (s *supervisor) command(argv []string, stdin string) (o protocol.Output) {
	begin := time.Now()
	defer func() { o.ElapsedMS = time.Since(begin).Milliseconds() }()
	o.Exit = 127
	if !confined() {
		return o
	}
	cmd := exec.Command(s.self, append([]string{"exec"}, argv...)...)
	cmd.Dir = s.path("src")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8", "HOME=" + s.path("home"), "TMPDIR=" + s.path("tmp")}
	for k, v := range s.req.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	var pipes [3][2]*os.File
	for i := range pipes {
		r, w, err := os.Pipe()
		if err != nil {
			return o
		}
		defer r.Close()
		defer w.Close()
		pipes[i] = [2]*os.File{r, w}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = pipes[0][0], pipes[1][1], pipes[2][1]
	if cmd.Start() != nil {
		return o
	}
	pipes[0][0].Close()
	pipes[1][1].Close()
	pipes[2][1].Close()

	var flooded, late atomic.Bool
	var readers sync.WaitGroup
	for i, dest := range []*[]byte{&o.Stdout, &o.Stderr} {
		readers.Go(func() {
			data, _ := io.ReadAll(io.LimitReader(pipes[i+1][0], int64(s.req.OutputBytes)+1))
			if len(data) > s.req.OutputBytes {
				data = data[:s.req.OutputBytes]
				flooded.Store(true)
				killOthers()
			}
			*dest = data
		})
	}
	go func() {
		_, _ = io.WriteString(pipes[0][1], stdin)
		pipes[0][1].Close()
	}()
	timer := time.AfterFunc(time.Duration(s.req.CommandSeconds)*time.Second, func() { late.Store(true); killOthers() })
	state, err := cmd.Process.Wait()
	if err == nil {
		o.Exit = state.ExitCode()
	}
	timer.Stop()
	o.Leftovers = sweep()
	readers.Wait()
	o.TimedOut, o.Flooded = late.Load(), flooded.Load()
	return o
}
