package vm

import (
	"math"
	"math/big"
	"strings"
	"unicode/utf8"

	"github.com/mind-vm/gpy/internal/syntax"
)

// The decimal module: Python objects around the arithmetic in decnum.go.

// decContext is decimal.Context.
type decContext struct {
	hdr
	decParams
	lower        bool // capitals=0
	flags, traps uint32
}

// signalDict is the view of the flags or traps of a context.
type signalDict struct {
	hdr
	c     *decContext
	traps bool
}

var (
	clsDecimal    = newBuiltinClass("Decimal", "decimal", clsObject)
	clsDecContext = newBuiltinClass("Context", "decimal", clsObject)
	clsSignalDict = newBuiltinClass("SignalDict", "decimal", clsObject)

	excDecimal       = decExc("DecimalException", excArithmetic)
	excDecClamped    = decExc("Clamped", excDecimal)
	excDecInvalid    = decExc("InvalidOperation", excDecimal)
	excDecSyntax     = decExc("ConversionSyntax", excDecInvalid)
	excDecDivZero    = decExc("DivisionByZero", excDecimal, excZeroDivision)
	excDecImpossible = decExc("DivisionImpossible", excDecInvalid)
	excDecUndefined  = decExc("DivisionUndefined", excDecInvalid, excZeroDivision)
	excDecInexact    = decExc("Inexact", excDecimal)
	excDecRounded    = decExc("Rounded", excDecimal)
	excDecSubnormal  = decExc("Subnormal", excDecimal)
	excDecOverflow   = decExc("Overflow", excDecInexact, excDecRounded)
	excDecUnderflow  = decExc("Underflow", excDecInexact, excDecRounded, excDecSubnormal)
	excDecFloat      = decExc("FloatOperation", excDecimal, excTypeError)
)

func decExc(name string, bases ...*Class) *Class {
	c := excClass(name, bases[0])
	c.module = "decimal"
	if len(bases) > 1 {
		c.bases = bases
		// Shared ancestors follow after all bases.
		c.mro = []*Class{c}
		for i, b := range bases {
			for _, m := range b.mro {
				later := false
				for _, o := range bases[i+1:] {
					later = later || o.isSub(m)
				}
				if !later {
					c.mro = append(c.mro, m)
				}
			}
		}
	}
	return c
}

// decSignals are the signals in the order in which the first trapped one
// determines the type of the exception.
var decSignals = []struct {
	cls  *Class
	bits uint32
}{{excDecInvalid, dAnyInvalid}, {excDecFloat, dFloat}, {excDecDivZero, dDivZero}, {excDecOverflow, dOverflow}, {excDecUnderflow, dUnderflow},
	{excDecSubnormal, dSubnormal}, {excDecInexact, dInexact}, {excDecRounded, dRounded}, {excDecClamped, dClamped}}

func (*Decimal) class() *Class      { return clsDecimal }
func (*decContext) class() *Class   { return clsDecContext }
func (*signalDict) class() *Class   { return clsSignalDict }
func (d *Decimal) trace(t *tracer)  { t.size += int64(d.c.BitLen() / 8) }
func (*decContext) trace(t *tracer) { t.size += 64 }
func (d *signalDict) trace(*tracer) {}
func (d *Decimal) isTrue() bool     { return d.special() || d.c.Sign() != 0 }
func (d *Decimal) toGo() any        { return d.text(false, true) }
func (d *signalDict) length() int   { return len(decSignals) }
func (d *signalDict) bits() *uint32 {
	if d.traps {
		return &d.c.traps
	}
	return &d.c.flags
}

func newDecContext() *decContext {
	return &decContext{decParams: decParams{prec: 28, emin: -999999, emax: 999999, round: rndHalfEven}, traps: dAnyInvalid | dDivZero | dOverflow}
}

func (vm *VM) decContext() *decContext {
	if vm.decCtx == nil {
		vm.charge(200)
		vm.decCtx = newDecContext()
	}
	return vm.decCtx
}

func (vm *VM) decimal(d *Decimal) Value {
	vm.charge(int64(96 + d.c.BitLen()/8))
	return obj(d)
}

// decDone records the conditions of an operation and raises trapped ones.
func (vm *VM) decDone(c *decContext, st uint32) error {
	c.flags |= st
	t := st & c.traps
	if t == 0 {
		return nil
	}
	var cls *Class
	var list []Value
	for _, x := range []struct {
		cls *Class
		bit uint32
	}{{excDecInvalid, dInvalid}, {excDecSyntax, dConversion}, {excDecImpossible, dImpossible}, {excDecUndefined, dUndefined}} {
		if t&x.bit != 0 {
			list = append(list, obj(x.cls))
		}
	}
	for i, x := range decSignals {
		if t&x.bits != 0 {
			if cls == nil {
				cls = x.cls
			}
			if i > 0 {
				list = append(list, obj(x.cls))
			}
		}
	}
	return vm.raiseArgs(cls, vm.list(list))
}

func (vm *VM) decRun(c *decContext, f func(s *decState) (*Decimal, error)) (Value, error) {
	if c == nil {
		c = vm.decContext()
	}
	s := decState{decParams: c.decParams, vm: vm}
	d, err := f(&s)
	if err != nil {
		return None, err
	}
	if err := vm.workCheck(d.c.BitLen()/64 + 4); err != nil {
		return None, err
	}
	if s.st != 0 {
		if err := vm.decDone(c, s.st); err != nil {
			return None, err
		}
	}
	return vm.decimal(d), nil
}

// asDecimal converts operands: decimals and integers.
func asDecimal(v Value) *Decimal {
	v = unwrapEnum(v)
	if d, ok := v.ref.(*Decimal); ok {
		return d
	}
	if b := asBig(v); b != nil {
		return decInt(b)
	}
	return nil
}

func (vm *VM) decArg(v Value) (*Decimal, error) {
	if d := asDecimal(v); d != nil {
		return d, nil
	}
	return nil, vm.raise(excTypeError, "conversion from %s to Decimal is not supported", typeName(v))
}

func decFromFloat(f float64) *Decimal {
	neg := math.Signbit(f)
	if math.IsInf(f, 0) {
		return decInfinity(neg)
	}
	if math.IsNaN(f) {
		return &Decimal{kind: decNaN, neg: neg, c: big0}
	}
	if f == 0 {
		return decNew(neg, big0, 0)
	}
	m, e := math.Frexp(math.Abs(f))
	c := big.NewInt(int64(m * (1 << 53)))
	e -= 53
	if z := int(c.TrailingZeroBits()); e < 0 {
		z = min(z, -e)
		c.Rsh(c, uint(z))
		e += z
	}
	if e >= 0 {
		return decNew(neg, c.Lsh(c, uint(e)), 0)
	}
	return decNew(neg, c.Mul(c, new(big.Int).Exp(big5, big.NewInt(int64(-e)), nil)), int64(e))
}

