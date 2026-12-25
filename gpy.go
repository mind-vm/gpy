// Package gpy runs Python scripts written by AI agents inside a sandbox.
//
// A script has no access to files, the network, the environment or the host
// process. The only way out are the host functions registered in a Host.
// Compile checks and compiles a script once; the resulting Program is
// immutable and can be run many times, also concurrently.
package gpy

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/mind-vm/gpy/internal/compile"
	"github.com/mind-vm/gpy/internal/syntax"
	"github.com/mind-vm/gpy/internal/vm"
)

// Limits bounds a run. Zero fields take the value of DefaultLimits; use
// Unlimited to switch a limit off explicitly.
type Limits struct {
	Memory    int64         // live bytes held by the script
	Steps     int64         // weighted instructions, independent of machine load
	ExecTime  time.Duration // running time without host calls
	Timeout   time.Duration // total time including host calls
	Depth     int           // nested calls
	Output    int           // bytes printed; more is dropped, see Result.Truncated
	HostCalls int
	Exchange  int64 // size of the arguments or result crossing the host boundary
}

// Unlimited switches off a numeric limit.
const Unlimited = -1

// DefaultLimits are the limits of a run that sets none.
var DefaultLimits = Limits{
	Memory:    64 << 20,
	Steps:     200_000_000,
	ExecTime:  2 * time.Second,
	Timeout:   time.Minute,
	Depth:     500,
	Output:    256 << 10,
	HostCalls: 1000,
	Exchange:  8 << 20,
}

func pick[T int | int64 | time.Duration](v, def T) T {
	switch {
	case v == 0:
		return def
	case v < 0:
		return 0
	}
	return v
}

func (l Limits) internal() vm.Limits {
	d := DefaultLimits
	return vm.Limits{Memory: pick(l.Memory, d.Memory), Steps: pick(l.Steps, d.Steps), ExecTime: pick(l.ExecTime, d.ExecTime),
		Depth: min(pick(l.Depth, d.Depth), 100_000), Output: pick(l.Output, d.Output), HostCalls: pick(l.HostCalls, d.HostCalls),
		Exchange: pick(l.Exchange, d.Exchange)}
}

type (
	// Usage reports what a run consumed.
	Usage = vm.Usage
	// LimitError is returned when a limit stopped the run or the context
	// was canceled. Scripts cannot catch it.
	LimitError = vm.LimitError
	// InternalError is a bug in gpy that was contained to one run.
	InternalError = vm.InternalError
	// SyntaxError is a syntax error with its position.
	SyntaxError = syntax.Error
	// TraceEntry is one line of a traceback.
	TraceEntry = vm.TraceEntry
	// HostCall records one call of a host function.
	HostCall = vm.HostCall
	Site     = vm.Site
)

// ErrVars is returned if RunOptions.Vars is damaged or was saved by an
// incompatible version of gpy.
var ErrVars = vm.ErrVars

// Var describes a saved variable.
type Var struct {
	Name string
	Type string // such as "int" or "list[{id: str, units: int}] (320)"
}

// DescribeVars lists what is in Result.Vars, by name. It shows names, types
// and sizes but no values, for a model that has to know what it can use.
func DescribeVars(vars []byte) ([]Var, error) {
	names, types, err := vm.VarTypes(vars)
	out := make([]Var, len(names))
	for i := range out {
		out[i] = Var{names[i], types[i]}
	}
	return out, err
}

// ScriptError is an uncaught Python exception.
type ScriptError struct {
	Type      string
	Message   string
	Traceback []TraceEntry // outermost call first
}

func (e *ScriptError) Error() string {
	if e.Message == "" {
		return e.Type
	}
	return e.Type + ": " + e.Message
}

// Format renders the error like the Python interpreter does.
func (e *ScriptError) Format() string {
	var b strings.Builder
	b.WriteString("Traceback (most recent call last):\n")
	for _, t := range e.Traceback {
		fmt.Fprintf(&b, "  File \"%s\", line %d, in %s\n", t.File, t.Line, t.Func)
	}
	b.WriteString(e.Error())
	return b.String()
}

// CompileOptions configure Compile.
type CompileOptions struct {
	// Modules holds the local modules a script may import: "a.py" for
	// "import a", "p/__init__.py" or a plain directory for packages.
	Modules fs.FS
	// Host declares functions and modules provided by the application.
	Host *Host
	// Count makes runs count how often each place in the script is reached,
	// see Result.Counts. Imported modules are not counted.
	Count bool
}

// Program is a compiled script with its local modules.
type Program struct {
	src    *compile.Program
	linked *vm.Program

	once sync.Once // for encoded
	data []byte
	hash string
}

