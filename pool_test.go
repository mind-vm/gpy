package gpy_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mind-vm/gpy"
	"github.com/mind-vm/gpy/internal/wire"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "evil-worker" {
		evilWorker(os.Args[2])
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "probe" {
		probe(os.Args[2])
		return
	}
	gpy.WorkerMain()
	if os.Getenv("GPY_TEST_APP") == "1" {
		loopingApp()
		return
	}
	os.Exit(m.Run())
}

var bg = context.Background()

func newPool(t testing.TB, cfg gpy.PoolConfig) *gpy.Pool {
	t.Helper()
	p, err := gpy.NewPool(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(bg, 10*time.Second)
		defer cancel()
		pids := p.PIDs()
		if err := p.Close(ctx); err != nil {
			t.Errorf("close: %v", err)
		}
		if s := p.Stats(); s.Running+s.Queued+s.Sessions+s.Workers != 0 || s.MemoryReserved != 0 {
			t.Errorf("left over after close: %+v", s)
		}
		gone(t, pids)
	})
	return p
}

// gone checks that processes do not exist anymore, not even as zombies.
func gone(t testing.TB, pids []int) {
	t.Helper()
	limit := time.Second
	if raceEnabled { // the race detector delays every exit by a second
		limit = 3 * time.Second
	}
	for deadline := time.Now().Add(limit); ; time.Sleep(10 * time.Millisecond) {
		var left []int
		for _, pid := range pids {
			if processExists(pid) {
				left = append(left, pid)
			}
		}
		if len(left) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("processes still running: %v", left)
		}
	}
}

func both(t *testing.T, f func(t *testing.T, iso gpy.Isolation)) {
	t.Run("worker", func(t *testing.T) { f(t, gpy.WorkerProcess) })
	t.Run("in process", func(t *testing.T) { f(t, gpy.InProcess) })
}

func waitFor(t testing.TB, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
	}
}

// Runs in a worker must look the same as runs in the application.
func TestPoolRun(t *testing.T) {
	both(t, func(t *testing.T, iso gpy.Isolation) {
		type task struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		}
		type tenantKey struct{}
		h := gpy.NewHost()
		for sig, f := range map[string]any{
			"def tasks(done: bool = False) -> list": func(ctx context.Context, done bool) []task {
				return []task{{1, ctx.Value(tenantKey{}).(string)}, {2, fmt.Sprint(done)}}
			},
			"def fail(kind: str)": func(kind string) error {
				switch kind {
				case "raise":
					return gpy.Raise("KeyError", "nope")
				case "panic":
					panic("secret")
				}
				return errors.New("plain")
			},
			"def odd()": func() any { return make(chan int) },
		} {
			if err := h.Func(sig, f); err != nil {
				t.Fatal(err)
			}
		}
		if err := h.ModuleFunc("crm", "def add(a: int, b: int) -> int", func(a, b int) int { return a + b }); err != nil {
			t.Fatal(err)
		}
		p := newPool(t, gpy.PoolConfig{Isolation: iso, Modules: fstest.MapFS{"lib.py": {Data: []byte("def twice(x): return 2 * x")}, "x.txt": {Data: []byte("no")}}})
		ctx := context.WithValue(bg, tenantKey{}, "acme")
		now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		seed := uint64(1 << 63)
		job := gpy.Job{Tenant: "acme", Name: "a.py", Check: true, RunOptions: gpy.RunOptions{Host: h, Now: func() time.Time { return now }, Seed: &seed,
			Inputs: map[string]any{"n": 21, "d": map[string]any{"b": 1, "a": []int{1, 2}}}}}

		job.Source = `
import lib, crm, datetime
print("hi")
r = []
for k in ("raise", "panic", "plain"):
    try:
        fail(k)
    except Exception as e:
        r.append(repr(e))
try:
    odd()
except TypeError:
    r.append("odd")
[lib.twice(n), crm.add(1, b=2), tasks(), tasks(done=True)[1], d, r, datetime.datetime.now().year, 2**70, 1.5, b"x", None]
`
		res, err := p.Run(ctx, job)
		if err != nil {
			t.Fatal(err)
		}
		want := `[42 3 [map[id:1 name:acme] map[id:2 name:False]] map[id:2 name:True] map[a:[1 2] b:1] ` +
			`[KeyError('nope') RuntimeError('fail: host function failed') RuntimeError('fail: plain') odd] 2026 1180591620717411303424 1.5 [120] <nil>]`
		want = strings.NewReplacer("name:False", "name:false", "name:True", "name:true").Replace(want)
		if got := fmt.Sprint(res.Value); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
		if res.Output != "hi\n" || len(res.HostCalls) != 7 || res.Usage.HostCalls != 7 || res.HostCalls[3].Name != "odd" || res.HostCalls[4].Name != "crm.add" ||
			!reflect.DeepEqual(res.HostCalls[4].Kwargs, map[string]any{"b": int64(2)}) || res.HostCalls[1].Err == nil {
			t.Errorf("result %+v", res)
		}
		if res.Usage.Steps == 0 || res.Usage.PeakMemory == 0 || res.Usage.ExecTime <= 0 || iso == gpy.WorkerProcess && res.Usage.CPUTime <= 0 {
			t.Errorf("usage %+v", res.Usage)
		}

		// Errors keep their type and position.
		job.Check = false
		for src, check := range map[string]func(error) bool{
			"def f():\n  raise ValueError('ü')\nf()": func(err error) bool {
				var e *gpy.ScriptError
				return errors.As(err, &e) && e.Type == "ValueError" && e.Message == "ü" && len(e.Traceback) == 2 && e.Traceback[1].Line == 2
			},
			"x = (": func(err error) bool { var e *gpy.SyntaxError; return errors.As(err, &e) && e.File == "a.py" },
			"while True: pass": func(err error) bool {
				var e *gpy.LimitError
				return errors.As(err, &e) && e.Kind == "steps" && e.Limit == 100000
			},
			"import sys\nsys.exit(0)": func(err error) bool { return err == nil },
		} {
			job.Source, job.Limits.Steps = src, 100000
			if res, err := p.Run(ctx, job); !check(err) || res == nil {
				t.Errorf("%q: %#v", src, err)
			}
		}
		job.Source, job.Check = "tasks(1, 2, 3)\nunknown", true
		var ce *gpy.CheckError
		if _, err := p.Run(ctx, job); !errors.As(err, &ce) || len(ce.Diagnostics) < 2 {
			t.Errorf("check: %v", err)
		}
		job.Source = "import math\n5"
		if res, err := p.Run(ctx, job); err != nil || res.Value != int64(5) || len(res.Warnings) != 1 || res.Warnings[0].Code != "unused-import" {
			t.Errorf("warnings: %+v %v", res, err)
		}
		job.Check, job.Source = false, "1"
		job.Inputs = map[string]any{"c": make(chan int)}
		if _, err := p.Run(ctx, job); err == nil {
			t.Error("invalid input was accepted")
		}

		// Programs, streaming.
		prog, err := gpy.Compile("p.py", "print(n)\nprint('x')\nn + 1", gpy.CompileOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for n := range 3 {
			var out strings.Builder
			res, err := p.Run(ctx, gpy.Job{Program: prog, RunOptions: gpy.RunOptions{Inputs: map[string]any{"n": n}, Stdout: func(s string) { out.WriteString(s) }}})
			if err != nil || res.Value != int64(n+1) || out.String() != fmt.Sprintf("%d\nx\n", n) || res.Output != "" {
				t.Errorf("program: %+v %v %q", res, err, out.String())
			}
		}
	})
}

