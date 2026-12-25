package gpy

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Isolation selects where the scripts of a pool run.
type Isolation int

const (
	// WorkerProcess runs scripts in separate processes. Not even a fatal
	// error of the interpreter can harm the application. Needs WorkerMain.
	WorkerProcess Isolation = iota
	// InProcess runs scripts in the application, with the same limits. It is
	// faster, but a fatal error of the interpreter ends the application.
	// Meant for programs with a single user, such as desktop applications.
	InProcess
)

// PoolConfig configures a pool. Zero fields take the default in brackets.
type PoolConfig struct {
	Isolation Isolation // [WorkerProcess]

	MaxConcurrent int   // scripts running at the same time [number of CPUs]
	MemoryBudget  int64 // sum of the memory limits of all runs and sessions [MaxConcurrent * DefaultLimits.Memory]
	Queue         int   // waiting requests; more are rejected with ErrBusy [100]

	// Limits per tenant, so that none can block the others. Negative means no
	// limit. The defaults of the first two do not apply to the tenant "", for
	// applications that have none.
	TenantConcurrent int           // [half of MaxConcurrent, at least 1]
	TenantSessions   int           // [as many as fit in half of MemoryBudget, at least 1]
	TenantQueue      int           // [a quarter of Queue]
	TenantSteps      int64         // steps per TenantWindow; may be exceeded by runs already started [no limit]
	TenantWindow     time.Duration // [1 minute]

	MinWorkers  int           // kept ready [1]
	MaxRuns     int           // after which a worker is replaced; 1 gives every run a new process [1000]
	IdleTimeout time.Duration // after which unused workers above MinWorkers end [1 minute]
	SessionIdle time.Duration // after which unused sessions end [10 minutes]

	// Modules holds the local modules for scripts passed as source. They
	// are read once when the pool is created.
	Modules fs.FS
	// Command starts another program as worker, for example the gpy
	// command. Default: the running program.
	Command []string
	// RequireSeccomp makes NewPool and Run fail if the workers cannot filter
	// their system calls. Set it in production; it needs Linux on amd64 or
	// arm64. Without it, Stats.Filtered tells whether the filter is active.
	RequireSeccomp bool
	// OnRun is called after every run and rejection, for metrics. It must
	// be fast and safe for concurrent use.
	OnRun func(RunInfo)
}

// RunInfo describes a finished or rejected run for monitoring.
type RunInfo struct {
	Tenant  string
	Session bool
	Wait    time.Duration // in the queue and for a worker
	Usage   Usage
	Err     error
}

// Stats is a snapshot of a pool.
type Stats struct {
	Running, Queued, Sessions int
	Workers, IdleWorkers      int
	MemoryReserved            int64 // sum of the memory limits in use
	Filtered                  bool  // the system calls of the workers are restricted

	// Totals since the pool was created.
	Runs           uint64
	Rejected       uint64 // busy, over quota or canceled while waiting
	LimitErrors    uint64
	WorkerErrors   uint64
	WorkersStarted uint64
	Wait           time.Duration
}

var (
	// ErrBusy is returned when the queue is full.
	ErrBusy = errors.New("gpy: pool is busy")
	// ErrClosed is returned after Close.
	ErrClosed = errors.New("gpy: pool is closed")
)

// QuotaError is returned when a tenant has used up its steps.
type QuotaError struct{ RetryAfter time.Duration }

func (e *QuotaError) Error() string {
	return fmt.Sprintf("gpy: step quota is used up, retry in %v", e.RetryAfter.Round(time.Second))
}

// Job is a script to be run by a pool.
type Job struct {
	Tenant string // for limits per tenant; set by the application

	// Either a compiled program or source code. Prefer source code for
	// untrusted scripts: it is then also parsed in the worker.
	Program *Program
	Name    string
	Source  string
	Check   bool // check the source first; errors are returned as *CheckError
	Count   bool // count for Result.Counts; for a Program it is in CompileOptions

	// Observe is not supported in worker processes. There, Now is only
	// asked at the start and after every host function, by the goroutine that
	// called Run: in between, the script sees a clock that stands still.
	RunOptions
}

