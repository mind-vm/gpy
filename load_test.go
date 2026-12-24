package gpy_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mind-vm/gpy"
)

func pidList(p *gpy.Pool) string { return fmt.Sprint(p.PIDs()) }

type samples struct {
	mu   sync.Mutex
	wait map[string][]time.Duration
	all  map[string][]time.Duration
	errs map[string]map[string]int
}

func (s *samples) add(kind string, wait, all time.Duration, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wait[kind], s.all[kind] = append(s.wait[kind], wait), append(s.all[kind], all)
	name := "ok"
	var le *gpy.LimitError
	var we *gpy.WorkerError
	var qe *gpy.QuotaError
	switch {
	case errors.As(err, &le):
		name = string(le.Kind)
	case errors.As(err, &we):
		name = "worker"
	case errors.As(err, &qe):
		name = "quota"
	case errors.Is(err, gpy.ErrBusy):
		name = "busy"
	case err != nil:
		name = err.Error()
	}
	if s.errs[kind] == nil {
		s.errs[kind] = map[string]int{}
	}
	s.errs[kind][name]++
}

func quantile(d []time.Duration, q float64) time.Duration {
	if len(d) == 0 {
		return 0
	}
	slices.Sort(d)
	return d[min(int(q*float64(len(d))), len(d)-1)].Round(10 * time.Microsecond)
}

func rss(pid int) int64 {
	b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/statm")
	f := strings.Fields(string(b))
	if len(f) < 3 {
		return 0
	}
	n, _ := strconv.ParseInt(f[1], 10, 64)
	return n * int64(os.Getpagesize())
}

