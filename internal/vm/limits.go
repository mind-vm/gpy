package vm

import (
	"context"
	"fmt"
	"time"
)

// Limits bounds a run. Zero means unlimited.
type Limits struct {
	Memory    int64         // live bytes, as estimated by the tracer
	Steps     int64         // weighted instructions
	ExecTime  time.Duration // running time without host calls
	Depth     int           // nested Python calls
	Output    int           // bytes written by print
	HostCalls int
	Exchange  int64 // bytes of a value crossing the host boundary
}

// LimitKind names the limit that stopped a run.
type LimitKind string

const (
	LimitMemory    LimitKind = "memory"
	LimitSteps     LimitKind = "steps"
	LimitTime      LimitKind = "time"
	LimitHostCalls LimitKind = "host calls"
	LimitCanceled  LimitKind = "canceled"
)

// LimitError ends a run. Scripts cannot catch it.
type LimitError struct {
	Kind  LimitKind
	Limit int64
	Cause error // for LimitCanceled
	TB    []TraceEntry
}

func (e *LimitError) Error() string {
	switch e.Kind {
	case LimitMemory:
		return fmt.Sprintf("memory limit exceeded (%d bytes)", e.Limit)
	case LimitSteps:
		return fmt.Sprintf("step limit exceeded (%d steps)", e.Limit)
	case LimitTime:
		return fmt.Sprintf("execution time limit exceeded (%s)", time.Duration(e.Limit))
	case LimitHostCalls:
		return fmt.Sprintf("host call limit exceeded (%d calls)", e.Limit)
	}
	return fmt.Sprintf("run canceled: %v", e.Cause)
}
func (e *LimitError) Unwrap() error { return e.Cause }

// Usage reports what a run consumed.
type Usage struct {
	Steps       int64
	ExecTime    time.Duration
	HostTime    time.Duration
	CPUTime     time.Duration // only measured in worker processes
	PeakMemory  int64         // highest estimate of live bytes seen
	LiveMemory  int64         // estimate at the last trace
	Allocated   int64         // total bytes allocated by the script
	Traces      int
	HostCalls   int
	OutputBytes int
}

const slice = 1024 // instructions between two checks

// checkpoint runs when the instruction budget is used up.
func (vm *VM) checkpoint() error {
	vm.steps += vm.grant - vm.budget
	vm.grant, vm.budget = 0, 0
	if vm.alarm.Load() {
		vm.alarm.Store(false)
		vm.nextClock = vm.steps
	}
	if vm.stop.Load() {
		return &LimitError{Kind: LimitCanceled, Cause: vm.ctx.Err()}
	}
	if vm.lim.Steps > 0 && vm.steps > vm.lim.Steps {
		return &LimitError{Kind: LimitSteps, Limit: vm.lim.Steps}
	}
	if vm.used > vm.trigger {
		if err := vm.checkMemory(0); err != nil {
			return err
		}
	}
	if vm.steps >= vm.nextClock {
		vm.nextClock = vm.steps + 16*slice
		if vm.lim.ExecTime > 0 {
			left := vm.lim.ExecTime - (time.Since(vm.started) - vm.hostTime)
			if left <= 0 {
				return &LimitError{Kind: LimitTime, Limit: int64(vm.lim.ExecTime)}
			}
			if vm.timer != nil && vm.rang.CompareAndSwap(true, false) { // it did not know the time in host functions
				vm.timer.Reset(left)
			}
		}
	}
	g := int64(slice)
	if vm.lim.Steps > 0 {
		g = min(g, vm.lim.Steps-vm.steps)
	}
	vm.grant, vm.budget = g, g
	return nil
}

// The clock is read only now and then, as the steps between two readings are
// usually short. After an operation that may have taken long without counting
// as many steps, look asks whether the time is up or the run was canceled.
func (vm *VM) look() {
	if vm.alarm.Load() {
		vm.force()
	}
}

