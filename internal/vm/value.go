// Package vm executes compiled programs.
package vm

import (
	"math"
	"math/big"
	"strings"
	"unicode/utf8"

	"github.com/mind-vm/gpy/internal/compile"
)

// Value is a Python value. None, bool, int (64 bit) and float are stored
// inline; everything else is a pointer to an Object. The zero Value marks an
// unbound variable.
type Value struct {
	ref Object
	n   uint64
}

// Object is implemented by all heap objects and by the inline type tags.
type Object interface{ class() *Class }

type (
	intTag     struct{ _ byte }
	floatTag   struct{ _ byte }
	boolTag    struct{ _ byte }
	noneTag    struct{ _ byte }
	ellTag     struct{ _ byte }
	notImplTag struct{ _ byte }
)

var (
	tInt     = &intTag{}
	tFloat   = &floatTag{}
	tBool    = &boolTag{}
	tNone    = &noneTag{}
	tEll     = &ellTag{}
	tNotImpl = &notImplTag{}

	None    = Value{ref: tNone}
	True    = Value{tBool, 1}
	False   = Value{ref: tBool}
	Ellips  = Value{ref: tEll}
	NotImpl = Value{ref: tNotImpl}
)

func Int(i int64) Value     { return Value{tInt, uint64(i)} }
func Float(f float64) Value { return Value{tFloat, math.Float64bits(f)} }
func Bool(b bool) Value {
	if b {
		return True
	}
	return False
}
func obj(o Object) Value { return Value{ref: o} }

func (v Value) isNum() bool {
	switch v.ref.(type) {
	case *intTag, *floatTag, *boolTag, *BigInt:
		return true
	}
	return false
}
func (v Value) isNone() bool { _, ok := v.ref.(*noneTag); return ok }
func (v Value) bound() bool  { return v.ref != nil }
func (v Value) f() float64   { return math.Float64frombits(v.n) }

// asInt returns small ints and bools.
func (v Value) asInt() (int64, bool) {
	switch v.ref.(type) {
	case *intTag, *boolTag:
		return int64(v.n), true
	}
	return 0, false
}

// hdr is embedded in every heap object. mark holds the epoch of the memory
// tracer that last visited the object; static objects are shared between VMs
// and never written after initialization.
type hdr struct{ mark uint32 }

const static = ^uint32(0)

func (h *hdr) header() *hdr { return h }

type marked interface{ header() *hdr }

type Str struct {
	hdr
	s    string
	n    int // number of code points, -1 if unknown
	hash uint64
}

func (s *Str) length() int {
	if s.n < 0 {
		n := utf8.RuneCountInString(s.s)
		if s.mark == static {
			return n
		}
		s.n = n
	}
	return s.n
}
func (s *Str) ascii() bool { return s.length() == len(s.s) }

type Bytes struct {
	hdr
	b   []byte
	mut bool // a bytearray
}
type BigInt struct {
	hdr
	i *big.Int
}
type Tuple struct {
	hdr
	items []Value
	strs  []string // set for constant tuples of strings
	named *Class   // namedtuple class
}
type List struct {
	hdr
	items []Value
}
type Set struct {
	hdr
	d      table
	frozen bool
}
type Range struct {
	hdr
	start, stop, step, n int64
}
type Slice struct {
	hdr
	lo, hi, step Value
}
type Cell struct {
	hdr
	v Value
}

// fcode is linked code: constants are converted to values.
type fcode struct {
	*compile.Code
	consts []Value
	kids   []*fcode // by constant index
	extent int      // stack slots needed by a frame
	simple bool     // only plain positional parameters
	cells  bool
	nparam int
}

type Func struct {
	hdr
	code   *fcode
	mod    *Module
	defs   []Value
	kwdefs []Value
	free   []*Cell
	attrs  map[string]Value
	owner  *Class
}

type KW struct {
	names []string
	vals  []Value
}

func (k KW) get(n string) (Value, bool) {
	for i, x := range k.names {
		if x == n {
			return k.vals[i], true
		}
	}
	return Value{}, false
}

type NativeFn func(vm *VM, a []Value, kw KW) (Value, error)

type Native struct {
	hdr
	name string
	fn   NativeFn
	refs []Value // values captured by fn, for the memory tracer
	kind nativeKind
	self *Class // required class of the first argument, for builtin methods
}
type nativeKind uint8

const (
	nkFunc nativeKind = iota
	nkMethod
)

type Bound struct {
	hdr
	fn, self Value
}
type Module struct {
	hdr
	name    string
	file    string
	slots   []Value
	index   map[string]int // global name -> slot, shared with the program
	extra   map[string]Value
	names   []string // order of extra
	builtin []bool   // slots prefilled with a builtin
	doc     Value
}
type Property struct {
	hdr
	get, set, del Value
	doc           Value
	cached        string // functools.cached_property
}
type StaticMethod struct {
	hdr
	fn Value
}
type ClassMethod struct {
	hdr
	fn Value
}
type Super struct {
	hdr
	cls  *Class
	self Value
	of   *Class
}

