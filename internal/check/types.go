package check

import (
	"slices"
	"strings"

	"github.com/mind-vm/gpy/internal/syntax"
	"github.com/mind-vm/gpy/internal/vm"
)

type kind uint8

const (
	kAny kind = iota
	kNone
	kBasic  // int, float, str, bool, bytes and other builtin classes without details
	kList   // elts[0]
	kSet    // elts[0]
	kDict   // elts[0], elts[1]
	kTuple  // elts; variadic if vary
	kUnion  // elts
	kFunc   // fn
	kClass  // class object
	kInst   // instance of cls
	kModule // name
)

type typ struct {
	k    kind
	name string // basic type or module
	elts []*typ
	vary bool
	decl bool // a union written as an annotation, not inferred from the code
	soft bool // seen in the code, but other code may have changed it meanwhile
	fn   *function
	cls  *class
}

type function struct {
	name   string
	params []param // positional and keyword parameters
	npos   int     // the first npos may be passed by position
	posOnl int
	vararg bool
	kwarg  bool
	ret    *typ
	bound  bool // skip the first parameter
	host   bool // of the application, which checks its arguments itself
}

type param struct {
	name string
	t    *typ
	def  bool
}

type class struct {
	name     string
	bases    []*class
	opaque   bool // unknown base, decorator or dynamic attributes
	attrs    map[string]*typ
	fields   []param // dataclass fields
	data     bool
	enum     bool
	def      *syntax.ClassDef
	kwOnly   bool
	extended bool // has subclasses, which may define more attributes
}

var (
	tAny   = &typ{k: kAny}
	tNone  = &typ{k: kNone}
	tInt   = basic("int")
	tFloat = basic("float")
	tStr   = basic("str")
	tBool  = basic("bool")
	tBytes = basic("bytes")
)

func basic(n string) *typ  { return &typ{k: kBasic, name: n} }
func list(e *typ) *typ     { return &typ{k: kList, elts: []*typ{plain(e)}} }
func set(e *typ) *typ      { return &typ{k: kSet, elts: []*typ{plain(e)}} }
func dict(k, v *typ) *typ  { return &typ{k: kDict, elts: []*typ{plain(k), plain(v)}} }
func tuple(e ...*typ) *typ { return &typ{k: kTuple, elts: e} }
func inst(c *class) *typ   { return &typ{k: kInst, cls: c} }

// guessed reports whether a finding about t is no reason to refuse the
// script. That is so for a union the checker put together itself, as the code
// usually knows which type it has, and for what may have changed.
func (t *typ) guessed() bool { return t.soft || t.k == kUnion && !t.decl }

// plain is the type of the elements of a container seen in the code. For
// {"id": "a", "n": 1} nothing is known about a value without knowing its key,
// and any function that gets the container may put something else into it.
func plain(t *typ) *typ {
	if t.k == kUnion && !t.decl {
		return tAny
	}
	return soften(t)
}

func soften(t *typ) *typ {
	if t.soft || t.k == kAny {
		return t
	}
	s := *t
	s.soft = true
	return &s
}

// after is the type of a result that depends on operands.
func after(t *typ, operands ...*typ) *typ {
	if slices.ContainsFunc(operands, func(o *typ) bool { return o.soft }) {
		return soften(t)
	}
	return t
}

func (t *typ) String() string {
	names := func(sep string) string {
		s := make([]string, len(t.elts))
		for i, e := range t.elts {
			s[i] = e.String()
		}
		return strings.Join(s, sep)
	}
	switch t.k {
	case kNone:
		return "None"
	case kBasic:
		return t.name
	case kList:
		return "list[" + names(", ") + "]"
	case kSet:
		return "set[" + names(", ") + "]"
	case kDict:
		return "dict[" + names(", ") + "]"
	case kTuple:
		if t.vary {
			return "tuple[" + names(", ") + ", ...]"
		}
		if len(t.elts) == 0 {
			return "tuple[()]"
		}
		return "tuple[" + names(", ") + "]"
	case kUnion:
		return names(" | ")
	case kFunc:
		return "function"
	case kClass:
		return "type[" + t.cls.name + "]"
	case kInst:
		return t.cls.name
	case kModule:
		return "module " + t.name
	}
	return "Any"
}

