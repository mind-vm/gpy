package vm

import (
	"context"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/mind-vm/gpy/internal/syntax"
)

type params [8]Value

// parse binds native arguments. Names after "*" are keyword-only, names
// before "/" are positional-only. The first min parameters are required.
func (vm *VM) parse(fn string, a []Value, kw KW, p *params, min int, names ...string) error {
	n, star, posOnly := 0, -1, 0
	for _, x := range names {
		switch x {
		case "*":
			star = n
		case "/":
			posOnly = n
		default:
			n++
		}
	}
	maxPos := n
	if star >= 0 {
		maxPos = star
	}
	if len(a) > maxPos {
		if min == maxPos {
			if maxPos == 0 {
				return vm.raise(excTypeError, "%s() takes no arguments (%d given)", fn, len(a))
			}
			if maxPos == 1 {
				return vm.raise(excTypeError, "%s() takes exactly one argument (%d given)", fn, len(a))
			}
			return vm.raise(excTypeError, "%s expected %d arguments, got %d", fn, maxPos, len(a))
		}
		return vm.raise(excTypeError, "%s expected at most %d argument%s, got %d", fn, maxPos, plural(maxPos), len(a))
	}
	copy(p[:], a)
	for i, k := range kw.names {
		j, found := 0, -1
		for _, x := range names {
			if x == "*" || x == "/" {
				continue
			}
			if x == k && j >= posOnly {
				found = j
			}
			j++
		}
		if found < 0 {
			return vm.raise(excTypeError, "%s() got an unexpected keyword argument '%s'", fn, k)
		}
		if p[found].ref != nil {
			return vm.raise(excTypeError, "argument for %s() given by name ('%s') and position (%d)", fn, k, found+1)
		}
		p[found] = kw.vals[i]
	}
	for i := range min {
		if p[i].ref == nil {
			if len(kw.names) == 0 && (star < 0 && min == n || min == maxPos) {
				if min == 1 {
					return vm.raise(excTypeError, "%s() takes exactly one argument (%d given)", fn, len(a))
				}
				return vm.raise(excTypeError, "%s expected %d arguments, got %d", fn, min, len(a))
			}
			return vm.raise(excTypeError, "%s expected at least %d argument%s, got %d", fn, min, plural(min), len(a))
		}
	}
	return nil
}

func (vm *VM) strArg(v Value, fn string) (string, error) {
	if s, ok := unwrapEnum(v).ref.(*Str); ok {
		return s.s, nil
	}
	return "", vm.raise(excTypeError, "%s argument must be str, not %s", fn, typeName(v))
}

var builtins = map[string]Value{}