// encoded returns the serialized program and its hash.
func (p *Program) encoded() ([]byte, string) {
	p.once.Do(func() {
		p.data = p.src.Marshal()
		h := sha256.Sum256(p.data)
		p.hash = string(h[:])
	})
	return p.data, p.hash
}

// Compile compiles a script and the local modules it imports.
func Compile(name, src string, opt CompileOptions) (*Program, error) {
	return compileWith(name, src, opt, nil)
}

func compileWith(name, src string, opt CompileOptions, globals []string) (*Program, error) {
	m, err := syntax.Parse(name, src)
	if err != nil {
		return nil, err
	}
	l := &loader{fsys: opt.Modules, host: opt.Host, seen: map[string]bool{}}
	code, err := compile.CompileWith(m, "__main__", false, true, opt.Count, globals)
	if err != nil {
		return nil, err
	}
	l.prog = &compile.Program{Main: code}
	if err := l.imports(m, "__main__", false); err != nil {
		return nil, err
	}
	return &Program{src: l.prog, linked: vm.Link(l.prog)}, nil
}

// Marshal serializes the program for later use with Load.
func (p *Program) Marshal() []byte { return p.src.Marshal() }

// Load reads a program written by Marshal. The checksum only detects damage:
// never load data that users could have changed.
func Load(b []byte) (*Program, error) {
	p, err := compile.Unmarshal(b)
	if err != nil {
		return nil, err
	}
	return &Program{src: p, linked: vm.Link(p)}, nil
}

type loader struct {
	fsys fs.FS
	host *Host
	prog *compile.Program
	seen map[string]bool
}

const maxModules = 1000

func (l *loader) imports(m *syntax.Module, name string, pkg bool) error {
	for _, imp := range syntax.Imports(m, name, pkg) {
		if err := l.load(imp); err != nil {
			return err
		}
	}
	return nil
}

func (l *loader) load(name string) error {
	parts := strings.Split(name, ".")
	for i := range parts {
		mod := strings.Join(parts[:i+1], ".")
		if l.seen[mod] {
			continue
		}
		l.seen[mod] = true
		if l.fsys == nil || vm.HasModule(mod) || l.host != nil && l.host.modules[mod] != nil {
			continue
		}
		base := strings.Join(parts[:i+1], "/")
		file, pkg := base+".py", false
		src, err := fs.ReadFile(l.fsys, file)
		if errors.Is(err, fs.ErrNotExist) {
			file, pkg = base+"/__init__.py", true
			src, err = fs.ReadFile(l.fsys, file)
			if errors.Is(err, fs.ErrNotExist) {
				if st, e := fs.Stat(l.fsys, base); e == nil && st.IsDir() {
					src, err = nil, nil // namespace package
				}
			}
		}
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrInvalid) {
				return nil // raises ModuleNotFoundError when executed
			}
			return fmt.Errorf("module %s: %w", mod, err)
		}
		if len(l.prog.Modules) >= maxModules {
			return errors.New("too many modules")
		}
		m, err := syntax.Parse(file, string(src))
		if err != nil {
			return err
		}
		code, err := compile.Compile(m, mod, pkg, false)
		if err != nil {
			return err
		}
		l.prog.Modules = append(l.prog.Modules, code)
		if err := l.imports(m, mod, pkg); err != nil {
			return err
		}
	}
	return nil
}

// RunOptions configure a run.
type RunOptions struct {
	Limits Limits
	// Inputs are bound as global variables before the script starts.
	Inputs map[string]any
	// Keep saves the global variables for the next script, see Result.Vars.
	Keep bool
	// Vars are the variables of an earlier script. Inputs replace variables
	// of the same name.
	Vars []byte
	// Host provides the functions the script may call.
	Host *Host
	// Stdout receives printed text immediately. If nil, it is collected in
	// Result.Output.
	Stdout func(string)
	// Now is the clock seen by the script. Default: the system clock.
	Now func() time.Time
	// Seed makes the random module reproducible.
	Seed *uint64
	// Observe receives a function reporting the memory use of the running
	// script. It may only be called from host functions.
	Observe func(func() MemoryUse)
	// Sleep makes time.sleep wait. Otherwise it returns immediately.
	Sleep bool

	overdue func() // see vm.Options
	grace   time.Duration
}

// MemoryUse is the memory use of a running script.
type MemoryUse struct {
	// Counted is the live memory at the last measurement plus everything
	// allocated since. It is what the memory limit is compared with first.
	Counted int64
	measure func() int64
}

// Live measures the memory the script currently holds.
func (m MemoryUse) Live() int64 { return m.measure() }

