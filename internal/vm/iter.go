package vm

import (
	"errors"
	"unicode/utf8"
)

var errBreak = errors.New("break")

// iterator is implemented by all native iterators.
type iterator interface {
	Object
	next(vm *VM) (Value, bool, error)
}

type rangeIter struct {
	hdr
	i, step, n int64
}
type listIter struct {
	hdr
	l *List
	i int
}
type tupleIter struct {
	hdr
	items []Value
	i     int
	src   Object
}
type strIter struct {
	hdr
	s   string
	i   int
	src *Str
}
type viewKind uint8

const (
	viewKeys viewKind = iota
	viewValues
	viewItems
)

type dictIter struct {
	hdr
	t    *table
	src  Object
	i    int
	live int
	kind viewKind
	set  bool
}
type dictView struct {
	hdr
	d    *Dict
	kind viewKind
}

// funcIter adapts a Go closure. refs lists the values it holds.
type funcIter struct {
	hdr
	name *Class
	fn   func(vm *VM) (Value, bool, error)
	refs []Value
	done bool
}

func (*rangeIter) class() *Class { return clsRangeIter }
func (*listIter) class() *Class  { return clsListIter }
func (*tupleIter) class() *Class { return clsTupleIter }
func (*strIter) class() *Class   { return clsStrIter }
func (d *dictIter) class() *Class {
	if d.set {
		return clsSetIter
	}
	return [...]*Class{clsDictKeyIter, clsDictValueIter, clsDictItemIter}[d.kind]
}
func (d *dictView) class() *Class {
	return [...]*Class{clsDictKeys, clsDictValues, clsDictItems}[d.kind]
}
func (d *dictView) length() int   { return d.d.live }
func (f *funcIter) class() *Class { return f.name }

func (i *listIter) trace(t *tracer) {
	if i.i != maxInt {
		t.object(i.l)
	}
}
func (i *tupleIter) trace(t *tracer) { t.values(i.items); t.object(i.src) }
func (i *strIter) trace(t *tracer)   { t.object(i.src) }
func (i *dictIter) trace(t *tracer)  { t.object(i.src) }
func (d *dictView) trace(t *tracer)  { t.object(d.d) }
func (f *funcIter) trace(t *tracer)  { t.size += int64(128 + 24*len(f.refs)); t.values(f.refs) }

func (it *rangeIter) next(*VM) (Value, bool, error) {
	if it.n <= 0 {
		return Value{}, false, nil
	}
	v := Int(it.i)
	it.n--
	it.i += it.step
	return v, true, nil
}
func (it *listIter) next(*VM) (Value, bool, error) {
	if it.i < len(it.l.items) {
		it.i++
		return it.l.items[it.i-1], true, nil
	}
	it.i = maxInt
	return Value{}, false, nil
}
func (it *tupleIter) next(*VM) (Value, bool, error) {
	if it.i < len(it.items) {
		it.i++
		return it.items[it.i-1], true, nil
	}
	return Value{}, false, nil
}
func (it *strIter) next(vm *VM) (Value, bool, error) {
	if it.i >= len(it.s) {
		return Value{}, false, nil
	}
	if c := it.s[it.i]; c < 128 {
		it.i++
		return obj(asciiStr[c]), true, nil
	}
	_, n := utf8.DecodeRuneInString(it.s[it.i:])
	it.i += n
	return vm.sub(it.s[it.i-n : it.i]), true, nil
}
func (it *dictIter) next(vm *VM) (Value, bool, error) {
	if it.live < 0 {
		return Value{}, false, nil
	}
	if it.live != it.t.live {
		what := "dictionary"
		if it.set {
			what = "Set"
		}
		it.live = -1
		return Value{}, false, vm.raise(excRuntimeError, "%s changed size during iteration", what)
	}
	for it.i < len(it.t.ents) {
		e := &it.t.ents[it.i]
		it.i++
		if e.k.ref == nil {
			vm.budget--
			continue
		}
		switch it.kind {
		case viewKeys:
			return e.k, true, nil
		case viewValues:
			return e.v, true, nil
		}
		return vm.tupleOf(e.k, e.v), true, nil
	}
	it.live = -1
	return Value{}, false, nil
}
func (f *funcIter) next(vm *VM) (Value, bool, error) {
	if f.done {
		return Value{}, false, nil
	}
	if err := vm.enter(); err != nil { // iterators can be nested deeply
		return Value{}, false, err
	}
	v, ok, err := f.fn(vm)
	vm.leave()
	if !ok || err != nil {
		f.done = true
		f.refs = nil
		f.fn = nil
	}
	return v, ok, err
}

