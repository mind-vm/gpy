package vm

import (
	"encoding/binary"
	"math"
	"math/big"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/mind-vm/gpy/internal/syntax"
)

func init() {
	initTyping()
	initMath()
	initFunctools()
	initItertools()
	initCollections()
	initDataclasses()
	initRandom()
	initTime()
	initOperator()
	initMisc()
}

func initTyping() {
	forms := map[string]*Class{
		"Any": nil, "Optional": nil, "Union": nil, "Callable": nil, "Literal": nil, "ClassVar": nil, "Final": nil, "Annotated": nil,
		"Iterable": nil, "Iterator": nil, "Generator": nil, "Sequence": nil, "MutableSequence": nil, "Mapping": nil, "MutableMapping": nil,
		"Hashable": nil, "Sized": nil, "Container": nil, "Collection": nil, "AbstractSet": nil, "MutableSet": nil,
		"List": clsList, "Dict": clsDict, "Set": clsSet, "FrozenSet": clsFrozenSet, "Tuple": clsTuple, "Type": clsType,
		"DefaultDict": clsDefaultDict, "Deque": clsDeque, "Counter": clsCounter, "Text": clsStr,
		"Self": nil, "NoReturn": nil, "Never": nil, "TypeAlias": nil, "TypeGuard": nil, "Required": nil, "NotRequired": nil, "ReadOnly": nil,
		"IO": nil, "TextIO": nil, "BinaryIO": nil, "Awaitable": nil, "ContextManager": nil, "Reversible": nil, "SupportsInt": nil, "SupportsFloat": nil, "SupportsIndex": nil,
	}
	vals := map[string]Value{"Generic": obj(clsGeneric), "Protocol": obj(clsProtocol), "TypedDict": obj(clsTypedDict),
		"NamedTuple": obj(typingNamedTuple), "TYPE_CHECKING": False}
	for n, c := range forms {
		vals[n] = obj(&typingForm{hdr: hdr{static}, name: n, like: c})
	}
	ident := func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) == 0 {
			return None, vm.raise(excTypeError, "missing argument")
		}
		return a[0], nil
	}
	tv := func(vm *VM, a []Value, kw KW) (Value, error) {
		n := "T"
		if len(a) > 0 {
			s, err := vm.strArg(a[0], "TypeVar()")
			if err != nil {
				return None, err
			}
			n = s
		}
		vm.charge(64)
		return obj(&typeVar{name: n}), nil
	}
	shared("typing", map[string]NativeFn{
		"cast": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			err := vm.parse("cast", a, kw, &p, 2, "typ", "val")
			return p[1], err
		},
		"assert_never": func(vm *VM, a []Value, kw KW) (Value, error) {
			return None, vm.raise(excAssertionError, "Expected code to be unreachable")
		},
		"assert_type": ident, "reveal_type": ident, "overload": ident, "final": ident, "override": ident,
		"runtime_checkable": func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) == 1 {
				if c, ok := a[0].ref.(*Class); ok && c.protocol() {
					c.checkable = true
					return a[0], nil
				}
			}
			return None, vm.raise(excTypeError, "@runtime_checkable can be only applied to protocol classes")
		}, "no_type_check": ident,
		"TypeVar": tv, "ParamSpec": tv, "TypeVarTuple": tv,
		"NewType": func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) != 2 {
				return None, vm.raise(excTypeError, "NewType() takes 2 arguments")
			}
			return staticFn("NewType", ident), nil
		},
		"get_origin": func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) == 1 {
				if x, ok := a[0].ref.(*Alias); ok {
					return x.origin, nil
				}
			}
			return None, nil
		},
		"get_args": func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) == 1 {
				if x, ok := a[0].ref.(*Alias); ok {
					return vm.tuple(append([]Value(nil), x.args...)), nil
				}
			}
			return obj(emptyTuple), nil
		},
	}, vals)
	abc := map[string]Value{}
	for n := range abcForms {
		if v, ok := vals[n]; ok && n != "Any" {
			abc[n] = v
		}
	}
	abc["Set"] = obj(&typingForm{hdr: hdr{static}, name: "Set"})
	shared("collections.abc", nil, abc)
	shared("abc", map[string]NativeFn{"abstractmethod": func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) != 1 {
			return None, vm.raise(excTypeError, "abstractmethod() takes exactly one argument")
		}
		if f, ok := a[0].ref.(*Func); ok {
			return a[0], vm.setAttrPlain(obj(f), "__isabstractmethod__", True)
		}
		return a[0], nil
	}}, map[string]Value{"ABC": obj(clsABC), "ABCMeta": obj(clsType)})
	shared("types", nil, map[string]Value{"SimpleNamespace": obj(clsNamespace), "FunctionType": obj(clsFunction), "LambdaType": obj(clsFunction),
		"GeneratorType": obj(clsGenerator), "ModuleType": obj(clsModule), "NoneType": obj(clsNone), "MethodType": obj(clsMethod),
		"BuiltinFunctionType": obj(clsNative), "GenericAlias": obj(clsAlias), "UnionType": obj(clsUnion)})
	clsNamespace.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		v := vm.newInstance(clsNamespace)
		for i, n := range kw.names {
			vm.setSlot(v.ref.(*Instance), n, kw.vals[i])
		}
		return v, nil
	}
	shared("__future__", nil, map[string]Value{"annotations": True, "division": True, "print_function": True, "generator_stop": True})
	shared("enum", map[string]NativeFn{"unique": func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) == 1 {
			if c, ok := a[0].ref.(*Class); ok && c.enum != nil {
				if len(c.enum.names) != len(c.enum.members) {
					return None, vm.raise(excValueError, "duplicate values found in <enum '%s'>", c.name)
				}
				return a[0], nil
			}
		}
		return None, vm.raise(excTypeError, "unique() requires an enum class")
	}}, map[string]Value{"Enum": obj(clsEnum), "IntEnum": obj(clsIntEnum), "StrEnum": obj(clsStrEnum), "auto": obj(clsAuto)})
}

// ---- math ----

func (vm *VM) floatArg(v Value) (float64, error) {
	f, ok, err := vm.toFloat(v)
	if err != nil {
		return 0, err
	}
	if ok {
		return f, nil
	}
	if d, is := v.ref.(*Decimal); is {
		return vm.decToFloat(d)
	}
	if o, is := v.ref.(*Instance); is {
		if _, has := vm.lookup(o.cls, "__float__"); has || o.cls.mixin == clsInt {
			x, err := vm.toFloatValue(v)
			return x.f(), err
		}
	}
	return 0, vm.raise(excTypeError, "must be real number, not %s", typeName(v))
}

func (vm *VM) intArg(v Value) (*big.Int, error) {
	if b := asBig(v); b != nil {
		return b, nil
	}
	i, err := vm.index(v, "")
	return big.NewInt(int64(i)), err
}

// norm is the euclidean norm, computed with extra precision.
func norm(xs []float64) float64 {
	m := 0.0
	for _, x := range xs {
		if math.IsInf(x, 0) {
			return math.Inf(1)
		}
		m = math.Max(m, math.Abs(x))
	}
	if m == 0 || math.IsNaN(m) {
		return m
	}
	s := new(big.Float).SetPrec(300)
	for _, x := range xs {
		b := new(big.Float).SetPrec(300).SetFloat64(x)
		s.Add(s, b.Mul(b, b))
	}
	f, _ := s.Sqrt(s).Float64()
	return f
}

// stream is sys.stdout or sys.stderr. Both write to the script output.
type stream struct {
	hdr
	name string
}

var clsStream = newBuiltinClass("TextIOWrapper", "_io", clsObject)

func (*stream) class() *Class { return clsStream }

func init() {
	def(clsStream, map[string]NativeFn{
		"write": func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) != 2 {
				return None, vm.raise(excTypeError, "write() takes exactly one argument (%d given)", len(a)-1)
			}
			s, ok := a[1].ref.(*Str)
			if !ok {
				return None, vm.raise(excTypeError, "write() argument must be str, not %s", typeName(a[1]))
			}
			return Int(int64(s.length())), vm.write(s.s)
		},
		"flush":  func(vm *VM, a []Value, kw KW) (Value, error) { return None, nil },
		"isatty": func(vm *VM, a []Value, kw KW) (Value, error) { return False, nil },
	})
}

