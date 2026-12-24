//go:build !unix

package gpy

import (
	"os"
	"os/exec"
)

func workerPath() (string, error) { return os.Executable() }

func startWorker(cmd *exec.Cmd) error { return cmd.Start() }

func hardenWorker() bool { return false }

func limitData(int64) {}

func residentMemory(int) int64 { return 0 }
