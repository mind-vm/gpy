package vm

import (
	"sort"
	"strings"

	"github.com/mind-vm/gpy/internal/syntax"
)

// ---- enum ----

type enumInfo struct {
	members []Value
	names   []string // including aliases
	byName  map[string]Value
}

func init() {
	clsEnum.enum = &enumInfo{}
	clsIntEnum.enum = &enumInfo{}
	clsStrEnum.enum = &enumInfo{}
	clsIntEnum.mixin = clsInt
	clsStrEnum.mixin = clsStr
	for _, c := range []*Class{clsEnum, clsIntEnum, clsStrEnum} {
		c.new = enumNew
	}
	clsAuto.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		return obj(&Instance{cls: clsAuto, shape: vm.rootShape}), nil
	}
}

func enumNew(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
	if len(a) != 1 || len(kw.names) > 0 {
		return None, vm.raise(excTypeError, "%s() takes exactly one argument", cls.name)
	}
	for _, m := range cls.enum.members {
		if m == a[0] {
			return m, nil
		}
		v, _ := m.ref.(*Instance).getSlot("_value_")
		if ok, err := vm.eq(v, a[0]); ok || err != nil {
			return m, err
		}
	}
	if f, ok := vm.lookup(cls, "_missing_"); ok {
		if cm, ok := f.ref.(*ClassMethod); ok {
			v, err := vm.callArgs(cm.fn, obj(cls), a[0])
			if err != nil || !v.isNone() {
				return v, err
			}
		}
	}
	r, err := vm.repr(a[0])
	if err != nil {
		return None, err
	}
	return None, vm.raise(excValueError, "%s is not a valid %s", r, cls.qual)
}

func (vm *VM) finishEnum(c *Class) error {
	c.new = enumNew
	last := int64(0)
	for _, n := range append([]string(nil), c.order...) {
		v := c.attrs[n]
		if strings.HasPrefix(n, "_") {
			continue
		}
		switch v.ref.(type) {
		case *Func, *Native, *ClassMethod, *StaticMethod, *Property, *Class:
			continue
		}
		if o, ok := v.ref.(*Instance); ok && o.cls == clsAuto {
			if c.mixin == clsStr {
				v = vm.str(strings.ToLower(n))
			} else {
				v = Int(last + 1)
			}
		}
		if i, ok := v.asInt(); ok {
			last = max(last, i)
		}
		if c.mixin == clsStr {
			if _, ok := v.ref.(*Str); !ok {
				return vm.raise(excTypeError, "%s is not a string", typeName(v))
			}
		}
		var alias Value
		for _, m := range c.enum.members {
			mv, _ := m.ref.(*Instance).getSlot("_value_")
			if ok, err := vm.eq(mv, v); err != nil {
				return err
			} else if ok {
				alias = m
			}
		}
		if alias.ref == nil {
			m := vm.newInstance(c)
			o := m.ref.(*Instance)
			vm.setSlot(o, "_value_", v)
			vm.setSlot(o, "_name_", vm.str(n))
			if f, ok := c.find("__init__"); ok && f.ref != Object(objectInit) {
				args := []Value{m, v}
				if t, ok := v.ref.(*Tuple); ok {
					args = append([]Value{m}, t.items...)
				}
				if _, err := vm.call(f, args, KW{}); err != nil {
					return err
				}
			}
			c.enum.members = append(c.enum.members, m)
			alias = m
		}
		c.enum.names = append(c.enum.names, n)
		c.enum.byName[n] = alias
		c.attrs[n] = alias
	}
	return nil
}

// ---- dataclasses ----

type dataInfo struct {
	fields                        []*dfield
	eq, order, frozen, repr, init bool
	kwOnly                        bool
}
type dfield struct {
	name    string
	typ     string
	def     Value
	factory Value
	init    bool
	repr    bool
	compare bool
	hash    bool
	kwOnly  bool
	initVar bool
}

// Field is the result of dataclasses.field().
type Field struct {
	hdr
	f dfield
}

