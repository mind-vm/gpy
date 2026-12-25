package gpy

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"runtime/debug"
	"runtime/metrics"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mind-vm/gpy/internal/vm"
	"github.com/mind-vm/gpy/internal/wire"
)

// Messages between a pool and its workers. The worker reads continuously:
// the end of its input means that the application is gone, and it exits at
// once, even in the middle of a script.
const (
	msgInit   = 'I' // modules (zip)
	msgRun    = 'R' // see runMsg
	msgAnswer = 'A' // call number, value, error type, error text, nil or the time
	msgCancel = 'C'

	msgHello  = 'H' // protocol version, whether system calls are filtered
	msgOutput = 'O' // text
	msgCall   = 'Q' // call number, name, args, kwargs
	msgDone   = 'D' // value, error, usage, output, truncated, names, warnings, variables
)

const (
	workerEnv     = "GPY_WORKER"
	workerVersion = 4
	exitMemory    = 86 // the worker's own memory watchdog
	exitDeadline  = 87 // the run took much longer than allowed
	exitOverdue   = 88 // a single operation did not end after ExecTime
	maxProgram    = 64 << 20
)

var workerReady atomic.Bool

// WorkerMain must be the first call in main of programs that use a Pool with
// worker processes, and in TestMain of their tests. The pool starts the
// running executable again as a worker; in that process WorkerMain runs
// scripts and never returns. Otherwise it returns immediately.
func WorkerMain() {
	workerReady.Store(true)
	if os.Getenv(workerEnv) != "1" {
		return
	}
	in, out := os.Stdin, os.Stdout
	os.Stdout = os.Stderr        // stray prints must not disturb the protocol
	debug.SetMaxStack(256 << 20) // fail fast on endless recursion in the interpreter
	(&worker{out: out, filtered: hardenWorker(), jobs: make(chan workerJob, 1), programs: map[string]*Program{}, sigs: map[string]*hostFunc{}}).serve(in)
	os.Exit(0)
}

type worker struct {
	mu       sync.Mutex // guards out
	out      io.Writer
	filtered bool
	jobs     chan workerJob
	maxHeap  atomic.Int64
	modules  fs.FS
	programs map[string]*Program
	order    []string
	sigs     map[string]*hostFunc // parsed signatures
	session  *Session
	now      time.Time // of the application, unless the script sees the system clock

	// The state shared with the reading goroutine, which must never block:
	// it is the one that notices the end of the application.
	stateMu sync.Mutex
	cancel  context.CancelFunc
	calls   int64
	answer  chan []any // set while a host call waits
}

type workerJob struct {
	ctx  context.Context
	body []byte
}

func (w *worker) send(kind byte, fields ...any) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return wire.WriteFrame(w.out, kind, fields...)
}

func (w *worker) serve(in io.Reader) {
	go w.read(in)
	go w.watchMemory()
	if w.send(msgHello, workerVersion, w.filtered) != nil {
		return
	}
	for j := range w.jobs {
		if err := w.job(j); err != nil {
			fmt.Fprintln(os.Stderr, "gpy worker:", err)
			os.Exit(1)
		}
		if w.session == nil {
			w.cleanup()
		}
	}
}

// cleanup returns the memory of a large run to the operating system.
func (w *worker) cleanup() {
	w.maxHeap.Store(0)
	if heapBytes() > 32<<20 {
		debug.FreeOSMemory()
	}
}