// Pool runs scripts of many tenants with limited resources and manages the
// worker processes. It is safe for concurrent use.
type Pool struct {
	cfg     PoolConfig
	modules fs.FS
	zipped  []byte
	command []string
	base    context.Context // ends when running scripts must stop
	abort   context.CancelFunc
	procs   sync.WaitGroup // worker processes, including starting ones
	janitor sync.WaitGroup

	mu       sync.Mutex
	closed   bool
	stop     chan struct{}
	drained  chan struct{} // closed when closed and nothing runs
	stats    Stats
	tenants  map[string]*tenant
	ring     []*tenant // in round-robin order
	next     int
	held     *ticket // waits for memory; nobody may overtake it
	all      map[*proc]bool
	idle     []*proc // least recently used first
	sessions map[*PoolSession]bool
	fails    int // consecutive failed starts
	retryAt  time.Time
	failure  error
}

type tenant struct {
	name     string
	running  int
	sessions int
	queue    []*ticket
	steps    int64
	window   time.Time // start
}

// ticket is a request for resources: a run needs a slot and memory, a
// session memory, and a run in a session a slot.
type ticket struct {
	tenant  *tenant
	slot    bool
	session bool
	mem     int64
	ready   chan struct{}
	granted bool
	err     error
}

// NewPool creates a pool and starts its first workers. Close it to end them.
func NewPool(cfg PoolConfig) (*Pool, error) {
	def := func(p *int, d int) {
		if *p <= 0 {
			*p = d
		}
	}
	def(&cfg.MaxConcurrent, runtime.GOMAXPROCS(0))
	def(&cfg.Queue, 100)
	def(&cfg.TenantQueue, max(1, cfg.Queue/4))
	def(&cfg.MinWorkers, 1)
	def(&cfg.MaxRuns, 1000)
	cfg.MinWorkers = min(cfg.MinWorkers, cfg.MaxConcurrent)
	if cfg.MemoryBudget <= 0 {
		cfg.MemoryBudget = int64(cfg.MaxConcurrent) * DefaultLimits.Memory
	}
	for d, v := range map[*time.Duration]time.Duration{&cfg.TenantWindow: time.Minute, &cfg.IdleTimeout: time.Minute, &cfg.SessionIdle: 10 * time.Minute} {
		if *d <= 0 {
			*d = v
		}
	}
	p := &Pool{cfg: cfg, stop: make(chan struct{}), drained: make(chan struct{}), tenants: map[string]*tenant{}, all: map[*proc]bool{}, sessions: map[*PoolSession]bool{}}
	var err error
	if p.zipped, err = zipModules(cfg.Modules); err != nil {
		return nil, err
	}
	if len(p.zipped) > 0 { // the same snapshot in both kinds of isolation
		if p.modules, err = zip.NewReader(bytes.NewReader(p.zipped), int64(len(p.zipped))); err != nil {
			return nil, err
		}
	}
	p.base, p.abort = context.WithCancel(context.Background())
	if cfg.Isolation == WorkerProcess {
		switch {
		case len(cfg.Command) > 0:
			p.command = append([]string{}, cfg.Command...)
			if strings.ContainsRune(p.command[0], filepath.Separator) {
				p.command[0], err = filepath.Abs(p.command[0])
			}
		case !workerReady.Load():
			// Without it, every worker would run the application again.
			err = errors.New("gpy: call gpy.WorkerMain() first in main to use worker processes")
		default:
			var path string
			path, err = workerPath()
			p.command = []string{path}
		}
		if err == nil {
			err = p.fill()
		}
		if err != nil {
			p.Close(context.Background())
			return nil, err
		}
	}
	p.janitor.Add(1)
	go p.clean()
	return p, nil
}

// ---- admission ----

