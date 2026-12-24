package vm

import (
	"math/big"
	"strconv"
	"strings"
)

// Decimal arithmetic after the General Decimal Arithmetic specification, as
// implemented by Python's decimal module. The functions in this file do not
// raise exceptions: they report conditions in decState. Only resource limits
// lead to errors.

type decKind uint8

const (
	decFinite decKind = iota
	decInf
	decNaN
	decSNaN
)

// Decimal is an immutable number: c * 10**e, or a special value. The
// coefficient of a NaN is its payload.
type Decimal struct {
	hdr
	kind decKind
	neg  bool
	c    *big.Int
	e    int64
}

// conditions
const (
	dInvalid = 1 << iota
	dConversion
	dImpossible
	dUndefined
	dFloat
	dDivZero
	dOverflow
	dUnderflow
	dSubnormal
	dInexact
	dRounded
	dClamped

	dAnyInvalid = dInvalid | dConversion | dImpossible | dUndefined
)

type decRound uint8

const (
	rndUp decRound = iota
	rndDown
	rndCeiling
	rndFloor
	rndHalfUp
	rndHalfDown
	rndHalfEven
	rnd05Up
)

var decRoundNames = []string{"ROUND_UP", "ROUND_DOWN", "ROUND_CEILING", "ROUND_FLOOR", "ROUND_HALF_UP", "ROUND_HALF_DOWN", "ROUND_HALF_EVEN", "ROUND_05UP"}

const decMax = 999999999999999999

// decParams are the settings of a context that affect results.
type decParams struct {
	prec, emin, emax int64
	round            decRound
	clamp            bool
}

func (p *decParams) etiny() int64 { return p.emin - p.prec + 1 }
func (p *decParams) etop() int64  { return p.emax - p.prec + 1 }

var decExact = decParams{prec: decMax, emin: -decMax, emax: decMax, round: rndHalfEven}

// decState performs operations and collects the conditions that occurred.
type decState struct {
	decParams
	vm *VM
	st uint32
}

var (
	big0   = big.NewInt(0)
	big1   = big.NewInt(1)
	big5   = big.NewInt(5)
	bigTen = big.NewInt(10)
)

var smallPow = func() (t [64]*big.Int) {
	p := big.NewInt(1)
	for i := range t {
		t[i] = new(big.Int).Set(p)
		p.Mul(p, bigTen)
	}
	return
}()

func (s *decState) pow10(n int64) (*big.Int, error) {
	if n < int64(len(smallPow)) {
		return smallPow[n], nil
	}
	if n > maxBigBits/3 {
		return nil, s.vm.bigSize(maxBigBits + 1)
	}
	if err := s.vm.bigSize(int(n) * 10 / 3); err != nil {
		return nil, err
	}
	if err := s.vm.workCheck(int(n * n / 100_000)); err != nil {
		return nil, err
	}
	return new(big.Int).Exp(bigTen, big.NewInt(n), nil), nil
}

// mulCost charges a multiplication or division of big numbers.
func (s *decState) cost(a, b *big.Int) error {
	x, y := a.BitLen()/64+1, b.BitLen()/64+1
	if err := s.vm.bigSize(a.BitLen() + b.BitLen()); err != nil {
		return err
	}
	return s.vm.workCheck(x * y / 32)
}

// digits returns the number of decimal digits; 0 has one.
func digits(c *big.Int) int64 {
	if c.IsUint64() {
		n := int64(1)
		for x := c.Uint64(); x >= 10; x /= 10 {
			n++
		}
		return n
	}
	n := int64(float64(c.BitLen()-1)*0.30102999566398119521) + 1
	var p *big.Int
	if n < int64(len(smallPow)) {
		p = smallPow[n]
	} else {
		p = new(big.Int).Exp(bigTen, big.NewInt(n), nil)
	}
	if c.CmpAbs(p) >= 0 {
		n++
	}
	return n
}

func decInt(b *big.Int) *Decimal {
	return &Decimal{neg: b.Sign() < 0, c: new(big.Int).Abs(b)}
}
func decNew(neg bool, c *big.Int, e int64) *Decimal { return &Decimal{neg: neg, c: c, e: e} }
func decInfinity(neg bool) *Decimal                 { return &Decimal{kind: decInf, neg: neg, c: big0} }

func (d *Decimal) nan() bool     { return d.kind >= decNaN }
func (d *Decimal) special() bool { return d.kind != decFinite }
func (d *Decimal) zero() bool    { return d.kind == decFinite && d.c.Sign() == 0 }
func (d *Decimal) adj() int64    { return d.e + digits(d.c) - 1 }
func (d *Decimal) withSign(neg bool) *Decimal {
	return &Decimal{kind: d.kind, neg: neg, c: d.c, e: d.e}
}
func (d *Decimal) sign() int {
	if d.zero() {
		return 0
	}
	if d.neg {
		return -1
	}
	return 1
}

// integral reports whether a finite number has no fractional part.
func (s *decState) integral(d *Decimal) bool {
	if d.special() {
		return false
	}
	if d.e >= 0 || d.zero() {
		return true
	}
	if -d.e >= digits(d.c) {
		return false
	}
	p, err := s.pow10(-d.e)
	return err == nil && new(big.Int).Rem(d.c, p).Sign() == 0
}

func (s *decState) invalid(cond uint32) *Decimal {
	s.st |= cond
	return &Decimal{kind: decNaN, c: big0}
}

// checkNaN returns the result if an operand is a NaN.
func (s *decState) checkNaN(a ...*Decimal) *Decimal {
	var r *Decimal
	for _, d := range a {
		if d.kind == decSNaN {
			s.st |= dInvalid
			r = d
			break
		}
	}
	for _, d := range a {
		if r == nil && d.kind == decNaN {
			r = d
		}
	}
	if r == nil {
		return nil
	}
	q := &Decimal{kind: decNaN, neg: r.neg, c: r.c}
	limit := s.prec
	if s.clamp {
		limit--
	}
	if n := digits(q.c); n > limit {
		p, _ := s.pow10(limit)
		if p != nil {
			q.c = new(big.Int).Rem(q.c, p)
		}
	}
	return q
}