func same(a, b *typ) bool {
	if a == b {
		return true
	}
	if a.k != b.k || a.name != b.name || a.cls != b.cls || a.fn != b.fn || a.vary != b.vary || len(a.elts) != len(b.elts) {
		return false
	}
	for i := range a.elts {
		if !same(a.elts[i], b.elts[i]) {
			return false
		}
	}
	return true
}

func depth(t *typ) int {
	d := 0
	for _, e := range t.elts {
		d = max(d, depth(e))
	}
	return d + 1
}

// join returns the union of types. Any absorbs everything. The same declared
// union again stays declared.
func join(ts ...*typ) *typ {
	if len(ts) > 0 && ts[0].k == kUnion && !slices.ContainsFunc(ts, func(t *typ) bool { return !same(t, ts[0]) }) {
		return ts[0]
	}
	soft := slices.ContainsFunc(ts, func(t *typ) bool { return t.soft })
	var out []*typ
	for _, t := range ts {
		parts := []*typ{t}
		if t.k == kUnion {
			parts = t.elts
		}
	next:
		for _, p := range parts {
			if p.k == kAny {
				return tAny
			}
			for _, o := range out {
				if same(o, p) {
					continue next
				}
			}
			out = append(out, p)
		}
	}
	if len(out) > 6 {
		return tAny
	}
	for _, t := range out {
		if depth(t) > 4 {
			return tAny
		}
	}
	switch len(out) {
	case 0:
		return tAny
	case 1:
		if soft {
			return soften(out[0])
		}
		return out[0]
	}
	return &typ{k: kUnion, elts: out, soft: soft}
}

func declared(t *typ) *typ {
	if t.k != kUnion {
		return t
	}
	d := *t
	d.decl = true
	return &d
}

func parts(t *typ) []*typ {
	if t.k == kUnion {
		return t.elts
	}
	return []*typ{t}
}