// Builtins lists the names available without import.
func Builtins() []string {
	out := make([]string, 0, len(builtins))
	for n := range builtins {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Modules lists the built-in modules.
func Modules() []string {
	out := make([]string, 0, len(stdlib))
	for n := range stdlib {
		out = append(out, n)
	}
	for n := range pylib {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// ModuleNames lists the names a builtin module provides, or nil. The module
// is loaded for that: only then the names of a star import are known.
func ModuleNames(name string) []string {
	if n, ok := moduleNameCache.Load(name); ok {
		return n.([]string)
	}
	if !HasModule(name) {
		return nil
	}
	vm := New(Options{})
	defer vm.Close()
	vm.prog = &Program{mods: map[string]*progModule{}}
	vm.begin(context.Background())
	m, err := vm.importModule(name)
	if err != nil {
		return nil
	}
	var out []string
	for _, n := range moduleNames(m) {
		if pylib[name] == nil || !strings.HasPrefix(n, "_") {
			out = append(out, n)
		}
	}
	moduleNameCache.Store(name, out)
	return out
}

var moduleNameCache sync.Map

var stdlib = map[string]func(vm *VM) (*Module, error){}

func init() {
	for _, c := range excClasses {
		if c.module == "builtins" {
			builtins[c.name] = obj(c)
		}
	}
	builtins["IOError"] = obj(excOSError)
	builtins["EnvironmentError"] = obj(excOSError)
	for _, c := range []*Class{clsObject, clsType, clsInt, clsBool, clsFloat, clsStr, clsBytes, clsList, clsTuple, clsDict, clsSet,
		clsFrozenSet, clsRange, clsSlice, clsProperty, clsStaticMethod, clsClassMethod, clsSuper, clsMap, clsFilter, clsZip, clsEnumerate, clsReversed} {
		builtins[c.name] = obj(c)
	}
	builtins["Ellipsis"] = Ellips
	builtins["NotImplemented"] = NotImpl
	builtins["__debug__"] = True
	for n, f := range builtinFuncs {
		builtins[n] = staticFn(n, f)
	}
}

func (vm *VM) toInt(v Value) (Value, error) {
	switch o := v.ref.(type) {
	case *intTag, *BigInt:
		return v, nil
	case *boolTag:
		return Int(int64(v.n)), nil
	case *floatTag:
		f := v.f()
		if math.IsNaN(f) {
			return None, vm.raise(excValueError, "cannot convert float NaN to integer")
		}
		if math.IsInf(f, 0) {
			return None, vm.raise(excOverflow, "cannot convert float infinity to integer")
		}
		f = math.Trunc(f)
		if math.Abs(f) < 1<<62 {
			return Int(int64(f)), nil
		}
		b, _ := big.NewFloat(f).Int(nil)
		return vm.bigInt(b), nil
	case *Decimal:
		return vm.decToInt(o, rndDown)
	case *Instance:
		for _, n := range []string{"__int__", "__index__", "__trunc__"} {
			if f, ok := vm.lookup(o.cls, n); ok {
				r, err := vm.callArgs(f, v)
				if err == nil && !isIntLike(r) {
					return None, vm.raise(excTypeError, "%s returned non-int (type %s)", n, typeName(r))
				}
				return r, err
			}
		}
		if o.cls.mixin != nil {
			return vm.toInt(unwrapEnum(v))
		}
	}
	return None, vm.raise(excTypeError, "int() argument must be a string, a bytes-like object or a real number, not '%s'", typeName(v))
}

func (vm *VM) parseInt(s string, base int) (Value, error) {
	bad := func() (Value, error) {
		return None, vm.raise(excValueError, "invalid literal for int() with base %d: %s", base, quoteStr(s))
	}
	t := strings.TrimSpace(s)
	neg := false
	if t != "" && (t[0] == '+' || t[0] == '-') {
		neg = t[0] == '-'
		t = t[1:]
	}
	b := base
	if len(t) > 2 && t[0] == '0' {
		p := map[byte]int{'x': 16, 'X': 16, 'o': 8, 'O': 8, 'b': 2, 'B': 2}[t[1]]
		if p != 0 && (b == 0 || b == p) {
			b = p
			t = strings.TrimPrefix(t[2:], "_")
		}
	}
	if b == 0 {
		b = 10
		if len(t) > 1 && t[0] == '0' && strings.Trim(t, "0_") != "" {
			return bad()
		}
	}
	if t == "" || t[0] == '_' || t[len(t)-1] == '_' || strings.Contains(t, "__") || t[0] == '+' || t[0] == '-' {
		return bad()
	}
	t = strings.ReplaceAll(t, "_", "")
	if i, err := strconv.ParseInt(t, b, 64); err == nil {
		if neg {
			i = -i
		}
		return Int(i), nil
	}
	if len(t) > maxDigits && b&(b-1) != 0 {
		return None, vm.raise(excValueError, "Exceeds the limit (%d digits) for integer string conversion: value has %d digits", maxDigits, len(t))
	}
	if err := vm.bigSize(len(t)); err != nil {
		return None, err
	}
	r, ok := new(big.Int).SetString(t, b)
	if !ok {
		return bad()
	}
	if neg {
		r.Neg(r)
	}
	return vm.bigInt(r), nil
}

func (vm *VM) parseFloat(s string) (Value, error) {
	t := strings.ToLower(strings.TrimSpace(s))
	switch strings.TrimLeft(t, "+-") {
	case "inf", "infinity", "nan":
		if strings.Count(t, "+")+strings.Count(t, "-") <= 1 {
			f, _ := strconv.ParseFloat(t, 64)
			return Float(f), nil
		}
	}
	if t != "" && !strings.ContainsAny(t, "xpin") && !strings.HasPrefix(t, "_") && !strings.HasSuffix(t, "_") && !strings.Contains(t, "__") {
		f, err := strconv.ParseFloat(strings.ReplaceAll(t, "_", ""), 64)
		if err == nil || math.IsInf(f, 0) {
			return Float(f), nil
		}
	}
	return None, vm.raise(excValueError, "could not convert string to float: %s", quoteStr(s))
}

func (vm *VM) toFloatValue(v Value) (Value, error) {
	if s, ok := v.ref.(*Str); ok {
		return vm.parseFloat(s.s)
	}
	f, ok, err := vm.toFloat(v)
	if err != nil {
		return None, err
	}
	if ok {
		return Float(f), nil
	}
	if d, is := v.ref.(*Decimal); is {
		f, err := vm.decToFloat(d)
		return Float(f), err
	}
	if o, is := v.ref.(*Instance); is {
		for _, n := range []string{"__float__", "__index__"} {
			if m, ok := vm.lookup(o.cls, n); ok {
				r, err := vm.callArgs(m, v)
				if err != nil {
					return None, err
				}
				f, _, err := vm.toFloat(r)
				return Float(f), err
			}
		}
		if o.cls.mixin != nil {
			return vm.toFloatValue(unwrapEnum(v))
		}
	}
	return None, vm.raise(excTypeError, "float() argument must be a string or a real number, not '%s'", typeName(v))
}

func init() {
	clsNone.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) { return None, nil }
	clsInt.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("int", a, kw, &p, 0, "x", "/", "base"); err != nil {
			return None, err
		}
		if p[0].ref == nil {
			return Int(0), nil
		}
		base := 10
		if p[1].ref != nil {
			b, err := vm.index(p[1], "")
			if err != nil {
				return None, err
			}
			if b != 0 && (b < 2 || b > 36) {
				return None, vm.raise(excValueError, "int() base must be >= 2 and <= 36, or 0")
			}
			base = b
			_, isB := p[0].ref.(*Bytes)
			if _, ok := p[0].ref.(*Str); !ok && !isB {
				return None, vm.raise(excTypeError, "int() can't convert non-string with explicit base")
			}
		}
		switch s := p[0].ref.(type) {
		case *Str:
			return vm.parseInt(s.s, base)
		case *Bytes:
			return vm.parseInt(string(s.b), base)
		}
		return vm.toInt(p[0])
	}
	clsBool.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("bool", a, kw, &p, 0, "x", "/"); err != nil || len(a) == 0 {
			return False, err
		}
		t, err := vm.truth(p[0])
		return Bool(t), err
	}
	clsFloat.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("float", a, kw, &p, 0, "x", "/"); err != nil {
			return None, err
		}
		if len(a) == 0 {
			return Float(0), nil
		}
		return vm.toFloatValue(p[0])
	}
	clsStr.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("str", a, kw, &p, 0, "object", "encoding", "errors"); err != nil {
			return None, err
		}
		if p[0].ref == nil {
			return obj(emptyStr), nil
		}
		if b, ok := p[0].ref.(*Bytes); ok && (p[1].ref != nil || p[2].ref != nil) {
			return vm.decode(b.b, p[1], p[2])
		}
		return vm.strValue(p[0])
	}
	clsBytes.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("bytes", a, kw, &p, 0, "source", "encoding", "errors"); err != nil {
			return None, err
		}
		switch o := p[0].ref.(type) {
		case nil:
			return vm.bytes(nil), nil
		case *Str:
			if p[1].ref == nil {
				return None, vm.raise(excTypeError, "string argument without an encoding")
			}
			return vm.encode(o.s, p[1], p[2])
		case *Bytes:
			if !o.mut {
				return p[0], nil
			}
			b, err := vm.byteSeq(p[0])
			return vm.bytes(b), err
		case *intTag:
			n := int64(p[0].n)
			if n < 0 {
				return None, vm.raise(excValueError, "negative count")
			}
			if err := vm.reserve(n); err != nil {
				return None, err
			}
			return vm.bytes(make([]byte, n)), nil
		}
		var b []byte
		err := vm.each(p[0], func(v Value) error {
			i, err := vm.index(v, "")
			if err != nil {
				return err
			}
			if i < 0 || i > 255 {
				return vm.raise(excValueError, "bytes must be in range(0, 256)")
			}
			b = append(b, byte(i))
			return nil
		})
		return vm.bytes(b), err
	}
	clsList.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("list", a, kw, &p, 0, "iterable", "/"); err != nil || len(a) == 0 {
			return vm.list(nil), err
		}
		l, err := vm.collect(p[0])
		return obj(l), err
	}
	clsTuple.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("tuple", a, kw, &p, 0, "iterable", "/"); err != nil || len(a) == 0 {
			return obj(emptyTuple), err
		}
		if t, ok := p[0].ref.(*Tuple); ok && t.named == nil {
			return p[0], nil
		}
		l, err := vm.collect(p[0])
		return vm.tuple(l.items), err
	}
	newSet := func(frozen bool) func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		return func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse(cls.name, a, kw, &p, 0, "iterable", "/"); err != nil {
				return None, err
			}
			s := vm.set()
			if len(a) > 0 {
				defer vm.pin(obj(s))()
				if o, ok := a[0].ref.(*Set); ok {
					if o.frozen && frozen {
						return a[0], nil
					}
					if err := s.d.copyFrom(vm, &o.d); err != nil {
						return None, err
					}
				} else if err := vm.setUpdate(s, a[0]); err != nil {
					return None, err
				}
			}
			s.frozen = frozen
			return obj(s), nil
		}
	}
	clsSet.new = newSet(false)
	clsFrozenSet.new = newSet(true)
	clsDict.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		if len(a) > 1 {
			return None, vm.raise(excTypeError, "dict expected at most 1 argument, got %d", len(a))
		}
		d := vm.dict()
		if cls == clsOrderedDict {
			d.cls = cls
		}
		defer vm.pin(obj(d))()
		return obj(d), vm.fillDict(d, a, kw)
	}
	clsOrderedDict.new = clsDict.new
	clsRange.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		if len(a) == 0 || len(a) > 3 || len(kw.names) > 0 {
			return None, vm.raise(excTypeError, "range expected 1 to 3 arguments, got %d", len(a))
		}
		var v [3]int
		for i, x := range a {
			n, err := vm.index(x, "")
			if err != nil {
				return None, err
			}
			v[i] = n
		}
		lo, hi, step := int64(0), int64(v[0]), int64(1)
		if len(a) > 1 {
			lo, hi = int64(v[0]), int64(v[1])
		}
		if len(a) == 3 {
			step = int64(v[2])
		}
		if step == 0 {
			return None, vm.raise(excValueError, "range() arg 3 must not be zero")
		}
		if max(lo, -lo, hi, -hi) > 1<<62 || lo == math.MinInt64 || hi == math.MinInt64 || step == math.MinInt64 {
			return None, vm.raise(excOverflow, "range() arguments too large")
		}
		n := int64(0)
		if step > 0 && hi > lo {
			n = (hi-lo-1)/step + 1
		} else if step < 0 && hi < lo {
			n = (lo-hi-1)/-step + 1
		}
		vm.charge(48)
		return obj(&Range{start: lo, stop: hi, step: step, n: n}), nil
	}
	clsSlice.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		s := &Slice{lo: None, hi: None, step: None}
		switch len(a) {
		case 1:
			s.hi = a[0]
		case 2:
			s.lo, s.hi = a[0], a[1]
		case 3:
			s.lo, s.hi, s.step = a[0], a[1], a[2]
		default:
			return None, vm.raise(excTypeError, "slice expected at least 1 argument, got %d", len(a))
		}
		vm.charge(88)
		return obj(s), nil
	}
	clsType.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		if len(a) == 1 {
			return obj(a[0].ref.class()), nil
		}
		if len(a) != 3 {
			return None, vm.raise(excTypeError, "type() takes 1 or 3 arguments")
		}
		return vm.makeType(a, kw)
	}
	clsProperty.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("property", a, kw, &p, 0, "fget", "fset", "fdel", "doc"); err != nil {
			return None, err
		}
		vm.charge(120)
		if p[3].ref == nil && p[0].ref != nil {
			p[3], _ = vm.getAttr(p[0], "__doc__")
		}
		return obj(&Property{get: p[0], set: p[1], del: p[2], doc: p[3]}), nil
	}
	accessor := func(set func(p *Property, f Value)) NativeFn {
		return func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) != 2 {
				return None, vm.raise(excTypeError, "expected 1 argument")
			}
			p := *a[0].ref.(*Property)
			p.hdr = hdr{}
			set(&p, a[1])
			vm.charge(120)
			return obj(&p), nil
		}
	}
	def(clsProperty, map[string]NativeFn{
		"getter":  accessor(func(p *Property, f Value) { p.get = f }),
		"setter":  accessor(func(p *Property, f Value) { p.set = f }),
		"deleter": accessor(func(p *Property, f Value) { p.del = f }),
	})
	clsStaticMethod.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		if len(a) != 1 {
			return None, vm.raise(excTypeError, "staticmethod expected 1 argument, got %d", len(a))
		}
		vm.charge(40)
		return obj(&StaticMethod{fn: a[0]}), nil
	}
	clsClassMethod.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		if len(a) != 1 {
			return None, vm.raise(excTypeError, "classmethod expected 1 argument, got %d", len(a))
		}
		vm.charge(40)
		return obj(&ClassMethod{fn: a[0]}), nil
	}
	clsSuper.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		if len(a) != 2 {
			return None, vm.raise(excRuntimeError, "super(): no arguments")
		}
		return vm.makeSuper(a[0], a[1])
	}
	clsMap.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		if len(a) < 2 {
			return None, vm.raise(excTypeError, "map() must have at least two arguments.")
		}
		fn := a[0]
		its, err := vm.iters(a[1:])
		if err != nil {
			return None, err
		}
		buf := make([]Value, len(its))
		return vm.funcIter(clsMap, append([]Value{fn}, its...), func(vm *VM) (Value, bool, error) {
			for i, it := range its {
				v, ok, err := vm.next(it)
				if !ok || err != nil {
					return Value{}, false, err
				}
				buf[i] = v
			}
			v, err := vm.call(fn, buf, KW{})
			return v, err == nil, err
		}), nil
	}
	clsFilter.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		if len(a) != 2 {
			return None, vm.raise(excTypeError, "filter expected 2 arguments, got %d", len(a))
		}
		return vm.filter(a[0], a[1], true)
	}
	clsZip.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("zip", nil, kw, &p, 0, "*", "strict"); err != nil {
			return None, err
		}
		strict := p[0].ref != nil && p[0].n != 0
		its, err := vm.iters(a)
		if err != nil {
			return None, err
		}
		return vm.funcIter(clsZip, its, func(vm *VM) (Value, bool, error) {
			if len(its) == 0 {
				return Value{}, false, nil
			}
			out := make([]Value, len(its))
			for i, it := range its {
				v, ok, err := vm.next(it)
				if err != nil {
					return Value{}, false, err
				}
				if !ok {
					if strict {
						if i > 0 {
							return Value{}, false, vm.raise(excValueError, "zip() argument %d is shorter than argument%s %s", i+1, plural(i), span(i))
						}
						for j := 1; j < len(its); j++ {
							if _, ok, err := vm.next(its[j]); err != nil {
								return Value{}, false, err
							} else if ok {
								return Value{}, false, vm.raise(excValueError, "zip() argument %d is longer than argument%s %s", j+1, plural(j), span(j))
							}
						}
					}
					return Value{}, false, nil
				}
				out[i] = v
			}
			return vm.tuple(out), true, nil
		}), nil
	}
	clsEnumerate.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("enumerate", a, kw, &p, 1, "iterable", "start"); err != nil {
			return None, err
		}
		i := 0
		if p[1].ref != nil {
			n, err := vm.index(p[1], "")
			if err != nil {
				return None, err
			}
			i = n
		}
		it, err := vm.iter(p[0])
		if err != nil {
			return None, err
		}
		return vm.funcIter(clsEnumerate, []Value{it}, func(vm *VM) (Value, bool, error) {
			v, ok, err := vm.next(it)
			if !ok || err != nil {
				return Value{}, false, err
			}
			i++
			return vm.tuple([]Value{Int(int64(i - 1)), v}), true, nil
		}), nil
	}
	clsReversed.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		if len(a) != 1 {
			return None, vm.raise(excTypeError, "reversed expected 1 argument, got %d", len(a))
		}
		v := a[0]
		switch o := v.ref.(type) {
		case *Dict:
			l, err := vm.collect(v)
			if err != nil {
				return None, err
			}
			return clsReversed.new(vm, cls, []Value{obj(l)}, KW{})
		case *dictView, *Deque:
			l, err := vm.collect(v)
			if err != nil {
				return None, err
			}
			return clsReversed.new(vm, cls, []Value{obj(l)}, KW{})
		case *List, *Tuple, *Str, *Range, *Bytes:
		case *Instance:
			if f, ok := vm.lookup(o.cls, "__reversed__"); ok {
				return vm.callArgs(f, v)
			}
			if _, ok := vm.lookup(o.cls, "__getitem__"); !ok {
				return None, vm.raise(excTypeError, "'%s' object is not reversible", typeName(v))
			}
		default:
			return None, vm.raise(excTypeError, "'%s' object is not reversible", typeName(v))
		}
		n, err := vm.length(v)
		if err != nil {
			return None, err
		}
		if s, ok := v.ref.(*Str); ok && !s.ascii() {
			l, err := vm.collect(v)
			if err != nil {
				return None, err
			}
			v = obj(l)
		}
		return vm.funcIter(clsReversed, []Value{v}, func(vm *VM) (Value, bool, error) {
			if l, ok := v.ref.(*List); ok && n > len(l.items) {
				n = len(l.items)
			}
			if n <= 0 {
				return Value{}, false, nil
			}
			n--
			x, err := vm.getItem(v, Int(int64(n)))
			return x, err == nil, err
		}), nil
	}
	gen := map[string]NativeFn{
		"send": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("send", a[1:], kw, &p, 1, "value"); err != nil {
				return None, err
			}
			g := a[0].ref.(*Generator)
			if !g.started && !g.done && !p[0].isNone() {
				return None, vm.raise(excTypeError, "can't send non-None value to a just-started generator")
			}
			v, ok, err := g.resume(vm, p[0], nil)
			if err == nil && !ok {
				err = vm.stopIteration(v)
			}
			return v, err
		},
		"throw": func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) < 2 {
				return None, vm.raise(excTypeError, "throw expected at least 1 argument, got 0")
			}
			e, err := vm.toExc(a[1])
			if err != nil {
				return None, err
			}
			v, ok, err := a[0].ref.(*Generator).throw(vm, &PyError{e})
			if err == nil && !ok {
				err = vm.stopIteration(v)
			}
			return v, err
		},
		"close":    func(vm *VM, a []Value, kw KW) (Value, error) { return None, a[0].ref.(*Generator).close(vm) },
		"__iter__": func(vm *VM, a []Value, kw KW) (Value, error) { return a[0], nil },
		"__next__": iterNext,
	}
	def(clsGenerator, gen)
	for _, c := range []*Class{clsIterator, clsRangeIter, clsListIter, clsTupleIter, clsStrIter, clsSetIter, clsDictKeyIter, clsDictValueIter,
		clsDictItemIter, clsMap, clsFilter, clsZip, clsEnumerate, clsReversed} {
		def(c, map[string]NativeFn{"__iter__": gen["__iter__"], "__next__": iterNext})
	}
}

