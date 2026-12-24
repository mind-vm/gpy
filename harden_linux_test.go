package gpy_test

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mind-vm/gpy"
)

// probe restricts itself like a worker and then tries something forbidden.
func probe(what string) {
	if !gpy.HardenWorker() {
		os.Stdout.WriteString("no filter")
		return
	}
	var err error
	switch what {
	case "read file":
		_, err = os.ReadFile("/proc/self/environ")
	case "write file":
		err = os.WriteFile("/tmp/x", []byte("x"), 0o600)
	case "list":
		_, err = os.ReadDir("/")
	case "exec memory":
		_, err = syscall.Mmap(-1, 0, 4096, syscall.PROT_READ|syscall.PROT_WRITE|syscall.PROT_EXEC, syscall.MAP_ANON|syscall.MAP_PRIVATE)
	case "socket":
		_, err = syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	case "unix socket":
		_, err = syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	case "start process":
		_, err = syscall.ForkExec("/proc/self/exe", []string{"x"}, nil)
	case "exec":
		err = syscall.Exec("/proc/self/exe", []string{"x"}, nil)
	case "kill parent":
		err = syscall.Kill(os.Getppid(), syscall.SIGTERM)
	case "kill all":
		err = syscall.Kill(-1, syscall.SIGTERM)
	case "ptrace":
		err = syscall.PtraceAttach(os.Getppid())
	case "threads": // must still work
		done := make(chan bool)
		for range 50 {
			go func() { time.Sleep(time.Millisecond); b := make([]byte, 1<<20); done <- b[5] == 0 }()
		}
		for range 50 {
			<-done
		}
	}
	if err != nil {
		os.Stdout.WriteString("error " + err.Error())
		return
	}
	os.Stdout.WriteString("done")
}

func TestHardening(t *testing.T) {
	for what, want := range map[string]string{
		"read file": "not permitted", "write file": "not permitted", "list": "not permitted", "exec memory": "not permitted",
		"socket": "bad system call", "unix socket": "bad system call", "start process": "bad system call", "exec": "bad system call",
		"kill parent": "bad system call", "kill all": "bad system call", "ptrace": "bad system call", "threads": "done",
	} {
		out, err := exec.Command(os.Args[0], "probe", what).CombinedOutput()
		got := string(out)
		if err != nil {
			got += err.Error()
		}
		if !strings.Contains(got, want) {
			t.Errorf("%s: got %q, want %q", what, got, want)
		}
	}
	p := newPool(t, gpy.PoolConfig{RequireSeccomp: true})
	if !p.Stats().Filtered {
		t.Error("filter is not active")
	}
	b, err := os.ReadFile("/proc/" + strings.Trim(strings.Fields(pidList(p))[0], "[]") + "/status")
	if err != nil || !strings.Contains(string(b), "Seccomp:\t2") || !strings.Contains(string(b), "NoNewPrivs:\t1") {
		t.Errorf("status %s %v", b, err)
	}
}