func (*Field) class() *Class     { return clsField }
func (f *Field) trace(t *tracer) { t.value(f.f.def); t.value(f.f.factory) }
func (f *Field) attr(vm *VM, n string) (Value, bool, error) {
	switch n {
	case "name":
		return vm.str(f.f.name), true, nil
	case "type":
		return vm.str(f.f.typ), true, nil
	case "default":
		if f.f.def.ref == nil {
			return obj(missingType), true, nil
		}
		return f.f.def, true, nil
	case "default_factory":
		if f.f.factory.ref == nil {
			return obj(missingType), true, nil
		}
		return f.f.factory, true, nil
	case "init":
		return Bool(f.f.init), true, nil
	case "repr":
		return Bool(f.f.repr), true, nil
	case "compare":
		return Bool(f.f.compare), true, nil
	case "kw_only":
		return Bool(f.f.kwOnly), true, nil
	case "metadata":
		return obj(vm.dict()), true, nil
	}
	return Value{}, false, nil
}

var (
	clsField    = newBuiltinClass("Field", "dataclasses", clsObject)
	missingType = newBuiltinClass("MISSING", "dataclasses", clsObject)
	kwOnlyType  = newBuiltinClass("KW_ONLY", "dataclasses", clsObject)
	excFrozen   = func() *Class {
		c := excClass("FrozenInstanceError", excAttributeError)
		c.module = "dataclasses"
		return c
	}()
)

func (vm *VM) fieldValue(f *dfield) Value { return obj(&Field{f: *f}) }

func (vm *VM) dataclass(c *Class, opt dataInfo) error {
	info := opt
	for i := len(c.mro) - 1; i > 0; i-- {
		b := c.mro[i]
		if _, own := b.attrs["__dataclass_params__"]; b.data != nil && own {
			for _, f := range b.data.fields {
				info.put(f)
			}
			if b.data.frozen != info.frozen {
				if info.frozen {
					return vm.raise(excTypeError, "cannot inherit frozen dataclass from a non-frozen one")
				}
				return vm.raise(excTypeError, "cannot inherit non-frozen dataclass from a frozen one")
			}
		}
	}
	kwOnly := info.kwOnly
	for _, a := range c.annots {
		name, typ := a[0], a[1]
		if strings.HasPrefix(typ, "ClassVar") || strings.HasPrefix(typ, "typing.ClassVar") {
			continue
		}
		if typ == "KW_ONLY" || typ == "dataclasses.KW_ONLY" {
			kwOnly = true
			continue
		}
		f := &dfield{name: name, typ: typ, init: true, repr: true, compare: true, hash: true, kwOnly: kwOnly}
		if v, ok := c.attrs[name]; ok {
			if fo, ok := v.ref.(*Field); ok {
				k := fo.f.kwOnly
				*f = fo.f
				f.name, f.typ, f.kwOnly = name, typ, k || kwOnly
				if f.def.ref != nil {
					c.attrs[name] = f.def
				} else {
					delAttr(c, name)
				}
			} else {
				switch v.ref.(type) {
				case *List, *Dict, *Set, *Deque:
					return vm.raise(excValueError, "mutable default <class '%s'> for field %s is not allowed: use default_factory", typeName(v), name)
				}
				f.def = v
			}
		}
		f.initVar = strings.HasPrefix(typ, "InitVar") || strings.HasPrefix(typ, "dataclasses.InitVar")
		info.put(f)
	}
	hasDef := false
	for _, f := range info.fields {
		if !f.init || f.kwOnly {
			continue
		}
		if f.def.ref != nil || f.factory.ref != nil {
			hasDef = true
		} else if hasDef {
			return vm.raise(excTypeError, "non-default argument '%s' follows default argument", f.name)
		}
	}
	d := &info
	vm.charge(int64(200 + 100*len(d.fields)))
	c.data = d
	setAttr(c, "__dataclass_params__", None)
	if _, ok := c.attrs["__init__"]; !ok && d.init {
		n := vm.native("__init__", nil, func(vm *VM, a []Value, kw KW) (Value, error) { return None, vm.dataInit(c, d, a, kw) })
		n.ref.(*Native).kind = nkMethod
		setAttr(c, "__init__", n)
	}
	if _, ok := c.attrs["__repr__"]; !ok && d.repr {
		n := vm.native("__repr__", nil, func(vm *VM, a []Value, kw KW) (Value, error) {
			s, err := vm.dataRepr(d, a[0])
			return vm.str(s), err
		})
		n.ref.(*Native).kind = nkMethod
		setAttr(c, "__repr__", n)
	}
	if d.eq {
		h, ok := c.attrs["__hash__"]
		if _, own := c.attrs["__eq__"]; ok && own && h.isNone() {
			ok = false // added by finishClass, not by the author
		}
		if !ok {
			if d.frozen {
				n := vm.native("__hash__", nil, func(vm *VM, a []Value, kw KW) (Value, error) {
					o := a[0].ref.(*Instance)
					var t []Value
					for _, f := range d.fields {
						if f.compare && f.hash {
							v, _ := o.getSlot(f.name)
							t = append(t, orNone(v))
						}
					}
					h, err := vm.hash(vm.tuple(t))
					return Int(int64(h >> 3)), err
				})
				n.ref.(*Native).kind = nkMethod
				setAttr(c, "__hash__", n)
			} else {
				setAttr(c, "__hash__", None)
			}
		}
	}
	if _, ok := c.attrs["__match_args__"]; !ok {
		var names []string
		for _, f := range d.fields {
			if f.init && !f.kwOnly {
				names = append(names, f.name)
			}
		}
		setAttr(c, "__match_args__", vm.strTuple(names))
	}
	vm.classVer++
	return nil
}

