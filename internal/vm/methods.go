package vm

import (
	"encoding/hex"
	"math"
	"math/big"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mind-vm/gpy/internal/syntax"
)

func isSpace(r rune) bool { return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f }

type strFn func(vm *VM, s string, a []Value, kw KW) (Value, error)

func strMethods(ms map[string]strFn) map[string]NativeFn {
	out := map[string]NativeFn{}
	for n, f := range ms {
		out[n] = func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) == 0 {
				return None, vm.raise(excTypeError, "unbound method str.%s() needs an argument", n)
			}
			s, ok := unwrapEnum(a[0]).ref.(*Str)
			if !ok {
				return None, vm.raise(excTypeError, "descriptor '%s' for 'str' objects doesn't apply to a '%s' object", n, typeName(a[0]))
			}
			if len(s.s) > 256 {
				if err := vm.workCheck(len(s.s) / 128); err != nil {
					return None, err
				}
			}
			return f(vm, s.s, a[1:], kw)
		}
	}
	return out
}

func (vm *VM) optStr(v Value, def, fn string) (string, error) {
	if v.ref == nil || v.isNone() {
		return def, nil
	}
	s, ok := v.ref.(*Str)
	if !ok {
		return "", vm.raise(excTypeError, "%s arg must be None or str", fn)
	}
	return s.s, nil
}

func (vm *VM) optInt(v Value, def int) (int, error) {
	if v.ref == nil || v.isNone() {
		return def, nil
	}
	if b, ok := v.ref.(*BigInt); ok {
		return b.i.Sign() * (maxInt / 4), nil
	}
	return vm.index(v, "")
}

// window applies optional start/end arguments; off is the code point offset
// of the returned part.
func (vm *VM) window(s string, lo, hi Value) (part string, off int, ok bool, err error) {
	if (lo.ref == nil || lo.isNone()) && (hi.ref == nil || hi.isNone()) {
		return s, 0, true, nil
	}
	n := utf8.RuneCountInString(s)
	a, err := vm.optInt(lo, 0)
	if err != nil {
		return "", 0, false, err
	}
	b, err := vm.optInt(hi, n)
	if err != nil {
		return "", 0, false, err
	}
	if a < 0 {
		a = max(a+n, 0)
	}
	if b < 0 {
		b = max(b+n, 0)
	}
	b = min(b, n)
	if a > b {
		return "", a, false, nil
	}
	i := vm.byteOffset(s, a)
	j := i + vm.byteOffset(s[i:], b-a)
	return s[i:j], a, true, nil
}

func finder(name string, last, must bool) strFn {
	return func(vm *VM, s string, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse(name, a, kw, &p, 1, "sub", "start", "end", "/"); err != nil {
			return None, err
		}
		sub, err := vm.strArg(p[0], name+"()")
		if err != nil {
			return None, err
		}
		w, off, ok, err := vm.window(s, p[1], p[2])
		if err != nil {
			return None, err
		}
		i := -1
		if ok {
			if last {
				i = strings.LastIndex(w, sub)
			} else {
				i = strings.Index(w, sub)
			}
		}
		if i < 0 {
			if must {
				return None, vm.raise(excValueError, "substring not found")
			}
			return Int(-1), nil
		}
		return Int(int64(off + utf8.RuneCountInString(w[:i]))), nil
	}
}

func affix(name string, test func(s, x string) bool) strFn {
	return func(vm *VM, s string, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse(name, a, kw, &p, 1, "prefix", "start", "end", "/"); err != nil {
			return None, err
		}
		w, _, ok, err := vm.window(s, p[1], p[2])
		if err != nil {
			return None, err
		}
		if t, is := p[0].ref.(*Tuple); is {
			for _, x := range t.items {
				y, err := vm.strArg(x, name+" tuple elements")
				if err != nil {
					return None, err
				}
				if ok && test(w, y) {
					return True, nil
				}
			}
			return False, nil
		}
		x, isStr := p[0].ref.(*Str)
		if !isStr {
			return None, vm.raise(excTypeError, "%s first arg must be str or a tuple of str, not %s", name, typeName(p[0]))
		}
		return Bool(ok && test(w, x.s)), nil
	}
}

func strip(name string, l, r bool) strFn {
	return func(vm *VM, s string, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse(name, a, kw, &p, 0, "chars", "/"); err != nil {
			return None, err
		}
		cut, err := vm.optStr(p[0], "", name)
		if err != nil {
			return None, err
		}
		in := isSpace
		if p[0].ref != nil && !p[0].isNone() {
			in = func(r rune) bool { return strings.ContainsRune(cut, r) }
			if len(cut) > 64 {
				set := map[rune]bool{}
				for _, r := range cut {
					set[r] = true
				}
				in = func(r rune) bool { return set[r] }
			}
			vm.work((len(cut) + len(s)) / 16)
		}
		t := s
		if l {
			t = strings.TrimLeftFunc(t, in)
		}
		if r {
			t = strings.TrimRightFunc(t, in)
		}
		if len(t) == len(s) {
			return vm.str(s), nil
		}
		return vm.sub(t), nil
	}
}

func mapStr(name string, f func(string) string) strFn {
	return func(vm *VM, s string, a []Value, kw KW) (Value, error) {
		if len(a)+len(kw.names) > 0 {
			return None, vm.raise(excTypeError, "str.%s() takes no arguments (%d given)", name, len(a)+len(kw.names))
		}
		return vm.str(f(s)), nil
	}
}

func test(name string, empty bool, f func(rune) bool) strFn {
	return func(vm *VM, s string, a []Value, kw KW) (Value, error) {
		if len(a) > 0 {
			return None, vm.raise(excTypeError, "str.%s() takes no arguments (%d given)", name, len(a))
		}
		for _, r := range s {
			if !f(r) {
				return False, nil
			}
		}
		return Bool(s != "" || empty), nil
	}
}

func cased(name string, want func(rune) bool, not func(rune) bool) strFn {
	return func(vm *VM, s string, a []Value, kw KW) (Value, error) {
		ok := false
		for _, r := range s {
			if not(r) || unicode.IsTitle(r) {
				return False, nil
			}
			ok = ok || want(r)
		}
		return Bool(ok), nil
	}
}

func padder(name string, al byte) strFn {
	return func(vm *VM, s string, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse(name, a, kw, &p, 1, "width", "fillchar", "/"); err != nil {
			return None, err
		}
		w, err := vm.index(p[0], "")
		if err != nil {
			return None, err
		}
		f := fspec{fill: ' ', width: w, align: al}
		if p[1].ref != nil {
			c, ok := p[1].ref.(*Str)
			if !ok || c.length() != 1 {
				return None, vm.raise(excTypeError, "The fill character must be exactly one character long")
			}
			f.fill, _ = utf8.DecodeRuneInString(c.s)
		}
		if al == '^' {
			// str.center puts the extra space differently from format().
			n := utf8.RuneCountInString(s)
			if k := w - n; k > 0 {
				if err := vm.reserve(int64(4 * k)); err != nil {
					return None, err
				}
				l := k/2 + k&w&1
				return vm.str(strings.Repeat(string(f.fill), l) + s + strings.Repeat(string(f.fill), k-l)), nil
			}
			return vm.str(s), nil
		}
		r, err := vm.pad(s, f, al)
		return vm.str(r), err
	}
}

func (vm *VM) splitList(parts []string) (Value, error) {
	if err := vm.reserve(int64(80 * len(parts))); err != nil {
		return None, err
	}
	out := make([]Value, len(parts))
	for i, p := range parts {
		out[i] = vm.sub(p)
	}
	return vm.list(out), nil
}