func (vm *VM) funcIter(cls *Class, refs []Value, fn func(vm *VM) (Value, bool, error)) Value {
	vm.charge(int64(224 + 24*len(refs)))
	return obj(&funcIter{name: cls, fn: fn, refs: refs})
}

func (vm *VM) iterable(v Value) bool {
	switch o := v.ref.(type) {
	case *Str, *List, *Tuple, *Dict, *Set, *Range, *Bytes, *dictView, *Deque, iterator, iterMaker:
		return true
	case *Instance:
		if _, ok := vm.lookup(o.cls, "__iter__"); ok {
			return true
		}
		_, ok := vm.lookup(o.cls, "__getitem__")
		return ok || o.cls.mixin == clsStr
	case *Class:
		return o.enum != nil
	}
	return false
}

// iterMaker is implemented by native iterables outside this file.
type iterMaker interface{ iterate(vm *VM) Value }

func (vm *VM) iter(v Value) (Value, error) {
	switch o := v.ref.(type) {
	case *List:
		vm.charge(32)
		return obj(&listIter{l: o}), nil
	case *Range:
		vm.charge(40)
		return obj(&rangeIter{i: o.start, step: o.step, n: o.n}), nil
	case *Tuple:
		vm.charge(72)
		return obj(&tupleIter{items: o.items, src: o}), nil
	case *Str:
		vm.charge(56)
		return obj(&strIter{s: o.s, src: o}), nil
	case *Dict:
		vm.charge(72)
		return obj(&dictIter{t: &o.table, src: o, live: o.live}), nil
	case *Set:
		vm.charge(72)
		return obj(&dictIter{t: &o.d, src: o, live: o.d.live, set: true}), nil
	case *dictView:
		vm.charge(72)
		return obj(&dictIter{t: &o.d.table, src: o.d, live: o.d.live, kind: o.kind}), nil
	case *Bytes:
		i := 0
		return vm.funcIter(clsIterator, []Value{v}, func(vm *VM) (Value, bool, error) {
			if i >= len(o.b) {
				return Value{}, false, nil
			}
			i++
			return Int(int64(o.b[i-1])), true, nil
		}), nil
	case iterator:
		return v, nil
	case iterMaker:
		return o.iterate(vm), nil
	case *Instance:
		if f, ok := vm.lookup(o.cls, "__iter__"); ok {
			if f.isNone() {
				break
			}
			it, err := vm.callArgs(f, v)
			if err != nil {
				return None, err
			}
			if !vm.isIterator(it) {
				return None, vm.raise(excTypeError, "iter() returned non-iterator of type '%s'", typeName(it))
			}
			return it, nil
		}
		if f, ok := vm.lookup(o.cls, "__getitem__"); ok {
			i := int64(0)
			return vm.funcIter(clsIterator, []Value{v, f}, func(vm *VM) (Value, bool, error) {
				x, err := vm.callArgs(f, v, Int(i))
				i++
				if vm.isExc(err, excIndexError) || vm.isExc(err, excStopIteration) {
					return Value{}, false, nil
				}
				return x, err == nil, err
			}), nil
		}
		if o.cls.mixin == clsStr {
			return vm.iter(unwrapEnum(v))
		}
	case *Class:
		if o.enum != nil {
			return vm.iter(vm.tuple(append([]Value(nil), o.enum.members...)))
		}
	}
	return None, vm.raise(excTypeError, "'%s' object is not iterable", typeName(v))
}

func (vm *VM) isIterator(v Value) bool {
	if _, ok := v.ref.(iterator); ok {
		return true
	}
	if o, ok := v.ref.(*Instance); ok {
		_, ok := vm.lookup(o.cls, "__next__")
		return ok
	}
	return false
}

func (vm *VM) isExc(err error, cls *Class) bool {
	pe, ok := err.(*PyError)
	return ok && pe.exc.cls.isSub(cls)
}

// next advances an iterator.
func (vm *VM) next(it Value) (Value, bool, error) {
	switch o := it.ref.(type) {
	case iterator:
		return o.next(vm)
	case *Instance:
		if f, ok := vm.lookup(o.cls, "__next__"); ok {
			v, err := vm.callArgs(f, it)
			if err != nil {
				if vm.isExc(err, excStopIteration) {
					return Value{}, false, nil
				}
				return Value{}, false, err
			}
			return v, true, nil
		}
	}
	return Value{}, false, vm.raise(excTypeError, "'%s' object is not an iterator", typeName(it))
}

