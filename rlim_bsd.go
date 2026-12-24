//go:build freebsd || dragonfly

package gpy

import "syscall"

func setRlimit(l *syscall.Rlimit, n uint64) { l.Cur, l.Max = int64(n), int64(n) }
