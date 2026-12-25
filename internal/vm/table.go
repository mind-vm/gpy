package vm

import (
	"encoding/binary"
	"math"
	"math/big"
	"math/bits"
	"strings"
)

// table is an insertion-ordered hash table. Up to 8 entries are searched
// linearly and need no index.
type table struct {
	isSet bool
	ents  []entry
	index []int32 // 0 empty, -1 deleted, else entry+1
	live  int
}

type entry struct {
	k, v Value // k is unbound for deleted entries
	h    uint64
}

// Dict also implements defaultdict, Counter and OrderedDict.
type Dict struct {
	hdr
	table
	cls     *Class
	factory Value
}

const entrySize = 56

func (vm *VM) dict() *Dict {
	vm.charge(120)
	return &Dict{cls: clsDict}
}

func (t *table) find(vm *VM, k Value, h uint64) (int, error) {
	if t.index == nil {
		for i := range t.ents {
			e := &t.ents[i]
			if e.h == h && e.k.ref != nil {
				if ok, err := vm.sameKey(e.k, k); err != nil {
					return -1, err
				} else if ok {
					return i, nil
				}
			}
		}
		return -1, nil
	}
	mask := uint64(len(t.index) - 1)
	probes := 0
	for i := h & mask; ; i = (i + 1) & mask {
		x := t.index[i]
		if x == 0 {
			return -1, nil
		}
		if x > 0 {
			e := &t.ents[x-1]
			if e.h == h {
				if ok, err := vm.sameKey(e.k, k); err != nil {
					return -1, err
				} else if ok {
					return int(x - 1), nil
				}
				if len(t.index) == 0 { // changed by __eq__
					return -1, nil
				}
			}
		}
		if probes++; probes > 32 {
			vm.budget--
		}
		if probes > len(t.index) {
			return -1, nil
		}
	}
}

// sameKey compares two keys with equal hashes.
func (vm *VM) sameKey(a, b Value) (bool, error) {
	if a == b {
		return true, nil
	}
	if x, ok := a.ref.(*Str); ok {
		if y, ok := b.ref.(*Str); ok {
			return x.s == y.s, nil
		}
	}
	return vm.eq(a, b)
}

func (t *table) insertIndex(h uint64, i int) {
	mask := uint64(len(t.index) - 1)
	for j := h & mask; ; j = (j + 1) & mask {
		if t.index[j] <= 0 {
			t.index[j] = int32(i + 1)
			return
		}
	}
}

func (t *table) add(vm *VM, k, v Value, h uint64) error {
	if len(t.ents) == cap(t.ents) {
		if err := t.grow(vm); err != nil {
			return err
		}
	}
	t.ents = append(t.ents, entry{k, v, h})
	t.live++
	if t.index != nil {
		t.insertIndex(h, len(t.ents)-1)
	}
	return nil
}

func (t *table) grow(vm *VM) error {
	n := 4
	if t.live > 0 {
		n = t.live * 2
	}
	size := int64(n * entrySize)
	ix := 0
	if n > 8 {
		ix = 1 << bits.Len(uint(n*3/2))
		size += int64(4 * ix)
	}
	if size > 1<<16 {
		if err := vm.reserve(size); err != nil {
			return err
		}
	}
	vm.charge(size)
	vm.work(t.live / 4)
	old := t.ents
	t.ents = make([]entry, 0, n)
	for i := range old {
		if old[i].k.ref != nil {
			t.ents = append(t.ents, old[i])
		}
	}
	t.index = nil
	if ix > 0 {
		t.index = make([]int32, ix)
		for i := range t.ents {
			t.insertIndex(t.ents[i].h, i)
		}
	}
	return nil
}

// hashKey hashes a key and names its role in the error for unhashable types.
func (t *table) hashKey(vm *VM, k Value) (uint64, error) {
	h, err := vm.hash(k)
	if pe, ok := err.(*PyError); ok && pe.exc.cls == excTypeError {
		if s, _ := vm.excString(pe.exc); strings.HasPrefix(s, "unhashable type") {
			what := "dict key"
			if t.isSet {
				what = "set element"
			}
			return 0, vm.raise(excTypeError, "cannot use '%s' as a %s (%s)", typeName(k), what, s)
		}
	}
	return h, err
}

