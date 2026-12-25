package vm

import (
	"sort"
	"strings"

	"github.com/mind-vm/gpy/internal/compile"
)

func newBuiltinClass(name, module string, base *Class) *Class {
	c := &Class{hdr: hdr{static}, name: name, module: module, qual: name, attrs: map[string]Value{}, doc: None}
	if base != nil {
		c.bases = []*Class{base}
		c.mro = append([]*Class{c}, base.mro...)
	} else {
		c.mro = []*Class{c}
	}
	builtinTypes = append(builtinTypes, c)
	return c
}

var builtinTypes []*Class

func bcls(name string) *Class { return newBuiltinClass(name, "builtins", clsObject) }

var (
	clsObject        = newBuiltinClass("object", "builtins", nil)
	clsType          = bcls("type")
	clsInt           = bcls("int")
	clsBool          = newBuiltinClass("bool", "builtins", clsInt)
	clsFloat         = bcls("float")
	clsNone          = bcls("NoneType")
	clsEllipsis      = bcls("ellipsis")
	clsNotImpl       = bcls("NotImplementedType")
	clsStr           = bcls("str")
	clsBytes         = bcls("bytes")
	clsList          = bcls("list")
	clsTuple         = bcls("tuple")
	clsDict          = bcls("dict")
	clsSet           = bcls("set")
	clsFrozenSet     = bcls("frozenset")
	clsRange         = bcls("range")
	clsSlice         = bcls("slice")
	clsCell          = bcls("cell")
	clsFunction      = bcls("function")
	clsNative        = bcls("builtin_function_or_method")
	clsMethod        = bcls("method")
	clsModule        = bcls("module")
	clsProperty      = bcls("property")
	clsStaticMethod  = bcls("staticmethod")
	clsClassMethod   = bcls("classmethod")
	clsSuper         = bcls("super")
	clsGenerator     = bcls("generator")
	clsIterator      = bcls("iterator")
	clsRangeIter     = bcls("range_iterator")
	clsListIter      = bcls("list_iterator")
	clsTupleIter     = bcls("tuple_iterator")
	clsStrIter       = bcls("str_iterator")
	clsSetIter       = bcls("set_iterator")
	clsDictKeyIter   = bcls("dict_keyiterator")
	clsDictValueIter = bcls("dict_valueiterator")
	clsDictItemIter  = bcls("dict_itemiterator")
	clsDictKeys      = bcls("dict_keys")
	clsDictValues    = bcls("dict_values")
	clsDictItems     = bcls("dict_items")
	clsMap           = bcls("map")
	clsFilter        = bcls("filter")
	clsZip           = bcls("zip")
	clsEnumerate     = bcls("enumerate")
	clsReversed      = bcls("reversed")
	clsAlias         = newBuiltinClass("GenericAlias", "types", clsObject)
	clsUnion         = newBuiltinClass("Union", "typing", clsObject)
	clsTypeVar       = newBuiltinClass("TypeVar", "typing", clsObject)
	clsDeque         = newBuiltinClass("deque", "collections", clsObject)
	clsDefaultDict   = newBuiltinClass("defaultdict", "collections", clsDict)
	clsCounter       = newBuiltinClass("Counter", "collections", clsDict)
	clsOrderedDict   = newBuiltinClass("OrderedDict", "collections", clsDict)
	clsEnum          = newBuiltinClass("Enum", "enum", clsObject)
	clsIntEnum       = newBuiltinClass("IntEnum", "enum", clsEnum)
	clsStrEnum       = newBuiltinClass("StrEnum", "enum", clsEnum)
	clsAuto          = newBuiltinClass("auto", "enum", clsObject)
	clsNamedTuple    = newBuiltinClass("NamedTuple", "typing", clsTuple)
	clsABC           = newBuiltinClass("ABC", "abc", clsObject)
	clsGeneric       = newBuiltinClass("Generic", "typing", clsObject)
	clsProtocol      = newBuiltinClass("Protocol", "typing", clsObject)
	clsTypedDict     = newBuiltinClass("TypedDict", "typing", clsObject)
	clsNamespace     = newBuiltinClass("SimpleNamespace", "types", clsObject)
)

var genericClasses = map[*Class]bool{clsList: true, clsDict: true, clsSet: true, clsFrozenSet: true, clsTuple: true, clsType: true,
	clsDeque: true, clsDefaultDict: true, clsCounter: true, clsOrderedDict: true, clsGeneric: true, clsProtocol: true}

func typeName(v Value) string {
	if v.ref == nil {
		return "NULL"
	}
	return v.ref.class().name
}

// operandName is the type name in errors about operators. CPython shows the
// module of types that are written in C and not built in.
func operandName(v Value) string {
	if v.ref != nil {
		switch c := v.ref.class(); c.module {
		case "decimal", "datetime", "collections":
			if !c.user {
				return c.module + "." + c.name
			}
		}
	}
	return typeName(v)
}

// def registers methods on a builtin class.
func def(c *Class, ms map[string]NativeFn) {
	names := make([]string, 0, len(ms))
	for n := range ms {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		setAttr(c, n, obj(&Native{hdr: hdr{static}, name: n, fn: ms[n], kind: nkMethod, self: c}))
	}
}

func defClass(c *Class, name string, fn NativeFn) {
	setAttr(c, name, obj(&ClassMethod{hdr: hdr{static}, fn: obj(&Native{hdr: hdr{static}, name: name, fn: fn, kind: nkMethod})}))
}