func span(n int) string {
	if n == 1 {
		return "1"
	}
	return "1-" + strconv.Itoa(n)
}

func iterNext(vm *VM, a []Value, kw KW) (Value, error) {
	v, ok, err := vm.nextValue(a[0])
	if err == nil && !ok {
		err = vm.stopIteration(v)
	}
	return v, err
}

// nextValue is next, but keeps the return value of finished generators.
func (vm *VM) nextValue(it Value) (Value, bool, error) {
	if g, ok := it.ref.(*Generator); ok {
		return g.resume(vm, None, nil)
	}
	return vm.next(it)
}

func (vm *VM) fillDict(d *Dict, a []Value, kw KW) error {
	if len(a) > 0 {
		if err := vm.dictUpdate(d, a[0], false); err != nil {
			return err
		}
	}
	for i, n := range kw.names {
		if err := d.set(vm, vm.str(n), kw.vals[i]); err != nil {
			return err
		}
	}
	return nil
}

func (vm *VM) iters(a []Value) ([]Value, error) {
	out := make([]Value, len(a))
	for i, x := range a {
		it, err := vm.iter(x)
		if err != nil {
			return nil, err
		}
		out[i] = it
	}
	return out, nil
}

func (vm *VM) filter(fn, src Value, want bool) (Value, error) {
	it, err := vm.iter(src)
	if err != nil {
		return None, err
	}
	return vm.funcIter(clsFilter, []Value{fn, it}, func(vm *VM) (Value, bool, error) {
		for {
			if err := vm.tick(); err != nil {
				return Value{}, false, err
			}
			v, ok, err := vm.next(it)
			if !ok || err != nil {
				return Value{}, false, err
			}
			t := v
			if !fn.isNone() {
				if t, err = vm.callArgs(fn, v); err != nil {
					return Value{}, false, err
				}
			}
			if ok, err := vm.truth(t); err != nil {
				return Value{}, false, err
			} else if ok == want {
				return v, true, nil
			}
		}
	}), nil
}