func TestPoolHostile(t *testing.T) {
	var infos atomic.Int64
	p := newPool(t, gpy.PoolConfig{MaxConcurrent: 4, Queue: 1000, TenantQueue: 1000, OnRun: func(gpy.RunInfo) { infos.Add(1) }})
	pid := os.Getpid()
	var wg sync.WaitGroup
	for name, c := range hostileScripts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := p.Run(bg, gpy.Job{Tenant: name, Name: "test.py", Source: c.src,
				RunOptions: gpy.RunOptions{Limits: gpy.Limits{ExecTime: slower * time.Second, Memory: 32 << 20, Steps: gpy.Unlimited}}})
			t.Run(name, func(t *testing.T) { verdict(t, err, c.want) })
		}()
	}
	wg.Wait()
	s := p.Stats()
	if s.WorkerErrors != 0 || int(infos.Load()) != len(hostileScripts) || os.Getpid() != pid {
		t.Errorf("stats %+v", s)
	}
	t.Logf("%+v", s)
}

func TestPoolCancel(t *testing.T) {
	both(t, func(t *testing.T, iso gpy.Isolation) {
		p := newPool(t, gpy.PoolConfig{Isolation: iso})
		unlimited := gpy.Limits{Steps: gpy.Unlimited, ExecTime: gpy.Unlimited}
		for range 5 {
			ctx, cancel := context.WithTimeout(bg, 50*time.Millisecond)
			start := time.Now()
			_, err := p.Run(ctx, gpy.Job{Source: "while True: pass", RunOptions: gpy.RunOptions{Limits: unlimited}})
			cancel()
			if d := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || d > 150*time.Millisecond {
				t.Errorf("%v after %v", err, d)
			}
		}
		// The limit for the total time also covers host functions.
		h := gpy.NewHost()
		h.Func("def wait()", func(ctx context.Context) { <-ctx.Done() })
		lim := gpy.Limits{Timeout: 50 * time.Millisecond}
		for range 5 { // the late answer must not reach the next run
			_, err := p.Run(bg, gpy.Job{Source: "wait()", RunOptions: gpy.RunOptions{Host: h, Limits: lim}})
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Error(err)
			}
			res, err := p.Run(bg, gpy.Job{Source: "1 + 1"})
			if err != nil || res.Value != int64(2) {
				t.Errorf("next run: %+v %v", res, err)
			}
		}
		if s := p.Stats(); s.WorkersStarted > 1 {
			t.Errorf("a canceled run should not cost a worker: %+v", s)
		}
	})
}

