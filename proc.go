package gpy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mind-vm/gpy/internal/vm"
	"github.com/mind-vm/gpy/internal/wire"
)

const (
	startTimeout = 15 * time.Second // until a new worker reports
	killDelay    = time.Second      // between canceling a run and killing its worker
	sendTimeout  = 15 * time.Second // for a worker to accept a message
)

// WorkerError means that a worker process ended or misbehaved during a run.
// The application and other runs are not affected.
type WorkerError struct {
	Reason string
	Stderr string // end of the worker's error output, for the log only
}

func (e *WorkerError) Error() string { return "gpy: worker failed: " + e.Reason }

// proc is the application's side of a worker process. Everything received
// from it is untrusted.
type proc struct {
	cmd      *exec.Cmd
	in       *os.File
	frames   chan frame // closed when the worker's output ends
	limit    atomic.Int64
	quit     chan struct{}
	killOnce sync.Once
	dead     chan struct{} // closed after the process was reaped
	stderr   tail
	bad      string // why the frames ended, if it was a protocol error

	filtered bool // system calls are filtered

	runs  int
	known []string // hashes of the programs in the worker's cache
	since time.Time
}

type frame struct {
	kind byte
	body []byte
}

// tail keeps the end of a stream.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	const size = 8 << 10
	// A Go crash starts with the reason, so keep the beginning, too.
	if t.b = append(t.b, p...); len(t.b) > 2*size {
		t.b = append(t.b[:size], t.b[len(t.b)-size:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}

// startProc starts a worker. exited is called once after the process has
// ended and was reaped, but only if startProc returned no error.
func startProc(ctx context.Context, command []string, modules []byte, exited func(*proc)) (*proc, error) {
	childIn, in, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	out, childOut, err := os.Pipe()
	if err != nil {
		childIn.Close()
		in.Close()
		return nil, err
	}
	w := &proc{in: in, frames: make(chan frame), quit: make(chan struct{}), dead: make(chan struct{})}
	w.limit.Store(1 << 10)
	w.cmd = exec.Command(command[0], command[1:]...)
	w.cmd.Args[0] = "gpy-worker" // for process lists
	w.cmd.Env = []string{workerEnv + "=1", "GOMAXPROCS=2"}
	w.cmd.Stdin, w.cmd.Stdout, w.cmd.Stderr = childIn, childOut, &w.stderr
	w.cmd.WaitDelay = time.Second
	err = startWorker(w.cmd)
	childIn.Close()
	childOut.Close()
	if err != nil {
		in.Close()
		out.Close()
		return nil, err
	}
	go w.read(out)
	fail := make(chan bool, 1)
	go func() {
		w.cmd.Wait()
		w.in.Close()
		close(w.dead)
		if !<-fail {
			exited(w)
		}
	}()
	err = func() error {
		t := time.NewTimer(startTimeout)
		defer t.Stop()
		select {
		case f, ok := <-w.frames:
			if !ok {
				w.kill()
				<-w.dead
				return &WorkerError{Reason: "it did not start: " + w.cmd.ProcessState.String(), Stderr: w.stderr.String()}
			}
			if v, err := wire.Fields(f.body, 2, false); f.kind != msgHello || err != nil || v[0] != int64(workerVersion) {
				return &WorkerError{Reason: "it is a different program or version"}
			} else {
				w.filtered = v[1] == true
			}
		case <-t.C:
			return &WorkerError{Reason: "it did not start in time; WorkerMain must be called first in main"}
		case <-ctx.Done():
			return ctx.Err()
		}
		return w.send(msgInit, modules)
	}()
	if err != nil {
		w.kill()
		<-w.dead
	}
	fail <- err != nil
	if err != nil {
		return nil, err
	}
	return w, nil
}

// kill ends the process immediately. It is always reaped by startProc.
func (w *proc) kill() {
	w.killOnce.Do(func() {
		close(w.quit)
		w.cmd.Process.Kill()
	})
}

func (w *proc) alive() bool {
	select {
	case <-w.dead:
		return false
	default:
		return true
	}
}

func (w *proc) read(out *os.File) {
	defer out.Close()
	defer close(w.frames)
	r := bufio.NewReader(out)
	for {
		kind, body, err := wire.ReadFrame(r, w.limit.Load)
		if err != nil {
			if errors.Is(err, wire.ErrData) || errors.Is(err, wire.ErrSize) {
				w.bad = err.Error()
				w.kill()
			}
			return
		}
		select {
		case w.frames <- frame{kind, body}:
		case <-w.quit:
			return
		}
	}
}

func (w *proc) send(kind byte, fields ...any) error {
	w.in.SetWriteDeadline(time.Now().Add(sendTimeout)) // unsupported on some systems
	return wire.WriteFrame(w.in, kind, fields...)
}

// errNotSent means that the worker was gone before it got the job.
var errNotSent = errors.New("gpy: worker was not available")

// run executes a job. Afterwards the worker may be used again only if
// healthy is set.
func (w *proc) run(ctx context.Context, m *runMsg, opt *RunOptions, res *Result) (names []string, healthy bool, err error) {
	ctx, cancel := opt.Limits.timeout(ctx)
	defer cancel()
	canceled := func() error { return &LimitError{Kind: vm.LimitCanceled, Cause: ctx.Err()} }
	if ctx.Err() != nil {
		return nil, true, canceled()
	}
	lim := opt.Limits.internal()
	limit := frameLimit(lim)
	if opt.Keep || len(opt.Vars) > 0 {
		limit = min(limit+max(lim.Exchange, int64(len(opt.Vars)))+maxOverhead, 1<<30)
	}
	w.limit.Store(limit)
	funcs := map[string]vm.HostFunc{}
	m.host = m.host[:0]
	if opt.Host != nil {
		for n, f := range opt.Host.funcs {
			m.host = append(m.host, "", f.sig)
			funcs[n] = f.call
		}
		for mod, fs := range opt.Host.modules {
			for n, f := range fs {
				m.host = append(m.host, mod, f.sig)
				funcs[mod+"."+n] = f.call
			}
		}
	}
	known := m.hash == "" || slices.Contains(w.known, m.hash)
	if known {
		c := *m
		c.program = []byte{}
		m = &c
	}
	w.runs++
	if err := w.send(msgRun, m.fields()...); err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) {
			return nil, false, errNotSent
		}
		return nil, true, fmt.Errorf("inputs: %w", err) // nothing was sent
	}
	if !known {
		if w.known = append(w.known, m.hash); len(w.known) > programCache {
			w.known = w.known[1:]
		}
	}

	var (
		output  int
		done    = ctx.Done()
		expired <-chan time.Time
	)
	record := res.recorder(lim.Exchange)
	stop := func() {
		if done != nil {
			done = nil
			w.send(msgCancel)
			expired = time.After(killDelay)
		}
	}
	protocol := func(what string) (names []string, healthy bool, err error) {
		w.kill()
		return nil, false, &WorkerError{Reason: "invalid message: " + what}
	}
	// An independent check in case the worker's own ones fail.
	memory := time.NewTicker(50 * time.Millisecond)
	defer memory.Stop()
	for {
		var f frame
		var ok bool
		select {
		case <-memory.C:
			if residentMemory(w.cmd.Process.Pid) > maxResident(lim.Memory) {
				w.kill()
				return nil, false, &LimitError{Kind: vm.LimitMemory, Limit: lim.Memory}
			}
			continue
		case f, ok = <-w.frames:
		case <-done:
			stop()
			continue
		case <-expired:
			w.kill()
			return nil, false, canceled()
		}
		if !ok {
			w.kill()
			<-w.dead
			if ctx.Err() != nil {
				return nil, false, canceled()
			}
			return nil, false, w.exitError(lim)
		}
		switch f.kind {
		case msgOutput:
			v, err := wire.Fields(f.body, 1, false)
			if err != nil {
				return protocol("output")
			}
			s, ok := v[0].(string)
			if output += len(s); !ok || opt.Stdout == nil || lim.Output > 0 && output > lim.Output {
				return protocol("output")
			}
			opt.Stdout(s)
		case msgCall:
			c, id, err := parseCall(f.body)
			if err != nil || funcs[c.Name] == nil || lim.HostCalls > 0 && len(res.HostCalls) >= lim.HostCalls {
				return protocol("host call")
			}
			c.ID = len(res.HostCalls) + 1
			start := time.Now()
			var v any
			if err = ctx.Err(); err == nil {
				v, err = vm.CallHost(ctx, funcs[c.Name], c)
				c.Duration, c.Err = time.Since(start), err
				record(c)
			}
			if ctx.Err() != nil {
				if done == nil { // the worker waited for us, not we for it
					expired = time.After(killDelay)
				}
				stop()
			}
			typ, msg := "", ""
			if err != nil {
				typ, msg = "error", err.Error()
				var re *vm.RaiseError
				if errors.As(err, &re) {
					typ, msg = re.Type, re.Msg
				}
			}
			// A failed send shows up as the end of the frames.
			var now any
			if opt.Now != nil {
				now = opt.Now()
			}
			if e := w.send(msgAnswer, id, v, typ, msg, now); e != nil && w.alive() {
				w.send(msgAnswer, id, nil, "TypeError", clip(e.Error(), 1024), now)
			}
		case msgDone:
			names, err := parseDone(f.body, res)
			if errors.Is(err, wire.ErrData) {
				return protocol("result")
			}
			if opt.Stdout != nil {
				res.Output = ""
			}
			res.Usage.HostCalls = len(res.HostCalls)
			var le *LimitError
			if errors.As(err, &le) && le.Kind == vm.LimitCanceled {
				// The worker does not know why, or its own clock was faster.
				if le.Cause = ctx.Err(); le.Cause == nil {
					le.Cause = context.DeadlineExceeded
				}
			}
			var ie *InternalError
			return names, !errors.As(err, &ie), err
		default:
			return protocol("type")
		}
	}
}

