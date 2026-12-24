package vm

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

var excJSONDecode = func() *Class {
	c := excClass("JSONDecodeError", excValueError)
	c.module = "json"
	return c
}()

type jsonOpts struct {
	ascii    bool
	allowNaN bool
	skip     bool
	indent   string
	pretty   bool
	itemSep  string
	keySep   string
	sort     bool
	def      Value
}

type jsonWriter struct {
	vm *VM
	o  jsonOpts
	b  strings.Builder
	on []Object
}

func (w *jsonWriter) str(s string) {
	b := &w.b
	b.WriteByte('"')
	st := 0
	for i := 0; i < len(s); {
		c := s[i]
		if c < 128 {
			if c >= 32 && c != '"' && c != '\\' {
				i++
				continue
			}
			b.WriteString(s[st:i])
			switch c {
			case '"', '\\':
				b.WriteByte('\\')
				b.WriteByte(c)
			case '\n':
				b.WriteString("\\n")
			case '\r':
				b.WriteString("\\r")
			case '\t':
				b.WriteString("\\t")
			case '\b':
				b.WriteString("\\b")
			case '\f':
				b.WriteString("\\f")
			default:
				fmt.Fprintf(b, "\\u%04x", c)
			}
			i++
			st = i
			continue
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		if w.o.ascii {
			b.WriteString(s[st:i])
			if r >= 0x10000 {
				h, l := utf16.EncodeRune(r)
				fmt.Fprintf(b, "\\u%04x\\u%04x", h, l)
			} else {
				fmt.Fprintf(b, "\\u%04x", r)
			}
			st = i + n
		}
		i += n
	}
	b.WriteString(s[st:])
	b.WriteByte('"')
}

func (w *jsonWriter) newline(depth int) {
	if w.o.pretty {
		w.b.WriteByte('\n')
		for range depth {
			w.b.WriteString(w.o.indent)
		}
	}
}

func (w *jsonWriter) float(f float64) (string, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		if !w.o.allowNaN {
			return "", w.vm.raise(excValueError, "Out of range float values are not JSON compliant: %s", floatRepr(f))
		}
		switch {
		case math.IsNaN(f):
			return "NaN", nil
		case f > 0:
			return "Infinity", nil
		}
		return "-Infinity", nil
	}
	return floatRepr(f), nil
}

func (w *jsonWriter) enter(o Object) error {
	if err := w.vm.enter(); err != nil {
		return err
	}
	for _, x := range w.on {
		if x == o {
			w.vm.leave()
			return w.vm.raise(excValueError, "Circular reference detected")
		}
	}
	w.on = append(w.on, o)
	return nil
}
func (w *jsonWriter) leave() { w.on = w.on[:len(w.on)-1]; w.vm.leave() }