var (
	objectInit = &Native{hdr: hdr{static}, name: "__init__", kind: nkMethod, fn: func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) > 1 || len(kw.names) > 0 {
			return None, vm.raise(excTypeError, "%s() takes no arguments", typeName(a[0]))
		}
		return None, nil
	}}
	objectNew = &StaticMethod{hdr: hdr{static}, fn: obj(&Native{hdr: hdr{static}, name: "__new__", fn: func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) == 0 {
			return None, vm.raise(excTypeError, "object.__new__(): not enough arguments")
		}
		c, ok := a[0].ref.(*Class)
		if !ok {
			return None, vm.raise(excTypeError, "object.__new__(X): X is not a type object (%s)", typeName(a[0]))
		}
		if !c.user && c != clsObject {
			return None, vm.raise(excTypeError, "object.__new__(%s) is not safe, use %s.__new__()", c.name, c.name)
		}
		v := vm.newInstance(c)
		if c.native != nil { // tuple.__new__(cls, items) and the like
			d, _, err := vm.nativeData(c, a[1:], kw)
			if err != nil {
				return None, err
			}
			v.ref.(*Instance).data = d
		}
		if c.exc {
			v.ref.(*Instance).exc = &excData{args: vm.tuple(append([]Value(nil), a[1:]...))}
		}
		return v, nil
	}})}
	objectEq = &Native{hdr: hdr{static}, name: "__eq__", kind: nkMethod, fn: func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) == 2 && a[0] == a[1] {
			return True, nil
		}
		return NotImpl, nil
	}}
	objectNe = &Native{hdr: hdr{static}, name: "__ne__", kind: nkMethod, fn: func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) == 2 && a[0] == a[1] {
			return False, nil
		}
		return NotImpl, nil
	}}
	objectHash = &Native{hdr: hdr{static}, name: "__hash__", kind: nkMethod, fn: func(vm *VM, a []Value, kw KW) (Value, error) {
		return Int(int64(vm.idHash(a[0]) >> 3)), nil
	}}
	objectRepr = &Native{hdr: hdr{static}, name: "__repr__", kind: nkMethod}
	objectStr  = &Native{hdr: hdr{static}, name: "__str__", kind: nkMethod}
	objectSet  = &Native{hdr: hdr{static}, name: "__setattr__", kind: nkMethod}
	objectDel  = &Native{hdr: hdr{static}, name: "__delattr__", kind: nkMethod}
	objectGet  = &Native{hdr: hdr{static}, name: "__getattribute__", kind: nkMethod}
	objectFmt  = &Native{hdr: hdr{static}, name: "__format__", kind: nkMethod}
)

func init() {
	objectRepr.fn = func(vm *VM, a []Value, kw KW) (Value, error) {
		if o, ok := a[0].ref.(*Instance); ok {
			s, err := vm.defaultRepr(o)
			return vm.str(s), err
		}
		s, err := vm.repr(a[0])
		return vm.str(s), err
	}
	objectStr.fn = func(vm *VM, a []Value, kw KW) (Value, error) {
		if o, ok := a[0].ref.(*Instance); ok {
			if o.exc != nil {
				s, err := vm.excString(o)
				return vm.str(s), err
			}
			s, err := vm.repr(a[0])
			return vm.str(s), err
		}
		return vm.strValue(a[0])
	}
	objectSet.fn = func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) != 3 {
			return None, vm.raise(excTypeError, "expected 2 arguments, got %d", len(a)-1)
		}
		n, ok := a[1].ref.(*Str)
		if !ok {
			return None, vm.raise(excTypeError, "attribute name must be string, not '%s'", typeName(a[1]))
		}
		return None, vm.setAttrPlain(a[0], n.s, a[2])
	}
	objectDel.fn = func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) != 2 {
			return None, vm.raise(excTypeError, "expected 1 argument, got %d", len(a)-1)
		}
		n, _ := a[1].ref.(*Str)
		if n == nil {
			return None, vm.raise(excTypeError, "attribute name must be string")
		}
		return None, vm.delAttrPlain(a[0], n.s)
	}
	objectGet.fn = func(vm *VM, a []Value, kw KW) (Value, error) {
		n, _ := a[len(a)-1].ref.(*Str)
		if n == nil || len(a) != 2 {
			return None, vm.raise(excTypeError, "attribute name must be string")
		}
		return vm.getAttrPlain(a[0], n.s, false)
	}
	objectFmt.fn = func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) == 2 {
			if s, ok := a[1].ref.(*Str); ok && s.s != "" {
				return None, vm.raise(excTypeError, "unsupported format string passed to %s.__format__", typeName(a[0]))
			}
		}
		return vm.strValue(a[0])
	}
	for _, n := range []*Native{objectInit, objectEq, objectNe, objectHash, objectRepr, objectStr, objectSet, objectDel, objectGet, objectFmt} {
		setAttr(clsObject, n.name, obj(n))
	}
	setAttr(clsObject, "__new__", obj(objectNew))
	defClass(clsObject, "__init_subclass__", func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(kw.names) > 0 {
			return None, vm.raise(excTypeError, "%s.__init_subclass__() takes no keyword arguments", vm.funcName(a[0]))
		}
		return None, nil
	})
	clsObject.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		if len(a) > 0 || len(kw.names) > 0 {
			return None, vm.raise(excTypeError, "object() takes no arguments")
		}
		return vm.newInstance(clsObject), nil
	}
	setAttr(excBase, "__init__", obj(excInit))
	setAttr(excBase, "__str__", obj(objectStr))
	def(excBase, map[string]NativeFn{
		"with_traceback": func(vm *VM, a []Value, kw KW) (Value, error) { return a[0], nil },
		"add_note": func(vm *VM, a []Value, kw KW) (Value, error) {
			o := a[0].ref.(*Instance)
			l, ok := o.getSlot("__notes__")
			if !ok {
				l = vm.list(nil)
				vm.setSlot(o, "__notes__", l)
			}
			return None, vm.push(l.ref.(*List), a[1])
		},
	})
}

func isData(v Value) bool {
	switch o := v.ref.(type) {
	case *Property:
		return true
	case *Instance:
		_, ok := o.cls.find("__set__")
		return ok
	}
	return false
}

func (vm *VM) attrError(v Value, n string) error {
	if c, ok := v.ref.(*Class); ok {
		return vm.raise(excAttributeError, "type object '%s' has no attribute '%s'", c.name, n)
	}
	if m, ok := v.ref.(*Module); ok {
		return vm.raise(excAttributeError, "module '%s' has no attribute '%s'", m.name, n)
	}
	return vm.raise(excAttributeError, "'%s' object has no attribute '%s'", typeName(v), n)
}

// bind turns a class attribute into the value seen through an instance.
func (vm *VM) bind(a, self Value, cls *Class) (Value, error) {
	switch f := a.ref.(type) {
	case *Func, *cached:
		vm.charge(64)
		return obj(&Bound{fn: a, self: self}), nil
	case *Native:
		if f.kind == nkMethod {
			vm.charge(64)
			return obj(&Bound{fn: a, self: self}), nil
		}
	case *ClassMethod:
		vm.charge(64)
		return obj(&Bound{fn: f.fn, self: obj(cls)}), nil
	case *StaticMethod:
		return f.fn, nil
	case *Property:
		if f.get.ref == nil || f.get.isNone() {
			return None, vm.raise(excAttributeError, "property of '%s' object has no getter", cls.name)
		}
		v, err := vm.callArgs(f.get, self)
		if err == nil && f.cached != "" {
			if o, ok := self.ref.(*Instance); ok {
				vm.setSlot(o, f.cached, v)
			}
		}
		return v, err
	case *Instance:
		if g, ok := vm.lookup(f.cls, "__get__"); ok {
			return vm.callArgs(g, a, self, obj(cls))
		}
	}
	return a, nil
}

