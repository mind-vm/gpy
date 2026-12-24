package vm

import (
	"cmp"
	"math"
	"math/big"
	"math/bits"
	"strings"

	"github.com/mind-vm/gpy/internal/syntax"
)

const (
	maxInt     = math.MaxInt
	maxBigBits = 1 << 20
)

// fastBinary handles arithmetic on inline numbers without calls.
func fastBinary(op syntax.Op, a, b Value) (Value, bool) {
	if _, ok := a.ref.(*intTag); ok {
		if _, ok := b.ref.(*intTag); ok {
			x, y := int64(a.n), int64(b.n)
			switch op {
			case syntax.Add:
				if s := x + y; (s > x) == (y > 0) {
					return Value{a.ref, uint64(s)}, true
				}
			case syntax.Sub:
				if s := x - y; (s < x) == (y > 0) {
					return Value{a.ref, uint64(s)}, true
				}
			case syntax.Mul:
				hi, lo := bits.Mul64(uint64(x), uint64(y))
				hi -= uint64((x >> 63) & y)
				hi -= uint64((y >> 63) & x)
				if hi == uint64(int64(lo)>>63) {
					return Value{a.ref, lo}, true
				}
			case syntax.Mod:
				if y > 0 {
					m := x % y
					if m < 0 {
						m += y
					}
					return Value{a.ref, uint64(m)}, true
				}
			case syntax.FloorDiv:
				if y > 0 {
					q := x / y
					if x%y < 0 {
						q--
					}
					return Value{a.ref, uint64(q)}, true
				}
			case syntax.BitAnd:
				return Value{a.ref, uint64(x & y)}, true
			case syntax.BitOr:
				return Value{a.ref, uint64(x | y)}, true
			case syntax.BitXor:
				return Value{a.ref, uint64(x ^ y)}, true
			}
			return Value{}, false
		}
		if _, ok := b.ref.(*floatTag); ok {
			return floatOp(op, float64(int64(a.n)), b.f())
		}
		return Value{}, false
	}
	if _, ok := a.ref.(*floatTag); ok {
		if _, ok := b.ref.(*floatTag); ok {
			return floatOp(op, a.f(), b.f())
		}
		if _, ok := b.ref.(*intTag); ok {
			return floatOp(op, a.f(), float64(int64(b.n)))
		}
	}
	return Value{}, false
}

func floatOp(op syntax.Op, x, y float64) (Value, bool) {
	switch op {
	case syntax.Add:
		return Float(x + y), true
	case syntax.Sub:
		return Float(x - y), true
	case syntax.Mul:
		return Float(x * y), true
	case syntax.Div:
		if y != 0 {
			return Float(x / y), true
		}
	}
	return Value{}, false
}

func fastCompare(op syntax.Op, a, b Value) (Value, bool) {
	if _, ok := a.ref.(*intTag); ok {
		if _, ok := b.ref.(*intTag); ok {
			x, y := int64(a.n), int64(b.n)
			switch op {
			case syntax.Eq:
				return Bool(x == y), true
			case syntax.Ne:
				return Bool(x != y), true
			case syntax.Lt:
				return Bool(x < y), true
			case syntax.Le:
				return Bool(x <= y), true
			case syntax.Gt:
				return Bool(x > y), true
			case syntax.Ge:
				return Bool(x >= y), true
			}
		}
		return Value{}, false
	}
	if op == syntax.Is {
		return Bool(same(a, b)), true
	}
	if op == syntax.IsNot {
		return Bool(!same(a, b)), true
	}
	return Value{}, false
}

func same(a, b Value) bool { return a == b }

// numeric views

func asBig(v Value) *big.Int {
	switch o := v.ref.(type) {
	case *intTag, *boolTag:
		return big.NewInt(int64(v.n))
	case *BigInt:
		return o.i
	}
	return nil
}

func isIntLike(v Value) bool {
	switch v.ref.(type) {
	case *intTag, *boolTag, *BigInt:
		return true
	}
	return false
}

func isNumber(v Value) bool {
	_, f := v.ref.(*floatTag)
	return f || isIntLike(v)
}

func bigToFloat(b *big.Int) (float64, bool) {
	f, _ := new(big.Float).SetInt(b).Float64()
	return f, !math.IsInf(f, 0)
}

// toFloat converts numbers; ok is false for other types.
func (vm *VM) toFloat(v Value) (f float64, ok bool, err error) {
	switch o := v.ref.(type) {
	case *floatTag:
		return v.f(), true, nil
	case *intTag, *boolTag:
		return float64(int64(v.n)), true, nil
	case *BigInt:
		f, ok := bigToFloat(o.i)
		if !ok {
			return 0, true, vm.raise(excOverflow, "int too large to convert to float")
		}
		return f, true, nil
	}
	return 0, false, nil
}

var dunder = [...][2]string{
	syntax.Add: {"__add__", "__radd__"}, syntax.Sub: {"__sub__", "__rsub__"}, syntax.Mul: {"__mul__", "__rmul__"},
	syntax.Div: {"__truediv__", "__rtruediv__"}, syntax.FloorDiv: {"__floordiv__", "__rfloordiv__"},
	syntax.Mod: {"__mod__", "__rmod__"}, syntax.Pow: {"__pow__", "__rpow__"}, syntax.LShift: {"__lshift__", "__rlshift__"},
	syntax.RShift: {"__rshift__", "__rrshift__"}, syntax.BitAnd: {"__and__", "__rand__"}, syntax.BitOr: {"__or__", "__ror__"},
	syntax.BitXor: {"__xor__", "__rxor__"}, syntax.MatMul: {"__matmul__", "__rmatmul__"},
}

// operand is implemented by native objects supporting arithmetic.
type operand interface {
	// binary returns NotImpl when the operation is unsupported. If rev is set
	// the object is the right operand.
	binary(vm *VM, op syntax.Op, other Value, rev bool) (Value, error)
}

