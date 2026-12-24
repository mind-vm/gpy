package vm

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxDigits = 4300

func (vm *VM) intString(b *big.Int) (string, error) {
	if b.BitLen() > maxDigits*10/3+8 {
		return "", vm.raise(excValueError, "Exceeds the limit (%d digits) for integer string conversion", maxDigits)
	}
	s := b.String()
	if len(strings.TrimPrefix(s, "-")) > maxDigits {
		return "", vm.raise(excValueError, "Exceeds the limit (%d digits) for integer string conversion", maxDigits)
	}
	return s, nil
}

func floatRepr(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	case f == 0:
		if math.Signbit(f) {
			return "-0.0"
		}
		return "0.0"
	}
	if a := math.Abs(f); a >= 1e16 || a < 1e-4 {
		s := strconv.FormatFloat(f, 'e', -1, 64)
		return s
	}
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}

func quoteStr(s string) string {
	q := byte('\'')
	if strings.IndexByte(s, '\'') >= 0 && strings.IndexByte(s, '"') < 0 {
		q = '"'
	}
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte(q)
	for i, r := range s {
		switch {
		case r == rune(q) || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString("\\n")
		case r == '\r':
			b.WriteString("\\r")
		case r == '\t':
			b.WriteString("\\t")
		case r < 32 || r == 127:
			fmt.Fprintf(&b, "\\x%02x", r)
		case r < 127:
			b.WriteByte(byte(r))
		case r == utf8.RuneError:
			if _, n := utf8.DecodeRuneInString(s[i:]); n == 1 {
				fmt.Fprintf(&b, "\\x%02x", s[i])
			} else {
				b.WriteRune(r)
			}
		case unicode.IsPrint(r):
			b.WriteRune(r)
		case r < 256:
			fmt.Fprintf(&b, "\\x%02x", r)
		case r < 65536:
			fmt.Fprintf(&b, "\\u%04x", r)
		default:
			fmt.Fprintf(&b, "\\U%08x", r)
		}
	}
	b.WriteByte(q)
	return b.String()
}