func (vm *VM) getAttr(v Value, n string) (Value, error) {
	if o, ok := v.ref.(*Instance); ok && o.cls.user {
		if f, ok := vm.lookup(o.cls, "__getattribute__"); ok && f.ref != Object(objectGet) {
			return vm.callArgs(f, v, vm.str(n))
		}
	}
	return vm.getAttrPlain(v, n, true)
}

func (vm *VM) getAttrPlain(v Value, n string, hook bool) (Value, error) {
	switch o := v.ref.(type) {
	case *Instance:
		a, ok := vm.lookup(o.cls, n)
		if ok && isData(a) {
			if p, is := a.ref.(*Property); is && p.cached != "" {
				if x, ok := o.getSlot(n); ok {
					return x, nil
				}
			}
			return vm.bind(a, v, o.cls)
		}
		if x, ok := o.getSlot(n); ok {
			return x, nil
		}
		if ok {
			return vm.bind(a, v, o.cls)
		}
		if x, ok := vm.instanceExtra(o, n); ok {
			return x, nil
		}
		if hook {
			if f, ok := vm.lookup(o.cls, "__getattr__"); ok {
				return vm.callArgs(f, v, vm.str(n))
			}
		}
		if o.data.ref != nil {
			if h, ok := o.data.ref.(attrHolder); ok {
				if x, ok, err := h.attr(vm, n); ok || err != nil {
					return x, err
				}
			}
		}
		if o.cls.mixin != nil {
			if a, ok := o.cls.mixin.find(n); ok {
				return vm.bind(a, unwrapEnum(v), o.cls.mixin)
			}
		}
		e := vm.attrError(v, n).(*PyError)
		vm.setSlot(e.exc, "name", vm.str(n))
		vm.setSlot(e.exc, "obj", v)
		return None, e
	case *Class:
		return vm.classAttr(o, n)
	case *Module:
		if x, ok := o.get(n); ok {
			return x, nil
		}
		switch n {
		case "__name__":
			return vm.str(o.name), nil
		case "__doc__":
			return o.doc, nil
		case "__dict__":
			return vm.moduleDict(o), nil
		}
		return None, vm.attrError(v, n)
	case *Super:
		return vm.superAttr(o, n)
	case *Func:
		if x, ok := o.attrs[n]; ok {
			return x, nil
		}
		switch n {
		case "__name__":
			return vm.str(o.code.Name), nil
		case "__qualname__":
			return vm.str(o.code.Qual), nil
		case "__doc__":
			if o.code.HasDoc {
				return vm.str(o.code.Doc), nil
			}
			return None, nil
		case "__module__":
			return vm.str(o.mod.name), nil
		case "__defaults__":
			if len(o.defs) == 0 {
				return None, nil
			}
			return vm.tuple(append([]Value(nil), o.defs...)), nil
		case "__kwdefaults__":
			d := vm.dict()
			for i, v := range o.kwdefs {
				if v.ref != nil {
					d.set(vm, vm.str(o.code.LocalNames[o.code.NPos+i]), v)
				}
			}
			if d.live == 0 {
				return None, nil
			}
			return obj(d), nil
		case "__dict__":
			d := vm.dict()
			for _, k := range sortedNames(o.attrs) {
				d.set(vm, vm.str(k), o.attrs[k])
			}
			return obj(d), nil
		}
	case *Native:
		switch n {
		case "__name__", "__qualname__":
			return vm.str(o.name), nil
		case "__doc__":
			return None, nil
		}
	case *Bound:
		switch n {
		case "__self__":
			return o.self, nil
		case "__func__":
			return o.fn, nil
		}
		return vm.getAttr(o.fn, n)
	case *Slice:
		switch n {
		case "start":
			return o.lo, nil
		case "stop":
			return o.hi, nil
		case "step":
			return o.step, nil
		}
	case *Range:
		switch n {
		case "start":
			return Int(o.start), nil
		case "stop":
			return Int(o.stop), nil
		case "step":
			return Int(o.step), nil
		}
	case *Property:
		switch n {
		case "fget":
			return orNone(o.get), nil
		case "fset":
			return orNone(o.set), nil
		case "fdel":
			return orNone(o.del), nil
		case "__doc__":
			return orNone(o.doc), nil
		}
	case *StaticMethod:
		if n == "__func__" || n == "__wrapped__" {
			return o.fn, nil
		}
	case *ClassMethod:
		if n == "__func__" || n == "__wrapped__" {
			return o.fn, nil
		}
	case attrHolder:
		if x, ok, err := o.attr(vm, n); ok || err != nil {
			return x, err
		}
	}
	c := v.ref.class()
	if a, ok := c.find(n); ok {
		return vm.bind(a, v, c)
	}
	switch n {
	case "__class__":
		return obj(c), nil
	case "__doc__":
		return None, nil
	}
	return None, vm.attrError(v, n)
}

// attrHolder is implemented by native objects with data attributes.
type attrHolder interface {
	attr(vm *VM, n string) (Value, bool, error)
}

// attrSetter is implemented by native objects with writable attributes.
type attrSetter interface {
	setAttr(vm *VM, n string, v Value) error
}

func orNone(v Value) Value {
	if v.ref == nil {
		return None
	}
	return v
}

func (vm *VM) moduleDict(m *Module) Value {
	d := vm.dict()
	for _, n := range moduleNames(m) {
		v, _ := m.get(n)
		d.set(vm, vm.str(n), v)
	}
	return obj(d)
}

func moduleNames(m *Module) []string {
	var out []string
	if m.index != nil {
		names := make([]string, len(m.slots))
		for n, i := range m.index {
			names[i] = n
		}
		for i, n := range names {
			if m.slots[i].ref != nil && !m.builtin[i] {
				out = append(out, n)
			}
		}
	}
	return append(out, m.names...)
}

func (vm *VM) instanceDict(o *Instance) Value {
	d := vm.dict()
	for i, n := range o.shape.names {
		d.set(vm, vm.str(n), o.slots[i])
	}
	return obj(d)
}