// unwrapEnum returns the builtin value behind an enum member with a str or
// int mixin, or behind an instance of a class extending a builtin type.
func unwrapEnum(v Value) Value {
	if o, ok := v.ref.(*Instance); ok {
		if o.data.ref != nil {
			return o.data
		}
		if o.cls.mixin != nil {
			if x, ok := o.getSlot("_value_"); ok {
				return x
			}
		}
	}
	return v
}

func (vm *VM) binary(op syntax.Op, a, b Value) (Value, error) {
	v, err := vm.binaryNI(op, a, b)
	if err != nil {
		return v, err
	}
	if v.ref == Object(tNotImpl) {
		sym := op.String()
		if op == syntax.Pow {
			sym = "** or pow()"
		}
		return None, vm.raise(excTypeError, "unsupported operand type(s) for %s: '%s' and '%s'", sym, operandName(a), operandName(b))
	}
	return v, nil
}

func (vm *VM) binaryNI(op syntax.Op, a, b Value) (Value, error) {
	ai, aInst := a.ref.(*Instance)
	bi, bInst := b.ref.(*Instance)
	if aInst || bInst {
		d := dunder[op]
		swap := aInst && bInst && ai.cls != bi.cls && bi.cls.isSub(ai.cls)
		if swap {
			if f, ok := vm.lookup(bi.cls, d[1]); ok {
				if v, err := vm.callArgs(f, b, a); err != nil || v.ref != Object(tNotImpl) {
					return v, err
				}
			}
		}
		if aInst {
			if f, ok := vm.lookup(ai.cls, d[0]); ok {
				if v, err := vm.callArgs(f, a, b); err != nil || v.ref != Object(tNotImpl) {
					return v, err
				}
			}
		}
		if bInst && !swap && (!aInst || ai.cls != bi.cls) {
			if f, ok := vm.lookup(bi.cls, d[1]); ok {
				if v, err := vm.callArgs(f, b, a); err != nil || v.ref != Object(tNotImpl) {
					return v, err
				}
			}
		}
		x, y := unwrapEnum(a), unwrapEnum(b)
		if x == a && y == b {
			return NotImpl, nil
		}
		return vm.binaryNI(op, x, y)
	}
	if isNumber(a) && isNumber(b) {
		return vm.arith(op, a, b)
	}
	switch op {
	case syntax.Add:
		switch x := a.ref.(type) {
		case *Str:
			if y, ok := b.ref.(*Str); ok {
				n := len(x.s) + len(y.s)
				if err := vm.reserve(int64(n)); err != nil {
					return None, err
				}
				vm.work(n / 256)
				if x.s == "" {
					return b, nil
				}
				if y.s == "" {
					return a, nil
				}
				return vm.str(x.s + y.s), nil
			}
			return None, vm.raise(excTypeError, "can only concatenate str (not \"%s\") to str", typeName(b))
		case *List:
			if y, ok := b.ref.(*List); ok {
				items, err := vm.join2(x.items, y.items)
				if err != nil {
					return None, err
				}
				return vm.list(items), nil
			}
			return None, vm.raise(excTypeError, "can only concatenate list (not \"%s\") to list", typeName(b))
		case *Tuple:
			if y, ok := b.ref.(*Tuple); ok {
				items, err := vm.join2(x.items, y.items)
				if err != nil {
					return None, err
				}
				return vm.tuple(items), nil
			}
			return None, vm.raise(excTypeError, "can only concatenate tuple (not \"%s\") to tuple", typeName(b))
		case *Bytes:
			if y, ok := b.ref.(*Bytes); ok {
				if err := vm.reserve(int64(len(x.b) + len(y.b))); err != nil {
					return None, err
				}
				return x.like(vm.bytes(append(append(make([]byte, 0, len(x.b)+len(y.b)), x.b...), y.b...))), nil
			}
		}
	case syntax.Mul:
		if v, ok, err := vm.repeat(a, b); ok || err != nil {
			return v, err
		}
		if v, ok, err := vm.repeat(b, a); ok || err != nil {
			return v, err
		}
	case syntax.Mod:
		if s, ok := a.ref.(*Str); ok {
			return vm.percent(s.s, b)
		}
	}
	switch x := a.ref.(type) {
	case *Set:
		if y, ok := b.ref.(*Set); ok {
			return vm.setOp(op, x, y)
		}
		if y, ok := b.ref.(*dictView); ok && y.kind != viewValues {
			s, err := vm.toSet(b)
			if err != nil {
				return None, err
			}
			return vm.setOp(op, x, s)
		}
	case *dictView:
		if x.kind != viewValues && (op == syntax.BitAnd || op == syntax.BitOr || op == syntax.Sub || op == syntax.BitXor) {
			l, err := vm.toSet(a)
			if err != nil {
				return None, err
			}
			r, err := vm.toSet(b)
			if err != nil {
				return None, err
			}
			return vm.setOp(op, l, r)
		}
	case *Dict:
		if y, ok := b.ref.(*Dict); ok {
			if x.cls == clsCounter && y.cls == clsCounter {
				return vm.counterOp(op, x, y)
			}
			if op == syntax.BitOr {
				d := vm.dict()
				d.cls, d.factory = x.cls, x.factory
				if err := d.copyFrom(vm, &x.table); err != nil {
					return None, err
				}
				return obj(d), vm.dictUpdate(d, b, true)
			}
		}
	}
	if op == syntax.BitOr {
		if isTypeLike(a) && isTypeLike(b) && !(a.isNone() && b.isNone()) {
			return vm.union(a, b), nil
		}
	}
	if o, ok := a.ref.(operand); ok {
		if v, err := o.binary(vm, op, b, false); err != nil || v.ref != Object(tNotImpl) {
			return v, err
		}
	}
	if o, ok := b.ref.(operand); ok {
		return o.binary(vm, op, a, true)
	}
	return NotImpl, nil
}