func TestPoolWorkerKilled(t *testing.T) {
	p := newPool(t, gpy.PoolConfig{MaxConcurrent: 2, TenantSteps: 1000})
	done := make(chan error)
	go func() {
		_, err := p.Run(bg, gpy.Job{Tenant: "a", Source: "while True: pass", RunOptions: gpy.RunOptions{Limits: gpy.Limits{Steps: 5000, ExecTime: gpy.Unlimited}, Sleep: true, Host: nil}})
		done <- err
	}()
	<-done // over quota now
	var qe *gpy.QuotaError
	if _, err := p.Run(bg, gpy.Job{Tenant: "a", Source: "1"}); !errors.As(err, &qe) || qe.RetryAfter <= 0 {
		t.Errorf("quota: %v", err)
	}
	go func() {
		_, err := p.Run(bg, gpy.Job{Tenant: "b", Source: "import time\ntime.sleep(30)", RunOptions: gpy.RunOptions{Sleep: true, Limits: gpy.Limits{ExecTime: gpy.Unlimited}}})
		done <- err
	}()
	waitFor(t, "run", func() bool { s := p.Stats(); return s.Running == 1 && s.IdleWorkers == 0 && s.Workers == 1 })
	pids := p.PIDs()
	killProcess(pids[0])
	var we *gpy.WorkerError
	if err := <-done; !errors.As(err, &we) {
		t.Errorf("got %v", err)
	}
	gone(t, pids)
	if res, err := p.Run(bg, gpy.Job{Source: "2"}); err != nil || res.Value != int64(2) {
		t.Errorf("after crash: %v", err)
	}
	// Also an idle worker is replaced.
	pids = p.PIDs()
	killProcess(pids[0])
	gone(t, pids)
	waitFor(t, "replacement", func() bool { return p.Stats().IdleWorkers == 1 })
}

// ---- workers that do not follow the rules ----

func evilWorker(mode string) {
	send := func(kind byte, f ...any) { wire.WriteFrame(os.Stdout, kind, f...) }
	if mode == "start" {
		os.Exit(5)
	}
	if mode == "version" {
		send('H', 99, false)
		time.Sleep(time.Minute)
	}
	send('H', 4, false)
	r := bufio.NewReader(os.Stdin)
	for {
		kind, _, err := wire.ReadFrame(r, func() int64 { return 1 << 30 })
		if err != nil {
			os.Exit(0)
		}
		if kind != 'R' {
			continue
		}
		usage := []any{1, time.Second, time.Second, time.Second, 1, 1, 1, 1, 1}
		switch mode {
		case "panic":
			panic("interpreter bug")
		case "stack":
			var f func(int) int
			f = func(n int) int { return f(n+1) + 1 }
			f(0)
		case "garbage":
			os.Stdout.Write(bytes.Repeat([]byte{0xff}, 1000))
		case "huge":
			os.Stdout.Write([]byte{0xff, 0xff, 0xff, 0x3f, 'D'})
		case "call":
			send('Q', 1, "delete_everything", []any{}, map[string]any{})
		case "calls":
			for i := 0; ; i++ {
				send('Q', i, "ok", []any{}, map[string]any{})
			}
		case "flood":
			for {
				send('O', strings.Repeat("x", 1000))
			}
		case "types":
			send('D', nil, []any{"script", 1, 2, 3}, usage, "", false, []any{}, []any{}, []byte{})
		case "usage":
			send('D', nil, nil, []any{"a"}, "", false, []any{}, []any{}, []byte{})
		case "hang":
		}
	}
}

func TestPoolEvilWorker(t *testing.T) {
	for mode, want := range map[string]string{
		"panic": "exit status 2", "stack": "exit status 2", "garbage": "", "huge": "too large", "call": "host call", "calls": "host call", "flood": "output", "types": "",
		"usage": "result", "hang": "canceled",
	} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			p := newPool(t, gpy.PoolConfig{Command: []string{os.Args[0], "evil-worker", mode}})
			h := gpy.NewHost()
			h.Func("def ok()", func() {})
			timeout := 20 * time.Second
			if mode == "hang" {
				timeout = 200 * time.Millisecond
			}
			res, err := p.Run(bg, gpy.Job{Source: "1", RunOptions: gpy.RunOptions{Host: h, Stdout: func(string) {}, Limits: gpy.Limits{Timeout: timeout, HostCalls: 5}}})
			var le *gpy.LimitError
			if mode == "stack" && errors.As(err, &le) && le.Kind == "memory" {
				return // on Linux, the pool may notice the memory first
			}
			if err == nil || res == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("got %v, want %q", err, want)
			}
			if len(res.HostCalls) > 5 {
				t.Errorf("%d host calls", len(res.HostCalls))
			}
			var we *gpy.WorkerError
			if errors.As(err, &we) && mode == "panic" && !strings.Contains(we.Stderr, "interpreter bug") {
				t.Errorf("stderr %q", we.Stderr)
			}
		})
	}
	for _, mode := range []string{"start", "version"} {
		if p, err := gpy.NewPool(gpy.PoolConfig{Command: []string{os.Args[0], "evil-worker", mode}}); err == nil {
			p.Close(bg)
			t.Errorf("%s: no error", mode)
		}
	}
}