func (p *Pool) tenant(name string) *tenant {
	t := p.tenants[name]
	if t == nil {
		t = &tenant{name: name, window: time.Now()}
		p.tenants[name] = t
		p.ring = append(p.ring, t)
	}
	return t
}

// quota returns an error if the tenant has no steps left.
func (p *Pool) quota(t *tenant) error {
	if p.cfg.TenantSteps <= 0 {
		return nil
	}
	if left := p.cfg.TenantWindow - time.Since(t.window); left <= 0 {
		t.window, t.steps = time.Now(), 0
	} else if t.steps >= p.cfg.TenantSteps {
		return &QuotaError{RetryAfter: left}
	}
	return nil
}

// acquire waits until the resources are available.
func (p *Pool) acquire(ctx context.Context, name string, k ticket) (*ticket, error) {
	if k.mem < 0 {
		return nil, errors.New("gpy: a pool needs a memory limit for every run")
	}
	if k.mem > p.cfg.MemoryBudget {
		return nil, fmt.Errorf("gpy: memory limit %d is larger than the budget of the pool (%d)", k.mem, p.cfg.MemoryBudget)
	}
	k.ready = make(chan struct{})
	t := &k
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, ErrClosed
	}
	t.tenant = p.tenant(name)
	err := p.quota(t.tenant)
	if err == nil {
		t.tenant.queue = append(t.tenant.queue, t)
		p.stats.Queued++
		p.dispatch()
		if err = t.err; err == nil && !t.granted && (p.stats.Queued > p.cfg.Queue || len(t.tenant.queue) > p.cfg.TenantQueue) {
			p.drop(t)
			p.dispatch()
			err = ErrBusy
		}
	}
	if err != nil {
		p.stats.Rejected++
	}
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	select {
	case <-t.ready:
	case <-ctx.Done():
		p.mu.Lock()
		if !t.granted && t.err == nil {
			p.drop(t)
			p.stats.Rejected++
			t.err = &LimitError{Kind: "canceled", Cause: ctx.Err()}
			p.dispatch()
		}
		p.mu.Unlock()
	}
	// Either the ticket was dropped above or ready is closed.
	if t.err != nil {
		return nil, t.err
	}
	return t, nil
}

// drop removes a waiting ticket.
func (p *Pool) drop(t *ticket) {
	q := t.tenant.queue
	for i := range q {
		if q[i] == t {
			t.tenant.queue = append(q[:i:i], q[i+1:]...)
			p.stats.Queued--
			break
		}
	}
	if p.held == t {
		p.held = nil
	}
}

// dispatch serves waiting tickets as far as possible.
func (p *Pool) dispatch() {
	for {
		t := p.pick()
		if t == nil {
			return
		}
		p.drop(t)
		if t.err == nil {
			t.granted = true
			p.stats.MemoryReserved += t.mem
			if t.slot {
				p.stats.Running++
				t.tenant.running++
			}
			if t.session {
				p.stats.Sessions++
				t.tenant.sessions++
			}
		}
		close(t.ready)
	}
}

// pick chooses the next ticket: tenants take turns, and the tickets of a
// tenant are served in order. A ticket that only waits for memory blocks
// all others that need memory, otherwise small runs could starve it. Runs
// in sessions need none and must not wait for it: the memory might be freed
// only when their session ends.
func (p *Pool) pick() *ticket {
	for i := range p.ring {
		n := (p.next + i) % len(p.ring)
		tn := p.ring[n]
		for _, t := range tn.queue {
			if t.slot {
				if t.err = p.quota(tn); t.err != nil {
					return t
				}
			}
			if t.slot && over(tn, tn.running, p.cfg.TenantConcurrent, p.cfg.MaxConcurrent/2) ||
				t.session && over(tn, tn.sessions, p.cfg.TenantSessions, int(p.cfg.MemoryBudget/2/max(1, t.mem))) {
				if p.held == t {
					p.held = nil
				}
				continue
			}
			if t.slot && p.stats.Running >= p.cfg.MaxConcurrent {
				continue
			}
			if t.mem > 0 {
				if p.held != nil && p.held != t {
					continue
				}
				if p.stats.MemoryReserved+t.mem > p.cfg.MemoryBudget {
					p.held = t
					continue
				}
			}
			p.next = (n + 1) % len(p.ring)
			return t
		}
	}
	return nil
}