func initMath() {
	fns := map[string]NativeFn{}
	un := func(name string, f func(float64) float64, dom func(float64) bool) {
		fns[name] = one(func(vm *VM, v Value) (Value, error) {
			x, err := vm.floatArg(v)
			if err != nil {
				return None, err
			}
			if dom != nil && !dom(x) {
				return None, vm.raise(excValueError, "math domain error")
			}
			r := f(x)
			if math.IsInf(r, 0) && !math.IsInf(x, 0) {
				return None, vm.raise(excOverflow, "math range error")
			}
			if math.IsNaN(r) && !math.IsNaN(x) {
				return None, vm.raise(excValueError, "math domain error")
			}
			return Float(r), nil
		}, name)
	}
	un("sqrt", math.Sqrt, nil)
	un("cbrt", math.Cbrt, nil)
	un("exp", math.Exp, nil)
	un("exp2", math.Exp2, nil)
	un("expm1", math.Expm1, nil)
	un("log1p", math.Log1p, func(x float64) bool { return !(x <= -1) })
	un("sin", math.Sin, nil)
	un("cos", math.Cos, nil)
	un("tan", math.Tan, nil)
	un("asin", math.Asin, nil)
	un("acos", math.Acos, nil)
	un("atan", math.Atan, nil)
	un("sinh", math.Sinh, nil)
	un("cosh", math.Cosh, nil)
	un("tanh", math.Tanh, nil)
	un("asinh", math.Asinh, nil)
	un("acosh", math.Acosh, nil)
	un("atanh", math.Atanh, func(x float64) bool { return !(math.Abs(x) >= 1) })
	un("erf", math.Erf, nil)
	un("erfc", math.Erfc, nil)
	un("gamma", math.Gamma, func(x float64) bool { return !(x <= 0 && x == math.Trunc(x)) })
	un("lgamma", func(x float64) float64 { r, _ := math.Lgamma(x); return r }, func(x float64) bool { return !(x <= 0 && x == math.Trunc(x)) })
	un("fabs", math.Abs, nil)
	un("degrees", func(x float64) float64 { return x * (180 / math.Pi) }, nil)
	un("radians", func(x float64) float64 { return x * (math.Pi / 180) }, nil)
	un("ulp", func(x float64) float64 {
		x = math.Abs(x)
		return math.Nextafter(x, math.Inf(1)) - x
	}, nil)
	logOf := func(vm *VM, v Value, ln func(float64) float64) (float64, error) {
		if b, ok := v.ref.(*BigInt); ok && b.i.Sign() > 0 {
			n := max(b.i.BitLen()-64, 0)
			f, _ := new(big.Float).SetInt(new(big.Int).Rsh(b.i, uint(n))).Float64()
			return ln(f) + float64(n)*ln(2), nil
		}
		x, err := vm.floatArg(v)
		if err != nil {
			return 0, err
		}
		if x <= 0 {
			return 0, vm.raise(excValueError, "expected a positive input")
		}
		return ln(x), nil
	}
	fns["log"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("log", a, kw, &p, 1, "x", "base", "/"); err != nil {
			return None, err
		}
		x, err := logOf(vm, p[0], math.Log)
		if err != nil || p[1].ref == nil {
			return Float(x), err
		}
		b, err := logOf(vm, p[1], math.Log)
		if err != nil {
			return None, err
		}
		if b == 0 {
			return None, vm.raise(excZeroDivision, "division by zero")
		}
		return Float(x / b), nil
	}
	fns["log2"] = one(func(vm *VM, v Value) (Value, error) { x, err := logOf(vm, v, math.Log2); return Float(x), err }, "log2")
	fns["log10"] = one(func(vm *VM, v Value) (Value, error) { x, err := logOf(vm, v, math.Log10); return Float(x), err }, "log10")
	bin := func(name string, f func(vm *VM, x, y float64) (Value, error)) {
		fns[name] = func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse(name, a, kw, &p, 2, "x", "y", "/"); err != nil {
				return None, err
			}
			x, err := vm.floatArg(p[0])
			if err != nil {
				return None, err
			}
			y, err := vm.floatArg(p[1])
			if err != nil {
				return None, err
			}
			return f(vm, x, y)
		}
	}
	bin("pow", func(vm *VM, x, y float64) (Value, error) {
		if x == 0 && y < 0 || x < 0 && y != math.Trunc(y) && !math.IsInf(y, 0) && !math.IsInf(x, 0) {
			return None, vm.raise(excValueError, "math domain error")
		}
		r := pow(x, y)
		if math.IsInf(r, 0) && !math.IsInf(x, 0) && !math.IsInf(y, 0) {
			return None, vm.raise(excOverflow, "math range error")
		}
		return Float(r), nil
	})
	bin("fmod", func(vm *VM, x, y float64) (Value, error) {
		if y == 0 || math.IsInf(x, 0) {
			return None, vm.raise(excValueError, "math domain error")
		}
		return Float(math.Mod(x, y)), nil
	})
	bin("remainder", func(vm *VM, x, y float64) (Value, error) {
		if y == 0 || math.IsInf(x, 0) {
			return None, vm.raise(excValueError, "math domain error")
		}
		return Float(math.Remainder(x, y)), nil
	})
	bin("copysign", func(vm *VM, x, y float64) (Value, error) { return Float(math.Copysign(x, y)), nil })
	bin("atan2", func(vm *VM, x, y float64) (Value, error) { return Float(math.Atan2(x, y)), nil })
	bin("nextafter", func(vm *VM, x, y float64) (Value, error) { return Float(math.Nextafter(x, y)), nil })
	rounder := func(name, dunder string, f func(float64) float64) {
		fns[name] = one(func(vm *VM, v Value) (Value, error) {
			if isIntLike(v) {
				return vm.toInt(v)
			}
			if o, ok := v.ref.(*Instance); ok {
				if m, ok := vm.lookup(o.cls, dunder); ok {
					return vm.callArgs(m, v)
				}
			}
			if d, ok := v.ref.(*Decimal); ok {
				return vm.decToInt(d, map[string]decRound{"floor": rndFloor, "ceil": rndCeiling, "trunc": rndDown}[name])
			}
			x, err := vm.floatArg(v)
			if err != nil {
				return None, err
			}
			return vm.toInt(Float(f(x)))
		}, name)
	}
	rounder("floor", "__floor__", math.Floor)
	rounder("ceil", "__ceil__", math.Ceil)
	rounder("trunc", "__trunc__", math.Trunc)
	pred := func(name string, f func(float64) bool) {
		fns[name] = one(func(vm *VM, v Value) (Value, error) { x, err := vm.floatArg(v); return Bool(f(x)), err }, name)
	}
	pred("isnan", math.IsNaN)
	pred("isinf", func(x float64) bool { return math.IsInf(x, 0) })
	pred("isfinite", func(x float64) bool { return !math.IsInf(x, 0) && !math.IsNaN(x) })
	fns["modf"] = one(func(vm *VM, v Value) (Value, error) {
		x, err := vm.floatArg(v)
		if math.IsInf(x, 0) {
			return vm.tupleOf(Float(math.Copysign(0, x)), Float(x)), err
		}
		i := math.Trunc(x)
		return vm.tupleOf(Float(math.Copysign(x-i, x)), Float(i)), err
	}, "modf")
	fns["frexp"] = one(func(vm *VM, v Value) (Value, error) {
		x, err := vm.floatArg(v)
		m, e := math.Frexp(x)
		return vm.tupleOf(Float(m), Int(int64(e))), err
	}, "frexp")
	fns["ldexp"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("ldexp", a, kw, &p, 2, "x", "i", "/"); err != nil {
			return None, err
		}
		x, err := vm.floatArg(p[0])
		if err != nil {
			return None, err
		}
		i, err := vm.index(p[1], "")
		r := math.Ldexp(x, max(min(i, 100000), -100000))
		if math.IsInf(r, 0) && !math.IsInf(x, 0) {
			return None, vm.raise(excOverflow, "math range error")
		}
		return Float(r), err
	}
	fns["isclose"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("isclose", a, kw, &p, 2, "a", "b", "*", "rel_tol", "abs_tol"); err != nil {
			return None, err
		}
		f := [4]float64{0, 0, 1e-9, 0}
		for i := range f {
			if p[i].ref != nil {
				x, err := vm.floatArg(p[i])
				if err != nil {
					return None, err
				}
				f[i] = x
			}
		}
		if f[2] < 0 || f[3] < 0 {
			return None, vm.raise(excValueError, "tolerances must be non-negative")
		}
		if f[0] == f[1] {
			return True, nil
		}
		if math.IsInf(f[0], 0) || math.IsInf(f[1], 0) {
			return False, nil
		}
		return Bool(math.Abs(f[0]-f[1]) <= math.Max(f[2]*math.Max(math.Abs(f[0]), math.Abs(f[1])), f[3])), nil
	}
	fold := func(name string, start int64, f func(x, y *big.Int) *big.Int) {
		fns[name] = func(vm *VM, a []Value, kw KW) (Value, error) {
			r := big.NewInt(start)
			for _, v := range a {
				b, err := vm.intArg(v)
				if err != nil {
					return None, err
				}
				if err := vm.bigSize(r.BitLen() + b.BitLen()); err != nil {
					return None, err
				}
				r = f(r, new(big.Int).Abs(b))
			}
			return vm.bigInt(r), nil
		}
	}
	fold("gcd", 0, func(x, y *big.Int) *big.Int { return new(big.Int).GCD(nil, nil, x, y) })
	fold("lcm", 1, func(x, y *big.Int) *big.Int {
		if x.Sign() == 0 || y.Sign() == 0 {
			return new(big.Int)
		}
		g := new(big.Int).GCD(nil, nil, x, y)
		return g.Mul(new(big.Int).Div(x, g), y)
	})
	product := func(vm *VM, lo, hi int64) (*big.Int, error) {
		r := big.NewInt(1)
		for i := lo; i <= hi; i++ {
			if err := vm.workCheck(1 + r.BitLen()/4096); err != nil {
				return nil, err
			}
			if r.BitLen() > maxBigBits {
				return nil, vm.bigSize(r.BitLen())
			}
			r.Mul(r, big.NewInt(i))
		}
		return r, nil
	}
	nonNeg := func(vm *VM, name string, v Value) (int64, error) {
		if _, ok := v.ref.(*floatTag); ok {
			return 0, vm.raise(excTypeError, "'float' object cannot be interpreted as an integer")
		}
		i, err := vm.index(v, "")
		if err == nil && i < 0 {
			err = vm.raise(excValueError, "%s() not defined for negative values", name)
		}
		return int64(i), err
	}
	fns["factorial"] = one(func(vm *VM, v Value) (Value, error) {
		n, err := nonNeg(vm, "factorial", v)
		if err != nil {
			return None, err
		}
		r, err := product(vm, 2, n)
		if err != nil {
			return None, err
		}
		return vm.bigInt(r), nil
	}, "factorial")
	fns["perm"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("perm", a, kw, &p, 1, "n", "k", "/"); err != nil {
			return None, err
		}
		n, err := nonNeg(vm, "perm", p[0])
		if err != nil {
			return None, err
		}
		k := n
		if p[1].ref != nil && !p[1].isNone() {
			if k, err = nonNeg(vm, "perm", p[1]); err != nil {
				return None, err
			}
		}
		if k > n {
			return Int(0), nil
		}
		r, err := product(vm, n-k+1, n)
		if err != nil {
			return None, err
		}
		return vm.bigInt(r), nil
	}
	fns["comb"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("comb", a, kw, &p, 2, "n", "k", "/"); err != nil {
			return None, err
		}
		n, err := nonNeg(vm, "comb", p[0])
		if err != nil {
			return None, err
		}
		k, err := nonNeg(vm, "comb", p[1])
		if err != nil {
			return None, err
		}
		if k > n {
			return Int(0), nil
		}
		k = min(k, n-k)
		x, err := product(vm, n-k+1, n)
		if err != nil {
			return None, err
		}
		y, err := product(vm, 2, k)
		if err != nil {
			return None, err
		}
		return vm.bigInt(x.Div(x, y)), nil
	}
	fns["isqrt"] = one(func(vm *VM, v Value) (Value, error) {
		b, err := vm.intArg(v)
		if err != nil {
			return None, err
		}
		if b.Sign() < 0 {
			return None, vm.raise(excValueError, "isqrt() argument must be nonnegative")
		}
		vm.work(b.BitLen() * b.BitLen() / (1 << 20))
		return vm.bigInt(new(big.Int).Sqrt(b)), nil
	}, "isqrt")
	fns["fsum"] = one(func(vm *VM, v Value) (Value, error) {
		s := new(big.Float).SetPrec(2200)
		special, has := 0.0, false
		err := vm.each(v, func(x Value) error {
			f, err := vm.floatArg(x)
			if err != nil {
				return err
			}
			vm.work(4)
			if math.IsInf(f, 0) || math.IsNaN(f) {
				special, has = special+f, true
				return nil
			}
			s.Add(s, new(big.Float).SetFloat64(f))
			return nil
		})
		if has {
			return Float(special), err
		}
		f, _ := s.Float64()
		return Float(f), err
	}, "fsum")
	fns["prod"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("prod", a, kw, &p, 1, "iterable", "/", "*", "start"); err != nil {
			return None, err
		}
		acc := Int(1)
		if p[1].ref != nil {
			acc = p[1]
		}
		err := vm.each(p[0], func(x Value) error {
			r, err := vm.binary(syntax.Mul, acc, x)
			acc = r
			return err
		})
		return acc, err
	}
	fns["hypot"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		xs := make([]float64, len(a))
		for i, v := range a {
			f, err := vm.floatArg(v)
			if err != nil {
				return None, err
			}
			xs[i] = f
		}
		vm.work(4 * len(xs))
		return Float(norm(xs)), nil
	}
	fns["dist"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) != 2 {
			return None, vm.raise(excTypeError, "dist expected 2 arguments, got %d", len(a))
		}
		x, err := vm.items(a[0])
		if err != nil {
			return None, err
		}
		y, err := vm.items(a[1])
		if err != nil {
			return None, err
		}
		if len(x) != len(y) {
			return None, vm.raise(excValueError, "both points must have the same number of dimensions")
		}
		d := make([]float64, len(x))
		for i := range x {
			if err := vm.workCheck(5); err != nil {
				return None, err
			}
			p, err := vm.floatArg(x[i])
			if err != nil {
				return None, err
			}
			q, err := vm.floatArg(y[i])
			if err != nil {
				return None, err
			}
			d[i] = p - q
		}
		return Float(norm(d)), nil
	}
	fns["sumprod"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) != 2 {
			return None, vm.raise(excTypeError, "sumprod expected 2 arguments, got %d", len(a))
		}
		x, err := vm.items(a[0])
		if err != nil {
			return None, err
		}
		y, err := vm.items(a[1])
		if err != nil {
			return None, err
		}
		if len(x) != len(y) {
			return None, vm.raise(excValueError, "Inputs are not the same length")
		}
		acc := Int(0)
		for i := range x {
			m, err := vm.binary(syntax.Mul, x[i], y[i])
			if err != nil {
				return None, err
			}
			if acc, err = vm.binary(syntax.Add, acc, m); err != nil {
				return None, err
			}
			if err := vm.tick(); err != nil {
				return None, err
			}
		}
		return acc, nil
	}
	shared("math", fns, map[string]Value{"pi": Float(math.Pi), "e": Float(math.E), "tau": Float(2 * math.Pi), "inf": Float(math.Inf(1)), "nan": Float(math.NaN())})
}