func (vm *VM) instanceExtra(o *Instance, n string) (Value, bool) {
	switch n {
	case "__class__":
		return obj(o.cls), true
	case "__dict__":
		return vm.instanceDict(o), true
	case "__doc__":
		return o.cls.doc, true
	case "__module__":
		return vm.str(o.cls.module), true
	}
	if e := o.exc; e != nil {
		switch n {
		case "args":
			return e.args, true
		case "__cause__":
			return orNone(e.cause), true
		case "__context__":
			return orNone(e.context), true
		case "__suppress_context__":
			return Bool(e.cause.ref != nil), true
		case "__traceback__":
			return None, true
		case "value":
			if o.cls.isSub(excStopIteration) {
				if a := e.args.ref.(*Tuple).items; len(a) > 0 {
					return a[0], true
				}
				return None, true
			}
		case "code":
			if o.cls.isSub(excSystemExit) {
				if a := e.args.ref.(*Tuple).items; len(a) > 0 {
					return a[0], true
				}
				return None, true
			}
		case "errno", "strerror":
			if o.cls.isSub(excOSError) {
				if a := e.args.ref.(*Tuple).items; len(a) >= 2 {
					return a[b2i(n == "strerror")], true
				}
				return None, true
			}
		case "name", "msg", "path":
			if o.cls.isSub(excImportError) {
				if a := e.args.ref.(*Tuple).items; n == "msg" && len(a) > 0 {
					return a[0], true
				}
				return None, true
			}
		}
	}
	if o.cls.enum != nil {
		switch n {
		case "value":
			return o.getSlot("_value_")
		case "name":
			return o.getSlot("_name_")
		}
	}
	return Value{}, false
}

func (vm *VM) classAttr(c *Class, n string) (Value, error) {
	switch n {
	case "__name__":
		return vm.str(c.name), nil
	case "__qualname__":
		return vm.str(c.qual), nil
	case "__module__":
		return vm.str(c.module), nil
	case "__doc__":
		return c.doc, nil
	case "__mro__":
		t := make([]Value, len(c.mro))
		for i, m := range c.mro {
			t[i] = obj(m)
		}
		return vm.tuple(t), nil
	case "__bases__":
		t := make([]Value, len(c.bases))
		for i, m := range c.bases {
			t[i] = obj(m)
		}
		return vm.tuple(t), nil
	case "__class__":
		return obj(clsType), nil
	case "__dict__":
		d := vm.dict()
		for _, k := range c.order {
			d.set(vm, vm.str(k), c.attrs[k])
		}
		return obj(d), nil
	case "__annotations__":
		d := vm.dict()
		for _, a := range c.annots {
			d.set(vm, vm.str(a[0]), vm.str(a[1]))
		}
		return obj(d), nil
	case "__members__":
		if c.enum != nil {
			d := vm.dict()
			for _, k := range c.enum.names {
				d.set(vm, vm.str(k), c.enum.byName[k])
			}
			return obj(d), nil
		}
	case "_fields":
		if c.named != nil {
			return vm.strTuple(c.named), nil
		}
	case "__dataclass_fields__":
		if c.data != nil {
			d := vm.dict()
			for _, f := range c.data.fields {
				d.set(vm, vm.str(f.name), vm.fieldValue(f))
			}
			return obj(d), nil
		}
	case "mro":
		return vm.native("mro", nil, func(vm *VM, a []Value, kw KW) (Value, error) {
			t, err := vm.classAttr(c, "__mro__")
			if err != nil {
				return None, err
			}
			return vm.list(append([]Value(nil), t.ref.(*Tuple).items...)), nil
		}), nil
	}
	a, ok := vm.lookup(c, n)
	if !ok {
		return None, vm.attrError(obj(c), n)
	}
	switch f := a.ref.(type) {
	case *ClassMethod:
		vm.charge(64)
		return obj(&Bound{fn: f.fn, self: obj(c)}), nil
	case *StaticMethod:
		return f.fn, nil
	case *Instance:
		if g, ok := vm.lookup(f.cls, "__get__"); ok {
			return vm.callArgs(g, a, None, obj(c))
		}
	}
	return a, nil
}

func (vm *VM) strTuple(s []string) Value {
	t := make([]Value, len(s))
	for i, x := range s {
		t[i] = vm.str(x)
	}
	return vm.tuple(t)
}

// native creates a function value owned by the script.
func (vm *VM) native(name string, refs []Value, fn NativeFn) Value {
	vm.charge(int64(120 + 24*len(refs)))
	return obj(&Native{name: name, fn: fn, refs: refs})
}

func (vm *VM) loadMethod(v Value, n string) (fn, self Value, err error) {
	var c *Class
	switch o := v.ref.(type) {
	case *Instance:
		c = o.cls
		if a, ok := vm.lookup(c, n); ok {
			switch f := a.ref.(type) {
			case *Func:
				if o.shape.find(n) < 0 {
					if g, ok := vm.lookup(c, "__getattribute__"); !ok || g.ref == Object(objectGet) {
						return a, v, nil
					}
				}
			case *Native:
				if f.kind == nkMethod && o.shape.find(n) < 0 {
					return a, v, nil
				}
			}
		}
		fn, err = vm.getAttr(v, n)
		return fn, Value{}, err
	case *Class, *Module, *Super, *Bound, attrHolder:
		fn, err = vm.getAttr(v, n)
		return fn, Value{}, err
	}
	c = v.ref.class()
	if a, ok := c.find(n); ok {
		if f, ok := a.ref.(*Native); ok && f.kind == nkMethod {
			return a, v, nil
		}
	}
	fn, err = vm.getAttr(v, n)
	return fn, Value{}, err
}

func (vm *VM) setAttr(v Value, n string, x Value) error {
	if o, ok := v.ref.(*Instance); ok && o.cls.user {
		if f, ok := vm.lookup(o.cls, "__setattr__"); ok && f.ref != Object(objectSet) {
			_, err := vm.callArgs(f, v, vm.str(n), x)
			return err
		}
	}
	return vm.setAttrPlain(v, n, x)
}