// over tells whether a tenant already has as much as it may, by the
// configuration or by default.
func over(t *tenant, n, limit, def int) bool {
	if limit == 0 && t.name != "" {
		limit = max(1, def)
	}
	return limit > 0 && n >= limit
}

func (p *Pool) release(t *ticket) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stats.MemoryReserved -= t.mem
	if t.slot {
		p.stats.Running--
		t.tenant.running--
	}
	if t.session {
		p.stats.Sessions--
		t.tenant.sessions--
	}
	p.dispatch()
	p.checkDrained()
}

func (p *Pool) checkDrained() {
	if p.closed && p.stats.Running == 0 {
		select {
		case <-p.drained:
		default:
			close(p.drained)
		}
	}
}

// ---- runs ----

// Run waits for free resources and runs a job in a new sandbox. Besides the
// errors of Program.Run it returns ErrBusy, ErrClosed, *QuotaError,
// *CheckError, *SyntaxError and *WorkerError. The Result is never nil.
//
// Host functions run in the calling goroutine of the application. If one
// ignores its context, Run does not return before it.
func (p *Pool) Run(ctx context.Context, job Job) (*Result, error) {
	start := time.Now()
	opt := &job.RunOptions
	res := &Result{Vars: opt.Vars}
	if job.Program == nil && opt.Host == nil {
		opt.Host = NewHost()
	}
	if p.cfg.Isolation == WorkerProcess && opt.Observe != nil {
		return res, errors.New("gpy: Observe is not supported in worker processes")
	}
	t, err := p.acquire(ctx, job.Tenant, ticket{slot: true, mem: pick(opt.Limits.Memory, DefaultLimits.Memory)})
	info := RunInfo{Tenant: job.Tenant}
	if err != nil {
		info.Wait, info.Err = time.Since(start), err
		p.report(info)
		return res, err
	}
	defer p.release(t)
	ctx, cancel := p.withAbort(ctx)
	defer cancel()
	begin, started := time.Now(), false
	if p.cfg.Isolation == InProcess {
		var prog *Program
		var warnings []Diagnostic
		if prog, warnings, err = p.compile(&job); err == nil {
			begin = time.Now()
			res, err = prog.Run(ctx, *opt)
			res.Warnings = warnings
		}
	} else {
		m := newRunMsg(opt)
		m.name, m.src, m.check, m.count = job.Name, job.Source, job.Check, job.Count
		if job.Program != nil {
			m.program, m.hash = job.Program.encoded()
		}
		for try := 0; ; try++ {
			var w *proc
			if w, err = p.worker(ctx); err != nil {
				break
			}
			begin, started = time.Now(), true
			err = p.use(w, func() (healthy bool, err error) {
				_, healthy, err = w.run(ctx, m, opt, res)
				return healthy, err
			})
			if err != errNotSent || try == 2 {
				break
			}
		}
	}
	info.Wait, info.Usage, info.Err = begin.Sub(start), res.Usage, err
	p.finish(t, info, opt.Limits, started)
	return res, err
}

func newRunMsg(opt *RunOptions) *runMsg {
	m := &runMsg{program: []byte{}, limits: opt.Limits, inputs: opt.Inputs, host: []any{}, sleep: opt.Sleep, stream: opt.Stdout != nil, keep: opt.Keep, vars: opt.Vars}
	if opt.Now != nil {
		m.now = opt.Now()
	}
	if opt.Seed != nil {
		m.seed = int64(*opt.Seed)
	}
	return m
}

// withAbort returns a context that also ends when the pool is shut down.
func (p *Pool) withAbort(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(p.base, cancel)
	return ctx, func() { stop(); cancel() }
}