func (d *dataInfo) put(f *dfield) {
	for i, g := range d.fields {
		if g.name == f.name {
			d.fields[i] = f
			return
		}
	}
	d.fields = append(d.fields, f)
}

func (vm *VM) dataInit(c *Class, d *dataInfo, a []Value, kw KW) error {
	o, ok := a[0].ref.(*Instance)
	if !ok {
		return vm.raise(excTypeError, "__init__() requires an instance")
	}
	args := a[1:]
	name := c.name + ".__init__"
	used := 0
	i := 0
	var miss []string
	var initVars []Value
	npos := 0
	if o.slots == nil {
		o.slots = make([]Value, 0, len(d.fields))
		vm.charge(int64(24 * len(d.fields)))
	}
	for _, f := range d.fields {
		var v Value
		if f.init {
			if !f.kwOnly {
				npos++
			}
			k, isKw := kw.get(f.name)
			if isKw {
				used++
			}
			if !f.kwOnly && i < len(args) {
				if isKw {
					return vm.raise(excTypeError, "%s() got multiple values for argument '%s'", name, f.name)
				}
				v = args[i]
				i++
			} else if isKw {
				v = k
			}
		}
		if v.ref == nil {
			switch {
			case f.factory.ref != nil:
				x, err := vm.callArgs(f.factory)
				if err != nil {
					return err
				}
				v = x
			case f.def.ref != nil:
				v = f.def
			case f.init:
				miss = append(miss, "'"+f.name+"'")
				continue
			default:
				continue
			}
		}
		if f.initVar {
			initVars = append(initVars, v)
			continue
		}
		vm.setSlot(o, f.name, v)
	}
	if i < len(args) {
		return vm.raise(excTypeError, "%s() takes %d positional arguments but %d were given", name, npos+1, len(args)+1)
	}
	if used < len(kw.names) {
		for _, n := range kw.names {
			found := false
			for _, f := range d.fields {
				found = found || f.init && f.name == n
			}
			if !found {
				return vm.raise(excTypeError, "%s() got an unexpected keyword argument '%s'", name, n)
			}
		}
	}
	if len(miss) > 0 {
		return vm.raise(excTypeError, "%s() missing %d required positional argument%s: %s", name, len(miss), plural(len(miss)), joinAnd(miss))
	}
	if f, ok := vm.lookup(o.cls, "__post_init__"); ok {
		_, err := vm.call(f, append([]Value{a[0]}, initVars...), KW{})
		return err
	}
	return nil
}