func (w *worker) read(in io.Reader) {
	r := bufio.NewReader(in)
	for {
		kind, body, err := wire.ReadFrame(r, func() int64 { return 1 << 30 })
		if err != nil {
			os.Exit(0) // the application closed the pipe or died
		}
		switch kind {
		case msgInit:
			f, err := wire.Fields(body, 1, true)
			if err == nil {
				if b, _ := f[0].([]byte); len(b) > 0 {
					w.modules, err = zip.NewReader(bytes.NewReader(b), int64(len(b)))
				}
			}
			if err != nil {
				os.Exit(1)
			}
		case msgRun:
			// The context exists before the job is visible, so that a
			// cancel right behind it is not lost.
			ctx, cancel := context.WithCancel(context.Background())
			w.stateMu.Lock()
			w.cancel = cancel
			w.stateMu.Unlock()
			select {
			case w.jobs <- workerJob{ctx, body}:
			default:
				os.Exit(1)
			}
		case msgAnswer:
			f, err := wire.Fields(body, 5, true)
			if err != nil {
				os.Exit(1)
			}
			w.stateMu.Lock()
			// Answers to calls that were canceled meanwhile are dropped.
			if id, _ := f[0].(int64); w.answer != nil && id == w.calls {
				w.answer <- f
				w.answer = nil
			}
			w.stateMu.Unlock()
		case msgCancel:
			w.stateMu.Lock()
			if w.cancel != nil {
				w.cancel()
			}
			w.stateMu.Unlock()
		}
	}
}

var heapSample = []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}, {Name: "/memory/classes/heap/stacks:bytes"}}
var heapMu sync.Mutex

func heapBytes() int64 {
	heapMu.Lock()
	defer heapMu.Unlock()
	metrics.Read(heapSample)
	return int64(heapSample[0].Value.Uint64() + heapSample[1].Value.Uint64())
}

// watchMemory ends the process if the real heap grows far beyond the limit
// of the script. That only happens if the interpreter's own accounting
// fails; the operating system would act much later.
func (w *worker) watchMemory() {
	for {
		time.Sleep(20 * time.Millisecond)
		if m := w.maxHeap.Load(); m > 0 && heapBytes() > m {
			os.Exit(exitMemory)
		}
	}
}

// maxResident is the memory a worker may occupy if a script is limited to
// mem bytes: garbage, the collector's data and the interpreter come on top.
func maxResident(mem int64) int64 { return (3*mem + 256<<20) * raceFactor }

// runMsg is a job. The field order is part of the protocol.
type runMsg struct {
	hash    string
	program []byte
	name    string
	src     string
	check   bool
	count   bool
	session bool
	limits  Limits
	inputs  any
	host    []any // pairs of module name and signature
	stream  bool  // send output at once instead of with the result
	now     any   // nil or the time; every answer to a host call brings a new one
	seed    any   // nil or int64
	sleep   bool
	keep    bool
	vars    []byte
}

func (m *runMsg) fields() []any {
	l := m.limits
	return []any{m.hash, m.program, m.name, m.src, m.check, m.session,
		[]any{l.Memory, l.Steps, l.ExecTime, l.Timeout, l.Depth, l.Output, l.HostCalls, l.Exchange}, m.inputs, m.host, m.now, m.seed, m.sleep, m.stream, m.keep, m.vars, m.count}
}

func parseRun(body []byte) (m *runMsg, err error) {
	defer func() {
		if recover() != nil { // a field has the wrong type
			m, err = nil, wire.ErrData
		}
	}()
	f, err := wire.Fields(body, 16, true)
	if err != nil {
		return nil, err
	}
	l := f[6].([]any)
	m = &runMsg{hash: f[0].(string), program: f[1].([]byte), name: f[2].(string), src: f[3].(string), check: f[4].(bool), session: f[5].(bool),
		limits: Limits{Memory: l[0].(int64), Steps: l[1].(int64), ExecTime: l[2].(time.Duration), Timeout: l[3].(time.Duration),
			Depth: int(l[4].(int64)), Output: int(l[5].(int64)), HostCalls: int(l[6].(int64)), Exchange: l[7].(int64)},
		inputs: f[7], host: f[8].([]any), now: f[9], seed: f[10], sleep: f[11].(bool), stream: f[12].(bool), keep: f[13].(bool), vars: f[14].([]byte), count: f[15].(bool)}
	return m, nil
}