// ---- functools ----

type partial struct {
	hdr
	fn   Value
	args []Value
	kw   KW
}

var clsPartial = newBuiltinClass("partial", "functools", clsObject)

func (*partial) class() *Class { return clsPartial }
func (p *partial) trace(t *tracer) {
	t.size += int64(40 + 24*len(p.args) + 40*len(p.kw.names))
	t.value(p.fn)
	t.values(p.args)
	t.values(p.kw.vals)
}
func (p *partial) call(vm *VM, a []Value, kw KW) (Value, error) {
	args := append(append(make([]Value, 0, len(p.args)+len(a)), p.args...), a...)
	k := KW{append([]string(nil), p.kw.names...), append([]Value(nil), p.kw.vals...)}
	for i, n := range kw.names {
		if j := indexStr(k.names, n); j >= 0 {
			k.vals[j] = kw.vals[i]
		} else {
			k.names, k.vals = append(k.names, n), append(k.vals, kw.vals[i])
		}
	}
	return vm.call(p.fn, args, k)
}
func (p *partial) attr(vm *VM, n string) (Value, bool, error) {
	switch n {
	case "func":
		return p.fn, true, nil
	case "args":
		return vm.tuple(append([]Value(nil), p.args...)), true, nil
	case "keywords":
		d := vm.dict()
		for i, k := range p.kw.names {
			d.set(vm, vm.str(k), p.kw.vals[i])
		}
		return obj(d), true, nil
	}
	return Value{}, false, nil
}

// cached is a function wrapped by functools.cache or lru_cache.
type cached struct {
	hdr
	fn           Value
	d            *Dict
	max          int
	hits, misses int64
	attrs        map[string]Value
}

var clsCached = newBuiltinClass("_lru_cache_wrapper", "functools", clsObject)

func (*cached) class() *Class     { return clsCached }
func (c *cached) trace(t *tracer) { t.value(c.fn); t.object(c.d) }
func (c *cached) call(vm *VM, a []Value, kw KW) (Value, error) {
	key := append([]Value(nil), a...)
	for i, n := range kw.names {
		key = append(key, vm.str(n), kw.vals[i])
	}
	k := vm.tuple(key)
	v, ok, err := c.d.get(vm, k)
	if err != nil {
		return None, err
	}
	if ok {
		c.hits++
		if c.max > 0 {
			c.d.del(vm, k)
			c.d.set(vm, k, v)
		}
		return v, nil
	}
	c.misses++
	if v, err = vm.call(c.fn, a, kw); err != nil || c.max == 0 {
		return v, err
	}
	if c.max > 0 && c.d.live >= c.max {
		for i := range c.d.ents {
			if c.d.ents[i].k.ref != nil {
				c.d.remove(i)
				break
			}
		}
	}
	return v, c.d.set(vm, k, v)
}
func (c *cached) attr(vm *VM, n string) (Value, bool, error) {
	switch n {
	case "__wrapped__":
		return c.fn, true, nil
	case "cache_clear":
		return vm.native(n, []Value{obj(c)}, func(vm *VM, a []Value, kw KW) (Value, error) {
			c.d.table.clear()
			c.hits, c.misses = 0, 0
			return None, nil
		}), true, nil
	case "cache_info":
		return vm.native(n, []Value{obj(c)}, func(vm *VM, a []Value, kw KW) (Value, error) {
			m := None
			if c.max >= 0 {
				m = Int(int64(c.max))
			}
			info := vm.interned["CacheInfo"]
			if info.ref == nil {
				cl, err := vm.namedTuple("CacheInfo", "functools", []string{"hits", "misses", "maxsize", "currsize"}, nil)
				if err != nil {
					return None, err
				}
				info = obj(cl)
				vm.intern("CacheInfo", info)
			}
			return vm.callArgs(info, Int(c.hits), Int(c.misses), m, Int(int64(c.d.live)))
		}), true, nil
	}
	if err := vm.enter(); err != nil {
		return Value{}, false, err
	}
	defer vm.leave()
	v, err := vm.getAttr(c.fn, n)
	if vm.isExc(err, excAttributeError) {
		return Value{}, false, nil
	}
	return v, err == nil, err
}

func (vm *VM) intern(n string, v Value) {
	if vm.interned == nil {
		vm.interned = map[string]Value{}
	}
	vm.interned[n] = v
}

