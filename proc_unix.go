//go:build unix

package gpy

import (
	"syscall"
	"time"
)

// cpuTime is the CPU time used by this process.
func cpuTime() time.Duration {
	var r syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &r) != nil {
		return 0
	}
	return time.Duration(r.Utime.Nano() + r.Stime.Nano())
}

// limitResources gives up rights a worker never needs: writing files, core
// dumps (they would contain the data of scripts) and many open files.
func limitResources() {
	for res, n := range map[int]uint64{syscall.RLIMIT_CORE: 0, syscall.RLIMIT_FSIZE: 0, syscall.RLIMIT_NOFILE: 64} {
		var l syscall.Rlimit
		if syscall.Getrlimit(res, &l) == nil && uint64(l.Max) > n {
			setRlimit(&l, n)
			syscall.Setrlimit(res, &l)
		}
	}
}
