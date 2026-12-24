package gpy

// The system call filter of Linux workers. It is built here for every
// platform so that tests can check it for both architectures.

type bpfInsn struct {
	code   uint16
	jt, jf uint8
	k      uint32
}

const (
	bpfLoad = 0x20 // ld word at k
	bpfJeq  = 0x15
	bpfJge  = 0x35
	bpfJset = 0x45
	bpfRet  = 0x06

	secKill  = 0x80000000 // the whole process
	secErrno = 0x00050000
	secAllow = 0x7fff0000

	errPerm  = 1
	errNoSys = 38
)

// secArch holds the system call numbers of an architecture.
type secArch struct {
	audit   uint32
	x32     bool // reject the second numbering of amd64
	seccomp uintptr
	prlimit uint32
	allow   []uint32
	clone   uint32   // only for threads
	clone3  uint32   // reported as missing, libc then uses clone
	exec    []uint32 // mmap, mprotect: never executable memory
	signal  []uint32 // kill, tgkill: only to itself
	prctl   uint32   // only to name memory areas
	kill    []uint32 // nothing in a worker has a reason to call these
}

var secArchs = map[string]secArch{
	"amd64": {
		audit: 0xC000003E, x32: true, seccomp: 317, prlimit: 302,
		allow: []uint32{
			0, 1, 3, 5, // read write close fstat
			11, 12, 28, 27, // munmap brk madvise mincore
			13, 14, 15, 131, // rt_sigaction rt_sigprocmask rt_sigreturn sigaltstack
			24, 204, 39, 186, 202, // sched_yield sched_getaffinity getpid gettid futex
			35, 228, 230, 219, // nanosleep clock_gettime clock_nanosleep restart_syscall
			60, 231, 98, 63, 72, // exit exit_group getrusage uname fcntl
			38, 222, 223, 226, // setitimer timer_create timer_settime timer_delete
			291, 233, 232, 281, 441, 290, 293, // epoll_create1 epoll_ctl epoll_wait epoll_pwait epoll_pwait2 eventfd2 pipe2
			318, 158, 273, 334, // getrandom arch_prctl set_robust_list rseq
		},
		clone: 56, clone3: 435, exec: []uint32{9, 10}, signal: []uint32{62, 234}, prctl: 157,
		kill: []uint32{
			59, 322, 57, 58, // execve execveat fork vfork
			41, 53, 42, 49, 50, 43, 288, 44, 46, 307, // socket socketpair connect bind listen accept accept4 sendto sendmsg sendmmsg
			101, 310, 311, 438, // ptrace process_vm_readv process_vm_writev pidfd_getfd
			165, 272, 308, 161, 155, // mount unshare setns chroot pivot_root
			175, 313, 246, 321, 298, 425, 323, 319, 304, // init_module finit_module kexec_load bpf perf_event_open io_uring_setup userfaultfd memfd_create open_by_handle_at
			248, 249, 250, // add_key request_key keyctl
		},
	},
	"arm64": {
		audit: 0xC00000B7, seccomp: 277, prlimit: 261,
		allow: []uint32{
			63, 64, 57, 80,
			215, 214, 233, 232,
			134, 135, 139, 132,
			124, 123, 172, 178, 98,
			101, 113, 115, 128,
			93, 94, 165, 160, 25,
			103, 107, 110, 111,
			20, 21, 22, 441, 19, 59,
			278, 99, 293,
		},
		clone: 220, clone3: 435, exec: []uint32{222, 226}, signal: []uint32{129, 131}, prctl: 167,
		kill: []uint32{
			221, 281,
			198, 199, 203, 200, 201, 202, 242, 206, 211, 269,
			117, 270, 271, 438,
			40, 97, 268, 51, 41,
			105, 273, 104, 280, 241, 425, 282, 279, 265,
			217, 218, 219,
		},
	},
}

// filter builds the program. Everything unknown fails with EPERM, so that a
// new version of the Go runtime can fall back to something else.
func (a secArch) filter(pid uint32) []bpfInsn {
	ret := func(k uint32) bpfInsn { return bpfInsn{bpfRet, 0, 0, k} }
	arg := func(i uint32) bpfInsn { return bpfInsn{bpfLoad, 0, 0, 16 + 8*i} } // low half
	p := []bpfInsn{
		{bpfLoad, 0, 0, 4}, {bpfJeq, 1, 0, a.audit}, ret(secKill),
		{bpfLoad, 0, 0, 0},
	}
	if a.x32 {
		p = append(p, bpfInsn{bpfJge, 0, 1, 0x40000000}, ret(secKill))
	}
	// Each rule loads what it needs and always ends the program.
	rule := func(nr uint32, body ...bpfInsn) {
		p = append(p, bpfInsn{bpfJeq, 0, uint8(len(body)), nr})
		p = append(p, body...)
	}
	for _, n := range a.allow {
		rule(n, ret(secAllow))
	}
	const cloneThread, protExec, prSetVMA = 0x10000, 4, 0x53564d41
	rule(a.clone, arg(0), bpfInsn{bpfJset, 1, 0, cloneThread}, ret(secKill), ret(secAllow))
	rule(a.clone3, ret(secErrno|errNoSys))
	for _, n := range a.exec {
		rule(n, arg(2), bpfInsn{bpfJset, 0, 1, protExec}, ret(secErrno|errPerm), ret(secAllow))
	}
	for _, n := range a.signal {
		rule(n, arg(0), bpfInsn{bpfJeq, 1, 0, pid}, ret(secKill), ret(secAllow))
	}
	rule(a.prctl, arg(0), bpfInsn{bpfJeq, 1, 0, prSetVMA}, ret(secErrno|errPerm), ret(secAllow))
	rule(a.prlimit, arg(0), bpfInsn{bpfJeq, 1, 0, 0}, ret(secErrno|errPerm), ret(secAllow))
	for _, n := range a.kill {
		rule(n, ret(secKill))
	}
	return append(p, ret(secErrno|errPerm))
}