// Class is a Python type, builtin or user defined.
type Class struct {
	hdr
	name      string
	module    string
	qual      string
	bases     []*Class
	mro       []*Class
	attrs     map[string]Value
	order     []string
	annots    [][2]string
	doc       Value
	new       func(vm *VM, cls *Class, a []Value, kw KW) (Value, error)
	user      bool
	exc       bool
	cache     map[string]Value
	ver       uint32
	enum      *enumInfo
	data      *dataInfo
	named     []string // namedtuple fields
	native    *Class   // builtin type this class extends
	checkable bool     // protocol usable with isinstance
	mixin     *Class   // str or int mixed into an enum
	abstr     []string
	kw        KW // class keywords until the body has run
}

// Instance is an instance of a user class or an exception.
type Instance struct {
	hdr
	cls   *Class
	shape *shape
	slots []Value
	exc   *excData
	data  Value // builtin value of classes extending dict, list, str, ...
}

type excData struct {
	args    Value
	cause   Value
	context Value
	tb      []TraceEntry
}

// TraceEntry is one line of a traceback, innermost first.
type TraceEntry struct {
	File string
	Line int
	Func string
}

type shape struct {
	names []string
	idx   map[string]int
	next  map[string]*shape
}

func (s *shape) find(n string) int {
	if s.idx != nil {
		if i, ok := s.idx[n]; ok {
			return i
		}
		return -1
	}
	for i, x := range s.names {
		if x == n {
			return i
		}
	}
	return -1
}

func (vm *VM) extend(s *shape, n string) *shape {
	if t := s.next[n]; t != nil {
		return t
	}
	t := &shape{names: append(s.names[:len(s.names):len(s.names)], n)}
	vm.charge(int64(80 + 16*len(t.names)))
	vm.shapeMem += int64(80 + 16*len(t.names))
	if len(t.names) > 8 {
		t.idx = make(map[string]int, len(t.names))
		for i, x := range t.names {
			t.idx[x] = i
		}
		vm.charge(int64(40 * len(t.names)))
		vm.shapeMem += int64(40 * len(t.names))
	}
	if s.next == nil {
		s.next = map[string]*shape{}
	}
	s.next[n] = t
	return t
}

func (vm *VM) setSlot(o *Instance, n string, v Value) {
	if i := o.shape.find(n); i >= 0 {
		o.slots[i] = v
		return
	}
	o.shape = vm.extend(o.shape, n)
	c := cap(o.slots)
	o.slots = append(o.slots, v)
	if c != cap(o.slots) {
		vm.charge(int64(24 * (cap(o.slots) - c)))
	}
}

func (o *Instance) getSlot(n string) (Value, bool) {
	if i := o.shape.find(n); i >= 0 {
		return o.slots[i], true
	}
	return Value{}, false
}

func (vm *VM) delSlot(o *Instance, n string) bool {
	i := o.shape.find(n)
	if i < 0 {
		return false
	}
	sh := vm.rootShape
	vals := make([]Value, 0, len(o.slots))
	for j, x := range o.shape.names {
		if j != i {
			sh = vm.extend(sh, x)
			vals = append(vals, o.slots[j])
		}
	}
	vm.work(len(vals))
	o.shape, o.slots = sh, vals
	return true
}

func (*intTag) class() *Class       { return clsInt }
func (*floatTag) class() *Class     { return clsFloat }
func (*boolTag) class() *Class      { return clsBool }
func (*noneTag) class() *Class      { return clsNone }
func (*ellTag) class() *Class       { return clsEllipsis }
func (*notImplTag) class() *Class   { return clsNotImpl }
func (*Str) class() *Class          { return clsStr }
func (*BigInt) class() *Class       { return clsInt }
func (*List) class() *Class         { return clsList }
func (*Range) class() *Class        { return clsRange }
func (*Slice) class() *Class        { return clsSlice }
func (*Cell) class() *Class         { return clsCell }
func (*Func) class() *Class         { return clsFunction }
func (*Native) class() *Class       { return clsNative }
func (*Bound) class() *Class        { return clsMethod }
func (*Module) class() *Class       { return clsModule }
func (*Property) class() *Class     { return clsProperty }
func (*StaticMethod) class() *Class { return clsStaticMethod }
func (*ClassMethod) class() *Class  { return clsClassMethod }
func (*Super) class() *Class        { return clsSuper }
func (*Class) class() *Class        { return clsType }
func (o *Instance) class() *Class   { return o.cls }
func (d *Dict) class() *Class       { return d.cls }
func (t *Tuple) class() *Class {
	if t.named != nil {
		return t.named
	}
	return clsTuple
}
func (s *Set) class() *Class {
	if s.frozen {
		return clsFrozenSet
	}
	return clsSet
}

func (c *Class) isSub(p *Class) bool {
	if c == p {
		return true
	}
	for _, m := range c.mro {
		if m == p {
			return true
		}
	}
	return false
}

func (c *Class) find(n string) (Value, bool) {
	for _, m := range c.mro {
		if v, ok := m.attrs[n]; ok {
			return v, true
		}
	}
	return Value{}, false
}

