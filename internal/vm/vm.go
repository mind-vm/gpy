package vm

import (
	"context"
	"fmt"
	"math/big"
	"math/rand/v2"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mind-vm/gpy/internal/compile"
	"github.com/mind-vm/gpy/internal/syntax"
)

// Program is a linked program. It is immutable and safe for concurrent use.
type Program struct {
	Src  *compile.Program
	main *progModule
	mods map[string]*progModule
}

type progModule struct {
	src   *compile.Module
	code  *fcode
	index map[string]int
	// builtin values for global slots, shared by all runs
	pre []Value
}

func linkModule(m *compile.Module) *progModule {
	pm := &progModule{src: m, code: link(m.Code), index: make(map[string]int, len(m.Globals)), pre: make([]Value, len(m.Globals))}
	for i, g := range m.Globals {
		pm.index[g] = i
		pm.pre[i] = builtins[g]
	}
	return pm
}

// Link prepares a compiled program for execution.
func Link(p *compile.Program) *Program {
	out := &Program{Src: p, main: linkModule(p.Main), mods: map[string]*progModule{}}
	for _, m := range p.Modules {
		out.mods[m.Name] = linkModule(m)
	}
	return out
}

type frame struct {
	code   *fcode
	fn     *Func
	mod    *Module
	gen    *Generator
	ns     *Class // class under construction
	init   Value  // instance under construction
	base   int
	ret    int // stack index receiving the result
	ip     int
	nested bool // return to the Go caller
}

// Options configure a VM.
type Options struct {
	Limits  Limits
	Stdout  func(string)
	Globals map[string]Value // names bound before the main module runs
	Vars    []byte           // variables saved by SaveVars
	Modules map[string]func(vm *VM) (*Module, error)
	Now     func() time.Time
	Seed    *uint64
	Sleep   bool
	// Overdue is called from another goroutine if an operation goes on for
	// Grace after ExecTime.
	Overdue func()
	Grace   time.Duration
}

// VM executes one program. It must not be used concurrently.
type VM struct {
	lost   map[string]string // variables that could not be saved, with the reason
	stack  []Value
	top    int // first free stack slot above all active frames
	frames []*frame
	depth  int
	nested int

	budget, grant, steps int64
	nextClock            int64
	used, trigger, total int64
	live, peak           int64
	shapeMem             int64
	traces               int
	epoch                uint32
	queue                []Object
	pins                 []Value

	lim       Limits
	ctx       context.Context
	stop      atomic.Bool // the context has ended
	alarm     atomic.Bool // look at the clock and at stop, see look
	rang      atomic.Bool // the timer has to be set again
	waiting   atomic.Bool // for a host function or in time.sleep
	timer     *time.Timer
	started   time.Time
	hostTime  time.Duration
	hostCalls int
	outBytes  int
	truncated bool

	prog       *Program
	modules    map[string]*Module
	opt        Options
	rootShape  *shape
	classVer   uint32
	ids        map[Object]int64
	interned   map[string]Value
	rng        *rand.Rand
	reprs      []Object
	noCall     bool // refuse to run script code
	maxDepth   int
	deferred   error // raised by a comparison callback without error result
	firstClock time.Time
	counts     []int64 // of the main module, see compile.OpCount

	decCtx      *decContext // current context of the decimal module
	decLn10     *big.Int    // cached, scaled by 2**decLn10Bits
	decLn10Bits uint
}

const (
	defaultDepth = 500
	stackPer     = 32 // stack slots per permitted call level
	stackMin     = 1 << 14
)

var pool = sync.Pool{New: func() any { return &VM{} }}

// New returns a VM. Buffers of finished VMs are reused, their state is not.
func New(opt Options) *VM {
	old := pool.Get().(*VM)
	vm := &VM{stack: old.stack, frames: old.frames}
	if opt.Limits.Depth <= 0 {
		opt.Limits.Depth = defaultDepth
	}
	if n := max(stackMin, opt.Limits.Depth*stackPer); len(vm.stack) != n {
		vm.stack = make([]Value, n)
	}
	if len(vm.frames) == 0 {
		vm.frames = []*frame{{}}
	}
	vm.lim = opt.Limits
	vm.maxDepth = opt.Limits.Depth
	vm.opt = opt
	vm.trigger = opt.Limits.Memory
	if vm.trigger <= 0 {
		vm.trigger = 64 << 20
	}
	vm.modules = map[string]*Module{}
	vm.rootShape = &shape{}
	vm.classVer = 1
	vm.started = time.Now()
	vm.ctx = context.Background()
	if vm.opt.Now == nil {
		vm.opt.Now = time.Now
	}
	return vm
}

// Close returns the buffers to the pool. Values must not be used afterwards.
func (vm *VM) Close() {
	clear(vm.stack)
	for _, f := range vm.frames {
		*f = frame{}
	}
	pool.Put(&VM{stack: vm.stack, frames: vm.frames})
	vm.stack, vm.frames = nil, nil
}

// PyError carries a Python exception through Go code.
type PyError struct{ exc *Instance }

func (e *PyError) Error() string {
	return excLine(e.exc)
}

// Usage returns the resources consumed so far.
func (vm *VM) Usage() Usage {
	return Usage{
		Steps: vm.steps + vm.grant - vm.budget, ExecTime: time.Since(vm.started) - vm.hostTime, HostTime: vm.hostTime,
		PeakMemory: max(vm.peak, vm.used), LiveMemory: vm.live, Allocated: vm.total, Traces: vm.traces, HostCalls: vm.hostCalls,
		OutputBytes: vm.outBytes,
	}
}

// Counts tells how often each place of the main module was reached, see
// syntax.Places.
func (vm *VM) Counts() []int64 { return vm.counts }

// Truncated reports whether output was dropped because of the output limit.
func (vm *VM) Truncated() bool { return vm.truncated }

// InternalError is a bug in the interpreter, contained to one run.
type InternalError struct {
	Panic any
	Stack []byte
}

func (e *InternalError) Error() string { return fmt.Sprintf("internal interpreter error: %v", e.Panic) }

func (vm *VM) guard(err *error) {
	if r := recover(); r != nil {
		*err = &InternalError{r, debug.Stack()}
	}
}