// Result describes a finished run. It is also returned for failed runs, so
// that the caller can see what the script already did.
type Result struct {
	// Value is the value of the last expression statement as plain Go data.
	Value     any
	Output    string
	Truncated bool // output exceeded Limits.Output
	Usage     Usage
	// HostCalls are the calls of host functions. Their arguments are kept up
	// to a total of Limits.Exchange, see HostCall.ArgsLeft.
	HostCalls []HostCall
	// Vars holds the variables after the run if RunOptions.Keep is set, in a
	// binary form to be passed to the next run. It can be stored and used by
	// any process with the same version of gpy.
	//
	// Values of the builtin types, dates, decimals and imports are kept with
	// their exact type. Functions, classes and their instances, generators
	// and variables larger than Limits.Exchange are left out; the check tells
	// a later script why such a name is missing. After an uncaught exception
	// the variables are kept as they were at that point. If the run ended in
	// another way, or did not start, Vars is what was passed in.
	Vars []byte
	// Counts tells how often the script reached each of its places, if this
	// was requested. Package flow shows them in a diagram.
	Counts []int64
	// Warnings of the check, if one was requested. The script ran anyway.
	Warnings []Diagnostic
}

// recorder returns a function that notes host calls. A script may pass
// Limits.Exchange with every call, so not all arguments can be kept.
func (r *Result) recorder(limit int64) func(*HostCall) {
	left := limit
	return func(c *HostCall) {
		n := *c
		if limit > 0 {
			if left = roomFor(n.Kwargs, roomFor(n.Args, left)); left < 0 {
				n.Args, n.Kwargs, n.ArgsLeft = nil, nil, true
			}
		}
		r.HostCalls = append(r.HostCalls, n)
	}
}

// roomFor subtracts the memory of a value from left and stops below zero.
func roomFor(v any, left int64) int64 {
	left -= 16
	switch v := v.(type) {
	case string:
		left -= int64(len(v))
	case []byte:
		left -= int64(len(v))
	case *big.Int:
		left -= int64(v.BitLen() / 8)
	case time.Time:
		left -= 24
	case []any:
		for i := 0; i < len(v) && left >= 0; i++ {
			left = roomFor(v[i], left)
		}
	case map[string]any:
		for k, x := range v {
			if left -= int64(len(k)) + 32; left < 0 {
				break
			}
			left = roomFor(x, left)
		}
	}
	return left
}

// Run executes the program in a new sandbox. The error is a *ScriptError,
// *LimitError or *InternalError.
func (p *Program) Run(ctx context.Context, opt RunOptions) (*Result, error) {
	ctx, cancel := opt.Limits.timeout(ctx)
	defer cancel()
	res := &Result{Vars: opt.Vars}
	var out strings.Builder
	o := vm.Options{Limits: opt.Limits.internal(), Stdout: opt.Stdout, Now: opt.Now, Seed: opt.Seed, Sleep: opt.Sleep, Vars: opt.Vars, Overdue: opt.overdue, Grace: opt.grace}
	if o.Stdout == nil {
		o.Stdout = func(s string) { out.WriteString(s) }
	}
	record := res.recorder(opt.Limits.internal().Exchange)
	o.Globals = map[string]vm.Value{}
	if opt.Host != nil {
		opt.Host.bind(&o, record)
	}
	m := vm.New(o)
	defer m.Close()
	if opt.Observe != nil {
		opt.Observe(func() MemoryUse { return MemoryUse{Counted: m.Counted(), measure: m.MeasureLive} })
	}
	v, err := func() (any, error) {
		for n, x := range opt.Inputs {
			v, err := m.FromGo(x)
			if err != nil {
				return nil, fmt.Errorf("input %q: %w", n, err)
			}
			o.Globals[n] = v
		}
		v, err := m.Run(ctx, p.linked)
		if err != nil {
			return nil, err
		}
		return m.ResultToGo(v)
	}()
	res.Value = v
	res.Output = out.String()
	res.Truncated = m.Truncated()
	var pe *vm.PyError
	if opt.Keep && (err == nil || errors.As(err, &pe)) {
		if vars, e := m.SaveVars(); e == nil {
			res.Vars = vars
		} else {
			err = e
		}
	}
	if n := m.Counts(); len(n) > 0 {
		res.Counts = n
	}
	res.Usage = m.Usage()
	return res, scriptError(m, err)
}

// scriptError turns an uncaught Python exception into a *ScriptError.
func scriptError(m *vm.VM, err error) error {
	var pe *vm.PyError
	if !errors.As(err, &pe) {
		return err
	}
	t, msg, tb := m.Describe(pe)
	if t == "SystemExit" && (msg == "" || msg == "0" || msg == "None") {
		return nil
	}
	return &ScriptError{Type: t, Message: msg, Traceback: tb}
}

// timeout applies the total time limit to a context.
func (l Limits) timeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if t := pick(l.Timeout, DefaultLimits.Timeout); t > 0 {
		return context.WithTimeout(ctx, t)
	}
	return context.WithCancel(ctx)
}