// lookup finds a class attribute through the method resolution order.
func (vm *VM) lookup(c *Class, n string) (Value, bool) {
	if !c.user {
		return c.find(n)
	}
	if c.ver != vm.classVer || c.cache == nil {
		c.ver = vm.classVer
		c.cache = make(map[string]Value, 8)
	}
	if v, ok := c.cache[n]; ok {
		return v, v.bound()
	}
	v, ok := c.find(n)
	if len(c.cache) < 128 {
		c.cache[n] = v
	}
	return v, ok
}

func setAttr(c *Class, n string, v Value) {
	if _, ok := c.attrs[n]; !ok {
		c.order = append(c.order, n)
	}
	c.attrs[n] = v
}

// ---- constructors ----

var asciiStr [128]*Str
var emptyStr = &Str{hdr: hdr{static}, hash: hashString("")}
var emptyTuple = &Tuple{hdr: hdr{static}}

func init() {
	for i := range asciiStr {
		s := string(rune(i))
		asciiStr[i] = &Str{hdr: hdr{static}, s: s, n: 1, hash: hashString(s)}
	}
}

func staticStr(s string) *Str {
	return &Str{hdr: hdr{static}, s: s, n: utf8.RuneCountInString(s), hash: hashString(s)}
}

// str creates a string value and charges it. s must not alias a larger
// string that belongs to the script; use sub for that.
func (vm *VM) str(s string) Value {
	if len(s) <= 1 {
		if s == "" {
			return obj(emptyStr)
		}
		if s[0] < 128 {
			return obj(asciiStr[s[0]])
		}
	}
	vm.charge(int64(48 + len(s)))
	return obj(&Str{s: s, n: -1})
}

// sub creates a string from a part of another one. The bytes are copied:
// otherwise a tiny slice could keep a huge string alive unnoticed.
func (vm *VM) sub(s string) Value {
	if len(s) > 1 {
		vm.work(len(s) / 64)
		s = strings.Clone(s)
	}
	return vm.str(s)
}

func (vm *VM) list(items []Value) Value {
	vm.charge(int64(48 + 24*cap(items)))
	return obj(&List{items: items})
}

func (vm *VM) tuple(items []Value) Value {
	if len(items) == 0 {
		return obj(emptyTuple)
	}
	vm.charge(int64(80 + 24*cap(items)))
	return obj(&Tuple{items: items})
}

func (vm *VM) tupleOf(v ...Value) Value { return vm.tuple(v) }

func (vm *VM) bytes(b []byte) Value {
	vm.charge(int64(48 + cap(b)))
	return obj(&Bytes{b: b})
}

func (vm *VM) bigInt(b *big.Int) Value {
	if b.IsInt64() {
		return Int(b.Int64())
	}
	vm.charge(int64(112 + b.BitLen()/8))
	return obj(&BigInt{i: b})
}

func (vm *VM) cell(v Value) *Cell {
	vm.charge(40)
	return &Cell{v: v}
}

// push appends to a list, charging the growth of its backing array.
func (vm *VM) push(l *List, v Value) error {
	if len(l.items) == cap(l.items) {
		n := cap(l.items)*3/2 + 4
		if n > 4096 {
			if err := vm.reserve(int64(24 * n)); err != nil {
				return err
			}
		}
		vm.charge(int64(24 * (n - cap(l.items))))
		items := make([]Value, len(l.items), n)
		copy(items, l.items)
		l.items = items
	}
	l.items = append(l.items, v)
	return nil
}

// link converts code constants to values shared by all VMs.
func link(c *compile.Code) *fcode {
	f := &fcode{Code: c, consts: make([]Value, len(c.Consts)), kids: make([]*fcode, len(c.Consts))}
	for i, k := range c.Consts {
		if kc, ok := k.(*compile.Code); ok {
			f.kids[i] = link(kc)
			f.consts[i] = None
			continue
		}
		f.consts[i] = constant(k)
	}
	f.nparam = c.NPos + c.NKwOnly + int(b2i(c.VarArgs)+b2i(c.KwArgs))
	f.simple = c.NKwOnly == 0 && !c.VarArgs && !c.KwArgs && c.Kind == compile.KindFunction
	f.cells = len(c.Cells) > 0
	f.extent = c.NLocals() + c.MaxStack + 2
	return f
}

func constant(k any) Value {
	switch k := k.(type) {
	case nil:
		return None
	case bool:
		return Bool(k)
	case int64:
		return Int(k)
	case float64:
		return Float(k)
	case *big.Int:
		return obj(&BigInt{hdr{static}, k})
	case string:
		if len(k) == 1 && k[0] < 128 {
			return obj(asciiStr[k[0]])
		}
		return obj(staticStr(k))
	case []byte:
		return obj(&Bytes{hdr: hdr{static}, b: k})
	case compile.Tuple:
		t := &Tuple{hdr: hdr{static}, items: make([]Value, len(k)), strs: make([]string, 0, len(k))}
		for i, x := range k {
			t.items[i] = constant(x)
			if s, ok := x.(string); ok {
				t.strs = append(t.strs, s)
			}
		}
		return obj(t)
	}
	return Ellips
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