func (t *table) get(vm *VM, k Value) (Value, bool, error) {
	h, err := t.hashKey(vm, k)
	if err != nil {
		return Value{}, false, err
	}
	i, err := t.find(vm, k, h)
	if i < 0 || err != nil {
		return Value{}, false, err
	}
	return t.ents[i].v, true, nil
}

func (t *table) set(vm *VM, k, v Value) error {
	h, err := t.hashKey(vm, k)
	if err != nil {
		return err
	}
	return t.setHash(vm, k, v, h)
}

func (t *table) setHash(vm *VM, k, v Value, h uint64) error {
	i, err := t.find(vm, k, h)
	if err != nil {
		return err
	}
	if i >= 0 {
		t.ents[i].v = v
		return nil
	}
	return t.add(vm, k, v, h)
}

func (t *table) del(vm *VM, k Value) (Value, bool, error) {
	h, err := t.hashKey(vm, k)
	if err != nil {
		return Value{}, false, err
	}
	i, err := t.find(vm, k, h)
	if i < 0 || err != nil {
		return Value{}, false, err
	}
	v := t.ents[i].v
	t.remove(i)
	return v, true, nil
}

func (t *table) remove(i int) {
	if t.index != nil {
		mask := uint64(len(t.index) - 1)
		for j := t.ents[i].h & mask; ; j = (j + 1) & mask {
			if t.index[j] == int32(i+1) {
				t.index[j] = -1
				break
			}
		}
	}
	t.ents[i] = entry{}
	t.live--
	if t.live == 0 {
		t.ents = t.ents[:0]
		clear(t.index)
	} else if i == len(t.ents)-1 {
		for i >= 0 && t.ents[i].k.ref == nil {
			i--
		}
		t.ents = t.ents[:i+1]
	}
}

func (t *table) clear() { *t = table{isSet: t.isSet} }

func (t *table) copyFrom(vm *VM, s *table) error {
	size := int64(cap(s.ents)*entrySize + 4*len(s.index))
	if size > 1<<16 {
		if err := vm.reserve(size); err != nil {
			return err
		}
	}
	vm.charge(size)
	vm.work(len(s.ents) / 4)
	t.ents = append(make([]entry, 0, cap(s.ents)), s.ents...)
	if s.index != nil {
		t.index = append([]int32(nil), s.index...)
	}
	t.live = s.live
	return nil
}

// getStr looks up a string key without creating a value.
func (t *table) getStr(s string) (Value, bool) {
	h := hashString(s)
	for i := range t.ents {
		if t.ents[i].h == h {
			if k, ok := t.ents[i].k.ref.(*Str); ok && k.s == s {
				return t.ents[i].v, true
			}
		}
	}
	return Value{}, false
}

// ---- hashing ----

func mix(h uint64) uint64 {
	h ^= h >> 32
	h *= 0xd6e8feb86659fd93
	h ^= h >> 32
	return h
}

func hashString(s string) uint64 {
	h := uint64(len(s))*0x9E3779B97F4A7C15 ^ 0x1234567
	b := s
	for len(b) >= 8 {
		h = (h ^ binary.LittleEndian.Uint64([]byte(b[:8]))) * 0x9FB21C651E98DF25
		h ^= h >> 29
		b = b[8:]
	}
	for i := 0; i < len(b); i++ {
		h = (h ^ uint64(b[i])) * 0x100000001b3
	}
	h = mix(h)
	if h == 0 {
		h = 1
	}
	return h
}

const unhashInt = 0xf1de83e19937733d // undoes the factor in hashInt

func hashInt(i int64) uint64 { return mix(uint64(i) * 0x9E3779B97F4A7C15) }