// newDecimal converts a value exactly. Conditions are reported to c.
func (vm *VM) newDecimal(v Value, c *decContext) (*Decimal, error) {
	if d := asDecimal(v); d != nil {
		return d, nil
	}
	v = unwrapEnum(v)
	bad := func() (*Decimal, error) {
		return &Decimal{kind: decNaN, c: big0}, vm.decDone(c, dConversion)
	}
	switch o := v.ref.(type) {
	case *Str:
		if err := vm.bigSize(len(o.s) * 3); err != nil {
			return nil, err
		}
		if err := vm.workCheck(len(o.s) / 16 * (len(o.s)/1024 + 1)); err != nil {
			return nil, err
		}
		d, ok := decParse(o.s)
		if !ok {
			return bad()
		}
		if d.kind == decFinite && !d.zero() && (d.adj() > decMax || d.e < -2*decMax) {
			return &Decimal{kind: decNaN, c: big0}, vm.decDone(c, dInvalid)
		}
		return d, nil
	case *floatTag:
		return decFromFloat(v.f()), vm.decDone(c, dFloat)
	case *Tuple, *List:
		items, _ := vm.items(v)
		if len(items) != 3 {
			return nil, vm.raise(excValueError, "argument must be a sequence of length 3")
		}
		sign, ok := items[0].asInt()
		if !ok || sign != 0 && sign != 1 {
			return nil, vm.raise(excValueError, "sign must be an integer with the value 0 or 1")
		}
		d := &Decimal{neg: sign == 1, c: big0}
		if s, ok := items[2].ref.(*Str); ok {
			switch s.s {
			case "F":
				d.kind = decInf
				return d, nil
			case "n":
				d.kind = decNaN
			case "N":
				d.kind = decSNaN
			default:
				return nil, vm.raise(excValueError, "string argument in the third position must be 'F', 'n' or 'N'")
			}
		} else if e, ok := items[2].asInt(); ok {
			d.e = e
		} else {
			return nil, vm.raise(excValueError, "exponent must be an integer")
		}
		ds, err := vm.collect(items[1])
		if err != nil {
			return nil, vm.raise(excValueError, "coefficient must be a tuple of digits")
		}
		var b strings.Builder
		for _, x := range ds.items {
			i, ok := x.asInt()
			if !ok || i < 0 || i > 9 {
				return nil, vm.raise(excValueError, "coefficient must be a tuple of digits")
			}
			b.WriteByte(byte('0' + i))
		}
		if b.Len() > 0 {
			if err := vm.bigSize(b.Len() * 4); err != nil {
				return nil, err
			}
			d.c, _ = new(big.Int).SetString(b.String(), 10)
		}
		return d, nil
	}
	return nil, vm.raise(excTypeError, "conversion from %s to Decimal is not supported", typeName(v))
}

// ---- protocols ----

func (d *Decimal) str(vm *VM) (string, error) {
	return d.text(false, !vm.decContext().lower), vm.workCheck(d.c.BitLen() / 16 * (d.c.BitLen()/4096 + 1))
}
func (d *Decimal) repr(vm *VM) (string, error) {
	s, err := d.str(vm)
	return "Decimal('" + s + "')", err
}

func (d *Decimal) hashOf() uint64 {
	switch {
	case d.kind == decInf && d.neg:
		return hashFloat(math.Inf(-1))
	case d.kind == decInf:
		return hashFloat(math.Inf(1))
	case d.special():
		return 0x7ff8
	case d.zero():
		return hashInt(0)
	}
	// Equal numbers must have equal hashes, whatever their type.
	c, e := d.c, d.e
	for r := new(big.Int); e < 0; e++ {
		q, _ := new(big.Int).QuoRem(c, bigTen, r)
		if r.Sign() != 0 {
			break
		}
		c = q
	}
	if e >= 0 && e < 5000 {
		b := new(big.Int).Mul(c, new(big.Int).Exp(bigTen, big.NewInt(e), nil))
		if d.neg {
			b.Neg(b)
		}
		if b.IsInt64() {
			return hashInt(b.Int64())
		}
		return hashBig(b)
	}
	if e < 0 && e > -1100 && c.BitLen() < 4000 {
		f, _ := new(big.Rat).SetFrac(c, new(big.Int).Exp(bigTen, big.NewInt(-e), nil)).Float64()
		if d.neg {
			f = -f
		}
		if x := decFromFloat(f); x.neg == d.neg && x.e == e && x.c.Cmp(c) == 0 {
			return hashFloat(f)
		}
	}
	for r := new(big.Int); e >= 0; e++ {
		q, _ := new(big.Int).QuoRem(c, bigTen, r)
		if r.Sign() != 0 {
			break
		}
		c = q
	}
	h := hashBig(c) ^ mix(uint64(e))
	if d.neg {
		h = mix(h)
	}
	return h
}

// decCompare compares if one operand is a Decimal.
func (vm *VM) decCompare(op syntax.Op, a, b Value) (Value, error) {
	c := vm.decContext()
	conv := func(v Value) *Decimal {
		if d := asDecimal(v); d != nil {
			return d
		}
		if _, ok := v.ref.(*floatTag); ok {
			return decFromFloat(v.f())
		}
		return nil
	}
	x, y := conv(a), conv(b)
	if x == nil || y == nil {
		return NotImpl, nil
	}
	equality := op == syntax.Eq || op == syntax.Ne
	st := uint32(0)
	if _, f := a.ref.(*floatTag); f {
		st = dFloat
	}
	if _, f := b.ref.(*floatTag); f {
		st = dFloat
	}
	if equality { // never raises for floats
		c.flags |= st
	} else if st != 0 {
		if err := vm.decDone(c, st); err != nil {
			return None, err
		}
	}
	if x.nan() || y.nan() {
		if !equality || x.kind == decSNaN || y.kind == decSNaN {
			if err := vm.decDone(c, dInvalid); err != nil {
				return None, err
			}
		}
		return Bool(op == syntax.Ne), nil
	}
	s := decState{decParams: decExact, vm: vm}
	r, err := s.cmp(x, y)
	return Bool(holds(op, r)), err
}

func (vm *VM) eqDecimal(a, b Value) (bool, error) {
	v, err := vm.decCompare(syntax.Eq, a, b)
	return err == nil && v.ref != Object(tNotImpl) && v.n != 0, err
}

func (d *Decimal) binary(vm *VM, op syntax.Op, other Value, rev bool) (Value, error) {
	o := asDecimal(other)
	if o == nil {
		return NotImpl, nil
	}
	a, b := d, o
	if rev {
		a, b = o, d
	}
	f := map[syntax.Op]func(*decState, *Decimal, *Decimal) (*Decimal, error){syntax.Add: (*decState).add, syntax.Sub: (*decState).sub,
		syntax.Mul: (*decState).mul, syntax.Div: (*decState).quo, syntax.FloorDiv: (*decState).floorDiv, syntax.Mod: (*decState).rem, syntax.Pow: (*decState).pow}[op]
	if f == nil {
		return NotImpl, nil
	}
	return vm.decRun(nil, func(s *decState) (*Decimal, error) { return f(s, a, b) })
}

func (vm *VM) decUnary(op syntax.Op, d *Decimal) (Value, error) {
	return vm.decRun(nil, func(s *decState) (*Decimal, error) {
		if op == syntax.Neg {
			return s.minus(d)
		}
		return s.plus(d)
	})
}

