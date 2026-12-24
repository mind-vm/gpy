package vm

import (
	"github.com/mind-vm/gpy/internal/syntax"
)

// Special methods of builtin types, for explicit calls such as x.__len__().
func init() {
	fix := func(name string, n int, f func(vm *VM, a []Value) (Value, error)) NativeFn {
		return func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) != n+1 || len(kw.names) > 0 {
				return None, vm.raise(excTypeError, "%s() expected %d argument%s, got %d", name, n, plural(n), max(len(a)-1, 0))
			}
			return f(vm, a)
		}
	}
	length := fix("__len__", 0, func(vm *VM, a []Value) (Value, error) { n, err := vm.length(a[0]); return Int(int64(n)), err })
	contains := fix("__contains__", 1, func(vm *VM, a []Value) (Value, error) { ok, err := vm.contains(a[0], a[1]); return Bool(ok), err })
	iter := fix("__iter__", 0, func(vm *VM, a []Value) (Value, error) { return vm.iter(a[0]) })
	get := fix("__getitem__", 1, func(vm *VM, a []Value) (Value, error) { return vm.getItem(a[0], a[1]) })
	// Constructors of mutable containers, for super().__init__(...).
	for _, c := range []*Class{clsList, clsDict, clsSet, clsDeque, clsDefaultDict, clsCounter, clsOrderedDict} {
		def(c, map[string]NativeFn{"__init__": func(vm *VM, a []Value, kw KW) (Value, error) {
			v, err := c.new(vm, c, a[1:], kw)
			if err != nil {
				return None, err
			}
			switch o := a[0].ref.(type) {
			case *List:
				o.items = v.ref.(*List).items
			case *Dict:
				n := v.ref.(*Dict)
				o.table, o.factory = n.table, n.factory
			case *Set:
				o.d = v.ref.(*Set).d
			case *Deque:
				n := v.ref.(*Deque)
				o.buf, o.head, o.n, o.maxlen = n.buf, n.head, n.n, n.maxlen
			}
			return None, nil
		}})
	}
	all := []*Class{clsInt, clsFloat, clsStr, clsBytes, clsBytearray, clsList, clsTuple, clsDict, clsSet, clsFrozenSet, clsRange, clsDeque}
	for _, c := range all {
		def(c, map[string]NativeFn{
			"__repr__": fix("__repr__", 0, func(vm *VM, a []Value) (Value, error) { s, err := vm.repr(a[0]); return vm.str(s), err }),
			"__hash__": fix("__hash__", 0, func(vm *VM, a []Value) (Value, error) { return builtinFuncs["hash"](vm, a, KW{}) }),
			"__bool__": fix("__bool__", 0, func(vm *VM, a []Value) (Value, error) { t, err := vm.truth(a[0]); return Bool(t), err }),
			"__format__": fix("__format__", 1, func(vm *VM, a []Value) (Value, error) {
				s, err := vm.strArg(a[1], "__format__()")
				if err != nil {
					return None, err
				}
				r, err := vm.format(a[0], s)
				return vm.str(r), err
			}),
		})
		for op, n := range cmpNames {
			def(c, map[string]NativeFn{n[0]: fix(n[0], 1, func(vm *VM, a []Value) (Value, error) {
				a[1] = unwrapEnum(a[1])
				if a[0].ref.class() != a[1].ref.class() && !(isNumber(a[0]) && isNumber(a[1])) {
					return NotImpl, nil
				}
				return vm.compareNI(op, a[0], a[1])
			})})
		}
		for op, n := range dunder {
			ok := false
			switch syntax.Op(op) {
			case syntax.MatMul:
			case syntax.Add, syntax.Mul:
				ok = c != clsDict && c != clsSet && c != clsFrozenSet && c != clsRange
			case syntax.BitOr, syntax.BitAnd, syntax.BitXor:
				ok = c == clsInt || c == clsSet || c == clsFrozenSet || c == clsDict && syntax.Op(op) == syntax.BitOr
			case syntax.Sub:
				ok = c == clsInt || c == clsFloat || c == clsSet || c == clsFrozenSet
			case syntax.LShift, syntax.RShift:
				ok = c == clsInt
			case syntax.Mod:
				ok = c == clsInt || c == clsFloat || c == clsStr
			default:
				ok = c == clsInt || c == clsFloat
			}
			if !ok {
				continue
			}
			o := syntax.Op(op)
			def(c, map[string]NativeFn{
				n[0]: fix(n[0], 1, func(vm *VM, a []Value) (Value, error) { return vm.binaryNI(o, a[0], unwrapEnum(a[1])) }),
				n[1]: fix(n[1], 1, func(vm *VM, a []Value) (Value, error) { return vm.binaryNI(o, unwrapEnum(a[1]), a[0]) }),
			})
		}
		if c != clsInt && c != clsFloat {
			def(c, map[string]NativeFn{"__len__": length, "__contains__": contains, "__iter__": iter})
			if c != clsSet && c != clsFrozenSet {
				def(c, map[string]NativeFn{"__getitem__": get})
			}
			delAttr(c, "__bool__")
		}
		if c == clsStr {
			def(c, map[string]NativeFn{"__str__": fix("__str__", 0, func(vm *VM, a []Value) (Value, error) { return a[0], nil })})
		}
	}
	for _, c := range []*Class{clsList, clsDict, clsDeque} {
		def(c, map[string]NativeFn{
			"__setitem__": fix("__setitem__", 2, func(vm *VM, a []Value) (Value, error) { return None, vm.setItem(a[0], a[1], a[2]) }),
			"__delitem__": fix("__delitem__", 1, func(vm *VM, a []Value) (Value, error) { return None, vm.delItem(a[0], a[1]) }),
		})
	}
	for _, c := range []*Class{clsList, clsDict, clsSet, clsDeque} {
		setAttr(c, "__hash__", None)
	}
	un := func(op syntax.Op, name string) NativeFn {
		return fix(name, 0, func(vm *VM, a []Value) (Value, error) { return vm.unary(op, a[0]) })
	}
	for _, c := range []*Class{clsInt, clsFloat} {
		def(c, map[string]NativeFn{
			"__neg__": un(syntax.Neg, "__neg__"), "__pos__": un(syntax.UPos, "__pos__"),
			"__abs__":   fix("__abs__", 0, func(vm *VM, a []Value) (Value, error) { return builtinFuncs["abs"](vm, a, KW{}) }),
			"__int__":   fix("__int__", 0, func(vm *VM, a []Value) (Value, error) { return vm.toInt(a[0]) }),
			"__float__": fix("__float__", 0, func(vm *VM, a []Value) (Value, error) { return vm.toFloatValue(a[0]) }),
		})
	}
	def(clsInt, map[string]NativeFn{"__invert__": un(syntax.Invert, "__invert__"),
		"__index__": fix("__index__", 0, func(vm *VM, a []Value) (Value, error) { return vm.toInt(a[0]) })})
	for _, c := range []*Class{clsFunction, clsNative, clsMethod} {
		def(c, map[string]NativeFn{"__call__": func(vm *VM, a []Value, kw KW) (Value, error) { return vm.call(a[0], a[1:], kw) }})
	}
}
