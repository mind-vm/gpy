//go:build unix && !linux

package gpy

import (
	"os"
	"os/exec"
	"syscall"
)

func workerPath() (string, error) { return os.Executable() }

// startWorker starts a worker in its own process group, so that Ctrl-C only
// reaches the application.
func startWorker(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd.Start()
}

func hardenWorker() bool { limitResources(); return false }

func limitData(int64) {}

func residentMemory(int) int64 { return 0 }