// ---- admission ----

// gate offers a host function that blocks until the gate is opened and
// records the order of the runs.
type gate struct {
	host  *gpy.Host
	open  chan struct{}
	mu    sync.Mutex
	order []string
}

func newGate() *gate {
	g := &gate{host: gpy.NewHost(), open: make(chan struct{})}
	g.host.Func("def enter(name: str)", func(ctx context.Context, name string) {
		g.mu.Lock()
		g.order = append(g.order, name)
		g.mu.Unlock()
		select {
		case <-g.open:
		case <-ctx.Done():
		}
	})
	return g
}

func (g *gate) job(tenant, name string, mem int64) gpy.Job {
	return gpy.Job{Tenant: tenant, Source: "enter('" + name + "')", RunOptions: gpy.RunOptions{Host: g.host, Limits: gpy.Limits{Memory: mem}}}
}

func TestPoolAdmission(t *testing.T) {
	const mb = 1 << 20
	setup := func(t *testing.T, cfg gpy.PoolConfig) (*gpy.Pool, *gate, func(tenant, name string, mem int64), func()) {
		cfg.Isolation = gpy.InProcess
		p, g := newPool(t, cfg), newGate()
		var wg sync.WaitGroup
		start := func(tenant, name string, mem int64) {
			t.Helper()
			before := p.Stats()
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := p.Run(bg, g.job(tenant, name, mem)); err != nil {
					t.Errorf("%s: %v", name, err)
				}
			}()
			waitFor(t, name, func() bool { s := p.Stats(); return s.Running+s.Queued == before.Running+before.Queued+1 })
		}
		return p, g, start, wg.Wait
	}
	t.Run("round robin", func(t *testing.T) {
		_, g, start, wait := setup(t, gpy.PoolConfig{MaxConcurrent: 1})
		start("x", "x", mb)
		for _, n := range []string{"a1", "a2", "a3", "b1", "b2", "c1"} {
			start(n[:1], n, mb)
		}
		close(g.open)
		wait()
		if got := strings.Join(g.order, " "); got != "x a1 b1 c1 a2 b2 a3" {
			t.Error(got)
		}
	})
	t.Run("large run is not starved", func(t *testing.T) {
		p, g, start, wait := setup(t, gpy.PoolConfig{MaxConcurrent: 8, MemoryBudget: 100 * mb})
		start("a", "a", 50*mb)
		start("b", "big", 100*mb)
		start("c", "small", 10*mb) // would fit, but must not overtake
		if s := p.Stats(); s.Running != 1 || s.Queued != 2 || s.MemoryReserved != 50*mb {
			t.Errorf("%+v", s)
		}
		close(g.open)
		wait()
		if got := strings.Join(g.order, " "); got != "a big small" {
			t.Error(got)
		}
		if _, err := p.Run(bg, g.job("a", "too big", 101*mb)); err == nil {
			t.Error("larger than the budget")
		}
	})
	t.Run("limits per tenant", func(t *testing.T) {
		p, g, start, wait := setup(t, gpy.PoolConfig{MaxConcurrent: 4, TenantConcurrent: 1, TenantQueue: 1, Queue: 2})
		start("a", "a1", mb)
		start("a", "a2", mb)
		start("b", "b1", mb)
		if s := p.Stats(); s.Running != 2 || s.Queued != 1 {
			t.Errorf("%+v", s)
		}
		if _, err := p.Run(bg, g.job("a", "a3", mb)); err != gpy.ErrBusy {
			t.Error(err)
		}
		ctx, cancel := context.WithTimeout(bg, 10*time.Millisecond)
		defer cancel()
		if _, err := p.Run(ctx, g.job("b", "b2", mb)); !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
		if s := p.Stats(); s.Queued != 1 || s.Rejected != 2 {
			t.Errorf("%+v", s)
		}
		close(g.open)
		wait()
	})
	t.Run("sessions", func(t *testing.T) {
		p, g, start, wait := setup(t, gpy.PoolConfig{MaxConcurrent: 4, MemoryBudget: 64 * mb, TenantSessions: 1})
		s, err := p.Session(bg, "a", gpy.SessionOptions{Limits: gpy.Limits{Memory: 32 * mb}})
		if err != nil {
			t.Fatal(err)
		}
		start("b", "b", 64*mb) // waits for the memory of the session
		if _, err := s.Run(bg, "", "x = 1", gpy.ScriptOptions{}); err != nil {
			t.Error(err)
		}
		if st := p.Stats(); st.Queued != 1 || st.Sessions != 1 || st.MemoryReserved != 32*mb {
			t.Errorf("%+v", st)
		}
		s.Close()
		close(g.open)
		wait()
	})
}