func initFunctools() {
	clsPartial.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		if len(a) == 0 || !vm.callable(a[0]) {
			return None, vm.raise(excTypeError, "the first argument must be callable")
		}
		vm.charge(int64(130 + 24*len(a) + 40*len(kw.names)))
		return obj(&partial{fn: a[0], args: append([]Value(nil), a[1:]...), kw: KW{append([]string(nil), kw.names...), append([]Value(nil), kw.vals...)}}), nil
	}
	mkCache := func(vm *VM, fn Value, max int) Value {
		vm.charge(96)
		return obj(&cached{fn: fn, d: vm.dict(), max: max})
	}
	fns := map[string]NativeFn{
		"reduce": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("reduce", a, kw, &p, 2, "function", "iterable", "/", "initial"); err != nil {
				return None, err
			}
			acc := p[2]
			err := vm.each(p[1], func(x Value) error {
				if acc.ref == nil {
					acc = x
					return nil
				}
				v, err := vm.callArgs(p[0], acc, x)
				acc = v
				return err
			})
			if err == nil && acc.ref == nil {
				return None, vm.raise(excTypeError, "reduce() of empty iterable with no initial value")
			}
			return orNone(acc), err
		},
		"cache": one(func(vm *VM, v Value) (Value, error) { return mkCache(vm, v, -1), nil }, "cache"),
		"lru_cache": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("lru_cache", a, kw, &p, 0, "maxsize", "typed"); err != nil {
				return None, err
			}
			if p[0].ref != nil && vm.callable(p[0]) {
				return mkCache(vm, p[0], 128), nil
			}
			n := 128
			if p[0].ref != nil {
				if p[0].isNone() {
					n = -1
				} else {
					i, err := vm.index(p[0], "")
					if err != nil {
						return None, err
					}
					n = max(i, 0)
				}
			}
			return vm.native("lru_cache", nil, func(vm *VM, a []Value, kw KW) (Value, error) {
				if len(a) != 1 {
					return None, vm.raise(excTypeError, "lru_cache decorator takes one function")
				}
				return mkCache(vm, a[0], n), nil
			}), nil
		},
		"wraps": func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) != 1 {
				return None, vm.raise(excTypeError, "wraps() takes one argument")
			}
			src := a[0]
			return vm.native("wraps", []Value{src}, func(vm *VM, a []Value, kw KW) (Value, error) {
				if len(a) != 1 {
					return None, vm.raise(excTypeError, "wraps decorator takes one function")
				}
				if f, ok := a[0].ref.(*Func); ok {
					if f.attrs == nil {
						f.attrs = map[string]Value{}
					}
					for _, n := range []string{"__name__", "__qualname__", "__doc__", "__module__"} {
						if v, err := vm.getAttr(src, n); err == nil {
							f.attrs[n] = v
						}
					}
					if s, ok := src.ref.(*Func); ok {
						for n, v := range s.attrs {
							f.attrs[n] = v
						}
					}
					f.attrs["__wrapped__"] = src
				}
				return a[0], nil
			}), nil
		},
		"cmp_to_key": one(func(vm *VM, cmp Value) (Value, error) {
			return vm.native("cmp_to_key", []Value{cmp}, func(vm *VM, a []Value, kw KW) (Value, error) {
				if len(a) != 1 {
					return None, vm.raise(excTypeError, "key function takes one argument")
				}
				vm.charge(64)
				return obj(&cmpKey{cmp: cmp, v: a[0]}), nil
			}), nil
		}, "cmp_to_key"),
		"total_ordering": one(func(vm *VM, v Value) (Value, error) {
			c, ok := v.ref.(*Class)
			if !ok || !c.user {
				return None, vm.raise(excTypeError, "total_ordering requires a class")
			}
			root := ""
			for _, n := range []string{"__lt__", "__le__", "__gt__", "__ge__"} {
				if _, ok := c.find(n); ok {
					root = n
					break
				}
			}
			if root == "" {
				return None, vm.raise(excValueError, "must define at least one ordering operation: < > <= >=")
			}
			for _, n := range []string{"__lt__", "__le__", "__gt__", "__ge__"} {
				if _, ok := c.find(n); ok {
					continue
				}
				m := vm.native(n, nil, func(vm *VM, a []Value, kw KW) (Value, error) {
					f, _ := vm.lookup(c, root)
					r, err := vm.callArgs(f, a[0], a[1])
					if err != nil || r.ref == Object(tNotImpl) {
						return r, err
					}
					x, err := vm.truth(r)
					if err != nil {
						return None, err
					}
					eq, err := vm.eq(a[0], a[1])
					if err != nil {
						return None, err
					}
					less := x && (root[2] == 'l') || !x && root[2] == 'g' && !(root == "__gt__" && eq)
					if root == "__le__" {
						less = x && !eq
					}
					switch n {
					case "__lt__":
						return Bool(less && !eq), nil
					case "__le__":
						return Bool(less || eq), nil
					case "__gt__":
						return Bool(!less && !eq), nil
					}
					return Bool(!less || eq), nil
				})
				m.ref.(*Native).kind = nkMethod
				setAttr(c, n, m)
			}
			vm.classVer++
			return v, nil
		}, "total_ordering"),
		"cached_property": one(func(vm *VM, f Value) (Value, error) {
			n := vm.funcName(f)
			if i := strings.LastIndexByte(n, '.'); i >= 0 {
				n = n[i+1:]
			}
			vm.charge(120)
			return obj(&Property{get: f, cached: n}), nil
		}, "cached_property"),
	}
	shared("functools", fns, map[string]Value{"partial": obj(clsPartial)})
}

type cmpKey struct {
	hdr
	cmp, v Value
}

func (*cmpKey) class() *Class     { return clsObject }
func (c *cmpKey) trace(t *tracer) { t.value(c.cmp); t.value(c.v) }
func (c *cmpKey) compareTo(vm *VM, b Value) (int, bool) {
	o, ok := b.ref.(*cmpKey)
	if !ok {
		return 0, false
	}
	r, err := vm.callArgs(c.cmp, c.v, o.v)
	if err != nil {
		vm.deferred = err
		return 0, true
	}
	if !r.isNum() {
		vm.deferred = vm.raise(excTypeError, "the function of cmp_to_key must return a number, not %s", typeName(r))
		return 0, true
	}
	return numCmp(r, Int(0)), true
}

// ---- itertools ----