// each calls f for every item. f may return errBreak to stop early.
func (vm *VM) each(v Value, f func(Value) error) error {
	switch o := v.ref.(type) {
	case *List:
		for i := 0; i < len(o.items); i++ {
			if err := vm.tick(); err != nil {
				return err
			}
			if err := f(o.items[i]); err != nil {
				return noBreak(err)
			}
		}
		return nil
	case *Tuple:
		for _, x := range o.items {
			if err := vm.tick(); err != nil {
				return err
			}
			if err := f(x); err != nil {
				return noBreak(err)
			}
		}
		return nil
	}
	it, err := vm.iter(v)
	if err != nil {
		return err
	}
	vm.pins = append(vm.pins, it)
	defer func(n int) { vm.pins[n] = Value{}; vm.pins = vm.pins[:n] }(len(vm.pins) - 1)
	for {
		if err := vm.tick(); err != nil {
			return err
		}
		x, ok, err := vm.next(it)
		if err != nil || !ok {
			return err
		}
		if err := f(x); err != nil {
			return noBreak(err)
		}
	}
}

func noBreak(err error) error {
	if err == errBreak {
		return nil
	}
	return err
}

// pin keeps v visible to the memory tracer until the returned func runs.
func (vm *VM) pin(v Value) func() {
	n := len(vm.pins)
	vm.pins = append(vm.pins, v)
	return func() { clear(vm.pins[n:]); vm.pins = vm.pins[:n] }
}

func (vm *VM) extendList(l *List, v Value) error {
	switch o := v.ref.(type) {
	case *List:
		return vm.pushAll(l, o.items)
	case *Tuple:
		return vm.pushAll(l, o.items)
	}
	return vm.each(v, func(x Value) error { return vm.push(l, x) })
}

func (vm *VM) pushAll(l *List, v []Value) error {
	if n := len(l.items) + len(v); n > cap(l.items) {
		n = max(n, cap(l.items)*3/2)
		if err := vm.reserve(int64(24 * n)); err != nil {
			return err
		}
		vm.charge(int64(24 * (n - cap(l.items))))
		l.items = append(make([]Value, 0, n), l.items...)
	}
	vm.work(len(v) / 16)
	l.items = append(l.items, v...)
	return nil
}

// collect gathers an iterable into a new list visible to the tracer.
func (vm *VM) collect(v Value) (*List, error) {
	l := vm.list(nil).ref.(*List)
	defer vm.pin(obj(l))()
	return l, vm.extendList(l, v)
}

// items returns the elements of an iterable. The slice must not be changed.
func (vm *VM) items(v Value) ([]Value, error) {
	switch o := v.ref.(type) {
	case *List:
		return o.items, nil
	case *Tuple:
		return o.items, nil
	}
	l, err := vm.collect(v)
	return l.items, err
}

func (vm *VM) unpackIter(v Value, n int) ([]Value, error) {
	if !vm.iterable(v) && !vm.isIterator(v) {
		return nil, vm.raise(excTypeError, "cannot unpack non-iterable %s object", typeName(v))
	}
	var out []Value
	err := vm.each(v, func(x Value) error {
		out = append(out, x)
		if len(out) > n {
			return errBreak
		}
		return nil
	})
	if err == nil && len(out) > n {
		if m, ok := v.ref.(interface{ length() int }); ok {
			return nil, vm.unpackError(m.length(), n)
		}
		return nil, vm.raise(excValueError, "too many values to unpack (expected %d)", n)
	}
	return out, err
}

func (vm *VM) unpackError(got, want int) error {
	if got > want {
		return vm.raise(excValueError, "too many values to unpack (expected %d, got %d)", want, got)
	}
	return vm.raise(excValueError, "not enough values to unpack (expected %d, got %d)", want, got)
}

func (vm *VM) unpackEx(v Value, before, after int, out []Value) error {
	if !vm.iterable(v) {
		return vm.raise(excTypeError, "cannot unpack non-iterable %s object", typeName(v))
	}
	items, err := vm.items(v)
	if err != nil {
		return err
	}
	n := len(items)
	if n < before+after {
		return vm.raise(excValueError, "not enough values to unpack (expected at least %d, got %d)", before+after, n)
	}
	// The first target must end up on top of the stack.
	k := 0
	for i := n - 1; i >= n-after; i-- {
		out[k] = items[i]
		k++
	}
	mid := append([]Value(nil), items[before:n-after]...)
	if err := vm.reserve(int64(24 * len(mid))); err != nil {
		return err
	}
	out[k] = vm.list(mid)
	k++
	for i := before - 1; i >= 0; i-- {
		out[k] = items[i]
		k++
	}
	return nil
}