func (vm *VM) dataRepr(d *dataInfo, v Value) (string, error) {
	o := v.ref.(*Instance)
	if vm.inRepr(o) {
		return "...", nil
	}
	defer vm.reprDone()
	var b strings.Builder
	b.WriteString(o.cls.qual)
	b.WriteByte('(')
	first := true
	for _, f := range d.fields {
		if !f.repr || f.initVar {
			continue
		}
		if !first {
			b.WriteString(", ")
		}
		first = false
		x, err := vm.getAttr(v, f.name)
		if err != nil {
			return "", err
		}
		s, err := vm.repr(x)
		if err != nil {
			return "", err
		}
		b.WriteString(f.name + "=" + s)
		if err := vm.reserve(int64(b.Len())); err != nil {
			return "", err
		}
	}
	b.WriteByte(')')
	return b.String(), nil
}

func (vm *VM) dataCompare(op syntax.Op, name string, o *Instance, a, b Value) (Value, bool, error) {
	d := o.cls.data
	if _, own := vm.lookup(o.cls, name); own {
		if f, _ := vm.lookup(o.cls, name); f.ref != Object(objectEq) && f.ref != Object(objectNe) {
			return None, false, nil
		}
	}
	p, ok := b.ref.(*Instance)
	if !ok || p.cls != o.cls {
		return None, false, nil
	}
	switch name {
	case "__eq__":
		if !d.eq {
			return None, false, nil
		}
		op = syntax.Eq
	case "__ne__":
		return None, false, nil
	case "__lt__":
		op = syntax.Lt
	case "__le__":
		op = syntax.Le
	case "__gt__":
		op = syntax.Gt
	case "__ge__":
		op = syntax.Ge
	}
	if op != syntax.Eq && !d.order {
		return None, false, nil
	}
	var x, y []Value
	for _, f := range d.fields {
		if f.compare && !f.initVar {
			v, _ := o.getSlot(f.name)
			w, _ := p.getSlot(f.name)
			x, y = append(x, orNone(v)), append(y, orNone(w))
		}
	}
	if op == syntax.Eq {
		eq, err := vm.eqSeq(x, y)
		return Bool(eq), true, err
	}
	r, err := vm.cmpSeq(op, x, y)
	return r, true, err
}

// ---- namedtuple ----

func (vm *VM) namedTuple(name, module string, fields []string, defs []Value) (*Class, error) {
	seen := map[string]bool{}
	for _, f := range fields {
		if f == "" || f[0] == '_' || seen[f] || !isIdent(f) {
			return nil, vm.raise(excValueError, "Type names and field names must be valid identifiers and unique, and cannot start with an underscore: '%s'", f)
		}
		seen[f] = true
	}
	c := &Class{name: name, qual: name, module: module, attrs: map[string]Value{}, user: true, doc: None, bases: []*Class{clsTuple}, named: fields}
	c.mro = append([]*Class{c}, clsTuple.mro...)
	vm.charge(int64(classSize + 200*len(fields)))
	vm.fillNamed(c, defs)
	return c, nil
}