func (vm *VM) split(s string, a []Value, kw KW, right bool) (Value, error) {
	var p params
	name := "split"
	if right {
		name = "rsplit"
	}
	if err := vm.parse(name, a, kw, &p, 0, "sep", "maxsplit"); err != nil {
		return None, err
	}
	limit, err := vm.optInt(p[1], -1)
	if err != nil {
		return None, err
	}
	if p[0].ref == nil || p[0].isNone() {
		var parts []string
		if right && limit >= 0 {
			t := strings.TrimRightFunc(s, isSpace)
			for t != "" {
				if len(parts) == limit {
					parts = append(parts, t)
					break
				}
				i := strings.LastIndexFunc(t, isSpace)
				if i < 0 {
					parts = append(parts, t)
					break
				}
				_, n := utf8.DecodeRuneInString(t[i:])
				parts = append(parts, t[i+n:])
				t = strings.TrimRightFunc(t[:i], isSpace)
				if err := vm.more(parts); err != nil {
					return None, err
				}
			}
			for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
				parts[i], parts[j] = parts[j], parts[i]
			}
			return vm.splitList(parts)
		}
		t := strings.TrimLeftFunc(s, isSpace)
		for t != "" {
			if limit >= 0 && len(parts) == limit {
				parts = append(parts, t)
				break
			}
			i := strings.IndexFunc(t, isSpace)
			if i < 0 {
				parts = append(parts, t)
				break
			}
			parts = append(parts, t[:i])
			t = strings.TrimLeftFunc(t[i:], isSpace)
			if err := vm.more(parts); err != nil {
				return None, err
			}
		}
		return vm.splitList(parts)
	}
	sep, ok := p[0].ref.(*Str)
	if !ok {
		return None, vm.raise(excTypeError, "must be str or None, not %s", typeName(p[0]))
	}
	if sep.s == "" {
		return None, vm.raise(excValueError, "empty separator")
	}
	if right && limit >= 0 {
		var parts []string
		t := s
		for len(parts) < limit {
			i := strings.LastIndex(t, sep.s)
			if i < 0 {
				break
			}
			parts = append(parts, t[i+len(sep.s):])
			t = t[:i]
			if err := vm.more(parts); err != nil {
				return None, err
			}
		}
		parts = append(parts, t)
		for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
			parts[i], parts[j] = parts[j], parts[i]
		}
		return vm.splitList(parts)
	}
	n := strings.Count(s, sep.s)
	if limit >= 0 {
		n = min(n, limit)
	}
	if err := vm.reserve(int64(80 * (n + 1))); err != nil {
		return None, err
	}
	if limit >= 0 {
		return vm.splitList(strings.SplitN(s, sep.s, limit+1))
	}
	return vm.splitList(strings.Split(s, sep.s))
}

// more checks the limits while a text is split into many parts.
func (vm *VM) more(parts []string) error {
	if len(parts)%1024 != 0 {
		return nil
	}
	if err := vm.workCheck(64); err != nil {
		return err
	}
	return vm.reserve(int64(96 * len(parts))) // the parts and the list of them
}

func (vm *VM) splitLines(s string, keep bool) ([]string, error) {
	var out []string
	st := 0
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		e := i + n
		switch r {
		case '\r':
			if e < len(s) && s[e] == '\n' {
				e++
			}
		case '\n', '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
		default:
			i = e
			continue
		}
		if keep {
			out = append(out, s[st:e])
		} else {
			out = append(out, s[st:i])
		}
		if err := vm.more(out); err != nil {
			return nil, err
		}
		st, i = e, e
	}
	if st < len(s) {
		out = append(out, s[st:])
	}
	return out, nil
}

func titleCase(s string) string {
	var b strings.Builder
	prev := false
	for _, r := range s {
		if unicode.IsLetter(r) {
			if prev {
				b.WriteRune(unicode.ToLower(r))
			} else {
				b.WriteRune(unicode.ToTitle(r))
			}
			prev = true
		} else {
			b.WriteRune(r)
			prev = false
		}
	}
	return b.String()
}

func upperStr(s string) string { return strings.ReplaceAll(strings.ToUpper(s), "ß", "SS") }

func capitalize(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	h := string(unicode.ToTitle(r))
	if r == 'ß' {
		h = "Ss"
	}
	return h + strings.ToLower(s[n:])
}

func (vm *VM) replace(s string, a []Value, kw KW) (Value, error) {
	var p params
	if err := vm.parse("replace", a, kw, &p, 2, "old", "new", "/", "count"); err != nil {
		return None, err
	}
	old, ok1 := p[0].ref.(*Str)
	nw, ok2 := p[1].ref.(*Str)
	if !ok1 || !ok2 {
		i := 1
		if ok1 {
			i = 2
		}
		return None, vm.raise(excTypeError, "replace() argument %d must be str, not %s", i, typeName(p[i-1]))
	}
	n, err := vm.optInt(p[2], -1)
	if err != nil {
		return None, err
	}
	c := strings.Count(s, old.s)
	if n >= 0 {
		c = min(c, n)
	}
	if err := vm.reserve(int64(len(s)) + int64(c)*int64(len(nw.s)-len(old.s))); err != nil && c > 0 {
		if len(nw.s) > len(old.s) {
			return None, err
		}
	}
	if c == 0 {
		return vm.str(s), nil
	}
	return vm.str(strings.Replace(s, old.s, nw.s, n)), nil
}

func (vm *VM) join(sep string, v Value) (Value, error) {
	items, err := vm.items(v)
	if err != nil {
		if vm.isExc(err, excTypeError) && !vm.iterable(v) {
			return None, vm.raise(excTypeError, "can only join an iterable")
		}
		return None, err
	}
	n := 0
	for i, x := range items {
		s, ok := unwrapEnum(x).ref.(*Str)
		if !ok {
			return None, vm.raise(excTypeError, "sequence item %d: expected str instance, %s found", i, typeName(x))
		}
		n += len(s.s) + len(sep)
	}
	if err := vm.reserve(int64(n)); err != nil {
		return None, err
	}
	if err := vm.workCheck(len(items)/16 + n/256); err != nil {
		return None, err
	}
	var b strings.Builder
	b.Grow(n)
	for i, x := range items {
		if i > 0 {
			b.WriteString(sep)
		}
		b.WriteString(unwrapEnum(x).ref.(*Str).s)
	}
	return vm.str(b.String()), nil
}

func (vm *VM) encode(s string, enc, errs Value) (Value, error) {
	e, err := vm.optStr(enc, "utf-8", "encode")
	if err != nil {
		return None, err
	}
	mode, err := vm.optStr(errs, "strict", "encode")
	if err != nil {
		return None, err
	}
	if err := vm.reserve(int64(len(s))); err != nil {
		return None, err
	}
	limit := rune(0)
	switch normEnc(e) {
	case "utf8":
		return vm.bytes([]byte(s)), nil
	case "ascii":
		limit = 128
	case "latin1":
		limit = 256
	default:
		return None, vm.raise(excLookupError, "unknown encoding: %s", e)
	}
	var b []byte
	i := 0
	for _, r := range s {
		switch {
		case r < limit:
			b = append(b, byte(r))
		case mode == "ignore":
		case mode == "replace":
			b = append(b, '?')
		default:
			return None, vm.raise(excUnicodeEncode, "'%s' codec can't encode character '%s' in position %d: ordinal not in range(%d)", e, strings.Trim(quoteStr(asciiRepr(string(r))), "'"), i, limit)
		}
		i++
	}
	return vm.bytes(b), nil
}

func normEnc(e string) string {
	e = strings.ToLower(strings.NewReplacer("-", "", "_", "", " ", "").Replace(e))
	switch e {
	case "usascii":
		return "ascii"
	case "iso88591", "l1":
		return "latin1"
	}
	return e
}

