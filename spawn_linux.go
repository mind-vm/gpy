package gpy

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// workerPath is the running program, even if its file was replaced by an
// update meanwhile.
func workerPath() (string, error) { return "/proc/self/exe", nil }

var (
	spawnOnce sync.Once
	spawnCh   = make(chan func())
)

// startWorker starts a worker in its own process group, so that Ctrl-C only
// reaches the application. The kernel kills it when the thread that started
// it ends; therefore one thread is kept for this purpose.
func startWorker(cmd *exec.Cmd) error {
	spawnOnce.Do(func() {
		go func() {
			runtime.LockOSThread()
			for f := range spawnCh {
				f()
			}
		}()
	})
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	err := make(chan error, 1)
	spawnCh <- func() { err <- cmd.Start() }
	return <-err
}

// hardenWorker gives up all rights the worker does not need. It reports
// whether the system call filter is active.
func hardenWorker() bool {
	// If memory runs out, the kernel shall end a worker and not the
	// application.
	if f, err := os.OpenFile("/proc/self/oom_score_adj", os.O_WRONLY, 0); err == nil {
		f.WriteString("1000")
		f.Close()
	}
	// Shown by tools like top; otherwise the name would be "exe".
	if f, err := os.OpenFile("/proc/self/comm", os.O_WRONLY, 0); err == nil {
		f.WriteString("gpy-worker")
		f.Close()
	}
	limitResources()
	a, ok := secArchs[runtime.GOARCH]
	if !ok {
		return false
	}
	p := a.filter(uint32(os.Getpid()))
	prog := struct {
		n uint16
		p *bpfInsn
	}{uint16(len(p)), &p[0]}
	// The filter is installed for this thread and copied to all others.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const setNoNewPrivs, setModeFilter, flagTsync = 38, 1, 1
	if _, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, setNoNewPrivs, 1, 0, 0, 0, 0); e != 0 {
		return false
	}
	r, _, e := syscall.RawSyscall(a.seccomp, setModeFilter, flagTsync, uintptr(unsafe.Pointer(&prog)))
	runtime.KeepAlive(p)
	return e == 0 && r == 0
}

// limitData makes the kernel refuse memory beyond n bytes. The Go runtime
// then ends the process. The limit is never lowered, because memory areas
// of earlier runs still count.
func limitData(n int64) {
	if raceFactor > 1 {
		return // its shadow memory counts, too
	}
	var l syscall.Rlimit
	if syscall.Getrlimit(syscall.RLIMIT_DATA, &l) == nil && (l.Cur == ^uint64(0) || l.Cur < uint64(n)) {
		l.Cur = min(uint64(n), l.Max)
		syscall.Setrlimit(syscall.RLIMIT_DATA, &l)
	}
}

// residentMemory returns the private memory of a process, 0 if unknown.
func residentMemory(pid int) int64 {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/statm")
	f := strings.Fields(string(b))
	if err != nil || len(f) < 3 {
		return 0
	}
	res, _ := strconv.ParseInt(f[1], 10, 64)
	shared, _ := strconv.ParseInt(f[2], 10, 64)
	return (res - shared) * int64(os.Getpagesize())
}