// decToInt rounds to an integer.
func (vm *VM) decToInt(d *Decimal, mode decRound) (Value, error) {
	switch {
	case d.nan():
		return None, vm.raise(excValueError, "cannot convert NaN to integer")
	case d.kind == decInf:
		return None, vm.raise(excOverflow, "cannot convert Infinity to integer")
	}
	s := decState{decParams: decExact, vm: vm}
	r, _, err := s.rescale(d, 0, mode)
	if err != nil {
		return None, err
	}
	c := new(big.Int).Set(r.c)
	if d.neg {
		c.Neg(c)
	}
	return vm.bigInt(c), nil
}

func (vm *VM) decToFloat(d *Decimal) (float64, error) {
	if d.kind == decSNaN {
		return 0, vm.raise(excValueError, "cannot convert signaling NaN to float")
	}
	if d.kind == decNaN {
		return math.NaN(), nil
	}
	v, err := vm.parseFloat(d.text(false, true))
	return v.f(), err
}

func (d *Decimal) format(vm *VM, spec string) (string, error) {
	c := vm.decContext()
	f, err := vm.parseSpec(spec, "Decimal")
	if i := strings.IndexAny(spec, "<>=^"); err == nil && f.zero && (i == 0 || i > 0 && utf8.RuneCountInString(spec[:i]) == 1) {
		err = vm.raise(excValueError, "") // both alignment and zero padding
	}
	if err != nil {
		if vm.isExc(err, excValueError) {
			return "", vm.raise(excValueError, "invalid format string")
		}
		return "", err
	}
	if f.typ == 'n' {
		f.typ = 'g'
	}
	if f.typ == 0 {
		f.typ = 'G'
		if c.lower {
			f.typ = 'g'
		}
		if f.prec < 0 && f.sep == 0 && !f.zero && !f.alt && !f.z { // str() with sign and padding
			s, err := d.withSign(false).str(vm)
			if err != nil {
				return "", err
			}
			return vm.number(d.neg, "", s, "", f, 3)
		}
	}
	if strings.IndexByte("eEfFgG%", f.typ) < 0 {
		return "", vm.raise(excValueError, "invalid format string")
	}
	if d.special() {
		s := d.specialText()
		if f.typ == '%' {
			s += "%"
		}
		f.sep = 0
		if f.fill == '0' && f.zero {
			f.fill = ' '
			f.align = '>'
		}
		return vm.number(d.neg, "", s, "", f, 3)
	}
	if f.typ == '%' {
		d = decNew(d.neg, d.c, d.e+2)
	}
	fixed := f.typ == 'f' || f.typ == 'F' || f.typ == '%'
	s := decState{decParams: c.decParams, vm: vm}
	round := func(n int64) error { // to n digits
		if k := digits(d.c) - n; k > 0 && !d.zero() {
			q, _, err := s.drop(d.c, k, d.neg, s.round)
			if err != nil {
				return err
			}
			e := d.e + k
			if digits(q) > n {
				q, e = new(big.Int).Quo(q, bigTen), e+1
			}
			d = decNew(d.neg, q, e)
		}
		return nil
	}
	if err := vm.reserve(int64(max(f.prec, 0)) * 2); err != nil {
		return "", err
	}
	if f.prec >= 0 {
		switch {
		case fixed:
			if d, _, err = s.rescale(d, int64(-f.prec), s.round); err != nil {
				return "", err
			}
		case f.typ == 'e' || f.typ == 'E':
			if err = round(int64(f.prec) + 1); err == nil && !d.zero() {
				if k := int64(f.prec) + 1 - digits(d.c); k > 0 {
					d, _, err = s.rescale(d, d.e-k, s.round)
				}
			}
		default:
			err = round(int64(max(f.prec, 1)))
		}
		if err != nil {
			return "", err
		}
	}
	if d.zero() && d.e > 0 && fixed {
		d = decNew(d.neg, big0, 0)
	}
	neg := d.neg
	if f.z && d.zero() {
		neg = false
	}
	if err := vm.workCheck(d.c.BitLen() / 16 * (d.c.BitLen()/4096 + 1)); err != nil {
		return "", err
	}
	text := d.c.String()
	left := d.e + int64(len(text))
	dot := int64(1)
	switch {
	case f.typ == 'e' || f.typ == 'E':
		if d.zero() && f.prec >= 0 {
			dot = int64(1 - f.prec)
		}
	case fixed, d.e <= 0 && left > -6:
		dot = left
	}
	if n := max(dot, -dot); n > 1<<20 {
		if err := vm.reserve(n); err != nil {
			return "", err
		}
	}
	whole, frac := splitAt(text, dot)
	if frac != "" || f.alt {
		frac = "." + frac
	}
	if e := left - dot; e != 0 || f.typ == 'e' || f.typ == 'E' {
		ch := "E"
		if f.typ == 'e' || f.typ == 'g' {
			ch = "e"
		}
		frac += ch + signed(e)
	}
	if f.typ == '%' {
		frac += "%"
	}
	if f.align == '=' && f.fill == '0' && !f.zero { // the fill is not grouped
		whole, f.sep = group(whole, f.sep, 3), 0
	}
	return vm.number(neg, "", whole, frac, f, 3)
}

// ---- contexts ----

func (c *decContext) repr(vm *VM) (string, error) {
	list := func(bits uint32) string {
		var s []string
		for _, x := range decSignals {
			if bits&x.bits != 0 {
				s = append(s, x.cls.name)
			}
		}
		return "[" + strings.Join(s, ", ") + "]"
	}
	i := func(n int64) string { return big.NewInt(n).String() }
	b := func(b bool) string {
		if b {
			return "1"
		}
		return "0"
	}
	return "Context(prec=" + i(c.prec) + ", rounding=" + decRoundNames[c.round] + ", Emin=" + i(c.emin) + ", Emax=" + i(c.emax) + ", capitals=" + b(!c.lower) +
		", clamp=" + b(c.clamp) + ", flags=" + list(c.flags) + ", traps=" + list(c.traps) + ")", nil
}

func (c *decContext) attr(vm *VM, n string) (Value, bool, error) {
	switch n {
	case "prec":
		return Int(c.prec), true, nil
	case "Emin":
		return Int(c.emin), true, nil
	case "Emax":
		return Int(c.emax), true, nil
	case "rounding":
		return vm.str(decRoundNames[c.round]), true, nil
	case "capitals":
		return Int(int64(Bool(!c.lower).n)), true, nil
	case "clamp":
		return Int(int64(Bool(c.clamp).n)), true, nil
	case "flags", "traps":
		vm.charge(48)
		return obj(&signalDict{c: c, traps: n == "traps"}), true, nil
	}
	return Value{}, false, nil
}

func (vm *VM) decRounding(v Value) (decRound, error) {
	if s, ok := v.ref.(*Str); ok {
		if i := indexStr(decRoundNames, s.s); i >= 0 {
			return decRound(i), nil
		}
	}
	return 0, vm.raise(excTypeError, "valid values for rounding are:\n  [ROUND_CEILING, ROUND_FLOOR, ROUND_UP, ROUND_DOWN,\n   ROUND_HALF_UP, ROUND_HALF_DOWN, ROUND_HALF_EVEN,\n   ROUND_05UP]")
}

