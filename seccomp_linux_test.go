package gpy

import (
	"runtime"
	"syscall"
	"testing"
)

// The numbers must match those of the syscall package.
func TestSeccompNumbers(t *testing.T) {
	a, ok := secArchs[runtime.GOARCH]
	if !ok {
		t.Skip()
	}
	for want, got := range map[uint32]uint32{syscall.SYS_READ: a.allow[0], syscall.SYS_WRITE: a.allow[1], syscall.SYS_CLOSE: a.allow[2], syscall.SYS_FSTAT: a.allow[3],
		syscall.SYS_CLONE: a.clone, syscall.SYS_MMAP: a.exec[0], syscall.SYS_MPROTECT: a.exec[1], syscall.SYS_KILL: a.signal[0], syscall.SYS_TGKILL: a.signal[1],
		syscall.SYS_PRCTL: a.prctl, syscall.SYS_PRLIMIT64: a.prlimit, syscall.SYS_EXECVE: a.kill[0]} {
		if got != want {
			t.Errorf("got %d, want %d", got, want)
		}
	}
}
