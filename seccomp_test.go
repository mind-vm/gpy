package gpy

import (
	"slices"
	"testing"
)

// run interprets the filter like the kernel does.
func runFilter(t *testing.T, p []bpfInsn, nr, arch uint32, args ...uint32) uint32 {
	t.Helper()
	data := map[uint32]uint32{0: nr, 4: arch}
	for i, a := range args {
		data[16+8*uint32(i)] = a
	}
	var acc uint32
	for pc := 0; pc < len(p); pc++ {
		in := p[pc]
		cond := false
		switch in.code {
		case bpfLoad:
			acc = data[in.k]
			continue
		case bpfRet:
			return in.k
		case bpfJeq:
			cond = acc == in.k
		case bpfJge:
			cond = acc >= in.k
		case bpfJset:
			cond = acc&in.k != 0
		default:
			t.Fatalf("instruction %x", in.code)
		}
		if cond {
			pc += int(in.jt)
		} else {
			pc += int(in.jf)
		}
	}
	t.Fatal("filter has no end")
	return 0
}

func TestSeccompFilter(t *testing.T) {
	const pid, eperm = 77, secErrno | errPerm
	for name, a := range secArchs {
		p := a.filter(pid)
		check := func(what string, want, nr uint32, args ...uint32) {
			t.Helper()
			if got := runFilter(t, p, nr, a.audit, args...); got != want {
				t.Errorf("%s %s (%d): got %x, want %x", name, what, nr, got, want)
			}
		}
		for _, n := range a.allow {
			check("allowed", secAllow, n)
			if slices.Contains(a.kill, n) {
				t.Errorf("%s: %d is allowed and forbidden", name, n)
			}
		}
		for _, n := range a.kill {
			check("forbidden", secKill, n)
		}
		check("fork", secKill, a.clone, 17)
		check("thread", secAllow, a.clone, 0x10000|0x100)
		check("clone3", secErrno|errNoSys, a.clone3)
		for _, n := range a.exec {
			check("exec memory", eperm, n, 0, 0, 7)
			check("memory", secAllow, n, 0, 0, 3)
		}
		for _, n := range a.signal {
			check("signal to others", secKill, n, 1)
			check("signal to all", secKill, n, ^uint32(0))
			check("signal to itself", secAllow, n, pid)
		}
		check("prctl", eperm, a.prctl, 1)
		check("limit of others", eperm, a.prlimit, 1)
		check("own limit", secAllow, a.prlimit, 0)
		check("unknown", eperm, 9999)
		if got := runFilter(t, p, a.allow[0], 0x40000003); got != secKill {
			t.Errorf("%s: other architecture: %x", name, got)
		}
		if a.x32 && runFilter(t, p, 0x40000000|1, a.audit) != secKill {
			t.Error("x32 is allowed")
		}
	}
}