// drop divides by 10**k and rounds.
func (s *decState) drop(c *big.Int, k int64, neg bool, mode decRound) (*big.Int, bool, error) {
	if k <= 0 {
		return c, false, nil
	}
	n := digits(c)
	var q, r *big.Int
	half := 0 // comparison of the remainder with one half
	if k > n {
		if c.Sign() == 0 {
			return big0, false, nil
		}
		q, r, half = big.NewInt(0), c, -1
	} else {
		p, err := s.pow10(k)
		if err != nil {
			return nil, false, err
		}
		if err := s.vm.workCheck(int((n-k)*k/20_000) + 1); err != nil {
			return nil, false, err
		}
		q, r = new(big.Int).QuoRem(c, p, new(big.Int))
		if r.Sign() == 0 {
			return q, false, nil
		}
		half = new(big.Int).Lsh(r, 1).Cmp(p)
	}
	up := false
	switch mode {
	case rndUp:
		up = true
	case rndCeiling:
		up = !neg
	case rndFloor:
		up = neg
	case rndHalfUp:
		up = half >= 0
	case rndHalfDown:
		up = half > 0
	case rndHalfEven:
		up = half > 0 || half == 0 && q.Bit(0) == 1
	case rnd05Up:
		up = new(big.Int).Rem(q, big5).Sign() == 0
	}
	if up {
		q.Add(q, big1)
	}
	return q, true, nil
}

func (s *decState) overflow(neg bool) *Decimal {
	s.st |= dOverflow | dInexact | dRounded
	if s.round == rndDown || s.round == rnd05Up || s.round == rndCeiling && neg || s.round == rndFloor && !neg {
		p, err := s.pow10(s.prec)
		if err == nil {
			return decNew(neg, new(big.Int).Sub(p, big1), s.etop())
		}
	}
	return decInfinity(neg)
}

// fix rounds a result to the precision and exponent range.
func (s *decState) fix(d *Decimal) (*Decimal, error) {
	if d.kind != decFinite {
		if n := s.checkNaN(d); n != nil && d.kind == decNaN {
			return n, nil
		}
		return d, nil
	}
	etiny, etop := s.etiny(), s.etop()
	if d.c.Sign() == 0 {
		hi := s.emax
		if s.clamp {
			hi = etop
		}
		if e := min(max(d.e, etiny), hi); e != d.e {
			s.st |= dClamped
			return decNew(d.neg, d.c, e), nil
		}
		return d, nil
	}
	n := digits(d.c)
	lo := n + d.e - s.prec
	if lo > etop {
		return s.overflow(d.neg), nil
	}
	sub := lo < etiny
	if sub {
		lo = etiny
	}
	if d.e < lo {
		c, changed, err := s.drop(d.c, lo-d.e, d.neg, s.round)
		if err != nil {
			return nil, err
		}
		if digits(c) > s.prec {
			c = new(big.Int).Quo(c, bigTen)
			lo++
		}
		if changed && sub {
			s.st |= dUnderflow
		}
		if sub {
			s.st |= dSubnormal
		}
		if changed {
			s.st |= dInexact
		}
		s.st |= dRounded
		if c.Sign() == 0 {
			s.st |= dClamped
		}
		if lo > etop {
			return s.overflow(d.neg), nil
		}
		return decNew(d.neg, c, lo), nil
	}
	if sub {
		s.st |= dSubnormal
	}
	if s.clamp && d.e > etop {
		s.st |= dClamped
		p, err := s.pow10(d.e - etop)
		if err != nil {
			return nil, err
		}
		return decNew(d.neg, new(big.Int).Mul(d.c, p), etop), nil
	}
	return d, nil
}

// rescale changes the exponent without regard to the precision.
func (s *decState) rescale(d *Decimal, e int64, mode decRound) (*Decimal, bool, error) {
	if d.special() || d.e == e {
		return d, false, nil
	}
	if d.c.Sign() == 0 {
		return decNew(d.neg, d.c, e), false, nil
	}
	if d.e > e {
		p, err := s.pow10(d.e - e)
		if err != nil {
			return nil, false, err
		}
		if err := s.cost(d.c, p); err != nil {
			return nil, false, err
		}
		return decNew(d.neg, new(big.Int).Mul(d.c, p), e), false, nil
	}
	c, changed, err := s.drop(d.c, e-d.e, d.neg, mode)
	return decNew(d.neg, c, e), changed, err
}

// cmp compares two numbers that are not NaN.
func (s *decState) cmp(a, b *Decimal) (int, error) {
	x, y := a.sign(), b.sign()
	if a.kind == decInf || b.kind == decInf {
		if a.kind == decInf {
			x *= 2
		}
		if b.kind == decInf {
			y *= 2
		}
		return sgn(x - y), nil
	}
	if x != y || x == 0 {
		return sgn(x - y), nil
	}
	if p, q := a.adj(), b.adj(); p != q {
		if p > q {
			return x, nil
		}
		return -x, nil
	}
	e := min(a.e, b.e)
	p, _, err := s.rescale(a, e, rndDown)
	if err != nil {
		return 0, err
	}
	q, _, err := s.rescale(b, e, rndDown)
	if err != nil {
		return 0, err
	}
	return x * p.c.Cmp(q.c), nil
}

func sgn(i int) int {
	if i < 0 {
		return -1
	}
	if i > 0 {
		return 1
	}
	return 0
}