func (vm *VM) length(v Value) (int, error) {
	switch o := v.ref.(type) {
	case *Str:
		if o.n < 0 {
			vm.work(len(o.s) / 256)
		}
		return o.length(), nil
	case *List:
		return len(o.items), nil
	case *Tuple:
		return len(o.items), nil
	case *Dict:
		return o.live, nil
	case *Set:
		return o.d.live, nil
	case *Range:
		return int(o.n), nil
	case *Bytes:
		return len(o.b), nil
	case *Class:
		if o.enum != nil {
			return len(o.enum.members), nil
		}
	case interface{ length() int }:
		return o.length(), nil
	case *Instance:
		if f, ok := vm.lookup(o.cls, "__len__"); ok {
			r, err := vm.callArgs(f, v)
			if err != nil {
				return 0, err
			}
			n, ok := r.asInt()
			if !ok {
				return 0, vm.raise(excTypeError, "'%s' object cannot be interpreted as an integer", typeName(r))
			}
			if n < 0 {
				return 0, vm.raise(excValueError, "__len__() should return >= 0")
			}
			return int(n), nil
		}
		if o.cls.mixin == clsStr {
			return vm.length(unwrapEnum(v))
		}
	}
	return 0, vm.raise(excTypeError, "object of type '%s' has no len()", typeName(v))
}

// ---- generators ----

type Generator struct {
	hdr
	fn      *Func
	saved   []Value
	sp      int // stack height relative to base
	ip      int
	started bool
	running bool
	done    bool
	yielded bool
	from    Value
}

func (*Generator) class() *Class { return clsGenerator }
func (g *Generator) trace(t *tracer) {
	t.size += int64(24 * cap(g.saved))
	t.values(g.saved)
	t.object(g.fn)
}

func (g *Generator) suspend(vm *VM, f *frame, ip, sp int) {
	g.sp = sp - f.base
	g.saved = append(g.saved[:0], vm.stack[f.base:sp]...)
	g.ip = ip
	g.yielded = true
	vm.popFrame()
}

// resume continues the generator with a sent value or an exception.
func (g *Generator) resume(vm *VM, sent Value, exc error) (Value, bool, error) {
	if g.running {
		return Value{}, false, vm.raise(excValueError, "generator already executing")
	}
	if g.done {
		if exc != nil {
			return Value{}, false, exc
		}
		return None, false, nil
	}
	if !g.started && exc != nil {
		g.done, g.saved = true, nil
		return Value{}, false, exc
	}
	if err := vm.enter(); err != nil {
		return Value{}, false, err
	}
	defer vm.leave()
	at := vm.top
	f, err := vm.pushFrame(g.fn.code, at)
	if err != nil {
		return Value{}, false, err
	}
	f.fn, f.mod, f.gen, f.nested, f.ret = g.fn, g.fn.mod, g, true, at
	n := copy(vm.stack[at:], g.saved)
	clear(vm.stack[at+n : at+g.fn.code.extent])
	if g.started {
		if exc == nil {
			vm.stack[at+g.sp] = sent
			g.sp++
		}
	} else {
		g.sp = g.fn.code.NLocals()
		g.started = true
	}
	f.ip = g.ip
	g.running, g.yielded = true, false
	v, err := vm.run(exc)
	g.running = false
	if err != nil {
		g.done = true
		if vm.isExc(err, excStopIteration) {
			e := vm.raise(excRuntimeError, "generator raised StopIteration").(*PyError)
			e.exc.exc.cause = obj(err.(*PyError).exc)
			return Value{}, false, e
		}
		return Value{}, false, err
	}
	return v, g.yielded, nil
}

func (g *Generator) next(vm *VM) (Value, bool, error) { return g.resume(vm, None, nil) }

// sendTo advances the iterator of a "yield from". ok is false when it is
// exhausted; the value is then its result.
func (vm *VM) sendTo(it, sent Value) (Value, bool, error) {
	if g, ok := it.ref.(*Generator); ok {
		return g.resume(vm, sent, nil)
	}
	if o, ok := it.ref.(*Instance); ok {
		m := "__next__"
		args := []Value{it}
		if !sent.isNone() {
			m = "send"
			args = append(args, sent)
		}
		if f, ok := vm.lookup(o.cls, m); ok {
			v, err := vm.call(f, args, KW{})
			if vm.isExc(err, excStopIteration) {
				return stopValue(err), false, nil
			}
			return v, err == nil, err
		}
	}
	if !sent.isNone() {
		return Value{}, false, vm.raise(excAttributeError, "'%s' object has no attribute 'send'", typeName(it))
	}
	v, ok, err := vm.next(it)
	if !ok {
		v = None
	}
	return v, ok, err
}

func stopValue(err error) Value {
	a := err.(*PyError).exc.exc.args.ref.(*Tuple).items
	if len(a) > 0 {
		return a[0]
	}
	return None
}