// ---- sorting ----

func (vm *VM) sort(items []Value, key Value, reverse bool) ([]Value, error) {
	n := len(items)
	if err := vm.reserve(int64(48 * n)); err != nil {
		return nil, err
	}
	type pair struct{ k, v Value }
	ps := make([]pair, n)
	keys := vm.list(nil).ref.(*List)
	defer vm.pin(obj(keys))()
	for i, x := range items {
		k := x
		if key.ref != nil && !key.isNone() {
			var err error
			if k, err = vm.callArgs(key, x); err != nil {
				return nil, err
			}
			if err := vm.push(keys, k); err != nil {
				return nil, err
			}
		}
		ps[i] = pair{k, x}
	}
	tmp := make([]pair, n)
	var fail error
	less := func(a, b Value) bool {
		if fail != nil {
			return false
		}
		if fail = vm.tick(); fail != nil {
			return false
		}
		ok, err := vm.less(a, b)
		if err != nil {
			fail = err
		}
		return ok
	}
	if reverse { // keep stability
		for i, j := 0, n-1; i < j; i, j = i+1, j-1 {
			ps[i], ps[j] = ps[j], ps[i]
		}
	}
	const run = 8
	for lo := 0; lo < n; lo += run {
		hi := min(lo+run, n)
		for i := lo + 1; i < hi; i++ {
			for j := i; j > lo && less(ps[j].k, ps[j-1].k); j-- {
				ps[j], ps[j-1] = ps[j-1], ps[j]
			}
		}
	}
	for w := run; w < n && fail == nil; w *= 2 {
		for lo := 0; lo < n; lo += 2 * w {
			mid, hi := min(lo+w, n), min(lo+2*w, n)
			if mid >= hi || !less(ps[mid].k, ps[mid-1].k) {
				copy(tmp[lo:hi], ps[lo:hi])
				continue
			}
			i, j := lo, mid
			for k := lo; k < hi; k++ {
				if j >= hi || i < mid && !less(ps[j].k, ps[i].k) {
					tmp[k] = ps[i]
					i++
				} else {
					tmp[k] = ps[j]
					j++
				}
			}
		}
		ps, tmp = tmp, ps
	}
	if fail != nil {
		return nil, fail
	}
	out := make([]Value, n)
	for i := range ps {
		out[i] = ps[i].v
	}
	if reverse {
		for i, j := 0, n-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
	}
	return out, nil
}