func (vm *VM) join2(a, b []Value) ([]Value, error) {
	n := len(a) + len(b)
	if err := vm.reserve(int64(24 * n)); err != nil {
		return nil, err
	}
	vm.work(n / 16)
	return append(append(make([]Value, 0, n), a...), b...), nil
}

func (vm *VM) repeat(s, n Value) (Value, bool, error) {
	if !isIntLike(n) {
		return None, false, nil
	}
	size := 0
	switch o := s.ref.(type) {
	case *Str:
		size = len(o.s)
	case *Bytes:
		size = len(o.b)
	case *List:
		size = len(o.items) * 24
	case *Tuple:
		size = len(o.items) * 24
	default:
		return None, false, nil
	}
	k, ok := n.asInt()
	if !ok {
		if asBig(n).Sign() < 0 {
			k = 0
		} else if size > 0 {
			return None, true, vm.raise(excOverflow, "cannot fit 'int' into an index-sized integer")
		}
	}
	k = max(k, 0)
	if size == 0 {
		k = min(k, 1)
	}
	hi, total := bits.Mul64(uint64(size), uint64(k))
	if hi != 0 || total > 1<<46 {
		if vm.lim.Memory > 0 {
			return None, true, &LimitError{Kind: LimitMemory, Limit: vm.lim.Memory}
		}
		return None, true, vm.raise(excMemoryError, "")
	}
	if err := vm.reserve(int64(total)); err != nil {
		return None, true, err
	}
	vm.work(int(total / 256))
	switch o := s.ref.(type) {
	case *Str:
		return vm.str(strings.Repeat(o.s, int(k))), true, nil
	case *Bytes:
		return o.like(vm.bytes([]byte(strings.Repeat(string(o.b), int(k))))), true, nil
	case *List:
		return vm.list(repeatVals(o.items, int(k))), true, nil
	case *Tuple:
		return vm.tuple(repeatVals(o.items, int(k))), true, nil
	}
	return None, false, nil
}

func repeatVals(v []Value, k int) []Value {
	out := make([]Value, 0, len(v)*k)
	for range k {
		out = append(out, v...)
	}
	return out
}

func (vm *VM) arith(op syntax.Op, a, b Value) (Value, error) {
	if isIntLike(a) && isIntLike(b) {
		return vm.intArith(op, a, b)
	}
	x, _, err := vm.toFloat(a)
	if err != nil {
		return None, err
	}
	y, _, err := vm.toFloat(b)
	if err != nil {
		return None, err
	}
	switch op {
	case syntax.Add:
		return Float(x + y), nil
	case syntax.Sub:
		return Float(x - y), nil
	case syntax.Mul:
		return Float(x * y), nil
	case syntax.Div:
		if y == 0 {
			return None, vm.raise(excZeroDivision, "division by zero")
		}
		return Float(x / y), nil
	case syntax.FloorDiv, syntax.Mod:
		if y == 0 {
			return None, vm.raise(excZeroDivision, "division by zero")
		}
		q, m := floatDivmod(x, y)
		if op == syntax.Mod {
			return Float(m), nil
		}
		return Float(q), nil
	case syntax.Pow:
		return vm.floatPow(x, y)
	}
	return NotImpl, nil
}

func floatDivmod(x, y float64) (float64, float64) {
	m := math.Mod(x, y)
	d := (x - m) / y
	if m != 0 {
		if (y < 0) != (m < 0) {
			m += y
			d--
		}
	} else {
		m = math.Copysign(0, y)
	}
	if d == 0 {
		return math.Copysign(0, x/y), m
	}
	f := math.Floor(d)
	if d-f > 0.5 {
		f++
	}
	return f, m
}

func (vm *VM) floatPow(x, y float64) (Value, error) {
	if x == 0 && y < 0 {
		return None, vm.raise(excZeroDivision, "zero to a negative power")
	}
	if x < 0 && y != math.Trunc(y) && !math.IsInf(x, 0) && !math.IsInf(y, 0) {
		return None, vm.raise(excValueError, "negative number cannot be raised to a fractional power (complex numbers are not supported)")
	}
	r := pow(x, y)
	if math.IsInf(r, 0) && !math.IsInf(x, 0) && !math.IsInf(y, 0) {
		return None, vm.raise(excOverflow, "Numerical result out of range")
	}
	return Float(r), nil
}

func (vm *VM) bigSize(n int) error {
	if n > maxBigBits {
		return vm.raise(excOverflow, "integer too large (limit is %d bits)", maxBigBits)
	}
	return vm.workCheck(n / 4096)
}