// frameLimit is the size of the largest message a worker may send.
func frameLimit(l vm.Limits) int64 {
	if l.Exchange <= 0 || l.Output <= 0 {
		return 1 << 30
	}
	return min(l.Exchange+int64(l.Output)+maxOverhead, 1<<30)
}

// exitError explains why the worker has ended.
func (w *proc) exitError(lim vm.Limits) error {
	switch w.cmd.ProcessState.ExitCode() {
	case exitMemory:
		return &LimitError{Kind: vm.LimitMemory, Limit: lim.Memory}
	case exitOverdue:
		return &LimitError{Kind: vm.LimitTime, Limit: int64(lim.ExecTime)}
	case exitDeadline:
		return &LimitError{Kind: vm.LimitCanceled, Cause: context.DeadlineExceeded}
	}
	reason := w.cmd.ProcessState.String()
	if w.bad != "" {
		reason = w.bad
	}
	return &WorkerError{Reason: reason, Stderr: w.stderr.String()}
}

func parseCall(body []byte) (c *vm.HostCall, id int64, err error) {
	c = &vm.HostCall{}
	defer func() {
		if recover() != nil { // a site has the wrong type
			err = wire.ErrData
		}
	}()
	f, err := wire.Fields(body, 5, false)
	if err != nil {
		return c, 0, err
	}
	sites := f[4].([]any)
	for i := 0; i+2 < len(sites) && i < 48; i += 3 {
		c.Sites = append(c.Sites, vm.Site{File: sites[i].(string), Line: int(sites[i+1].(int64)), Col: int(sites[i+2].(int64))})
	}
	id, ok1 := f[0].(int64)
	name, ok2 := f[1].(string)
	args, ok3 := f[2].([]any)
	kw, ok4 := f[3].(map[string]any)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return c, 0, wire.ErrData
	}
	c.Name = name
	if len(args) > 0 {
		c.Args = args
	}
	if len(kw) > 0 {
		c.Kwargs = kw
	}
	return c, id, nil
}

func parseDone(body []byte, res *Result) (names []string, err error) {
	defer func() {
		if recover() != nil { // a field has the wrong type
			err = wire.ErrData
		}
	}()
	f, err := wire.Fields(body, 9, false)
	if err != nil {
		return nil, wire.ErrData
	}
	u := f[2].([]any)
	res.Usage = Usage{Steps: max(0, u[0].(int64)), ExecTime: u[1].(time.Duration), HostTime: u[2].(time.Duration), CPUTime: u[3].(time.Duration),
		PeakMemory: u[4].(int64), LiveMemory: u[5].(int64), Allocated: u[6].(int64), Traces: int(u[7].(int64)), OutputBytes: int(u[8].(int64))}
	for _, n := range f[5].([]any) {
		names = append(names, n.(string))
	}
	res.Warnings = decodeDiagnostics(f[6])
	vars := f[7].([]byte)
	res.Counts = decodeCounts(f[8].([]byte))
	res.Value, res.Output, res.Truncated = f[0], strings.ToValidUTF8(f[3].(string), "\uFFFD"), f[4].(bool)
	if len(vars) > 0 {
		res.Vars = vars
	}
	return names, decodeError(f[1])
}
