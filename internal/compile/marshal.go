package compile

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"math/big"

	"github.com/mind-vm/gpy/internal/syntax"
)

// FormatVersion changes whenever the bytecode changes incompatibly.
const FormatVersion = 3

var magic = []byte("gpyc")

// ErrFormat is returned for damaged or incompatible compiled programs.
var ErrFormat = errors.New("not a compatible compiled gpy program")

type writer struct{ b []byte }

func (w *writer) u(v uint64)  { w.b = binary.AppendUvarint(w.b, v) }
func (w *writer) i(v int64)   { w.b = binary.AppendVarint(w.b, v) }
func (w *writer) s(s string)  { w.u(uint64(len(s))); w.b = append(w.b, s...) }
func (w *writer) flag(v bool) { w.b = append(w.b, byte(b2i(v))) }
func (w *writer) ss(v []string) {
	w.u(uint64(len(v)))
	for _, s := range v {
		w.s(s)
	}
}
func (w *writer) i32s(v []int32) {
	w.u(uint64(len(v)))
	for _, x := range v {
		w.i(int64(x))
	}
}

func (w *writer) konst(v any) {
	tag := func(b byte) { w.b = append(w.b, b) }
	switch v := v.(type) {
	case nil:
		tag('N')
	case bool:
		tag('b')
		w.flag(v)
	case int64:
		tag('i')
		w.i(v)
	case *big.Int:
		tag('I')
		w.flag(v.Sign() < 0)
		w.s(string(v.Bytes()))
	case float64:
		tag('f')
		w.b = binary.LittleEndian.AppendUint64(w.b, math.Float64bits(v))
	case string:
		tag('s')
		w.s(v)
	case []byte:
		tag('y')
		w.s(string(v))
	case syntax.Ellipsis:
		tag('.')
	case Tuple:
		tag('(')
		w.u(uint64(len(v)))
		for _, x := range v {
			w.konst(x)
		}
	case *Code:
		tag('c')
		w.code(v)
	default:
		panic(fmt.Sprintf("compile: cannot marshal %T", v))
	}
}

func (w *writer) code(c *Code) {
	w.s(c.Name)
	w.s(c.Qual)
	w.s(c.File)
	w.s(c.Doc)
	w.flag(c.HasDoc)
	w.u(uint64(c.Kind))
	w.i(int64(c.Line))
	w.u(uint64(len(c.Ins)))
	for _, x := range c.Ins {
		w.u(uint64(x))
	}
	prev := int32(0)
	for _, l := range c.Lines {
		w.i(int64(l - prev))
		prev = l
	}
	for _, l := range c.Cols {
		w.i(int64(l))
	}
	w.u(uint64(len(c.Consts)))
	for _, k := range c.Consts {
		w.konst(k)
	}
	w.ss(c.Names)
	w.ss(c.LocalNames)
	for _, n := range []int{c.NPos, c.NPosOnly, c.NKwOnly, c.NDefaults, c.MaxStack} {
		w.u(uint64(n))
	}
	w.flag(c.VarArgs)
	w.flag(c.KwArgs)
	w.flag(c.KwDefaults)
	w.i32s(c.Cells)
	w.ss(c.FreeNames)
	w.i32s(c.FreeSrc)
	w.u(uint64(len(c.Exc)))
	for _, e := range c.Exc {
		w.i32s([]int32{e.Start, e.End, e.Target, e.Depth})
	}
	w.u(uint64(len(c.Handled)))
	for _, e := range c.Handled {
		w.i32s([]int32{e.Start, e.End, e.Slot})
	}
	w.i(int64(c.ClassCell))
}

func (w *writer) module(m *Module) {
	w.s(m.Name)
	w.s(m.File)
	w.flag(m.Package)
	w.ss(m.Globals)
	w.u(uint64(m.Places))
	w.code(m.Code)
}

// Marshal serializes a program. The checksum detects damage, not tampering.
func (p *Program) Marshal() []byte {
	w := &writer{}
	w.module(p.Main)
	w.u(uint64(len(p.Modules)))
	for _, m := range p.Modules {
		w.module(m)
	}
	out := append([]byte{}, magic...)
	out = append(out, FormatVersion)
	out = binary.LittleEndian.AppendUint32(out, crc32.ChecksumIEEE(w.b))
	return append(out, w.b...)
}

type reader struct {
	b     []byte
	depth int
}