func (vm *VM) stopIteration(v Value) error {
	if v.ref == nil || v.isNone() {
		return vm.raiseArgs(excStopIteration)
	}
	return vm.raiseArgs(excStopIteration, v)
}

// throw raises an exception inside the generator.
func (g *Generator) throw(vm *VM, e error) (Value, bool, error) {
	if sub, ok := g.from.ref.(*Generator); ok && !g.running {
		g.running = true
		v, ok, err := sub.throw(vm, e)
		g.running = false
		if ok {
			return v, true, nil
		}
		if err != nil {
			return g.resume(vm, None, err)
		}
		// The sub-generator finished: continue after the yield from.
		g.from = Value{}
		g.saved[g.sp-1] = v
		g.ip++
		g.sp--
		return g.resume(vm, v, nil)
	}
	return g.resume(vm, None, e)
}

func (g *Generator) close(vm *VM) error {
	if g.done || !g.started {
		g.done, g.saved = true, nil
		return nil
	}
	_, y, err := g.throw(vm, vm.raiseArgs(excGeneratorExit))
	if y {
		return vm.raise(excRuntimeError, "generator ignored GeneratorExit")
	}
	if vm.isExc(err, excGeneratorExit) || vm.isExc(err, excStopIteration) {
		return nil
	}
	return err
}

// ---- subscripts ----

func (vm *VM) index(v Value, what string) (int, error) {
	if i, ok := v.asInt(); ok {
		return int(i), nil
	}
	if o, ok := v.ref.(*Instance); ok {
		if f, ok := vm.lookup(o.cls, "__index__"); ok {
			r, err := vm.callArgs(f, v)
			if err != nil {
				return 0, err
			}
			if i, ok := r.asInt(); ok {
				return int(i), nil
			}
		}
		if o.cls.mixin == clsInt || o.cls.native == clsInt {
			return vm.index(unwrapEnum(v), what)
		}
	}
	if _, ok := v.ref.(*BigInt); ok {
		return 0, vm.raise(excIndexError, "cannot fit 'int' into an index-sized integer")
	}
	if what == "" {
		return 0, vm.raise(excTypeError, "'%s' object cannot be interpreted as an integer", typeName(v))
	}
	return 0, vm.raise(excTypeError, "%s indices must be integers or slices, not %s", what, typeName(v))
}

// bounds resolves a slice for a sequence of length n.
func (vm *VM) bounds(s *Slice, n int) (start, step, count int, err error) {
	get := func(v Value, def int) (int, error) {
		if v.isNone() {
			return def, nil
		}
		if b, ok := v.ref.(*BigInt); ok {
			return b.i.Sign() * (maxInt / 2), nil
		}
		i, err := vm.index(v, "")
		if err != nil && vm.isExc(err, excTypeError) {
			return 0, vm.raise(excTypeError, "slice indices must be integers or None or have an __index__ method")
		}
		return max(min(i, maxInt/2), -maxInt/2), err
	}
	if step, err = get(s.step, 1); err != nil {
		return
	}
	if step == 0 {
		return 0, 0, 0, vm.raise(excValueError, "slice step cannot be zero")
	}
	lo, hi := 0, n
	if step < 0 {
		lo, hi = n-1, -1
	}
	clamp := func(v Value, def int) (int, error) {
		if v.isNone() {
			return def, nil
		}
		i, err := get(v, 0)
		if i < 0 {
			i += n
			if i < 0 {
				i = 0
				if step < 0 {
					i = -1
				}
			}
		} else if i >= n {
			i = n
			if step < 0 {
				i = n - 1
			}
		}
		return i, err
	}
	if start, err = clamp(s.lo, lo); err != nil {
		return
	}
	stop, err := clamp(s.hi, hi)
	if err != nil {
		return
	}
	if step > 0 && stop > start {
		count = (stop-start-1)/step + 1
	} else if step < 0 && stop < start {
		count = (start-stop-1)/-step + 1
	}
	return
}

func (vm *VM) sliceVals(v []Value, s *Slice) ([]Value, error) {
	st, step, n, err := vm.bounds(s, len(v))
	if err != nil {
		return nil, err
	}
	if err := vm.reserve(int64(24 * n)); err != nil {
		return nil, err
	}
	vm.work(n / 16)
	out := make([]Value, n)
	if step == 1 {
		copy(out, v[st:st+n])
		return out, nil
	}
	for i := range out {
		out[i] = v[st+i*step]
	}
	return out, nil
}

func (vm *VM) seqIndex(v Value, n int, what string) (int, error) {
	i, err := vm.index(v, what)
	if err != nil {
		return 0, err
	}
	if i < 0 {
		i += n
	}
	if i < 0 || i >= n {
		return 0, vm.raise(excIndexError, "%s index out of range", what)
	}
	return i, nil
}