func TestPoolSession(t *testing.T) {
	both(t, func(t *testing.T, iso gpy.Isolation) {
		p := newPool(t, gpy.PoolConfig{Isolation: iso, SessionIdle: 300 * time.Millisecond, Modules: fstest.MapFS{"lib.py": {Data: []byte("n = 1\ndef inc():\n  global n\n  n += 1\n  return n")}}})
		h := gpy.NewHost()
		h.Func("def host(x: int) -> int", func(x int) int { return x * 10 })
		s, err := p.Session(bg, "a", gpy.SessionOptions{Host: h, Limits: gpy.Limits{Steps: 100_000}})
		if err != nil {
			t.Fatal(err)
		}
		other, err := p.Session(bg, "b", gpy.SessionOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			src  string
			want any
			err  string
		}{
			{"import lib\nx = 5\ndef f(y): return x + y\nlib.inc()", int64(2), ""},
			{"x = 6\nf(1)", int64(7), ""},
			{"import lib\n[lib.inc(), host(x), len([1])]", []any{int64(3), int64(60), int64(1)}, ""},
			{"def g(): raise KeyError(x)\ng()", nil, "KeyError"},
			{"y =", nil, "syntax"},
			{"unknown + 1", nil, "unknown"},
			{"class A:\n  def m(self): return x\na = A()\nx = 8", nil, ""},
			{"a.m() + f(z)", int64(17), ""},
			{"del x\ntry:\n  f(1)\nexcept NameError as e:\n  r = str(e)\nr", "name 'x' is not defined", ""},
			{"len = 3\nlen", int64(3), ""},
			{"del len\nlen('ab')", int64(2), ""},
			{"print('out')", nil, ""},
		} {
			opt := gpy.ScriptOptions{Check: true}
			if strings.Contains(c.src, "z)") {
				opt.Inputs = map[string]any{"z": 1}
			}
			res, err := s.Run(bg, "cell", c.src, opt)
			if c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(c.err))) {
				t.Errorf("%q: error %v, want %q", c.src, err, c.err)
			}
			if !reflect.DeepEqual(res.Value, c.want) {
				t.Errorf("%q: got %v, want %v", c.src, res.Value, c.want)
			}
			if strings.HasPrefix(c.src, "print") && res.Output != "out\n" {
				t.Errorf("output %q", res.Output)
			}
		}
		if n := s.Names(); !slices.Contains(n, "a") || !slices.Contains(n, "lib") || slices.Contains(n, "x") {
			t.Errorf("names %v", n)
		}
		if _, err := other.Run(bg, "", "a", gpy.ScriptOptions{}); err == nil || !strings.Contains(err.Error(), "NameError") {
			t.Errorf("sessions are not separated: %v", err)
		}
		var le *gpy.LimitError
		if _, err := s.Run(bg, "", "while True: pass", gpy.ScriptOptions{}); !errors.As(err, &le) {
			t.Error(err)
		}
		if _, err := s.Run(bg, "", "1", gpy.ScriptOptions{}); err != gpy.ErrSessionLost {
			t.Error(err)
		}
		if st := p.Stats(); st.Sessions != 1 {
			t.Errorf("%+v", st)
		}
		waitFor(t, "expiry", func() bool { return p.Stats().Sessions == 0 })
		if _, err := other.Run(bg, "", "1", gpy.ScriptOptions{}); err != gpy.ErrSessionLost {
			t.Error(err)
		}
	})
}

// Nothing of a run may be visible to the next one in the same worker.
func TestPoolNoLeaks(t *testing.T) {
	p := newPool(t, gpy.PoolConfig{MaxConcurrent: 2, Queue: 1000, TenantQueue: 1000, MaxRuns: 50, Modules: fstest.MapFS{"lib.py": {Data: []byte("state = []")}}})
	src := `
import lib, math, sys, json, functools, collections
found = [k for k in ("secret",) if k in globals()]
found += lib.state
found += [m.__name__ for m in (math, sys, json, functools, collections) if hasattr(m, "secret")]
found += [c.__name__ for c in (collections.OrderedDict, collections.Counter) if hasattr(c, "secret")]
@functools.cache
def f(x): return who
if f(1) != who: found.append("cache")
secret = who
lib.state.append(who)
for o in (math, sys, json, functools, collections, collections.OrderedDict, collections.Counter):
    try:
        o.secret = who
    except (TypeError, AttributeError):
        pass
found
`
	prog, err := gpy.Compile("p.py", src, gpy.CompileOptions{Modules: fstest.MapFS{"lib.py": {Data: []byte("state = []")}}})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 200 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			who := "tenant" + strconv.Itoa(i)
			job := gpy.Job{Tenant: who, Source: src, RunOptions: gpy.RunOptions{Inputs: map[string]any{"who": who}}}
			if i%2 == 0 {
				job.Program = prog
			}
			res, err := p.Run(bg, job)
			if err != nil {
				t.Error(err)
			} else if v, _ := res.Value.([]any); v == nil || len(v) != 0 {
				t.Errorf("%s found %v", who, res.Value)
			}
		}()
	}
	wg.Wait()
	if s := p.Stats(); s.WorkersStarted < 4 || s.WorkersStarted > 7 {
		t.Errorf("workers must be replaced after 50 runs: %+v", s)
	}
}