func (w *jsonWriter) value(v Value, depth int) error {
	vm := w.vm
	if err := vm.tick(); err != nil {
		return err
	}
	if w.b.Len() > 4096 {
		if err := vm.reserve(int64(2 * w.b.Len())); err != nil {
			return err
		}
	}
	v = unwrapEnum(v)
	seq := func(o Object, items []Value) error {
		if len(items) == 0 {
			w.b.WriteString("[]")
			return nil
		}
		if err := w.enter(o); err != nil {
			return err
		}
		defer w.leave()
		w.b.WriteByte('[')
		for i, x := range items {
			if i > 0 {
				w.b.WriteString(w.o.itemSep)
			}
			w.newline(depth + 1)
			if err := w.value(x, depth+1); err != nil {
				return err
			}
		}
		w.newline(depth)
		w.b.WriteByte(']')
		return nil
	}
	switch o := v.ref.(type) {
	case *noneTag:
		w.b.WriteString("null")
	case *boolTag:
		w.b.WriteString(strconv.FormatBool(v.n != 0))
	case *intTag:
		w.b.WriteString(strconv.FormatInt(int64(v.n), 10))
	case *BigInt:
		s, err := vm.intString(o.i)
		if err != nil {
			return err
		}
		w.b.WriteString(s)
	case *floatTag:
		s, err := w.float(v.f())
		if err != nil {
			return err
		}
		w.b.WriteString(s)
	case *Str:
		vm.work(len(o.s) / 64)
		w.str(o.s)
	case *List:
		return seq(o, o.items)
	case *Tuple:
		return seq(o, o.items)
	case *Dict:
		if o.live == 0 {
			w.b.WriteString("{}")
			return nil
		}
		if err := w.enter(o); err != nil {
			return err
		}
		defer w.leave()
		ents := make([]entry, 0, o.live)
		for _, e := range o.ents {
			if e.k.ref != nil {
				ents = append(ents, e)
			}
		}
		if w.o.sort {
			keys := make([]Value, len(ents))
			at := map[Value]int{}
			for i, e := range ents {
				keys[i] = e.k
				at[e.k] = i
			}
			ks, err := vm.sort(keys, Value{}, false)
			if err != nil {
				return err
			}
			out := make([]entry, len(ks))
			for i, k := range ks {
				out[i] = ents[at[k]]
			}
			ents = out
		}
		w.b.WriteByte('{')
		first := true
		for _, e := range ents {
			var k string
			key := unwrapEnum(e.k)
			switch x := key.ref.(type) {
			case *Str:
				k = x.s
			case *noneTag:
				k = "null"
			case *boolTag:
				k = strconv.FormatBool(key.n != 0)
			case *floatTag:
				s, err := w.float(key.f())
				if err != nil {
					return err
				}
				k = s
			case *intTag, *BigInt:
				s, err := vm.repr(key)
				if err != nil {
					return err
				}
				k = s
			default:
				if w.o.skip {
					continue
				}
				return vm.raise(excTypeError, "keys must be str, int, float, bool or None, not %s", typeName(e.k))
			}
			if !first {
				w.b.WriteString(w.o.itemSep)
			}
			first = false
			w.newline(depth + 1)
			w.str(k)
			w.b.WriteString(w.o.keySep)
			if err := w.value(e.v, depth+1); err != nil {
				return err
			}
		}
		if !first {
			w.newline(depth)
		}
		w.b.WriteByte('}')
	default:
		if w.o.def.ref != nil && !w.o.def.isNone() {
			if err := w.enter(v.ref); err != nil {
				return err
			}
			defer w.leave()
			x, err := vm.callArgs(w.o.def, v)
			if err != nil {
				return err
			}
			return w.value(x, depth)
		}
		return vm.raise(excTypeError, "Object of type %s is not JSON serializable", typeName(v))
	}
	return nil
}

type jsonReader struct {
	vm    *VM
	s     string
	i     int
	hooks params // object_hook, parse_float, parse_int, parse_constant, object_pairs_hook
	keys  map[string]Value
}

func (r *jsonReader) fail(msg string, pos int) error {
	vm := r.vm
	line := strings.Count(r.s[:pos], "\n") + 1
	col := utf8.RuneCountInString(r.s[strings.LastIndexByte(r.s[:pos], '\n')+1:pos]) + 1
	p := utf8.RuneCountInString(r.s[:pos])
	e := vm.raise(excJSONDecode, "%s: line %d column %d (char %d)", msg, line, col, p).(*PyError)
	vm.setSlot(e.exc, "msg", vm.str(msg))
	vm.setSlot(e.exc, "doc", vm.str(r.s))
	vm.setSlot(e.exc, "pos", Int(int64(p)))
	vm.setSlot(e.exc, "lineno", Int(int64(line)))
	vm.setSlot(e.exc, "colno", Int(int64(col)))
	return e
}

func (r *jsonReader) ws() {
	for r.i < len(r.s) {
		switch r.s[r.i] {
		case ' ', '\t', '\n', '\r':
			r.i++
		default:
			return
		}
	}
}