func (s *decState) add(a, b *Decimal) (*Decimal, error) {
	if n := s.checkNaN(a, b); n != nil {
		return n, nil
	}
	if a.kind == decInf {
		if b.kind == decInf && a.neg != b.neg {
			return s.invalid(dInvalid), nil
		}
		return a, nil
	}
	if b.kind == decInf {
		return b, nil
	}
	e := min(a.e, b.e)
	negZero := s.round == rndFloor && a.neg != b.neg
	if a.zero() && b.zero() {
		return s.fix(decNew(a.neg && b.neg || negZero, big0, e))
	}
	if a.zero() || b.zero() {
		if a.zero() {
			a = b
		}
		r, _, err := s.rescale(a, max(e, a.e-s.prec-1), s.round)
		if err != nil {
			return nil, err
		}
		return s.fix(r)
	}
	if a.e < b.e {
		a, b = b, a
	}
	// a has the larger exponent. If b is far below, its value only matters
	// for the rounding.
	c := b.c
	if s.prec < decMax/2 {
		low := a.e + min(-1, digits(a.c)-s.prec-2)
		if b.adj() < low {
			c, e = big1, low
		}
	}
	p, err := s.pow10(a.e - e)
	if err != nil {
		return nil, err
	}
	if err := s.cost(a.c, p); err != nil {
		return nil, err
	}
	x := new(big.Int).Mul(a.c, p)
	if a.neg == b.neg {
		return s.fix(decNew(a.neg, x.Add(x, c), e))
	}
	x.Sub(x, c)
	switch x.Sign() {
	case 0:
		return s.fix(decNew(negZero, big0, e))
	case -1:
		return s.fix(decNew(b.neg, x.Neg(x), e))
	}
	return s.fix(decNew(a.neg, x, e))
}

func (s *decState) sub(a, b *Decimal) (*Decimal, error) {
	if b.nan() {
		return s.add(a, b)
	}
	return s.add(a, b.withSign(!b.neg))
}

func (s *decState) product(a, b *Decimal) (*Decimal, error) {
	if n := s.checkNaN(a, b); n != nil {
		return n, nil
	}
	neg := a.neg != b.neg
	if a.special() || b.special() {
		if a.zero() || b.zero() {
			return s.invalid(dInvalid), nil
		}
		return decInfinity(neg), nil
	}
	if err := s.cost(a.c, b.c); err != nil {
		return nil, err
	}
	return decNew(neg, new(big.Int).Mul(a.c, b.c), a.e+b.e), nil
}

func (s *decState) mul(a, b *Decimal) (*Decimal, error) {
	r, err := s.product(a, b)
	if err != nil {
		return nil, err
	}
	return s.fix(r)
}

func (s *decState) fma(a, b, c *Decimal) (*Decimal, error) {
	if a.kind == decSNaN || b.kind == decSNaN || c.kind == decSNaN || a.nan() || b.nan() {
		return s.checkNaN(a, b, c), nil
	}
	r, err := s.product(a, b)
	if err != nil {
		return nil, err
	}
	if s.st&dAnyInvalid != 0 && r.nan() {
		return r, nil
	}
	return s.add(r, c)
}

func (s *decState) quo(a, b *Decimal) (*Decimal, error) {
	if n := s.checkNaN(a, b); n != nil {
		return n, nil
	}
	neg := a.neg != b.neg
	switch {
	case a.kind == decInf && b.kind == decInf:
		return s.invalid(dInvalid), nil
	case a.kind == decInf:
		return decInfinity(neg), nil
	case b.kind == decInf:
		s.st |= dClamped
		return decNew(neg, big0, s.etiny()), nil
	case b.zero() && a.zero():
		return s.invalid(dUndefined), nil
	case b.zero():
		s.st |= dDivZero
		return decInfinity(neg), nil
	case a.zero():
		return s.fix(decNew(neg, big0, a.e-b.e))
	}
	shift := digits(b.c) - digits(a.c) + s.prec + 1
	e := a.e - b.e - shift
	x, y := a.c, b.c
	p, err := s.pow10(max(shift, -shift))
	if err != nil {
		return nil, err
	}
	if shift >= 0 {
		x = new(big.Int).Mul(x, p)
	} else {
		y = new(big.Int).Mul(y, p)
	}
	if err := s.cost(x, y); err != nil {
		return nil, err
	}
	q, r := new(big.Int).QuoRem(x, y, new(big.Int))
	if r.Sign() != 0 {
		if new(big.Int).Rem(q, big5).Sign() == 0 {
			q.Add(q, big1) // keeps the information that digits follow
		}
	} else {
		if q, e, err = s.strip(q, e, a.e-b.e); err != nil {
			return nil, err
		}
	}
	return s.fix(decNew(neg, q, e))
}

// strip removes trailing zeros while the exponent is below limit.
func (s *decState) strip(c *big.Int, e, limit int64) (*big.Int, int64, error) {
	if c.Sign() == 0 {
		return c, e, nil
	}
	// try large steps first
	for step := int64(1) << 14; step > 0; step >>= 1 {
		for e+step <= limit && int64(c.BitLen()) > step*3 && c.TrailingZeroBits() >= uint(step) {
			p, err := s.pow10(step)
			if err != nil {
				return nil, 0, err
			}
			if err := s.cost(c, p); err != nil {
				return nil, 0, err
			}
			q, r := new(big.Int).QuoRem(c, p, new(big.Int))
			if r.Sign() != 0 {
				break
			}
			c, e = q, e+step
		}
	}
	return c, e, nil
}