func (vm *VM) intArith(op syntax.Op, a, b Value) (Value, error) {
	x, xs := a.asInt()
	y, ys := b.asInt()
	if xs && ys {
		_, ab := a.ref.(*boolTag)
		_, bb := b.ref.(*boolTag)
		switch op {
		case syntax.BitAnd, syntax.BitOr, syntax.BitXor:
			var r int64
			switch op {
			case syntax.BitAnd:
				r = x & y
			case syntax.BitOr:
				r = x | y
			default:
				r = x ^ y
			}
			if ab && bb {
				return Bool(r != 0), nil
			}
			return Int(r), nil
		case syntax.Div:
			if y == 0 {
				return None, vm.raise(excZeroDivision, "division by zero")
			}
			if x > -1<<53 && x < 1<<53 && y > -1<<53 && y < 1<<53 {
				return Float(float64(x) / float64(y)), nil
			}
		case syntax.LShift:
			if y >= 0 && (x == 0 || y < 63 && x<<y>>y == x) {
				return Int(x << uint(y&63)), nil
			}
		case syntax.RShift:
			if y >= 0 {
				return Int(x >> uint(min(y, 63))), nil
			}
		case syntax.Pow:
			if y >= 0 {
				r, base, e, ok := int64(1), x, y, true
				for e > 0 && ok {
					if e&1 == 1 {
						r, ok = mulOK(r, base)
					}
					e >>= 1
					if e > 0 && ok {
						base, ok = mulOK(base, base)
					}
				}
				if ok {
					return Int(r), nil
				}
			}
		default:
			if v, ok := fastBinary(op, Int(x), Int(y)); ok {
				return v, nil
			}
		}
	}
	p, q := asBig(a), asBig(b)
	r := new(big.Int)
	switch op {
	case syntax.Add, syntax.Sub:
		if err := vm.bigSize(max(p.BitLen(), q.BitLen()) + 1); err != nil {
			return None, err
		}
		if op == syntax.Add {
			r.Add(p, q)
		} else {
			r.Sub(p, q)
		}
	case syntax.Mul:
		if err := vm.bigSize(p.BitLen() + q.BitLen()); err != nil {
			return None, err
		}
		vm.work(p.BitLen() / 64 * (q.BitLen() / 64) / 256)
		r.Mul(p, q)
	case syntax.Div:
		if q.Sign() == 0 {
			return None, vm.raise(excZeroDivision, "division by zero")
		}
		f, _ := new(big.Rat).SetFrac(p, q).Float64()
		if math.IsInf(f, 0) {
			return None, vm.raise(excOverflow, "integer division result too large for a float")
		}
		return Float(f), nil
	case syntax.FloorDiv, syntax.Mod:
		if q.Sign() == 0 {
			return None, vm.raise(excZeroDivision, "division by zero")
		}
		vm.work(p.BitLen() / 64 * (q.BitLen()/64 + 1) / 256)
		m := new(big.Int)
		r.QuoRem(p, q, m)
		if m.Sign() != 0 && m.Sign() != q.Sign() {
			m.Add(m, q)
			r.Sub(r, big.NewInt(1))
		}
		if op == syntax.Mod {
			r = m
		}
	case syntax.Pow:
		if q.Sign() < 0 {
			fx, _, err := vm.toFloat(a)
			if err != nil {
				return None, err
			}
			fy, _, err := vm.toFloat(b)
			if err != nil {
				return None, err
			}
			return vm.floatPow(fx, fy)
		}
		if p.BitLen() <= 1 {
			switch {
			case q.Sign() == 0 || p.Sign() == 0:
				return Int(b2i(q.Sign() == 0)), nil
			case p.Sign() > 0 || q.Bit(0) == 0:
				return Int(1), nil
			}
			return Int(-1), nil
		}
		if !q.IsInt64() || q.Int64() > maxBigBits || int64(p.BitLen()-1)*q.Int64() > maxBigBits {
			return None, vm.bigSize(maxBigBits + 1)
		}
		n := p.BitLen() * int(q.Int64())
		if err := vm.reserve(int64(n / 8)); err != nil {
			return None, err
		}
		vm.work(n / 64 * (n / 64) / 256)
		r.Exp(p, q, nil)
	case syntax.LShift, syntax.RShift:
		if q.Sign() < 0 {
			return None, vm.raise(excValueError, "negative shift count")
		}
		if op == syntax.RShift {
			if !q.IsInt64() || q.Int64() > maxBigBits {
				if p.Sign() < 0 {
					return Int(-1), nil
				}
				return Int(0), nil
			}
			r.Rsh(p, uint(q.Int64()))
			break
		}
		if p.Sign() == 0 {
			return Int(0), nil
		}
		if !q.IsInt64() || q.Int64() > maxBigBits {
			return None, vm.bigSize(maxBigBits + 1)
		}
		if err := vm.bigSize(p.BitLen() + int(q.Int64())); err != nil {
			return None, err
		}
		r.Lsh(p, uint(q.Int64()))
	case syntax.BitAnd:
		r.And(p, q)
	case syntax.BitOr:
		r.Or(p, q)
	case syntax.BitXor:
		r.Xor(p, q)
	default:
		return NotImpl, nil
	}
	return vm.bigInt(r), nil
}

func mulOK(a, b int64) (int64, bool) {
	v, ok := fastBinary(syntax.Mul, Int(a), Int(b))
	return int64(v.n), ok
}

var inplaceNames = [...]string{syntax.Add: "__iadd__", syntax.Sub: "__isub__", syntax.Mul: "__imul__", syntax.Div: "__itruediv__",
	syntax.FloorDiv: "__ifloordiv__", syntax.Mod: "__imod__", syntax.Pow: "__ipow__", syntax.LShift: "__ilshift__",
	syntax.RShift: "__irshift__", syntax.BitAnd: "__iand__", syntax.BitOr: "__ior__", syntax.BitXor: "__ixor__", syntax.MatMul: "__imatmul__"}

func (vm *VM) inplace(op syntax.Op, a, b Value) (Value, error) {
	switch x := a.ref.(type) {
	case *Instance:
		if f, ok := vm.lookup(x.cls, inplaceNames[op]); ok {
			if v, err := vm.callArgs(f, a, b); err != nil || v.ref != Object(tNotImpl) {
				return v, err
			}
		}
	case *List:
		if op == syntax.Add {
			return a, vm.extendList(x, b)
		}
		if op == syntax.Mul && isIntLike(b) {
			v, _, err := vm.repeat(a, b)
			if err == nil {
				x.items = v.ref.(*List).items
			}
			return a, err
		}
	case *Bytes:
		if x.mut && op == syntax.Add {
			y, ok := b.ref.(*Bytes)
			if !ok {
				return None, vm.raise(excTypeError, "can't concat %s to bytearray", typeName(b))
			}
			return a, x.splice(vm, len(x.b), len(x.b), y.b)
		}
		if x.mut && op == syntax.Mul && isIntLike(b) {
			v, _, err := vm.repeat(a, b)
			if err == nil {
				x.b = v.ref.(*Bytes).b
			}
			return a, err
		}
	case *Set:
		if y, ok := b.ref.(*Set); ok && !x.frozen {
			v, err := vm.setOp(op, x, y)
			if s, ok := v.ref.(*Set); ok && err == nil {
				x.d = s.d
				return a, nil
			}
			if err != nil {
				return a, err
			}
		}
	case *Dict:
		if op == syntax.BitOr && x.cls != clsCounter {
			return a, vm.dictUpdate(x, b, false)
		}
	case *Deque:
		if op == syntax.Add {
			return a, vm.each(b, func(v Value) error { return x.pushRight(vm, v) })
		}
	}
	return vm.binary(op, a, b)
}