func (r *jsonReader) str() (string, error) {
	st := r.i
	r.i++
	j := r.i
	for j < len(r.s) && r.s[j] != '"' && r.s[j] != '\\' && r.s[j] >= 32 {
		j++
	}
	if j < len(r.s) && r.s[j] == '"' {
		s := r.s[r.i:j]
		r.i = j + 1
		return s, nil
	}
	var b strings.Builder
	for {
		if r.i >= len(r.s) {
			return "", r.fail("Unterminated string starting at", st)
		}
		c := r.s[r.i]
		switch {
		case c == '"':
			r.i++
			return b.String(), nil
		case c < 32:
			return "", r.fail("Invalid control character at", r.i)
		case c != '\\':
			b.WriteByte(c)
			r.i++
			continue
		}
		r.i++
		if r.i >= len(r.s) {
			return "", r.fail("Unterminated string starting at", st)
		}
		switch c = r.s[r.i]; c {
		case '"', '\\', '/':
			b.WriteByte(c)
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'u':
			hex := func(at int) (rune, bool) {
				if at+4 > len(r.s) {
					return 0, false
				}
				v, err := strconv.ParseUint(r.s[at:at+4], 16, 32)
				return rune(v), err == nil
			}
			v, ok := hex(r.i + 1)
			if !ok {
				return "", r.fail("Invalid \\uXXXX escape", r.i)
			}
			r.i += 4
			if utf16.IsSurrogate(v) && r.i+2 < len(r.s) && r.s[r.i+1] == '\\' && r.s[r.i+2] == 'u' {
				if w, ok := hex(r.i + 3); ok {
					if d := utf16.DecodeRune(v, w); d != utf8.RuneError {
						v = d
						r.i += 6
					}
				}
			}
			b.WriteRune(v)
		default:
			return "", r.fail("Invalid \\escape", r.i-1)
		}
		r.i++
	}
}

func (r *jsonReader) hook(i int, v Value) (Value, error) {
	if r.hooks[i].ref == nil || r.hooks[i].isNone() {
		return v, nil
	}
	return r.vm.callArgs(r.hooks[i], v)
}

func (r *jsonReader) value() (Value, error) {
	vm := r.vm
	if err := vm.tick(); err != nil {
		return None, err
	}
	if r.i >= len(r.s) {
		return None, r.fail("Expecting value", r.i)
	}
	lit := func(s string, v Value) (Value, bool) {
		if strings.HasPrefix(r.s[r.i:], s) {
			r.i += len(s)
			return v, true
		}
		return v, false
	}
	switch c := r.s[r.i]; c {
	case '"':
		s, err := r.str()
		if err != nil {
			return None, err
		}
		return vm.sub(s), nil
	case '{', '[':
		if err := vm.enter(); err != nil {
			return None, err
		}
		defer vm.leave()
		if c == '[' {
			return r.array()
		}
		return r.object()
	case 'n':
		if v, ok := lit("null", None); ok {
			return v, nil
		}
	case 't':
		if v, ok := lit("true", True); ok {
			return v, nil
		}
	case 'f':
		if v, ok := lit("false", False); ok {
			return v, nil
		}
	case 'N', 'I', '-':
		for _, k := range []struct {
			s string
			f float64
		}{{"NaN", math.NaN()}, {"Infinity", math.Inf(1)}, {"-Infinity", math.Inf(-1)}} {
			if _, ok := lit(k.s, None); ok {
				if r.hooks[3].ref != nil && !r.hooks[3].isNone() {
					return vm.callArgs(r.hooks[3], vm.str(k.s))
				}
				return Float(k.f), nil
			}
		}
	}
	// number
	st, i := r.i, r.i
	digits := func() bool {
		k := i
		for i < len(r.s) && isDigit(r.s[i]) {
			i++
		}
		return i > k
	}
	if i < len(r.s) && r.s[i] == '-' {
		i++
	}
	if i < len(r.s) && r.s[i] == '0' {
		i++
	} else if !digits() {
		return None, r.fail("Expecting value", st)
	}
	isF := false
	if k := i; k < len(r.s) && r.s[k] == '.' {
		i++
		if digits() {
			isF = true
		} else {
			i = k
		}
	}
	if k := i; k < len(r.s) && r.s[k]|32 == 'e' {
		i++
		if i < len(r.s) && (r.s[i] == '+' || r.s[i] == '-') {
			i++
		}
		if digits() {
			isF = true
		} else {
			i = k
		}
	}
	r.i = i
	n := r.s[st:i]
	if isF {
		if r.hooks[1].ref != nil && !r.hooks[1].isNone() {
			return vm.callArgs(r.hooks[1], vm.sub(n))
		}
		f, _ := strconv.ParseFloat(n, 64)
		return Float(f), nil
	}
	if r.hooks[2].ref != nil && !r.hooks[2].isNone() {
		return vm.callArgs(r.hooks[2], vm.sub(n))
	}
	if x, err := strconv.ParseInt(n, 10, 64); err == nil {
		return Int(x), nil
	}
	if len(n) > maxDigits {
		return None, vm.raise(excValueError, "Exceeds the limit (%d digits) for integer string conversion: value has %d digits; use sys.set_int_max_str_digits() to increase the limit", maxDigits, len(strings.TrimPrefix(n, "-")))
	}
	b, _ := new(big.Int).SetString(n, 10)
	return vm.bigInt(b), nil
}