func (vm *VM) decode(b []byte, enc, errs Value) (Value, error) {
	e, err := vm.optStr(enc, "utf-8", "decode")
	if err != nil {
		return None, err
	}
	mode, err := vm.optStr(errs, "strict", "decode")
	if err != nil {
		return None, err
	}
	if err := vm.reserve(int64(2 * len(b))); err != nil {
		return None, err
	}
	switch normEnc(e) {
	case "utf8":
		s := string(b)
		if utf8.ValidString(s) {
			return vm.str(s), nil
		}
		switch mode {
		case "ignore":
			return vm.str(strings.ToValidUTF8(s, "")), nil
		case "replace":
			var o strings.Builder
			for _, r := range s {
				o.WriteRune(r)
			}
			return vm.str(o.String()), nil
		}
		for i := 0; i < len(b); {
			r, n := utf8.DecodeRune(b[i:])
			if r == utf8.RuneError && n == 1 {
				return None, vm.raise(excUnicodeDecode, "'utf-8' codec can't decode byte 0x%02x in position %d: invalid start byte", b[i], i)
			}
			i += n
		}
	case "ascii", "latin1":
		var o strings.Builder
		for i, c := range b {
			if c >= 128 && normEnc(e) == "ascii" {
				if mode == "ignore" {
					continue
				}
				if mode == "replace" {
					o.WriteRune(utf8.RuneError)
					continue
				}
				return None, vm.raise(excUnicodeDecode, "'ascii' codec can't decode byte 0x%02x in position %d: ordinal not in range(128)", c, i)
			}
			o.WriteRune(rune(c))
		}
		return vm.str(o.String()), nil
	}
	return None, vm.raise(excLookupError, "unknown encoding: %s", e)
}