func (vm *VM) unary(op syntax.Op, a Value) (Value, error) {
	if op == syntax.Not {
		t, err := vm.truth(a)
		return Bool(!t), err
	}
	switch o := a.ref.(type) {
	case *intTag, *boolTag:
		i := int64(a.n)
		switch op {
		case syntax.Neg:
			if i != math.MinInt64 {
				return Int(-i), nil
			}
			return vm.bigInt(new(big.Int).Neg(big.NewInt(i))), nil
		case syntax.Invert:
			return Int(^i), nil
		}
		return Int(i), nil
	case *floatTag:
		switch op {
		case syntax.Neg:
			return Float(-a.f()), nil
		case syntax.UPos:
			return a, nil
		}
	case *BigInt:
		switch op {
		case syntax.Neg:
			return vm.bigInt(new(big.Int).Neg(o.i)), nil
		case syntax.Invert:
			return vm.bigInt(new(big.Int).Not(o.i)), nil
		}
		return a, nil
	case *Instance:
		n := map[syntax.Op]string{syntax.Neg: "__neg__", syntax.UPos: "__pos__", syntax.Invert: "__invert__"}[op]
		if f, ok := vm.lookup(o.cls, n); ok {
			return vm.callArgs(f, a)
		}
	case *Dict:
		if o.cls == clsCounter && op != syntax.Invert {
			return vm.counterOp(map[syntax.Op]syntax.Op{syntax.Neg: syntax.Sub, syntax.UPos: syntax.Add}[op], vm.newCounter(), o)
		}
	case *Decimal:
		if op != syntax.Invert {
			return vm.decUnary(op, o)
		}
	case interface {
		negate(vm *VM, op syntax.Op) (Value, bool)
	}:
		if v, ok := o.negate(vm, op); ok {
			return v, nil
		}
	}
	return None, vm.raise(excTypeError, "bad operand type for unary %s: '%s'", op, operandName(a))
}

// ---- comparison ----

func (vm *VM) truth(v Value) (bool, error) {
	switch o := v.ref.(type) {
	case *boolTag, *intTag:
		return v.n != 0, nil
	case *noneTag:
		return false, nil
	case *floatTag:
		return v.f() != 0, nil
	case *Str:
		return o.s != "", nil
	case *List:
		return len(o.items) > 0, nil
	case *Tuple:
		return len(o.items) > 0, nil
	case *Dict:
		return o.live > 0, nil
	case *Set:
		return o.d.live > 0, nil
	case *Bytes:
		return len(o.b) > 0, nil
	case *Range:
		return o.n > 0, nil
	case *Instance:
		if o.exc != nil && !o.cls.user {
			return true, nil
		}
		if f, ok := vm.lookup(o.cls, "__bool__"); ok {
			r, err := vm.callArgs(f, v)
			if err != nil {
				return false, err
			}
			if _, ok := r.ref.(*boolTag); !ok {
				return false, vm.raise(excTypeError, "__bool__ should return bool, returned %s", typeName(r))
			}
			return r.n != 0, nil
		}
		if _, ok := vm.lookup(o.cls, "__len__"); ok {
			n, err := vm.length(v)
			return n > 0, err
		}
		if o.cls.mixin != nil {
			return vm.truth(unwrapEnum(v))
		}
	case interface{ length() int }:
		return o.length() > 0, nil
	case interface{ isTrue() bool }:
		return o.isTrue(), nil
	}
	return true, nil
}

func (vm *VM) eq(a, b Value) (bool, error) {
	if a == b {
		return a.ref != Object(tFloat) || a.f() == a.f(), nil
	}
	switch x := a.ref.(type) {
	case *Str:
		if y, ok := b.ref.(*Str); ok {
			if len(x.s) != len(y.s) {
				return false, nil
			}
			vm.work(len(x.s) / 256)
			return x.s == y.s, nil
		}
	case *intTag, *boolTag, *floatTag, *BigInt:
		if isNumber(b) {
			return numCmp(a, b) == 0, nil
		}
	case *List:
		if y, ok := b.ref.(*List); ok {
			return vm.eqSeq(x.items, y.items)
		}
	case *Tuple:
		if y, ok := b.ref.(*Tuple); ok {
			return vm.eqSeq(x.items, y.items)
		}
	case *Dict:
		if y, ok := b.ref.(*Dict); ok {
			return vm.eqDict(x, y)
		}
	case *Set:
		if y, ok := b.ref.(*Set); ok {
			if x.d.live != y.d.live {
				return false, nil
			}
			return vm.subset(x, y)
		}
		if _, ok := b.ref.(*dictView); ok {
			return vm.eq(b, a)
		}
	case *dictView:
		if y, ok := b.ref.(*dictView); ok && x.kind != viewValues && y.kind != viewValues {
			p, err := vm.toSet(a)
			if err != nil {
				return false, err
			}
			q, err := vm.toSet(b)
			if err != nil {
				return false, err
			}
			return vm.eq(obj(p), obj(q))
		}
		if y, ok := b.ref.(*Set); ok && x.kind != viewValues {
			p, err := vm.toSet(a)
			if err != nil {
				return false, err
			}
			return vm.eq(obj(p), obj(y))
		}
	case *Bytes:
		if y, ok := b.ref.(*Bytes); ok {
			return string(x.b) == string(y.b), nil
		}
	case *Range:
		if y, ok := b.ref.(*Range); ok {
			return x.n == y.n && (x.n == 0 || x.start == y.start && (x.n == 1 || x.step == y.step)), nil
		}
	case *Slice:
		if y, ok := b.ref.(*Slice); ok {
			return vm.eqSeq([]Value{x.lo, x.hi, x.step}, []Value{y.lo, y.hi, y.step})
		}
	case *Bound:
		if y, ok := b.ref.(*Bound); ok {
			return x.fn == y.fn && x.self == y.self, nil
		}
	case *Deque:
		if y, ok := b.ref.(*Deque); ok {
			return vm.eqSeq(x.values(), y.values())
		}
	case comparer:
		if c, ok := x.compareTo(vm, b); ok {
			return c == 0, nil
		}
	case *Decimal:
		if _, ok := b.ref.(*Instance); !ok {
			return vm.eqDecimal(a, b)
		}
	case *Instance:
		return vm.eqInstance(a, b)
	}
	switch b.ref.(type) {
	case *Instance:
		return vm.eqInstance(b, a)
	case *Decimal:
		return vm.eqDecimal(a, b)
	}
	return false, nil
}