// divide returns the integer quotient and the remainder of finite numbers;
// b is not zero.
func (s *decState) divide(a, b *Decimal) (q, r *Decimal, err error) {
	neg := a.neg != b.neg
	ideal := a.e
	if b.kind != decInf {
		ideal = min(a.e, b.e)
	}
	if a.zero() || b.kind == decInf || a.adj()-b.adj() <= -2 {
		r, _, err = s.rescale(a, ideal, s.round)
		return decNew(neg, big0, 0), r, err
	}
	if a.adj()-b.adj() <= s.prec {
		x, _, err := s.rescale(a, ideal, rndDown)
		if err != nil {
			return nil, nil, err
		}
		y, _, err := s.rescale(b, ideal, rndDown)
		if err != nil {
			return nil, nil, err
		}
		if err := s.cost(x.c, y.c); err != nil {
			return nil, nil, err
		}
		n, m := new(big.Int).QuoRem(x.c, y.c, new(big.Int))
		if digits(n) <= s.prec {
			return decNew(neg, n, 0), decNew(a.neg, m, ideal), nil
		}
	}
	x := s.invalid(dImpossible)
	return x, x, nil
}

func (s *decState) floorDiv(a, b *Decimal) (*Decimal, error) {
	if n := s.checkNaN(a, b); n != nil {
		return n, nil
	}
	neg := a.neg != b.neg
	switch {
	case a.kind == decInf && b.kind == decInf:
		return s.invalid(dInvalid), nil
	case a.kind == decInf:
		return decInfinity(neg), nil
	case b.zero() && a.zero():
		return s.invalid(dUndefined), nil
	case b.zero():
		s.st |= dDivZero
		return decInfinity(neg), nil
	}
	q, _, err := s.divide(a, b)
	if err != nil {
		return nil, err
	}
	return s.fix(q)
}

func (s *decState) rem(a, b *Decimal) (*Decimal, error) {
	if n := s.checkNaN(a, b); n != nil {
		return n, nil
	}
	switch {
	case a.kind == decInf:
		return s.invalid(dInvalid), nil
	case b.zero() && a.zero():
		return s.invalid(dUndefined), nil
	case b.zero():
		return s.invalid(dInvalid), nil
	}
	_, r, err := s.divide(a, b)
	if err != nil {
		return nil, err
	}
	return s.fix(r)
}

func (s *decState) remNear(a, b *Decimal) (*Decimal, error) {
	if n := s.checkNaN(a, b); n != nil {
		return n, nil
	}
	switch {
	case a.kind == decInf:
		return s.invalid(dInvalid), nil
	case b.zero() && a.zero():
		return s.invalid(dUndefined), nil
	case b.zero():
		return s.invalid(dInvalid), nil
	case b.kind == decInf:
		return s.fix(a)
	}
	ideal := min(a.e, b.e)
	if a.zero() {
		return s.fix(decNew(a.neg, big0, ideal))
	}
	d := a.adj() - b.adj()
	if d >= s.prec+1 {
		return s.invalid(dImpossible), nil
	}
	if d <= -2 {
		r, _, err := s.rescale(a, ideal, s.round)
		if err != nil {
			return nil, err
		}
		return s.fix(r)
	}
	x, _, err := s.rescale(a, ideal, rndDown)
	if err != nil {
		return nil, err
	}
	y, _, err := s.rescale(b, ideal, rndDown)
	if err != nil {
		return nil, err
	}
	if err := s.cost(x.c, y.c); err != nil {
		return nil, err
	}
	q, r := new(big.Int).QuoRem(x.c, y.c, new(big.Int))
	t := new(big.Int).Lsh(r, 1)
	if t.Add(t, new(big.Int).And(q, big1)); t.Cmp(y.c) > 0 {
		r.Sub(r, y.c)
		q.Add(q, big1)
	}
	if digits(q) > s.prec {
		return s.invalid(dImpossible), nil
	}
	neg := a.neg
	if r.Sign() < 0 {
		neg = !neg
		r.Neg(r)
	}
	return s.fix(decNew(neg, r, ideal))
}

func (s *decState) plus(a *Decimal) (*Decimal, error) {
	if n := s.checkNaN(a); n != nil {
		return n, nil
	}
	if a.zero() && s.round != rndFloor {
		a = a.withSign(false)
	}
	return s.fix(a)
}

func (s *decState) minus(a *Decimal) (*Decimal, error) {
	if n := s.checkNaN(a); n != nil {
		return n, nil
	}
	return s.plus(a.withSign(!a.neg))
}

func (s *decState) abs(a *Decimal) (*Decimal, error) {
	if a.neg {
		return s.minus(a)
	}
	return s.plus(a)
}

func (s *decState) quantize(a, b *Decimal, mode decRound) (*Decimal, error) {
	if n := s.checkNaN(a, b); n != nil {
		return n, nil
	}
	if a.special() || b.special() {
		if a.special() && b.special() {
			return a, nil
		}
		return s.invalid(dInvalid), nil
	}
	e := b.e
	if e < s.etiny() || e > s.emax {
		return s.invalid(dInvalid), nil
	}
	if a.zero() {
		return s.fix(decNew(a.neg, big0, e))
	}
	if a.adj() > s.emax || a.adj()-e+1 > s.prec {
		return s.invalid(dInvalid), nil
	}
	r, changed, err := s.rescale(a, e, mode)
	if err != nil {
		return nil, err
	}
	if r.adj() > s.emax || digits(r.c) > s.prec {
		return s.invalid(dInvalid), nil
	}
	if !r.zero() && r.adj() < s.emin {
		s.st |= dSubnormal
	}
	if e > a.e {
		s.st |= dRounded
		if changed {
			s.st |= dInexact
		}
	}
	return s.fix(r)
}

func (s *decState) toIntegral(a *Decimal, mode decRound, exact bool) (*Decimal, error) {
	if n := s.checkNaN(a); n != nil {
		return n, nil
	}
	if a.special() || a.e >= 0 {
		return a, nil
	}
	r, changed, err := s.rescale(a, 0, mode)
	if exact && !a.zero() {
		s.st |= dRounded
		if changed {
			s.st |= dInexact
		}
	}
	return r, err
}