func without(t *typ, drop func(*typ) bool) *typ {
	var out []*typ
	for _, p := range parts(t) {
		if !drop(p) {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return tAny
	}
	u := join(out...)
	if t.decl {
		u = declared(u)
	}
	return after(u, t)
}

func isNone(t *typ) bool { return t.k == kNone }

func (c *class) sub(p *class) bool {
	if c == p {
		return true
	}
	for _, b := range c.bases {
		if b.sub(p) {
			return true
		}
	}
	return false
}

func (c *class) isOpaque() bool {
	if c.opaque {
		return true
	}
	for _, b := range c.bases {
		if b.isOpaque() {
			return true
		}
	}
	return false
}

func (c *class) find(n string) (*typ, bool) {
	if t, ok := c.attrs[n]; ok {
		return t, true
	}
	for _, b := range c.bases {
		if t, ok := b.find(n); ok {
			return t, true
		}
	}
	return nil, false
}

// assignable reports whether a value of type src may be used where dst is
// expected. When in doubt it says yes.
func assignable(dst, src *typ) bool {
	if dst.k == kAny || src.k == kAny {
		return true
	}
	if src.k == kUnion {
		for _, p := range src.elts {
			if !assignable(dst, p) {
				return false
			}
		}
		return true
	}
	if dst.k == kUnion {
		for _, p := range dst.elts {
			if assignable(p, src) {
				return true
			}
		}
		return false
	}
	switch dst.k {
	case kBasic:
		if src.k == kBasic {
			return dst.name == src.name || dst.name == "object" || dst.name == "float" && (src.name == "int" || src.name == "bool") ||
				dst.name == "int" && src.name == "bool" || !known[dst.name] || !known[src.name]
		}
		if dst.name == "object" || !known[dst.name] {
			return true
		}
		return src.k == kInst && src.cls.isOpaque()
	case kNone:
		return src.k == kNone
	case kList, kSet, kDict:
		if src.k != dst.k {
			return src.k == kInst && src.cls.isOpaque() || src.k == kBasic && !known[src.name]
		}
		for i := range dst.elts {
			// Containers are invariant in Python, but literals are inferred
			// too narrowly for that rule to be useful here.
			if !assignable(dst.elts[i], src.elts[i]) {
				return false
			}
		}
		return true
	case kTuple:
		if src.k != kTuple {
			return src.k == kInst || src.k == kBasic && !known[src.name]
		}
		if dst.vary {
			for _, e := range src.elts {
				if !assignable(dst.elts[0], e) {
					return false
				}
			}
			return true
		}
		if src.vary {
			return true
		}
		if len(dst.elts) != len(src.elts) {
			return false
		}
		for i := range dst.elts {
			if !assignable(dst.elts[i], src.elts[i]) {
				return false
			}
		}
		return true
	case kInst:
		if src.k == kInst {
			return src.cls.sub(dst.cls) || src.cls.isOpaque() || dst.cls.isOpaque()
		}
		return dst.cls.isOpaque() || src.k == kBasic && !known[src.name]
	case kClass:
		return src.k == kClass || src.k == kBasic
	case kFunc:
		return src.k == kFunc || src.k == kClass || src.k == kInst || src.k == kBasic && !known[src.name]
	}
	return true
}

var known = map[string]bool{"int": true, "float": true, "str": true, "bool": true, "bytes": true}

// typeName is the runtime class name used for attribute checks.
func (t *typ) runtime() string {
	switch t.k {
	case kBasic:
		return t.name
	case kList:
		return "list"
	case kSet:
		return "set"
	case kDict:
		return "dict"
	case kTuple:
		return "tuple"
	}
	return ""
}

var attrCache = func() map[string]map[string]bool {
	m := map[string]map[string]bool{}
	for _, n := range []string{"int", "float", "str", "bool", "bytes", "list", "set", "dict", "tuple"} {
		m[n] = vm.ClassAttrs(n)
	}
	return m
}()

// results of common methods, by "type.method"
var methodRet = map[string]func(t *typ) *typ{}

func init() {
	r := func(t *typ, names string) {
		for _, n := range strings.Fields(names) {
			methodRet[n] = func(*typ) *typ { return t }
		}
	}
	r(tStr, `str.upper str.lower str.strip str.lstrip str.rstrip str.title str.capitalize str.replace str.join str.format str.zfill
		str.center str.ljust str.rjust str.casefold str.swapcase str.removeprefix str.removesuffix str.expandtabs str.translate bytes.decode bytes.hex`)
	r(list(tStr), "str.split str.rsplit str.splitlines")
	r(tuple(tStr, tStr, tStr), "str.partition str.rpartition")
	r(tInt, "str.find str.rfind str.index str.rindex str.count list.index list.count tuple.index tuple.count int.bit_length")
	r(tBool, `str.startswith str.endswith str.isdigit str.isalpha str.isalnum str.isspace str.isupper str.islower str.isnumeric str.isdecimal
		str.isidentifier set.issubset set.issuperset set.isdisjoint float.is_integer`)
	r(tBytes, "str.encode")
	r(tNone, "list.append list.extend list.insert list.remove list.sort list.reverse list.clear dict.update dict.clear set.add set.discard set.remove set.update set.clear")
	self := func(t *typ) *typ { return t }
	for _, n := range strings.Fields("list.copy dict.copy set.copy") {
		methodRet[n] = self
	}
	methodRet["list.pop"] = func(t *typ) *typ { return t.elts[0] }
	methodRet["set.pop"] = func(t *typ) *typ { return t.elts[0] }
	methodRet["dict.keys"] = func(t *typ) *typ { return &typ{k: kBasic, name: "dict_keys", elts: t.elts[:1]} }
	methodRet["dict.values"] = func(t *typ) *typ { return &typ{k: kBasic, name: "dict_values", elts: t.elts[1:]} }
	methodRet["dict.items"] = func(t *typ) *typ { return &typ{k: kBasic, name: "dict_items", elts: []*typ{tuple(t.elts...)}} }
}