func initItertools() {
	iterCls := func(name string) *Class {
		c := newBuiltinClass(name, "itertools", clsObject)
		def(c, map[string]NativeFn{"__iter__": func(vm *VM, a []Value, kw KW) (Value, error) { return a[0], nil }, "__next__": iterNext})
		return c
	}
	vals := map[string]Value{}
	reg := func(name string, f func(vm *VM, c *Class, a []Value, kw KW) (Value, error)) {
		c := iterCls(name)
		c.new = f
		vals[name] = obj(c)
	}
	reg("count", func(vm *VM, c *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("count", a, kw, &p, 0, "start", "step"); err != nil {
			return None, err
		}
		cur, step := Int(0), Int(1)
		if p[0].ref != nil {
			cur = p[0]
		}
		if p[1].ref != nil {
			step = p[1]
		}
		return vm.funcIter(c, nil, func(vm *VM) (Value, bool, error) {
			v := cur
			var err error
			cur, err = vm.binary(syntax.Add, cur, step)
			return v, err == nil, err
		}), nil
	})
	reg("cycle", func(vm *VM, c *Class, a []Value, kw KW) (Value, error) {
		if len(a) != 1 {
			return None, vm.raise(excTypeError, "cycle expected 1 argument, got %d", len(a))
		}
		it, err := vm.iter(a[0])
		if err != nil {
			return None, err
		}
		saved := vm.list(nil).ref.(*List)
		i := -1
		return vm.funcIter(c, []Value{it, obj(saved)}, func(vm *VM) (Value, bool, error) {
			if i < 0 {
				v, ok, err := vm.next(it)
				if err != nil {
					return Value{}, false, err
				}
				if ok {
					return v, true, vm.push(saved, v)
				}
				i = 0
			}
			if len(saved.items) == 0 {
				return Value{}, false, nil
			}
			v := saved.items[i]
			i = (i + 1) % len(saved.items)
			return v, true, nil
		}), nil
	})
	reg("repeat", func(vm *VM, c *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("repeat", a, kw, &p, 1, "object", "times"); err != nil {
			return None, err
		}
		n, err := vm.optInt(p[1], -1)
		if err != nil {
			return None, err
		}
		if p[1].ref != nil {
			n = max(n, 0)
		}
		return vm.funcIter(c, []Value{p[0]}, func(vm *VM) (Value, bool, error) {
			if n == 0 {
				return Value{}, false, nil
			}
			if n > 0 {
				n--
			}
			return p[0], true, nil
		}), nil
	})
	chain := func(vm *VM, c *Class, outer Value) Value {
		refs := []Value{outer, {}}
		return vm.funcIter(c, refs, func(vm *VM) (Value, bool, error) {
			for {
				if refs[1].ref != nil {
					v, ok, err := vm.next(refs[1])
					if ok || err != nil {
						return v, ok, err
					}
					refs[1] = Value{}
				}
				if err := vm.tick(); err != nil {
					return Value{}, false, err
				}
				x, ok, err := vm.next(outer)
				if !ok || err != nil {
					return Value{}, false, err
				}
				if refs[1], err = vm.iter(x); err != nil {
					return Value{}, false, err
				}
			}
		})
	}
	reg("chain", func(vm *VM, c *Class, a []Value, kw KW) (Value, error) {
		it, err := vm.iter(vm.tuple(append([]Value(nil), a...)))
		if err != nil {
			return None, err
		}
		return chain(vm, c, it), nil
	})
	defClass(vals["chain"].ref.(*Class), "from_iterable", func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) != 2 {
			return None, vm.raise(excTypeError, "from_iterable() takes exactly one argument (%d given)", len(a)-1)
		}
		it, err := vm.iter(a[1])
		if err != nil {
			return None, err
		}
		return chain(vm, a[0].ref.(*Class), it), nil
	})
	reg("islice", func(vm *VM, c *Class, a []Value, kw KW) (Value, error) {
		if len(a) < 2 || len(a) > 4 {
			return None, vm.raise(excTypeError, "islice expected at least 2 arguments, got %d", len(a))
		}
		lo, hi, step := 0, -1, 1
		var err error
		get := func(v Value, def int) (int, error) {
			n, err := vm.optInt(v, def)
			if err != nil || n < 0 && !v.isNone() {
				return 0, vm.raise(excValueError, "Indices for islice() must be None or an integer: 0 <= x <= sys.maxsize.")
			}
			return n, nil
		}
		if len(a) == 2 {
			hi, err = get(a[1], -1)
		} else {
			if lo, err = get(a[1], 0); err == nil {
				hi, err = get(a[2], -1)
			}
			if err == nil && len(a) == 4 {
				if step, err = get(a[3], 1); err == nil && step == 0 {
					err = vm.raise(excValueError, "Step for islice() must be a positive integer or None.")
				}
			}
		}
		if err != nil {
			return None, err
		}
		it, err := vm.iter(a[0])
		if err != nil {
			return None, err
		}
		pos, want := 0, lo
		return vm.funcIter(c, []Value{it}, func(vm *VM) (Value, bool, error) {
			for {
				if hi >= 0 && want >= hi {
					for pos < hi { // consume up to stop, as CPython does
						if err := vm.tick(); err != nil {
							return Value{}, false, err
						}
						if _, ok, err := vm.next(it); !ok || err != nil {
							return Value{}, false, err
						}
						pos++
					}
					return Value{}, false, nil
				}
				if err := vm.tick(); err != nil {
					return Value{}, false, err
				}
				v, ok, err := vm.next(it)
				if !ok || err != nil {
					return Value{}, false, err
				}
				pos++
				if pos-1 == want {
					want += step
					return v, true, nil
				}
			}
		}), nil
	})
	while := func(name string, drop bool) {
		reg(name, func(vm *VM, c *Class, a []Value, kw KW) (Value, error) {
			if len(a) != 2 {
				return None, vm.raise(excTypeError, "%s expected 2 arguments, got %d", name, len(a))
			}
			fn := a[0]
			it, err := vm.iter(a[1])
			if err != nil {
				return None, err
			}
			started := false
			return vm.funcIter(c, []Value{fn, it}, func(vm *VM) (Value, bool, error) {
				for {
					if err := vm.tick(); err != nil {
						return Value{}, false, err
					}
					v, ok, err := vm.next(it)
					if !ok || err != nil || drop && started {
						return v, ok, err
					}
					r, err := vm.callArgs(fn, v)
					if err != nil {
						return Value{}, false, err
					}
					t, err := vm.truth(r)
					if err != nil {
						return Value{}, false, err
					}
					if !drop {
						return v, t, nil
					}
					if !t {
						started = true
						return v, true, nil
					}
				}
			}), nil
		})
	}
	while("takewhile", false)
	while("dropwhile", true)
	reg("filterfalse", func(vm *VM, c *Class, a []Value, kw KW) (Value, error) {
		if len(a) != 2 {
			return None, vm.raise(excTypeError, "filterfalse expected 2 arguments, got %d", len(a))
		}
		return vm.filter(a[0], a[1], false)
	})
	reg("starmap", func(vm *VM, c *Class, a []Value, kw KW) (Value, error) {
		if len(a) != 2 {
			return None, vm.raise(excTypeError, "starmap expected 2 arguments, got %d", len(a))
		}
		fn := a[0]
		it, err := vm.iter(a[1])
		if err != nil {
			return None, err
		}
		return vm.funcIter(c, []Value{fn, it}, func(vm *VM) (Value, bool, error) {
			v, ok, err := vm.next(it)
			if !ok || err != nil {
				return Value{}, false, err
			}
			args, err := vm.items(v)
			if err != nil {
				return Value{}, false, err
			}
			r, err := vm.call(fn, args, KW{})
			return r, err == nil, err
		}), nil
	})
	reg("accumulate", func(vm *VM, c *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("accumulate", a, kw, &p, 1, "iterable", "func", "*", "initial"); err != nil {
			return None, err
		}
		it, err := vm.iter(p[0])
		if err != nil {
			return None, err
		}
		refs := []Value{it, p[1], {}}
		init := p[2]
		return vm.funcIter(c, refs, func(vm *VM) (Value, bool, error) {
			if refs[2].ref == nil && init.ref != nil && !init.isNone() {
				refs[2] = init
				return init, true, nil
			}
			v, ok, err := vm.next(it)
			if !ok || err != nil {
				return Value{}, false, err
			}
			if refs[2].ref != nil {
				if p[1].ref == nil || p[1].isNone() {
					v, err = vm.binary(syntax.Add, refs[2], v)
				} else {
					v, err = vm.callArgs(p[1], refs[2], v)
				}
			}
			refs[2] = v
			return v, err == nil, err
		}), nil
	})
	reg("pairwise", func(vm *VM, c *Class, a []Value, kw KW) (Value, error) {
		if len(a) != 1 {
			return None, vm.raise(excTypeError, "pairwise expected 1 argument, got %d", len(a))
		}
		it, err := vm.iter(a[0])
		if err != nil {
			return None, err
		}
		refs := []Value{it, {}}
		return vm.funcIter(c, refs, func(vm *VM) (Value, bool, error) {
			if refs[1].ref == nil {
				v, ok, err := vm.next(it)
				if !ok || err != nil {
					return Value{}, false, err
				}
				refs[1] = v
			}
			v, ok, err := vm.next(it)
			if !ok || err != nil {
				return Value{}, false, err
			}
			t := vm.tupleOf(refs[1], v)
			refs[1] = v
			return t, true, nil
		}), nil
	})
	reg("batched", func(vm *VM, c *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("batched", a, kw, &p, 2, "iterable", "n", "*", "strict"); err != nil {
			return None, err
		}
		n, err := vm.index(p[1], "")
		if err != nil {
			return None, err
		}
		if n < 1 {
			return None, vm.raise(excValueError, "n must be at least one")
		}
		it, err := vm.iter(p[0])
		if err != nil {
			return None, err
		}
		return vm.funcIter(c, []Value{it}, func(vm *VM) (Value, bool, error) {
			var out []Value
			for len(out) < n {
				if err := vm.tick(); err != nil {
					return Value{}, false, err
				}
				v, ok, err := vm.next(it)
				if err != nil {
					return Value{}, false, err
				}
				if !ok {
					break
				}
				out = append(out, v)
				if len(out)&4095 == 0 {
					if err := vm.reserve(int64(48 * len(out))); err != nil {
						return Value{}, false, err
					}
				}
			}
			if len(out) == 0 {
				return Value{}, false, nil
			}
			if len(out) < n && p[2].ref != nil && p[2].n != 0 {
				return Value{}, false, vm.raise(excValueError, "batched(): incomplete batch")
			}
			return vm.tuple(out), true, nil
		}), nil
	})
	reg("zip_longest", func(vm *VM, c *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("zip_longest", nil, kw, &p, 0, "*", "fillvalue"); err != nil {
			return None, err
		}
		its, err := vm.iters(a)
		if err != nil {
			return None, err
		}
		live := len(its)
		fill := orNone(p[0])
		return vm.funcIter(c, its, func(vm *VM) (Value, bool, error) {
			if live == 0 {
				return Value{}, false, nil
			}
			out := make([]Value, len(its))
			for i, it := range its {
				out[i] = fill
				if it.ref == nil {
					continue
				}
				v, ok, err := vm.next(it)
				if err != nil {
					return Value{}, false, err
				}
				if ok {
					out[i] = v
				} else {
					its[i] = Value{}
					if live--; live == 0 {
						return Value{}, false, nil
					}
				}
			}
			return vm.tuple(out), true, nil
		}), nil
	})
	reg("compress", func(vm *VM, c *Class, a []Value, kw KW) (Value, error) {
		if len(a) != 2 {
			return None, vm.raise(excTypeError, "compress expected 2 arguments, got %d", len(a))
		}
		its, err := vm.iters(a)
		if err != nil {
			return None, err
		}
		return vm.funcIter(c, its, func(vm *VM) (Value, bool, error) {
			for {
				if err := vm.tick(); err != nil {
					return Value{}, false, err
				}
				v, ok, err := vm.next(its[0])
				if !ok || err != nil {
					return Value{}, false, err
				}
				s, ok, err := vm.next(its[1])
				if !ok || err != nil {
					return Value{}, false, err
				}
				if t, err := vm.truth(s); t || err != nil {
					return v, err == nil, err
				}
			}
		}), nil
	})
	reg("groupby", func(vm *VM, c *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("groupby", a, kw, &p, 1, "iterable", "key"); err != nil {
			return None, err
		}
		it, err := vm.iter(p[0])
		if err != nil {
			return None, err
		}
		refs := []Value{it, p[1], {}, {}} // iterator, key function, pending value, its key
		advance := func(vm *VM) (bool, error) {
			v, ok, err := vm.next(it)
			if !ok || err != nil {
				refs[2] = Value{}
				return false, err
			}
			k := v
			if p[1].ref != nil && !p[1].isNone() {
				if k, err = vm.callArgs(p[1], v); err != nil {
					return false, err
				}
			}
			refs[2], refs[3] = v, k
			return true, nil
		}
		id, started := 0, false
		var cur Value
		return vm.funcIter(c, refs, func(vm *VM) (Value, bool, error) {
			id++
			for !started || refs[2].ref != nil {
				if !started {
					started = true
					if ok, err := advance(vm); !ok || err != nil {
						return Value{}, false, err
					}
					break
				}
				same, err := vm.eqOrSame(refs[3], cur)
				if err != nil {
					return Value{}, false, err
				}
				if !same {
					break
				}
				if err := vm.tick(); err != nil {
					return Value{}, false, err
				}
				if ok, err := advance(vm); !ok || err != nil {
					return Value{}, false, err
				}
			}
			if refs[2].ref == nil {
				return Value{}, false, nil
			}
			cur = refs[3]
			mine, key := id, cur
			group := vm.funcIter(clsIterator, refs, func(vm *VM) (Value, bool, error) {
				if id != mine || refs[2].ref == nil {
					return Value{}, false, nil
				}
				if same, err := vm.eqOrSame(refs[3], key); !same || err != nil {
					return Value{}, false, err
				}
				v := refs[2]
				_, err := advance(vm)
				return v, err == nil, err
			})
			return vm.tupleOf(key, group), true, nil
		}), nil
	})
	reg("product", func(vm *VM, c *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("product", nil, kw, &p, 0, "*", "repeat"); err != nil {
			return None, err
		}
		rep, err := vm.optInt(p[0], 1)
		if err != nil {
			return None, err
		}
		if rep < 0 || rep*len(a) > 10000 {
			return None, vm.raise(excValueError, "repeat argument out of range")
		}
		var pools [][]Value
		var refs []Value
		for _, x := range a {
			l, err := vm.collect(x)
			if err != nil {
				return None, err
			}
			defer vm.pin(obj(l))()
			refs = append(refs, obj(l))
			pools = append(pools, l.items)
		}
		base := pools
		pools = nil
		for range rep {
			pools = append(pools, base...)
		}
		return vm.odometer(c, refs, pools), nil
	})
	pick := func(name string, repl, perm bool) {
		reg(name, func(vm *VM, c *Class, a []Value, kw KW) (Value, error) {
			var p params
			req := 2
			if perm {
				req = 1
			}
			if err := vm.parse(name, a, kw, &p, req, "iterable", "r"); err != nil {
				return None, err
			}
			l, err := vm.collect(p[0])
			if err != nil {
				return None, err
			}
			n := len(l.items)
			r, err := vm.optInt(p[1], n)
			if err != nil {
				return None, err
			}
			if r < 0 {
				return None, vm.raise(excValueError, "r must be non-negative")
			}
			if r > n && !repl || n == 0 && r > 0 {
				return vm.funcIter(c, nil, func(vm *VM) (Value, bool, error) { return Value{}, false, nil }), nil
			}
			if err := vm.reserve(int64(16 * r)); err != nil {
				return None, err
			}
			ix := make([]int, r)
			used := make([]bool, n)
			for i := range ix {
				if !repl {
					ix[i] = i
					used[i] = true
				}
			}
			first := true
			items := l.items
			return vm.funcIter(c, []Value{obj(l)}, func(vm *VM) (Value, bool, error) {
				vm.work(r / 8)
				if !first {
					ok := false
					if perm {
						for i := r - 1; i >= 0 && !ok; i-- {
							used[ix[i]] = false
							for j := ix[i] + 1; j < n; j++ {
								if !used[j] {
									ix[i], used[j] = j, true
									k := 0
									for m := i + 1; m < r; m++ {
										for used[k] {
											k++
										}
										ix[m], used[k] = k, true
									}
									ok = true
									break
								}
							}
						}
					} else {
						for i := r - 1; i >= 0; i-- {
							lim := n - 1
							if !repl {
								lim = n - r + i
							}
							if ix[i] < lim {
								ix[i]++
								for j := i + 1; j < r; j++ {
									ix[j] = ix[j-1]
									if !repl {
										ix[j]++
									}
								}
								ok = true
								break
							}
						}
					}
					if !ok {
						return Value{}, false, nil
					}
				}
				first = false
				out := make([]Value, r)
				for i, x := range ix {
					out[i] = items[x]
				}
				return vm.tuple(out), true, nil
			}), nil
		})
	}
	pick("combinations", false, false)
	pick("combinations_with_replacement", true, false)
	pick("permutations", false, true)
	shared("itertools", map[string]NativeFn{
		"tee": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("tee", a, kw, &p, 1, "iterable", "n"); err != nil {
				return None, err
			}
			n, err := vm.optInt(p[1], 2)
			if err != nil {
				return None, err
			}
			if n < 0 || n > 1000 {
				return None, vm.raise(excValueError, "n must be >= 0")
			}
			it, err := vm.iter(p[0])
			if err != nil {
				return None, err
			}
			buf := vm.list(nil).ref.(*List)
			out := make([]Value, n)
			for i := range out {
				pos := 0
				out[i] = vm.funcIter(clsIterator, []Value{it, obj(buf)}, func(vm *VM) (Value, bool, error) {
					if pos == len(buf.items) {
						v, ok, err := vm.next(it)
						if !ok || err != nil {
							return Value{}, false, err
						}
						if err := vm.push(buf, v); err != nil {
							return Value{}, false, err
						}
					}
					pos++
					return buf.items[pos-1], true, nil
				})
			}
			return vm.tuple(out), nil
		},
	}, vals)
}