func (w *worker) job(j workerJob) error {
	m, err := parseRun(j.body)
	if err != nil {
		return err
	}
	mem := pick(m.limits.Memory, DefaultLimits.Memory)
	debug.SetMemoryLimit(2*mem + 64<<20)
	w.maxHeap.Store(3*mem + 128<<20)
	limitData(maxResident(mem) + 128<<20)
	if t := pick(m.limits.Timeout, DefaultLimits.Timeout); t > 0 {
		// Last resort in case neither the VM nor the pool can end the run.
		defer time.AfterFunc(t+10*time.Second, func() { os.Exit(exitDeadline) }).Stop()
	}
	var out strings.Builder
	stdout := func(s string) { out.WriteString(s) }
	if m.stream {
		stdout = func(s string) { w.send(msgOutput, s) }
	}
	cpu := cpuTime()
	res, names, err := w.execute(j.ctx, m, stdout)
	res.Usage.CPUTime = cpuTime() - cpu
	w.stateMu.Lock()
	w.cancel()
	w.cancel = nil
	w.stateMu.Unlock()
	if errors.Is(err, errProgram) {
		return err
	}
	u := res.Usage
	usage := []any{u.Steps, u.ExecTime, u.HostTime, u.CPUTime, u.PeakMemory, u.LiveMemory, u.Allocated, u.Traces, u.OutputBytes}
	done := func(v any, err error) error {
		return w.send(msgDone, v, encodeError(err), usage, out.String(), res.Truncated, names, encodeDiagnostics(res.Warnings), res.Vars, encodeCounts(res.Counts))
	}
	if e := done(res.Value, err); e != nil {
		return done(nil, fmt.Errorf("result: %w", e))
	}
	return nil
}

// encodeCounts packs the counts. Unlike the result they are not limited by
// Limits.Exchange, but by the size of the script.
func encodeCounts(counts []int64) []byte {
	out := []byte{}
	for _, n := range counts {
		out = binary.AppendUvarint(out, uint64(n))
	}
	return out
}

func decodeCounts(b []byte) (out []int64) {
	for len(b) > 0 {
		v, n := binary.Uvarint(b)
		if n <= 0 || v > math.MaxInt64 {
			panic(wire.ErrData)
		}
		out, b = append(out, int64(v)), b[n:]
	}
	return out
}

// errProgram means that the pool and the worker disagree about programs.
var errProgram = errors.New("invalid program")

// overdueGrace is how long a single operation may go on after the time was up.
const overdueGrace = 2 * time.Second

func exitOver() { os.Exit(exitOverdue) }