// watch interrupts the VM when ctx ends or the time is up, until the returned
// func is called.
func (vm *VM) watch(ctx context.Context) func() {
	vm.alarm.Store(false)
	vm.rang.Store(false)
	var late *time.Timer
	grace := vm.opt.Grace
	if f := vm.opt.Overdue; f != nil && vm.lim.ExecTime > 0 {
		late = time.AfterFunc(time.Hour, func() {
			switch {
			case vm.waiting.Load():
				late.Reset(grace)
			case vm.alarm.Load():
				f()
			}
		})
		late.Stop()
	}
	if vm.lim.ExecTime > 0 {
		vm.timer = time.AfterFunc(vm.lim.ExecTime, func() {
			vm.rang.Store(true)
			vm.alarm.Store(true)
			if late != nil {
				late.Reset(grace)
			}
		})
	}
	fired := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		vm.stop.Store(true)
		vm.alarm.Store(true)
		close(fired)
	})
	return func() {
		if !stop() {
			<-fired // must not hit a later feed
		}
		if vm.timer != nil {
			vm.timer.Stop()
			vm.timer = nil
		}
		if late != nil {
			late.Stop()
		}
	}
}

// force makes the next instruction run a checkpoint.
func (vm *VM) force() {
	vm.steps += vm.grant - vm.budget
	vm.grant, vm.budget = 0, 0
}

// tick accounts for one unit of work inside a native function.
func (vm *VM) tick() error {
	vm.budget--
	if vm.budget < 0 {
		return vm.checkpoint()
	}
	return nil
}

// work charges n units without checking.
func (vm *VM) work(n int) { vm.budget -= int64(n) }

// workCheck charges n units and checks the limits.
func (vm *VM) workCheck(n int) error {
	vm.budget -= int64(n)
	if vm.budget < 0 {
		return vm.checkpoint()
	}
	return nil
}

func (vm *VM) enter() error {
	vm.nested++
	if vm.nested > maxNative {
		vm.nested--
		return vm.raise(excRecursionError, "maximum recursion depth exceeded")
	}
	return nil
}
func (vm *VM) leave() { vm.nested-- }

const maxNative = 400

// charge accounts for n allocated bytes.
func (vm *VM) charge(n int64) {
	vm.used += n
	vm.total += n
	if n > 4096 {
		vm.look()
	}
	if vm.used > vm.trigger {
		vm.force()
	}
}

// reserve checks whether n more bytes fit before a large allocation.
func (vm *VM) reserve(n int64) error {
	if n < 0 {
		return &LimitError{Kind: LimitMemory, Limit: vm.lim.Memory}
	}
	if vm.used+n > vm.trigger {
		return vm.checkMemory(n)
	}
	return nil
}

// checkMemory measures the live memory and fails if it exceeds the limit
// together with extra bytes about to be allocated.
func (vm *VM) checkMemory(extra int64) error {
	lim := vm.lim.Memory
	if lim > 0 && extra > lim {
		return &LimitError{Kind: LimitMemory, Limit: lim}
	}
	vm.peak = max(vm.peak, min(vm.used, vm.trigger))
	if lim <= 0 {
		vm.trigger = max(vm.used+extra, 64<<20) * 2
		return nil
	}
	live, n := vm.trace()
	vm.work(n / 8)
	vm.live = live
	vm.used = live
	if live+extra > lim {
		vm.peak = max(vm.peak, live)
		return &LimitError{Kind: LimitMemory, Limit: lim}
	}
	vm.trigger = max(lim, live+lim/8)
	return nil
}

// trace estimates the bytes reachable by the script. It also returns the
// number of visited objects.
func (vm *VM) trace() (int64, int) {
	vm.traces++
	vm.epoch++
	if vm.epoch == static {
		vm.epoch = 1
	}
	t := &tracer{epoch: vm.epoch, queue: vm.queue[:0]}
	t.size = vm.shapeMem
	t.values(vm.stack[:min(vm.top, len(vm.stack))])
	for _, f := range vm.frames[:vm.depth] {
		if f.fn != nil {
			t.object(f.fn)
		}
		if f.gen != nil {
			t.object(f.gen)
		}
		if f.ns != nil {
			t.object(f.ns)
		}
		t.value(f.init)
	}
	for _, m := range vm.modules {
		t.object(m)
	}
	for _, p := range vm.pins {
		t.value(p)
	}
	for o := range vm.ids {
		t.size += 64
		t.object(o)
	}
	for _, v := range vm.interned {
		t.value(v)
	}
	n := 0
	for len(t.queue) > 0 {
		o := t.queue[len(t.queue)-1]
		t.queue = t.queue[:len(t.queue)-1]
		t.scan(o)
		n++
	}
	vm.queue = t.queue[:0]
	if cap(vm.queue) > 1<<16 {
		vm.queue = nil
	}
	return t.size, n
}

