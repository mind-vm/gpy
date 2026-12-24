//go:build unix

package gpy_test

import "syscall"

func processExists(pid int) bool { return syscall.Kill(pid, 0) == nil }

func killProcess(pid int) { syscall.Kill(pid, syscall.SIGKILL) }