func (w *worker) execute(ctx context.Context, m *runMsg, stdout func(string)) (res *Result, names []string, err error) {
	defer func() {
		if p := recover(); p != nil { // compiler or checker
			res, err = &Result{}, &InternalError{Panic: p, Stack: debug.Stack()}
		}
	}()
	res = &Result{Vars: m.vars}
	host := NewHost()
	for i := 0; i+1 < len(m.host); i += 2 {
		mod, _ := m.host[i].(string)
		sig, _ := m.host[i+1].(string)
		f := w.sigs[sig]
		if f == nil {
			if f, err = parseSignature(sig); err != nil {
				return res, nil, err
			}
			f.call = w.call
			if len(w.sigs) > 1000 {
				clear(w.sigs)
			}
			w.sigs[sig] = f
		}
		if mod == "" {
			host.funcs[f.name] = f
		} else {
			if host.modules[mod] == nil {
				host.modules[mod] = map[string]*hostFunc{}
			}
			host.modules[mod][f.name] = f
		}
	}
	inputs := map[string]any{}
	if o, ok := m.inputs.(*vm.Ordered); ok {
		for i, k := range o.Keys {
			s, _ := k.(string)
			inputs[s] = o.Vals[i]
		}
	}
	var now func() time.Time
	if t, ok := m.now.(time.Time); ok {
		w.now = t
		now = func() time.Time { return w.now }
	}
	var seed *uint64
	if n, ok := m.seed.(int64); ok {
		s := uint64(n)
		seed = &s
	}
	if m.session {
		if w.session == nil {
			w.session = NewSession(SessionOptions{Limits: m.limits, Modules: w.modules, Host: host, Now: now, Seed: seed, Sleep: m.sleep, overdue: exitOver, grace: overdueGrace})
		}
		res, err = w.session.Run(ctx, m.name, m.src, ScriptOptions{Inputs: inputs, Check: m.check, Stdout: stdout})
		names = w.session.Names()
		if len(names) > maxNames {
			names = names[:maxNames]
		}
		for i := range names {
			names[i] = clip(names[i], maxErrName)
		}
		return res, names, err
	}
	p := w.programs[m.hash]
	var warnings []Diagnostic
	switch {
	case p != nil:
	case len(m.program) > 0:
		if p, err = Load(m.program); err != nil {
			return res, nil, fmt.Errorf("%w: %v", errProgram, err)
		}
		w.programs[m.hash] = p
		if w.order = append(w.order, m.hash); len(w.order) > programCache {
			delete(w.programs, w.order[0])
			w.order = w.order[1:]
		}
	case m.hash != "":
		return res, nil, errProgram
	default:
		if m.check {
			var in []string
			for n := range inputs {
				in = append(in, n)
			}
			if warnings, err = checkFirst(m.name, m.src, CheckOptions{Modules: w.modules, Host: host, Inputs: in, Vars: m.vars}); err != nil {
				return res, nil, err
			}
		}
		if p, err = Compile(m.name, m.src, CompileOptions{Modules: w.modules, Host: host, Count: m.count}); err != nil {
			return res, nil, err
		}
	}
	res, err = p.Run(ctx, RunOptions{Limits: m.limits, Inputs: inputs, Host: host, Stdout: stdout, Now: now, Seed: seed, Sleep: m.sleep, Keep: m.keep, Vars: m.vars, overdue: exitOver, grace: overdueGrace})
	res.Warnings = warnings
	return res, nil, err
}

// programCache is the number of compiled programs a worker keeps.
const programCache = 32