// Run executes the main module and returns its result.
func (vm *VM) Run(ctx context.Context, p *Program) (v Value, err error) {
	defer vm.guard(&err)
	vm.prog = p
	vm.counts = make([]int64, p.main.src.Places)
	vm.begin(ctx)
	defer vm.watch(ctx)()
	if err := ctx.Err(); err != nil {
		return None, &LimitError{Kind: LimitCanceled, Cause: err}
	}
	m := vm.newModule(p.main, "__main__")
	vm.modules["__main__"] = m
	vars, lost, err := vm.loadVars(vm.opt.Vars)
	if err != nil {
		return None, err
	}
	vm.lost = lost
	set := func(n string, v Value) {
		if i, ok := m.index[n]; ok {
			m.slots[i] = v
			m.builtin[i] = false
		} else {
			vm.setExtra(m, n, v)
		}
	}
	for n, v := range vm.opt.Globals {
		set(n, v)
	}
	for n, v := range vars {
		// Inputs replace variables, but a script may have used the name of
		// a host function for something else.
		if g, ok := vm.opt.Globals[n]; ok {
			if _, native := g.ref.(*Native); !native {
				continue
			}
		}
		set(n, v)
	}
	return vm.runModule(p.main, m)
}

// Feed executes a program compiled against the globals of the previous
// feeds: its global slots start with the existing ones. Variables, functions
// and modules persist. The limits apply to each feed, except for memory.
func (vm *VM) Feed(ctx context.Context, p *Program, globals map[string]Value) (v Value, err error) {
	defer vm.guard(&err)
	// Reset what an error in an earlier feed may have left behind.
	for vm.depth > 0 {
		vm.popFrame()
	}
	clear(vm.stack[:min(vm.top, len(vm.stack))])
	clear(vm.pins)
	vm.top, vm.nested, vm.pins, vm.reprs, vm.deferred = 0, 0, vm.pins[:0], nil, nil
	vm.lim = vm.opt.Limits
	vm.steps, vm.budget, vm.grant, vm.nextClock = 0, 0, 0, 0
	vm.hostTime, vm.hostCalls, vm.outBytes, vm.truncated = 0, 0, 0, false
	vm.total, vm.peak, vm.traces = 0, 0, 0
	vm.stop.Store(false)

	if vm.prog == nil {
		vm.prog = &Program{mods: map[string]*progModule{}}
	}
	for n, m := range p.mods {
		if vm.prog.mods[n] == nil {
			vm.prog.mods[n] = m
		}
	}
	vm.begin(ctx)
	defer vm.watch(ctx)()
	if err := ctx.Err(); err != nil {
		return None, &LimitError{Kind: LimitCanceled, Cause: err}
	}
	m := vm.modules["__main__"]
	if m == nil {
		m = vm.newModule(p.main, "__main__")
		vm.modules["__main__"] = m
	} else {
		old := len(m.slots)
		m.index = p.main.index
		vm.charge(int64(25 * (len(p.main.pre) - old)))
		for i := old; i < len(p.main.pre); i++ {
			m.slots = append(m.slots, p.main.pre[i])
			m.builtin = append(m.builtin, p.main.pre[i].ref != nil)
		}
		for n, i := range m.index {
			if v, ok := m.extra[n]; ok && i >= old {
				m.slots[i], m.builtin[i] = v, false
				delete(m.extra, n)
			}
		}
	}
	for n, v := range globals {
		if i, ok := m.index[n]; ok {
			m.slots[i], m.builtin[i] = v, false
		} else {
			vm.setExtra(m, n, v)
		}
	}
	return vm.runModule(p.main, m)
}

// GlobalNames lists the variables a session has defined.
func (vm *VM) GlobalNames() []string {
	m := vm.modules["__main__"]
	if m == nil {
		return nil
	}
	var out []string
	for _, n := range moduleNames(m) {
		if v, ok := m.get(n); ok && v.ref != nil {
			out = append(out, n)
		}
	}
	return out
}

func (vm *VM) begin(ctx context.Context) {
	vm.ctx = ctx
	vm.started = time.Now()
}

func (vm *VM) newModule(pm *progModule, name string) *Module {
	vm.charge(int64(200 + 25*len(pm.pre)))
	m := &Module{name: name, file: pm.src.File, slots: append([]Value(nil), pm.pre...), index: pm.index, builtin: make([]bool, len(pm.pre)), doc: None}
	for i, v := range pm.pre {
		m.builtin[i] = v.ref != nil
	}
	m.slots[pm.index["__name__"]] = vm.str(name)
	if pm.code.HasDoc {
		m.doc = vm.str(pm.code.Doc)
	}
	m.slots[pm.index["__doc__"]] = m.doc
	return m
}

func (vm *VM) runModule(pm *progModule, m *Module) (Value, error) {
	f, err := vm.pushFrame(pm.code, vm.top)
	if err != nil {
		return None, err
	}
	f.mod = m
	f.ret = f.base
	for _, i := range pm.code.Cells {
		vm.stack[f.base+int(i)] = obj(vm.cell(Value{}))
	}
	f.nested = true
	return vm.run(nil)
}

func (vm *VM) setExtra(m *Module, n string, v Value) {
	if m.extra == nil {
		m.extra = map[string]Value{}
	}
	if _, ok := m.extra[n]; !ok {
		m.names = append(m.names, n)
		vm.charge(int64(64 + len(n)))
	}
	m.extra[n] = v
}

func (m *Module) get(n string) (Value, bool) {
	if i, ok := m.index[n]; ok {
		if v := m.slots[i]; v.ref != nil && !m.builtin[i] {
			return v, true
		}
	}
	v, ok := m.extra[n]
	return v, ok
}

func (vm *VM) importModule(name string) (*Module, error) {
	if m := vm.modules[name]; m != nil {
		return m, nil
	}
	pm := vm.prog.mods[name]
	if pm == nil && pylib[name] != nil {
		pm = pylib[name]()
	}
	if pm != nil {
		m := vm.newModule(pm, name)
		vm.modules[name] = m
		if err := vm.enter(); err != nil {
			return nil, err
		}
		_, err := vm.runModule(pm, m)
		vm.leave()
		if err != nil {
			delete(vm.modules, name)
			return nil, err
		}
		return m, nil
	}
	mk := vm.opt.Modules[name]
	if mk == nil {
		mk = stdlib[name]
	}
	if mk == nil {
		return nil, vm.raise(excModuleNotFound, "No module named '%s'", name)
	}
	m, err := mk(vm)
	if err != nil {
		return nil, err
	}
	vm.modules[name] = m
	return m, nil
}

// HasModule reports whether name is a built-in module.
func HasModule(name string) bool { return stdlib[name] != nil || pylib[name] != nil }