func init() {
	def(clsStr, strMethods(map[string]strFn{
		"find": finder("find", false, false), "rfind": finder("rfind", true, false),
		"index": finder("index", false, true), "rindex": finder("rindex", true, true),
		"startswith": affix("startswith", strings.HasPrefix), "endswith": affix("endswith", strings.HasSuffix),
		"strip": strip("strip", true, true), "lstrip": strip("lstrip", true, false), "rstrip": strip("rstrip", false, true),
		"upper": mapStr("upper", upperStr), "lower": mapStr("lower", strings.ToLower),
		"casefold": mapStr("casefold", func(s string) string { return strings.ReplaceAll(strings.ToLower(s), "ß", "ss") }),
		"title":    mapStr("title", titleCase), "capitalize": mapStr("capitalize", capitalize),
		"swapcase": mapStr("swapcase", func(s string) string {
			return strings.Map(func(r rune) rune {
				if unicode.IsUpper(r) {
					return unicode.ToLower(r)
				}
				return unicode.ToUpper(r)
			}, s)
		}),
		"isalpha": test("isalpha", false, unicode.IsLetter),
		"isalnum": test("isalnum", false, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }),
		"isdigit": test("isdigit", false, func(r rune) bool {
			return unicode.IsDigit(r) || strings.ContainsRune("²³¹⁰⁴⁵⁶⁷⁸⁹₀₁₂₃₄₅₆₇₈₉", r)
		}),
		"isdecimal": test("isdecimal", false, unicode.IsDigit), "isnumeric": test("isnumeric", false, unicode.IsNumber),
		"isspace": test("isspace", false, isSpace), "isascii": test("isascii", true, func(r rune) bool { return r < 128 }),
		"isprintable": test("isprintable", true, unicode.IsPrint),
		"isupper":     cased("isupper", unicode.IsUpper, unicode.IsLower), "islower": cased("islower", unicode.IsLower, unicode.IsUpper),
		"istitle": func(vm *VM, s string, a []Value, kw KW) (Value, error) {
			has := strings.IndexFunc(s, unicode.IsLetter) >= 0
			return Bool(has && titleCase(s) == s), nil
		},
		"isidentifier": func(vm *VM, s string, a []Value, kw KW) (Value, error) { return Bool(isIdent(s)), nil },
		"ljust":        padder("ljust", '<'), "rjust": padder("rjust", '>'), "center": padder("center", '^'),
		"zfill": func(vm *VM, s string, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("zfill", a, kw, &p, 1, "width", "/"); err != nil {
				return None, err
			}
			w, err := vm.index(p[0], "")
			if err != nil {
				return None, err
			}
			sign := ""
			if s != "" && (s[0] == '+' || s[0] == '-') {
				sign, s = s[:1], s[1:]
			}
			r, err := vm.pad(s, fspec{fill: '0', align: '>', width: w - len(sign)}, '>')
			return vm.str(sign + r), err
		},
		"split":  func(vm *VM, s string, a []Value, kw KW) (Value, error) { return vm.split(s, a, kw, false) },
		"rsplit": func(vm *VM, s string, a []Value, kw KW) (Value, error) { return vm.split(s, a, kw, true) },
		"splitlines": func(vm *VM, s string, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("splitlines", a, kw, &p, 0, "keepends"); err != nil {
				return None, err
			}
			keep := false
			if p[0].ref != nil {
				keep, _ = vm.truth(p[0])
			}
			l, err := vm.splitLines(s, keep)
			if err != nil {
				return None, err
			}
			return vm.splitList(l)
		},
		"partition": func(vm *VM, s string, a []Value, kw KW) (Value, error) { return vm.partition(s, a, kw, false) },
		"rpartition": func(vm *VM, s string, a []Value, kw KW) (Value, error) {
			return vm.partition(s, a, kw, true)
		},
		"join": func(vm *VM, s string, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("str.join", a, kw, &p, 1, "iterable", "/"); err != nil {
				return None, err
			}
			return vm.join(s, p[0])
		},
		"replace": func(vm *VM, s string, a []Value, kw KW) (Value, error) { return vm.replace(s, a, kw) },
		"count": func(vm *VM, s string, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("count", a, kw, &p, 1, "sub", "start", "end", "/"); err != nil {
				return None, err
			}
			sub, err := vm.strArg(p[0], "count()")
			if err != nil {
				return None, err
			}
			w, _, ok, err := vm.window(s, p[1], p[2])
			if !ok || err != nil {
				return Int(0), err
			}
			return Int(int64(strings.Count(w, sub))), nil
		},
		"removeprefix": func(vm *VM, s string, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("removeprefix", a, kw, &p, 1, "prefix", "/"); err != nil {
				return None, err
			}
			x, err := vm.strArg(p[0], "removeprefix()")
			return vm.sub(strings.TrimPrefix(s, x)), err
		},
		"removesuffix": func(vm *VM, s string, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("removesuffix", a, kw, &p, 1, "suffix", "/"); err != nil {
				return None, err
			}
			x, err := vm.strArg(p[0], "removesuffix()")
			return vm.sub(strings.TrimSuffix(s, x)), err
		},
		"expandtabs": func(vm *VM, s string, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("expandtabs", a, kw, &p, 0, "tabsize"); err != nil {
				return None, err
			}
			ts, err := vm.optInt(p[0], 8)
			if err != nil {
				return None, err
			}
			if err := vm.reserve(int64(strings.Count(s, "\t")) * int64(max(ts, 0))); err != nil {
				return None, err
			}
			var b strings.Builder
			col := 0
			for _, r := range s {
				switch r {
				case '\t':
					if ts > 0 {
						n := ts - col%ts
						b.WriteString(strings.Repeat(" ", n))
						col += n
					}
				case '\n', '\r':
					col = 0
					b.WriteRune(r)
				default:
					col++
					b.WriteRune(r)
				}
			}
			return vm.str(b.String()), nil
		},
		"encode": func(vm *VM, s string, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("encode", a, kw, &p, 0, "encoding", "errors"); err != nil {
				return None, err
			}
			return vm.encode(s, p[0], p[1])
		},
		"format": func(vm *VM, s string, a []Value, kw KW) (Value, error) {
			auto := 0
			r, err := vm.strFormat(s, a, func(n string) (Value, error) {
				if v, ok := kw.get(n); ok {
					return v, nil
				}
				return None, vm.raiseArgs(excKeyError, vm.str(n))
			}, &auto, 0)
			return vm.str(r), err
		},
		"format_map": func(vm *VM, s string, a []Value, kw KW) (Value, error) {
			if len(a) != 1 {
				return None, vm.raise(excTypeError, "format_map() takes exactly one argument (%d given)", len(a))
			}
			auto := 0
			r, err := vm.strFormat(s, nil, func(n string) (Value, error) { return vm.getItem(a[0], vm.str(n)) }, &auto, 0)
			return vm.str(r), err
		},
		"translate": func(vm *VM, s string, a []Value, kw KW) (Value, error) {
			if len(a) != 1 {
				return None, vm.raise(excTypeError, "translate() takes exactly one argument (%d given)", len(a))
			}
			var b strings.Builder
			for _, r := range s {
				if err := vm.tick(); err != nil {
					return None, err
				}
				v, err := vm.getItem(a[0], Int(int64(r)))
				if vm.isExc(err, excLookupError) {
					b.WriteRune(r)
					continue
				}
				if err != nil {
					return None, err
				}
				switch x := v.ref.(type) {
				case *noneTag:
				case *Str:
					b.WriteString(x.s)
				default:
					i, err := vm.index(v, "")
					if err != nil {
						return None, err
					}
					b.WriteRune(rune(i))
				}
				if err := vm.reserve(int64(b.Len())); err != nil {
					return None, err
				}
			}
			return vm.str(b.String()), nil
		},
	}))
	setAttr(clsStr, "maketrans", obj(&StaticMethod{hdr: hdr{static}, fn: staticFn("maketrans", func(vm *VM, a []Value, kw KW) (Value, error) {
		d := vm.dict()
		if len(a) == 1 {
			src, ok := a[0].ref.(*Dict)
			if !ok {
				return None, vm.raise(excTypeError, "if you give only one argument to maketrans it must be a dict")
			}
			for _, e := range src.ents {
				if e.k.ref == nil {
					continue
				}
				k := e.k
				if s, ok := k.ref.(*Str); ok {
					if s.length() != 1 {
						return None, vm.raise(excValueError, "string keys in translate table must be of length 1")
					}
					r, _ := utf8.DecodeRuneInString(s.s)
					k = Int(int64(r))
				}
				if err := d.set(vm, k, e.v); err != nil {
					return None, err
				}
			}
			return obj(d), nil
		}
		if len(a) < 2 || len(a) > 3 {
			return None, vm.raise(excTypeError, "maketrans expected 1 to 3 arguments, got %d", len(a))
		}
		var r [3][]rune
		for i, x := range a {
			s, err := vm.strArg(x, "maketrans()")
			if err != nil {
				return None, err
			}
			r[i] = []rune(s)
		}
		if len(r[0]) != len(r[1]) {
			return None, vm.raise(excValueError, "the first two maketrans arguments must have equal length")
		}
		for i, c := range append(r[0], r[2]...) {
			if err := vm.tick(); err != nil {
				return None, err
			}
			to := None
			if i < len(r[1]) {
				to = Int(int64(r[1][i]))
			}
			if err := d.set(vm, Int(int64(c)), to); err != nil {
				return None, err
			}
		}
		return obj(d), nil
	})}))

	self := func(name string, f func(vm *VM, l *List, a []Value, kw KW) (Value, error)) NativeFn {
		return func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) > 0 {
				if l, ok := a[0].ref.(*List); ok {
					return f(vm, l, a[1:], kw)
				}
			}
			return None, vm.raise(excTypeError, "descriptor '%s' requires a 'list' object", name)
		}
	}
	lm := map[string]func(vm *VM, l *List, a []Value, kw KW) (Value, error){
		"append": func(vm *VM, l *List, a []Value, kw KW) (Value, error) {
			if len(a) != 1 {
				return None, vm.raise(excTypeError, "list.append() takes exactly one argument (%d given)", len(a))
			}
			return None, vm.push(l, a[0])
		},
		"extend": func(vm *VM, l *List, a []Value, kw KW) (Value, error) {
			if len(a) != 1 {
				return None, vm.raise(excTypeError, "list.extend() takes exactly one argument (%d given)", len(a))
			}
			return None, vm.extendList(l, a[0])
		},
		"insert": func(vm *VM, l *List, a []Value, kw KW) (Value, error) {
			if len(a) != 2 {
				return None, vm.raise(excTypeError, "insert expected 2 arguments, got %d", len(a))
			}
			i, err := vm.index(a[0], "")
			if err != nil {
				return None, err
			}
			if i < 0 {
				i = max(i+len(l.items), 0)
			}
			i = min(i, len(l.items))
			if err := vm.push(l, a[1]); err != nil {
				return None, err
			}
			vm.work((len(l.items) - i) / 32)
			copy(l.items[i+1:], l.items[i:])
			l.items[i] = a[1]
			return None, nil
		},
		"pop": func(vm *VM, l *List, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("pop", a, kw, &p, 0, "index", "/"); err != nil {
				return None, err
			}
			n := len(l.items)
			if n == 0 {
				return None, vm.raise(excIndexError, "pop from empty list")
			}
			i, err := vm.optInt(p[0], n-1)
			if err != nil {
				return None, err
			}
			if i < 0 {
				i += n
			}
			if i < 0 || i >= n {
				return None, vm.raise(excIndexError, "pop index out of range")
			}
			v := l.items[i]
			vm.removeAt(l, i)
			return v, nil
		},
		"remove": func(vm *VM, l *List, a []Value, kw KW) (Value, error) {
			if len(a) != 1 {
				return None, vm.raise(excTypeError, "list.remove() takes exactly one argument (%d given)", len(a))
			}
			i, err := vm.indexOf(l.items, a[0])
			if err != nil {
				return None, err
			}
			if i < 0 || i >= len(l.items) {
				return None, vm.raise(excValueError, "list.remove(x): x not in list")
			}
			vm.removeAt(l, i)
			return None, nil
		},
		"clear": func(vm *VM, l *List, a []Value, kw KW) (Value, error) { l.items = nil; return None, nil },
		"copy": func(vm *VM, l *List, a []Value, kw KW) (Value, error) {
			n, err := vm.collect(obj(l))
			return obj(n), err
		},
		"index": func(vm *VM, l *List, a []Value, kw KW) (Value, error) { return vm.seqFind("list", l.items, a, kw) },
		"count": func(vm *VM, l *List, a []Value, kw KW) (Value, error) { return vm.seqCount(l.items, a) },
		"reverse": func(vm *VM, l *List, a []Value, kw KW) (Value, error) {
			vm.work(len(l.items) / 16)
			for i, j := 0, len(l.items)-1; i < j; i, j = i+1, j-1 {
				l.items[i], l.items[j] = l.items[j], l.items[i]
			}
			return None, nil
		},
		"sort": func(vm *VM, l *List, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("sort", a, kw, &p, 0, "*", "key", "reverse"); err != nil {
				return None, err
			}
			rev := false
			if p[1].ref != nil {
				rev, _ = vm.truth(p[1])
			}
			out, err := vm.sort(l.items, p[0], rev)
			if err != nil {
				return None, err
			}
			vm.charge(int64(24 * len(out)))
			l.items = out
			return None, nil
		},
	}
	ln := map[string]NativeFn{}
	for n, f := range lm {
		ln[n] = self(n, f)
	}
	def(clsList, ln)
	def(clsTuple, map[string]NativeFn{
		"index": func(vm *VM, a []Value, kw KW) (Value, error) {
			return vm.seqFind("tuple", a[0].ref.(*Tuple).items, a[1:], kw)
		},
		"count": func(vm *VM, a []Value, kw KW) (Value, error) { return vm.seqCount(a[0].ref.(*Tuple).items, a[1:]) },
	})
	def(clsRange, map[string]NativeFn{
		"index": func(vm *VM, a []Value, kw KW) (Value, error) {
			r := a[0].ref.(*Range)
			if len(a) == 2 {
				if ok, _ := vm.contains(a[0], a[1]); ok {
					i, _ := a[1].asInt()
					return Int((i - r.start) / r.step), nil
				}
			}
			return None, vm.raise(excValueError, "value is not in range")
		},
		"count": func(vm *VM, a []Value, kw KW) (Value, error) {
			ok, err := vm.contains(a[0], a[1])
			return Int(b2i(ok)), err
		},
	})
	def(clsSlice, map[string]NativeFn{
		"indices": func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(kw.names) > 0 {
				return None, vm.raise(excTypeError, "slice.indices() takes no keyword arguments")
			}
			if len(a) != 2 {
				return None, vm.raise(excTypeError, "slice.indices() takes exactly one argument (%d given)", len(a)-1)
			}
			n, err := vm.index(a[1], "")
			if err != nil {
				return None, err
			}
			if n < 0 {
				return None, vm.raise(excValueError, "length should not be negative")
			}
			s := a[0].ref.(*Slice)
			st, step, _, err := vm.bounds(s, n)
			if err != nil {
				return None, err
			}
			stop := n
			if step < 0 {
				stop = -1
			}
			if !s.hi.isNone() {
				if stop, _, _, err = vm.bounds(&Slice{lo: s.hi, hi: None, step: s.step}, n); err != nil {
					return None, err
				}
			}
			return vm.tupleOf(Int(int64(st)), Int(int64(stop)), Int(int64(step))), nil
		},
	})
	initDictMethods()
	initSetMethods()
	initNumberMethods()
	initBytesMethods()
	initBytearray()
	initDequeMethods()
}