func (p *Pool) compile(job *Job) (prog *Program, warnings []Diagnostic, err error) {
	if job.Program != nil {
		return job.Program, nil, nil
	}
	if job.Check {
		var names []string
		for n := range job.Inputs {
			names = append(names, n)
		}
		if warnings, err = checkFirst(job.Name, job.Source, CheckOptions{Modules: p.modules, Host: job.Host, Inputs: names, Vars: job.Vars}); err != nil {
			return nil, nil, err
		}
	}
	prog, err = Compile(job.Name, job.Source, CompileOptions{Modules: p.modules, Host: job.Host, Count: job.Count})
	return prog, warnings, err
}

// finish updates the quota and the statistics.
func (p *Pool) finish(t *ticket, info RunInfo, lim Limits, started bool) {
	steps := info.Usage.Steps
	var we *WorkerError
	var le *LimitError
	p.mu.Lock()
	p.stats.Runs++
	p.stats.Wait += info.Wait
	switch {
	case errors.As(info.Err, &we):
		p.stats.WorkerErrors++
	case errors.As(info.Err, &le):
		p.stats.LimitErrors++
	}
	if started && steps == 0 && (we != nil || le != nil) { // unknown: assume the worst
		steps = max(0, pick(lim.Steps, DefaultLimits.Steps))
	}
	p.quota(t.tenant) // starts a new window if necessary
	t.tenant.steps += steps
	p.mu.Unlock()
	p.report(info)
}

func (p *Pool) report(info RunInfo) {
	if p.cfg.OnRun != nil {
		p.cfg.OnRun(info)
	}
}

// ---- workers ----

// worker returns an idle worker or starts one. It must be given back with
// use or retire.
func (p *Pool) worker(ctx context.Context) (*proc, error) {
	p.mu.Lock()
	for len(p.idle) > 0 {
		w := p.idle[len(p.idle)-1]
		p.idle = p.idle[:len(p.idle)-1]
		if w.alive() {
			p.mu.Unlock()
			return w, nil
		}
	}
	p.mu.Unlock()
	return p.start(ctx)
}

func (p *Pool) start(ctx context.Context) (*proc, error) {
	p.mu.Lock()
	if p.base.Err() != nil {
		p.mu.Unlock()
		return nil, ErrClosed
	}
	if time.Now().Before(p.retryAt) {
		err := p.failure
		p.mu.Unlock()
		return nil, err
	}
	p.procs.Add(1) // before Close can wait
	p.stats.WorkersStarted++
	p.mu.Unlock()

	ctx, cancel := p.withAbort(ctx)
	defer cancel()
	w, err := startProc(ctx, p.command, p.zipped, func(w *proc) {
		p.mu.Lock()
		delete(p.all, w)
		for i := range p.idle {
			if p.idle[i] == w {
				p.idle = append(p.idle[:i:i], p.idle[i+1:]...)
				break
			}
		}
		p.mu.Unlock()
		p.procs.Done()
	})
	p.mu.Lock()
	defer p.mu.Unlock()
	if err == nil && p.cfg.RequireSeccomp && !w.filtered {
		w.kill() // exited calls Done
		return nil, errors.New("gpy: workers cannot filter system calls here")
	}
	if err != nil {
		p.procs.Done()
		if ctx.Err() != nil {
			return nil, &LimitError{Kind: "canceled", Cause: ctx.Err()}
		}
		// Do not start processes in a tight loop if something is broken.
		p.fails++
		p.failure = err
		p.retryAt = time.Now().Add(min(100*time.Millisecond<<min(p.fails-1, 10), 30*time.Second))
		return nil, err
	}
	p.fails = 0
	p.stats.Filtered = w.filtered
	if w.alive() {
		p.all[w] = true
	}
	if p.base.Err() != nil {
		w.kill()
	}
	return w, nil
}