// getter is implemented by native objects supporting subscripts.
type getter interface {
	getItem(vm *VM, k Value) (Value, error)
}
type setter interface {
	setItem(vm *VM, k, v Value) error // unbound v deletes
}

func (vm *VM) getItem(c, k Value) (Value, error) {
	switch o := c.ref.(type) {
	case *List:
		if s, ok := k.ref.(*Slice); ok {
			v, err := vm.sliceVals(o.items, s)
			if err != nil {
				return None, err
			}
			return vm.list(v), nil
		}
		i, err := vm.seqIndex(k, len(o.items), "list")
		if err != nil {
			return None, err
		}
		return o.items[i], nil
	case *Tuple:
		if s, ok := k.ref.(*Slice); ok {
			v, err := vm.sliceVals(o.items, s)
			if err != nil {
				return None, err
			}
			return vm.tuple(v), nil
		}
		i, err := vm.seqIndex(k, len(o.items), "tuple")
		if err != nil {
			return None, err
		}
		return o.items[i], nil
	case *Dict:
		v, ok, err := o.get(vm, k)
		if ok || err != nil {
			return v, err
		}
		if o.cls == clsCounter {
			return Int(0), nil
		}
		if o.factory.ref != nil && !o.factory.isNone() {
			v, err := vm.callArgs(o.factory)
			if err != nil {
				return None, err
			}
			return v, o.set(vm, k, v)
		}
		return None, vm.raiseArgs(excKeyError, k)
	case *Str:
		return vm.strIndex(o, k)
	case *Range:
		if s, ok := k.ref.(*Slice); ok {
			st, step, n, err := vm.bounds(s, int(o.n))
			if err != nil {
				return None, err
			}
			vm.charge(56)
			nr := &Range{start: o.start + int64(st)*o.step, step: o.step * int64(step), n: int64(n)}
			nr.stop = nr.start + nr.step*nr.n
			return obj(nr), nil
		}
		i, err := vm.seqIndex(k, int(o.n), "range object")
		if err != nil {
			return None, err
		}
		return Int(o.start + int64(i)*o.step), nil
	case *Bytes:
		if s, ok := k.ref.(*Slice); ok {
			st, step, n, err := vm.bounds(s, len(o.b))
			if err != nil {
				return None, err
			}
			b := make([]byte, n)
			for i := range b {
				b[i] = o.b[st+i*step]
			}
			return o.like(vm.bytes(b)), nil
		}
		i, err := vm.seqIndex(k, len(o.b), "index")
		if err != nil {
			return None, err
		}
		return Int(int64(o.b[i])), nil
	case getter:
		return o.getItem(vm, k)
	case *Instance:
		if f, ok := vm.lookup(o.cls, "__getitem__"); ok {
			if n, native := f.ref.(*Native); native && n.self != nil {
				if d, ok := o.data.ref.(*Dict); ok {
					if m, ok := vm.lookup(o.cls, "__missing__"); ok {
						v, found, err := d.get(vm, k)
						if found || err != nil {
							return v, err
						}
						return vm.callArgs(m, c, k)
					}
				}
			}
			return vm.callArgs(f, c, k)
		}
		if o.cls.mixin == clsStr {
			return vm.getItem(unwrapEnum(c), k)
		}
	case *Class:
		if o.enum != nil {
			n, ok := k.ref.(*Str)
			if ok {
				if v, ok := o.enum.byName[n.s]; ok {
					return v, nil
				}
			}
			return None, vm.raiseArgs(excKeyError, k)
		}
		if f, ok := vm.lookup(o, "__class_getitem__"); ok {
			if cm, ok := f.ref.(*ClassMethod); ok {
				f = cm.fn
			}
			return vm.callArgs(f, c, k)
		}
		if genericClasses[o] || o.user {
			return vm.alias(c, k), nil
		}
		return None, vm.raise(excTypeError, "type '%s' is not subscriptable", o.name)
	}
	return None, vm.raise(excTypeError, "'%s' object is not subscriptable", typeName(c))
}