func (vm *VM) partition(s string, a []Value, kw KW, last bool) (Value, error) {
	var p params
	if err := vm.parse("partition", a, kw, &p, 1, "sep", "/"); err != nil {
		return None, err
	}
	sep, err := vm.strArg(p[0], "partition()")
	if err != nil {
		return None, err
	}
	if sep == "" {
		return None, vm.raise(excValueError, "empty separator")
	}
	i := strings.Index(s, sep)
	if last {
		i = strings.LastIndex(s, sep)
	}
	e := obj(emptyStr)
	if i < 0 {
		if last {
			return vm.tupleOf(e, e, vm.str(s)), nil
		}
		return vm.tupleOf(vm.str(s), e, e), nil
	}
	return vm.tupleOf(vm.sub(s[:i]), vm.str(sep), vm.sub(s[i+len(sep):])), nil
}

func (vm *VM) seqFind(typ string, items []Value, a []Value, kw KW) (Value, error) {
	var p params
	if err := vm.parse("index", a, kw, &p, 1, "value", "start", "stop", "/"); err != nil {
		return None, err
	}
	n := len(items)
	lo, err := vm.optInt(p[1], 0)
	if err != nil {
		return None, err
	}
	hi, err := vm.optInt(p[2], n)
	if err != nil {
		return None, err
	}
	if lo < 0 {
		lo = max(lo+n, 0)
	}
	if hi < 0 {
		hi += n
	}
	hi = min(hi, n)
	if lo < hi {
		i, err := vm.indexOf(items[lo:hi], p[0])
		if err != nil {
			return None, err
		}
		if i >= 0 {
			return Int(int64(lo + i)), nil
		}
	}
	if typ == "tuple" {
		return None, vm.raise(excValueError, "tuple.index(x): x not in tuple")
	}
	return None, vm.raise(excValueError, "%s.index(x): x not in %s", typ, typ)
}

func (vm *VM) seqCount(items, a []Value) (Value, error) {
	if len(a) != 1 {
		return None, vm.raise(excTypeError, "count() takes exactly one argument (%d given)", len(a))
	}
	n := int64(0)
	for _, x := range items {
		if err := vm.tick(); err != nil {
			return None, err
		}
		ok, err := vm.eqOrSame(x, a[0])
		if err != nil {
			return None, err
		}
		n += b2i(ok)
	}
	return Int(n), nil
}

// ---- dict ----

type dictFn func(vm *VM, d *Dict, a []Value, kw KW) (Value, error)

func dictMethods(ms map[string]dictFn) map[string]NativeFn {
	out := map[string]NativeFn{}
	for n, f := range ms {
		out[n] = func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) > 0 {
				if d, ok := a[0].ref.(*Dict); ok {
					return f(vm, d, a[1:], kw)
				}
			}
			return None, vm.raise(excTypeError, "descriptor '%s' requires a 'dict' object", n)
		}
	}
	return out
}

func initDictMethods() {
	view := func(k viewKind) dictFn {
		return func(vm *VM, d *Dict, a []Value, kw KW) (Value, error) {
			if len(a) > 0 {
				return None, vm.raise(excTypeError, "dict.%s() takes no arguments (%d given)", [...]string{"keys", "values", "items"}[k], len(a))
			}
			vm.charge(40)
			return obj(&dictView{d: d, kind: k}), nil
		}
	}
	def(clsDict, dictMethods(map[string]dictFn{
		"keys": view(viewKeys), "values": view(viewValues), "items": view(viewItems),
		"get": func(vm *VM, d *Dict, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("get", a, kw, &p, 1, "key", "default", "/"); err != nil {
				return None, err
			}
			v, ok, err := d.get(vm, p[0])
			if !ok {
				return orNone(p[1]), err
			}
			return v, nil
		},
		"setdefault": func(vm *VM, d *Dict, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("setdefault", a, kw, &p, 1, "key", "default", "/"); err != nil {
				return None, err
			}
			v, ok, err := d.get(vm, p[0])
			if ok || err != nil {
				return v, err
			}
			v = orNone(p[1])
			return v, d.set(vm, p[0], v)
		},
		"pop": func(vm *VM, d *Dict, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("pop", a, kw, &p, 1, "key", "default", "/"); err != nil {
				return None, err
			}
			v, ok, err := d.del(vm, p[0])
			if ok || err != nil {
				return v, err
			}
			if p[1].ref != nil {
				return p[1], nil
			}
			return None, vm.raiseArgs(excKeyError, p[0])
		},
		"popitem": func(vm *VM, d *Dict, a []Value, kw KW) (Value, error) {
			first := false
			if v, ok := kw.get("last"); ok && d.cls == clsOrderedDict {
				t, err := vm.truth(v)
				if err != nil {
					return None, err
				}
				first = !t
			}
			n := len(d.ents)
			for i := range n {
				if !first {
					i = n - 1 - i
				}
				if e := d.ents[i]; e.k.ref != nil {
					d.remove(i)
					return vm.tupleOf(e.k, e.v), nil
				}
				vm.work(1)
			}
			return None, vm.raise(excKeyError, "popitem(): dictionary is empty")
		},
		"clear": func(vm *VM, d *Dict, a []Value, kw KW) (Value, error) { d.table.clear(); return None, nil },
		"copy": func(vm *VM, d *Dict, a []Value, kw KW) (Value, error) {
			n := vm.dict()
			n.cls, n.factory = d.cls, d.factory
			return obj(n), n.copyFrom(vm, &d.table)
		},
		"update": func(vm *VM, d *Dict, a []Value, kw KW) (Value, error) {
			if len(a) > 1 {
				return None, vm.raise(excTypeError, "update expected at most 1 argument, got %d", len(a))
			}
			if d.cls == clsCounter {
				return None, vm.count(d, a, kw, 1)
			}
			return None, vm.fillDict(d, a, kw)
		},
		"move_to_end": func(vm *VM, d *Dict, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("move_to_end", a, kw, &p, 1, "key", "last"); err != nil {
				return None, err
			}
			v, ok, err := d.del(vm, p[0])
			if err != nil {
				return None, err
			}
			if !ok {
				return None, vm.raiseArgs(excKeyError, p[0])
			}
			if p[1].ref == nil || p[1].n != 0 {
				return None, d.set(vm, p[0], v)
			}
			old := d.table
			d.table = table{}
			if err := d.set(vm, p[0], v); err != nil {
				return None, err
			}
			for _, e := range old.ents {
				if e.k.ref != nil {
					vm.work(1)
					if err := d.add(vm, e.k, e.v, e.h); err != nil {
						return None, err
					}
				}
			}
			return None, nil
		},
	}))
	defClass(clsDict, "fromkeys", func(vm *VM, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("fromkeys", a[1:], kw, &p, 1, "iterable", "value", "/"); err != nil {
			return None, err
		}
		d := vm.dict()
		defer vm.pin(obj(d))()
		return obj(d), vm.each(p[0], func(k Value) error { return d.set(vm, k, orNone(p[1])) })
	})
	for _, c := range []*Class{clsDictKeys, clsDictItems, clsDictValues} {
		def(c, map[string]NativeFn{
			"isdisjoint": func(vm *VM, a []Value, kw KW) (Value, error) {
				s, err := vm.toSet(a[0])
				if err != nil {
					return None, err
				}
				return vm.disjoint(s, a[1])
			},
		})
	}
	setAttr(clsOrderedDict, "move_to_end", clsDict.attrs["move_to_end"])
	delAttr(clsDict, "move_to_end")
	clsDefaultDict.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		d := vm.dict()
		d.cls = cls
		d.factory = None
		if len(a) > 0 {
			if !a[0].isNone() && !vm.callable(a[0]) {
				return None, vm.raise(excTypeError, "first argument must be callable or None")
			}
			d.factory = a[0]
			a = a[1:]
		}
		return obj(d), vm.fillDict(d, a, kw)
	}
	setAttr(clsDefaultDict, "default_factory", obj(&Property{hdr: hdr{static}, set: staticFn("default_factory", func(vm *VM, a []Value, kw KW) (Value, error) {
		a[0].ref.(*Dict).factory = a[1]
		return None, nil
	}), get: staticFn("default_factory", func(vm *VM, a []Value, kw KW) (Value, error) {
		return orNone(a[0].ref.(*Dict).factory), nil
	})}))
	clsCounter.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		if len(a) > 1 {
			return None, vm.raise(excTypeError, "Counter expected at most 1 argument, got %d", len(a))
		}
		d := vm.newCounter()
		defer vm.pin(obj(d))()
		return obj(d), vm.count(d, a, kw, 1)
	}
	def(clsCounter, dictMethods(map[string]dictFn{
		"most_common": func(vm *VM, d *Dict, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("most_common", a, kw, &p, 0, "n"); err != nil {
				return None, err
			}
			es, err := vm.mostCommon(d)
			if err != nil {
				return None, err
			}
			n, err := vm.optInt(p[0], len(es))
			if err != nil {
				return None, err
			}
			es = es[:max(min(n, len(es)), 0)]
			out := make([]Value, len(es))
			for i, e := range es {
				out[i] = vm.tupleOf(e.k, e.v)
			}
			return vm.list(out), nil
		},
		"elements": func(vm *VM, d *Dict, a []Value, kw KW) (Value, error) {
			l := vm.list(nil).ref.(*List)
			defer vm.pin(obj(l))()
			for _, e := range d.ents {
				if n, ok := e.v.asInt(); ok && e.k.ref != nil {
					for range max(n, 0) {
						if err := vm.tick(); err != nil {
							return None, err
						}
						if err := vm.push(l, e.k); err != nil {
							return None, err
						}
					}
				}
			}
			return vm.iter(obj(l))
		},
		"subtract": func(vm *VM, d *Dict, a []Value, kw KW) (Value, error) { return None, vm.count(d, a, kw, -1) },
		"total": func(vm *VM, d *Dict, a []Value, kw KW) (Value, error) {
			return vm.sum(obj(&dictView{d: d, kind: viewValues}), Int(0))
		},
	}))
}