func (vm *VM) decSignal(v Value) (uint32, error) {
	for _, s := range decSignals {
		if v.ref == Object(s.cls) {
			return s.bits, nil
		}
	}
	return 0, vm.raise(excKeyError, "invalid error flag")
}

func (c *decContext) setAttr(vm *VM, n string, v Value) error {
	num := func(lo, hi int64, what string) (int64, error) {
		if !isIntLike(v) {
			return 0, vm.raise(excTypeError, "integer argument expected, got %s", typeName(v))
		}
		i, ok := v.asInt()
		if !ok || i < lo || i > hi {
			return 0, vm.raise(excValueError, "valid range for %s", what)
		}
		return i, nil
	}
	var err error
	var i int64
	switch n {
	case "prec":
		if i, err = num(1, decMax, "prec is [1, MAX_PREC]"); err == nil {
			c.prec = i
		}
	case "Emin":
		if i, err = num(-decMax, 0, "Emin is [MIN_EMIN, 0]"); err == nil {
			c.emin = i
		}
	case "Emax":
		if i, err = num(0, decMax, "Emax is [0, MAX_EMAX]"); err == nil {
			c.emax = i
		}
	case "capitals":
		if i, err = num(0, 1, "capitals is [0, 1]"); err == nil {
			c.lower = i == 0
		}
	case "clamp":
		if i, err = num(0, 1, "clamp is [0, 1]"); err == nil {
			c.clamp = i == 1
		}
	case "rounding":
		var r decRound
		if r, err = vm.decRounding(v); err == nil {
			c.round = r
		}
	case "flags", "traps":
		bits := uint32(0)
		add := func(k Value) error {
			b, err := vm.decSignal(k)
			bits |= b
			return err
		}
		switch o := v.ref.(type) {
		case *signalDict:
			bits = *o.bits()
		case *Dict:
			for _, e := range o.ents {
				if e.k.ref == nil {
					continue
				}
				t, err := vm.truth(e.v)
				if err != nil {
					return err
				}
				if t {
					if err := add(e.k); err != nil {
						return err
					}
				}
			}
		default:
			if err := vm.each(v, add); err != nil {
				return err
			}
		}
		if n == "flags" {
			c.flags = bits
		} else {
			c.traps = bits
		}
	default:
		return vm.raise(excAttributeError, "'decimal.Context' object has no attribute '%s'", n)
	}
	return err
}

func (d *signalDict) getItem(vm *VM, k Value) (Value, error) {
	b, err := vm.decSignal(k)
	return Bool(*d.bits()&b != 0), err
}
func (d *signalDict) setItem(vm *VM, k, v Value) error {
	if v.ref == nil {
		return vm.raise(excValueError, "signal keys cannot be deleted")
	}
	b, err := vm.decSignal(k)
	if err != nil {
		return err
	}
	t, err := vm.truth(v)
	*d.bits() &^= b
	if t {
		*d.bits() |= b
	}
	return err
}
func (d *signalDict) dict(vm *VM) (*Dict, error) {
	o := vm.dict()
	for _, s := range decSignals {
		if err := o.set(vm, obj(s.cls), Bool(*d.bits()&s.bits != 0)); err != nil {
			return nil, err
		}
	}
	return o, nil
}
func (d *signalDict) iterate(vm *VM) Value {
	i := 0
	return vm.funcIter(clsIterator, []Value{obj(d)}, func(vm *VM) (Value, bool, error) {
		if i >= len(decSignals) {
			return Value{}, false, nil
		}
		i++
		return obj(decSignals[i-1].cls), true, nil
	})
}
func (d *signalDict) repr(vm *VM) (string, error) {
	o, err := d.dict(vm)
	if err != nil {
		return "", err
	}
	return vm.repr(obj(o))
}
func (d *signalDict) compareTo(vm *VM, b Value) (int, bool) {
	if o, ok := b.ref.(*signalDict); ok && *o.bits() == *d.bits() {
		return 0, true
	}
	return 2, true
}