// odometer iterates over the cartesian product of pools.
func (vm *VM) odometer(c *Class, refs []Value, pools [][]Value) Value {
	ix := make([]int, len(pools))
	first := true
	return vm.funcIter(c, refs, func(vm *VM) (Value, bool, error) {
		vm.work(len(pools) / 8)
		if first {
			for _, p := range pools {
				if len(p) == 0 {
					return Value{}, false, nil
				}
			}
			first = false
		} else {
			i := len(ix) - 1
			for ; i >= 0; i-- {
				if ix[i]++; ix[i] < len(pools[i]) {
					break
				}
				ix[i] = 0
			}
			if i < 0 {
				return Value{}, false, nil
			}
		}
		out := make([]Value, len(ix))
		for i, x := range ix {
			out[i] = pools[i][x]
		}
		return vm.tuple(out), true, nil
	})
}

// ---- collections, dataclasses ----

func initCollections() {
	shared("collections", map[string]NativeFn{
		"namedtuple": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("namedtuple", a, kw, &p, 2, "typename", "field_names", "*", "rename", "defaults", "module"); err != nil {
				return None, err
			}
			name, err := vm.strArg(p[0], "namedtuple()")
			if err != nil {
				return None, err
			}
			var fields []string
			if s, ok := p[1].ref.(*Str); ok {
				fields = strings.Fields(strings.ReplaceAll(s.s, ",", " "))
			} else if err := vm.each(p[1], func(v Value) error {
				s, err := vm.strArg(v, "namedtuple()")
				fields = append(fields, s)
				return err
			}); err != nil {
				return None, err
			}
			var defs []Value
			if p[3].ref != nil && !p[3].isNone() {
				d, err := vm.items(p[3])
				if err != nil {
					return None, err
				}
				if len(d) > len(fields) {
					return None, vm.raise(excTypeError, "Got more default values than field names")
				}
				defs = d
			}
			c, err := vm.namedTuple(name, vm.frames[vm.depth-1].mod.name, fields, defs)
			if err != nil {
				return None, err
			}
			return obj(c), nil
		},
	}, map[string]Value{"deque": obj(clsDeque), "defaultdict": obj(clsDefaultDict), "Counter": obj(clsCounter), "OrderedDict": obj(clsOrderedDict)})
}

func (vm *VM) dataOf(v Value, fn string) (*Instance, *dataInfo, error) {
	o, ok := v.ref.(*Instance)
	if !ok || o.cls.data == nil {
		return nil, nil, vm.raise(excTypeError, "%s() should be called on dataclass instances", fn)
	}
	return o, o.cls.data, nil
}

func (vm *VM) asDict(v Value, tup bool) (Value, error) {
	if err := vm.enter(); err != nil {
		return None, err
	}
	defer vm.leave()
	if err := vm.tick(); err != nil {
		return None, err
	}
	switch o := v.ref.(type) {
	case *Instance:
		if o.cls.data == nil {
			return v, nil
		}
		d := vm.dict()
		var t []Value
		for _, f := range o.cls.data.fields {
			if f.initVar {
				continue
			}
			x, err := vm.getAttr(v, f.name)
			if err != nil {
				return None, err
			}
			if x, err = vm.asDict(x, tup); err != nil {
				return None, err
			}
			t = append(t, x)
			d.set(vm, vm.str(f.name), x)
		}
		if tup {
			return vm.tuple(t), nil
		}
		return obj(d), nil
	case *List, *Tuple:
		src, _ := vm.items(v)
		out := make([]Value, len(src))
		for i, x := range src {
			y, err := vm.asDict(x, tup)
			if err != nil {
				return None, err
			}
			out[i] = y
		}
		if t, ok := o.(*Tuple); ok {
			if t.named != nil {
				return obj(&Tuple{items: out, named: t.named}), nil
			}
			return vm.tuple(out), nil
		}
		return vm.list(out), nil
	case *Dict:
		d := vm.dict()
		for _, e := range o.ents {
			if e.k.ref != nil {
				x, err := vm.asDict(e.v, tup)
				if err != nil {
					return None, err
				}
				if err := d.setHash(vm, e.k, x, e.h); err != nil {
					return None, err
				}
			}
		}
		return obj(d), nil
	}
	return v, nil
}

func initDataclasses() {
	flag := func(vm *VM, v Value, def bool) bool {
		if v.ref == nil {
			return def
		}
		t, _ := vm.truth(v)
		return t
	}
	shared("dataclasses", map[string]NativeFn{
		"dataclass": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			var o dataInfo
			opts := []*bool{&o.init, &o.repr, &o.eq, &o.order, &o.frozen, &o.kwOnly}
			names := []string{"init", "repr", "eq", "order", "frozen", "kw_only", "slots", "unsafe_hash"}
			o.init, o.repr, o.eq = true, true, true
			if err := vm.parse("dataclass", nil, kw, &p, 0, append([]string{"*"}, names...)...); err != nil {
				return None, err
			}
			for i, t := range opts {
				*t = flag(vm, p[i], *t)
			}
			apply := func(vm *VM, a []Value, kw KW) (Value, error) {
				if len(a) == 1 {
					if c, ok := a[0].ref.(*Class); ok && c.user {
						return a[0], vm.dataclass(c, o)
					}
				}
				return None, vm.raise(excTypeError, "dataclass() should be used on a class")
			}
			if len(a) > 0 {
				return apply(vm, a, KW{})
			}
			return vm.native("dataclass", nil, apply), nil
		},
		"field": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("field", a, kw, &p, 0, "*", "default", "default_factory", "init", "repr", "compare", "hash", "kw_only", "metadata"); err != nil {
				return None, err
			}
			if p[0].ref != nil && p[1].ref != nil {
				return None, vm.raise(excValueError, "cannot specify both default and default_factory")
			}
			vm.charge(160)
			return obj(&Field{f: dfield{def: p[0], factory: p[1], init: flag(vm, p[2], true), repr: flag(vm, p[3], true), compare: flag(vm, p[4], true),
				hash: flag(vm, p[5], true) || p[5].isNone(), kwOnly: flag(vm, p[6], false)}}), nil
		},
		"fields": one(func(vm *VM, v Value) (Value, error) {
			var d *dataInfo
			switch o := v.ref.(type) {
			case *Instance:
				d = o.cls.data
			case *Class:
				d = o.data
			}
			if d == nil {
				return None, vm.raise(excTypeError, "must be called with a dataclass type or instance")
			}
			var out []Value
			for _, f := range d.fields {
				if !f.initVar {
					out = append(out, vm.fieldValue(f))
				}
			}
			return vm.tuple(out), nil
		}, "fields"),
		"asdict": one(func(vm *VM, v Value) (Value, error) {
			if _, _, err := vm.dataOf(v, "asdict"); err != nil {
				return None, err
			}
			return vm.asDict(v, false)
		}, "asdict"),
		"astuple": one(func(vm *VM, v Value) (Value, error) {
			if _, _, err := vm.dataOf(v, "astuple"); err != nil {
				return None, err
			}
			return vm.asDict(v, true)
		}, "astuple"),
		"is_dataclass": one(func(vm *VM, v Value) (Value, error) {
			switch o := v.ref.(type) {
			case *Instance:
				return Bool(o.cls.data != nil), nil
			case *Class:
				return Bool(o.data != nil), nil
			}
			return False, nil
		}, "is_dataclass"),
		"replace": func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) != 1 {
				return None, vm.raise(excTypeError, "replace() takes 1 positional argument but %d were given", len(a))
			}
			o, d, err := vm.dataOf(a[0], "replace")
			if err != nil {
				return None, err
			}
			k := KW{append([]string(nil), kw.names...), append([]Value(nil), kw.vals...)}
			for _, f := range d.fields {
				if !f.init || indexStr(k.names, f.name) >= 0 {
					continue
				}
				v, err := vm.getAttr(a[0], f.name)
				if err != nil {
					return None, err
				}
				k.names, k.vals = append(k.names, f.name), append(k.vals, v)
			}
			return vm.call(obj(o.cls), nil, k)
		},
	}, map[string]Value{"FrozenInstanceError": obj(excFrozen), "MISSING": obj(missingType), "KW_ONLY": obj(kwOnlyType), "Field": obj(clsField),
		"InitVar": obj(&typingForm{hdr: hdr{static}, name: "InitVar"})})
}

// ---- random, time ----

func (vm *VM) rand() *rand.Rand {
	if vm.rng == nil {
		seed := rand.Uint64()
		if vm.opt.Seed != nil {
			seed = *vm.opt.Seed
		}
		vm.rng = rand.New(rand.NewPCG(seed, 0x9E3779B97F4A7C15))
	}
	return vm.rng
}