func (vm *VM) doImport(name string, leaf bool) (Value, error) {
	var top, prev *Module
	for i := 0; i <= len(name); i++ {
		if i < len(name) && name[i] != '.' {
			continue
		}
		part := name[:i]
		m, err := vm.importModule(part)
		if err != nil {
			return None, err
		}
		if top == nil {
			top = m
		}
		if prev != nil {
			child := part[len(prev.name)+1:]
			if j, ok := prev.index[child]; ok {
				if !prev.slots[j].bound() {
					prev.slots[j] = obj(m)
				}
			} else if _, ok := prev.extra[child]; !ok {
				vm.setExtra(prev, child, obj(m))
			}
		}
		prev = m
	}
	if leaf {
		return obj(prev), nil
	}
	return obj(top), nil
}

// pushFrame activates a frame whose locals start at base.
func (vm *VM) pushFrame(c *fcode, base int) (*frame, error) {
	if vm.depth >= vm.lim.Depth || base+c.extent >= len(vm.stack) {
		return nil, vm.raise(excRecursionError, "maximum recursion depth exceeded")
	}
	if vm.depth == len(vm.frames) {
		vm.frames = append(vm.frames, &frame{})
	}
	f := vm.frames[vm.depth]
	vm.depth++
	*f = frame{code: c, base: base}
	vm.top = base + c.extent
	return f, nil
}

// popFrame removes the current frame and clears its stack area.
func (vm *VM) popFrame() {
	f := vm.frames[vm.depth-1]
	clear(vm.stack[f.base : f.base+f.code.extent])
	vm.depth--
	f.fn, f.gen, f.ns, f.init, f.mod = nil, nil, nil, Value{}, nil
	if vm.depth > 0 && !f.nested {
		p := vm.frames[vm.depth-1]
		vm.top = p.base + p.code.extent
	} else {
		vm.top = f.ret
	}
}

// callArgs calls fn from native code.
func (vm *VM) callArgs(fn Value, args ...Value) (Value, error) { return vm.call(fn, args, KW{}) }

func (vm *VM) call(fn Value, args []Value, kw KW) (Value, error) {
	if vm.noCall {
		return None, vm.raise(excRuntimeError, "cannot run code here")
	}
	at := vm.top
	need := at + 2 + len(args) + len(kw.vals)
	if need >= len(vm.stack) {
		return None, vm.raise(excRecursionError, "maximum recursion depth exceeded")
	}
	st := vm.stack[at:need]
	st[0], st[1] = fn, Value{}
	copy(st[2:], args)
	copy(st[2+len(args):], kw.vals)
	vm.top = need
	if err := vm.enter(); err != nil {
		clear(st)
		vm.top = at
		return None, err
	}
	pushed, err := vm.invoke(at, need, kw.names)
	var v Value
	if err == nil {
		if pushed {
			vm.frames[vm.depth-1].nested = true
			v, err = vm.run(nil)
		} else {
			v = vm.stack[at]
		}
	}
	vm.leave()
	clear(st)
	vm.top = at
	return v, err
}

// invoke calls the callable at stack index at. Its arguments are
// stack[at+1:sp], where stack[at+1] is self or unbound, and the last
// len(names) ones are keyword arguments. Either a frame is pushed, or the
// result is stored at stack[at].
func (vm *VM) invoke(at, sp int, names []string) (bool, error) {
	st := vm.stack
	for {
		first := at + 1
		if st[first].ref == nil {
			first++
		}
		switch fn := st[at].ref.(type) {
		case *Func:
			return vm.enterFunc(fn, at, first, sp, names)
		case *Native:
			n := len(names)
			if fn.self != nil && (first >= sp-n || !st[first].ref.class().isSub(fn.self)) {
				return false, vm.badSelf(fn, st[first:sp-n])
			}
			if fn.self != nil {
				if o, ok := st[first].ref.(*Instance); ok && o.data.ref != nil {
					st[first] = o.data
				}
			}
			var kw KW
			if n > 0 {
				kw = KW{names, st[sp-n : sp : sp]}
			}
			v, err := fn.fn(vm, st[first:sp-n:sp-n], kw)
			if err != nil {
				return false, err
			}
			vm.look()
			st[at] = v
			return false, nil
		case *Bound:
			if first == at+1 {
				// Both a bound callable and an explicit self: shift the arguments.
				if sp+1 >= len(st) {
					return false, vm.raise(excRecursionError, "maximum recursion depth exceeded")
				}
				return vm.invokeShifted(at, sp, names, fn)
			}
			st[at], st[at+1] = fn.fn, fn.self
			continue
		case *Class:
			called, err := vm.construct(fn, at, first, sp, names)
			vm.look()
			return called, err
		case *StaticMethod:
			st[at] = fn.fn
			continue
		case *Instance:
			f, ok := vm.lookup(fn.cls, "__call__")
			if ok && first == at+2 {
				st[at], st[at+1] = f, obj(fn)
				continue
			} else if ok {
				return vm.invokeShifted(at, sp, names, &Bound{fn: f, self: obj(fn)})
			}
		case caller:
			n := len(names)
			v, err := fn.call(vm, st[first:sp-n:sp-n], KW{names, st[sp-n : sp : sp]})
			if err != nil {
				return false, err
			}
			st[at] = v
			return false, nil
		}
		return false, vm.raise(excTypeError, "'%s' object is not callable", typeName(st[at]))
	}
}

func (vm *VM) badSelf(fn *Native, a []Value) error {
	if len(a) == 0 {
		return vm.raise(excTypeError, "unbound method %s.%s() needs an argument", fn.self.name, fn.name)
	}
	return vm.raise(excTypeError, "descriptor '%s' for '%s' objects doesn't apply to a '%s' object", fn.name, fn.self.name, typeName(a[0]))
}

// caller is implemented by callable native objects.
type caller interface {
	call(vm *VM, a []Value, kw KW) (Value, error)
}

func (vm *VM) invokeShifted(at, sp int, names []string, b *Bound) (bool, error) {
	n := len(names)
	args := append([]Value{b.self}, vm.stack[at+1:sp-n]...)
	v, err := vm.call(b.fn, args, KW{names, append([]Value(nil), vm.stack[sp-n:sp]...)})
	if err != nil {
		return false, err
	}
	vm.stack[at] = v
	return false, nil
}

