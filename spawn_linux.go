package gpy

import (
	"os/exec"
	"runtime"
	"sync"
	"syscall"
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

func hardenWorker() {
	limitResources()
	const prSetNoNewPrivs = 38
	syscall.AllThreadsSyscall6(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0, 0, 0, 0)
}