func initRandom() {
	below := func(vm *VM, n *big.Int) *big.Int {
		if n.IsInt64() {
			return big.NewInt(vm.rand().Int64N(n.Int64()))
		}
		bits := n.BitLen() // as many random bits are below n at least every second time
		b := make([]byte, (bits+63)/64*8)
		r := new(big.Int)
		for {
			for i := 0; i < len(b); i += 8 {
				binary.BigEndian.PutUint64(b[i:], vm.rand().Uint64())
			}
			r.SetBytes(b)
			r.Rsh(r, uint(len(b)*8-bits))
			if r.Cmp(n) < 0 {
				return r
			}
		}
	}
	seqOf := func(vm *VM, v Value) ([]Value, error) {
		if s, ok := v.ref.(*Str); ok {
			l, err := vm.collect(obj(s))
			return l.items, err
		}
		if !isSequence(vm, v) {
			return nil, vm.raise(excTypeError, "'%s' object is not a sequence", typeName(v))
		}
		return vm.items(v)
	}
	fns := map[string]NativeFn{
		"random": func(vm *VM, a []Value, kw KW) (Value, error) { return Float(vm.rand().Float64()), nil },
		"seed": func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) == 0 || a[0].isNone() {
				vm.rng = nil
				vm.rand()
				return None, nil
			}
			h, err := vm.hash(a[0])
			vm.rng = rand.New(rand.NewPCG(h, 0x9E3779B97F4A7C15))
			return None, err
		},
		"uniform": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("uniform", a, kw, &p, 2, "a", "b"); err != nil {
				return None, err
			}
			x, err := vm.floatArg(p[0])
			if err != nil {
				return None, err
			}
			y, err := vm.floatArg(p[1])
			return Float(x + (y-x)*vm.rand().Float64()), err
		},
		"randint": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("randint", a, kw, &p, 2, "a", "b"); err != nil {
				return None, err
			}
			x, err := vm.intArg(p[0])
			if err != nil {
				return None, err
			}
			y, err := vm.intArg(p[1])
			if err != nil {
				return None, err
			}
			n := new(big.Int).Sub(y, x)
			n.Add(n, big.NewInt(1))
			if n.Sign() <= 0 {
				return None, vm.raise(excValueError, "empty range in randrange(%s, %s)", x, new(big.Int).Add(y, big.NewInt(1)))
			}
			return vm.bigInt(n.Add(x, below(vm, n))), nil
		},
		"randrange": func(vm *VM, a []Value, kw KW) (Value, error) {
			r, err := clsRange.new(vm, clsRange, a, kw)
			if err != nil {
				return None, err
			}
			g := r.ref.(*Range)
			if g.n == 0 {
				return None, vm.raise(excValueError, "empty range for randrange()")
			}
			return Int(g.start + vm.rand().Int64N(g.n)*g.step), nil
		},
		"choice": one(func(vm *VM, v Value) (Value, error) {
			s, err := seqOf(vm, v)
			if err != nil {
				return None, err
			}
			if len(s) == 0 {
				return None, vm.raise(excIndexError, "Cannot choose from an empty sequence")
			}
			return s[vm.rand().IntN(len(s))], nil
		}, "choice"),
		"choices": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("choices", a, kw, &p, 1, "population", "weights", "*", "cum_weights", "k"); err != nil {
				return None, err
			}
			s, err := seqOf(vm, p[0])
			if err != nil {
				return None, err
			}
			k, err := vm.optInt(p[3], 1)
			if err != nil {
				return None, err
			}
			k = max(k, 0)
			if len(s) == 0 {
				return None, vm.raise(excIndexError, "Cannot choose from an empty sequence")
			}
			if err := vm.reserve(int64(24 * k)); err != nil {
				return None, err
			}
			var cum []float64
			for i, w := range p[1:3] {
				if w.ref == nil || w.isNone() {
					continue
				}
				t := 0.0
				if err := vm.each(w, func(x Value) error {
					f, err := vm.floatArg(x)
					if i == 0 {
						t += f
					} else {
						t = f
					}
					cum = append(cum, t)
					return err
				}); err != nil {
					return None, err
				}
				if len(cum) != len(s) {
					return None, vm.raise(excValueError, "The number of weights does not match the population")
				}
				if t <= 0 {
					return None, vm.raise(excValueError, "Total of weights must be greater than zero")
				}
			}
			out := make([]Value, k)
			for i := range out {
				if err := vm.tick(); err != nil {
					return None, err
				}
				if cum == nil {
					out[i] = s[vm.rand().IntN(len(s))]
					continue
				}
				x := vm.rand().Float64() * cum[len(cum)-1]
				lo, hi := 0, len(cum)-1
				for lo < hi {
					m := (lo + hi) / 2
					if x < cum[m] {
						hi = m
					} else {
						lo = m + 1
					}
				}
				out[i] = s[lo]
			}
			return vm.list(out), nil
		},
		"sample": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("sample", a, kw, &p, 2, "population", "k"); err != nil {
				return None, err
			}
			s, err := seqOf(vm, p[0])
			if err != nil {
				return None, err
			}
			k, err := vm.index(p[1], "")
			if err != nil {
				return None, err
			}
			if k < 0 || k > len(s) {
				return None, vm.raise(excValueError, "Sample larger than population or is negative")
			}
			if err := vm.reserve(int64(24 * len(s))); err != nil {
				return None, err
			}
			c := append([]Value(nil), s...)
			vm.work(len(c) / 8)
			for i := range k {
				j := i + vm.rand().IntN(len(c)-i)
				c[i], c[j] = c[j], c[i]
			}
			return vm.list(c[:k:k]), nil
		},
		"shuffle": one(func(vm *VM, v Value) (Value, error) {
			l, ok := v.ref.(*List)
			if !ok {
				return None, vm.raise(excTypeError, "'%s' object does not support item assignment", typeName(v))
			}
			vm.work(len(l.items) / 4)
			vm.rand().Shuffle(len(l.items), func(i, j int) { l.items[i], l.items[j] = l.items[j], l.items[i] })
			return None, nil
		}, "shuffle"),
		"gauss":         normal,
		"normalvariate": normal,
		"expovariate": func(vm *VM, a []Value, kw KW) (Value, error) {
			l := 1.0
			if len(a) > 0 {
				f, err := vm.floatArg(a[0])
				if err != nil {
					return None, err
				}
				l = f
			}
			if l == 0 {
				return None, vm.raise(excZeroDivision, "division by zero")
			}
			return Float(vm.rand().ExpFloat64() / l), nil
		},
		"getrandbits": one(func(vm *VM, v Value) (Value, error) {
			k, err := vm.index(v, "")
			if err != nil {
				return None, err
			}
			if k < 0 {
				return None, vm.raise(excValueError, "number of bits must be non-negative")
			}
			if err := vm.bigSize(k); err != nil {
				return None, err
			}
			if k == 0 {
				return Int(0), nil
			}
			return vm.bigInt(below(vm, new(big.Int).Lsh(big.NewInt(1), uint(k)))), nil
		}, "getrandbits"),
	}
	initRandomClass(fns)
	shared("random", fns, map[string]Value{"Random": obj(clsRandom)})
}

func normal(vm *VM, a []Value, kw KW) (Value, error) {
	var p params
	if err := vm.parse("gauss", a, kw, &p, 0, "mu", "sigma"); err != nil {
		return None, err
	}
	f := [2]float64{0, 1}
	for i := range f {
		if p[i].ref != nil {
			x, err := vm.floatArg(p[i])
			if err != nil {
				return None, err
			}
			f[i] = x
		}
	}
	return Float(f[0] + f[1]*vm.rand().NormFloat64()), nil
}

// timeFns are the functions of the time module; datetime.go adds more.
var timeFns = map[string]NativeFn{}

func initTime() {
	mono := func(vm *VM, a []Value, kw KW) (Value, error) {
		return Float(vm.opt.Now().Sub(vm.epochTime()).Seconds()), nil
	}
	ns := func(vm *VM, a []Value, kw KW) (Value, error) {
		return Int(int64(vm.opt.Now().Sub(vm.epochTime()))), nil
	}
	for n, f := range map[string]NativeFn{
		"time": func(vm *VM, a []Value, kw KW) (Value, error) {
			return Float(float64(vm.opt.Now().UnixNano()) / 1e9), nil
		},
		"time_ns":      func(vm *VM, a []Value, kw KW) (Value, error) { return Int(vm.opt.Now().UnixNano()), nil },
		"monotonic":    mono,
		"perf_counter": mono,
		"process_time": mono,
		"monotonic_ns": ns, "perf_counter_ns": ns,
		"sleep": one(func(vm *VM, v Value) (Value, error) {
			f, err := vm.floatArg(v)
			if err != nil {
				return None, err
			}
			if f < 0 {
				return None, vm.raise(excValueError, "sleep length must be non-negative")
			}
			if !vm.opt.Sleep {
				return None, nil // sleeping has no effect unless the host allows it
			}
			t := time.Now()
			timer := time.NewTimer(time.Duration(min(f, 1e6) * 1e9))
			defer timer.Stop()
			vm.waiting.Store(true)
			select {
			case <-timer.C:
			case <-vm.ctx.Done():
				vm.stop.Store(true)
				vm.force()
			}
			vm.waiting.Store(false)
			vm.hostTime += time.Since(t)
			return None, nil
		}, "sleep"),
	} {
		timeFns[n] = f
	}
	stdlib["time"] = func(vm *VM) (*Module, error) {
		m := map[string]Value{"timezone": Int(0), "tzname": vm.strTuple([]string{"UTC", "UTC"})}
		for n, f := range timeFns {
			m[n] = staticFn(n, f)
		}
		return NewModule("time", m), nil
	}
}

func (vm *VM) epochTime() time.Time {
	if vm.firstClock.IsZero() {
		vm.firstClock = vm.opt.Now()
	}
	return vm.firstClock
}

// ---- operator and small modules ----