func (s *decState) normalize(a *Decimal) (*Decimal, error) {
	if n := s.checkNaN(a); n != nil {
		return n, nil
	}
	d, err := s.fix(a)
	if err != nil || d.special() {
		return d, err
	}
	if d.zero() {
		return decNew(d.neg, big0, 0), nil
	}
	hi := s.emax
	if s.clamp {
		hi = s.etop()
	}
	c, e, err := s.strip(d.c, d.e, hi)
	return decNew(d.neg, c, e), err
}

func (s *decState) sqrt(a *Decimal) (*Decimal, error) {
	if n := s.checkNaN(a); n != nil {
		return n, nil
	}
	if a.kind == decInf && !a.neg {
		return a, nil
	}
	if a.zero() {
		return s.fix(decNew(a.neg, big0, a.e>>1))
	}
	if a.neg {
		return s.invalid(dInvalid), nil
	}
	prec := s.prec + 1
	e, c, l := a.e>>1, a.c, digits(a.c)
	if a.e&1 != 0 {
		c = new(big.Int).Mul(c, bigTen)
		l = l>>1 + 1
	} else {
		l = (l + 1) >> 1
	}
	shift := prec - l
	exact := true
	p, err := s.pow10(2 * max(shift, -shift))
	if err != nil {
		return nil, err
	}
	if shift >= 0 {
		c = new(big.Int).Mul(c, p)
	} else {
		r := new(big.Int)
		c, r = new(big.Int).QuoRem(c, p, r)
		exact = r.Sign() == 0
	}
	if err := s.cost(c, c); err != nil {
		return nil, err
	}
	e -= shift
	n := new(big.Int).Sqrt(c)
	exact = exact && new(big.Int).Mul(n, n).Cmp(c) == 0
	if exact {
		q, err := s.pow10(max(shift, -shift))
		if err != nil {
			return nil, err
		}
		if shift >= 0 {
			n.Quo(n, q)
		} else {
			n.Mul(n, q)
		}
		e += shift
	} else if new(big.Int).Rem(n, big5).Sign() == 0 {
		n.Add(n, big1)
	}
	return s.even().finish(s, decNew(false, n, e))
}

// even returns a state that rounds half to even.
func (s *decState) even() *decState {
	t := *s
	t.round, t.st = rndHalfEven, 0
	return &t
}

func (t *decState) finish(s *decState, d *Decimal) (*Decimal, error) {
	r, err := t.fix(d)
	s.st |= t.st
	return r, err
}

// ---- transcendental functions ----

// These work with binary fixed point numbers, x = X / 2**b. The result is
// recomputed with more digits until the rounding is certain.

func (s *decState) step(b uint) error { return s.vm.workCheck(int(b/64*b/64/16) + 1) }

// atanhInv returns atanh(1/n).
func (s *decState) atanhInv(n int64, b uint) (*big.Int, error) {
	t := new(big.Int).Lsh(big1, b)
	t.Quo(t, big.NewInt(n))
	sum, sq := new(big.Int).Set(t), big.NewInt(n*n)
	for k := int64(3); t.Sign() != 0; k += 2 {
		if err := s.vm.workCheck(int(b/2048) + 1); err != nil {
			return nil, err
		}
		t.Quo(t, sq)
		sum.Add(sum, new(big.Int).Quo(t, big.NewInt(k)))
	}
	return sum, nil
}

func (s *decState) ln10(b uint) (*big.Int, error) {
	if c := s.vm.decLn10; c != nil && s.vm.decLn10Bits >= b {
		return new(big.Int).Rsh(c, s.vm.decLn10Bits-b), nil
	}
	if err := s.vm.bigSize(int(b)); err != nil {
		return nil, err
	}
	w := b + 64
	sum := new(big.Int)
	for _, t := range [][2]int64{{46, 31}, {34, 49}, {20, 161}} {
		x, err := s.atanhInv(t[1], w)
		if err != nil {
			return nil, err
		}
		sum.Add(sum, x.Mul(x, big.NewInt(t[0])))
	}
	s.vm.charge(int64(w / 8))
	s.vm.decLn10, s.vm.decLn10Bits = sum, w
	return new(big.Int).Rsh(sum, 64), nil
}

// lnFixed returns ln(a) with an error below 2**-(b-8).
func (s *decState) lnFixed(a *Decimal, b uint) (*big.Int, error) {
	const roots = 12
	n := digits(a.c)
	if err := s.vm.bigSize(int(b) + a.c.BitLen()); err != nil {
		return nil, err
	}
	w := b + 3*roots + 32
	k := a.e + n
	p, err := s.pow10(n)
	if err != nil {
		return nil, err
	}
	y := new(big.Int).Lsh(a.c, w)
	if err := s.cost(y, p); err != nil {
		return nil, err
	}
	y.Quo(y, p) // in [0.1, 1)
	for range roots {
		if err := s.step(w); err != nil {
			return nil, err
		}
		y.Sqrt(y.Lsh(y, w))
	}
	one := new(big.Int).Lsh(big1, w)
	num, den := new(big.Int).Sub(y, one), new(big.Int).Add(y, one)
	z := num.Quo(num.Lsh(num, w), den)
	sq := new(big.Int).Mul(z, z)
	sq.Rsh(sq, w)
	sum, t := new(big.Int).Set(z), new(big.Int).Set(z)
	for i := int64(3); ; i += 2 {
		if err := s.step(w); err != nil {
			return nil, err
		}
		t.Mul(t, sq)
		t.Quo(t, one)
		if t.Sign() == 0 {
			break
		}
		sum.Add(sum, new(big.Int).Quo(t, big.NewInt(i)))
	}
	sum.Lsh(sum, roots+1)
	l, err := s.ln10(w + uint(big.NewInt(k).BitLen()))
	if err != nil {
		return nil, err
	}
	l = new(big.Int).Mul(l, big.NewInt(k))
	sum.Add(sum, l.Quo(l, new(big.Int).Lsh(big1, uint(big.NewInt(k).BitLen()))))
	return sum.Quo(sum, new(big.Int).Lsh(big1, w-b)), nil
}