func hashFloat(f float64) uint64 {
	if f == math.Trunc(f) && math.Abs(f) < 1<<63 {
		return hashInt(int64(f))
	}
	if f == math.Trunc(f) && !math.IsInf(f, 0) {
		b, _ := big.NewFloat(f).Int(nil)
		return hashBig(b)
	}
	return mix(math.Float64bits(f))
}

func hashBig(b *big.Int) uint64 {
	h := uint64(b.Sign())
	for _, w := range b.Bits() {
		h = mix(h*31 + uint64(w))
	}
	return h
}

func (vm *VM) hash(v Value) (uint64, error) {
	switch o := v.ref.(type) {
	case *Str:
		if o.hash == 0 {
			vm.work(len(o.s) / 64)
			h := hashString(o.s)
			if o.mark == static {
				return h, nil
			}
			o.hash = h
		}
		return o.hash, nil
	case *intTag, *boolTag:
		return hashInt(int64(v.n)), nil
	case *floatTag:
		return hashFloat(v.f()), nil
	case *noneTag, *ellTag, *notImplTag:
		return 0x5bd1e995, nil
	case *BigInt:
		return hashBig(o.i), nil
	case *Bytes:
		if o.mut {
			return 0, vm.raise(excTypeError, "unhashable type: 'bytearray'")
		}
		vm.work(len(o.b) / 64)
		return hashString(string(o.b)) + 1, nil
	case *Tuple:
		if err := vm.enter(); err != nil {
			return 0, err
		}
		defer vm.leave()
		h := uint64(len(o.items)) + 0x345678
		for _, x := range o.items {
			if err := vm.tick(); err != nil {
				return 0, err
			}
			k, err := vm.hash(x)
			if err != nil {
				return 0, err
			}
			h = mix(h*1000003 ^ k)
		}
		return h, nil
	case *Set:
		if !o.frozen {
			break
		}
		if err := vm.workCheck(len(o.d.ents) / 16); err != nil {
			return 0, err
		}
		h := uint64(o.d.live)
		for i := range o.d.ents {
			if o.d.ents[i].k.ref != nil {
				h += mix(o.d.ents[i].h)
			}
		}
		return h, nil
	case *Range:
		return mix(uint64(o.n)*31 + uint64(o.start)*7 + uint64(o.step)), nil
	case *Instance:
		return vm.hashInstance(o)
	case *List, *Dict, *Slice:
	case *Deque:
	case *Bound:
		a, err := vm.hash(o.fn)
		if err != nil {
			return 0, err
		}
		return mix(a + vm.idHash(o.self)), nil
	case hasher:
		return o.hashOf(), nil
	default:
		return vm.idHash(v), nil
	}
	return 0, vm.raise(excTypeError, "unhashable type: '%s'", v.ref.class().name)
}

type hasher interface{ hashOf() uint64 }

// idHash is a stable identity hash that does not expose addresses.
func (vm *VM) idHash(v Value) uint64 { return hashInt(vm.id(v)) }

func (vm *VM) hashInstance(o *Instance) (uint64, error) {
	if o.cls.enum != nil {
		if o.cls.mixin != nil {
			if x, ok := o.getSlot("_value_"); ok {
				return vm.hash(x)
			}
		}
		return vm.idHash(obj(o)), nil
	}
	if f, ok := vm.lookup(o.cls, "__hash__"); ok {
		if n, native := f.ref.(*Native); native && o.data.ref != nil && n.self != nil {
			return vm.hash(o.data)
		}
		if f.isNone() {
			return 0, vm.raise(excTypeError, "unhashable type: '%s'", o.cls.name)
		}
		if n, ok := f.ref.(*Native); !ok || n != objectHash {
			r, err := vm.callArgs(f, obj(o))
			if err != nil {
				return 0, err
			}
			switch x := r.ref.(type) {
			case *intTag:
				return hashInt(int64(r.n)), nil
			case *BigInt:
				return hashBig(x.i), nil
			}
			return 0, vm.raise(excTypeError, "__hash__ method should return an integer")
		}
	}
	return vm.idHash(obj(o)), nil
}