func (vm *VM) newCounter() *Dict {
	d := vm.dict()
	d.cls = clsCounter
	return d
}

func (vm *VM) count(d *Dict, a []Value, kw KW, sign int64) error {
	add := func(k, v Value) error {
		old, ok, err := d.get(vm, k)
		if err != nil {
			return err
		}
		if !ok {
			old = Int(0)
		}
		op := syntax.Add
		if sign < 0 {
			op = syntax.Sub
		}
		n, err := vm.binary(op, old, v)
		if err != nil {
			return err
		}
		return d.set(vm, k, n)
	}
	if len(a) > 0 && !a[0].isNone() {
		if m, ok := a[0].ref.(*Dict); ok {
			for _, e := range m.ents {
				if e.k.ref != nil {
					if err := vm.tick(); err != nil {
						return err
					}
					if err := add(e.k, e.v); err != nil {
						return err
					}
				}
			}
		} else if err := vm.each(a[0], func(k Value) error { return add(k, Int(1)) }); err != nil {
			return err
		}
	}
	for i, n := range kw.names {
		if err := add(vm.str(n), kw.vals[i]); err != nil {
			return err
		}
	}
	return nil
}

func (vm *VM) mostCommon(d *Dict) ([]entry, error) {
	var items []Value
	var es []entry
	for _, e := range d.ents {
		if e.k.ref != nil {
			items = append(items, vm.tupleOf(e.v, Int(int64(len(es)))))
			es = append(es, e)
		}
	}
	key := obj(&Native{name: "key", fn: func(vm *VM, a []Value, kw KW) (Value, error) { return a[0].ref.(*Tuple).items[0], nil }})
	s, err := vm.sort(items, key, true)
	if err != nil {
		return nil, err
	}
	out := make([]entry, len(s))
	for i, x := range s {
		out[i] = es[x.ref.(*Tuple).items[1].n]
	}
	return out, nil
}

func (vm *VM) counterOp(op syntax.Op, a, b *Dict) (Value, error) {
	r := vm.newCounter()
	put := func(k Value) error {
		if _, ok, err := r.get(vm, k); ok || err != nil {
			return err
		}
		x, okx, err := a.get(vm, k)
		if err != nil {
			return err
		}
		y, oky, err := b.get(vm, k)
		if err != nil {
			return err
		}
		if !okx {
			x = Int(0)
		}
		if !oky {
			y = Int(0)
		}
		var v Value
		switch op {
		case syntax.Add, syntax.Sub:
			v, err = vm.binary(op, x, y)
		case syntax.BitAnd, syntax.BitOr:
			var less bool
			if less, err = vm.less(x, y); less == (op == syntax.BitAnd) {
				v = x
			} else {
				v = y
			}
		}
		if err != nil {
			return err
		}
		if pos, err := vm.less(Int(0), v); !pos || err != nil {
			return err
		}
		return r.set(vm, k, v)
	}
	switch op {
	case syntax.Add, syntax.Sub, syntax.BitAnd, syntax.BitOr:
	default:
		return NotImpl, nil
	}
	for _, d := range []*Dict{a, b} {
		for _, e := range d.ents {
			if e.k.ref != nil {
				if err := vm.tick(); err != nil {
					return None, err
				}
				if err := put(e.k); err != nil {
					return None, err
				}
			}
		}
	}
	return obj(r), nil
}

// ---- set ----

func (vm *VM) disjoint(s *Set, v Value) (Value, error) {
	res := true
	err := vm.each(v, func(x Value) error {
		_, ok, err := s.d.get(vm, x)
		if ok {
			res = false
			return errBreak
		}
		return err
	})
	return Bool(res), err
}