func (vm *VM) minMax(name string, a []Value, kw KW, op syntax.Op) (Value, error) {
	var p params
	if err := vm.parse(name, nil, kw, &p, 0, "*", "key", "default"); err != nil {
		return None, err
	}
	src := a
	if len(a) == 0 {
		return None, vm.raise(excTypeError, "%s expected at least 1 argument, got 0", name)
	}
	var best, bestKey Value
	visit := func(v Value) error {
		k := v
		if p[0].ref != nil && !p[0].isNone() {
			var err error
			if k, err = vm.callArgs(p[0], v); err != nil {
				return err
			}
		}
		if best.ref == nil {
			best, bestKey = v, k
			return nil
		}
		r, ok := fastCompare(op, k, bestKey)
		if !ok {
			var err error
			if r, err = vm.compare(op, k, bestKey); err != nil {
				return err
			}
		}
		t, err := vm.truth(r)
		if t {
			best, bestKey = v, k
		}
		return err
	}
	if len(a) == 1 {
		if err := vm.each(a[0], visit); err != nil {
			return None, err
		}
		if best.ref == nil {
			if p[1].ref != nil {
				return p[1], nil
			}
			return None, vm.raise(excValueError, "%s() iterable argument is empty", name)
		}
		return best, nil
	}
	if p[1].ref != nil {
		return None, vm.raise(excTypeError, "Cannot specify a default for %s() with multiple positional arguments", name)
	}
	for _, v := range src {
		if err := visit(v); err != nil {
			return None, err
		}
	}
	return best, nil
}

func (vm *VM) print(a []Value, kw KW) error {
	var p params
	if err := vm.parse("print", nil, kw, &p, 0, "*", "sep", "end", "file", "flush"); err != nil {
		return err
	}
	sep, end := " ", "\n"
	if p[2].ref != nil && !p[2].isNone() {
		// Any object with a write method works as a file.
		w, err := vm.getAttr(p[2], "write")
		if err != nil {
			return err
		}
		if _, ok := p[2].ref.(*stream); !ok {
			var b strings.Builder
			// Only the script's own output is limited.
			old, trunc, n, limit := vm.opt.Stdout, vm.truncated, vm.outBytes, vm.lim.Output
			vm.lim.Output = 0
			vm.opt.Stdout = func(s string) { b.WriteString(s) }
			err := vm.print(a, KW{[]string{"sep", "end"}, []Value{orNone(p[0]), orNone(p[1])}})
			vm.opt.Stdout, vm.truncated, vm.outBytes, vm.lim.Output = old, trunc, n, limit
			if err != nil {
				return err
			}
			_, err = vm.callArgs(w, vm.str(b.String()))
			return err
		}
	}
	for i, d := range []*string{&sep, &end} {
		if p[i].ref != nil && !p[i].isNone() {
			s, ok := p[i].ref.(*Str)
			if !ok {
				return vm.raise(excTypeError, "%s must be None or a string, not %s", []string{"sep", "end"}[i], typeName(p[i]))
			}
			*d = s.s
		}
	}
	var b strings.Builder
	for i, v := range a {
		if i > 0 {
			b.WriteString(sep)
		}
		s, err := vm.toStr(v)
		if err != nil {
			return err
		}
		if err := vm.reserve(int64(b.Len() + len(s))); err != nil {
			return err
		}
		b.WriteString(s)
	}
	b.WriteString(end)
	return vm.write(b.String())
}