func TestPoolShrinks(t *testing.T) {
	p := newPool(t, gpy.PoolConfig{MaxConcurrent: 3, IdleTimeout: 200 * time.Millisecond})
	g := newGate()
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() { defer wg.Done(); p.Run(bg, g.job("", "x", 0)) }()
	}
	waitFor(t, "start", func() bool { g.mu.Lock(); defer g.mu.Unlock(); return len(g.order) == 3 })
	pids := p.PIDs()
	close(g.open)
	wg.Wait()
	if len(pids) != 3 {
		t.Fatalf("%d workers", len(pids))
	}
	waitFor(t, "shrinking", func() bool { return p.Stats().Workers == 1 })
}

func TestPoolClose(t *testing.T) {
	both(t, func(t *testing.T, iso gpy.Isolation) {
		p, err := gpy.NewPool(gpy.PoolConfig{Isolation: iso, MaxConcurrent: 1})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Session(bg, "s", gpy.SessionOptions{Limits: gpy.Limits{Memory: 1 << 20}}); err != nil {
			t.Fatal(err)
		}
		errs := make(chan error, 2)
		loop := gpy.Job{Source: "while True: pass", RunOptions: gpy.RunOptions{Limits: gpy.Limits{Memory: 1 << 20, Steps: gpy.Unlimited, ExecTime: gpy.Unlimited, Timeout: gpy.Unlimited}}}
		for range 2 { // one runs, one waits
			go func() { _, err := p.Run(bg, loop); errs <- err }()
		}
		waitFor(t, "start", func() bool {
			s := p.Stats()
			return s.Running == 1 && s.Queued == 1 && (iso == gpy.InProcess || s.Workers == 2)
		})
		pids := p.PIDs()
		ctx, cancel := context.WithTimeout(bg, 100*time.Millisecond)
		defer cancel()
		start := time.Now()
		if err := p.Close(ctx); err != context.DeadlineExceeded {
			t.Errorf("close: %v", err)
		}
		if d := time.Since(start); d < 100*time.Millisecond || d > time.Second {
			t.Errorf("close took %v", d)
		}
		gone(t, pids)
		var le *gpy.LimitError
		if e1, e2 := <-errs, <-errs; e1 != gpy.ErrClosed || !errors.As(e2, &le) {
			t.Errorf("%v, %v", e1, e2)
		}
		if _, err := p.Run(bg, loop); err != gpy.ErrClosed {
			t.Error(err)
		}
		if err := p.Close(bg); err != nil {
			t.Error(err)
		}
	})
}

// loopingApp is an application with busy workers that never closes its pool.
func loopingApp() {
	p, err := gpy.NewPool(gpy.PoolConfig{MaxConcurrent: 3})
	if err != nil {
		fmt.Println(err)
		return
	}
	lim := gpy.Limits{Steps: gpy.Unlimited, ExecTime: gpy.Unlimited, Timeout: gpy.Unlimited}
	for _, src := range []string{"while True: pass", "sum(range(10**15))", "import time\ntime.sleep(1000)"} {
		go p.Run(bg, gpy.Job{Source: src, RunOptions: gpy.RunOptions{Limits: lim, Sleep: true}})
	}
	for p.Stats().Workers < 3 || p.Stats().IdleWorkers > 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	fmt.Println(strings.Trim(fmt.Sprint(p.PIDs()), "[]"))
	select {}
}

func TestAppKilled(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "GPY_TEST_APP=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	var pids []int
	for _, f := range strings.Fields(line) {
		n, err := strconv.Atoi(f)
		if err != nil {
			t.Fatal(line)
		}
		pids = append(pids, n)
	}
	if len(pids) != 3 {
		t.Fatalf("workers: %q", line)
	}
	for _, pid := range pids {
		if !processExists(pid) {
			t.Fatal("worker is not running")
		}
	}
	cmd.Process.Kill()
	cmd.Wait()
	gone(t, pids)
}

