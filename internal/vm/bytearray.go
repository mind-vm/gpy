package vm

import (
	"math/rand/v2"
	"slices"
)

// A bytearray is a Bytes with mut set: everything that reads bytes takes
// both. What creates bytes from it must copy.

var clsBytearray = bcls("bytearray")

func (b *Bytes) class() *Class {
	if b.mut {
		return clsBytearray
	}
	return clsBytes
}

// like gives new bytes the type of b.
func (b *Bytes) like(v Value) Value {
	if n, ok := v.ref.(*Bytes); ok && b.mut {
		n.mut = true
	}
	return v
}

func (vm *VM) byteArg(v Value) (byte, error) {
	i, err := vm.index(v, "")
	if err == nil && (i < 0 || i > 255) {
		err = vm.raise(excValueError, "byte must be in range(0, 256)")
	}
	return byte(i), err
}

// byteSeq reads bytes, or an iterable of integers, into memory of its own.
func (vm *VM) byteSeq(v Value) ([]byte, error) {
	if b, ok := v.ref.(*Bytes); ok {
		if err := vm.reserve(int64(len(b.b))); err != nil {
			return nil, err
		}
		vm.work(len(b.b) / 256)
		return slices.Clone(b.b), nil
	}
	if _, ok := v.ref.(*Str); ok || !vm.iterable(v) && !vm.isIterator(v) {
		return nil, vm.raise(excTypeError, "can't extend bytearray with %s", typeName(v))
	}
	var out []byte
	err := vm.each(v, func(x Value) error {
		c, err := vm.byteArg(x)
		if err != nil {
			return err
		}
		if len(out) == cap(out) && len(out) >= 4096 {
			if err := vm.reserve(int64(2 * len(out))); err != nil {
				return err
			}
		}
		out = append(out, c)
		return nil
	})
	return out, err
}

// splice replaces b.b[i:j].
func (b *Bytes) splice(vm *VM, i, j int, with []byte) error {
	old, need := cap(b.b), len(b.b)-(j-i)+len(with)
	if need > old {
		n := need + need/4 + 16
		if err := vm.reserve(int64(n)); err != nil {
			return err
		}
		vm.charge(int64(n - old))
		vm.work(n / 256)
		b.b = append(make([]byte, 0, n), b.b...)
	}
	vm.work((len(b.b) - j + len(with)) / 256)
	b.b = slices.Replace(b.b, i, j, with...)
	return vm.tick()
}

func (b *Bytes) setItem(vm *VM, k, v Value) error {
	del := v.ref == nil
	if s, ok := k.ref.(*Slice); ok {
		var with []byte
		if !del {
			if v.ref.class() == clsInt {
				return vm.raise(excTypeError, "can assign only bytes, buffers, or iterables of ints in range(0, 256)")
			}
			var err error
			if with, err = vm.byteSeq(v); err != nil {
				return err
			}
		}
		st, step, n, err := vm.bounds(s, len(b.b))
		if err != nil {
			return err
		}
		if step == 1 {
			return b.splice(vm, st, st+n, with)
		}
		if !del {
			if len(with) != n {
				return vm.raise(excValueError, "attempt to assign bytes of size %d to extended slice of size %d", len(with), n)
			}
			for i, c := range with {
				b.b[st+i*step] = c
			}
			return nil
		}
		drop := make(map[int]bool, n)
		for i := range n {
			drop[st+i*step] = true
		}
		out := b.b[:0]
		for i, c := range b.b {
			if !drop[i] {
				out = append(out, c)
			}
		}
		b.b = out
		vm.work(len(out) / 16)
		return nil
	}
	i, err := vm.seqIndex(k, len(b.b), "bytearray")
	if err != nil {
		return err
	}
	if del {
		return b.splice(vm, i, i+1, nil)
	}
	c, err := vm.byteArg(v)
	if err == nil {
		b.b[i] = c
	}
	return err
}