func (vm *VM) write(s string) error {
	vm.work(len(s)/64 + 1)
	if vm.lim.Output > 0 && vm.outBytes+len(s) > vm.lim.Output {
		n := max(vm.lim.Output-vm.outBytes, 0)
		for n > 0 && n < len(s) && !utf8.RuneStart(s[n]) {
			n--
		}
		if vm.truncated {
			n = 0
		}
		s = s[:n]
		vm.truncated = true
	}
	vm.outBytes += len(s)
	if vm.opt.Stdout != nil && s != "" {
		vm.opt.Stdout(s)
	}
	return nil
}

func (vm *VM) round(x Value, nd Value) (Value, error) {
	if o, ok := x.ref.(*Instance); ok {
		if f, ok := vm.lookup(o.cls, "__round__"); ok {
			if nd.ref != nil {
				return vm.callArgs(f, x, nd)
			}
			return vm.callArgs(f, x)
		}
	}
	if d, ok := x.ref.(*Decimal); ok {
		return vm.decRoundTo(d, nd)
	}
	if _, ok := x.ref.(*floatTag); ok {
		f := x.f()
		if nd.ref == nil || nd.isNone() {
			return vm.toInt(Float(math.RoundToEven(f)))
		}
		n, err := vm.index(nd, "")
		if err != nil {
			return None, err
		}
		if math.IsNaN(f) || math.IsInf(f, 0) || n > 320 {
			return x, nil
		}
		if n >= 0 {
			r, _ := strconv.ParseFloat(strconv.FormatFloat(f, 'f', n, 64), 64)
			return Float(r), nil
		}
		if n < -320 {
			return Float(0), nil
		}
		b, _ := new(big.Float).SetPrec(2000).SetFloat64(f).Int(nil)
		_ = b
		p := math.Pow(10, float64(-n))
		return Float(math.RoundToEven(f/p) * p), nil
	}
	if isIntLike(x) {
		if nd.ref == nil || nd.isNone() {
			return vm.toInt(x)
		}
		n, err := vm.index(nd, "")
		if err != nil || n >= 0 {
			return x, err
		}
		if -n > maxDigits {
			return Int(0), nil
		}
		p := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-n)), nil)
		v := asBig(x)
		q, m := new(big.Int).DivMod(v, p, new(big.Int))
		c := new(big.Int).Lsh(m, 1).Cmp(p)
		if c > 0 || c == 0 && q.Bit(0) == 1 {
			q.Add(q, big.NewInt(1))
		}
		return vm.bigInt(q.Mul(q, p)), nil
	}
	return None, vm.raise(excTypeError, "type %s doesn't define __round__ method", typeName(x))
}

func (vm *VM) sum(v, start Value) (Value, error) {
	acc := start
	if _, ok := start.ref.(*Str); ok {
		return None, vm.raise(excTypeError, "sum() can't sum strings [use ''.join(seq) instead]")
	}
	// Floats are summed with compensation, as CPython does.
	comp := 0.0
	inFloat := false
	err := vm.each(v, func(x Value) error {
		if _, ok := acc.ref.(*floatTag); ok {
			f, ok, err := vm.toFloat(x)
			if err != nil {
				return err
			}
			if ok {
				inFloat = true
				s := acc.f()
				t := s + f
				if math.Abs(s) >= math.Abs(f) {
					comp += (s - t) + f
				} else {
					comp += (f - t) + s
				}
				acc = Float(t)
				return nil
			}
		}
		r, ok := fastBinary(syntax.Add, acc, x)
		if !ok {
			var err error
			if r, err = vm.binary(syntax.Add, acc, x); err != nil {
				return err
			}
		}
		acc = r
		return nil
	})
	if _, ok := acc.ref.(*floatTag); ok && inFloat && !math.IsNaN(comp) && !math.IsInf(comp, 0) {
		acc = Float(acc.f() + comp)
	}
	return acc, err
}

func one(f func(vm *VM, v Value) (Value, error), name string) NativeFn {
	return func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) != 1 || len(kw.names) > 0 {
			return None, vm.raise(excTypeError, "%s() takes exactly one argument (%d given)", name, len(a)+len(kw.names))
		}
		return f(vm, a[0])
	}
}

func radix(name, prefix string, base int) NativeFn {
	return one(func(vm *VM, v Value) (Value, error) {
		if !isIntLike(v) {
			i, err := vm.index(v, "")
			if err != nil {
				return None, err
			}
			v = Int(int64(i))
		}
		b := asBig(v)
		if err := vm.reserve(int64(b.BitLen())); err != nil {
			return None, err
		}
		s := prefix + new(big.Int).Abs(b).Text(base)
		if b.Sign() < 0 {
			s = "-" + s
		}
		return vm.str(s), nil
	}, name)
}

var builtinFuncs map[string]NativeFn

