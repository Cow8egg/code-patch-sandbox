package main

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"time"
)

// closed confirms that a writable root was not replaced by smaller writable mounts.
// Runtimes add some on their own: gVisor puts one on /tmp, Kubernetes on /dev/shm.
func closed(dirs ...string) error {
	for _, dir := range dirs {
		name := filepath.Join(dir, ".probe")
		f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			f.Close()
			os.Remove(name)
			return errors.New("refusing to run with a writable directory outside the workspace")
		}
	}
	return nil
}

// cutOff waits until connections to a known listener fail. Network plugins apply a
// policy some time after a pod starts, so without this wait the first command could
// still reach the network. The target must answer when no policy applies.
func cutOff(target string, patience time.Duration) error {
	if host, _, err := net.SplitHostPort(target); err != nil || host == "" {
		return errors.New("refusing to run without a way to verify the network policy")
	}
	blocked := 0
	for end := time.Now().Add(patience); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		c, err := net.DialTimeout("tcp", target, 400*time.Millisecond)
		if err == nil {
			c.Close()
			blocked = 0
			continue
		}
		if blocked++; blocked == 3 {
			return nil
		}
	}
	return errors.New("refusing to run because the network policy is not enforced")
}