func (vm *VM) fillNamed(c *Class, defs []Value) {
	fields := c.named
	refs := append([]Value(nil), defs...)
	c.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		if len(a) > len(fields) {
			return None, vm.raise(excTypeError, "%s.__new__() takes %d positional arguments but %d were given", c.name, len(fields)+1, len(a)+1)
		}
		out := make([]Value, len(fields))
		copy(out, a)
		for i, n := range kw.names {
			j := indexStr(fields, n)
			if j < 0 {
				return None, vm.raise(excTypeError, "%s.__new__() got an unexpected keyword argument '%s'", c.name, n)
			}
			if out[j].ref != nil {
				return None, vm.raise(excTypeError, "%s.__new__() got multiple values for argument '%s'", c.name, n)
			}
			out[j] = kw.vals[i]
		}
		var miss []string
		for i := range out {
			if out[i].ref == nil {
				if d := i - (len(fields) - len(refs)); d >= 0 {
					out[i] = refs[d]
				} else {
					miss = append(miss, "'"+fields[i]+"'")
				}
			}
		}
		if len(miss) > 0 {
			return None, vm.raise(excTypeError, "%s.__new__() missing %d required positional argument%s: %s", c.name, len(miss), plural(len(miss)), joinAnd(miss))
		}
		vm.charge(int64(80 + 24*len(out)))
		return obj(&Tuple{items: out, named: c}), nil
	}
	for i, f := range fields {
		if _, ok := c.attrs[f]; ok && len(refs) == 0 {
			continue
		}
		get := vm.native(f, nil, func(vm *VM, a []Value, kw KW) (Value, error) {
			t, ok := a[0].ref.(*Tuple)
			if !ok || i >= len(t.items) {
				return None, vm.raise(excTypeError, "descriptor requires a '%s' object", c.name)
			}
			return t.items[i], nil
		})
		get.ref.(*Native).self = c
		setAttr(c, f, obj(&Property{get: get}))
	}
	meth := func(n string, fn NativeFn) {
		if _, ok := c.attrs[n]; ok {
			return
		}
		v := vm.native(n, refs, fn)
		v.ref.(*Native).kind, v.ref.(*Native).self = nkMethod, c
		setAttr(c, n, v)
	}
	meth("_asdict", func(vm *VM, a []Value, kw KW) (Value, error) {
		d := vm.dict()
		for i, x := range a[0].ref.(*Tuple).items {
			d.set(vm, vm.str(fields[i]), x)
		}
		return obj(d), nil
	})
	meth("_replace", func(vm *VM, a []Value, kw KW) (Value, error) {
		out := append([]Value(nil), a[0].ref.(*Tuple).items...)
		for i, n := range kw.names {
			j := indexStr(fields, n)
			if j < 0 {
				return None, vm.raise(excTypeError, "Got unexpected field names: ['%s']", n)
			}
			out[j] = kw.vals[i]
		}
		return obj(&Tuple{items: out, named: c}), nil
	})
	mk := vm.native("_make", nil, func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) != 2 {
			return None, vm.raise(excTypeError, "_make() takes exactly one argument")
		}
		items, err := vm.items(a[1])
		if err != nil {
			return None, err
		}
		return c.new(vm, c, items, KW{})
	})
	setAttr(c, "_make", obj(&ClassMethod{fn: mk}))
	setAttr(c, "__match_args__", vm.strTuple(fields))
}

func (vm *VM) finishNamed(c *Class) error {
	var defs []Value
	for _, a := range c.annots {
		v, ok := c.attrs[a[0]]
		if ok {
			defs = append(defs, v)
			delAttr(c, a[0])
		} else if len(defs) > 0 {
			return vm.raise(excTypeError, "non-default namedtuple field %s cannot follow default field", a[0])
		}
		c.named = append(c.named, a[0])
	}
	c.bases = []*Class{clsTuple}
	c.mro = append([]*Class{c}, clsTuple.mro...)
	vm.fillNamed(c, defs)
	return nil
}

func indexStr(s []string, x string) int {
	for i, y := range s {
		if x == y {
			return i
		}
	}
	return -1
}