func BenchmarkPool(b *testing.B) {
	for name, iso := range map[string]gpy.Isolation{"worker": gpy.WorkerProcess, "inprocess": gpy.InProcess} {
		b.Run(name, func(b *testing.B) {
			p := newPool(b, gpy.PoolConfig{Isolation: iso, MaxRuns: 1 << 30})
			prog, _ := gpy.Compile("p.py", "x = 1\nx + 1", gpy.CompileOptions{})
			for b.Loop() {
				if _, err := p.Run(bg, gpy.Job{Program: prog}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	b.Run("fresh process", func(b *testing.B) {
		p := newPool(b, gpy.PoolConfig{MaxRuns: 1})
		for b.Loop() {
			if _, err := p.Run(bg, gpy.Job{Source: "1"}); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// The clock of the application goes on while a host function runs, which may
// have waited for days.
func TestPoolClock(t *testing.T) {
	both(t, func(t *testing.T, iso gpy.Isolation) {
		p := newPool(t, gpy.PoolConfig{Isolation: iso})
		now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		h := gpy.NewHost()
		if err := h.Func("def wait(fail: bool)", func(fail bool) error {
			now = now.Add(24 * time.Hour)
			if fail {
				return errors.New("late")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		res, err := p.Run(bg, gpy.Job{Name: "a.py", RunOptions: gpy.RunOptions{Host: h, Now: func() time.Time { return now }}, Source: `
from datetime import datetime
days = [datetime.now().day]
wait(False)
days.append(datetime.now().day)
try:
    wait(True)
except RuntimeError:
    days.append(datetime.now().day)
days
`})
		if err != nil || fmt.Sprint(res.Value) != "[2 3 4]" {
			t.Errorf("%v %v", res.Value, err)
		}
	})
}

// What a script passes to host functions or returns must not fill the memory of
// the application, nor keep it busy.
func TestPoolApplicationMemory(t *testing.T) {
	both(t, func(t *testing.T, iso gpy.Isolation) {
		p := newPool(t, gpy.PoolConfig{Isolation: iso})
		h := gpy.NewHost()
		got := 0
		if err := h.Func("def tool(x: object, y: object = None)", func(x, y any) { got++ }); err != nil {
			t.Fatal(err)
		}
		opt := gpy.RunOptions{Host: h, Limits: gpy.Limits{Exchange: 1 << 20}}
		res, err := p.Run(bg, gpy.Job{Name: "a.py", RunOptions: opt, Source: "tool(1, y=[2, {'a': b'b'}])\nx = 'a' * 400_000\nfor i in range(20): tool([x], y=x[:i])\ntool(1)"})
		if err != nil || got != 22 || len(res.HostCalls) != 22 {
			t.Fatal(err, got, len(res.HostCalls))
		}
		size, left := 0, 0
		for _, c := range res.HostCalls {
			if c.Name != "tool" || c.ArgsLeft != (c.Args == nil) {
				t.Errorf("%+v", c)
			}
			if c.ArgsLeft {
				left++
			} else if l, ok := c.Args[0].([]any); ok {
				size += len(l[0].(string))
			}
		}
		if size != 800_000 || left != 19 || res.HostCalls[0].ArgsLeft {
			t.Errorf("kept %d bytes, left out %d", size, left)
		}

		start := time.Now()
		res, err = p.Run(bg, gpy.Job{Name: "a.py", Source: "from datetime import datetime\nfrom zoneinfo import ZoneInfo\n[datetime(2025, 7, 1, tzinfo=ZoneInfo('Europe/Berlin'))] * 100_000"})
		if err != nil || len(res.Value.([]any)) != 100_000 || fmt.Sprint(res.Value.([]any)[99_999]) != "2025-07-01 00:00:00 +0200 CEST" {
			t.Fatal(err)
		}
		if d := time.Since(start); d > 2*time.Second { // it took 2 s and more to load as many zones
			t.Errorf("%v for time values", d)
		}
	})
}

// Without a configuration, one tenant must not get all of a pool. An
// application without tenants has no such limit.
func TestPoolTenantDefaults(t *testing.T) {
	for tenant, want := range map[string]int{"a": 2, "": 4} {
		p := newPool(t, gpy.PoolConfig{Isolation: gpy.InProcess, MaxConcurrent: 4})
		var running, most atomic.Int64
		h := gpy.NewHost()
		if err := h.Func("def wait()", func() {
			for n := running.Add(1); ; {
				if m := most.Load(); n <= m || most.CompareAndSwap(m, n) {
					break
				}
			}
			time.Sleep(100 * time.Millisecond)
			running.Add(-1)
		}); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if _, err := p.Run(bg, gpy.Job{Tenant: tenant, Name: "a.py", Source: "wait()", RunOptions: gpy.RunOptions{Host: h}}); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if got := int(most.Load()); got != want {
			t.Errorf("tenant %q: %d at the same time, want %d", tenant, got, want)
		}
		sessions := 0
		for range 5 {
			ctx, cancel := context.WithTimeout(bg, 50*time.Millisecond)
			if s, err := p.Session(ctx, tenant, gpy.SessionOptions{}); err == nil {
				sessions++
				defer s.Close()
			}
			cancel()
		}
		if sessions != want {
			t.Errorf("tenant %q: %d sessions, want %d", tenant, sessions, want)
		}
	}
}

// A script that runs again is not compiled again, but what it was checked
// against has to be the same.
func TestPoolRemembersSources(t *testing.T) {
	both(t, func(t *testing.T, iso gpy.Isolation) {
		p := newPool(t, gpy.PoolConfig{Isolation: iso, MaxConcurrent: 1, Modules: fstest.MapFS{"lib.py": {Data: []byte("n = 0\ndef inc():\n    global n\n    n += 1\n    return n")}}})
		host := func(sig string) *gpy.Host {
			h := gpy.NewHost()
			if err := h.Func(sig, func(x any) string { return fmt.Sprint(sig[:7], x) }); err != nil {
				t.Fatal(err)
			}
			return h
		}
		// Long enough for its check to take most of the time.
		src := "import lib\nunused = 0\ndef f():\n    a = 1\n    pass\n" + strings.Repeat("def g(x: int) -> int:\n    return [x, x + 1][0]\n", 3000) + "[lib.inc(), tool(n)]"
		run := func(h *gpy.Host, inputs map[string]any) (*gpy.Result, time.Duration, error) {
			start := time.Now()
			res, err := p.Run(bg, gpy.Job{Name: "a.py", Source: src, Check: true, RunOptions: gpy.RunOptions{Host: h, Inputs: inputs}})
			return res, time.Since(start), err
		}
		h, in := host("def tool(x: int) -> str"), map[string]any{"n": 5}
		first, slow, err := run(h, in)
		if err != nil || fmt.Sprint(first.Value) != "[1 def too5]" || len(first.Warnings) == 0 {
			t.Fatalf("%v %v %d warnings", first.Value, err, len(first.Warnings))
		}
		fast := slow
		for range 3 {
			res, d, err := run(h, in)
			if err != nil || fmt.Sprint(res.Value) != "[1 def too5]" || !reflect.DeepEqual(res.Warnings, first.Warnings) {
				t.Fatalf("%v %v", res.Value, err)
			}
			fast = min(fast, d)
		}
		t.Logf("%v, then %v", slow, fast)
		if fast > slow/3 {
			t.Errorf("%v, then still %v", slow, fast)
		}
		var ce *gpy.CheckError
		if _, _, err := run(host("def other(x: int) -> str"), in); !errors.As(err, &ce) {
			t.Errorf("another function: %v", err)
		}
		if _, _, err := run(h, map[string]any{"m": 5}); !errors.As(err, &ce) {
			t.Errorf("other inputs: %v", err)
		}
	})
}

// A host call says where it was made, through helpers and modules.
func TestPoolCallSites(t *testing.T) {
	both(t, func(t *testing.T, iso gpy.Isolation) {
		p := newPool(t, gpy.PoolConfig{Isolation: iso, Modules: fstest.MapFS{"lib.py": {Data: []byte("import crm\ndef find(x):\n    return crm.get(x)")}}})
		h := gpy.NewHost()
		var seen [][]gpy.Site
		for _, f := range []string{"get", "put"} {
			if err := h.ModuleFunc("crm", "def "+f+"(x: object = None)", func(ctx context.Context, _ any) { seen = append(seen, gpy.CallSites(ctx)) }); err != nil {
				t.Fatal(err)
			}
		}
		res, err := p.Run(bg, gpy.Job{Name: "a.py", RunOptions: gpy.RunOptions{Host: h}, Source: `import crm, lib
s = "ä"; crm.get(crm.put(1))
def f(n):
    if n: return f(n - 1)
    lib.find(
        2)
f(1)
[crm.get(x) for x in [1]]
(lambda: crm.put())()
def deep(n): return deep(n - 1) if n else crm.get()
deep(50)
`})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for i, c := range res.HostCalls {
			if !slices.Equal(c.Sites, seen[i]) {
				t.Errorf("the function of call %d saw %v, not %v", i, seen[i], c.Sites)
			}
			s := ""
			for _, x := range c.Sites {
				s += fmt.Sprintf(" %s:%d:%d", x.File, x.Line, x.Col)
			}
			got = append(got, c.Name+s)
		}
		want := []string{"crm.put a.py:2:23", "crm.get a.py:2:15", "crm.get lib.py:3:16 a.py:5:9 a.py:4:18 a.py:7:1", "crm.get a.py:8:6", "crm.put a.py:9:14 a.py:9:2",
			"crm.get" + strings.Repeat(" a.py:10:21", 16)}
		want[5] = strings.Replace(want[5], ":21", ":47", 1)
		if !slices.Equal(got, want) {
			t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	})
}