// expFixed returns exp(x) for 0 <= x < 3 with an error below 2**-(b-8).
func (s *decState) expFixed(x *big.Int, b uint) (*big.Int, error) {
	const halvings = 12
	w := b + 2*halvings + 32
	r := new(big.Int).Lsh(x, w-b-halvings)
	one := new(big.Int).Lsh(big1, w)
	sum, t := new(big.Int).Set(one), new(big.Int).Set(one)
	for i := int64(1); t.Sign() != 0; i++ {
		if err := s.step(w); err != nil {
			return nil, err
		}
		t.Mul(t, r)
		t.Rsh(t, w)
		t.Quo(t, big.NewInt(i))
		sum.Add(sum, t)
	}
	for range halvings {
		if err := s.step(w); err != nil {
			return nil, err
		}
		sum.Mul(sum, sum)
		sum.Rsh(sum, w)
	}
	return sum.Rsh(sum, w-b), nil
}

// fromFixed rounds x / 2**b to n digits. ok is false if an error of
// 2**-(b-slack) could change the result.
func (s *decState) fromFixed(x *big.Int, b, slack uint, n int64) (d *Decimal, ok bool, err error) {
	neg := x.Sign() < 0
	a := new(big.Int).Abs(x)
	if a.BitLen() <= int(slack)+4 {
		return decNew(neg, big0, 0), false, nil
	}
	// scale so that at least n+3 digits are before the point
	k := n + 3 - int64(float64(a.BitLen()-int(b)-1)*0.30103)
	unit := new(big.Int).Lsh(big1, b)
	p, err := s.pow10(max(k, -k))
	if err != nil {
		return nil, false, err
	}
	e := new(big.Int).Lsh(big1, slack)
	if err := s.cost(a, p); err != nil {
		return nil, false, err
	}
	round := func(v *big.Int) (*Decimal, error) {
		if k >= 0 {
			v = new(big.Int).Mul(v, p)
			v.Quo(v, unit)
		} else {
			v = new(big.Int).Quo(v, new(big.Int).Mul(unit, p))
		}
		v.Mul(v, bigTen)
		v.Add(v, big1) // never exact
		m := digits(v) - n
		c, _, err := s.drop(v, m, neg, rndHalfEven)
		if err != nil {
			return nil, err
		}
		if digits(c) > n {
			c, m = new(big.Int).Quo(c, bigTen), m+1
		}
		return decNew(neg, c, m-k-1), nil
	}
	lo, err := round(new(big.Int).Sub(a, e))
	if err != nil {
		return nil, false, err
	}
	hi, err := round(new(big.Int).Add(a, e))
	if err != nil {
		return nil, false, err
	}
	return hi, lo.e == hi.e && lo.c.Cmp(hi.c) == 0, nil
}

// approx calls f with growing precision until the result can be rounded.
func (s *decState) approx(extra int64, f func(b uint) (*big.Int, int64, uint, error)) (*Decimal, error) {
	s.st |= dInexact | dRounded
	var d *Decimal
	for try, guard := 0, int64(10); ; try, guard = try+1, guard*2 {
		bits := (s.prec+extra+guard)*3322/1000 + 32
		if bits > maxBigBits {
			return nil, s.vm.bigSize(maxBigBits + 1)
		}
		x, e, slack, err := f(uint(bits))
		if err != nil {
			return nil, err
		}
		r, ok, err := s.fromFixed(x, uint(bits), slack, s.prec)
		if err != nil {
			return nil, err
		}
		d = r
		d.e += e
		if ok || try == 3 {
			break
		}
	}
	return s.even().finish(s, d)
}

func (s *decState) ln(a *Decimal) (*Decimal, error) {
	if d, done := s.lnSpecial(a); done {
		return d, nil
	}
	if a.e <= 0 && a.adj() == 0 { // exactly one
		if p, err := s.pow10(-a.e); err != nil || p.Cmp(a.c) == 0 {
			return decNew(false, big0, 0), err
		}
	}
	return s.approx(digits(a.c)+2, func(b uint) (*big.Int, int64, uint, error) {
		x, err := s.lnFixed(a, b)
		return x, 0, 8, err
	})
}

func (s *decState) lnSpecial(a *Decimal) (*Decimal, bool) {
	if n := s.checkNaN(a); n != nil {
		return n, true
	}
	switch {
	case a.zero():
		return decInfinity(true), true
	case a.neg:
		return s.invalid(dInvalid), true
	case a.kind == decInf:
		return a, true
	}
	return nil, false
}

func (s *decState) log10(a *Decimal) (*Decimal, error) {
	if d, done := s.lnSpecial(a); done {
		return d, nil
	}
	if p, err := s.pow10(digits(a.c) - 1); err != nil {
		return nil, err
	} else if p.Cmp(a.c) == 0 {
		return s.fix(decInt(big.NewInt(a.adj())))
	}
	return s.approx(digits(a.c)+2, func(b uint) (*big.Int, int64, uint, error) {
		x, err := s.lnFixed(a, b)
		if err != nil {
			return nil, 0, 0, err
		}
		l, err := s.ln10(b)
		if err != nil {
			return nil, 0, 0, err
		}
		x.Lsh(x, b)
		return x.Quo(x, l), 0, 16, nil // the logarithm is below 2**64
	})
}