func isIdent(s string) bool {
	for i, r := range s {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r > 127 || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return s != ""
}

// ---- typing ----

// typingForm is a special form such as Any, Optional or Callable.
type typingForm struct {
	hdr
	name string
	like *Class // class it stands for at run time
}

func (*typingForm) class() *Class { return clsAlias }
func (f *typingForm) getItem(vm *VM, k Value) (Value, error) {
	switch f.name {
	case "Optional":
		return vm.union(k, None), nil
	case "Union":
		if t, ok := k.ref.(*Tuple); ok {
			return vm.union(t.items...), nil
		}
		return k, nil
	case "Annotated":
		if t, ok := k.ref.(*Tuple); ok && len(t.items) > 0 {
			return t.items[0], nil
		}
	}
	return vm.alias(obj(f), k), nil
}
func (f *typingForm) call(vm *VM, a []Value, kw KW) (Value, error) {
	if f.like != nil && f.like.new != nil {
		return f.like.new(vm, f.like, a, kw)
	}
	return None, vm.raise(excTypeError, "Cannot instantiate typing.%s", f.name)
}

type typeVar struct {
	hdr
	name string
}

func (*typeVar) class() *Class { return clsTypeVar }

var typingNamedTuple = &typingForm{hdr: hdr{static}, name: "NamedTuple", like: clsNamedTuple}

func hasMethod(n string) func(vm *VM, v Value) bool {
	return func(vm *VM, v Value) bool { _, ok := vm.lookup(v.ref.class(), n); return ok }
}

var abcForms = map[string]func(vm *VM, v Value) bool{
	"Any":      func(vm *VM, v Value) bool { return true },
	"Callable": func(vm *VM, v Value) bool { return vm.callable(v) },
	"Iterable": func(vm *VM, v Value) bool {
		if o, ok := v.ref.(*Instance); ok {
			_, ok := vm.lookup(o.cls, "__iter__")
			return ok
		}
		return vm.iterable(v)
	},
	"Iterator":  func(vm *VM, v Value) bool { return vm.isIterator(v) },
	"Generator": func(vm *VM, v Value) bool { _, ok := v.ref.(*Generator); return ok },
	"Hashable":  func(vm *VM, v Value) bool { _, err := vm.hash(v); return err == nil },
	"Sized":     func(vm *VM, v Value) bool { _, err := vm.length(v); return err == nil },
	"Container": func(vm *VM, v Value) bool { return vm.iterable(v) },
	"Collection": func(vm *VM, v Value) bool {
		_, err := vm.length(v)
		return err == nil && vm.iterable(v)
	},
	"Mapping":         isMapping,
	"MutableMapping":  isMapping,
	"Sequence":        isSequence,
	"MutableSequence": func(vm *VM, v Value) bool { c := v.ref.class(); return c == clsList || c == clsDeque },
	"Set":             func(vm *VM, v Value) bool { _, ok := v.ref.(*Set); return ok },
	"MutableSet":      func(vm *VM, v Value) bool { s, ok := v.ref.(*Set); return ok && !s.frozen },
}

func isMapping(vm *VM, v Value) bool { _, ok := unwrapEnum(v).ref.(*Dict); return ok }
func isSequence(vm *VM, v Value) bool {
	switch unwrapEnum(v).ref.(type) {
	case *List, *Tuple, *Str, *Bytes, *Range, *Deque:
		return true
	}
	return false
}

func (vm *VM) callable(v Value) bool {
	switch o := v.ref.(type) {
	case *Func, *Native, *Bound, *Class, *StaticMethod, caller:
		return true
	case *Instance:
		_, ok := vm.lookup(o.cls, "__call__")
		return ok
	}
	return false
}

// ---- module helpers ----

// NewModule creates a native module from name/value pairs.
func NewModule(name string, vals map[string]Value) *Module {
	m := &Module{name: name, extra: vals, doc: None}
	for n := range vals {
		m.names = append(m.names, n)
	}
	sort.Strings(m.names)
	return m
}

func staticFn(name string, fn NativeFn) Value {
	return obj(&Native{hdr: hdr{static}, name: name, fn: fn})
}

// shared describes a stdlib module whose contents are static.
func shared(name string, fns map[string]NativeFn, vals map[string]Value) {
	all := map[string]Value{}
	for n, f := range fns {
		all[n] = staticFn(n, f)
	}
	for n, v := range vals {
		all[n] = v
	}
	stdlib[name] = func(vm *VM) (*Module, error) {
		m := make(map[string]Value, len(all))
		for n, v := range all {
			m[n] = v
		}
		vm.charge(int64(64 * len(all)))
		return NewModule(name, m), nil
	}
}