func quoteBytes(p []byte) string {
	q := byte('\'')
	if strings.IndexByte(string(p), '\'') >= 0 && strings.IndexByte(string(p), '"') < 0 {
		q = '"'
	}
	var b strings.Builder
	b.WriteByte('b')
	b.WriteByte(q)
	for _, c := range p {
		switch {
		case c == q || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c == '\n':
			b.WriteString("\\n")
		case c == '\r':
			b.WriteString("\\r")
		case c == '\t':
			b.WriteString("\\t")
		case c < 32 || c >= 127:
			fmt.Fprintf(&b, "\\x%02x", c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte(q)
	return b.String()
}

// inRepr marks o as being printed; it reports true for cycles.
func (vm *VM) inRepr(o Object) bool {
	for _, x := range vm.reprs {
		if x == o {
			return true
		}
	}
	vm.reprs = append(vm.reprs, o)
	return false
}
func (vm *VM) reprDone() { vm.reprs = vm.reprs[:len(vm.reprs)-1] }

func (vm *VM) reprSeq(o Object, items []Value, open, end string) (string, error) {
	if err := vm.enter(); err != nil {
		return "", err
	}
	defer vm.leave()
	if vm.inRepr(o) {
		return open + "..." + end, nil
	}
	defer vm.reprDone()
	var b strings.Builder
	b.WriteString(open)
	for i, x := range items {
		if err := vm.tick(); err != nil {
			return "", err
		}
		if i > 0 {
			b.WriteString(", ")
		}
		s, err := vm.repr(x)
		if err != nil {
			return "", err
		}
		b.WriteString(s)
		if b.Len() > 4096 {
			if err := vm.reserve(int64(2 * b.Len())); err != nil {
				return "", err
			}
			vm.work(len(s) / 64)
		}
	}
	b.WriteString(end)
	return b.String(), nil
}

func (vm *VM) reprDict(d *Dict) (string, error) {
	if err := vm.enter(); err != nil {
		return "", err
	}
	defer vm.leave()
	if vm.inRepr(d) {
		return "{...}", nil
	}
	defer vm.reprDone()
	var b strings.Builder
	b.WriteByte('{')
	first := true
	for i := 0; i < len(d.ents); i++ {
		e := d.ents[i]
		if e.k.ref == nil {
			continue
		}
		if err := vm.tick(); err != nil {
			return "", err
		}
		if !first {
			b.WriteString(", ")
		}
		first = false
		k, err := vm.repr(e.k)
		if err != nil {
			return "", err
		}
		v, err := vm.repr(e.v)
		if err != nil {
			return "", err
		}
		b.WriteString(k)
		b.WriteString(": ")
		b.WriteString(v)
		if b.Len() > 4096 {
			if err := vm.reserve(int64(2 * b.Len())); err != nil {
				return "", err
			}
			vm.work((len(k) + len(v)) / 64)
		}
	}
	b.WriteByte('}')
	return b.String(), nil
}

// reprer is implemented by native objects with their own repr.
type reprer interface {
	repr(vm *VM) (string, error)
}

func (vm *VM) repr(v Value) (string, error) {
	switch o := v.ref.(type) {
	case nil:
		return "<NULL>", nil // removed while being printed
	case *noneTag:
		return "None", nil
	case *boolTag:
		if v.n != 0 {
			return "True", nil
		}
		return "False", nil
	case *intTag:
		return strconv.FormatInt(int64(v.n), 10), nil
	case *floatTag:
		return floatRepr(v.f()), nil
	case *ellTag:
		return "Ellipsis", nil
	case *notImplTag:
		return "NotImplemented", nil
	case *BigInt:
		return vm.intString(o.i)
	case *Str:
		vm.work(len(o.s) / 64)
		return quoteStr(o.s), nil
	case *Bytes:
		if o.mut {
			return "bytearray(" + quoteBytes(o.b) + ")", nil
		}
		return quoteBytes(o.b), nil
	case *List:
		return vm.reprSeq(o, o.items, "[", "]")
	case *Tuple:
		if o.named != nil {
			var b strings.Builder
			b.WriteString(o.named.name + "(")
			for i, x := range o.items {
				s, err := vm.repr(x)
				if err != nil {
					return "", err
				}
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString(o.named.named[i] + "=" + s)
			}
			return b.String() + ")", nil
		}
		if len(o.items) == 1 {
			return vm.reprSeq(o, o.items, "(", ",)")
		}
		return vm.reprSeq(o, o.items, "(", ")")
	case *Dict:
		s, err := vm.reprDict(o)
		if err != nil {
			return "", err
		}
		switch o.cls {
		case clsDefaultDict:
			f, err := vm.repr(orNone(o.factory))
			return "defaultdict(" + f + ", " + s + ")", err
		case clsCounter:
			if o.live == 0 {
				return "Counter()", nil
			}
			c := vm.dict()
			items, err := vm.mostCommon(o)
			if err != nil {
				return "", err
			}
			for _, p := range items {
				c.setHash(vm, p.k, p.v, p.h)
			}
			s, err = vm.reprDict(c)
			return "Counter(" + s + ")", err
		case clsOrderedDict:
			return "OrderedDict(" + s + ")", nil
		}
		return s, nil
	case *Set:
		var items []Value
		for _, e := range o.d.ents {
			if e.k.ref != nil {
				items = append(items, e.k)
			}
		}
		if o.frozen {
			if len(items) == 0 {
				return "frozenset()", nil
			}
			return vm.reprSeq(o, items, "frozenset({", "})")
		}
		if len(items) == 0 {
			return "set()", nil
		}
		return vm.reprSeq(o, items, "{", "}")
	case *Range:
		if o.step == 1 {
			return fmt.Sprintf("range(%d, %d)", o.start, o.stop), nil
		}
		return fmt.Sprintf("range(%d, %d, %d)", o.start, o.stop, o.step), nil
	case *Slice:
		s, err := vm.reprSeq(o, []Value{o.lo, o.hi, o.step}, "slice(", ")")
		return s, err
	case *Deque:
		s, err := vm.reprSeq(o, o.values(), "deque([", "]")
		if o.maxlen >= 0 {
			s += fmt.Sprintf(", maxlen=%d", o.maxlen)
		}
		return s + ")", err
	case *dictView:
		l, err := vm.collect(v)
		if err != nil {
			return "", err
		}
		return vm.reprSeq(o, l.items, o.class().name+"([", "])")
	case *Class:
		if o.enum != nil && o.user {
			return "<enum '" + o.name + "'>", nil
		}
		if o.module == "builtins" {
			return "<class '" + o.name + "'>", nil
		}
		return "<class '" + o.module + "." + o.qual + "'>", nil
	case *Func:
		return fmt.Sprintf("<function %s at 0x%x>", o.code.Qual, vm.id(v)), nil
	case *Native:
		return "<built-in function " + o.name + ">", nil
	case *Bound:
		if _, ok := o.fn.ref.(*Native); ok {
			return fmt.Sprintf("<built-in method %s of %s object at 0x%x>", vm.funcName(o.fn), typeName(o.self), vm.id(o.self)), nil
		}
		s, err := vm.repr(o.self)
		return "<bound method " + vm.funcName(o.fn) + " of " + s + ">", err
	case *Module:
		return "<module '" + o.name + "'>", nil
	case *Alias:
		return vm.aliasRepr(o)
	case *typingForm:
		return "typing." + o.name, nil
	case *typeVar:
		return "~" + o.name, nil
	case reprer:
		return o.repr(vm)
	case *Instance:
		if f, ok := vm.lookup(o.cls, "__repr__"); ok && f.ref != Object(objectRepr) {
			r, err := vm.callArgs(f, v)
			if err != nil {
				return "", err
			}
			if x, ok := o.data.ref.(*Set); ok {
				if n, native := f.ref.(*Native); native && n.self != nil {
					s := strings.TrimSuffix(strings.TrimPrefix(r.ref.(*Str).s, "frozenset("), ")")
					if x.d.live == 0 {
						s = ""
					}
					return o.cls.name + "(" + strings.TrimPrefix(s, "set(") + ")", nil
				}
			}
			s, ok := r.ref.(*Str)
			if !ok {
				return "", vm.raise(excTypeError, "__repr__ returned non-string (type %s)", typeName(r))
			}
			return s.s, nil
		}
		return vm.defaultRepr(o)
	}
	return fmt.Sprintf("<%s object at 0x%x>", v.ref.class().name, vm.id(v)), nil
}

func (vm *VM) defaultRepr(o *Instance) (string, error) {
	if err := vm.enter(); err != nil {
		return "", err
	}
	defer vm.leave()
	if o.exc != nil {
		if vm.inRepr(o) {
			return o.cls.name + "(...)", nil
		}
		defer vm.reprDone()
		args := o.exc.args.ref.(*Tuple)
		if len(args.items) == 1 {
			s, err := vm.repr(args.items[0])
			return o.cls.name + "(" + s + ")", err
		}
		s, err := vm.repr(o.exc.args)
		return o.cls.name + s, err
	}
	if o.cls.enum != nil && o.cls != clsAuto {
		n, _ := o.getSlot("_name_")
		x, _ := o.getSlot("_value_")
		s, err := vm.repr(x)
		return "<" + o.cls.name + "." + n.ref.(*Str).s + ": " + s + ">", err
	}
	if o.cls == clsNamespace {
		if vm.inRepr(o) {
			return "namespace(...)", nil
		}
		defer vm.reprDone()
		var p []string
		for i, n := range o.shape.names {
			s, err := vm.repr(o.slots[i])
			if err != nil {
				return "", err
			}
			p = append(p, n+"="+s)
		}
		return "namespace(" + strings.Join(p, ", ") + ")", nil
	}
	name := o.cls.qual
	if o.cls.module != "builtins" {
		name = o.cls.module + "." + name
	}
	return fmt.Sprintf("<%s object at 0x%x>", name, vm.id(obj(o))), nil
}

func (vm *VM) aliasRepr(a *Alias) (string, error) {
	if err := vm.enter(); err != nil {
		return "", err
	}
	defer vm.leave()
	name := func(v Value) (string, error) {
		switch c := v.ref.(type) {
		case *Class:
			if c == clsNone && a.union {
				return "None", nil
			}
			if c.module == "builtins" {
				return c.name, nil
			}
			return c.module + "." + c.qual, nil
		case *List:
			return vm.reprSeq(c, c.items, "[", "]")
		}
		return vm.repr(v)
	}
	parts := make([]string, len(a.args))
	for i, x := range a.args {
		s, err := name(x)
		if err != nil {
			return "", err
		}
		parts[i] = s
	}
	if a.union {
		return strings.Join(parts, " | "), nil
	}
	o, err := name(a.origin)
	return o + "[" + strings.Join(parts, ", ") + "]", err
}

// strer is implemented by native objects whose str differs from repr.
type strer interface {
	str(vm *VM) (string, error)
}

func (vm *VM) toStr(v Value) (string, error) {
	switch o := v.ref.(type) {
	case *Str:
		return o.s, nil
	case strer:
		return o.str(vm)
	case *Instance:
		if o.cls.enum != nil {
			if f, ok := vm.lookup(o.cls, "__str__"); ok && f.ref != Object(objectStr) {
				return vm.callStr(f, v)
			}
			if o.cls.isSub(clsIntEnum) || o.cls.isSub(clsStrEnum) {
				x, _ := o.getSlot("_value_")
				return vm.toStr(x)
			}
			n, _ := o.getSlot("_name_")
			return o.cls.name + "." + n.ref.(*Str).s, nil
		}
		if f, ok := vm.lookup(o.cls, "__str__"); ok && f.ref != Object(objectStr) {
			return vm.callStr(f, v)
		}
		if o.exc != nil {
			return vm.excString(o)
		}
	}
	return vm.repr(v)
}

func (vm *VM) callStr(f, v Value) (string, error) {
	r, err := vm.callArgs(f, v)
	if err != nil {
		return "", err
	}
	s, ok := r.ref.(*Str)
	if !ok {
		return "", vm.raise(excTypeError, "__str__ returned non-string (type %s)", typeName(r))
	}
	return s.s, nil
}

func (vm *VM) strValue(v Value) (Value, error) {
	if _, ok := v.ref.(*Str); ok {
		return v, nil
	}
	s, err := vm.toStr(v)
	if err != nil {
		return None, err
	}
	return vm.str(s), nil
}

func (vm *VM) concat(parts []Value) (Value, error) {
	n := 0
	for _, p := range parts {
		n += len(p.ref.(*Str).s)
	}
	if len(parts) == 1 {
		return parts[0], nil
	}
	if err := vm.reserve(int64(n)); err != nil {
		return None, err
	}
	vm.work(n / 256)
	var b strings.Builder
	b.Grow(n)
	for _, p := range parts {
		b.WriteString(p.ref.(*Str).s)
	}
	return vm.str(b.String()), nil
}

func asciiRepr(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r < 128:
			b.WriteRune(r)
		case r < 256:
			fmt.Fprintf(&b, "\\x%02x", r)
		case r < 65536:
			fmt.Fprintf(&b, "\\u%04x", r)
		default:
			fmt.Fprintf(&b, "\\U%08x", r)
		}
	}
	return b.String()
}

func (vm *VM) formatField(v Value, conv byte, spec Value) (Value, error) {
	switch conv {
	case 'r', 'a':
		s, err := vm.repr(v)
		if err != nil {
			return None, err
		}
		if conv == 'a' {
			s = asciiRepr(s)
		}
		v = vm.str(s)
	case 's':
		x, err := vm.strValue(v)
		if err != nil {
			return None, err
		}
		v = x
	}
	sp := ""
	if spec.ref != nil {
		sp = spec.ref.(*Str).s
	}
	if _, ok := v.ref.(*Str); ok && sp == "" {
		return v, nil
	}
	s, err := vm.format(v, sp)
	if err != nil {
		return None, err
	}
	return vm.str(s), nil
}

type formatter interface {
	format(vm *VM, spec string) (string, error)
}

func (vm *VM) format(v Value, spec string) (string, error) {
	if o, ok := v.ref.(*Instance); ok {
		if f, ok := vm.lookup(o.cls, "__format__"); ok && f.ref != Object(objectFmt) {
			r, err := vm.callArgs(f, v, vm.str(spec))
			if err != nil {
				return "", err
			}
			s, ok := r.ref.(*Str)
			if !ok {
				return "", vm.raise(excTypeError, "__format__ must return a str, not %s", typeName(r))
			}
			return s.s, nil
		}
		if o.cls.mixin != nil && spec != "" {
			return vm.format(unwrapEnum(v), spec)
		}
	}
	if spec == "" {
		return vm.toStr(v)
	}
	if f, ok := v.ref.(formatter); ok {
		return f.format(vm, spec)
	}
	switch o := v.ref.(type) {
	case *Str:
		f, err := vm.parseSpec(spec, "str")
		if err != nil {
			return "", err
		}
		return vm.formatStr(o.s, f)
	case *boolTag:
		f, err := vm.parseSpec(spec, "bool")
		if err != nil {
			return "", err
		}
		if f.typ == 0 || f.typ == 's' {
			s, _ := vm.repr(v)
			f.typ = 0
			if f.align == 0 {
				return vm.formatInt(asBig(v), f)
			}
			return vm.pad(s, f, '<')
		}
		return vm.formatNum(v, f)
	case *intTag, *floatTag, *BigInt:
		f, err := vm.parseSpec(spec, typeName(v))
		if err != nil {
			return "", err
		}
		return vm.formatNum(v, f)
	}
	return "", vm.raise(excTypeError, "unsupported format string passed to %s.__format__", typeName(v))
}

type fspec struct {
	fill  rune
	align byte
	sign  byte
	alt   bool
	zero  bool
	z     bool
	width int
	sep   byte
	prec  int
	typ   byte
}

func (vm *VM) parseSpec(s, typ string) (fspec, error) {
	f := fspec{fill: ' ', prec: -1}
	orig := s
	bad := func() (fspec, error) {
		return f, vm.raise(excValueError, "Invalid format specifier '%s' for object of type '%s'", orig, typ)
	}
	isAlign := func(c byte) bool { return c == '<' || c == '>' || c == '=' || c == '^' }
	if r, n := utf8.DecodeRuneInString(s); n > 0 && len(s) > n && isAlign(s[n]) {
		f.fill, f.align = r, s[n]
		s = s[n+1:]
	} else if len(s) > 0 && isAlign(s[0]) {
		f.align = s[0]
		s = s[1:]
	}
	if s != "" && (s[0] == '+' || s[0] == '-' || s[0] == ' ') {
		f.sign = s[0]
		s = s[1:]
	}
	if s != "" && s[0] == 'z' {
		f.z = true
		s = s[1:]
	}
	if s != "" && s[0] == '#' {
		f.alt = true
		s = s[1:]
	}
	if s != "" && s[0] == '0' {
		f.zero = true
		if f.align == 0 {
			f.fill = '0'
			if typ != "str" {
				f.align = '='
			}
		}
		s = s[1:]
	}
	num := func() (int, bool) {
		i := 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i == 0 {
			return 0, false
		}
		n, err := strconv.Atoi(s[:i])
		s = s[i:]
		if err != nil {
			n = maxInt
		}
		return n, true
	}
	if n, ok := num(); ok {
		f.width = n
	}
	if s != "" && (s[0] == ',' || s[0] == '_') {
		f.sep = s[0]
		s = s[1:]
	}
	if s != "" && s[0] == '.' {
		s = s[1:]
		n, ok := num()
		if !ok {
			return f, vm.raise(excValueError, "Format specifier missing precision")
		}
		f.prec = n
	}
	if len(s) > 1 {
		return bad()
	}
	if s != "" {
		f.typ = s[0]
	}
	if f.width > 1<<30 || f.prec > 1<<30 {
		return f, vm.raise(excValueError, "Too many decimal digits in format string")
	}
	return f, nil
}

func (vm *VM) pad(s string, f fspec, def byte) (string, error) {
	n := utf8.RuneCountInString(s)
	if n >= f.width {
		return s, nil
	}
	k := f.width - n
	if err := vm.reserve(int64(k * utf8.RuneLen(f.fill))); err != nil {
		return "", err
	}
	al := f.align
	if al == 0 {
		al = def
	}
	l, r := 0, 0
	switch al {
	case '<':
		r = k
	case '^':
		l = k / 2
		r = k - l
	default:
		l = k
	}
	fill := string(f.fill)
	return strings.Repeat(fill, l) + s + strings.Repeat(fill, r), nil
}

func (vm *VM) formatStr(s string, f fspec) (string, error) {
	if f.typ != 0 && f.typ != 's' {
		return "", vm.raise(excValueError, "Unknown format code '%c' for object of type 'str'", f.typ)
	}
	if f.sign != 0 {
		return "", vm.raise(excValueError, "Sign not allowed in string format specifier")
	}
	if f.align == '=' {
		return "", vm.raise(excValueError, "'=' alignment not allowed in string format specifier")
	}
	if f.sep != 0 {
		return "", vm.raise(excValueError, "Cannot specify '%c' with 's'.", f.sep)
	}
	if f.prec >= 0 && utf8.RuneCountInString(s) > f.prec {
		s = s[:vm.byteOffset(s, f.prec)]
	}
	return vm.pad(s, f, '<')
}

func (vm *VM) formatNum(v Value, f fspec) (string, error) {
	switch f.typ {
	case 'e', 'E', 'f', 'F', 'g', 'G', '%':
		x, _, err := vm.toFloat(v)
		if err != nil {
			return "", err
		}
		return vm.formatFloat(x, f)
	}
	if _, ok := v.ref.(*floatTag); ok {
		if f.typ != 0 && f.typ != 'n' {
			return "", vm.raise(excValueError, "Unknown format code '%c' for object of type 'float'", f.typ)
		}
		return vm.formatFloat(v.f(), f)
	}
	return vm.formatInt(asBig(v), f)
}

func group(s string, sep byte, n int) string {
	if sep == 0 || len(s) <= n {
		return s
	}
	var b strings.Builder
	h := len(s) % n
	b.WriteString(s[:h])
	for i := h; i < len(s); i += n {
		if b.Len() > 0 {
			b.WriteByte(sep)
		}
		b.WriteString(s[i : i+n])
	}
	return b.String()
}

// number assembles sign, prefix and digits. frac is not grouped.
func (vm *VM) number(neg bool, prefix, digits, frac string, f fspec, gn int) (string, error) {
	sign := ""
	if neg {
		sign = "-"
	} else if f.sign == '+' || f.sign == ' ' {
		sign = string(f.sign)
	}
	if f.align == '=' {
		k := f.width - len(sign) - len(prefix) - len(frac)
		if k > 0 {
			if err := vm.reserve(int64(k * 4)); err != nil {
				return "", err
			}
		}
		if f.fill == '0' && f.sep != 0 {
			for len(group(digits, f.sep, gn)) < k {
				digits = "0" + digits
				if d := k - len(group(digits, f.sep, gn)); d > 8 {
					digits = strings.Repeat("0", d*gn/(gn+1)-1) + digits
				}
			}
			digits = group(digits, f.sep, gn)
		} else {
			digits = group(digits, f.sep, gn)
			if n := k - len(digits); n > 0 {
				digits = strings.Repeat(string(f.fill), n) + digits
			}
		}
		return sign + prefix + digits + frac, nil
	}
	return vm.pad(sign+prefix+group(digits, f.sep, gn)+frac, f, '>')
}

func (vm *VM) formatInt(b *big.Int, f fspec) (string, error) {
	if f.prec >= 0 {
		return "", vm.raise(excValueError, "Precision not allowed in integer format specifier")
	}
	base, prefix, gn := 10, "", 3
	switch f.typ {
	case 0, 'd', 'n':
		s, err := vm.intString(b)
		if err != nil {
			return "", err
		}
		return vm.number(b.Sign() < 0, "", strings.TrimPrefix(s, "-"), "", f, 3)
	case 'x', 'X':
		base, prefix, gn = 16, "0"+string(f.typ), 4
	case 'o':
		base, prefix, gn = 8, "0o", 4
	case 'b':
		base, prefix, gn = 2, "0b", 4
	case 'c':
		if !b.IsInt64() || b.Int64() < 0 || b.Int64() > unicode.MaxRune {
			return "", vm.raise(excOverflow, "%%c arg not in range(0x110000)")
		}
		return vm.pad(string(rune(b.Int64())), f, '<')
	default:
		return "", vm.raise(excValueError, "Unknown format code '%c' for object of type 'int'", f.typ)
	}
	if !f.alt {
		prefix = ""
	}
	if err := vm.reserve(int64(b.BitLen())); err != nil {
		return "", err
	}
	s := new(big.Int).Abs(b).Text(base)
	if f.typ == 'X' {
		s = strings.ToUpper(s)
	}
	return vm.number(b.Sign() < 0, prefix, s, "", f, gn)
}

func (vm *VM) formatFloat(x float64, f fspec) (string, error) {
	if f.prec > 100000 {
		return "", vm.raise(excValueError, "precision too big")
	}
	neg := math.Signbit(x) && !math.IsNaN(x)
	a := math.Abs(x)
	suffix := ""
	if f.typ == '%' {
		a *= 100
		suffix = "%"
	}
	var s string
	upper := f.typ == 'E' || f.typ == 'G' || f.typ == 'F'
	switch {
	case math.IsNaN(a):
		s = "nan"
	case math.IsInf(a, 0):
		s = "inf"
	default:
		p := f.prec
		switch f.typ {
		case 'f', 'F', '%':
			if p < 0 {
				p = 6
			}
			s = strconv.FormatFloat(a, 'f', p, 64)
			if f.alt && p == 0 {
				s += "."
			}
		case 'e', 'E':
			if p < 0 {
				p = 6
			}
			s = strconv.FormatFloat(a, 'e', p, 64)
		case 'g', 'G', 'n':
			if p < 0 {
				p = 6
			}
			s = formatG(a, p, f.alt)
		default:
			if p < 0 {
				s = floatRepr(a)
			} else {
				s = formatG(a, p, false)
				if !strings.ContainsAny(s, ".e") {
					if len(s) > p && p > 0 {
						s = strconv.FormatFloat(a, 'e', max(p-1, 0), 64)
					} else {
						s += ".0"
					}
				}
			}
		}
	}
	if upper {
		s = strings.ToUpper(s)
	}
	if f.z && strings.Trim(s, "0.") == "" {
		neg = false
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return vm.number(neg, "", s+suffix, "", fspec{fill: f.fill, align: f.align, sign: f.sign, width: f.width}, 3)
	}
	return vm.number(neg, "", s[:i], s[i:]+suffix, f, 3)
}

func formatG(a float64, p int, alt bool) string {
	if p == 0 {
		p = 1
	}
	if a == 0 {
		if alt {
			return "0." + strings.Repeat("0", p-1)
		}
		return "0"
	}
	e := strconv.FormatFloat(a, 'e', p-1, 64)
	i := strings.IndexByte(e, 'e')
	exp, _ := strconv.Atoi(e[i+1:])
	if exp < -4 || exp >= p {
		m := e[:i]
		if !alt && strings.Contains(m, ".") {
			m = strings.TrimRight(strings.TrimRight(m, "0"), ".")
		}
		return m + e[i:]
	}
	s := strconv.FormatFloat(a, 'f', p-1-exp, 64)
	if !alt && strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}

// percent implements str % args.
func (vm *VM) percent(s string, arg Value) (Value, error) {
	args := []Value{arg}
	tup, isTup := arg.ref.(*Tuple)
	if isTup {
		args = tup.items
	}
	dict, _ := arg.ref.(*Dict)
	n := 0
	usedDict := false
	next := func() (Value, error) {
		if n >= len(args) {
			return None, vm.raise(excTypeError, "not enough arguments for format string")
		}
		n++
		return args[n-1], nil
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			b.WriteByte(s[i])
			continue
		}
		i++
		if i >= len(s) {
			return None, vm.raise(excValueError, "incomplete format")
		}
		if s[i] == '%' {
			b.WriteByte('%')
			continue
		}
		if err := vm.tick(); err != nil {
			return None, err
		}
		var v Value
		if s[i] == '(' {
			e := strings.IndexByte(s[i:], ')')
			if e < 0 {
				return None, vm.raise(excValueError, "incomplete format key")
			}
			if dict == nil {
				return None, vm.raise(excTypeError, "format requires a mapping")
			}
			x, err := vm.getItem(arg, vm.sub(s[i+1:i+e]))
			if err != nil {
				return None, err
			}
			v = x
			usedDict = true
			i += e + 1
		}
		f := fspec{fill: ' ', prec: -1, align: '>'}
	flags:
		for ; i < len(s); i++ {
			switch s[i] {
			case '-':
				f.align = '<'
			case '+':
				f.sign = '+'
			case ' ':
				if f.sign == 0 {
					f.sign = ' '
				}
			case '#':
				f.alt = true
			case '0':
				f.zero = true
			default:
				break flags
			}
		}
		num := func() (int, error) {
			if i < len(s) && s[i] == '*' {
				i++
				x, err := next()
				if err != nil {
					return 0, err
				}
				return vm.index(x, "")
			}
			k := 0
			for i < len(s) && isDigit(s[i]) {
				k = min(k*10+int(s[i]-'0'), 1<<30)
				i++
			}
			return k, nil
		}
		w, err := num()
		if err != nil {
			return None, err
		}
		if w < 0 {
			f.align, w = '<', -w
		}
		f.width = w
		if i < len(s) && s[i] == '.' {
			i++
			if f.prec, err = num(); err != nil {
				return None, err
			}
		}
		for i < len(s) && (s[i] == 'l' || s[i] == 'h' || s[i] == 'L') {
			i++
		}
		if i >= len(s) {
			return None, vm.raise(excValueError, "incomplete format")
		}
		if v.ref == nil {
			if v, err = next(); err != nil {
				return None, err
			}
		}
		c := s[i]
		var out string
		switch c {
		case 's', 'r', 'a':
			if c == 's' {
				out, err = vm.toStr(v)
			} else {
				out, err = vm.repr(v)
			}
			if err != nil {
				return None, err
			}
			if c == 'a' {
				out = asciiRepr(out)
			}
			f.sign = 0
			out, err = vm.formatStr(out, f)
		case 'd', 'i', 'u', 'x', 'X', 'o':
			x := unwrapEnum(v)
			_, isDec := x.ref.(*Decimal)
			if _, ok := x.ref.(*floatTag); (ok || isDec) && c != 'x' && c != 'X' && c != 'o' {
				if x, err = vm.toInt(x); err != nil {
					return None, err
				}
			}
			if !isIntLike(x) {
				what := "a real number"
				if c == 'x' || c == 'X' || c == 'o' {
					what = "an integer"
				}
				return None, vm.raise(excTypeError, "%%%c format: %s is required, not %s", c, what, typeName(v))
			}
			f.typ = c
			if c == 'i' || c == 'u' {
				f.typ = 'd'
			}
			if f.zero && f.align != '<' {
				f.align, f.fill = '=', '0'
			}
			p := f.prec
			f.prec = -1
			if p > 0 {
				g := fspec{fill: '0', align: '=', prec: -1, typ: f.typ, width: p + int(b2i(asBig(x).Sign() < 0))}
				out, err = vm.formatInt(asBig(x), g)
				if err == nil {
					out, err = vm.pad(out, f, '>')
				}
			} else {
				out, err = vm.formatInt(asBig(x), f)
			}
		case 'e', 'E', 'f', 'F', 'g', 'G':
			x, e := vm.floatArg(unwrapEnum(v))
			if e != nil {
				return None, e
			}
			f.typ = c
			if f.zero && f.align != '<' {
				f.align, f.fill = '=', '0'
			}
			out, err = vm.formatFloat(x, f)
		case 'c':
			if x, ok := v.ref.(*Str); ok && x.length() == 1 {
				out, err = vm.pad(x.s, f, '>')
			} else if isIntLike(v) {
				f.typ, f.prec = 'c', -1
				out, err = vm.formatInt(asBig(v), f)
			} else {
				return None, vm.raise(excTypeError, "%%c requires an int or a unicode character, not %s", typeName(v))
			}
		default:
			return None, vm.raise(excValueError, "unsupported format character '%c' (0x%x) at index %d", c, c, i)
		}
		if err != nil {
			return None, err
		}
		b.WriteString(out)
		if err := vm.reserve(int64(b.Len())); err != nil {
			return None, err
		}
	}
	if n < len(args) && !usedDict && dict == nil {
		return None, vm.raise(excTypeError, "not all arguments converted during string formatting")
	}
	return vm.str(b.String()), nil
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// strFormat implements str.format.
func (vm *VM) strFormat(s string, args []Value, get func(string) (Value, error), auto *int, depth int) (string, error) {
	if depth > 2 {
		return "", vm.raise(excValueError, "Max string recursion exceeded")
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		if c != '{' && c != '}' {
			b.WriteByte(c)
			i++
			continue
		}
		if i+1 < len(s) && s[i+1] == c {
			b.WriteByte(c)
			i += 2
			continue
		}
		if c == '}' {
			return "", vm.raise(excValueError, "Single '}' encountered in format string")
		}
		if err := vm.tick(); err != nil {
			return "", err
		}
		nest, e := 1, i+1
		for ; e < len(s) && nest > 0; e++ {
			if s[e] == '{' {
				nest++
			} else if s[e] == '}' {
				nest--
			}
		}
		if nest > 0 {
			return "", vm.raise(excValueError, "expected '}' before end of string")
		}
		field := s[i+1 : e-1]
		i = e
		spec := ""
		br := 0
		for k := 0; k < len(field); k++ {
			if field[k] == '[' {
				br++
			} else if field[k] == ']' {
				br--
			} else if field[k] == ':' && br <= 0 {
				field, spec = field[:k], field[k+1:]
				break
			}
		}
		conv := byte(0)
		if k := strings.IndexByte(field, '!'); k >= 0 {
			if len(field) != k+2 {
				return "", vm.raise(excValueError, "end of string while looking for conversion specifier")
			}
			conv = field[k+1]
			field = field[:k]
			if strings.IndexByte("rsa", conv) < 0 {
				return "", vm.raise(excValueError, "Unknown conversion specifier '%c'", conv)
			}
		}
		k := strings.IndexAny(field, ".[")
		if k < 0 {
			k = len(field)
		}
		head, rest := field[:k], field[k:]
		var v Value
		if head == "" || isDigit(head[0]) {
			n := 0
			if head == "" {
				if *auto < 0 {
					return "", vm.raise(excValueError, "cannot switch from manual field specification to automatic field numbering")
				}
				n = *auto
				*auto++
			} else {
				if *auto > 0 {
					return "", vm.raise(excValueError, "cannot switch from automatic field numbering to manual field specification")
				}
				*auto = -1
				x, err := strconv.Atoi(head)
				if err != nil {
					return "", vm.raise(excValueError, "invalid field name")
				}
				n = x
			}
			if n >= len(args) {
				return "", vm.raise(excIndexError, "Replacement index %d out of range for positional args tuple", n)
			}
			v = args[n]
		} else {
			x, err := get(head)
			if err != nil {
				return "", err
			}
			v = x
		}
		for rest != "" {
			var err error
			if rest[0] == '.' {
				j := strings.IndexAny(rest[1:], ".[")
				if j < 0 {
					j = len(rest) - 1
				}
				n := rest[1 : j+1]
				if n == "" {
					return "", vm.raise(excValueError, "Empty attribute in format string")
				}
				v, err = vm.getAttr(v, n)
				rest = rest[j+1:]
			} else {
				j := strings.IndexByte(rest, ']')
				if j < 0 {
					return "", vm.raise(excValueError, "Missing ']' in format string")
				}
				key := rest[1:j]
				if n, e := strconv.Atoi(key); e == nil {
					v, err = vm.getItem(v, Int(int64(n)))
				} else {
					v, err = vm.getItem(v, vm.sub(key))
				}
				rest = rest[j+1:]
			}
			if err != nil {
				return "", err
			}
		}
		if strings.IndexByte(spec, '{') >= 0 {
			x, err := vm.strFormat(spec, args, get, auto, depth+1)
			if err != nil {
				return "", err
			}
			spec = x
		}
		r, err := vm.formatField(v, conv, obj(&Str{s: spec, n: -1}))
		if err != nil {
			return "", err
		}
		b.WriteString(r.ref.(*Str).s)
		if err := vm.reserve(int64(b.Len())); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}