// use runs f with a worker and then puts it back or replaces it.
func (p *Pool) use(w *proc, f func() (healthy bool, err error)) error {
	healthy := false
	defer func() { // also after a panic in a callback
		p.mu.Lock()
		defer p.mu.Unlock()
		if !healthy || w.runs >= p.cfg.MaxRuns || p.base.Err() != nil || !w.alive() {
			w.kill()
			return
		}
		w.since = time.Now()
		p.idle = append(p.idle, w)
	}()
	var err error
	healthy, err = f()
	return err
}

// fill starts workers until MinWorkers are available.
func (p *Pool) fill() error {
	p.mu.Lock()
	n := p.cfg.MinWorkers - len(p.all)
	p.mu.Unlock()
	errs := make(chan error, max(n, 0))
	for range n {
		go func() {
			w, err := p.start(p.base)
			if err == nil {
				p.use(w, func() (bool, error) { return true, nil })
			}
			errs <- err
		}()
	}
	var err error
	for range n {
		err = errors.Join(err, <-errs)
	}
	return err
}

// clean ends unused workers and sessions and replaces lost workers.
func (p *Pool) clean() {
	defer p.janitor.Done()
	every := min(max(min(p.cfg.IdleTimeout, p.cfg.SessionIdle)/4, 10*time.Millisecond), time.Second)
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-p.stop:
			return
		case <-tick.C:
		}
		p.mu.Lock()
		for len(p.idle) > 0 && len(p.all) > p.cfg.MinWorkers && time.Since(p.idle[0].since) > p.cfg.IdleTimeout {
			w := p.idle[0]
			p.idle = p.idle[1:]
			delete(p.all, w)
			w.kill()
		}
		var old []*PoolSession
		for s := range p.sessions {
			old = append(old, s)
		}
		ring := p.ring[:0:0]
		for _, t := range p.ring {
			if len(t.queue) > 0 || t.running > 0 || t.sessions > 0 || time.Since(t.window) < p.cfg.TenantWindow {
				ring = append(ring, t)
			} else {
				delete(p.tenants, t.name)
			}
		}
		if len(ring) < len(p.ring) {
			p.ring, p.next = ring, 0
		}
		p.mu.Unlock()
		for _, s := range old {
			s.expire(p.cfg.SessionIdle)
		}
		if p.cfg.Isolation == WorkerProcess {
			p.fill() // errors are reported by the next run
		}
	}
}

// Stats returns the current state of the pool.
func (p *Pool) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.stats
	s.Workers, s.IdleWorkers = len(p.all), len(p.idle)
	return s
}

// Close stops accepting jobs, rejects waiting ones and lets running ones
// finish until ctx ends; then they are canceled. It returns after all worker
// processes have ended. The error is ctx.Err() if runs had to be canceled.
func (p *Pool) Close(ctx context.Context) error {
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		close(p.stop)
		for _, tn := range p.ring {
			for _, t := range tn.queue {
				t.err = ErrClosed
				close(t.ready)
			}
			tn.queue = nil
		}
		p.stats.Queued, p.held = 0, nil
		p.checkDrained()
	}
	p.mu.Unlock()
	var err error
	select {
	case <-p.drained:
	default:
		select {
		case <-p.drained:
		case <-ctx.Done():
			err = ctx.Err()
			p.mu.Lock()
			p.abort()
			p.mu.Unlock()
			// Scripts stop at once; only a host function that ignores its
			// context takes longer. Its worker is killed below.
			select {
			case <-p.drained:
			case <-time.After(killDelay):
			}
		}
	}
	p.mu.Lock()
	p.abort() // under the lock: no worker starts afterwards
	for w := range p.all {
		w.kill()
	}
	var open []*PoolSession
	for s := range p.sessions {
		open = append(open, s)
	}
	p.mu.Unlock()
	for _, s := range open {
		go s.Close() // may wait for a host function
	}
	p.janitor.Wait()
	p.procs.Wait()
	return err
}

// ---- sessions ----

// PoolSession is a session with resources of a pool. Its memory limit counts
// against the budget until it is closed.
type PoolSession struct {
	pool   *Pool
	opt    SessionOptions
	ticket *ticket

	mu    sync.Mutex
	local *Session // InProcess
	w     *proc    // WorkerProcess
	names []string
	ended bool
	used  time.Time
}