func (s *decState) exp(a *Decimal) (*Decimal, error) {
	if n := s.checkNaN(a); n != nil {
		return n, nil
	}
	if a.kind == decInf {
		if a.neg {
			return decNew(false, big0, 0), nil
		}
		return a, nil
	}
	if a.zero() {
		return decNew(false, big1, 0), nil
	}
	if d, err := s.expRange(a.adj(), a.neg); d != nil || err != nil {
		return d, err
	}
	return s.approx(max(0, a.adj())+2, func(b uint) (*big.Int, int64, uint, error) {
		p, err := s.pow10(max(a.e, -a.e))
		if err != nil {
			return nil, 0, 0, err
		}
		x := new(big.Int).Lsh(a.c, b)
		if err := s.cost(x, p); err != nil {
			return nil, 0, 0, err
		}
		if a.e >= 0 {
			x.Mul(x, p)
		} else {
			x.Quo(x, p)
		}
		if a.neg {
			x.Neg(x)
		}
		return s.expBig(x, b, 1)
	})
}

// expRange handles arguments that are far too large or small, given the
// position of their first digit.
func (s *decState) expRange(adj int64, neg bool) (*Decimal, error) {
	limit := digits(new(big.Int).Mul(big.NewInt(max(s.emax+1, -s.etiny()+1)), big.NewInt(3)))
	t := s.even()
	switch {
	case adj > limit && !neg:
		return t.finish(s, decNew(false, big1, s.emax+1))
	case adj > limit:
		return t.finish(s, decNew(false, big1, s.etiny()-1))
	case adj < -s.prec-1:
		p, err := s.pow10(s.prec + 1)
		if err != nil {
			return nil, err
		}
		if neg {
			return t.finish(s, decNew(false, new(big.Int).Sub(p, big1), -s.prec-1))
		}
		return t.finish(s, decNew(false, new(big.Int).Add(p, big1), -s.prec-1))
	}
	return nil, nil
}

// expBig returns exp(x) as y * 10**n; x has an error of err / 2**b.
func (s *decState) expBig(x *big.Int, b uint, slack uint) (*big.Int, int64, uint, error) {
	extra := uint(max(0, x.BitLen()-int(b))) + 8
	l, err := s.ln10(b + extra)
	if err != nil {
		return nil, 0, 0, err
	}
	r := new(big.Int).Lsh(x, extra)
	n := new(big.Int)
	n.DivMod(r, l, r)
	if !n.IsInt64() {
		return nil, 0, 0, s.vm.bigSize(maxBigBits + 1)
	}
	y, err := s.expFixed(r.Rsh(r, extra), b)
	return y, n.Int64(), max(slack, 8) + 6, err
}

func (s *decState) pow(a, b *Decimal) (*Decimal, error) {
	if n := s.checkNaN(a, b); n != nil {
		return n, nil
	}
	one := func() *Decimal { return decNew(false, big1, 0) }
	if b.zero() {
		if a.zero() {
			return s.invalid(dInvalid), nil
		}
		return one(), nil
	}
	isInt := s.integral(b)
	neg := false
	if a.neg {
		if isInt {
			odd := false
			if b.e == 0 {
				odd = b.c.Bit(0) == 1
			} else if b.e < 0 {
				p, err := s.pow10(-b.e)
				if err != nil {
					return nil, err
				}
				odd = new(big.Int).Quo(b.c, p).Bit(0) == 1
			}
			neg = odd
		} else if !a.zero() {
			return s.invalid(dInvalid), nil
		}
		a = a.withSign(false)
	}
	if a.zero() {
		if b.neg {
			return decInfinity(neg), nil
		}
		return decNew(neg, big0, 0), nil
	}
	if a.kind == decInf {
		if b.neg {
			return decNew(neg, big0, 0), nil
		}
		return decInfinity(neg), nil
	}
	ones := func(e int64) (*Decimal, error) {
		p, err := s.pow10(-e)
		return decNew(neg, p, e), err
	}
	c, err := s.cmp(a, one())
	if err != nil {
		return nil, err
	}
	if c == 0 {
		if b.kind == decInf || !isInt {
			s.st |= dInexact | dRounded
			return ones(1 - s.prec)
		}
		m := int64(0)
		if !b.neg {
			m = s.prec
			if v, err := s.toInt64(b); err != nil {
				return nil, err
			} else if v >= 0 && v < m {
				m = v
			}
		}
		e := a.e * m
		if e < 1-s.prec {
			e = 1 - s.prec
			s.st |= dRounded
		}
		return ones(e)
	}
	if b.kind == decInf {
		if (c > 0) == !b.neg {
			return decInfinity(neg), nil
		}
		return decNew(neg, big0, 0), nil
	}
	if isInt {
		n, err := s.toInt64(b)
		if err != nil {
			return nil, err
		}
		if n >= 0 {
			return s.powInt(a, uint64(n), b, neg)
		}
	}
	// exp(b * ln(a)); first the magnitude of the exponent
	rough := *s
	rough.prec, rough.st = 10, 0
	rough.emin, rough.emax = -decMax, decMax
	l, err := rough.ln(a)
	if err != nil {
		return nil, err
	}
	t, err := rough.mul(l, b)
	if err != nil {
		return nil, err
	}
	// Like libmpdec, compute with more digits and round at the end.
	w := s.even()
	w.prec = max(s.prec, digits(a.c), digits(b.c)) + 23
	w.emin, w.emax, w.clamp = -decMax, decMax, false
	var d *Decimal
	limit := digits(big.NewInt(max(s.emax+1, -s.etiny()+1))) + 2
	switch {
	case t.adj() > limit && t.neg:
		d = decNew(false, big1, s.etiny()-2)
	case t.adj() > limit:
		d = decNew(false, big1, s.emax+2)
	case t.adj() < -w.prec-1:
		d, err = w.expRange(t.adj(), t.neg)
	default:
		extra := max(0, t.adj()) + max(0, b.adj()) + digits(a.c) + 4
		d, err = w.approx(extra, func(w uint) (*big.Int, int64, uint, error) {
			x, err := s.lnFixed(a, w)
			if err != nil {
				return nil, 0, 0, err
			}
			p, err := s.pow10(max(b.e, -b.e))
			if err != nil {
				return nil, 0, 0, err
			}
			if err := s.cost(x, b.c); err != nil {
				return nil, 0, 0, err
			}
			x.Mul(x, b.c)
			if b.e >= 0 {
				x.Mul(x, p)
			} else {
				x.Quo(x, p)
			}
			if b.neg {
				x.Neg(x)
			}
			return s.expBig(x, w, uint(max(0, b.adj()+1)*3322/1000)+9)
		})
	}
	if err != nil {
		return nil, err
	}
	s.st |= dInexact | dRounded
	return s.fix(d.withSign(neg))
}