const classSize = 1100

type tracer struct {
	epoch uint32
	size  int64
	queue []Object
}

func (t *tracer) values(v []Value) {
	for i := range v {
		t.value(v[i])
	}
}

func (t *tracer) value(v Value) {
	switch v.ref.(type) {
	case nil, *intTag, *floatTag, *boolTag, *noneTag:
		return
	}
	t.object(v.ref)
}

func (t *tracer) object(o Object) {
	m, ok := o.(marked)
	if !ok {
		return
	}
	h := m.header()
	if h.mark == t.epoch || h.mark == static {
		return
	}
	h.mark = t.epoch
	switch o := o.(type) {
	case *Str:
		t.size += int64(48 + len(o.s))
		return
	case *BigInt:
		t.size += int64(112 + o.i.BitLen()/8)
		return
	case *Bytes:
		t.size += int64(48 + cap(o.b))
		return
	}
	t.queue = append(t.queue, o)
}

func (t *tracer) table(d *table) {
	t.size += int64(cap(d.ents)*entrySize + 4*len(d.index))
	for i := range d.ents {
		t.value(d.ents[i].k)
		t.value(d.ents[i].v)
	}
}

func (t *tracer) attrs(m map[string]Value) {
	for k, v := range m {
		t.size += int64(64 + len(k))
		t.value(v)
	}
}

// tracedObject is implemented by objects outside this file's switch.
type tracedObject interface{ trace(t *tracer) }

func (t *tracer) scan(o Object) {
	switch o := o.(type) {
	case *Tuple:
		t.size += int64(80 + 24*cap(o.items))
		t.values(o.items)
	case *List:
		t.size += int64(48 + 24*cap(o.items))
		t.values(o.items)
	case *Dict:
		t.size += 120
		t.table(&o.table)
		t.value(o.factory)
	case *Set:
		t.size += 100
		t.table(&o.d)
	case *Instance:
		t.size += int64(72 + 24*cap(o.slots))
		t.values(o.slots)
		t.value(o.data)
		t.object(o.cls)
		if e := o.exc; e != nil {
			t.size += int64(120 + 48*len(e.tb))
			t.value(e.args)
			t.value(e.cause)
			t.value(e.context)
		}
	case *Func:
		t.size += int64(160 + 24*(len(o.defs)+len(o.kwdefs)) + 8*len(o.free))
		t.values(o.defs)
		t.values(o.kwdefs)
		for _, c := range o.free {
			t.object(c)
		}
		t.attrs(o.attrs)
	case *Cell:
		t.size += 40
		t.value(o.v)
	case *Bound:
		t.size += 64
		t.value(o.fn)
		t.value(o.self)
	case *Native:
		t.size += 96
		t.values(o.refs)
	case *Class:
		t.size += classSize
		t.attrs(o.attrs)
		for _, b := range o.bases {
			t.object(b)
		}
		if o.data != nil {
			for _, f := range o.data.fields {
				t.value(f.def)
				t.value(f.factory)
			}
		}
	case *Module:
		t.size += int64(200 + 24*len(o.slots))
		t.values(o.slots)
		t.attrs(o.extra)
	case *Slice:
		t.size += 88
		t.value(o.lo)
		t.value(o.hi)
		t.value(o.step)
	case *Property:
		t.size += 120
		t.value(o.get)
		t.value(o.set)
		t.value(o.del)
	case *StaticMethod:
		t.size += 40
		t.value(o.fn)
	case *ClassMethod:
		t.size += 40
		t.value(o.fn)
	case *Super:
		t.size += 64
		t.value(o.self)
	case tracedObject:
		t.size += 96
		o.trace(t)
	default:
		t.size += 64
	}
}

// Counted returns the bytes counted against the memory limit.
func (vm *VM) Counted() int64 { return vm.used }

// MeasureLive traces the live objects.
func (vm *VM) MeasureLive() int64 { n, _ := vm.trace(); return n }