func (vm *VM) strIndex(o *Str, k Value) (Value, error) {
	n := o.length()
	if s, ok := k.ref.(*Slice); ok {
		st, step, cnt, err := vm.bounds(s, n)
		if err != nil {
			return None, err
		}
		if err := vm.reserve(int64(cnt)); err != nil {
			return None, err
		}
		if cnt == 0 {
			return obj(emptyStr), nil
		}
		if step == 1 {
			if cnt == n {
				return obj(o), nil
			}
			if n == len(o.s) {
				return vm.sub(o.s[st : st+cnt]), nil
			}
			a := vm.byteOffset(o.s, st)
			return vm.sub(o.s[a : a+vm.byteOffset(o.s[a:], cnt)]), nil
		}
		vm.work(n / 8)
		if n == len(o.s) {
			b := make([]byte, cnt)
			for i := range b {
				b[i] = o.s[st+i*step]
			}
			return vm.str(string(b)), nil
		}
		if err := vm.reserve(int64(4 * n)); err != nil {
			return None, err
		}
		r := []rune(o.s)
		out := make([]rune, cnt)
		for i := range out {
			out[i] = r[st+i*step]
		}
		return vm.str(string(out)), nil
	}
	i, err := vm.index(k, "string")
	if err != nil {
		return None, err
	}
	if i < 0 {
		i += n
	}
	if i < 0 || i >= n {
		return None, vm.raise(excIndexError, "string index out of range")
	}
	if n == len(o.s) {
		return obj(asciiStr[o.s[i]]), nil
	}
	a := vm.byteOffset(o.s, i)
	_, w := utf8.DecodeRuneInString(o.s[a:])
	return vm.sub(o.s[a : a+w]), nil
}

// byteOffset converts a code point index to a byte offset.
func (vm *VM) byteOffset(s string, n int) int {
	vm.work(n / 32)
	i := 0
	for ; n > 0 && i < len(s); n-- {
		if s[i] < 128 {
			i++
			continue
		}
		_, w := utf8.DecodeRuneInString(s[i:])
		i += w
	}
	return i
}

func (vm *VM) setItem(c, k, v Value) error {
	switch o := c.ref.(type) {
	case *List:
		if s, ok := k.ref.(*Slice); ok {
			return vm.setSlice(o, s, v)
		}
		i, err := vm.index(k, "list")
		if err != nil {
			return err
		}
		if i < 0 {
			i += len(o.items)
		}
		if i < 0 || i >= len(o.items) {
			return vm.raise(excIndexError, "list assignment index out of range")
		}
		o.items[i] = v
		return nil
	case *Dict:
		return o.set(vm, k, v)
	case *Bytes:
		if o.mut {
			return o.setItem(vm, k, v)
		}
	case setter:
		return o.setItem(vm, k, v)
	case *Instance:
		if f, ok := vm.lookup(o.cls, "__setitem__"); ok {
			_, err := vm.callArgs(f, c, k, v)
			return err
		}
	}
	return vm.raise(excTypeError, "'%s' object does not support item assignment", typeName(c))
}

func (vm *VM) setSlice(l *List, s *Slice, v Value) error {
	if !vm.iterable(v) {
		return vm.raise(excTypeError, "can only assign an iterable")
	}
	src, err := vm.items(v)
	if err != nil {
		return err
	}
	st, step, n, err := vm.bounds(s, len(l.items))
	if err != nil {
		return err
	}
	if step != 1 {
		if len(src) != n {
			return vm.raise(excValueError, "attempt to assign sequence of size %d to extended slice of size %d", len(src), n)
		}
		src = append([]Value(nil), src...)
		for i, x := range src {
			l.items[st+i*step] = x
		}
		return nil
	}
	total := len(l.items) - n + len(src)
	if err := vm.reserve(int64(24 * total)); err != nil {
		return err
	}
	vm.charge(int64(24 * total))
	vm.work(total / 16)
	out := append(make([]Value, 0, total), l.items[:st]...)
	out = append(out, src...)
	l.items = append(out, l.items[st+n:]...)
	return nil
}

func (vm *VM) delItem(c, k Value) error {
	switch o := c.ref.(type) {
	case *List:
		if s, ok := k.ref.(*Slice); ok {
			st, step, n, err := vm.bounds(s, len(o.items))
			if err != nil || n == 0 {
				return err
			}
			drop := make(map[int]bool, 0)
			if step != 1 {
				for i := range n {
					drop[st+i*step] = true
				}
			}
			out := o.items[:0:len(o.items)]
			for i, x := range o.items {
				if step == 1 && i >= st && i < st+n || drop[i] {
					continue
				}
				out = append(out, x)
			}
			vm.work(len(o.items) / 8)
			clear(o.items[len(out):])
			o.items = out
			return nil
		}
		i, err := vm.index(k, "list")
		if err != nil {
			return err
		}
		if i < 0 {
			i += len(o.items)
		}
		if i < 0 || i >= len(o.items) {
			return vm.raise(excIndexError, "list assignment index out of range")
		}
		vm.removeAt(o, i)
		return nil
	case *Dict:
		_, ok, err := o.del(vm, k)
		if err == nil && !ok {
			return vm.raiseArgs(excKeyError, k)
		}
		return err
	case *Bytes:
		if o.mut {
			return o.setItem(vm, k, Value{})
		}
	case setter:
		return o.setItem(vm, k, Value{})
	case *Instance:
		if f, ok := vm.lookup(o.cls, "__delitem__"); ok {
			_, err := vm.callArgs(f, c, k)
			return err
		}
	}
	return vm.raise(excTypeError, "'%s' object doesn't support item deletion", typeName(c))
}