// call forwards a host call to the application and waits for the answer.
func (w *worker) call(ctx context.Context, c *vm.HostCall) (any, error) {
	kw := c.Kwargs
	if kw == nil {
		kw = map[string]any{}
	}
	args := c.Args
	if args == nil {
		args = []any{}
	}
	ch := make(chan []any, 1)
	w.stateMu.Lock()
	w.calls++
	id := w.calls
	w.answer = ch
	w.stateMu.Unlock()
	defer func() {
		w.stateMu.Lock()
		w.answer = nil
		w.stateMu.Unlock()
	}()
	if err := w.send(msgCall, id, c.Name, args, kw); err != nil {
		return nil, err
	}
	select {
	case f := <-ch:
		if t, ok := f[4].(time.Time); ok {
			w.now = t
		}
		typ, _ := f[2].(string)
		msg, _ := f[3].(string)
		switch typ {
		case "":
			return f[1], nil
		case "error":
			return nil, errors.New(msg)
		}
		return nil, &vm.RaiseError{Type: typ, Msg: msg}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// ---- errors across the pipe ----

// Errors are clipped so that they always fit into a message.
const (
	maxErrText  = 64 << 10
	maxErrName  = 256
	maxErrTrace = 200
	maxErrDiags = 1000
	maxNames    = 1000
	maxOverhead = 4 << 20 // of a message besides values and output
)

func clip(s string, n int) string {
	if len(s) > n {
		s = s[:n] + "..."
	}
	return strings.ToValidUTF8(s, "\uFFFD")
}

func encodeTrace(tb []TraceEntry) []any {
	if n := len(tb); n > maxErrTrace { // the ends matter most
		tb = append(append([]TraceEntry{}, tb[:maxErrTrace/2]...), tb[n-maxErrTrace/2:]...)
	}
	out := make([]any, len(tb))
	for i, t := range tb {
		out[i] = []any{clip(t.File, maxErrName), t.Line, clip(t.Func, maxErrName)}
	}
	return out
}

func encodeDiagnostics(diags []Diagnostic) []any {
	ds := make([]any, min(len(diags), maxErrDiags))
	for i := range ds {
		d := diags[i]
		ds[i] = []any{clip(d.File, maxErrName), d.Line, d.Col, d.Code, d.Error, clip(d.Message, 1024)}
	}
	return ds
}

// decodeDiagnostics panics if the data is malformed.
func decodeDiagnostics(v any) (out []Diagnostic) {
	for _, x := range v.([]any) {
		d := x.([]any)
		out = append(out, Diagnostic{File: d[0].(string), Line: int(d[1].(int64)), Col: int(d[2].(int64)),
			Code: d[3].(string), Error: d[4].(bool), Message: d[5].(string)})
	}
	return
}

func encodeError(err error) any {
	var (
		se *ScriptError
		le *LimitError
		sy *SyntaxError
		ce *CheckError
		ie *InternalError
	)
	switch {
	case err == nil:
		return nil
	case errors.As(err, &se):
		return []any{"script", clip(se.Type, maxErrName), clip(se.Message, maxErrText), encodeTrace(se.Traceback)}
	case errors.As(err, &le):
		return []any{"limit", string(le.Kind), le.Limit, encodeTrace(le.TB)}
	case errors.As(err, &sy):
		return []any{"syntax", clip(sy.File, maxErrName), int(sy.Pos.Line), int(sy.Pos.Col), clip(sy.Msg, maxErrText)}
	case errors.As(err, &ce):
		return []any{"check", encodeDiagnostics(ce.Diagnostics)}
	case errors.As(err, &ie):
		return []any{"internal", clip(fmt.Sprint(ie.Panic), maxErrText), clip(string(ie.Stack), maxErrText)}
	case errors.Is(err, ErrSessionLost):
		return []any{"lost"}
	case errors.Is(err, ErrVars):
		return []any{"vars"}
	}
	return []any{"other", clip(err.Error(), maxErrText)}
}

// decodeError never trusts the worker: anything malformed is an error, too.
func decodeError(v any) (err error) {
	defer func() {
		if recover() != nil {
			err = wire.ErrData
		}
	}()
	if v == nil {
		return nil
	}
	f := v.([]any)
	trace := func(v any) (out []TraceEntry) {
		for _, x := range v.([]any) {
			t := x.([]any)
			out = append(out, TraceEntry{File: t[0].(string), Line: int(t[1].(int64)), Func: t[2].(string)})
		}
		return
	}
	switch f[0].(string) {
	case "script":
		return &ScriptError{Type: f[1].(string), Message: f[2].(string), Traceback: trace(f[3])}
	case "limit":
		return &LimitError{Kind: vm.LimitKind(f[1].(string)), Limit: f[2].(int64), TB: trace(f[3])}
	case "syntax":
		e := &SyntaxError{File: f[1].(string), Msg: f[4].(string)}
		e.Pos.Line, e.Pos.Col = int32(f[2].(int64)), int32(f[3].(int64))
		return e
	case "check":
		return &CheckError{decodeDiagnostics(f[1])}
	case "internal":
		return &InternalError{Panic: f[1].(string), Stack: []byte(f[2].(string))}
	case "lost":
		return ErrSessionLost
	case "vars":
		return ErrVars
	}
	return errors.New(f[1].(string))
}

// zipModules packs the .py files of a file system for the workers.
func zipModules(fsys fs.FS) ([]byte, error) {
	if fsys == nil {
		return nil, nil
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".py") {
			return nil
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		w, err := z.Create(p)
		if err != nil {
			return err
		}
		if _, err = w.Write(b); err == nil && buf.Len() > maxProgram {
			err = errors.New("gpy: modules are too large")
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
