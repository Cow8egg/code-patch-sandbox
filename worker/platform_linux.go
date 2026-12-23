package main

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"example.org/code-patch-sandbox/internal/protocol"
)

const (
	prSetDumpable       = 4
	prSetChildSubreaper = 36
	readOnlyFlag        = 1
	rlimitMessageQueue  = 12
)

func prctl(option, value uintptr) error {
	if _, _, e := syscall.RawSyscall(syscall.SYS_PRCTL, option, value, 0); e != 0 {
		return e
	}
	return nil
}

// hide makes /proc/<supervisor>/{fd,mem,environ} unreadable for processes with the
// same user id, blocks ptrace, and adopts orphans so that none can escape the sweep.
func hide() error {
	return errors.Join(prctl(prSetDumpable, 0), prctl(prSetChildSubreaper, 1))
}

// launch lowers limits, volunteers for the OOM killer and becomes the command.
func launch(argv []string) error {
	_ = os.WriteFile("/proc/self/oom_score_adj", []byte("1000"), 0)
	// Runtimes mount a writable /dev/mqueue, a store outside the disk limit. A zero
	// message queue limit makes it unusable.
	for resource, limit := range map[int]uint64{syscall.RLIMIT_CORE: 0, syscall.RLIMIT_NOFILE: 1024, rlimitMessageQueue: 0} {
		if err := syscall.Setrlimit(resource, &syscall.Rlimit{Cur: limit, Max: limit}); err != nil {
			return err
		}
	}
	name, err := exec.LookPath(argv[0])
	if err != nil {
		return errors.New("command not found in the image")
	}
	return syscall.Exec(name, argv, os.Environ())
}

// killOthers signals every process in the sandbox except this one. The kernel walks
// the list under one lock, so a fork bomb cannot outrun it.
func killOthers() {
	if confined() {
		_ = syscall.Kill(-1, syscall.SIGKILL)
	}
}

// confined is true only in a private PID namespace that this worker owns. Elsewhere
// a signal to every process would hit the machine, so commands refuse to start.
func confined() bool {
	comm, _ := os.ReadFile("/proc/1/comm")
	return os.Getpid() == 1 || string(comm) == "worker\n"
}

// sweep returns how many processes had to be killed after the command ended.
func sweep() int {
	killed := 0
	killOthers()
	for {
		var status syscall.WaitStatus
		_, err := syscall.Wait4(-1, &status, 0, nil)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return killed
		}
		if status.Signaled() && status.Signal() == syscall.SIGKILL {
			killed++
		}
	}
}

func inspectSelf() (measured, error) {
	var m measured
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return m, err
	}
	caps := uint64(0)
	for line := range strings.SplitSeq(string(data), "\n") {
		key, value, _ := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		switch key {
		case "CapInh", "CapPrm", "CapEff", "CapBnd", "CapAmb":
			n, e := strconv.ParseUint(value, 16, 64)
			if e != nil {
				return m, e
			}
			caps |= n
		case "NoNewPrivs":
			m.NoNewPrivs = value == "1"
		case "Seccomp":
			m.Seccomp = value == "2"
		}
	}
	m.Capabilities = "none"
	if caps != 0 {
		m.Capabilities = strconv.FormatUint(caps, 16)
	}
	m.UID = os.Geteuid()
	var root syscall.Statfs_t
	if err = syscall.Statfs("/", &root); err != nil {
		return m, err
	}
	m.ReadOnlyRoot = root.Flags&readOnlyFlag != 0
	links, err := net.Interfaces()
	if err != nil {
		return m, err
	}
	for _, l := range links {
		// Kernels add address-less tunnel templates to every namespace.
		if addrs, e := l.Addrs(); e != nil || len(addrs) > 0 || l.Flags&net.FlagUp != 0 {
			m.Interfaces = append(m.Interfaces, l.Name)
		}
	}
	version, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	m.Kernel = strings.TrimSpace(string(version))
	return m, nil
}

func counters() protocol.Summary {
	var out protocol.Summary
	for _, who := range []int{syscall.RUSAGE_SELF, syscall.RUSAGE_CHILDREN} {
		var u syscall.Rusage
		if syscall.Getrusage(who, &u) == nil {
			out.CPUSeconds += float64(u.Utime.Nano()+u.Stime.Nano()) / 1e9
		}
	}
	field := func(file, key string) int64 {
		data, _ := os.ReadFile("/sys/fs/cgroup/" + file)
		for line := range strings.SplitSeq(string(data), "\n") {
			name, value, found := strings.Cut(line, " ")
			if !found {
				name, value = "", name
			}
			if name == key {
				n, _ := strconv.ParseInt(value, 10, 64)
				return n
			}
		}
		return 0
	}
	out.PIDLimitHits = field("pids.events", "max")
	out.MemoryKills = field("memory.events", "oom_kill")
	out.PeakMemoryMiB = field("memory.peak", "") >> 20
	return out
}