func initSetMethods() {
	type setFn func(vm *VM, s *Set, a []Value) (Value, error)
	wrap := func(name string, n int, f setFn) NativeFn {
		return func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) == 0 {
				return None, vm.raise(excTypeError, "descriptor '%s' requires a 'set' object", name)
			}
			s, ok := a[0].ref.(*Set)
			if !ok {
				return None, vm.raise(excTypeError, "descriptor '%s' requires a 'set' object", name)
			}
			if n >= 0 && len(a)-1 != n {
				if n == 0 {
					return None, vm.raise(excTypeError, "set.%s() takes no arguments (%d given)", name, len(a)-1)
				}
				return None, vm.raise(excTypeError, "set.%s() takes exactly one argument (%d given)", name, len(a)-1)
			}
			return f(vm, s, a[1:])
		}
	}
	multi := func(op syntax.Op, inplace bool) setFn {
		return func(vm *VM, s *Set, a []Value) (Value, error) {
			cur := s
			for _, x := range a {
				o, err := vm.toSet(x)
				if err != nil {
					return None, err
				}
				r, err := vm.setOp(op, cur, o)
				if err != nil {
					return None, err
				}
				cur = r.ref.(*Set)
			}
			if inplace {
				if cur != s {
					s.d = cur.d
				}
				return None, nil
			}
			if cur == s {
				n := vm.set()
				n.frozen = s.frozen
				return obj(n), n.d.copyFrom(vm, &s.d)
			}
			return obj(cur), nil
		}
	}
	both := map[string]NativeFn{
		"union": wrap("union", -1, multi(syntax.BitOr, false)), "intersection": wrap("intersection", -1, multi(syntax.BitAnd, false)),
		"difference":           wrap("difference", -1, multi(syntax.Sub, false)),
		"symmetric_difference": wrap("symmetric_difference", 1, multi(syntax.BitXor, false)),
		"copy":                 wrap("copy", 0, multi(syntax.BitOr, false)),
		"isdisjoint":           wrap("isdisjoint", 1, func(vm *VM, s *Set, a []Value) (Value, error) { return vm.disjoint(s, a[0]) }),
		"issubset": wrap("issubset", 1, func(vm *VM, s *Set, a []Value) (Value, error) {
			o, err := vm.toSet(a[0])
			if err != nil {
				return None, err
			}
			ok, err := vm.subset(s, o)
			return Bool(ok), err
		}),
		"issuperset": wrap("issuperset", 1, func(vm *VM, s *Set, a []Value) (Value, error) {
			o, err := vm.toSet(a[0])
			if err != nil {
				return None, err
			}
			ok, err := vm.subset(o, s)
			return Bool(ok), err
		}),
	}
	def(clsFrozenSet, both)
	def(clsSet, both)
	def(clsSet, map[string]NativeFn{
		"add": wrap("add", 1, func(vm *VM, s *Set, a []Value) (Value, error) { return None, s.d.set(vm, a[0], None) }),
		"discard": wrap("discard", 1, func(vm *VM, s *Set, a []Value) (Value, error) {
			_, _, err := s.d.del(vm, a[0])
			return None, err
		}),
		"remove": wrap("remove", 1, func(vm *VM, s *Set, a []Value) (Value, error) {
			_, ok, err := s.d.del(vm, a[0])
			if err == nil && !ok {
				err = vm.raiseArgs(excKeyError, a[0])
			}
			return None, err
		}),
		"pop": wrap("pop", 0, func(vm *VM, s *Set, a []Value) (Value, error) {
			for i := range s.d.ents {
				if k := s.d.ents[i].k; k.ref != nil {
					s.d.remove(i)
					return k, nil
				}
				vm.work(1)
			}
			return None, vm.raise(excKeyError, "pop from an empty set")
		}),
		"clear":                       wrap("clear", 0, func(vm *VM, s *Set, a []Value) (Value, error) { s.d.clear(); return None, nil }),
		"update":                      wrap("update", -1, multi(syntax.BitOr, true)),
		"intersection_update":         wrap("intersection_update", -1, multi(syntax.BitAnd, true)),
		"difference_update":           wrap("difference_update", -1, multi(syntax.Sub, true)),
		"symmetric_difference_update": wrap("symmetric_difference_update", 1, multi(syntax.BitXor, true)),
	})
}

// ---- numbers and bytes ----

func initNumberMethods() {
	def(clsInt, map[string]NativeFn{
		"bit_length": func(vm *VM, a []Value, kw KW) (Value, error) { return Int(int64(asBig(a[0]).BitLen())), nil },
		"bit_count": func(vm *VM, a []Value, kw KW) (Value, error) {
			n := int64(0)
			b := new(big.Int).Abs(asBig(a[0]))
			for i := range b.BitLen() {
				n += int64(b.Bit(i))
			}
			return Int(n), nil
		},
		"conjugate":  func(vm *VM, a []Value, kw KW) (Value, error) { return vm.toInt(a[0]) },
		"is_integer": func(vm *VM, a []Value, kw KW) (Value, error) { return True, nil },
		"as_integer_ratio": func(vm *VM, a []Value, kw KW) (Value, error) {
			v, err := vm.toInt(a[0])
			return vm.tupleOf(v, Int(1)), err
		},
		"to_bytes": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("to_bytes", a[1:], kw, &p, 0, "length", "byteorder", "*", "signed"); err != nil {
				return None, err
			}
			n, err := vm.optInt(p[0], 1)
			if err != nil {
				return None, err
			}
			order, err := vm.optStr(p[1], "big", "to_bytes")
			if err != nil {
				return None, err
			}
			if n < 0 {
				return None, vm.raise(excValueError, "length argument must be non-negative")
			}
			if err := vm.reserve(int64(n)); err != nil {
				return None, err
			}
			b := new(big.Int).Set(asBig(a[0]))
			signed := p[2].n != 0
			if b.Sign() < 0 {
				if !signed {
					return None, vm.raise(excOverflow, "can't convert negative int to unsigned")
				}
				b.Add(b, new(big.Int).Lsh(big.NewInt(1), uint(8*n)))
			}
			if b.Sign() < 0 || b.BitLen() > 8*n || signed && asBig(a[0]).Sign() >= 0 && b.BitLen() >= 8*n && n > 0 {
				return None, vm.raise(excOverflow, "int too big to convert")
			}
			out := b.FillBytes(make([]byte, n))
			if order == "little" {
				reverseBytes(out)
			}
			return vm.bytes(out), nil
		},
	})
	setAttr(clsInt, "real", obj(&Property{hdr: hdr{static}, get: staticFn("real", func(vm *VM, a []Value, kw KW) (Value, error) { return vm.toInt(a[0]) })}))
	setAttr(clsInt, "numerator", clsInt.attrs["real"])
	setAttr(clsInt, "denominator", obj(&Property{hdr: hdr{static}, get: staticFn("denominator", func(vm *VM, a []Value, kw KW) (Value, error) { return Int(1), nil })}))
	setAttr(clsInt, "imag", obj(&Property{hdr: hdr{static}, get: staticFn("imag", func(vm *VM, a []Value, kw KW) (Value, error) { return Int(0), nil })}))
	defClass(clsInt, "from_bytes", func(vm *VM, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("from_bytes", a[1:], kw, &p, 1, "bytes", "byteorder", "*", "signed"); err != nil {
			return None, err
		}
		b, ok := p[0].ref.(*Bytes)
		if !ok {
			return None, vm.raise(excTypeError, "cannot convert '%s' object to bytes", typeName(p[0]))
		}
		order, err := vm.optStr(p[1], "big", "from_bytes")
		if err != nil {
			return None, err
		}
		c := append([]byte(nil), b.b...)
		if order == "little" {
			reverseBytes(c)
		}
		if err := vm.bigSize(8 * len(c)); err != nil {
			return None, err
		}
		r := new(big.Int).SetBytes(c)
		if p[2].n != 0 && len(c) > 0 && c[0] >= 128 {
			r.Sub(r, new(big.Int).Lsh(big.NewInt(1), uint(8*len(c))))
		}
		return vm.bigInt(r), nil
	})
	setAttr(clsFloat, "real", obj(&Property{hdr: hdr{static}, get: staticFn("real", func(vm *VM, a []Value, kw KW) (Value, error) { return a[0], nil })}))
	setAttr(clsFloat, "imag", obj(&Property{hdr: hdr{static}, get: staticFn("imag", func(vm *VM, a []Value, kw KW) (Value, error) { return Float(0), nil })}))
	def(clsFloat, map[string]NativeFn{
		"is_integer": func(vm *VM, a []Value, kw KW) (Value, error) {
			f := a[0].f()
			return Bool(f == math.Trunc(f) && !math.IsInf(f, 0)), nil
		},
		"conjugate": func(vm *VM, a []Value, kw KW) (Value, error) { return a[0], nil },
		"as_integer_ratio": func(vm *VM, a []Value, kw KW) (Value, error) {
			f := a[0].f()
			if math.IsInf(f, 0) || math.IsNaN(f) {
				return None, vm.raise(excValueError, "cannot convert %s to integer ratio", map[bool]string{true: "NaN", false: "Infinity"}[math.IsNaN(f)])
			}
			r := new(big.Rat).SetFloat64(f)
			return vm.tupleOf(vm.bigInt(new(big.Int).Set(r.Num())), vm.bigInt(new(big.Int).Set(r.Denom()))), nil
		},
	})
}

func reverseBytes(b []byte) {
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
}