// enterFunc binds arguments and pushes a frame for a Python function.
func (vm *VM) enterFunc(fn *Func, at, first, sp int, names []string) (bool, error) {
	c := fn.code
	n := sp - first
	if vm.depth >= vm.lim.Depth || first+c.extent+n >= len(vm.stack) {
		return false, vm.raise(excRecursionError, "maximum recursion depth exceeded")
	}
	st := vm.stack
	if len(names) == 0 && c.simple && n <= c.NPos && n >= c.NPos-c.NDefaults {
		for i := n; i < c.NPos; i++ {
			st[first+i] = fn.defs[i-(c.NPos-c.NDefaults)]
		}
		n = c.NPos
	} else if err := vm.bindArgs(fn, first, sp, names); err != nil {
		return false, err
	} else {
		n = c.nparam
	}
	clear(st[first+n : first+c.extent])
	if c.Kind == compile.KindGenerator {
		g := &Generator{fn: fn, saved: append(make([]Value, 0, c.extent), st[first:first+c.NLocals()]...)}
		vm.charge(int64(128 + 24*c.extent))
		for _, i := range c.Cells {
			g.saved[i] = obj(vm.cell(g.saved[i]))
		}
		st[at] = obj(g)
		return false, nil
	}
	if vm.depth == len(vm.frames) {
		vm.frames = append(vm.frames, &frame{})
	}
	f := vm.frames[vm.depth]
	vm.depth++
	f.code, f.fn, f.mod, f.base, f.ret, f.ip, f.nested = c, fn, fn.mod, first, at, 0, false
	vm.top = first + c.extent
	if c.cells {
		for _, i := range c.Cells {
			st[first+int(i)] = obj(vm.cell(st[first+int(i)]))
		}
	}
	return true, nil
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func (vm *VM) bindArgs(fn *Func, first, sp int, names []string) error {
	c := fn.code
	args := vm.stack[first:sp]
	npos := len(args) - len(names)
	var buf [16]Value
	out := buf[:0]
	if c.nparam > len(buf) {
		out = make([]Value, 0, c.nparam)
	}
	out = out[:c.nparam]
	np := min(npos, c.NPos)
	copy(out, args[:np])
	va := c.NPos + c.NKwOnly
	if npos > c.NPos {
		if !c.VarArgs {
			return vm.tooMany(fn, npos)
		}
	}
	if c.VarArgs {
		var rest []Value
		if npos > c.NPos {
			rest = append(rest, args[c.NPos:npos]...)
		}
		out[va] = vm.tuple(rest)
	}
	var kwargs *Dict
	if c.KwArgs {
		kwargs = vm.dict()
		out[c.nparam-1] = obj(kwargs)
	}
next:
	for i, n := range names {
		v := args[npos+i]
		for j := c.NPosOnly; j < va; j++ {
			if c.LocalNames[j] == n {
				if out[j].ref != nil {
					return vm.raise(excTypeError, "%s() got multiple values for argument '%s'", fn.code.Qual, n)
				}
				out[j] = v
				continue next
			}
		}
		if kwargs != nil {
			if err := kwargs.set(vm, vm.str(n), v); err != nil {
				return err
			}
			continue
		}
		for j := 0; j < c.NPosOnly; j++ {
			if c.LocalNames[j] == n {
				return vm.raise(excTypeError, "%s() got some positional-only arguments passed as keyword arguments: '%s'", fn.code.Qual, n)
			}
		}
		return vm.raise(excTypeError, "%s() got an unexpected keyword argument '%s'", fn.code.Qual, n)
	}
	var miss []string
	for j := np; j < c.NPos; j++ {
		if out[j].ref == nil {
			if d := j - (c.NPos - c.NDefaults); d >= 0 {
				out[j] = fn.defs[d]
			} else {
				miss = append(miss, "'"+c.LocalNames[j]+"'")
			}
		}
	}
	if len(miss) > 0 {
		return vm.raise(excTypeError, "%s() missing %d required positional argument%s: %s", fn.code.Qual, len(miss), plural(len(miss)), joinAnd(miss))
	}
	for j := c.NPos; j < va; j++ {
		if out[j].ref == nil {
			if len(fn.kwdefs) > 0 && fn.kwdefs[j-c.NPos].ref != nil {
				out[j] = fn.kwdefs[j-c.NPos]
			} else {
				miss = append(miss, "'"+c.LocalNames[j]+"'")
			}
		}
	}
	if len(miss) > 0 {
		return vm.raise(excTypeError, "%s() missing %d required keyword-only argument%s: %s", fn.code.Qual, len(miss), plural(len(miss)), joinAnd(miss))
	}
	copy(vm.stack[first:], out)
	return nil
}

func joinAnd(s []string) string {
	switch len(s) {
	case 1:
		return s[0]
	case 2:
		return s[0] + " and " + s[1]
	}
	out := ""
	for i, x := range s {
		if i == len(s)-1 {
			out += "and " + x
		} else {
			out += x + ", "
		}
	}
	return out
}

func (vm *VM) tooMany(fn *Func, n int) error {
	c := fn.code
	want := fmt.Sprint(c.NPos)
	pl := plural(c.NPos)
	if c.NDefaults > 0 {
		want = fmt.Sprintf("from %d to %d", c.NPos-c.NDefaults, c.NPos)
		pl = "s"
	}
	was := "were"
	if n == 1 {
		was = "was"
	}
	return vm.raise(excTypeError, "%s() takes %s positional argument%s but %d %s given", c.Qual, want, pl, n, was)
}

// construct creates an instance of cls.
func (vm *VM) construct(cls *Class, at, first, sp int, names []string) (bool, error) {
	st := vm.stack
	n := len(names)
	kw := KW{names, st[sp-n : sp : sp]}
	args := st[first : sp-n : sp-n]
	if !cls.user || cls.enum != nil || cls.new != nil && !cls.exc {
		if cls.new == nil {
			return false, vm.raise(excTypeError, "cannot create '%s' instances", cls.name)
		}
		v, err := cls.new(vm, cls, args, kw)
		if err != nil {
			return false, err
		}
		st[at] = v
		return false, nil
	}
	if len(cls.abstr) > 0 {
		s := "method"
		if len(cls.abstr) > 1 {
			s = "methods"
		}
		return false, vm.raise(excTypeError, "Can't instantiate abstract class %s without an implementation for abstract %s %s", cls.name, s, quoteList(cls.abstr))
	}
	var self Value
	custom := false
	if nw, ok := vm.lookup(cls, "__new__"); ok && nw.ref != Object(objectNew) {
		if s, ok := nw.ref.(*StaticMethod); ok {
			nw = s.fn
		}
		v, err := vm.call(nw, append([]Value{obj(cls)}, args...), KW{names, append([]Value(nil), kw.vals...)})
		if err != nil {
			return false, err
		}
		if !v.ref.class().isSub(cls) {
			st[at] = v
			return false, nil
		}
		self, custom = v, true
	} else {
		self = vm.newInstance(cls)
		if cls.native != nil {
			v, own, err := vm.nativeData(cls, args, kw)
			if err != nil {
				return false, err
			}
			self.ref.(*Instance).data = v
			if init, _ := vm.lookup(cls, "__init__"); own && init.ref == Object(objectInit) {
				st[at] = self
				return false, nil
			}
		}
		if cls.exc {
			self.ref.(*Instance).exc = &excData{args: vm.tuple(append([]Value(nil), args...))}
		}
	}
	init, ok := vm.lookup(cls, "__init__")
	if !ok || init.ref == Object(objectInit) {
		if (len(args) > 0 || n > 0) && !cls.exc && !custom {
			return false, vm.raise(excTypeError, "%s() takes no arguments", cls.name)
		}
		st[at] = self
		return false, nil
	}
	if fn, ok := init.ref.(*Func); ok && first == at+2 && fn.code.Kind == compile.KindFunction {
		st[at+1] = self
		if _, err := vm.enterFunc(fn, at, at+1, sp, names); err != nil {
			return false, err
		}
		vm.frames[vm.depth-1].init = self
		return true, nil
	}
	r, err := vm.call(init, append([]Value{self}, args...), KW{names, append([]Value(nil), kw.vals...)})
	if err != nil {
		return false, err
	}
	if !r.isNone() {
		return false, vm.raise(excTypeError, "__init__() should return None, not '%s'", typeName(r))
	}
	st[at] = self
	return false, nil
}

// nativeData creates the builtin value of an instance. Mutable containers
// start empty and are filled by __init__; for the others own is set and the
// constructor arguments have been used.
func (vm *VM) nativeData(cls *Class, args []Value, kw KW) (v Value, own bool, err error) {
	switch cls.native {
	case clsList, clsDict, clsSet, clsDeque, clsDefaultDict, clsCounter, clsOrderedDict:
		v, err = cls.native.new(vm, cls.native, nil, KW{})
		return v, false, err
	}
	if init, _ := vm.lookup(cls, "__init__"); init.ref != Object(objectInit) && len(kw.names) > 0 {
		kw = KW{} // keyword arguments are meant for __init__
	}
	v, err = cls.native.new(vm, cls.native, args, kw)
	return v, true, err
}

func (vm *VM) newInstance(cls *Class) Value {
	vm.charge(72)
	return obj(&Instance{cls: cls, shape: vm.rootShape})
}

// ---- main loop ----

// run executes the current frame until it returns to native code. A non-nil
// err is raised at the current position first.
func (vm *VM) run(err error) (Value, error) {
	var (
		f    = vm.frames[vm.depth-1]
		st   = vm.stack
		c    = f.code
		ins  = c.Ins
		ip   = f.ip
		base = f.base
		sp   = base + c.NLocals()
		v    Value
		ok   bool
		in   uint32
		a    int
		x    Value
	)
	if f.gen != nil {
		sp = base + f.gen.sp
	}
	if err != nil {
		vm.force() // enter the slow path below, which raises err
	}
	for {
		vm.budget--
		if vm.budget < 0 {
			if err == nil {
				err = vm.checkpoint()
			}
			if err != nil {
				goto fail
			}
		}
		in = ins[ip]
		ip++
		a = int(in >> 8)
		switch compile.Op(in & 255) {
		case compile.OpNop:
		case compile.OpPop:
			sp--
			st[sp] = Value{}
		case compile.OpDup:
			st[sp] = st[sp-1]
			sp++
		case compile.OpDup2:
			st[sp], st[sp+1] = st[sp-2], st[sp-1]
			sp += 2
		case compile.OpSwap:
			st[sp-1], st[sp-2] = st[sp-2], st[sp-1]
		case compile.OpRot3:
			st[sp-1], st[sp-2], st[sp-3] = st[sp-2], st[sp-3], st[sp-1]
		case compile.OpPushNull:
			st[sp] = Value{}
			sp++
		case compile.OpLoadConst:
			st[sp] = c.consts[a]
			sp++
		case compile.OpLoadLocal:
			v = st[base+a]
			if v.ref == nil {
				err = vm.unbound(c.LocalNames[a])
				goto fail
			}
			st[sp] = v
			sp++
		case compile.OpLoadLocal2:
			v = st[base+a>>12]
			x = st[base+a&4095]
			if v.ref == nil {
				err = vm.unbound(c.LocalNames[a>>12])
				goto fail
			}
			if x.ref == nil {
				err = vm.unbound(c.LocalNames[a&4095])
				goto fail
			}
			st[sp], st[sp+1] = v, x
			sp += 2
		case compile.OpStoreLocal:
			sp--
			st[base+a] = st[sp]
		case compile.OpDelLocal:
			if st[base+a].ref == nil {
				err = vm.unbound(c.LocalNames[a])
				goto fail
			}
			st[base+a] = Value{}
		case compile.OpClearLocal:
			st[base+a] = Value{}
		case compile.OpLoadCell:
			v = st[base+a].ref.(*Cell).v
			if v.ref == nil {
				err = vm.unbound(c.LocalNames[a])
				goto fail
			}
			st[sp] = v
			sp++
		case compile.OpStoreCell:
			sp--
			st[base+a].ref.(*Cell).v = st[sp]
		case compile.OpDelCell:
			st[base+a].ref.(*Cell).v = Value{}
		case compile.OpLoadFree:
			v = f.fn.free[a].v
			if v.ref == nil {
				err = vm.raise(excNameError, "cannot access free variable '%s' where it is not associated with a value in enclosing scope", c.FreeNames[a])
				goto fail
			}
			st[sp] = v
			sp++
		case compile.OpStoreFree:
			sp--
			f.fn.free[a].v = st[sp]
		case compile.OpDelFree:
			f.fn.free[a].v = Value{}
		case compile.OpLoadGlobal:
			v = f.mod.slots[a]
			if v.ref == nil {
				if v, err = vm.globalMissing(f.mod, a); err != nil {
					goto fail
				}
			}
			st[sp] = v
			sp++
		case compile.OpStoreGlobal:
			sp--
			f.mod.slots[a] = st[sp]
			f.mod.builtin[a] = false
		case compile.OpDelGlobal:
			if f.mod.slots[a].ref == nil || f.mod.builtin[a] {
				err = vm.nameError(f.mod, a)
				goto fail
			}
			f.mod.slots[a] = Value{}
		case compile.OpLoadName:
			if v, ok = f.ns.attrs[c.Names[a]]; ok {
				st[sp] = v
				sp++
				ip++
			}
		case compile.OpStoreName:
			sp--
			vm.charge(80)
			setAttr(f.ns, c.Names[a], st[sp])
		case compile.OpDelName:
			if _, ok = f.ns.attrs[c.Names[a]]; !ok {
				err = vm.raise(excNameError, "name '%s' is not defined", c.Names[a])
				goto fail
			}
			delAttr(f.ns, c.Names[a])
		case compile.OpAnnot:
			v = c.consts[a]
			f.ns.annots = append(f.ns.annots, [2]string{v.ref.(*Tuple).strs[0], v.ref.(*Tuple).strs[1]})
			vm.charge(32)

		case compile.OpLoadAttr:
			f.ip = ip
			if o, is := st[sp-1].ref.(*Instance); is {
				if i := o.shape.find(c.Names[a]); i >= 0 {
					if v, ok = vm.lookup(o.cls, c.Names[a]); !ok || !isData(v) {
						st[sp-1] = o.slots[i]
						continue
					}
				}
			}
			if v, err = vm.getAttr(st[sp-1], c.Names[a]); err != nil {
				goto fail
			}
			st[sp-1] = v
		case compile.OpStoreAttr:
			f.ip = ip
			sp -= 2
			if err = vm.setAttr(st[sp+1], c.Names[a], st[sp]); err != nil {
				goto fail
			}
			st[sp+1], st[sp] = Value{}, Value{}
		case compile.OpDelAttr:
			sp--
			if err = vm.delAttrOf(st[sp], c.Names[a]); err != nil {
				goto fail
			}
		case compile.OpLoadMethod:
			f.ip = ip
			if v, x, err = vm.loadMethod(st[sp-1], c.Names[a]); err != nil {
				goto fail
			}
			st[sp-1], st[sp] = v, x
			sp++

		case compile.OpBinary, compile.OpInplace:
			sp--
			if v, ok = fastBinary(syntax.Op(a), st[sp-1], st[sp]); !ok {
				f.ip = ip
				if compile.Op(in&255) == compile.OpInplace {
					v, err = vm.inplace(syntax.Op(a), st[sp-1], st[sp])
				} else {
					v, err = vm.binary(syntax.Op(a), st[sp-1], st[sp])
				}
				if err != nil {
					goto fail
				}
			}
			st[sp-1] = v
			st[sp] = Value{}
		case compile.OpBinaryConst:
			if v, ok = fastBinary(syntax.Op(a&255), st[sp-1], c.consts[a>>8]); !ok {
				f.ip = ip
				if v, err = vm.binary(syntax.Op(a&255), st[sp-1], c.consts[a>>8]); err != nil {
					goto fail
				}
			}
			st[sp-1] = v
		case compile.OpUnary:
			if v, err = vm.unary(syntax.Op(a), st[sp-1]); err != nil {
				goto fail
			}
			st[sp-1] = v
		case compile.OpCompare:
			sp--
			if v, ok = fastCompare(syntax.Op(a), st[sp-1], st[sp]); !ok {
				f.ip = ip
				if v, err = vm.compare(syntax.Op(a), st[sp-1], st[sp]); err != nil {
					goto fail
				}
			}
			st[sp-1] = v
			st[sp] = Value{}
		case compile.OpCompareJF:
			sp -= 2
			if v, ok = fastCompare(syntax.Op(a>>19), st[sp], st[sp+1]); !ok {
				f.ip = ip
				if v, err = vm.compare(syntax.Op(a>>19), st[sp], st[sp+1]); err != nil {
					goto fail
				}
				if _, ok = v.ref.(*boolTag); !ok {
					if ok, err = vm.truth(v); err != nil {
						goto fail
					}
					v = Bool(ok)
				}
			}
			if v.n == 0 {
				ip = a & (1<<19 - 1)
			}
		case compile.OpSubscr:
			sp--
			if l, is := st[sp-1].ref.(*List); is {
				if _, is := st[sp].ref.(*intTag); is {
					i := int64(st[sp].n)
					if i < 0 {
						i += int64(len(l.items))
					}
					if uint64(i) < uint64(len(l.items)) {
						st[sp-1] = l.items[i]
						continue
					}
				}
			}
			f.ip = ip
			if v, err = vm.getItem(st[sp-1], st[sp]); err != nil {
				goto fail
			}
			st[sp-1] = v
			st[sp] = Value{}
		case compile.OpStoreSubscr:
			f.ip = ip
			sp -= 3
			if err = vm.setItem(st[sp+1], st[sp+2], st[sp]); err != nil {
				goto fail
			}
			clear(st[sp : sp+3])
		case compile.OpDelSubscr:
			f.ip = ip
			sp -= 2
			if err = vm.delItem(st[sp], st[sp+1]); err != nil {
				goto fail
			}
		case compile.OpBuildSlice:
			sp -= 2
			vm.charge(88)
			st[sp-1] = obj(&Slice{lo: st[sp-1], hi: st[sp], step: st[sp+1]})

		case compile.OpJump:
			ip = a
		case compile.OpJumpIfFalse, compile.OpJumpIfTrue:
			sp--
			if _, ok = st[sp].ref.(*boolTag); ok {
				ok = st[sp].n != 0
			} else {
				f.ip = ip
				if ok, err = vm.truth(st[sp]); err != nil {
					goto fail
				}
			}
			if ok == (compile.Op(in&255) == compile.OpJumpIfTrue) {
				ip = a
			}
		case compile.OpJumpIfFalseOrPop, compile.OpJumpIfTrueOrPop:
			f.ip = ip
			if ok, err = vm.truth(st[sp-1]); err != nil {
				goto fail
			}
			if ok == (compile.Op(in&255) == compile.OpJumpIfTrueOrPop) {
				ip = a
			} else {
				sp--
			}
		case compile.OpGetIter:
			f.ip = ip
			if v, err = vm.iter(st[sp-1]); err != nil {
				goto fail
			}
			st[sp-1] = v
		case compile.OpForIter:
			switch it := st[sp-1].ref.(type) {
			case *rangeIter:
				if it.n > 0 {
					it.n--
					st[sp] = Int(it.i)
					it.i += it.step
					sp++
					continue
				}
				ok = false
			case *listIter:
				if it.i < len(it.l.items) {
					st[sp] = it.l.items[it.i]
					it.i++
					sp++
					continue
				}
				it.i = maxInt
				ok = false
			default:
				f.ip = ip
				if v, ok, err = vm.next(st[sp-1]); err != nil {
					goto fail
				}
			}
			if ok {
				st[sp] = v
				sp++
			} else {
				sp--
				st[sp] = Value{}
				ip = a
			}

		case compile.OpBuildList:
			sp -= a
			items := make([]Value, a)
			copy(items, st[sp:sp+a])
			st[sp] = vm.list(items)
			sp++
		case compile.OpBuildTuple:
			sp -= a
			items := make([]Value, a)
			copy(items, st[sp:sp+a])
			st[sp] = vm.tuple(items)
			sp++
		case compile.OpBuildSet:
			s := vm.set()
			f.ip = ip
			for i := sp - a; i < sp; i++ {
				if err = s.d.set(vm, st[i], None); err != nil {
					goto fail
				}
			}
			sp -= a
			st[sp] = obj(s)
			sp++
		case compile.OpBuildDict:
			d := vm.dict()
			f.ip = ip
			for i := sp - 2*a; i < sp; i += 2 {
				if err = d.set(vm, st[i], st[i+1]); err != nil {
					goto fail
				}
			}
			sp -= 2 * a
			st[sp] = obj(d)
			sp++
		case compile.OpListAppend:
			sp--
			if err = vm.push(st[sp-1-a].ref.(*List), st[sp]); err != nil {
				goto fail
			}
		case compile.OpSetAdd:
			f.ip = ip
			sp--
			if err = st[sp-1-a].ref.(*Set).d.set(vm, st[sp], None); err != nil {
				goto fail
			}
		case compile.OpDictPut:
			f.ip = ip
			sp -= 2
			if err = st[sp-1-a].ref.(*Dict).set(vm, st[sp], st[sp+1]); err != nil {
				goto fail
			}
		case compile.OpListExtend:
			f.ip = ip
			sp--
			if err = vm.extendList(st[sp-1].ref.(*List), st[sp]); err != nil {
				goto fail
			}
		case compile.OpSetUpdate:
			f.ip = ip
			sp--
			if err = vm.setUpdate(st[sp-1].ref.(*Set), st[sp]); err != nil {
				goto fail
			}
		case compile.OpDictUpdate:
			f.ip = ip
			sp--
			if err = vm.dictUpdate(st[sp-1].ref.(*Dict), st[sp], true); err != nil {
				goto fail
			}
		case compile.OpKwMerge:
			f.ip = ip
			sp--
			if err = vm.kwMerge(st[sp-1].ref.(*Dict), st[sp], st[sp-4]); err != nil {
				goto fail
			}
		case compile.OpListToTuple:
			st[sp-1] = vm.tuple(st[sp-1].ref.(*List).items)
		case compile.OpUnpackSeq:
			sp--
			v = st[sp]
			var items []Value
			switch o := v.ref.(type) {
			case *Tuple:
				items = o.items
			case *List:
				items = o.items
			default:
				f.ip = ip
				if items, err = vm.unpackIter(v, a); err != nil {
					goto fail
				}
			}
			if len(items) != a {
				err = vm.unpackError(len(items), a)
				goto fail
			}
			for i := a - 1; i >= 0; i-- {
				st[sp] = items[i]
				sp++
			}
		case compile.OpUnpackEx:
			f.ip = ip
			sp--
			if err = vm.unpackEx(st[sp], a>>8, a&255, st[sp:]); err != nil {
				goto fail
			}
			sp += a>>8 + a&255 + 1

		case compile.OpCall:
			f.ip = ip
			if ok, err = vm.invoke(sp-a-2, sp, nil); err != nil {
				goto fail
			}
			if ok {
				goto entered
			}
			clear(st[sp-a-1 : sp])
			sp -= a + 1
		case compile.OpCallKw:
			f.ip = ip
			sp--
			x = st[sp]
			if ok, err = vm.invoke(sp-a-2, sp, x.ref.(*Tuple).strs); err != nil {
				goto fail
			}
			if ok {
				goto entered
			}
			clear(st[sp-a-1 : sp])
			sp -= a + 1
		case compile.OpCallEx:
			f.ip = ip
			if v, err = vm.callEx(st[sp-3-a:sp], a == 1); err != nil {
				goto fail
			}
			sp -= 2 + a
			st[sp-1] = v
			clear(st[sp : sp+2+a])

		case compile.OpReturn:
			v = st[sp-1]
			if f.gen != nil {
				f.gen.done = true
				f.gen.saved = nil
			}
			if f.ns != nil {
				if v, err = vm.finishClass(f); err != nil {
					goto fail
				}
			} else if f.init.ref != nil {
				if !v.isNone() {
					err = vm.raise(excTypeError, "__init__() should return None, not '%s'", typeName(v))
					goto fail
				}
				v = f.init
			}
			ok = f.nested
			a = f.ret
			vm.popFrame()
			if ok {
				return v, nil
			}
			clear(st[a+1 : base])
			st[a] = v
			sp = a + 1
			f = vm.frames[vm.depth-1]
			c = f.code
			ins, ip, base = c.Ins, f.ip, f.base
		case compile.OpYield:
			v = st[sp-1]
			sp--
			f.gen.suspend(vm, f, ip, sp)
			return v, nil
		case compile.OpYieldFrom:
			f.ip = ip
			if v, ok, err = vm.sendTo(st[sp-2], st[sp-1]); err != nil {
				goto fail
			}
			if ok {
				sp--
				f.gen.from = st[sp-1]
				f.gen.suspend(vm, f, ip-1, sp)
				return v, nil
			}
			f.gen.from = Value{}
			sp--
			st[sp-1] = v

		case compile.OpMakeFunction:
			k := c.kids[a]
			fn := &Func{code: k, mod: f.mod}
			vm.charge(int64(160 + 8*len(k.FreeSrc) + 24*k.NDefaults))
			if k.KwDefaults {
				sp -= k.NKwOnly
				fn.kwdefs = append(fn.kwdefs, st[sp:sp+k.NKwOnly]...)
			}
			if k.NDefaults > 0 {
				sp -= k.NDefaults
				fn.defs = append(fn.defs, st[sp:sp+k.NDefaults]...)
			}
			if len(k.FreeSrc) > 0 {
				fn.free = make([]*Cell, len(k.FreeSrc))
				for i, s := range k.FreeSrc {
					if s >= 0 {
						fn.free[i] = st[base+int(s)].ref.(*Cell)
					} else {
						fn.free[i] = f.fn.free[^s]
					}
				}
			}
			st[sp] = obj(fn)
			sp++
		case compile.OpBuildClass:
			f.ip = ip
			t := c.consts[a].ref.(*Tuple)
			nb := int(t.items[1].n)
			nk := len(t.items) - 2
			at := sp - 1 - nb - nk
			fn := st[sp-1].ref.(*Func)
			var cls *Class
			if cls, err = vm.newClass(t, st[at:at+nb], st[at+nb:sp-1], f.mod.name, fn.code); err != nil {
				goto fail
			}
			var nf *frame
			if nf, err = vm.pushFrame(fn.code, sp); err != nil {
				goto fail
			}
			clear(st[sp : sp+fn.code.extent])
			for _, i := range fn.code.Cells {
				st[sp+int(i)] = obj(vm.cell(Value{}))
			}
			nf.fn, nf.mod, nf.ns, nf.ret = fn, fn.mod, cls, at
			goto entered
		case compile.OpImport:
			f.ip = ip
			if v, err = vm.doImport(c.Names[a>>1], a&1 == 1); err != nil {
				goto fail
			}
			st[sp] = v
			sp++
		case compile.OpImportFrom:
			f.ip = ip
			if v, err = vm.importFrom(st[sp-1].ref.(*Module), c.Names[a]); err != nil {
				goto fail
			}
			st[sp] = v
			sp++
		case compile.OpImportStar:
			sp--
			vm.importStar(f.mod, st[sp].ref.(*Module))

		case compile.OpRaise:
			f.ip = ip
			sp -= a
			err = vm.doRaise(st[sp : sp+a])
			goto fail
		case compile.OpReraise:
			sp--
			err = &PyError{st[sp].ref.(*Instance)}
			goto fail
		case compile.OpMatchExc:
			sp--
			if ok, err = vm.matchExc(st[sp-1].ref.(*Instance), st[sp]); err != nil {
				goto fail
			}
			st[sp-1] = Bool(ok)
		case compile.OpAssertFail:
			sp -= a
			if a == 1 {
				err = vm.raiseArgs(excAssertionError, st[sp])
			} else {
				err = vm.raiseArgs(excAssertionError)
			}
			goto fail
		case compile.OpFormat:
			f.ip = ip
			x = Value{}
			if a>>8 != 0 {
				sp--
				x = st[sp]
			}
			if v, err = vm.formatField(st[sp-1], byte(a), x); err != nil {
				goto fail
			}
			st[sp-1] = v
		case compile.OpBuildString:
			sp -= a
			if v, err = vm.concat(st[sp : sp+a]); err != nil {
				goto fail
			}
			st[sp] = v
			sp++
		case compile.OpWithEnter:
			f.ip = ip
			if v, err = vm.withEnter(st[sp-1]); err != nil {
				goto fail
			}
			st[base+a] = st[sp-1]
			st[sp-1] = v
		case compile.OpWithExit:
			f.ip = ip
			if _, err = vm.withExit(st[base+a], nil); err != nil {
				goto fail
			}
			st[base+a] = Value{}
		case compile.OpWithExc:
			f.ip = ip
			if v, err = vm.withExit(st[base+a], st[sp-1].ref.(*Instance)); err != nil {
				goto fail
			}
			if ok, err = vm.truth(v); err != nil {
				goto fail
			}
			st[sp-1] = Bool(ok)
			st[base+a] = Value{}
		case compile.OpSuper:
			sp--
			vm.charge(64)
			if v, err = vm.makeSuper(st[sp-1], st[sp]); err != nil {
				goto fail
			}
			st[sp-1] = v
		case compile.OpMatchSeq:
			st[sp-1] = Bool(matchSeq(unwrapEnum(st[sp-1]), a>>1, a&1 == 1))
		case compile.OpMatchMap:
			_, ok = unwrapEnum(st[sp-1]).ref.(*Dict)
			st[sp-1] = Bool(ok)
		case compile.OpMatchKey:
			sp--
			f.ip = ip
			if v, ok, err = unwrapEnum(st[sp-1]).ref.(*Dict).get(vm, st[sp]); err != nil {
				goto fail
			}
			st[base+a] = v
			st[sp-1] = Bool(ok)
		case compile.OpMatchRest:
			f.ip = ip
			d := vm.dict()
			sp -= a
			if err = d.copyFrom(vm, &unwrapEnum(st[sp-1]).ref.(*Dict).table); err != nil {
				goto fail
			}
			for i := range a {
				if _, _, err = d.del(vm, st[sp+i]); err != nil {
					goto fail
				}
			}
			st[sp-1] = obj(d)
		case compile.OpMatchClass:
			f.ip = ip
			sp -= 2
			if v, ok, err = vm.matchClass(st[sp-1], st[sp], st[sp+1].ref.(*Tuple)); err != nil {
				goto fail
			}
			st[base+a] = v
			st[sp-1] = Bool(ok)
		case compile.OpCount:
			vm.counts[a]++
		default:
			panic(fmt.Sprintf("unknown opcode %d", in&255))
		}
		continue

	entered:
		f = vm.frames[vm.depth-1]
		c = f.code
		ins, ip, base = c.Ins, 0, f.base
		sp = base + c.NLocals()
		continue

	fail:
		for {
			pe, is := err.(*PyError)
			if !is {
				if le, isL := err.(*LimitError); isL && len(le.TB) < 50 && ip > 0 {
					le.TB = append(le.TB, TraceEntry{c.File, int(c.Lines[ip-1]), c.Name})
				}
			} else {
				at := max(ip-1, 0)
				if tb := pe.exc.exc; len(tb.tb) < 50 {
					tb.tb = append(tb.tb, TraceEntry{c.File, int(c.Lines[at]), c.Name})
				}
				for i := range c.Handled {
					if e := &c.Handled[i]; at >= int(e.Start) && at < int(e.End) {
						if x, ok := st[base+int(e.Slot)].ref.(*Instance); ok {
							setContext(pe.exc, x)
						}
						break
					}
				}
				h := -1
				for i := range c.Exc {
					if e := &c.Exc[i]; at >= int(e.Start) && at < int(e.End) {
						h = i
						break
					}
				}
				if h >= 0 {
					e := &c.Exc[h]
					sp = base + c.NLocals() + int(e.Depth)
					clear(st[sp : base+c.extent])
					st[sp] = obj(pe.exc)
					sp++
					ip = int(e.Target)
					err = nil
					break
				}
			}
			if f.gen != nil {
				f.gen.done = true
				f.gen.saved = nil
			}
			ok = f.nested
			vm.popFrame()
			if ok {
				return None, err
			}
			f = vm.frames[vm.depth-1]
			c = f.code
			ins, ip, base = c.Ins, f.ip, f.base
		}
	}
}