// comparer is implemented by native objects with an order or equality.
// The result 2 means "unequal and unordered".
type comparer interface {
	compareTo(vm *VM, b Value) (int, bool)
}

func (vm *VM) eqInstance(a, b Value) (bool, error) {
	v, err := vm.richInstance(syntax.Eq, a, b)
	if err != nil || v.ref == Object(tNotImpl) {
		return false, err
	}
	return vm.truth(v)
}

func (vm *VM) eqSeq(a, b []Value) (bool, error) {
	if len(a) != len(b) {
		return false, nil
	}
	if err := vm.enter(); err != nil {
		return false, err
	}
	defer vm.leave()
	for i := range a {
		if i >= len(b) {
			return false, nil
		}
		if a[i] == b[i] {
			continue
		}
		if err := vm.tick(); err != nil {
			return false, err
		}
		if ok, err := vm.eq(a[i], b[i]); !ok || err != nil {
			return false, err
		}
	}
	return true, nil
}

func (vm *VM) eqDict(a, b *Dict) (bool, error) {
	if a.live != b.live {
		return false, nil
	}
	if err := vm.enter(); err != nil {
		return false, err
	}
	defer vm.leave()
	for i := 0; i < len(a.ents); i++ {
		e := a.ents[i]
		if e.k.ref == nil {
			continue
		}
		if err := vm.tick(); err != nil {
			return false, err
		}
		j, err := b.find(vm, e.k, e.h)
		if err != nil || j < 0 {
			return false, err
		}
		if v := b.ents[j].v; v != e.v {
			if ok, err := vm.eq(e.v, v); !ok || err != nil {
				return false, err
			}
		}
	}
	return true, nil
}

// numCmp compares two numbers; NaN yields 2.
func numCmp(a, b Value) int {
	x, xi := a.asInt()
	y, yi := b.asInt()
	if xi && yi {
		return cmp.Compare(x, y)
	}
	_, af := a.ref.(*floatTag)
	_, bf := b.ref.(*floatTag)
	if af && bf {
		return floatCmp(a.f(), b.f())
	}
	if !af && !bf {
		return asBig(a).Cmp(asBig(b))
	}
	if bf {
		if c := numCmp(b, a); c != 2 {
			return -c
		}
		return 2
	}
	f := a.f()
	if math.IsNaN(f) {
		return 2
	}
	if math.IsInf(f, 0) {
		return int(math.Copysign(1, f))
	}
	if yi && y > -1<<53 && y < 1<<53 {
		return floatCmp(f, float64(y))
	}
	return new(big.Float).SetFloat64(f).Cmp(new(big.Float).SetInt(asBig(b)))
}

func floatCmp(x, y float64) int {
	switch {
	case x < y:
		return -1
	case x > y:
		return 1
	case x == y:
		return 0
	}
	return 2
}

var cmpNames = map[syntax.Op][2]string{syntax.Eq: {"__eq__", "__eq__"}, syntax.Ne: {"__ne__", "__ne__"}, syntax.Lt: {"__lt__", "__gt__"},
	syntax.Le: {"__le__", "__ge__"}, syntax.Gt: {"__gt__", "__lt__"}, syntax.Ge: {"__ge__", "__le__"}}

// richInstance runs the comparison protocol when an operand is an instance.
func (vm *VM) richInstance(op syntax.Op, a, b Value) (Value, error) {
	n := cmpNames[op]
	try := func(v, w Value, name string) (Value, error) {
		o, ok := v.ref.(*Instance)
		if !ok {
			return NotImpl, nil
		}
		if o.cls.data != nil {
			if r, ok, err := vm.dataCompare(op, name, o, v, w); ok || err != nil {
				return r, err
			}
		}
		if f, ok := vm.lookup(o.cls, name); ok && f.ref != Object(objectEq) && f.ref != Object(objectNe) {
			return vm.callArgs(f, v, w)
		}
		if op == syntax.Ne {
			if f, ok := vm.lookup(o.cls, "__eq__"); ok && f.ref != Object(objectEq) || o.cls.data != nil && o.cls.data.eq {
				_ = f
				r, err := vm.richInstance(syntax.Eq, v, w)
				if err != nil || r.ref == Object(tNotImpl) {
					return r, err
				}
				t, err := vm.truth(r)
				return Bool(!t), err
			}
		}
		return NotImpl, nil
	}
	ao, aok := a.ref.(*Instance)
	bo, bok := b.ref.(*Instance)
	order := []struct {
		v, w Value
		n    string
	}{{a, b, n[0]}, {b, a, n[1]}}
	if aok && bok && ao.cls != bo.cls && bo.cls.isSub(ao.cls) {
		order[0], order[1] = order[1], order[0]
	}
	for _, t := range order {
		v, err := try(t.v, t.w, t.n)
		if err != nil || v.ref != Object(tNotImpl) {
			return v, err
		}
	}
	x, y := unwrapEnum(a), unwrapEnum(b)
	if x != a || y != b {
		if aok && bok && ao.cls == bo.cls && op == syntax.Eq {
			return Bool(ao == bo), nil
		}
		return vm.compareNI(op, x, y)
	}
	return NotImpl, nil
}