func (vm *VM) removeAt(l *List, i int) {
	vm.work((len(l.items) - i) / 32)
	copy(l.items[i:], l.items[i+1:])
	l.items[len(l.items)-1] = Value{}
	l.items = l.items[:len(l.items)-1]
}

func (vm *VM) dictUpdate(d *Dict, v Value, literal bool) error {
	if s, ok := v.ref.(*Dict); ok {
		if d.live == 0 && d != s {
			return d.copyFrom(vm, &s.table)
		}
		for i := 0; i < len(s.ents); i++ {
			e := s.ents[i]
			if e.k.ref == nil {
				continue
			}
			if err := vm.tick(); err != nil {
				return err
			}
			if err := d.setHash(vm, e.k, e.v, e.h); err != nil {
				return err
			}
		}
		return nil
	}
	if o, ok := v.ref.(*Instance); ok {
		if f, ok := vm.lookup(o.cls, "keys"); ok {
			ks, err := vm.callArgs(f, v)
			if err != nil {
				return err
			}
			return vm.each(ks, func(k Value) error {
				x, err := vm.getItem(v, k)
				if err != nil {
					return err
				}
				return d.set(vm, k, x)
			})
		}
	}
	if literal {
		return vm.raise(excTypeError, "'%s' object is not a mapping", typeName(v))
	}
	i := 0
	return vm.each(v, func(x Value) error {
		if !vm.iterable(x) {
			return vm.raise(excTypeError, "cannot convert dictionary update sequence element #%d to a sequence", i)
		}
		p, err := vm.items(x)
		if err != nil {
			return err
		}
		if len(p) != 2 {
			return vm.raise(excValueError, "dictionary update sequence element #%d has length %d; 2 is required", i, len(p))
		}
		i++
		return d.set(vm, p[0], p[1])
	})
}

func (vm *VM) kwMerge(d *Dict, v, fn Value) error {
	name := vm.funcName(fn)
	m, ok := v.ref.(*Dict)
	if !ok {
		m = vm.dict()
		if err := vm.dictUpdate(m, v, true); err != nil {
			if vm.isExc(err, excTypeError) {
				return vm.raise(excTypeError, "%s() argument after ** must be a mapping, not %s", name, typeName(v))
			}
			return err
		}
	}
	for i := 0; i < len(m.ents); i++ {
		e := m.ents[i]
		if e.k.ref == nil {
			continue
		}
		k, ok := e.k.ref.(*Str)
		if !ok {
			return vm.raise(excTypeError, "keywords must be strings")
		}
		if j, err := d.find(vm, e.k, e.h); err != nil {
			return err
		} else if j >= 0 {
			return vm.raise(excTypeError, "%s() got multiple values for keyword argument '%s'", name, k.s)
		}
		if err := d.add(vm, e.k, e.v, e.h); err != nil {
			return err
		}
	}
	return nil
}

func (vm *VM) funcName(v Value) string {
	switch o := v.ref.(type) {
	case *Func:
		return o.code.Qual
	case *Native:
		return o.name
	case *Class:
		return o.name
	case *Bound:
		return vm.funcName(o.fn)
	}
	return typeName(v)
}

// callEx calls st[0] (with self st[1]) using a list and an optional dict.
func (vm *VM) callEx(st []Value, hasKw bool) (Value, error) {
	args := st[2].ref.(*List).items
	if st[1].ref != nil {
		args = append([]Value{st[1]}, args...)
	}
	var kw KW
	if hasKw {
		for _, e := range st[3].ref.(*Dict).ents {
			if e.k.ref != nil {
				kw.names = append(kw.names, e.k.ref.(*Str).s)
				kw.vals = append(kw.vals, e.v)
			}
		}
	}
	return vm.call(st[0], args, kw)
}

func matchSeq(v Value, n int, atLeast bool) bool {
	l := 0
	switch o := v.ref.(type) {
	case *List:
		l = len(o.items)
	case *Tuple:
		l = len(o.items)
	case *Range:
		l = int(o.n)
	case *Deque:
		l = o.n
	default:
		return false
	}
	return l == n || atLeast && l >= n
}