func initBytearray() {
	builtins["bytearray"] = obj(clsBytearray)
	clsBytearray.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		v, err := clsBytes.new(vm, clsBytes, a, kw)
		if err != nil {
			return None, err
		}
		b := v.ref.(*Bytes)
		if err := vm.reserve(int64(len(b.b))); err != nil {
			return None, err
		}
		r := vm.bytes(slices.Clone(b.b))
		r.ref.(*Bytes).mut = true
		return r, nil
	}
	// The methods of bytes give bytearrays here.
	for _, n := range clsBytes.order {
		f, ok := clsBytes.attrs[n].ref.(*Native)
		if !ok {
			continue
		}
		def(clsBytearray, map[string]NativeFn{n: func(vm *VM, a []Value, kw KW) (Value, error) {
			v, err := f.fn(vm, a, kw)
			if err != nil {
				return None, err
			}
			b, _ := a[0].ref.(*Bytes)
			switch o := v.ref.(type) {
			case *Bytes:
				return b.like(vm.bytes(slices.Clone(o.b))), nil
			case *List:
				for _, x := range o.items {
					b.like(x)
				}
			case *Tuple:
				for _, x := range o.items {
					b.like(x)
				}
			}
			return v, nil
		}})
	}
	defClass(clsBytearray, "fromhex", func(vm *VM, a []Value, kw KW) (Value, error) {
		f := clsBytes.attrs["fromhex"].ref.(*ClassMethod)
		v, err := vm.call(f.fn, a, kw)
		if err != nil {
			return None, err
		}
		v.ref.(*Bytes).mut = true
		return v, nil
	})
	meth := func(name string, need, most int, f func(vm *VM, b *Bytes, a []Value) (Value, error)) {
		def(clsBytearray, map[string]NativeFn{name: func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a)-1 < need || len(a)-1 > most || len(kw.names) > 0 {
				return None, vm.raise(excTypeError, "bytearray.%s() got an invalid number of arguments (%d given)", name, len(a)-1+len(kw.names))
			}
			return f(vm, a[0].ref.(*Bytes), a[1:])
		}})
	}
	meth("append", 1, 1, func(vm *VM, b *Bytes, a []Value) (Value, error) {
		c, err := vm.byteArg(a[0])
		if err != nil {
			return None, err
		}
		return None, b.splice(vm, len(b.b), len(b.b), []byte{c})
	})
	meth("extend", 1, 1, func(vm *VM, b *Bytes, a []Value) (Value, error) {
		s, err := vm.byteSeq(a[0])
		if err != nil {
			return None, err
		}
		return None, b.splice(vm, len(b.b), len(b.b), s)
	})
	meth("insert", 2, 2, func(vm *VM, b *Bytes, a []Value) (Value, error) {
		i, err := vm.index(a[0], "")
		if err != nil {
			return None, err
		}
		c, err := vm.byteArg(a[1])
		if err != nil {
			return None, err
		}
		if i < 0 {
			i += len(b.b)
		}
		i = min(max(i, 0), len(b.b))
		return None, b.splice(vm, i, i, []byte{c})
	})
	meth("pop", 0, 1, func(vm *VM, b *Bytes, a []Value) (Value, error) {
		if len(b.b) == 0 {
			return None, vm.raise(excIndexError, "pop from empty bytearray")
		}
		i := -1
		if len(a) > 0 {
			var err error
			if i, err = vm.index(a[0], ""); err != nil {
				return None, err
			}
		}
		if i < 0 {
			i += len(b.b)
		}
		if i < 0 || i >= len(b.b) {
			return None, vm.raise(excIndexError, "pop index out of range")
		}
		c := b.b[i]
		return Int(int64(c)), b.splice(vm, i, i+1, nil)
	})
	meth("remove", 1, 1, func(vm *VM, b *Bytes, a []Value) (Value, error) {
		c, err := vm.byteArg(a[0])
		if err != nil {
			return None, err
		}
		i := slices.Index(b.b, c)
		if i < 0 {
			return None, vm.raise(excValueError, "value not found in bytearray")
		}
		return None, b.splice(vm, i, i+1, nil)
	})
	meth("clear", 0, 0, func(vm *VM, b *Bytes, a []Value) (Value, error) { b.b = nil; return None, nil })
	meth("reverse", 0, 0, func(vm *VM, b *Bytes, a []Value) (Value, error) {
		vm.work(len(b.b) / 64)
		reverseBytes(b.b)
		return None, nil
	})
	meth("copy", 0, 0, func(vm *VM, b *Bytes, a []Value) (Value, error) {
		c, err := vm.byteSeq(obj(b))
		return b.like(vm.bytes(c)), err
	})
}

// ---- random.Random ----

// randomObj is a generator of its own. Its methods are the functions of the
// module, which use vm.rng.
type randomObj struct {
	hdr
	rng *rand.Rand
}

var clsRandom = newBuiltinClass("Random", "random", clsObject)

func (*randomObj) class() *Class   { return clsRandom }
func (*randomObj) trace(t *tracer) { t.size += 64 }
func (vm *VM) withRNG(r *randomObj, f func() (Value, error)) (Value, error) {
	old := vm.rng
	vm.rng = r.rng
	v, err := f()
	r.rng, vm.rng = vm.rng, old
	return v, err
}

// initRandomClass runs after the functions of the module exist.
func initRandomClass(fns map[string]NativeFn) {
	clsRandom.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("Random", a, kw, &p, 0, "x"); err != nil {
			return None, err
		}
		vm.charge(96)
		r := &randomObj{}
		if p[0].ref == nil || p[0].isNone() {
			// Drawn from the seeded generator, so that a run can be repeated.
			r.rng = rand.New(rand.NewPCG(vm.rand().Uint64(), vm.rand().Uint64()))
			return obj(r), nil
		}
		_, err := vm.withRNG(r, func() (Value, error) { return fns["seed"](vm, p[:1], KW{}) })
		return obj(r), err
	}
	ms := map[string]NativeFn{}
	for n, f := range fns {
		ms[n] = func(vm *VM, a []Value, kw KW) (Value, error) {
			return vm.withRNG(a[0].ref.(*randomObj), func() (Value, error) { return f(vm, a[1:], kw) })
		}
	}
	def(clsRandom, ms)
}