func initBytesMethods() {
	viaStr := func(name string) NativeFn {
		return func(vm *VM, a []Value, kw KW) (Value, error) {
			conv := func(v Value) Value {
				if b, ok := v.ref.(*Bytes); ok {
					r := make([]rune, len(b.b))
					for i, c := range b.b {
						r[i] = rune(c)
					}
					return vm.str(string(r))
				}
				return v
			}
			args := make([]Value, len(a))
			for i, x := range a {
				if l, ok := x.ref.(*List); ok {
					n := make([]Value, len(l.items))
					for j, y := range l.items {
						n[j] = conv(y)
					}
					x = vm.list(n)
				}
				args[i] = conv(x)
			}
			f, _ := clsStr.find(name)
			r, err := f.ref.(*Native).fn(vm, args, kw)
			if err != nil {
				return None, err
			}
			back := func(v Value) Value {
				if s, ok := v.ref.(*Str); ok {
					b := make([]byte, 0, len(s.s))
					for _, c := range s.s {
						b = append(b, byte(c))
					}
					return vm.bytes(b)
				}
				return v
			}
			switch o := r.ref.(type) {
			case *List:
				for i := range o.items {
					o.items[i] = back(o.items[i])
				}
				return r, nil
			case *Tuple:
				n := make([]Value, len(o.items))
				for i := range n {
					n[i] = back(o.items[i])
				}
				return vm.tuple(n), nil
			}
			return back(r), nil
		}
	}
	ms := map[string]NativeFn{
		"decode": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("decode", a[1:], kw, &p, 0, "encoding", "errors"); err != nil {
				return None, err
			}
			return vm.decode(a[0].ref.(*Bytes).b, p[0], p[1])
		},
		"hex": func(vm *VM, a []Value, kw KW) (Value, error) {
			b := a[0].ref.(*Bytes).b
			if err := vm.reserve(int64(2 * len(b))); err != nil {
				return None, err
			}
			return vm.str(hex.EncodeToString(b)), nil
		},
	}
	for _, n := range []string{"split", "strip", "lstrip", "rstrip", "find", "startswith", "endswith", "replace", "join", "upper", "lower", "count", "splitlines", "partition", "index",
		"rfind", "rindex", "rsplit", "rpartition", "removeprefix", "removesuffix", "expandtabs", "capitalize", "title", "swapcase", "center",
		"ljust", "rjust", "zfill", "isalpha", "isalnum", "isdigit", "isspace", "isupper", "islower", "istitle", "isascii"} {
		ms[n] = viaStr(n)
	}
	def(clsBytes, ms)
	defClass(clsBytes, "fromhex", func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) != 2 {
			return None, vm.raise(excTypeError, "fromhex() takes exactly one argument")
		}
		s, err := vm.strArg(a[1], "fromhex()")
		if err != nil {
			return None, err
		}
		b, e := hex.DecodeString(strings.Join(strings.Fields(s), ""))
		if e != nil {
			return None, vm.raise(excValueError, "non-hexadecimal number found in fromhex() arg")
		}
		return vm.bytes(b), nil
	})
}

func initDequeMethods() {
	clsDeque.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("deque", a, kw, &p, 0, "iterable", "maxlen"); err != nil {
			return None, err
		}
		d := &Deque{maxlen: -1}
		vm.charge(96)
		if p[1].ref != nil && !p[1].isNone() {
			n, err := vm.index(p[1], "")
			if err != nil {
				return None, err
			}
			if n < 0 {
				return None, vm.raise(excValueError, "maxlen must be non-negative")
			}
			d.maxlen = n
		}
		defer vm.pin(obj(d))()
		if p[0].ref != nil {
			if err := vm.each(p[0], func(v Value) error { return d.pushRight(vm, v) }); err != nil {
				return None, err
			}
		}
		return obj(d), nil
	}
	type dq func(vm *VM, d *Deque, a []Value) (Value, error)
	ms := map[string]struct {
		n int
		f dq
	}{
		"append":     {1, func(vm *VM, d *Deque, a []Value) (Value, error) { return None, d.pushRight(vm, a[0]) }},
		"appendleft": {1, func(vm *VM, d *Deque, a []Value) (Value, error) { return None, d.pushLeft(vm, a[0]) }},
		"extend": {1, func(vm *VM, d *Deque, a []Value) (Value, error) {
			l, err := vm.collect(a[0])
			if err != nil {
				return None, err
			}
			return None, vm.each(obj(l), func(v Value) error { return d.pushRight(vm, v) })
		}},
		"extendleft": {1, func(vm *VM, d *Deque, a []Value) (Value, error) {
			l, err := vm.collect(a[0])
			if err != nil {
				return None, err
			}
			return None, vm.each(obj(l), func(v Value) error { return d.pushLeft(vm, v) })
		}},
		"pop": {0, func(vm *VM, d *Deque, a []Value) (Value, error) {
			if d.n == 0 {
				return None, vm.raise(excIndexError, "pop from an empty deque")
			}
			return d.popRight(), nil
		}},
		"popleft": {0, func(vm *VM, d *Deque, a []Value) (Value, error) {
			if d.n == 0 {
				return None, vm.raise(excIndexError, "pop from an empty deque")
			}
			return d.popLeft(), nil
		}},
		"clear": {0, func(vm *VM, d *Deque, a []Value) (Value, error) { d.buf, d.head, d.n = nil, 0, 0; return None, nil }},
		"reverse": {0, func(vm *VM, d *Deque, a []Value) (Value, error) {
			v := d.values()
			vm.work(len(v) / 8)
			for i, x := range v {
				*d.at(d.n - 1 - i) = x
			}
			return None, nil
		}},
		"rotate": {-1, func(vm *VM, d *Deque, a []Value) (Value, error) {
			k := 1
			if len(a) > 0 {
				n, err := vm.index(a[0], "")
				if err != nil {
					return None, err
				}
				k = n
			}
			vm.work(d.n / 8)
			d.rotate(k)
			return None, nil
		}},
		"copy": {0, func(vm *VM, d *Deque, a []Value) (Value, error) {
			v := d.values()
			vm.charge(int64(96 + 24*len(v)))
			return obj(&Deque{buf: v, n: len(v), maxlen: d.maxlen}), nil
		}},
		"count": {1, func(vm *VM, d *Deque, a []Value) (Value, error) { return vm.seqCount(d.values(), a) }},
		"index": {-1, func(vm *VM, d *Deque, a []Value) (Value, error) { return vm.seqFind("deque", d.values(), a, KW{}) }},
		"remove": {1, func(vm *VM, d *Deque, a []Value) (Value, error) {
			i, err := vm.indexOf(d.values(), a[0])
			if err != nil {
				return None, err
			}
			if i < 0 {
				return None, vm.raise(excValueError, "deque.remove(x): x not in deque")
			}
			return None, d.setItem(vm, Int(int64(i)), Value{})
		}},
		"insert": {2, func(vm *VM, d *Deque, a []Value) (Value, error) {
			i, err := vm.index(a[0], "")
			if err != nil {
				return None, err
			}
			if d.maxlen >= 0 && d.n >= d.maxlen {
				return None, vm.raise(excIndexError, "deque already at its maximum size")
			}
			if i < 0 {
				i = max(i+d.n, 0)
			}
			i = min(i, d.n)
			if err := d.pushRight(vm, a[1]); err != nil {
				return None, err
			}
			vm.work(d.n / 8)
			for j := d.n - 1; j > i; j-- {
				*d.at(j) = *d.at(j - 1)
			}
			*d.at(i) = a[1]
			return None, nil
		}},
	}
	out := map[string]NativeFn{}
	for n, m := range ms {
		out[n] = func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) == 0 {
				return None, vm.raise(excTypeError, "descriptor '%s' requires a 'deque' object", n)
			}
			d, ok := a[0].ref.(*Deque)
			if !ok || m.n >= 0 && len(a)-1 != m.n {
				return None, vm.raise(excTypeError, "deque.%s() takes %d argument%s (%d given)", n, max(m.n, 0), plural(m.n), len(a)-1)
			}
			return m.f(vm, d, a[1:])
		}
	}
	def(clsDeque, out)
	setAttr(clsDeque, "maxlen", obj(&Property{hdr: hdr{static}, get: staticFn("maxlen", func(vm *VM, a []Value, kw KW) (Value, error) {
		if d := a[0].ref.(*Deque); d.maxlen >= 0 {
			return Int(int64(d.maxlen)), nil
		}
		return None, nil
	})}))
}