// totalCmp is the total ordering, which also covers special values.
func (s *decState) totalCmp(a, b *Decimal) (int, error) {
	if a.neg != b.neg {
		if a.neg {
			return -1, nil
		}
		return 1, nil
	}
	sign := 1
	if a.neg {
		sign = -1
	}
	if a.nan() || b.nan() {
		rank := map[decKind]int{decFinite: 0, decInf: 0, decSNaN: 1, decNaN: 2}
		if d := rank[a.kind] - rank[b.kind]; d != 0 {
			return sign * sgn(d), nil
		}
		return sign * a.c.Cmp(b.c), nil
	}
	c, err := s.cmp(a, b)
	if c != 0 || err != nil {
		return c, err
	}
	return sign * sgn(boolInt(a.e > b.e)-boolInt(a.e < b.e)), nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// extreme implements max and min.
func (s *decState) extreme(a, b *Decimal, want int, mag bool) (*Decimal, error) {
	if a.nan() || b.nan() {
		if a.kind == decNaN && !b.nan() {
			return s.fix(b)
		}
		if b.kind == decNaN && !a.nan() {
			return s.fix(a)
		}
		return s.checkNaN(a, b), nil
	}
	x, y := a, b
	if mag {
		x, y = a.withSign(false), b.withSign(false)
	}
	c, err := s.cmp(x, y)
	if err != nil {
		return nil, err
	}
	if c == 0 {
		if c, err = s.totalCmp(a, b); err != nil {
			return nil, err
		}
	}
	if c == want {
		return s.fix(a)
	}
	return s.fix(b)
}

func (s *decState) next(a *Decimal, up bool) (*Decimal, error) {
	if n := s.checkNaN(a); n != nil {
		return n, nil
	}
	if a.kind == decInf {
		if a.neg != up {
			return a, nil
		}
		p, err := s.pow10(s.prec)
		if err != nil {
			return nil, err
		}
		return decNew(a.neg, new(big.Int).Sub(p, big1), s.etop()), nil
	}
	t := *s
	t.round = rndFloor
	if up {
		t.round = rndCeiling
	}
	d, err := t.fix(a)
	if err != nil {
		return nil, err
	}
	if c, err := t.cmp(a, d); err != nil || c != 0 {
		return d, err
	}
	return t.add(a, decNew(!up, big1, s.etiny()-1))
}

func (s *decState) toward(a, b *Decimal) (*Decimal, error) {
	if n := s.checkNaN(a, b); n != nil {
		return n, nil
	}
	c, err := s.cmp(a, b)
	if err != nil {
		return nil, err
	}
	if c == 0 {
		return a.withSign(b.neg), nil
	}
	d, err := s.next(a, c < 0)
	if err != nil {
		return nil, err
	}
	if d.kind == decInf {
		s.st |= dOverflow | dInexact | dRounded
	} else if d.adj() < s.emin {
		s.st |= dUnderflow | dSubnormal | dInexact | dRounded
		if d.zero() {
			s.st |= dClamped
		}
	}
	return d, nil
}

// shift moves the digits of the coefficient, within the precision.
func (s *decState) shift(a, b *Decimal, rotate bool) (*Decimal, error) {
	if n := s.checkNaN(a, b); n != nil {
		return n, nil
	}
	n, err := int64(-1), error(nil)
	if s.integral(b) && b.e == 0 {
		n, err = s.toInt64(b)
	}
	if err != nil {
		return nil, err
	}
	if n < 0 || n > s.prec {
		return s.invalid(dInvalid), nil
	}
	if a.kind == decInf {
		return a, nil
	}
	mod, err := s.pow10(s.prec)
	if err != nil {
		return nil, err
	}
	c := new(big.Int).Rem(a.c, mod)
	if rotate && b.neg {
		n = s.prec - n
	}
	p, err := s.pow10(n)
	if err != nil {
		return nil, err
	}
	if b.neg && !rotate {
		return decNew(a.neg, c.Quo(c, p), a.e), nil
	}
	if err := s.cost(c, p); err != nil {
		return nil, err
	}
	hi, lo := c.QuoRem(c.Mul(c, p), mod, new(big.Int))
	if rotate {
		lo.Add(lo, hi)
	}
	return decNew(a.neg, lo, a.e), nil
}

func (s *decState) scaleb(a, b *Decimal) (*Decimal, error) {
	if n := s.checkNaN(a, b); n != nil {
		return n, nil
	}
	if !s.integral(b) || b.e != 0 {
		return s.invalid(dInvalid), nil
	}
	n, err := s.toInt64(b)
	if err != nil {
		return nil, err
	}
	if n < 0 || n > 2*(s.emax+s.prec) {
		return s.invalid(dInvalid), nil
	}
	if a.kind == decInf {
		return a, nil
	}
	if b.neg {
		n = -n
	}
	return s.fix(decNew(a.neg, a.c, a.e+n))
}

func (s *decState) logb(a *Decimal) (*Decimal, error) {
	if n := s.checkNaN(a); n != nil {
		return n, nil
	}
	switch {
	case a.kind == decInf:
		return decInfinity(false), nil
	case a.zero():
		s.st |= dDivZero
		return decInfinity(true), nil
	}
	return s.fix(decInt(big.NewInt(a.adj())))
}

func (s *decState) compare(a, b *Decimal, signal bool) (*Decimal, error) {
	if a.nan() || b.nan() {
		if signal {
			s.st |= dInvalid
		}
		return s.checkNaN(a, b), nil
	}
	c, err := s.cmp(a, b)
	return decInt(big.NewInt(int64(c))), err
}

// powMod is pow(a, b, m) for integral decimals.
func (s *decState) powMod(a, b, m *Decimal) (*Decimal, error) {
	if n := s.checkNaN(a, b, m); n != nil {
		return n, nil
	}
	if !s.integral(a) || !s.integral(b) || !s.integral(m) || b.neg || m.zero() || a.zero() && b.zero() || m.adj() >= s.prec {
		return s.invalid(dInvalid), nil
	}
	var v [3]Value
	for i, d := range []*Decimal{a.withSign(false), b, m.withSign(false)} {
		x, err := s.vm.decToInt(d, rndDown)
		if err != nil {
			return nil, err
		}
		v[i] = x
	}
	r, err := s.vm.powMod(v[0], v[1], v[2])
	if err != nil {
		return nil, err
	}
	d := decInt(asBig(r))
	d.neg = a.neg && asBig(v[1]).Bit(0) == 1
	return d, nil
}

func (s *decState) class(a *Decimal) string {
	sign := "+"
	if a.neg {
		sign = "-"
	}
	switch {
	case a.nan():
		return a.withSign(false).textKind()
	case a.kind == decInf:
		return sign + "Infinity"
	case a.zero():
		return sign + "Zero"
	case a.adj() < s.emin:
		return sign + "Subnormal"
	}
	return sign + "Normal"
}

func (d *Decimal) textKind() string {
	if d.kind == decSNaN {
		return "sNaN"
	}
	return "NaN"
}

func init() {
	clsDecimal.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("Decimal", a, kw, &p, 0, "value", "context"); err != nil {
			return None, err
		}
		c, err := vm.decCtxArg(p[1])
		if err != nil {
			return None, err
		}
		if p[0].ref == nil {
			return vm.decimal(decNew(false, big0, 0)), nil
		}
		d, err := vm.newDecimal(p[0], c)
		if err != nil {
			return None, err
		}
		return vm.decimal(d), nil
	}
	ctxOf := func(vm *VM, v Value) (*decContext, error) { return vm.decCtxArg(v) }

	// Operations that exist as methods of Decimal and of Context.
	type opFn func(s *decState, a []*Decimal) (*Decimal, error)
	un := func(f func(*decState, *Decimal) (*Decimal, error)) opFn {
		return func(s *decState, a []*Decimal) (*Decimal, error) { return f(s, a[0]) }
	}
	bin := func(f func(*decState, *Decimal, *Decimal) (*Decimal, error)) opFn {
		return func(s *decState, a []*Decimal) (*Decimal, error) { return f(s, a[0], a[1]) }
	}
	extreme := func(want int, mag bool) opFn {
		return func(s *decState, a []*Decimal) (*Decimal, error) { return s.extreme(a[0], a[1], want, mag) }
	}
	total := func(mag bool) opFn {
		return func(s *decState, a []*Decimal) (*Decimal, error) {
			x, y := a[0], a[1]
			if mag {
				x, y = x.withSign(false), y.withSign(false)
			}
			c, err := s.totalCmp(x, y)
			return decInt(big.NewInt(int64(c))), err
		}
	}
	both := []struct {
		name string
		n    int
		f    opFn
	}{
		{"compare", 2, func(s *decState, a []*Decimal) (*Decimal, error) { return s.compare(a[0], a[1], false) }},
		{"compare_signal", 2, func(s *decState, a []*Decimal) (*Decimal, error) { return s.compare(a[0], a[1], true) }},
		{"compare_total", 2, total(false)}, {"compare_total_mag", 2, total(true)},
		{"exp", 1, un((*decState).exp)}, {"ln", 1, un((*decState).ln)}, {"log10", 1, un((*decState).log10)}, {"logb", 1, un((*decState).logb)},
		{"sqrt", 1, un((*decState).sqrt)}, {"normalize", 1, un((*decState).normalize)},
		{"fma", 3, func(s *decState, a []*Decimal) (*Decimal, error) { return s.fma(a[0], a[1], a[2]) }},
		{"max", 2, extreme(1, false)}, {"min", 2, extreme(-1, false)}, {"max_mag", 2, extreme(1, true)}, {"min_mag", 2, extreme(-1, true)},
		{"next_plus", 1, func(s *decState, a []*Decimal) (*Decimal, error) { return s.next(a[0], true) }},
		{"next_minus", 1, func(s *decState, a []*Decimal) (*Decimal, error) { return s.next(a[0], false) }},
		{"next_toward", 2, bin((*decState).toward)}, {"remainder_near", 2, bin((*decState).remNear)}, {"scaleb", 2, bin((*decState).scaleb)},
		{"shift", 2, func(s *decState, a []*Decimal) (*Decimal, error) { return s.shift(a[0], a[1], false) }},
		{"rotate", 2, func(s *decState, a []*Decimal) (*Decimal, error) { return s.shift(a[0], a[1], true) }},
	}
	onlyCtx := []struct {
		name string
		n    int
		f    opFn
	}{
		{"add", 2, bin((*decState).add)}, {"subtract", 2, bin((*decState).sub)}, {"multiply", 2, bin((*decState).mul)}, {"divide", 2, bin((*decState).quo)},
		{"divide_int", 2, bin((*decState).floorDiv)}, {"remainder", 2, bin((*decState).rem)},
		{"abs", 1, un((*decState).abs)}, {"plus", 1, un((*decState).plus)}, {"minus", 1, un((*decState).minus)},
		{"quantize", 2, func(s *decState, a []*Decimal) (*Decimal, error) { return s.quantize(a[0], a[1], s.round) }},
		{"to_integral_exact", 1, func(s *decState, a []*Decimal) (*Decimal, error) { return s.toIntegral(a[0], s.round, true) }},
		{"to_integral_value", 1, func(s *decState, a []*Decimal) (*Decimal, error) { return s.toIntegral(a[0], s.round, false) }},
	}
	decs := func(vm *VM, name string, n int, a []Value) ([]*Decimal, error) {
		if len(a) != n {
			return nil, vm.raise(excTypeError, "%s() takes exactly %d argument%s (%d given)", name, n, plural(n), len(a))
		}
		out := make([]*Decimal, n)
		for i, v := range a {
			d, err := vm.decArg(v)
			if err != nil {
				return nil, err
			}
			out[i] = d
		}
		return out, nil
	}
	dm, cm := map[string]NativeFn{}, map[string]NativeFn{}
	names := []string{"other", "third"}
	for i, o := range append(both, onlyCtx...) {
		cm[o.name] = func(vm *VM, a []Value, kw KW) (Value, error) {
			x, err := decs(vm, o.name, o.n, append(append([]Value{}, a[1:]...), kw.vals...))
			if err != nil {
				return None, err
			}
			return vm.decRun(a[0].ref.(*decContext), func(s *decState) (*Decimal, error) { return o.f(s, x) })
		}
		if i >= len(both) {
			continue
		}
		dm[o.name] = func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse(o.name, a[1:], kw, &p, o.n-1, append(append([]string{}, names[:o.n-1]...), "context")...); err != nil {
				return None, err
			}
			c, err := ctxOf(vm, p[o.n-1])
			if err != nil {
				return None, err
			}
			x, err := decs(vm, o.name, o.n, append([]Value{a[0]}, p[:o.n-1]...))
			if err != nil {
				return None, err
			}
			return vm.decRun(c, func(s *decState) (*Decimal, error) { return o.f(s, x) })
		}
	}
	self := func(a []Value) *Decimal { return a[0].ref.(*Decimal) }
	rounding := func(name string, first bool, f func(s *decState, a, b *Decimal, r decRound) (*Decimal, error)) {
		dm[name] = func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			var err error
			b := decNew(false, big0, 0)
			if first {
				err = vm.parse(name, a[1:], kw, &p, 1, "exp", "rounding", "context")
				if err == nil {
					b, err = vm.decArg(p[0])
				}
			} else {
				err = vm.parse(name, a[1:], kw, &p, 0, "rounding", "context")
				p[1], p[2] = p[0], p[1]
			}
			if err != nil {
				return None, err
			}
			c, err := ctxOf(vm, p[2])
			if err != nil {
				return None, err
			}
			r := c.round
			if p[1].ref != nil && !p[1].isNone() {
				if r, err = vm.decRounding(p[1]); err != nil {
					return None, err
				}
			}
			return vm.decRun(c, func(s *decState) (*Decimal, error) { return f(s, self(a), b, r) })
		}
	}
	rounding("quantize", true, func(s *decState, a, b *Decimal, r decRound) (*Decimal, error) { return s.quantize(a, b, r) })
	integral := func(exact bool) func(s *decState, a, b *Decimal, r decRound) (*Decimal, error) {
		return func(s *decState, a, _ *Decimal, r decRound) (*Decimal, error) { return s.toIntegral(a, r, exact) }
	}
	rounding("to_integral_exact", false, integral(true))
	rounding("to_integral_value", false, integral(false))
	rounding("to_integral", false, integral(false))

	pred := func(name string, f func(s *decState, d *Decimal) bool) {
		dm[name] = func(vm *VM, a []Value, kw KW) (Value, error) {
			s := decState{decParams: vm.decContext().decParams, vm: vm}
			return Bool(f(&s, self(a))), nil
		}
		cm[name] = func(vm *VM, a []Value, kw KW) (Value, error) {
			x, err := decs(vm, name, 1, a[1:])
			if err != nil {
				return None, err
			}
			s := decState{decParams: a[0].ref.(*decContext).decParams, vm: vm}
			return Bool(f(&s, x[0])), nil
		}
	}
	pred("is_nan", func(_ *decState, d *Decimal) bool { return d.nan() })
	pred("is_qnan", func(_ *decState, d *Decimal) bool { return d.kind == decNaN })
	pred("is_snan", func(_ *decState, d *Decimal) bool { return d.kind == decSNaN })
	pred("is_infinite", func(_ *decState, d *Decimal) bool { return d.kind == decInf })
	pred("is_finite", func(_ *decState, d *Decimal) bool { return !d.special() })
	pred("is_signed", func(_ *decState, d *Decimal) bool { return d.neg })
	pred("is_zero", func(_ *decState, d *Decimal) bool { return d.zero() })
	pred("is_canonical", func(_ *decState, d *Decimal) bool { return true })
	pred("is_normal", func(s *decState, d *Decimal) bool { return d.isTrue() && !d.special() && d.adj() >= s.emin })
	pred("is_subnormal", func(s *decState, d *Decimal) bool { return d.isTrue() && !d.special() && d.adj() < s.emin })

	plain := func(name string, f func(vm *VM, d *Decimal) (Value, error)) {
		dm[name] = func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) != 1 {
				return None, vm.raise(excTypeError, "Decimal.%s() takes no arguments (%d given)", name, len(a)-1)
			}
			return f(vm, self(a))
		}
	}
	plain("adjusted", func(vm *VM, d *Decimal) (Value, error) {
		if d.special() {
			return Int(0), nil
		}
		return Int(d.adj()), nil
	})
	plain("conjugate", func(vm *VM, d *Decimal) (Value, error) { return obj(d), nil })
	plain("canonical", func(vm *VM, d *Decimal) (Value, error) { return obj(d), nil })
	plain("copy_abs", func(vm *VM, d *Decimal) (Value, error) { return vm.decimal(d.withSign(false)), nil })
	plain("copy_negate", func(vm *VM, d *Decimal) (Value, error) { return vm.decimal(d.withSign(!d.neg)), nil })
	plain("radix", func(vm *VM, d *Decimal) (Value, error) { return vm.decimal(decInt(bigTen)), nil })
	plain("as_tuple", func(vm *VM, d *Decimal) (Value, error) {
		s := d.c.String()
		if d.kind == decInf || d.nan() && d.c.Sign() == 0 {
			s = strings.Repeat("0", boolInt(d.kind == decInf))
		}
		if err := vm.reserve(int64(24 * len(s))); err != nil {
			return None, err
		}
		ds := make([]Value, len(s))
		for i := range ds {
			ds[i] = Int(int64(s[i] - '0'))
		}
		e := Int(d.e)
		if d.special() {
			e = vm.str(map[decKind]string{decInf: "F", decNaN: "n", decSNaN: "N"}[d.kind])
		}
		key := "decimal.DecimalTuple"
		cls, ok := vm.interned[key]
		if !ok {
			c, err := vm.namedTuple("DecimalTuple", "decimal", []string{"sign", "digits", "exponent"}, nil)
			if err != nil {
				return None, err
			}
			cls = obj(c)
			vm.intern(key, cls)
		}
		return vm.callArgs(cls, Int(int64(boolInt(d.neg))), vm.tuple(ds), e)
	})
	plain("as_integer_ratio", func(vm *VM, d *Decimal) (Value, error) {
		if d.nan() {
			return None, vm.raise(excValueError, "cannot convert NaN to integer ratio")
		}
		if d.special() {
			return None, vm.raise(excOverflow, "cannot convert Infinity to integer ratio")
		}
		s := decState{decParams: decExact, vm: vm}
		p, err := s.pow10(max(d.e, -d.e))
		if err != nil {
			return None, err
		}
		n, m := new(big.Int).Set(d.c), big.NewInt(1)
		if d.e >= 0 {
			n.Mul(n, p)
		} else {
			if err := s.cost(n, p); err != nil {
				return None, err
			}
			g := new(big.Int).GCD(nil, nil, n, p)
			n.Quo(n, g)
			m.Quo(p, g)
		}
		if d.neg {
			n.Neg(n)
		}
		return vm.tupleOf(vm.bigInt(n), vm.bigInt(m)), nil
	})
	dm["copy_sign"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		x, err := decs(vm, "copy_sign", 2, a[:min(len(a), 2)])
		if err != nil {
			return None, err
		}
		return vm.decimal(x[0].withSign(x[1].neg)), nil
	}
	dm["same_quantum"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		x, err := decs(vm, "same_quantum", 2, a[:min(len(a), 2)])
		if err != nil {
			return None, err
		}
		if x[0].special() || x[1].special() {
			return Bool(x[0].nan() && x[1].nan() || x[0].kind == decInf && x[1].kind == decInf), nil
		}
		return Bool(x[0].e == x[1].e), nil
	}
	dm["number_class"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		s := decState{decParams: vm.decContext().decParams, vm: vm}
		return vm.str(s.class(self(a))), nil
	}
	dm["to_eng_string"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		return vm.str(self(a).text(true, !vm.decContext().lower)), nil
	}
	// explicit calls of special methods
	for op, n := range dunder {
		o := syntax.Op(op)
		switch o {
		case syntax.Add, syntax.Sub, syntax.Mul, syntax.Div, syntax.FloorDiv, syntax.Mod, syntax.Pow:
			for i, name := range n {
				dm[name] = func(vm *VM, a []Value, kw KW) (Value, error) {
					if len(a) != 2 {
						return None, vm.raise(excTypeError, "expected 1 argument, got %d", len(a)-1)
					}
					return self(a).binary(vm, o, a[1], i == 1)
				}
			}
		}
	}
	for op, n := range cmpNames {
		dm[n[0]] = func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) != 2 {
				return None, vm.raise(excTypeError, "expected 1 argument, got %d", len(a)-1)
			}
			return vm.decCompare(op, a[0], unwrapEnum(a[1]))
		}
	}
	plain("__hash__", func(vm *VM, d *Decimal) (Value, error) { return builtinFuncs["hash"](vm, []Value{obj(d)}, KW{}) })
	plain("__str__", func(vm *VM, d *Decimal) (Value, error) { s, err := d.str(vm); return vm.str(s), err })
	plain("__repr__", func(vm *VM, d *Decimal) (Value, error) { s, err := d.repr(vm); return vm.str(s), err })
	plain("__bool__", func(vm *VM, d *Decimal) (Value, error) { return Bool(d.isTrue()), nil })
	plain("__int__", func(vm *VM, d *Decimal) (Value, error) { return vm.decToInt(d, rndDown) })
	plain("__trunc__", func(vm *VM, d *Decimal) (Value, error) { return vm.decToInt(d, rndDown) })
	plain("__floor__", func(vm *VM, d *Decimal) (Value, error) { return vm.decToInt(d, rndFloor) })
	plain("__ceil__", func(vm *VM, d *Decimal) (Value, error) { return vm.decToInt(d, rndCeiling) })
	plain("__float__", func(vm *VM, d *Decimal) (Value, error) { f, err := vm.decToFloat(d); return Float(f), err })
	plain("__neg__", func(vm *VM, d *Decimal) (Value, error) { return vm.decUnary(syntax.Neg, d) })
	plain("__pos__", func(vm *VM, d *Decimal) (Value, error) { return vm.decUnary(syntax.UPos, d) })
	plain("__abs__", func(vm *VM, d *Decimal) (Value, error) {
		return vm.decRun(nil, func(s *decState) (*Decimal, error) { return s.abs(d) })
	})
	dm["__round__"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		var n Value
		if len(a) > 1 {
			n = a[1]
		}
		return vm.decRoundTo(self(a), n)
	}
	dm["__format__"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) < 2 {
			return None, vm.raise(excTypeError, "__format__() takes at least 1 argument (0 given)")
		}
		spec, err := vm.strArg(a[1], "__format__()")
		if err != nil {
			return None, err
		}
		s, err := vm.format(a[0], spec)
		return vm.str(s), err
	}
	def(clsDecimal, dm)
	for _, n := range []string{"from_float", "from_number"} {
		defClass(clsDecimal, n, func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) != 2 {
				return None, vm.raise(excTypeError, "Decimal.%s() takes exactly one argument (%d given)", n, len(a)-1)
			}
			d := asDecimal(a[1])
			if _, ok := a[1].ref.(*Decimal); ok && n == "from_float" {
				d = nil
			}
			if _, ok := a[1].ref.(*floatTag); ok {
				d = decFromFloat(a[1].f())
			}
			if d == nil {
				if n == "from_float" {
					return None, vm.raise(excTypeError, "argument must be int or float")
				}
				return None, vm.raise(excTypeError, "Cannot convert %s to Decimal", typeName(a[1]))
			}
			if c, ok := a[0].ref.(*Class); ok && c != clsDecimal {
				return vm.callArgs(a[0], vm.decimal(d))
			}
			return vm.decimal(d), nil
		})
	}

	// ---- Context ----
	clsDecContext.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		names := []string{"prec", "rounding", "Emin", "Emax", "capitals", "clamp", "flags", "traps"}
		if err := vm.parse("Context", a, kw, &p, 0, names...); err != nil {
			return None, err
		}
		vm.charge(120)
		c := newDecContext()
		for i, n := range names {
			if p[i].ref != nil && !p[i].isNone() {
				if err := c.setAttr(vm, n, p[i]); err != nil {
					return None, err
				}
			}
		}
		return obj(c), nil
	}
	cself := func(a []Value) *decContext { return a[0].ref.(*decContext) }
	clone := func(vm *VM, a []Value, kw KW) (Value, error) {
		vm.charge(120)
		c := *cself(a)
		c.hdr = hdr{}
		return obj(&c), nil
	}
	cm["copy"], cm["__copy__"] = clone, clone
	cm["clear_flags"] = func(vm *VM, a []Value, kw KW) (Value, error) { cself(a).flags = 0; return None, nil }
	cm["clear_traps"] = func(vm *VM, a []Value, kw KW) (Value, error) { cself(a).traps = 0; return None, nil }
	cm["Etiny"] = func(vm *VM, a []Value, kw KW) (Value, error) { return Int(cself(a).etiny()), nil }
	cm["Etop"] = func(vm *VM, a []Value, kw KW) (Value, error) { return Int(cself(a).etop()), nil }
	cm["radix"] = func(vm *VM, a []Value, kw KW) (Value, error) { return vm.decimal(decInt(bigTen)), nil }
	create := func(name string) NativeFn {
		return func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse(name, a[1:], kw, &p, 0, "num"); err != nil {
				return None, err
			}
			c := cself(a)
			d := decNew(false, big0, 0)
			if p[0].ref != nil {
				var err error
				if d, err = vm.newDecimal(p[0], c); err != nil {
					return None, err
				}
			}
			return vm.decRun(c, func(s *decState) (*Decimal, error) {
				if d.nan() {
					if digits(d.c) > s.prec {
						return s.invalid(dConversion), nil
					}
					return d, nil
				}
				return s.fix(d)
			})
		}
	}
	cm["create_decimal"] = create("create_decimal")
	cm["create_decimal_from_float"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) != 2 || !isNumber(a[1]) {
			return None, vm.raise(excTypeError, "argument must be int or float")
		}
		d := asDecimal(a[1])
		if d == nil {
			d = decFromFloat(a[1].f())
		}
		return vm.decRun(cself(a), func(s *decState) (*Decimal, error) { return s.fix(d) })
	}
	cm["power"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("power", a[1:], kw, &p, 2, "a", "b", "modulo"); err != nil {
			return None, err
		}
		n := 2
		if p[2].ref != nil && !p[2].isNone() {
			n = 3
		}
		x, err := decs(vm, "power", n, p[:n])
		if err != nil {
			return None, err
		}
		return vm.decRun(cself(a), func(s *decState) (*Decimal, error) {
			if n == 3 {
				return s.powMod(x[0], x[1], x[2])
			}
			return s.pow(x[0], x[1])
		})
	}
	cm["divmod"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		x, err := decs(vm, "divmod", 2, a[1:])
		if err != nil {
			return None, err
		}
		return vm.decDivmod(cself(a), x[0], x[1])
	}
	text := func(eng bool) NativeFn {
		return func(vm *VM, a []Value, kw KW) (Value, error) {
			x, err := decs(vm, "to_string", 1, a[1:])
			if err != nil {
				return None, err
			}
			return vm.str(x[0].text(eng, !cself(a).lower)), nil
		}
	}
	cm["to_sci_string"], cm["to_eng_string"] = text(false), text(true)
	cm["number_class"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		x, err := decs(vm, "number_class", 1, a[1:])
		if err != nil {
			return None, err
		}
		s := decState{decParams: cself(a).decParams, vm: vm}
		return vm.str(s.class(x[0])), nil
	}
	def(clsDecContext, cm)

	view := func(f func(d *Dict) Value) NativeFn {
		return func(vm *VM, a []Value, kw KW) (Value, error) {
			d, err := a[0].ref.(*signalDict).dict(vm)
			if err != nil {
				return None, err
			}
			return f(d), nil
		}
	}
	def(clsSignalDict, map[string]NativeFn{
		"copy":   view(func(d *Dict) Value { return obj(d) }),
		"keys":   view(func(d *Dict) Value { return obj(&dictView{d: d, kind: viewKeys}) }),
		"values": view(func(d *Dict) Value { return obj(&dictView{d: d, kind: viewValues}) }),
		"items":  view(func(d *Dict) Value { return obj(&dictView{d: d, kind: viewItems}) }),
	})

	vals := map[string]Value{"Decimal": obj(clsDecimal), "Context": obj(clsDecContext), "DecimalException": obj(excDecimal),
		"MAX_PREC": Int(decMax), "MAX_EMAX": Int(decMax), "MIN_EMIN": Int(-decMax), "MIN_ETINY": Int(-1999999999999999997),
		"HAVE_THREADS": True, "HAVE_CONTEXTVAR": True, "ConversionSyntax": obj(excDecSyntax), "DivisionImpossible": obj(excDecImpossible),
		"DivisionUndefined": obj(excDecUndefined), "InvalidContext": obj(decExc("InvalidContext", excDecInvalid))}
	for _, s := range decSignals {
		vals[s.cls.name] = obj(s.cls)
	}
	for _, n := range decRoundNames {
		vals[n] = obj(staticStr(n))
	}
	shared("_decimal", map[string]NativeFn{
		"getcontext": func(vm *VM, a []Value, kw KW) (Value, error) { return obj(vm.decContext()), nil },
		"setcontext": one(func(vm *VM, v Value) (Value, error) {
			c, ok := v.ref.(*decContext)
			if !ok {
				return None, vm.raise(excTypeError, "optional argument must be a context")
			}
			vm.decCtx = c
			return None, nil
		}, "setcontext"),
	}, vals)
}