// toInt64 returns the absolute value of an integral number, or -1 if it is
// too large.
func (s *decState) toInt64(d *Decimal) (int64, error) {
	if d.adj() > 18 {
		return -1, nil
	}
	r, _, err := s.rescale(d, 0, rndDown)
	if err != nil {
		return 0, err
	}
	if !r.c.IsInt64() {
		return -1, nil
	}
	return r.c.Int64(), nil
}

// powInt multiplies repeatedly, with the working precision of libmpdec.
func (s *decState) powInt(a *Decimal, n uint64, b *Decimal, neg bool) (*Decimal, error) {
	w := s.even()
	w.prec += digits(b.c) + b.e + 2
	w.clamp = false
	base := a
	var err error
	if b.neg {
		w.prec++
		if base, err = w.quo(decNew(false, big1, 0), a); err != nil {
			return nil, err
		}
	}
	r := base
	top := 63
	for n>>uint(top)&1 == 0 {
		top--
	}
	for i := top - 1; i >= 0; i-- {
		if r, err = w.mul(r, r); err != nil {
			return nil, err
		}
		if n>>uint(i)&1 == 1 {
			if r, err = w.mul(r, base); err != nil {
				return nil, err
			}
		}
		if r.special() || r.zero() {
			break
		}
	}
	s.st |= w.st
	switch { // the direction of rounding still counts
	case r.kind == decInf:
		return s.overflow(neg), nil
	case r.zero():
		r = decNew(neg, big1, s.etiny()-2)
	}
	return s.fix(r.withSign(neg))
}

// ---- text ----

func decParse(text string) (*Decimal, bool) {
	t := strings.TrimSpace(strings.ReplaceAll(text, "_", ""))
	d := &Decimal{c: big0}
	if t != "" && (t[0] == '-' || t[0] == '+') {
		d.neg = t[0] == '-'
		t = t[1:]
	}
	num := func(s string) (*big.Int, bool) {
		for i := range len(s) {
			if s[i] < '0' || s[i] > '9' {
				return nil, false
			}
		}
		if s == "" {
			return big0, true
		}
		return new(big.Int).SetString(s, 10)
	}
	l := strings.ToLower(t)
	switch {
	case l == "inf" || l == "infinity":
		d.kind = decInf
		return d, true
	case strings.HasPrefix(l, "nan"), strings.HasPrefix(l, "snan"):
		d.kind = decNaN
		if l[0] == 's' {
			d.kind = decSNaN
			l = l[1:]
		}
		c, ok := num(l[3:])
		d.c = c
		return d, ok
	}
	mant, exp, hasExp := strings.Cut(l, "e")
	if hasExp {
		e, err := strconv.ParseInt(exp, 10, 64)
		if err != nil || exp == "" {
			return nil, false
		}
		d.e = e
	}
	whole, frac, _ := strings.Cut(mant, ".")
	if whole == "" && frac == "" {
		return nil, false
	}
	c, ok := num(whole + frac)
	if !ok {
		return nil, false
	}
	d.c, d.e = c, d.e-int64(len(frac))
	return d, d.e >= -3*decMax && d.e <= 3*decMax
}

func (d *Decimal) specialText() string {
	s := map[decKind]string{decInf: "Infinity", decNaN: "NaN", decSNaN: "sNaN"}[d.kind]
	if d.nan() && d.c.Sign() != 0 {
		s += d.c.String()
	}
	return s
}

// text is the conversion to a scientific or engineering string.
func (d *Decimal) text(eng, capital bool) string {
	sign := ""
	if d.neg {
		sign = "-"
	}
	if d.special() {
		return sign + d.specialText()
	}
	s := d.c.String()
	left := d.e + int64(len(s))
	var dot int64
	switch {
	case d.e <= 0 && left > -6:
		dot = left
	case !eng:
		dot = 1
	case s == "0":
		dot = pmod(left+1, 3) - 1
	default:
		dot = pmod(left-1, 3) + 1
	}
	whole, frac := splitAt(s, dot)
	if frac != "" {
		frac = "." + frac
	}
	if left != dot {
		e := "e"
		if capital {
			e = "E"
		}
		frac += e + signed(left-dot)
	}
	return sign + whole + frac
}

func pmod(a, m int64) int64 { return ((a % m) + m) % m }

func signed(n int64) string {
	if n >= 0 {
		return "+" + strconv.FormatInt(n, 10)
	}
	return strconv.FormatInt(n, 10)
}

// splitAt places the decimal point after dot digits.
func splitAt(s string, dot int64) (whole, frac string) {
	switch {
	case dot <= 0:
		return "0", strings.Repeat("0", int(-dot)) + s
	case dot >= int64(len(s)):
		return s + strings.Repeat("0", int(dot)-len(s)), ""
	}
	return s[:dot], s[dot:]
}