func init() {
	quant := func(name string, stop bool) NativeFn {
		return one(func(vm *VM, v Value) (Value, error) {
			res := !stop
			err := vm.each(v, func(x Value) error {
				t, err := vm.truth(x)
				if err != nil {
					return err
				}
				if t == stop {
					res = stop
					return errBreak
				}
				return nil
			})
			return Bool(res), err
		}, name)
	}
	attrName := func(vm *VM, v Value) (string, error) {
		s, ok := v.ref.(*Str)
		if !ok {
			return "", vm.raise(excTypeError, "attribute name must be string, not '%s'", typeName(v))
		}
		return s.s, nil
	}
	fns := map[string]NativeFn{
		"print": func(vm *VM, a []Value, kw KW) (Value, error) { return None, vm.print(a, kw) },
		"len": one(func(vm *VM, v Value) (Value, error) {
			n, err := vm.length(v)
			return Int(int64(n)), err
		}, "len"),
		"repr": one(func(vm *VM, v Value) (Value, error) {
			s, err := vm.repr(v)
			return vm.str(s), err
		}, "repr"),
		"ascii": one(func(vm *VM, v Value) (Value, error) {
			s, err := vm.repr(v)
			return vm.str(asciiRepr(s)), err
		}, "ascii"),
		"hash": one(func(vm *VM, v Value) (Value, error) {
			if i, ok := v.asInt(); ok {
				return Int(i), nil
			}
			switch o := v.ref.(type) {
			case *floatTag:
				if f := v.f(); f == math.Trunc(f) && math.Abs(f) < 1<<62 {
					return Int(int64(f)), nil
				} else if !math.IsInf(f, 0) && f != math.Trunc(f) {
					// A class that is equal to a float returns this from its
					// __hash__, and hashInt then gives what hashFloat does.
					return Int(int64(math.Float64bits(f) * unhashInt)), nil
				}
			case *Instance:
				if f, ok := vm.lookup(o.cls, "__hash__"); ok && !f.isNone() && f.ref != Object(objectHash) {
					r, err := vm.callArgs(f, v)
					if err == nil && !isIntLike(r) {
						err = vm.raise(excTypeError, "__hash__ method should return an integer")
					}
					return r, err
				}
			}
			h, err := vm.hash(v)
			return Int(int64(h >> 3)), err
		}, "hash"),
		"id": one(func(vm *VM, v Value) (Value, error) { return Int(vm.id(v)), nil }, "id"),
		"abs": one(func(vm *VM, v Value) (Value, error) {
			switch o := v.ref.(type) {
			case *intTag, *boolTag:
				if int64(v.n) < 0 {
					return vm.unary(syntax.Neg, v)
				}
				return Int(int64(v.n)), nil
			case *floatTag:
				return Float(math.Abs(v.f())), nil
			case *BigInt:
				return vm.bigInt(new(big.Int).Abs(o.i)), nil
			case *Instance:
				if f, ok := vm.lookup(o.cls, "__abs__"); ok {
					return vm.callArgs(f, v)
				}
			case *Decimal:
				return vm.decRun(nil, func(s *decState) (*Decimal, error) { return s.abs(o) })
			case interface{ abs(vm *VM) Value }:
				return o.abs(vm), nil
			}
			return None, vm.raise(excTypeError, "bad operand type for abs(): '%s'", typeName(v))
		}, "abs"),
		"all": quant("all", false),
		"any": quant("any", true),
		"bin": radix("bin", "0b", 2),
		"oct": radix("oct", "0o", 8),
		"hex": radix("hex", "0x", 16),
		"callable": one(func(vm *VM, v Value) (Value, error) {
			return Bool(vm.callable(v)), nil
		}, "callable"),
		"chr": one(func(vm *VM, v Value) (Value, error) {
			i, err := vm.index(v, "")
			if err != nil {
				return None, err
			}
			if i < 0 || i > 0x10FFFF {
				return None, vm.raise(excValueError, "chr() arg not in range(0x110000)")
			}
			return vm.str(string(rune(i))), nil
		}, "chr"),
		"ord": one(func(vm *VM, v Value) (Value, error) {
			switch s := v.ref.(type) {
			case *Str:
				if s.length() == 1 {
					r, _ := utf8.DecodeRuneInString(s.s)
					return Int(int64(r)), nil
				}
				return None, vm.raise(excTypeError, "ord() expected a character, but string of length %d found", s.length())
			case *Bytes:
				if len(s.b) == 1 {
					return Int(int64(s.b[0])), nil
				}
			}
			return None, vm.raise(excTypeError, "ord() expected string of length 1, but %s found", typeName(v))
		}, "ord"),
		"divmod": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("divmod", a, kw, &p, 2, "x", "y", "/"); err != nil {
				return None, err
			}
			if o, ok := p[0].ref.(*Instance); ok {
				if f, ok := vm.lookup(o.cls, "__divmod__"); ok {
					return vm.callArgs(f, p[0], p[1])
				}
			}
			_, ad := p[0].ref.(*Decimal)
			_, bd := p[1].ref.(*Decimal)
			if x, y := asDecimal(p[0]), asDecimal(p[1]); (ad || bd) && x != nil && y != nil {
				return vm.decDivmod(vm.decContext(), x, y)
			}
			q, err := vm.binary(syntax.FloorDiv, p[0], p[1])
			if err != nil {
				return None, err
			}
			m, err := vm.binary(syntax.Mod, p[0], p[1])
			if err != nil {
				return None, err
			}
			return vm.tupleOf(q, m), nil
		},
		"pow": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("pow", a, kw, &p, 2, "base", "exp", "mod"); err != nil {
				return None, err
			}
			if p[2].ref == nil || p[2].isNone() {
				return vm.binary(syntax.Pow, p[0], p[1])
			}
			return vm.powMod(p[0], p[1], p[2])
		},
		"round": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("round", a, kw, &p, 1, "number", "ndigits"); err != nil {
				return None, err
			}
			return vm.round(p[0], p[1])
		},
		"sum": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("sum", a, kw, &p, 1, "iterable", "/", "start"); err != nil {
				return None, err
			}
			if p[1].ref == nil {
				p[1] = Int(0)
			}
			return vm.sum(p[0], p[1])
		},
		"min": func(vm *VM, a []Value, kw KW) (Value, error) { return vm.minMax("min", a, kw, syntax.Lt) },
		"max": func(vm *VM, a []Value, kw KW) (Value, error) { return vm.minMax("max", a, kw, syntax.Gt) },
		"sorted": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("sorted", a, kw, &p, 1, "iterable", "/", "*", "key", "reverse"); err != nil {
				return None, err
			}
			l, err := vm.collect(p[0])
			if err != nil {
				return None, err
			}
			defer vm.pin(obj(l))()
			rev := false
			if p[2].ref != nil {
				if rev, err = vm.truth(p[2]); err != nil {
					return None, err
				}
			}
			out, err := vm.sort(l.items, p[1], rev)
			return vm.list(out), err
		},
		"iter": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("iter", a, kw, &p, 1, "object", "sentinel", "/"); err != nil {
				return None, err
			}
			if p[1].ref == nil {
				return vm.iter(p[0])
			}
			fn, stop := p[0], p[1]
			if !vm.callable(fn) {
				return None, vm.raise(excTypeError, "iter(v, w): v must be callable")
			}
			return vm.funcIter(clsIterator, []Value{fn, stop}, func(vm *VM) (Value, bool, error) {
				v, err := vm.callArgs(fn)
				if err != nil {
					return Value{}, false, err
				}
				done, err := vm.eqOrSame(v, stop)
				return v, !done && err == nil, err
			}), nil
		},
		"next": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("next", a, kw, &p, 1, "iterator", "default", "/"); err != nil {
				return None, err
			}
			if o, ok := p[0].ref.(*Instance); ok {
				if f, ok := vm.lookup(o.cls, "__next__"); ok {
					v, err := vm.callArgs(f, p[0])
					if p[1].ref != nil && vm.isExc(err, excStopIteration) {
						return p[1], nil
					}
					return v, err
				}
			}
			v, ok, err := vm.nextValue(p[0])
			if err == nil && !ok {
				if p[1].ref != nil {
					return p[1], nil
				}
				err = vm.stopIteration(v)
			}
			return v, err
		},
		"isinstance": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("isinstance", a, kw, &p, 2, "obj", "cls", "/"); err != nil {
				return None, err
			}
			ok, err := vm.isInstance(p[0], p[1])
			return Bool(ok), err
		},
		"issubclass": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("issubclass", a, kw, &p, 2, "cls", "classinfo", "/"); err != nil {
				return None, err
			}
			c, ok := p[0].ref.(*Class)
			if !ok {
				return None, vm.raise(excTypeError, "issubclass() arg 1 must be a class")
			}
			r, err := vm.checkClass(c, p[1], "issubclass() arg 2 must be a class, a tuple of classes, or a union", Value{})
			return Bool(r), err
		},
		"getattr": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("getattr", a, kw, &p, 2, "object", "name", "default", "/"); err != nil {
				return None, err
			}
			n, err := attrName(vm, p[1])
			if err != nil {
				return None, err
			}
			v, err := vm.getAttr(p[0], n)
			if p[2].ref != nil && vm.isExc(err, excAttributeError) {
				return p[2], nil
			}
			return v, err
		},
		"hasattr": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("hasattr", a, kw, &p, 2, "object", "name", "/"); err != nil {
				return None, err
			}
			n, err := attrName(vm, p[1])
			if err != nil {
				return None, err
			}
			_, err = vm.getAttr(p[0], n)
			if vm.isExc(err, excAttributeError) {
				return False, nil
			}
			return Bool(err == nil), err
		},
		"setattr": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("setattr", a, kw, &p, 3, "object", "name", "value", "/"); err != nil {
				return None, err
			}
			n, err := attrName(vm, p[1])
			if err != nil {
				return None, err
			}
			return None, vm.setAttr(p[0], n, p[2])
		},
		"delattr": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("delattr", a, kw, &p, 2, "object", "name", "/"); err != nil {
				return None, err
			}
			n, err := attrName(vm, p[1])
			if err != nil {
				return None, err
			}
			return None, vm.delAttrOf(p[0], n)
		},
		"vars": one(func(vm *VM, v Value) (Value, error) {
			switch o := v.ref.(type) {
			case *Instance:
				return vm.instanceDict(o), nil
			case *Class, *Module:
				return vm.getAttr(v, "__dict__")
			}
			return None, vm.raise(excTypeError, "vars() argument must have __dict__ attribute")
		}, "vars"),
		"dir": func(vm *VM, a []Value, kw KW) (Value, error) {
			seen := map[string]bool{}
			if len(a) == 0 {
				for _, n := range moduleNames(vm.frames[vm.depth-1].mod) {
					seen[n] = true
				}
			} else {
				c := a[0].ref.class()
				switch o := a[0].ref.(type) {
				case *Instance:
					for _, n := range o.shape.names {
						seen[n] = true
					}
				case *Class:
					c = o
				case *Module:
					for _, n := range moduleNames(o) {
						seen[n] = true
					}
				}
				for _, m := range c.mro {
					for _, n := range m.order {
						seen[n] = true
					}
				}
			}
			names := make([]string, 0, len(seen))
			for n := range seen {
				names = append(names, n)
			}
			sort.Strings(names)
			return vm.list(vm.strTuple(names).ref.(*Tuple).items), nil
		},
		"globals": func(vm *VM, a []Value, kw KW) (Value, error) { return vm.moduleDict(vm.frames[vm.depth-1].mod), nil },
		"format": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("format", a, kw, &p, 1, "value", "format_spec", "/"); err != nil {
				return None, err
			}
			spec := ""
			if p[1].ref != nil {
				s, err := vm.strArg(p[1], "format()")
				if err != nil {
					return None, err
				}
				spec = s
			}
			s, err := vm.format(p[0], spec)
			return vm.str(s), err
		},
	}
	for _, n := range []string{"eval", "exec", "compile", "open", "input", "breakpoint", "locals", "__import__"} {
		fns[n] = func(vm *VM, a []Value, kw KW) (Value, error) {
			return None, vm.raise(excNotImplemented, "%s() is not available in this sandbox", n)
		}
	}
	builtinFuncs = fns
	// The builtins map is filled by an init in this file that may already
	// have run, so register the functions here.
	for n, f := range fns {
		builtins[n] = staticFn(n, f)
	}
}