func (r *jsonReader) array() (Value, error) {
	vm := r.vm
	l := vm.list(nil).ref.(*List)
	defer vm.pin(obj(l))()
	r.i++
	r.ws()
	if r.i < len(r.s) && r.s[r.i] == ']' {
		r.i++
		return obj(l), nil
	}
	for {
		v, err := r.value()
		if err != nil {
			return None, err
		}
		if err := vm.push(l, v); err != nil {
			return None, err
		}
		r.ws()
		if r.i < len(r.s) && r.s[r.i] == ']' {
			r.i++
			return obj(l), nil
		}
		if r.i >= len(r.s) || r.s[r.i] != ',' {
			return None, r.fail("Expecting ',' delimiter", r.i)
		}
		comma := r.i
		r.i++
		r.ws()
		if r.i < len(r.s) && r.s[r.i] == ']' {
			return None, r.fail("Illegal trailing comma before end of array", comma)
		}
	}
}

func (r *jsonReader) object() (Value, error) {
	vm := r.vm
	d := vm.dict()
	defer vm.pin(obj(d))()
	pairsHook := r.hooks[4].ref != nil && !r.hooks[4].isNone()
	var pairs *List
	if pairsHook {
		pairs = vm.list(nil).ref.(*List)
		defer vm.pin(obj(pairs))()
	}
	done := func() (Value, error) {
		if pairsHook {
			return vm.callArgs(r.hooks[4], obj(pairs))
		}
		return r.hook(0, obj(d))
	}
	r.i++
	r.ws()
	if r.i < len(r.s) && r.s[r.i] == '}' {
		r.i++
		return done()
	}
	for {
		if r.i >= len(r.s) || r.s[r.i] != '"' {
			return None, r.fail("Expecting property name enclosed in double quotes", r.i)
		}
		s, err := r.str()
		if err != nil {
			return None, err
		}
		k, ok := r.keys[s] // share repeated keys
		if !ok {
			k = vm.sub(s)
			if len(r.keys) < 1000 {
				r.keys[k.ref.(*Str).s] = k
			}
		}
		r.ws()
		if r.i >= len(r.s) || r.s[r.i] != ':' {
			return None, r.fail("Expecting ':' delimiter", r.i)
		}
		r.i++
		r.ws()
		v, err := r.value()
		if err != nil {
			return None, err
		}
		if pairsHook {
			err = vm.push(pairs, vm.tupleOf(k, v))
		} else {
			err = d.set(vm, k, v)
		}
		if err != nil {
			return None, err
		}
		r.ws()
		if r.i < len(r.s) && r.s[r.i] == '}' {
			r.i++
			return done()
		}
		if r.i >= len(r.s) || r.s[r.i] != ',' {
			return None, r.fail("Expecting ',' delimiter", r.i)
		}
		comma := r.i
		r.i++
		r.ws()
		if r.i < len(r.s) && r.s[r.i] == '}' {
			return None, r.fail("Illegal trailing comma before end of object", comma)
		}
	}
}