// Session opens a session for a tenant, waiting for free memory if needed.
// The modules are those of the pool; opt.Modules must be nil. The session
// ends with Close, after a limit was reached, or when it was unused for
// PoolConfig.SessionIdle.
func (p *Pool) Session(ctx context.Context, tenant string, opt SessionOptions) (*PoolSession, error) {
	if opt.Modules != nil {
		return nil, errors.New("gpy: set the modules in PoolConfig")
	}
	opt.Modules = p.modules
	t, err := p.acquire(ctx, tenant, ticket{session: true, mem: pick(opt.Limits.Memory, DefaultLimits.Memory)})
	if err != nil {
		return nil, err
	}
	s := &PoolSession{pool: p, opt: opt, ticket: t, used: time.Now()}
	if p.cfg.Isolation == InProcess {
		s.local = NewSession(opt)
	} else if s.w, err = p.worker(ctx); err != nil {
		p.release(t)
		return nil, err
	}
	p.mu.Lock()
	closed := p.closed
	if !closed {
		p.sessions[s] = true
	}
	p.mu.Unlock()
	if closed {
		s.Close()
		return nil, ErrClosed
	}
	return s, nil
}

// Run executes a script in the session. After a *ScriptError, *SyntaxError
// or *CheckError the session stays usable, after other errors of the script
// it has ended. ErrBusy and *QuotaError do not affect it.
func (s *PoolSession) Run(ctx context.Context, name, src string, opt ScriptOptions) (*Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	start := time.Now()
	res := &Result{}
	if s.ended {
		return res, ErrSessionLost
	}
	p := s.pool
	info := RunInfo{Tenant: s.ticket.tenant.name, Session: true}
	t, err := p.acquire(ctx, info.Tenant, ticket{slot: true})
	if err != nil {
		info.Wait, info.Err = time.Since(start), err
		p.report(info)
		return res, err
	}
	defer p.release(t)
	ctx, cancel := p.withAbort(ctx)
	defer cancel()
	begin := time.Now()
	healthy := false
	defer func() {
		s.used = time.Now()
		if !healthy {
			s.end()
		}
	}()
	if s.local != nil {
		res, err = s.local.Run(ctx, name, src, opt)
		s.names = s.local.Names()
		healthy = !s.local.lost
	} else {
		o := &RunOptions{Limits: s.opt.Limits, Inputs: opt.Inputs, Host: s.opt.Host, Stdout: opt.Stdout, Now: s.opt.Now, Seed: s.opt.Seed, Sleep: s.opt.Sleep}
		m := newRunMsg(o)
		m.name, m.src, m.check, m.session = name, src, opt.Check, true
		s.names, healthy, err = s.w.run(ctx, m, o, res)
		var le *LimitError
		if errors.As(err, &le) {
			healthy = false
		}
		if err == errNotSent {
			err = ErrSessionLost
		}
	}
	info.Wait, info.Usage, info.Err = begin.Sub(start), res.Usage, err
	p.finish(t, info, s.opt.Limits, true)
	return res, err
}

// Names lists the variables defined so far, at most 1000.
func (s *PoolSession) Names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return nil
	}
	return append([]string(nil), s.names...)
}

// Close ends the session and frees its resources. It waits for a running
// script.
func (s *PoolSession) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.end()
}

func (s *PoolSession) expire(idle time.Duration) {
	if s.mu.TryLock() { // otherwise it is in use
		if time.Since(s.used) > idle {
			s.end()
		}
		s.mu.Unlock()
	}
}

func (s *PoolSession) end() {
	if s.ended {
		return
	}
	s.ended = true
	if s.local != nil {
		s.local.Close()
	} else {
		s.w.kill() // the process holds the data of the tenant
	}
	p := s.pool
	p.mu.Lock()
	delete(p.sessions, s)
	p.mu.Unlock()
	p.release(s.ticket)
}