func (vm *VM) powMod(b, e, m Value) (Value, error) {
	if !isIntLike(b) || !isIntLike(e) || !isIntLike(m) {
		if x, y, z := asDecimal(b), asDecimal(e), asDecimal(m); x != nil && y != nil && z != nil {
			return vm.decRun(nil, func(s *decState) (*Decimal, error) { return s.powMod(x, y, z) })
		}
		return None, vm.raise(excTypeError, "pow() 3rd argument not allowed unless all arguments are integers")
	}
	x, y, z := asBig(b), asBig(e), asBig(m)
	if z.Sign() == 0 {
		return None, vm.raise(excValueError, "pow() 3rd argument cannot be 0")
	}
	neg := z.Sign() < 0
	z = new(big.Int).Abs(z)
	x = new(big.Int).Mod(x, z)
	if y.Sign() < 0 {
		x = new(big.Int).ModInverse(x, z)
		if x == nil {
			return None, vm.raise(excValueError, "base is not invertible for the given modulus")
		}
		y = new(big.Int).Neg(y)
	}
	words := z.BitLen()/64 + 1
	r := new(big.Int).Mod(big.NewInt(1), z)
	for i := y.BitLen() - 1; i >= 0; i-- {
		if err := vm.workCheck(1 + words*words/256); err != nil {
			return None, err
		}
		r.Mod(r.Mul(r, r), z)
		if y.Bit(i) == 1 {
			r.Mod(r.Mul(r, x), z)
		}
	}
	if neg && r.Sign() != 0 {
		r.Sub(r, z)
	}
	return vm.bigInt(r), nil
}

// ClassAttrs lists the attributes of a builtin type, or nil if unknown.
func ClassAttrs(name string) map[string]bool {
	c, ok := builtins[name].ref.(*Class)
	if !ok {
		return nil
	}
	out := map[string]bool{"__class__": true, "__doc__": true, "__dict__": true}
	for _, m := range c.mro {
		for n := range m.attrs {
			out[n] = true
		}
	}
	return out
}

// Unavailable reports builtins that exist only to raise a clear error.
func Unavailable(name string) bool {
	switch name {
	case "eval", "exec", "compile", "open", "input", "breakpoint", "locals", "__import__":
		return true
	}
	return false
}