func (vm *VM) setAttrPlain(v Value, n string, x Value) error {
	switch o := v.ref.(type) {
	case *Instance:
		if o.cls == clsObject {
			return vm.attrError(v, n)
		}
		if o.cls.data != nil && o.cls.data.frozen {
			return vm.raiseArgs(excFrozen, vm.str("cannot assign to field '"+n+"'"))
		}
		if o.cls.enum != nil && (n == "value" || n == "name" || n == "_value_" || n == "_name_") {
			return vm.raise(excAttributeError, "<enum '%s'> cannot set attribute '%s'", o.cls.name, n)
		}
		if a, ok := vm.lookup(o.cls, n); ok {
			switch p := a.ref.(type) {
			case *Property:
				if p.cached == "" {
					if p.set.ref == nil || p.set.isNone() {
						return vm.raise(excAttributeError, "property '%s' of '%s' object has no setter", n, o.cls.name)
					}
					_, err := vm.callArgs(p.set, v, x)
					return err
				}
			case *Instance:
				if s, ok := vm.lookup(p.cls, "__set__"); ok {
					_, err := vm.callArgs(s, a, v, x)
					return err
				}
			}
		}
		if e := o.exc; e != nil {
			switch n {
			case "args":
				t, err := vm.items(x)
				if err != nil {
					return err
				}
				e.args = vm.tuple(append([]Value(nil), t...))
				return nil
			case "__cause__":
				e.cause = x
				return nil
			case "__context__":
				e.context = x
				return nil
			case "__traceback__", "__suppress_context__":
				return nil
			}
		}
		if n == "__class__" || n == "__dict__" {
			return vm.raise(excAttributeError, "attribute '%s' is read-only", n)
		}
		vm.setSlot(o, n, x)
		return nil
	case attrSetter:
		return o.setAttr(vm, n, x)
	case *Class:
		if !o.user {
			return vm.raise(excTypeError, "cannot set '%s' attribute of immutable type '%s'", n, o.name)
		}
		if o.enum != nil {
			if _, ok := o.enum.byName[n]; ok {
				return vm.raise(excAttributeError, "cannot reassign member '%s'", n)
			}
		}
		switch n {
		case "__name__", "__qualname__", "__doc__", "__module__":
			s, ok := x.ref.(*Str)
			if n == "__doc__" {
				o.doc = x
				return nil
			}
			if !ok {
				return vm.raise(excTypeError, "can only assign string to %s.%s, not '%s'", o.name, n, typeName(x))
			}
			switch n {
			case "__name__":
				o.name = s.s
			case "__qualname__":
				o.qual = s.s
			default:
				o.module = s.s
			}
			return nil
		}
		vm.charge(80)
		setAttr(o, n, x)
		vm.classVer++
		return nil
	case *Module:
		if i, ok := o.index[n]; ok {
			o.slots[i] = x
			o.builtin[i] = false
			return nil
		}
		vm.setExtra(o, n, x)
		return nil
	case *Func:
		if o.attrs == nil {
			o.attrs = map[string]Value{}
		}
		vm.charge(80)
		o.attrs[n] = x
		return nil
	}
	c := v.ref.class()
	if p, ok := c.find(n); ok {
		if p, ok := p.ref.(*Property); ok && p.set.ref != nil {
			_, err := vm.callArgs(p.set, v, x)
			return err
		}
		return vm.raise(excAttributeError, "'%s' object attribute '%s' is read-only", c.name, n)
	}
	return vm.raise(excAttributeError, "'%s' object has no attribute '%s' and no __dict__ for setting new attributes", c.name, n)
}

func delAttr(c *Class, n string) {
	delete(c.attrs, n)
	for i, x := range c.order {
		if x == n {
			c.order = append(c.order[:i:i], c.order[i+1:]...)
			break
		}
	}
}

func (vm *VM) delAttrOf(v Value, n string) error {
	if o, ok := v.ref.(*Instance); ok && o.cls.user {
		if f, ok := vm.lookup(o.cls, "__delattr__"); ok && f.ref != Object(objectDel) {
			_, err := vm.callArgs(f, v, vm.str(n))
			return err
		}
	}
	return vm.delAttrPlain(v, n)
}

func (vm *VM) delAttrPlain(v Value, n string) error {
	switch o := v.ref.(type) {
	case *Instance:
		if o.cls.data != nil && o.cls.data.frozen {
			return vm.raiseArgs(excFrozen, vm.str("cannot delete field '"+n+"'"))
		}
		if a, ok := vm.lookup(o.cls, n); ok {
			if p, ok := a.ref.(*Property); ok && p.cached == "" {
				if p.del.ref == nil || p.del.isNone() {
					return vm.raise(excAttributeError, "property '%s' of '%s' object has no deleter", n, o.cls.name)
				}
				_, err := vm.callArgs(p.del, v)
				return err
			}
			if p, ok := a.ref.(*Instance); ok {
				if f, ok := vm.lookup(p.cls, "__delete__"); ok {
					_, err := vm.callArgs(f, a, v)
					return err
				}
			}
		}
		if vm.delSlot(o, n) {
			return nil
		}
	case *Class:
		if !o.user {
			return vm.raise(excTypeError, "cannot delete '%s' attribute of immutable type '%s'", n, o.name)
		}
		if _, ok := o.attrs[n]; ok {
			delAttr(o, n)
			vm.classVer++
			return nil
		}
	case *Module:
		if i, ok := o.index[n]; ok && o.slots[i].ref != nil && !o.builtin[i] {
			o.slots[i] = Value{}
			return nil
		}
		if _, ok := o.extra[n]; ok {
			delete(o.extra, n)
			for i, x := range o.names {
				if x == n {
					o.names = append(o.names[:i:i], o.names[i+1:]...)
					break
				}
			}
			return nil
		}
	case *Func:
		if _, ok := o.attrs[n]; ok {
			delete(o.attrs, n)
			return nil
		}
	}
	return vm.attrError(v, n)
}

func (vm *VM) importFrom(m *Module, n string) (Value, error) {
	if v, ok := m.get(n); ok {
		return v, nil
	}
	if vm.prog.mods[m.name+"."+n] != nil {
		return vm.doImport(m.name+"."+n, true)
	}
	return None, vm.raise(excImportError, "cannot import name '%s' from '%s'", n, m.name)
}

func (vm *VM) importStar(dst, src *Module) {
	names := moduleNames(src)
	if a, ok := src.get("__all__"); ok {
		if items, err := vm.items(a); err == nil {
			names = names[:0]
			for _, x := range items {
				if s, ok := x.ref.(*Str); ok {
					names = append(names, s.s)
				}
			}
		}
	} else {
		pub := names[:0]
		for _, n := range names {
			if !strings.HasPrefix(n, "_") {
				pub = append(pub, n)
			}
		}
		names = pub
	}
	for _, n := range names {
		if v, ok := src.get(n); ok {
			if i, ok := dst.index[n]; ok {
				dst.slots[i], dst.builtin[i] = v, false
			} else {
				vm.setExtra(dst, n, v)
			}
		}
	}
}

// ---- class creation ----