func init() {
	fns := map[string]NativeFn{
		"dumps": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p [12]Value
			names := []string{"obj", "skipkeys", "ensure_ascii", "check_circular", "allow_nan", "cls", "indent", "separators", "default", "sort_keys"}
			if len(a) != 1 {
				if len(a) > 1 {
					return None, vm.raise(excTypeError, "dumps() takes 1 positional argument but %d were given", len(a))
				}
				if len(kw.names) == 0 {
					return None, vm.raise(excTypeError, "dumps() missing 1 required positional argument: 'obj'")
				}
			}
			copy(p[:], a)
			for i, n := range kw.names {
				j := indexStr(names, n)
				if j < 0 {
					return None, vm.raise(excTypeError, "JSONEncoder.__init__() got an unexpected keyword argument '%s'", n)
				}
				p[j] = kw.vals[i]
			}
			if p[5].ref != nil && !p[5].isNone() {
				return None, vm.raise(excNotImplemented, "json.dumps(cls=...) is not supported, use default=")
			}
			flag := func(i int, def bool) bool {
				if p[i].ref == nil {
					return def
				}
				t, _ := vm.truth(p[i])
				return t
			}
			o := jsonOpts{ascii: flag(2, true), allowNaN: flag(4, true), skip: flag(1, false), sort: flag(9, false), itemSep: ", ", keySep: ": ", def: p[8]}
			if p[6].ref != nil && !p[6].isNone() {
				o.pretty = true
				o.itemSep = ","
				if s, ok := p[6].ref.(*Str); ok {
					o.indent = s.s
				} else {
					n, err := vm.index(p[6], "")
					if err != nil {
						return None, err
					}
					if n > 1000 {
						return None, vm.raise(excValueError, "indent too large")
					}
					o.indent = strings.Repeat(" ", max(n, 0))
				}
			}
			if p[7].ref != nil && !p[7].isNone() {
				t, err := vm.items(p[7])
				if err != nil {
					return None, err
				}
				if len(t) != 2 {
					return None, vm.raise(excValueError, "separators must be a tuple of 2 strings")
				}
				if o.itemSep, err = vm.strArg(t[0], "separators"); err != nil {
					return None, err
				}
				if o.keySep, err = vm.strArg(t[1], "separators"); err != nil {
					return None, err
				}
			}
			w := &jsonWriter{vm: vm, o: o}
			if err := w.value(p[0], 0); err != nil {
				return None, err
			}
			return vm.str(w.b.String()), nil
		},
		"loads": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("loads", a, kw, &p, 1, "s", "*", "object_hook", "parse_float", "parse_int", "parse_constant", "object_pairs_hook", "cls"); err != nil {
				return None, err
			}
			r := &jsonReader{vm: vm, keys: map[string]Value{}}
			copy(r.hooks[:], p[1:])
			switch s := p[0].ref.(type) {
			case *Str:
				r.s = s.s
			case *Bytes:
				r.s = strings.ToValidUTF8(string(s.b), "\uFFFD")
			default:
				return None, vm.raise(excTypeError, "the JSON object must be str, bytes or bytearray, not %s", typeName(p[0]))
			}
			if strings.HasPrefix(r.s, "\uFEFF") {
				return None, r.fail("Unexpected UTF-8 BOM (decode using utf-8-sig)", 0)
			}
			vm.work(len(r.s) / 32)
			r.ws()
			v, err := r.value()
			if err != nil {
				return None, err
			}
			r.ws()
			if r.i < len(r.s) {
				return None, r.fail("Extra data", r.i)
			}
			return v, nil
		},
	}
	// With the file-like objects of the io module.
	loads, dumps := fns["loads"], fns["dumps"]
	fns["load"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) != 1 {
			return None, vm.raise(excTypeError, "load() takes 1 positional argument but %d were given", len(a))
		}
		f, err := vm.getAttr(a[0], "read")
		if err != nil {
			return None, err
		}
		s, err := vm.callArgs(f)
		if err != nil {
			return None, err
		}
		return loads(vm, []Value{s}, kw)
	}
	fns["dump"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) != 2 {
			return None, vm.raise(excTypeError, "dump() takes 2 positional arguments but %d were given", len(a))
		}
		s, err := dumps(vm, a[:1], kw)
		if err != nil {
			return None, err
		}
		f, err := vm.getAttr(a[1], "write")
		if err != nil {
			return None, err
		}
		_, err = vm.callArgs(f, s)
		return None, err
	}
	shared("json", fns, map[string]Value{"JSONDecodeError": obj(excJSONDecode)})
}