func (vm *VM) compare(op syntax.Op, a, b Value) (Value, error) {
	switch op {
	case syntax.Is:
		return Bool(same(a, b)), nil
	case syntax.IsNot:
		return Bool(!same(a, b)), nil
	case syntax.In, syntax.NotIn:
		ok, err := vm.contains(b, a)
		return Bool(ok == (op == syntax.In)), err
	}
	v, err := vm.compareNI(op, a, b)
	if err != nil {
		return None, err
	}
	if v.ref == Object(tNotImpl) {
		if op == syntax.Eq || op == syntax.Ne {
			return Bool(same(a, b) == (op == syntax.Eq)), nil
		}
		return None, vm.raise(excTypeError, "'%s' not supported between instances of '%s' and '%s'", op, operandName(a), operandName(b))
	}
	return v, nil
}

func holds(op syntax.Op, c int) bool {
	switch op {
	case syntax.Eq:
		return c == 0
	case syntax.Ne:
		return c != 0
	case syntax.Lt:
		return c == -1
	case syntax.Le:
		return c == -1 || c == 0
	case syntax.Gt:
		return c == 1
	}
	return c == 1 || c == 0
}

func (vm *VM) compareNI(op syntax.Op, a, b Value) (Value, error) {
	_, ai := a.ref.(*Instance)
	_, bi := b.ref.(*Instance)
	if ai || bi {
		return vm.richInstance(op, a, b)
	}
	_, ad := a.ref.(*Decimal)
	_, bd := b.ref.(*Decimal)
	if ad || bd {
		return vm.decCompare(op, a, b)
	}
	if op == syntax.Eq || op == syntax.Ne {
		ok, err := vm.eq(a, b)
		return Bool(ok == (op == syntax.Eq)), err
	}
	switch x := a.ref.(type) {
	case *intTag, *boolTag, *floatTag, *BigInt:
		if isNumber(b) {
			return Bool(holds(op, numCmp(a, b))), nil
		}
	case *Str:
		if y, ok := b.ref.(*Str); ok {
			vm.work(min(len(x.s), len(y.s)) / 256)
			return Bool(holds(op, strings.Compare(x.s, y.s))), nil
		}
	case *Bytes:
		if y, ok := b.ref.(*Bytes); ok {
			return Bool(holds(op, strings.Compare(string(x.b), string(y.b)))), nil
		}
	case *List:
		if y, ok := b.ref.(*List); ok {
			return vm.cmpSeq(op, x.items, y.items)
		}
	case *Tuple:
		if y, ok := b.ref.(*Tuple); ok {
			return vm.cmpSeq(op, x.items, y.items)
		}
	case *Deque:
		if y, ok := b.ref.(*Deque); ok {
			return vm.cmpSeq(op, x.values(), y.values())
		}
	case *Set, *dictView:
		if v, ok := a.ref.(*dictView); ok && v.kind == viewValues {
			break
		}
		if _, ok := b.ref.(*Set); !ok {
			if v, ok := b.ref.(*dictView); !ok || v.kind == viewValues {
				break
			}
		}
		p, err := vm.toSet(a)
		if err != nil {
			return None, err
		}
		q, err := vm.toSet(b)
		if err != nil {
			return None, err
		}
		if op == syntax.Gt || op == syntax.Ge {
			p, q = q, p
		}
		if (op == syntax.Lt || op == syntax.Gt) && p.d.live >= q.d.live {
			return False, nil
		}
		ok, err := vm.subset(p, q)
		return Bool(ok), err
	case comparer:
		c, ok := x.compareTo(vm, b)
		if err := vm.deferred; err != nil {
			vm.deferred = nil
			return None, err
		}
		if ok && c != 2 {
			return Bool(holds(op, c)), nil
		}
	}
	return NotImpl, nil
}

func (vm *VM) cmpSeq(op syntax.Op, a, b []Value) (Value, error) {
	if err := vm.enter(); err != nil {
		return None, err
	}
	defer vm.leave()
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] == b[i] {
			continue
		}
		if err := vm.tick(); err != nil {
			return None, err
		}
		ok, err := vm.eq(a[i], b[i])
		if err != nil {
			return None, err
		}
		if !ok {
			return vm.compare(op, a[i], b[i])
		}
	}
	return Bool(holds(op, cmp.Compare(len(a), len(b)))), nil
}

// less orders two values for sorting.
func (vm *VM) less(a, b Value) (bool, error) {
	if v, ok := fastCompare(syntax.Lt, a, b); ok {
		return v.n != 0, nil
	}
	v, err := vm.compare(syntax.Lt, a, b)
	if err != nil {
		return false, err
	}
	return vm.truth(v)
}