// TestLoad mixes well-behaved, greedy and hostile tenants while workers are
// killed at random. GPY_LOAD=30s sets the duration.
func TestLoad(t *testing.T) {
	d, err := time.ParseDuration(os.Getenv("GPY_LOAD"))
	if err != nil {
		t.Skip("set GPY_LOAD=30s to run the load test")
	}
	const mb = 1 << 20
	before := runtime.NumGoroutine()
	s := &samples{wait: map[string][]time.Duration{}, all: map[string][]time.Duration{}, errs: map[string]map[string]int{}}
	var waits sync.Map // tenant call -> wait
	budget := int64(512 * mb)
	cpus := runtime.GOMAXPROCS(0)
	concurrent := 2 * cpus
	if n, err := strconv.Atoi(os.Getenv("GPY_LOAD_CONCURRENT")); err == nil {
		concurrent = n
	}
	p, err := gpy.NewPool(gpy.PoolConfig{MaxConcurrent: concurrent, MemoryBudget: budget, TenantConcurrent: max(1, cpus/2), TenantQueue: 20, Queue: 200,
		RequireSeccomp: runtime.GOOS == "linux", OnRun: func(i gpy.RunInfo) { waits.Store(i.Tenant, i.Wait) }})
	if err != nil {
		t.Fatal(err)
	}
	h := gpy.NewHost()
	h.Func("def tasks(n: int) -> list", func(n int) []map[string]any {
		out := make([]map[string]any, n)
		for i := range out {
			out[i] = map[string]any{"id": i, "title": "task " + strconv.Itoa(i), "done": i%3 == 0}
		}
		return out
	})
	small := "open = [t for t in tasks(100) if not t['done']]\n{'n': len(open), 'first': open[0]['title']}"
	cpu := "s = 0\nfor i in range(1_000_000):\n  s += i * i % 7\ns"
	memory := "x = []\nfor i in range(450_000):\n  x.append('item ' + str(i))\nlen(x)"
	evil := []string{"while True: pass", "x = []\nwhile True: x.append('a' * 1000 + str(len(x)))", "x = 'a' * 10**12", "import re\nre.match(r'(a+)+$', 'a' * 50 + 'b')",
		"def f(): f()\nf()", "while True: print('x' * 1000)", "x = ['a']\nfor i in range(40): x = [x, x]\nrepr(x)"}

	ctx, stop := context.WithTimeout(bg, d)
	defer stop()
	var wg sync.WaitGroup
	client := func(kind, tenant string, pause time.Duration, job func() gpy.Job) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				j := job()
				j.Tenant = tenant
				c, cancel := bg, context.CancelFunc(func() {})
				if kind == "cancel" {
					c, cancel = context.WithTimeout(bg, time.Duration(rand.IntN(20))*time.Millisecond)
				}
				start := time.Now()
				_, err := p.Run(c, j)
				cancel()
				w, _ := waits.Load(tenant)
				wait, _ := w.(time.Duration)
				s.add(kind, wait, time.Since(start), err)
				if errors.Is(err, gpy.ErrBusy) {
					time.Sleep(5 * time.Millisecond)
				}
				time.Sleep(pause)
			}
		}()
	}
	source := func(src string, mem int64) func() gpy.Job {
		return func() gpy.Job {
			return gpy.Job{Name: "a.py", Source: src, RunOptions: gpy.RunOptions{Host: h, Limits: gpy.Limits{Memory: mem}}}
		}
	}
	for i := range 20 {
		client("normal", "normal"+strconv.Itoa(i), 20*time.Millisecond, source(small, 16*mb))
	}
	for range 40 { // one tenant with far too many requests
		client("greedy", "greedy", 0, source(cpu, 16*mb))
	}
	for i := range 4 {
		client("memory", "memory"+strconv.Itoa(i), 0, source(memory, 64*mb))
	}
	for i := range 6 {
		client("evil", "evil"+strconv.Itoa(i%2), 0, func() gpy.Job { return source(evil[rand.IntN(len(evil))], 64*mb)() })
	}
	client("cancel", "cancel", 0, source("while True: pass", 16*mb))
	wg.Add(3)
	go func() { // sessions
		defer wg.Done()
		for ctx.Err() == nil {
			se, err := p.Session(ctx, "session", gpy.SessionOptions{Limits: gpy.Limits{Memory: 16 * mb}})
			if err != nil {
				continue
			}
			for i := range 20 {
				start := time.Now()
				res, err := se.Run(bg, "", "try: n += 1\nexcept NameError: n = 0\nn", gpy.ScriptOptions{})
				if err == nil && res.Value != int64(i) {
					err = fmt.Errorf("session lost its state: %v", res.Value)
				}
				s.add("session", 0, time.Since(start), err)
				if err != nil {
					break
				}
			}
			se.Close()
		}
	}()
	kills := 0
	go func() { // chaos
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
				if pids := p.PIDs(); len(pids) > 0 {
					killProcess(pids[rand.IntN(len(pids))])
					kills++
				}
			}
		}
	}()
	var lag []time.Duration
	var peakWorkers, peakApp, peakReserved int64
	go func() { // is the application still responsive?
		defer wg.Done()
		for i := 0; ctx.Err() == nil; i++ {
			start := time.Now()
			time.Sleep(time.Millisecond)
			lag = append(lag, time.Since(start)-time.Millisecond)
			if i%20 == 0 {
				var sum int64
				for _, pid := range p.PIDs() {
					sum += rss(pid)
				}
				peakWorkers, peakApp, peakReserved = max(peakWorkers, sum), max(peakApp, rss(os.Getpid())), max(peakReserved, p.Stats().MemoryReserved)
			}
		}
	}()
	wg.Wait()
	pids := p.PIDs()
	st := p.Stats()
	c, cancel := context.WithTimeout(bg, 10*time.Second)
	defer cancel()
	if err := p.Close(c); err != nil {
		t.Error(err)
	}
	gone(t, pids)
	time.Sleep(200 * time.Millisecond)

	t.Logf("%v, %d CPUs, %d concurrent, %d runs (%.0f/s), %d workers killed, %d started", d, cpus, concurrent, st.Runs, float64(st.Runs)/d.Seconds(), kills, st.WorkersStarted)
	for _, k := range []string{"normal", "greedy", "memory", "evil", "cancel", "session"} {
		t.Logf("%-8s %6d  wait p50 %8v p99 %8v  total p50 %8v p99 %8v max %8v  %v", k, len(s.all[k]), quantile(s.wait[k], .5), quantile(s.wait[k], .99),
			quantile(s.all[k], .5), quantile(s.all[k], .99), quantile(s.all[k], 1), s.errs[k])
	}
	t.Logf("application: delay p99 %v max %v, resident %d MB; workers %d MB; reserved %d of %d MB; goroutines %d -> %d",
		quantile(lag, .99), quantile(lag, 1), peakApp/mb, peakWorkers/mb, peakReserved/mb, budget/mb, before, runtime.NumGoroutine())

	allowed := map[string][]string{"normal": {"ok", "worker"}, "greedy": {"ok", "worker", "busy"}, "memory": {"ok", "worker"}, "cancel": {"canceled", "worker"}, "session": {"ok", "worker", gpy.ErrSessionLost.Error()}}
	for k, names := range allowed {
		for n, c := range s.errs[k] {
			if !slices.Contains(names, n) {
				t.Errorf("%s: %d times %q", k, c, n)
			}
		}
	}
	if len(s.errs["evil"]) == 0 || s.errs["evil"]["ok"] > 0 && s.errs["evil"]["steps"] == 0 {
		t.Errorf("evil: %v", s.errs["evil"])
	}
	if n := runtime.NumGoroutine(); n > before+5 {
		t.Errorf("goroutines: %d -> %d", before, n)
	}
	if int(st.WorkerErrors) > kills {
		t.Errorf("%d worker errors, but only %d were killed", st.WorkerErrors, kills)
	}
}

// TestLoadMemory fills the whole budget with scripts that stay just below
// their limit and produce garbage, the worst case for the real memory.
func TestLoadMemory(t *testing.T) {
	if os.Getenv("GPY_LOAD") == "" || runtime.GOOS != "linux" {
		t.Skip("set GPY_LOAD=30s on Linux")
	}
	const n, mb = 8, 1 << 20
	p := newPool(t, gpy.PoolConfig{MaxConcurrent: n, MemoryBudget: n * 64 * mb})
	src := "x = []\nfor i in range(600_000): x.append('item ' + str(i))\nfor i in range(4_000_000): x[i % 600_000] = 'item ' + str(i)\nlen(x)"
	done := make(chan *gpy.Result)
	for range n {
		go func() {
			res, err := p.Run(bg, gpy.Job{Source: src, RunOptions: gpy.RunOptions{Limits: gpy.Limits{ExecTime: gpy.Unlimited, Steps: gpy.Unlimited}}})
			if err != nil {
				t.Error(err)
			}
			done <- res
		}()
	}
	var peak int64
	var res *gpy.Result
	for left := n; left > 0; {
		select {
		case res = <-done:
			left--
		case <-time.After(5 * time.Millisecond):
			var sum int64
			for _, pid := range p.PIDs() {
				sum += rss(pid)
			}
			peak = max(peak, sum)
		}
	}
	t.Logf("%d runs of 64 MB, each holding %d MB: workers use %d MB, %.1f times the budget", n, res.Usage.PeakMemory/mb, peak/mb, float64(peak)/(n*64*mb))
}