func (vm *VM) decCtxArg(v Value) (*decContext, error) {
	if v.ref == nil || v.isNone() {
		return vm.decContext(), nil
	}
	if c, ok := v.ref.(*decContext); ok {
		return c, nil
	}
	return nil, vm.raise(excTypeError, "optional argument must be a context")
}

func (vm *VM) decRoundTo(d *Decimal, n Value) (Value, error) {
	if n.ref == nil || n.isNone() {
		return vm.decToInt(d, rndHalfEven)
	}
	i, err := vm.index(n, "")
	if err != nil {
		return None, err
	}
	return vm.decRun(nil, func(s *decState) (*Decimal, error) { return s.quantize(d, decNew(false, big1, int64(-i)), s.round) })
}

func (vm *VM) decDivmod(c *decContext, a, b *Decimal) (Value, error) {
	s := decState{decParams: c.decParams, vm: vm}
	var q, r *Decimal
	var err error
	if n := s.checkNaN(a, b); n != nil {
		q, r = n, n
	} else {
		neg := a.neg != b.neg
		switch {
		case a.kind == decInf && b.kind == decInf:
			q = s.invalid(dInvalid)
			r = q
		case a.kind == decInf:
			q, r = decInfinity(neg), s.invalid(dInvalid)
		case b.zero() && a.zero():
			q = s.invalid(dUndefined)
			r = q
		case b.zero():
			s.st |= dDivZero
			q, r = decInfinity(neg), s.invalid(dInvalid)
		default:
			if q, r, err = s.divide(a, b); err == nil {
				if q, err = s.fix(q); err == nil {
					r, err = s.fix(r)
				}
			}
		}
	}
	if err != nil {
		return None, err
	}
	if err := vm.decDone(c, s.st); err != nil {
		return None, err
	}
	return vm.tupleOf(vm.decimal(q), vm.decimal(r)), nil
}