func (vm *VM) contains(c, x Value) (bool, error) {
	switch o := c.ref.(type) {
	case *Str:
		s, ok := unwrapEnum(x).ref.(*Str)
		if !ok {
			return false, vm.raise(excTypeError, "'in <string>' requires string as left operand, not %s", typeName(x))
		}
		if err := vm.workCheck(len(o.s) / 64); err != nil {
			return false, err
		}
		return strings.Contains(o.s, s.s), nil
	case *List:
		return vm.containsSeq(o.items, x)
	case *Tuple:
		return vm.containsSeq(o.items, x)
	case *Dict:
		_, ok, err := o.get(vm, x)
		return ok, err
	case *Set:
		if s, is := x.ref.(*Set); is && !s.frozen {
			x = obj(&Set{d: s.d, frozen: true})
		}
		_, ok, err := o.d.get(vm, x)
		return ok, err
	case *Range:
		if i, ok := x.asInt(); ok {
			if o.n == 0 || (i-o.start)%o.step != 0 {
				return false, nil
			}
			k := (i - o.start) / o.step
			return k >= 0 && k < o.n, nil
		}
		if f, ok := x.ref.(*floatTag); ok && f != nil {
			if v := x.f(); v == math.Trunc(v) && math.Abs(v) < 1<<62 {
				return vm.contains(c, Int(int64(v)))
			}
		}
		return false, nil
	case *Bytes:
		if i, ok := x.asInt(); ok {
			return strings.IndexByte(string(o.b), byte(i)) >= 0, nil
		}
		if y, ok := x.ref.(*Bytes); ok {
			return strings.Contains(string(o.b), string(y.b)), nil
		}
	case *dictView:
		if o.kind == viewKeys {
			_, ok, err := o.d.get(vm, x)
			return ok, err
		}
		if t, ok := x.ref.(*Tuple); ok && o.kind == viewItems && len(t.items) == 2 {
			v, ok, err := o.d.get(vm, t.items[0])
			if !ok || err != nil {
				return false, err
			}
			return vm.eq(v, t.items[1])
		}
	case *Instance:
		if f, ok := vm.lookup(o.cls, "__contains__"); ok {
			r, err := vm.callArgs(f, c, x)
			if err != nil {
				return false, err
			}
			return vm.truth(r)
		}
		if o.cls.mixin != nil {
			return vm.contains(unwrapEnum(c), x)
		}
		_, i := vm.lookup(o.cls, "__iter__")
		_, g := vm.lookup(o.cls, "__getitem__")
		if !i && !g {
			return false, vm.raise(excTypeError, "argument of type '%s' is not iterable", o.cls.name)
		}
	case *Class:
		if o.enum != nil {
			for _, m := range o.enum.members {
				if m == x {
					return true, nil
				}
				if v, ok := m.ref.(*Instance).getSlot("_value_"); ok {
					if eq, err := vm.eq(v, x); eq || err != nil {
						return eq, err
					}
				}
			}
			return false, nil
		}
	}
	if !vm.iterable(c) {
		return false, vm.raise(excTypeError, "argument of type '%s' is not iterable", typeName(c))
	}
	found := false
	err := vm.each(c, func(v Value) error {
		ok, err := vm.eqOrSame(v, x)
		if ok {
			found = true
			return errBreak
		}
		return err
	})
	return found, err
}

func (vm *VM) eqOrSame(a, b Value) (bool, error) {
	if a == b {
		return true, nil
	}
	return vm.eq(a, b)
}

func (vm *VM) containsSeq(s []Value, x Value) (bool, error) {
	i, err := vm.indexOf(s, x)
	return i >= 0, err
}

func (vm *VM) indexOf(s []Value, x Value) (int, error) {
	for i := range s {
		if s[i] == x {
			return i, nil
		}
		if err := vm.tick(); err != nil {
			return -1, err
		}
		if ok, err := vm.eq(s[i], x); err != nil {
			return -1, err
		} else if ok {
			return i, nil
		}
	}
	return -1, nil
}

// ---- sets ----

func (vm *VM) set() *Set {
	vm.charge(100)
	return &Set{d: table{isSet: true}}
}

func (vm *VM) setUpdate(s *Set, v Value) error {
	return vm.each(v, func(x Value) error { return s.d.set(vm, x, None) })
}

func (vm *VM) toSet(v Value) (*Set, error) {
	if s, ok := v.ref.(*Set); ok {
		return s, nil
	}
	s := vm.set()
	return s, vm.setUpdate(s, v)
}

func (vm *VM) subset(a, b *Set) (bool, error) {
	for i := 0; i < len(a.d.ents); i++ {
		e := a.d.ents[i]
		if e.k.ref == nil {
			continue
		}
		if err := vm.tick(); err != nil {
			return false, err
		}
		if j, err := b.d.find(vm, e.k, e.h); j < 0 || err != nil {
			return false, err
		}
	}
	return true, nil
}

func (vm *VM) setOp(op syntax.Op, a, b *Set) (Value, error) {
	r := vm.set()
	r.frozen = a.frozen
	switch op {
	case syntax.BitOr:
		if err := r.d.copyFrom(vm, &a.d); err != nil {
			return None, err
		}
		for i := 0; i < len(b.d.ents); i++ {
			if e := b.d.ents[i]; e.k.ref != nil {
				if err := vm.tick(); err != nil {
					return None, err
				}
				if err := r.d.setHash(vm, e.k, None, e.h); err != nil {
					return None, err
				}
			}
		}
	case syntax.BitAnd, syntax.Sub, syntax.BitXor:
		pick := func(x, y *Set, want bool) error {
			for i := 0; i < len(x.d.ents); i++ {
				e := x.d.ents[i]
				if e.k.ref == nil {
					continue
				}
				if err := vm.tick(); err != nil {
					return err
				}
				j, err := y.d.find(vm, e.k, e.h)
				if err != nil {
					return err
				}
				if (j >= 0) == want {
					if err := r.d.add(vm, e.k, None, e.h); err != nil {
						return err
					}
				}
			}
			return nil
		}
		if err := pick(a, b, op == syntax.BitAnd); err != nil {
			return None, err
		}
		if op == syntax.BitXor {
			if err := pick(b, a, false); err != nil {
				return None, err
			}
		}
	default:
		return NotImpl, nil
	}
	return obj(r), nil
}