func (r *reader) bad() { panic(ErrFormat) }
func (r *reader) u() uint64 {
	v, n := binary.Uvarint(r.b)
	if n <= 0 {
		r.bad()
	}
	r.b = r.b[n:]
	return v
}
func (r *reader) i() int64 {
	v, n := binary.Varint(r.b)
	if n <= 0 {
		r.bad()
	}
	r.b = r.b[n:]
	return v
}
func (r *reader) n() int {
	v := r.u()
	if v > uint64(len(r.b)) {
		r.bad()
	}
	return int(v)
}
func (r *reader) byte() byte {
	if len(r.b) == 0 {
		r.bad()
	}
	v := r.b[0]
	r.b = r.b[1:]
	return v
}
func (r *reader) flag() bool { return r.byte() != 0 }
func (r *reader) s() string {
	n := r.n()
	s := string(r.b[:n])
	r.b = r.b[n:]
	return s
}
func (r *reader) ss() []string {
	v := make([]string, r.n())
	for i := range v {
		v[i] = r.s()
	}
	return v
}
func (r *reader) i32s() []int32 {
	v := make([]int32, r.n())
	for i := range v {
		v[i] = int32(r.i())
	}
	return v
}

func (r *reader) konst() any {
	if r.depth++; r.depth > 1000 {
		r.bad()
	}
	defer func() { r.depth-- }()
	switch r.byte() {
	case 'N':
		return nil
	case 'b':
		return r.flag()
	case 'i':
		return r.i()
	case 'I':
		neg := r.flag()
		b := new(big.Int).SetBytes([]byte(r.s()))
		if neg {
			b.Neg(b)
		}
		return b
	case 'f':
		if len(r.b) < 8 {
			r.bad()
		}
		f := math.Float64frombits(binary.LittleEndian.Uint64(r.b))
		r.b = r.b[8:]
		return f
	case 's':
		return r.s()
	case 'y':
		return []byte(r.s())
	case '.':
		return syntax.Ellipsis{}
	case '(':
		t := make(Tuple, r.n())
		for i := range t {
			t[i] = r.konst()
		}
		return t
	case 'c':
		return r.code()
	}
	r.bad()
	return nil
}

func (r *reader) code() *Code {
	c := &Code{Name: r.s(), Qual: r.s(), File: r.s(), Doc: r.s(), HasDoc: r.flag()}
	c.Kind = Kind(r.u())
	c.Line = int32(r.i())
	c.Ins = make([]uint32, r.n())
	for i := range c.Ins {
		c.Ins[i] = uint32(r.u())
	}
	c.Lines = make([]int32, len(c.Ins))
	prev := int32(0)
	for i := range c.Lines {
		prev += int32(r.i())
		c.Lines[i] = prev
	}
	c.Cols = make([]int32, len(c.Ins))
	for i := range c.Cols {
		c.Cols[i] = int32(r.i())
	}
	c.Consts = make([]any, r.n())
	for i := range c.Consts {
		c.Consts[i] = r.konst()
	}
	c.Names = r.ss()
	c.LocalNames = r.ss()
	for _, p := range []*int{&c.NPos, &c.NPosOnly, &c.NKwOnly, &c.NDefaults, &c.MaxStack} {
		v := r.u()
		if v > 1<<20 {
			r.bad()
		}
		*p = int(v)
	}
	c.VarArgs, c.KwArgs, c.KwDefaults = r.flag(), r.flag(), r.flag()
	c.Cells = r.i32s()
	c.FreeNames = r.ss()
	c.FreeSrc = r.i32s()
	c.Exc = make([]ExcEntry, r.n())
	for i := range c.Exc {
		e := r.i32s()
		if len(e) != 4 {
			r.bad()
		}
		c.Exc[i] = ExcEntry{e[0], e[1], e[2], e[3]}
	}
	c.Handled = make([]Handled, r.n())
	for i := range c.Handled {
		e := r.i32s()
		if len(e) != 3 {
			r.bad()
		}
		c.Handled[i] = Handled{e[0], e[1], e[2]}
	}
	c.ClassCell = int32(r.i())
	return c
}

func (r *reader) module() *Module {
	m := &Module{Name: r.s(), File: r.s(), Package: r.flag(), Globals: r.ss()}
	if n := r.u(); n <= maxTotal {
		m.Places = int(n)
	} else {
		r.bad()
	}
	m.Code = r.code()
	return m
}

// Unmarshal loads a program written by Marshal. Only load programs from
// trusted storage: bytecode is not verified.
func Unmarshal(b []byte) (p *Program, err error) {
	defer func() {
		if e := recover(); e != nil {
			p, err = nil, ErrFormat
		}
	}()
	h := len(magic) + 5
	if len(b) < h || !bytes.Equal(b[:4], magic) {
		return nil, ErrFormat
	}
	if b[4] != FormatVersion {
		return nil, fmt.Errorf("%w: format version %d, want %d", ErrFormat, b[4], FormatVersion)
	}
	if binary.LittleEndian.Uint32(b[5:]) != crc32.ChecksumIEEE(b[h:]) {
		return nil, fmt.Errorf("%w: checksum mismatch", ErrFormat)
	}
	r := &reader{b: b[h:]}
	p = &Program{Main: r.module()}
	n := r.n()
	for range n {
		p.Modules = append(p.Modules, r.module())
	}
	return p, nil
}