func sortedNames(m map[string]Value) []string {
	out := make([]string, 0, len(m))
	for n := range m {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// makeType implements type(name, bases, dict).
func (vm *VM) makeType(a []Value, kw KW) (Value, error) {
	n, ok1 := a[0].ref.(*Str)
	b, ok2 := a[1].ref.(*Tuple)
	d, ok3 := a[2].ref.(*Dict)
	if !ok1 || !ok2 || !ok3 {
		return None, vm.raise(excTypeError, "type() arguments must be str, tuple and dict")
	}
	desc := &Tuple{items: []Value{a[0], Int(int64(len(b.items)))}}
	for _, k := range kw.names {
		desc.items = append(desc.items, vm.str(k))
	}
	code := &fcode{Code: &compile.Code{Name: n.s, Qual: n.s, ClassCell: -1}}
	c, err := vm.newClass(desc, b.items, kw.vals, vm.frames[vm.depth-1].mod.name, code)
	if err != nil {
		return None, err
	}
	for _, e := range d.ents {
		if e.k.ref == nil {
			continue
		}
		k, ok := e.k.ref.(*Str)
		if !ok {
			return None, vm.raise(excTypeError, "type() argument 3 must have string keys")
		}
		vm.charge(80)
		setAttr(c, k.s, e.v)
	}
	return vm.finishClass(&frame{ns: c, code: code})
}

func (vm *VM) newClass(desc *Tuple, bases, kwv []Value, module string, body *fcode) (*Class, error) {
	c := &Class{name: desc.items[0].ref.(*Str).s, module: module, qual: body.Qual, attrs: map[string]Value{}, user: true, doc: None}
	vm.charge(classSize)
	if body.HasDoc {
		c.doc = vm.str(body.Doc)
	}
	seen := map[*Class]bool{}
	for _, b := range bases {
		if a, ok := b.ref.(*Alias); ok {
			b = a.origin
		}
		if b.ref == Object(typingNamedTuple) {
			b = obj(clsNamedTuple)
		}
		bc, ok := b.ref.(*Class)
		if !ok {
			return nil, vm.raise(excTypeError, "bases must be types, not '%s'", typeName(b))
		}
		if seen[bc] {
			return nil, vm.raise(excTypeError, "duplicate base class %s", bc.name)
		}
		seen[bc] = true
		c.bases = append(c.bases, bc)
	}
	for _, b := range c.bases {
		if b.enum != nil {
			if len(b.enum.members) > 0 {
				return nil, vm.raise(excTypeError, "<enum '%s'> cannot extend <enum '%s'>", c.name, b.name)
			}
			c.enum = &enumInfo{byName: map[string]Value{}}
			if b.mixin != nil {
				c.mixin = b.mixin
			}
		}
		if b.exc {
			c.exc = true
		}
		if b.data != nil {
			c.data = b.data
		}
	}
	keep := c.bases[:0:0]
	for _, b := range c.bases {
		switch b {
		case clsStr, clsInt, clsFloat:
			if c.enum == nil {
				break
			}
			if b != clsFloat {
				c.mixin = b
			}
			continue
		case clsNamedTuple, clsTypedDict:
			if len(c.bases) == 1 {
				keep = append(keep, b)
				continue
			}
		}
		native := b.native
		if b.named != nil {
			native = b
		}
		if !b.user && !b.exc && b.enum == nil {
			switch b {
			case clsObject, clsABC, clsGeneric, clsProtocol:
			case clsDict, clsList, clsSet, clsFrozenSet, clsTuple, clsStr, clsInt, clsFloat, clsBytes, clsDeque, clsDefaultDict, clsCounter, clsOrderedDict, clsDecimal:
				native = b
			default:
				return nil, vm.raise(excTypeError, "subclassing '%s' is not supported", b.name)
			}
		}
		if native != nil {
			if c.native != nil && c.native != native || c.exc || c.enum != nil {
				return nil, vm.raise(excTypeError, "multiple bases have instance lay-out conflict")
			}
			c.native = native
		}
		keep = append(keep, b)
	}
	c.bases = keep
	if len(c.bases) == 0 {
		c.bases = []*Class{clsObject}
	}
	mro, ok, err := vm.linearize(c)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, vm.raise(excTypeError, "Cannot create a consistent method resolution order (MRO) for bases %s", baseNames(c.bases))
	}
	c.mro = mro
	if n := len(desc.items) - 2; n > 0 {
		for i := range n {
			c.kw.names = append(c.kw.names, desc.items[2+i].ref.(*Str).s)
			c.kw.vals = append(c.kw.vals, kwv[i])
		}
	}
	return c, nil
}

func baseNames(b []*Class) string {
	s := make([]string, len(b))
	for i, x := range b {
		s[i] = x.name
	}
	return strings.Join(s, ", ")
}

// linearize computes the C3 method resolution order.
func (vm *VM) linearize(c *Class) ([]*Class, bool, error) {
	var seqs [][]*Class
	for _, b := range c.bases {
		seqs = append(seqs, b.mro)
	}
	seqs = append(seqs, c.bases)
	out := []*Class{c}
	for {
		var next *Class
		empty := true
	pick:
		for _, s := range seqs {
			if len(s) == 0 {
				continue
			}
			empty = false
			for _, t := range seqs {
				if err := vm.workCheck(1 + len(t)/4); err != nil {
					return nil, false, err
				}
				for i := 1; i < len(t); i++ {
					if t[i] == s[0] {
						continue pick
					}
				}
			}
			next = s[0]
			break
		}
		if empty {
			return out, true, nil
		}
		if next == nil {
			return nil, false, nil
		}
		out = append(out, next)
		for i, s := range seqs {
			if len(s) > 0 && s[0] == next {
				seqs[i] = s[1:]
			}
		}
	}
}

func (vm *VM) finishClass(f *frame) (Value, error) {
	c := f.ns
	if cc := f.code.ClassCell; cc >= 0 {
		vm.stack[f.base+int(cc)].ref.(*Cell).v = obj(c)
	}
	if _, ok := c.attrs["__eq__"]; ok {
		if _, ok := c.attrs["__hash__"]; !ok {
			setAttr(c, "__hash__", None)
		}
	}
	for _, n := range []string{"__init_subclass__", "__class_getitem__"} {
		if fn, ok := c.attrs[n].ref.(*Func); ok {
			c.attrs[n] = obj(&ClassMethod{fn: obj(fn)})
		}
	}
	if fn, ok := c.attrs["__new__"].ref.(*Func); ok {
		c.attrs["__new__"] = obj(&StaticMethod{fn: obj(fn)})
	}
	if d, ok := c.attrs["__doc__"]; ok {
		c.doc = d
	}
	if c.enum != nil {
		if err := vm.finishEnum(c); err != nil {
			return None, err
		}
	}
	if len(c.bases) == 1 && c.bases[0] == clsNamedTuple {
		if err := vm.finishNamed(c); err != nil {
			return None, err
		}
	}
	if len(c.bases) == 1 && c.bases[0] == clsTypedDict {
		c.new = clsDict.new
	}
	// Abstract methods not overridden by a class earlier in the MRO.
	for i := len(c.mro) - 1; i >= 0; i-- {
		for _, n := range c.mro[i].order {
			v, _ := c.find(n)
			if isAbstract(v) && !hasStr(c.abstr, n) {
				c.abstr = append(c.abstr, n)
			}
		}
	}
	sort.Strings(c.abstr)
	for _, n := range append([]string(nil), c.order...) {
		if o, ok := c.attrs[n].ref.(*Instance); ok {
			if s, ok := vm.lookup(o.cls, "__set_name__"); ok {
				if _, err := vm.callArgs(s, obj(o), obj(c), vm.str(n)); err != nil {
					return None, err
				}
			}
		}
	}
	vm.classVer++
	kw := c.kw
	c.kw = KW{}
	if len(c.mro) > 1 {
		for _, m := range c.mro[1:] {
			if h, ok := m.attrs["__init_subclass__"]; ok {
				if cm, ok := h.ref.(*ClassMethod); ok && (m != clsObject || len(kw.names) > 0) {
					if _, err := vm.call(cm.fn, []Value{obj(c)}, kw); err != nil {
						return None, err
					}
				}
				break
			}
		}
	}
	return obj(c), nil
}

func hasStr(s []string, x string) bool {
	for _, y := range s {
		if x == y {
			return true
		}
	}
	return false
}

func isAbstract(v Value) bool { return abstractDepth(v, 0) }

func abstractDepth(v Value, d int) bool {
	if d > 10 {
		return false
	}
	switch f := v.ref.(type) {
	case *Func:
		return f.attrs["__isabstractmethod__"].n == 1
	case *Property:
		return abstractDepth(f.get, d+1)
	case *ClassMethod:
		return abstractDepth(f.fn, d+1)
	case *StaticMethod:
		return abstractDepth(f.fn, d+1)
	}
	return false
}

func (vm *VM) makeSuper(cls, self Value) (Value, error) {
	c, ok := cls.ref.(*Class)
	if !ok {
		return None, vm.raise(excRuntimeError, "super(): __class__ cell not found")
	}
	var of *Class
	if o, ok := self.ref.(*Class); ok && o.isSub(c) {
		of = o
	} else if self.ref != nil && self.ref.class().isSub(c) {
		of = self.ref.class()
	} else {
		return None, vm.raise(excTypeError, "super(type, obj): obj is not an instance or subtype of type")
	}
	return obj(&Super{cls: c, self: self, of: of}), nil
}

func (vm *VM) superAttr(s *Super, n string) (Value, error) {
	after := false
	for _, m := range s.of.mro {
		if m == s.cls {
			after = true
			continue
		}
		if !after {
			continue
		}
		if a, ok := m.attrs[n]; ok {
			if _, isCls := s.self.ref.(*Class); isCls {
				switch f := a.ref.(type) {
				case *ClassMethod:
					return obj(&Bound{fn: f.fn, self: s.self}), nil
				case *StaticMethod:
					return f.fn, nil
				}
				return a, nil
			}
			return vm.bind(a, s.self, s.of)
		}
	}
	return None, vm.raise(excAttributeError, "'super' object has no attribute '%s'", n)
}

// ---- with ----

func (vm *VM) withEnter(m Value) (Value, error) {
	c := m.ref.class()
	en, ok := vm.lookup(c, "__enter__")
	if _, ok2 := vm.lookup(c, "__exit__"); !ok || !ok2 {
		m := "__exit__"
		if !ok {
			m = "__enter__"
		}
		return None, vm.raise(excTypeError, "'%s' object does not support the context manager protocol (missed %s method)", c.name, m)
	}
	return vm.callArgs(en, m)
}

func (vm *VM) withExit(m Value, e *Instance) (Value, error) {
	ex, ok := vm.lookup(m.ref.class(), "__exit__")
	if !ok {
		return None, vm.attrError(m, "__exit__")
	}
	if e == nil {
		return vm.callArgs(ex, m, None, None, None)
	}
	return vm.callArgs(ex, m, obj(e.cls), obj(e), None)
}

// ---- match ----

func (vm *VM) matchClass(subj, cls Value, desc *Tuple) (Value, bool, error) {
	c, ok := cls.ref.(*Class)
	if !ok {
		return None, false, vm.raise(excTypeError, "called match pattern must be a class")
	}
	if !subj.ref.class().isSub(c) {
		return None, false, nil
	}
	npos := int(desc.items[0].n)
	out := make([]Value, 0, npos+len(desc.items)-1)
	if npos > 0 {
		switch c {
		case clsInt, clsStr, clsFloat, clsBool, clsBytes, clsBytearray, clsList, clsTuple, clsDict, clsSet, clsFrozenSet:
			if npos > 1 {
				return None, false, vm.raise(excTypeError, "%s() accepts 1 positional sub-pattern (%d given)", c.name, npos)
			}
			out = append(out, subj)
		default:
			var names []Value
			if c.named != nil {
				names = vm.strTuple(c.named).ref.(*Tuple).items
			} else if ma, ok := vm.lookup(c, "__match_args__"); ok {
				t, ok := ma.ref.(*Tuple)
				if !ok {
					return None, false, vm.raise(excTypeError, "%s.__match_args__ must be a tuple (got %s)", c.name, typeName(ma))
				}
				names = t.items
			}
			if npos > len(names) {
				return None, false, vm.raise(excTypeError, "%s() accepts %d positional sub-pattern%s (%d given)", c.name, len(names), plural(len(names)), npos)
			}
			for _, n := range names[:npos] {
				s, ok := n.ref.(*Str)
				if !ok {
					return None, false, vm.raise(excTypeError, "__match_args__ elements must be strings (got %s)", typeName(n))
				}
				v, err := vm.getAttr(subj, s.s)
				if vm.isExc(err, excAttributeError) {
					return None, false, nil
				}
				if err != nil {
					return None, false, err
				}
				out = append(out, v)
			}
		}
	}
	for _, n := range desc.items[1:] {
		v, err := vm.getAttr(subj, n.ref.(*Str).s)
		if vm.isExc(err, excAttributeError) {
			return None, false, nil
		}
		if err != nil {
			return None, false, err
		}
		out = append(out, v)
	}
	return vm.tuple(out), true, nil
}

// id returns a small, stable number for an object. Addresses never leak.
func (vm *VM) id(v Value) int64 {
	switch v.ref.(type) {
	case *intTag, *boolTag:
		return int64(v.n)*32 + 1<<32
	case *floatTag:
		return int64(v.n >> 1)
	case *noneTag:
		return 16
	case *ellTag:
		return 17
	case *notImplTag:
		return 18
	}
	if i, ok := vm.ids[v.ref]; ok {
		return i
	}
	if vm.ids == nil {
		vm.ids = map[Object]int64{}
	}
	vm.charge(64)
	i := int64(0x7f0000001000) + int64(len(vm.ids))*64
	vm.ids[v.ref] = i
	return i
}

// ---- generic aliases and unions ----

// Alias is a parameterized type such as list[int] or int | None.
type Alias struct {
	hdr
	origin Value
	args   []Value
	union  bool
}

func (a *Alias) class() *Class {
	if a.union {
		return clsUnion
	}
	return clsAlias
}
func (a *Alias) trace(t *tracer) { t.value(a.origin); t.values(a.args) }
func (a *Alias) attr(vm *VM, n string) (Value, bool, error) {
	switch n {
	case "__origin__":
		return a.origin, true, nil
	case "__args__":
		return vm.tuple(append([]Value(nil), a.args...)), true, nil
	}
	if c, ok := a.origin.ref.(*Class); ok {
		v, err := vm.classAttr(c, n)
		return v, true, err
	}
	return Value{}, false, nil
}
func (a *Alias) call(vm *VM, args []Value, kw KW) (Value, error) { return vm.call(a.origin, args, kw) }
func (a *Alias) getItem(vm *VM, k Value) (Value, error)          { return obj(a), nil }
func (a *Alias) compareTo(vm *VM, b Value) (int, bool) {
	o, ok := b.ref.(*Alias)
	if !ok || o.union != a.union {
		return 2, true
	}
	if a.union {
		if len(a.args) != len(o.args) {
			return 2, true
		}
		for _, x := range a.args {
			if ok, _ := vm.containsSeq(o.args, x); !ok {
				return 2, true
			}
		}
		return 0, true
	}
	if eq, _ := vm.eq(a.origin, o.origin); !eq {
		return 2, true
	}
	if eq, _ := vm.eqSeq(a.args, o.args); !eq {
		return 2, true
	}
	return 0, true
}
func (a *Alias) hashOf() uint64 { return uint64(len(a.args)) + 77 }

func (vm *VM) alias(origin, k Value) Value {
	args := []Value{k}
	if t, ok := k.ref.(*Tuple); ok {
		args = t.items
	}
	vm.charge(int64(96 + 24*len(args)))
	return obj(&Alias{origin: origin, args: append([]Value(nil), args...)})
}

func isTypeLike(v Value) bool {
	switch v.ref.(type) {
	case *Class, *Alias, *noneTag, *typingForm, *typeVar:
		return true
	}
	return false
}

func (vm *VM) union(vs ...Value) Value {
	a := &Alias{union: true, origin: obj(clsUnion)}
	add := func(v Value) {
		if v.isNone() {
			v = obj(clsNone)
		}
		if ok, _ := vm.containsSeq(a.args, v); !ok {
			a.args = append(a.args, v)
		}
	}
	for _, v := range vs {
		if u, ok := v.ref.(*Alias); ok && u.union {
			for _, x := range u.args {
				add(x)
			}
			continue
		}
		add(v)
	}
	if len(a.args) == 1 {
		return a.args[0]
	}
	vm.charge(int64(96 + 24*len(a.args)))
	return obj(a)
}

func (vm *VM) isInstance(v, t Value) (bool, error) {
	return vm.checkClass(v.ref.class(), t, "isinstance() arg 2 must be a type, a tuple of types, or a union", v)
}

func (vm *VM) checkClass(c *Class, t Value, msg string, inst Value) (bool, error) {
	switch o := t.ref.(type) {
	case *Class:
		if c.isSub(o) || c.mixin != nil && c.mixin == o {
			return true, nil
		}
		if o.user && o.protocol() {
			if !o.checkable {
				return false, vm.raise(excTypeError, "Instance and class checks can only be used with @runtime_checkable protocols")
			}
			if inst.ref == nil {
				return vm.classImplements(c, o), nil
			}
			return vm.implements(inst, o), nil
		}
		return false, nil
	case *Tuple:
		if err := vm.enter(); err != nil {
			return false, err
		}
		defer vm.leave()
		for _, x := range o.items {
			if ok, err := vm.checkClass(c, x, msg, inst); ok || err != nil {
				return ok, err
			}
		}
		return false, nil
	case *Alias:
		if o.union {
			return vm.checkClass(c, obj(&Tuple{items: o.args}), msg, inst)
		}
		return false, vm.raise(excTypeError, "isinstance() argument 2 cannot be a parameterized generic")
	case *typingForm:
		if o.like != nil {
			return vm.checkClass(c, obj(o.like), msg, inst)
		}
		if f := abcForms[o.name]; f != nil && inst.ref != nil {
			return f(vm, inst), nil
		}
	}
	return false, vm.raise(excTypeError, "%s", msg)
}

func (c *Class) protocol() bool {
	for _, b := range c.bases {
		if b == clsProtocol {
			return true
		}
	}
	return false
}

// members lists the methods and attributes a protocol requires.
func (p *Class) members() []string {
	var out []string
	for _, m := range p.mro {
		if !m.user {
			continue
		}
		for _, n := range m.order {
			switch n {
			case "__init__", "__hash__", "__doc__", "__module__", "__slots__", "__init_subclass__", "__class_getitem__", "__new__":
			default:
				out = append(out, n)
			}
		}
		for _, a := range m.annots {
			out = append(out, a[0])
		}
	}
	return out
}

func (vm *VM) classImplements(c, p *Class) bool {
	for _, n := range p.members() {
		if _, ok := vm.lookup(c, n); !ok {
			return false
		}
	}
	return true
}

func (vm *VM) implements(v Value, p *Class) bool {
	for _, n := range p.members() {
		if _, err := vm.getAttr(v, n); err != nil {
			return false
		}
	}
	return true
}