func initOperator() {
	fns := map[string]NativeFn{}
	two := func(name string, f func(vm *VM, a, b Value) (Value, error)) {
		fns[name] = func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) != 2 {
				return None, vm.raise(excTypeError, "%s expected 2 arguments, got %d", name, len(a))
			}
			return f(vm, a[0], a[1])
		}
	}
	for n, op := range map[string]syntax.Op{"add": syntax.Add, "sub": syntax.Sub, "mul": syntax.Mul, "truediv": syntax.Div, "floordiv": syntax.FloorDiv,
		"mod": syntax.Mod, "pow": syntax.Pow, "and_": syntax.BitAnd, "or_": syntax.BitOr, "xor": syntax.BitXor, "lshift": syntax.LShift, "rshift": syntax.RShift} {
		two(n, func(vm *VM, a, b Value) (Value, error) { return vm.binary(op, a, b) })
	}
	for n, op := range map[string]syntax.Op{"eq": syntax.Eq, "ne": syntax.Ne, "lt": syntax.Lt, "le": syntax.Le, "gt": syntax.Gt, "ge": syntax.Ge, "is_": syntax.Is, "is_not": syntax.IsNot} {
		two(n, func(vm *VM, a, b Value) (Value, error) { return vm.compare(op, a, b) })
	}
	two("contains", func(vm *VM, a, b Value) (Value, error) { ok, err := vm.contains(a, b); return Bool(ok), err })
	two("getitem", func(vm *VM, a, b Value) (Value, error) { return vm.getItem(a, b) })
	fns["neg"] = one(func(vm *VM, v Value) (Value, error) { return vm.unary(syntax.Neg, v) }, "neg")
	fns["not_"] = one(func(vm *VM, v Value) (Value, error) { return vm.unary(syntax.Not, v) }, "not_")
	fns["truth"] = one(func(vm *VM, v Value) (Value, error) { t, err := vm.truth(v); return Bool(t), err }, "truth")
	getter := func(name string, get func(vm *VM, v, k Value) (Value, error)) {
		fns[name] = func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) == 0 {
				return None, vm.raise(excTypeError, "%s expected at least 1 argument, got 0", name)
			}
			keys := append([]Value(nil), a...)
			return vm.native(name, keys, func(vm *VM, a []Value, kw KW) (Value, error) {
				if len(a) != 1 {
					return None, vm.raise(excTypeError, "%s expected 1 argument, got %d", name, len(a))
				}
				if len(keys) == 1 {
					return get(vm, a[0], keys[0])
				}
				out := make([]Value, len(keys))
				for i, k := range keys {
					v, err := get(vm, a[0], k)
					if err != nil {
						return None, err
					}
					out[i] = v
				}
				return vm.tuple(out), nil
			}), nil
		}
	}
	getter("itemgetter", func(vm *VM, v, k Value) (Value, error) { return vm.getItem(v, k) })
	getter("attrgetter", func(vm *VM, v, k Value) (Value, error) {
		s, err := vm.strArg(k, "attrgetter")
		if err != nil {
			return None, err
		}
		for _, n := range strings.Split(s, ".") {
			if v, err = vm.getAttr(v, n); err != nil {
				return None, err
			}
		}
		return v, nil
	})
	fns["methodcaller"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) == 0 {
			return None, vm.raise(excTypeError, "methodcaller needs at least one argument, the method name")
		}
		n, err := vm.strArg(a[0], "methodcaller")
		if err != nil {
			return None, err
		}
		args := append([]Value(nil), a[1:]...)
		k := KW{append([]string(nil), kw.names...), append([]Value(nil), kw.vals...)}
		return vm.native("methodcaller", append(append([]Value(nil), args...), k.vals...), func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) != 1 {
				return None, vm.raise(excTypeError, "methodcaller expected 1 argument, got %d", len(a))
			}
			f, err := vm.getAttr(a[0], n)
			if err != nil {
				return None, err
			}
			return vm.call(f, args, k)
		}), nil
	}
	shared("operator", fns, nil)
}

func (vm *VM) copyValue(v Value, deep bool, memo map[Object]Value) (Value, error) {
	if err := vm.enter(); err != nil {
		return None, err
	}
	defer vm.leave()
	if err := vm.tick(); err != nil {
		return None, err
	}
	if m, ok := memo[v.ref]; ok {
		return m, nil
	}
	sub := func(x Value) (Value, error) {
		if !deep {
			return x, nil
		}
		return vm.copyValue(x, true, memo)
	}
	switch o := v.ref.(type) {
	case *Bytes:
		if !o.mut {
			return v, nil
		}
		b, err := vm.byteSeq(v)
		n := o.like(vm.bytes(b))
		memo[o] = n
		return n, err
	case *List:
		n := vm.list(nil).ref.(*List)
		memo[o] = obj(n)
		for _, x := range o.items {
			y, err := sub(x)
			if err != nil {
				return None, err
			}
			if err := vm.push(n, y); err != nil {
				return None, err
			}
		}
		return obj(n), nil
	case *Tuple:
		if !deep {
			return v, nil
		}
		out := make([]Value, len(o.items))
		same := true
		for i, x := range o.items {
			y, err := sub(x)
			if err != nil {
				return None, err
			}
			out[i] = y
			same = same && x == y
		}
		if same {
			return v, nil
		}
		vm.charge(int64(80 + 24*len(out)))
		return obj(&Tuple{items: out, named: o.named}), nil
	case *Dict:
		n := vm.dict()
		n.cls, n.factory = o.cls, o.factory
		memo[o] = obj(n)
		for _, e := range o.ents {
			if e.k.ref == nil {
				continue
			}
			k, err := sub(e.k)
			if err != nil {
				return None, err
			}
			x, err := sub(e.v)
			if err != nil {
				return None, err
			}
			if err := n.set(vm, k, x); err != nil {
				return None, err
			}
		}
		return obj(n), nil
	case *Set:
		if o.frozen {
			return v, nil
		}
		n := vm.set()
		return obj(n), n.d.copyFrom(vm, &o.d)
	case *Deque:
		n := &Deque{maxlen: o.maxlen}
		memo[o] = obj(n)
		for _, x := range o.values() {
			y, err := sub(x)
			if err != nil {
				return None, err
			}
			if err := n.pushRight(vm, y); err != nil {
				return None, err
			}
		}
		return obj(n), nil
	case *Instance:
		if o.cls.enum != nil {
			return v, nil
		}
		name := "__copy__"
		if deep {
			name = "__deepcopy__"
		}
		if f, ok := vm.lookup(o.cls, name); ok {
			if deep {
				return vm.callArgs(f, v, obj(vm.dict()))
			}
			return vm.callArgs(f, v)
		}
		n := &Instance{cls: o.cls, shape: o.shape, slots: append([]Value(nil), o.slots...)}
		vm.charge(int64(72 + 24*len(n.slots)))
		if o.exc != nil {
			n.exc = &excData{args: o.exc.args}
		}
		memo[o] = obj(n)
		if o.data.ref != nil {
			d, err := vm.copyValue(o.data, deep, memo)
			if err != nil {
				return None, err
			}
			n.data = d
		}
		for i, x := range n.slots {
			y, err := sub(x)
			if err != nil {
				return None, err
			}
			n.slots[i] = y
		}
		return obj(n), nil
	}
	return v, nil
}

func initMisc() {
	shared("copy", map[string]NativeFn{
		"copy": one(func(vm *VM, v Value) (Value, error) { return vm.copyValue(v, false, map[Object]Value{}) }, "copy"),
		"deepcopy": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("deepcopy", a, kw, &p, 1, "x", "memo"); err != nil {
				return None, err
			}
			return vm.copyValue(p[0], true, map[Object]Value{})
		},
	}, nil)
	str := func(s string) Value { return obj(staticStr(s)) }
	low, up, dig, punct := "abcdefghijklmnopqrstuvwxyz", "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "0123456789", "!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~"
	shared("string", map[string]NativeFn{"capwords": func(vm *VM, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("capwords", a, kw, &p, 1, "s", "sep"); err != nil {
			return None, err
		}
		s, err := vm.strArg(p[0], "capwords()")
		if err != nil {
			return None, err
		}
		sep, err := vm.optStr(p[1], " ", "capwords")
		if err != nil {
			return None, err
		}
		parts := strings.Fields(s)
		if p[1].ref != nil && !p[1].isNone() && sep != "" {
			parts = strings.Split(s, sep)
		}
		for i := range parts {
			parts[i] = capitalize(parts[i])
		}
		return vm.str(strings.Join(parts, sep)), nil
	}}, map[string]Value{"ascii_lowercase": str(low), "ascii_uppercase": str(up), "ascii_letters": str(low + up), "digits": str(dig),
		"hexdigits": str(dig + "abcdefABCDEF"), "octdigits": str("01234567"), "punctuation": str(punct), "whitespace": str(" \t\n\r\v\f"),
		"printable": str(dig + low + up + punct + " \t\n\r\v\f")})
	stdlib["sys"] = func(vm *VM) (*Module, error) {
		ver, err := vm.namedTuple("version_info", "sys", []string{"major", "minor", "micro", "releaselevel", "serial"}, nil)
		if err != nil {
			return nil, err
		}
		vi, err := vm.callArgs(obj(ver), Int(3), Int(14), Int(0), vm.str("final"), Int(0))
		if err != nil {
			return nil, err
		}
		return NewModule("sys", map[string]Value{"stdout": obj(&stream{name: "<stdout>"}), "stderr": obj(&stream{name: "<stderr>"}),
			"setrecursionlimit": staticFn("setrecursionlimit", func(vm *VM, a []Value, kw KW) (Value, error) {
				if len(a) != 1 {
					return None, vm.raise(excTypeError, "setrecursionlimit() takes exactly one argument (%d given)", len(a))
				}
				n, err := vm.index(a[0], "")
				if err != nil {
					return None, err
				}
				if n < 1 {
					return None, vm.raise(excValueError, "recursion limit must be greater or equal than 1")
				}
				vm.lim.Depth = min(n, vm.maxDepth) // the host limit cannot be raised
				return None, nil
			}),
			"maxsize": Int(math.MaxInt64), "version": str("3.14.0 (gpy)"), "version_info": vi,
			"platform": str("gpy"), "argv": vm.list(nil), "byteorder": str("little"),
			"getrecursionlimit": staticFn("getrecursionlimit", func(vm *VM, a []Value, kw KW) (Value, error) { return Int(int64(vm.lim.Depth)), nil }),
			"exit": staticFn("exit", func(vm *VM, a []Value, kw KW) (Value, error) {
				return None, vm.raiseArgs(excSystemExit, append([]Value(nil), a...)...)
			}),
		}), nil
	}
}
