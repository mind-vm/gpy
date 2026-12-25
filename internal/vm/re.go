package vm

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Pattern is a compiled regular expression.
type Pattern struct {
	hdr
	src   *Str
	flags int
	prog  *reProg
}

const reInstSize = 160 // including filters

// Match is a match object.
type Match struct {
	hdr
	p        *Pattern
	s        *Str
	caps     []int // byte offsets
	last     int
	pos, end int
}

var (
	clsPattern = newBuiltinClass("Pattern", "re", clsObject)
	clsMatch   = newBuiltinClass("Match", "re", clsObject)
	excPattern = func() *Class {
		c := excClass("PatternError", excException)
		c.module = "re"
		return c
	}()
)

func (*Pattern) class() *Class     { return clsPattern }
func (*Match) class() *Class       { return clsMatch }
func (p *Pattern) trace(t *tracer) { t.size += int64(reInstSize * len(p.prog.ins)); t.object(p.src) }
func (m *Match) trace(t *tracer)   { t.size += int64(8 * len(m.caps)); t.object(m.p); t.object(m.s) }

func (p *Pattern) repr(vm *VM) (string, error) {
	s := quoteStr(p.src.s)
	fl := ""
	for _, f := range []struct {
		b int
		n string
	}{{reI, "re.IGNORECASE"}, {reM, "re.MULTILINE"}, {reS, "re.DOTALL"}, {reX, "re.VERBOSE"}, {reA, "re.ASCII"}} {
		if p.flags&f.b != 0 {
			if fl != "" {
				fl += "|"
			}
			fl += f.n
		}
	}
	if fl != "" {
		return "re.compile(" + s + ", " + fl + ")", nil
	}
	return "re.compile(" + s + ")", nil
}
func (p *Pattern) attr(vm *VM, n string) (Value, bool, error) {
	switch n {
	case "pattern":
		return obj(p.src), true, nil
	case "flags":
		return Int(int64(p.flags)), true, nil
	case "groups":
		return Int(int64(p.prog.ngroup)), true, nil
	case "groupindex":
		d := vm.dict()
		for _, k := range p.prog.order {
			d.set(vm, vm.str(k), Int(int64(p.prog.names[k])))
		}
		return obj(d), true, nil
	}
	return Value{}, false, nil
}
func (p *Pattern) compareTo(vm *VM, b Value) (int, bool) {
	q, ok := b.ref.(*Pattern)
	if ok && q.src.s == p.src.s && q.flags == p.flags {
		return 0, true
	}
	return 2, true
}
func (p *Pattern) hashOf() uint64 { return hashString(p.src.s) + uint64(p.flags) }

func (vm *VM) reCompile(v Value, flags int) (*Pattern, error) {
	if p, ok := v.ref.(*Pattern); ok {
		if flags != 0 {
			return nil, vm.raise(excValueError, "cannot process flags argument with a compiled pattern")
		}
		return p, nil
	}
	s, ok := v.ref.(*Str)
	if !ok {
		if _, b := v.ref.(*Bytes); b {
			return nil, vm.raise(excTypeError, "bytes patterns are not supported")
		}
		return nil, vm.raise(excTypeError, "first argument must be string or compiled pattern")
	}
	key := fmt.Sprintf("re:%d:%s", flags, s.s)
	if p, ok := vm.interned[key]; ok {
		return p.ref.(*Pattern), nil
	}
	if err := vm.workCheck(len(s.s)); err != nil {
		return nil, err
	}
	prog, fl, err := compileRe(s.s, flags)
	if err != nil {
		var re *reError
		errors.As(err, &re)
		e := vm.raise(excPattern, "%s", re.Error()).(*PyError)
		vm.setSlot(e.exc, "msg", vm.str(re.msg))
		vm.setSlot(e.exc, "pattern", v)
		vm.setSlot(e.exc, "pos", Int(int64(re.pos)))
		return nil, e
	}
	vm.work(len(prog.ins))
	vm.charge(int64(200 + reInstSize*len(prog.ins)))
	if fl&reA == 0 {
		fl |= reU
	}
	p := &Pattern{src: s, flags: fl, prog: prog}
	if len(vm.interned) < 200 {
		vm.intern(key, obj(p))
	}
	return p, nil
}

func (vm *VM) runeIndex(s *Str, off int) int {
	if off < 0 {
		return -1
	}
	if s.ascii() {
		return off
	}
	vm.work(off / 64)
	return utf8.RuneCountInString(s.s[:off])
}

func (vm *VM) subject(v Value) (*Str, error) {
	s, ok := unwrapEnum(v).ref.(*Str)
	if !ok {
		return nil, vm.raise(excTypeError, "expected string or bytes-like object, got '%s'", typeName(v))
	}
	return s, nil
}

func (vm *VM) reMatch(p *Pattern, s *Str, pos, end int, mode reMode) (Value, error) {
	m := vm.newMatcher(p, s.s, end)
	if ok, err := m.find(p.prog, pos, mode, -1); err != nil || !ok {
		return None, err
	}
	return vm.newMatch(p, s, m.caps, m.last, pos, end), nil
}

func (vm *VM) newMatch(p *Pattern, s *Str, caps []int, last, pos, end int) Value {
	vm.charge(int64(120 + 8*len(caps)))
	return obj(&Match{p: p, s: s, caps: caps, last: last, pos: pos, end: end})
}

// reEach calls f for all non-overlapping matches. caps is only valid during
// the call.
func (vm *VM) reEach(p *Pattern, s *Str, pos, end int, f func(caps []int, last int) error) error {
	skip := -1
	m := vm.newMatcher(p, s.s, end)
	caps := m.caps
	for pos <= end {
		if ok, err := m.find(p.prog, pos, modeSearch, skip); err != nil || !ok {
			return err
		}
		if err := f(caps, m.last); err != nil {
			return noBreak(err)
		}
		pos, skip = caps[1], -1
		if caps[0] == caps[1] {
			skip = pos // the next match there must not be empty
		}
	}
	return nil
}

func (vm *VM) capture(s *Str, caps []int, g int, def Value) Value {
	a, b := caps[2*g], caps[2*g+1]
	if a < 0 || b < 0 {
		return def
	}
	return vm.sub(s.s[a:b])
}

func (m *Match) group(vm *VM, k Value) (int, error) {
	if s, ok := k.ref.(*Str); ok {
		if g, ok := m.p.prog.names[s.s]; ok {
			return g, nil
		}
		return 0, vm.raise(excIndexError, "no such group")
	}
	i, err := vm.index(k, "")
	if err != nil || i < 0 || i > m.p.prog.ngroup {
		return 0, vm.raise(excIndexError, "no such group")
	}
	return i, nil
}

func (m *Match) getItem(vm *VM, k Value) (Value, error) {
	g, err := m.group(vm, k)
	if err != nil {
		return None, err
	}
	return vm.capture(m.s, m.caps, g, None), nil
}

func (m *Match) repr(vm *VM) (string, error) {
	t := []rune(m.s.s[m.caps[0]:m.caps[1]])
	if len(t) > 50 {
		t = t[:50]
	}
	return fmt.Sprintf("<re.Match object; span=(%d, %d), match=%s>", vm.runeIndex(m.s, m.caps[0]), vm.runeIndex(m.s, m.caps[1]), quoteStr(string(t))), nil
}

func (m *Match) attr(vm *VM, n string) (Value, bool, error) {
	switch n {
	case "string":
		return obj(m.s), true, nil
	case "re":
		return obj(m.p), true, nil
	case "pos":
		return Int(int64(vm.runeIndex(m.s, m.pos))), true, nil
	case "endpos":
		return Int(int64(vm.runeIndex(m.s, m.end))), true, nil
	case "lastindex":
		if m.last == 0 {
			return None, true, nil
		}
		return Int(int64(m.last)), true, nil
	case "lastgroup":
		for k, g := range m.p.prog.names {
			if g == m.last {
				return vm.str(k), true, nil
			}
		}
		return None, true, nil
	}
	return Value{}, false, nil
}

// template is a parsed replacement string: literals and group numbers.
type tplPart struct {
	lit string
	g   int
}

func (vm *VM) parseTemplate(p *Pattern, t string) ([]tplPart, error) {
	if strings.IndexByte(t, '\\') < 0 {
		return []tplPart{{lit: t, g: -1}}, nil
	}
	bad := func(f string, a ...any) error {
		return vm.raise(excPattern, f, a...)
	}
	var out []tplPart
	var b strings.Builder
	add := func(g int) error {
		if g > p.prog.ngroup {
			return bad("invalid group reference %d", g)
		}
		if b.Len() > 0 {
			out = append(out, tplPart{lit: b.String(), g: -1})
			b.Reset()
		}
		out = append(out, tplPart{g: g})
		return nil
	}
	for i := 0; i < len(t); i++ {
		if t[i] != '\\' {
			b.WriteByte(t[i])
			continue
		}
		i++
		if i >= len(t) {
			return nil, bad("bad escape (end of pattern) at position %d", i-1)
		}
		switch c := t[i]; {
		case c == 'g':
			e := strings.IndexByte(t[i:], '>')
			if i+1 >= len(t) || t[i+1] != '<' || e < 0 {
				return nil, bad("missing <")
			}
			n := t[i+2 : i+e]
			g, ok := p.prog.names[n]
			if !ok {
				if n == "" || !isDigit(n[0]) {
					return nil, vm.raise(excIndexError, "unknown group name %s", quoteStr(n))
				}
				for _, d := range n {
					if d < '0' || d > '9' || g > 1000 {
						return nil, bad("bad character in group name %s", quoteStr(n))
					}
					g = g*10 + int(d-'0')
				}
			}
			if err := add(g); err != nil {
				return nil, err
			}
			i += e
		case c >= '1' && c <= '9':
			g := int(c - '0')
			if i+1 < len(t) && isDigit(t[i+1]) {
				g = g*10 + int(t[i+1]-'0')
				i++
			}
			if err := add(g); err != nil {
				return nil, err
			}
		case c == 'n':
			b.WriteByte('\n')
		case c == 't':
			b.WriteByte('\t')
		case c == 'r':
			b.WriteByte('\r')
		case c == '0':
			b.WriteByte(0)
		case c == '\\':
			b.WriteByte('\\')
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			return nil, bad("bad escape \\%c at position %d", c, i-1)
		default:
			b.WriteByte('\\')
			b.WriteByte(c)
		}
	}
	if b.Len() > 0 {
		out = append(out, tplPart{lit: b.String(), g: -1})
	}
	return out, nil
}

// grown checks the limits while a text is put together from many parts.
func (vm *VM) grown(b *strings.Builder) error {
	if err := vm.tick(); err != nil {
		return err
	}
	return vm.reserve(int64(2 * b.Len()))
}

func (vm *VM) reSub(p *Pattern, repl Value, s *Str, count int) (Value, int, error) {
	var tpl []tplPart
	fn := vm.callable(repl)
	if !fn {
		r, ok := repl.ref.(*Str)
		if !ok {
			return None, 0, vm.raise(excTypeError, "decoding to str: need a bytes-like object, %s found", typeName(repl))
		}
		t, err := vm.parseTemplate(p, r.s)
		if err != nil {
			return None, 0, err
		}
		tpl = t
	}
	var b strings.Builder
	prev, n := 0, 0
	err := vm.reEach(p, s, 0, len(s.s), func(caps []int, last int) error {
		b.WriteString(s.s[prev:caps[0]])
		prev = caps[1]
		n++
		if fn {
			v, err := vm.callArgs(repl, vm.newMatch(p, s, slices.Clone(caps), last, 0, len(s.s)))
			if err != nil {
				return err
			}
			r, ok := v.ref.(*Str)
			if !ok {
				return vm.raise(excTypeError, "expected str instance, %s found", typeName(v))
			}
			b.WriteString(r.s)
		} else {
			for _, t := range tpl {
				if err := vm.grown(&b); err != nil {
					return err
				}
				if t.g < 0 {
					b.WriteString(t.lit)
				} else if caps[2*t.g] >= 0 && caps[2*t.g+1] >= 0 {
					b.WriteString(s.s[caps[2*t.g]:caps[2*t.g+1]])
				}
			}
		}
		if err := vm.reserve(int64(2 * b.Len())); err != nil {
			return err
		}
		vm.work(1 + (caps[1]-caps[0])/64)
		if count > 0 && n >= count {
			return errBreak
		}
		return nil
	})
	if err != nil {
		return None, 0, err
	}
	if n == 0 {
		return obj(s), 0, nil
	}
	b.WriteString(s.s[prev:])
	return vm.str(b.String()), n, nil
}

func init() {
	// Each operation exists as a module function and as a pattern method.
	type op func(vm *VM, p *Pattern, a []Value, kw KW) (Value, error)
	window := func(vm *VM, s *Str, lo, hi Value) (int, int, error) {
		if lo.ref == nil && hi.ref == nil {
			return 0, len(s.s), nil
		}
		n := s.length()
		a, err := vm.optInt(lo, 0)
		if err != nil {
			return 0, 0, err
		}
		b, err := vm.optInt(hi, n)
		if err != nil {
			return 0, 0, err
		}
		a, b = min(max(a, 0), n), min(max(b, 0), n)
		if a > b {
			return 1, 0, nil
		}
		i := vm.byteOffset(s.s, a)
		return i, i + vm.byteOffset(s.s[i:], b-a), nil
	}
	matchOp := func(name string, mode reMode) op {
		return func(vm *VM, p *Pattern, a []Value, kw KW) (Value, error) {
			var q params
			if err := vm.parse(name, a, kw, &q, 1, "string", "pos", "endpos"); err != nil {
				return None, err
			}
			s, err := vm.subject(q[0])
			if err != nil {
				return None, err
			}
			lo, hi, err := window(vm, s, q[1], q[2])
			if err != nil || lo > hi {
				return None, err
			}
			return vm.reMatch(p, s, lo, hi, mode)
		}
	}
	ops := map[string]op{
		"match": matchOp("match", modeMatch), "fullmatch": matchOp("fullmatch", modeFull), "search": matchOp("search", modeSearch),
		"findall": func(vm *VM, p *Pattern, a []Value, kw KW) (Value, error) {
			var q params
			if err := vm.parse("findall", a, kw, &q, 1, "string", "pos", "endpos"); err != nil {
				return None, err
			}
			s, err := vm.subject(q[0])
			if err != nil {
				return None, err
			}
			lo, hi, err := window(vm, s, q[1], q[2])
			if err != nil {
				return None, err
			}
			l := vm.list(nil).ref.(*List)
			defer vm.pin(obj(l))()
			e := obj(emptyStr)
			return obj(l), vm.reEach(p, s, lo, hi, func(caps []int, _ int) error {
				if p.prog.ngroup <= 1 {
					return vm.push(l, vm.capture(s, caps, p.prog.ngroup, e))
				}
				t := make([]Value, p.prog.ngroup)
				for g := range t {
					t[g] = vm.capture(s, caps, g+1, e)
				}
				return vm.push(l, vm.tuple(t))
			})
		},
		"finditer": func(vm *VM, p *Pattern, a []Value, kw KW) (Value, error) {
			var q params
			if err := vm.parse("finditer", a, kw, &q, 1, "string", "pos", "endpos"); err != nil {
				return None, err
			}
			s, err := vm.subject(q[0])
			if err != nil {
				return None, err
			}
			lo, hi, err := window(vm, s, q[1], q[2])
			if err != nil {
				return None, err
			}
			pos, skip := lo, -1
			m := vm.newMatcher(p, s.s, hi)
			return vm.funcIter(clsIterator, []Value{obj(p), obj(s)}, func(vm *VM) (Value, bool, error) {
				if pos > hi {
					return Value{}, false, nil
				}
				if ok, err := m.find(p.prog, pos, modeSearch, skip); err != nil || !ok {
					return Value{}, false, err
				}
				caps := slices.Clone(m.caps)
				pos, skip = caps[1], -1
				if caps[0] == caps[1] {
					skip = pos
				}
				return vm.newMatch(p, s, caps, m.last, lo, hi), true, nil
			}), nil
		},
		"split": func(vm *VM, p *Pattern, a []Value, kw KW) (Value, error) {
			var q params
			if err := vm.parse("split", a, kw, &q, 1, "string", "maxsplit"); err != nil {
				return None, err
			}
			s, err := vm.subject(q[0])
			if err != nil {
				return None, err
			}
			limit, err := vm.optInt(q[1], 0)
			if err != nil {
				return None, err
			}
			l := vm.list(nil).ref.(*List)
			defer vm.pin(obj(l))()
			prev, n := 0, 0
			if limit >= 0 {
				err = vm.reEach(p, s, 0, len(s.s), func(caps []int, _ int) error {
					if err := vm.push(l, vm.sub(s.s[prev:caps[0]])); err != nil {
						return err
					}
					for g := 1; g <= p.prog.ngroup; g++ {
						if err := vm.push(l, vm.capture(s, caps, g, None)); err != nil {
							return err
						}
					}
					prev = caps[1]
					if n++; limit > 0 && n >= limit {
						return errBreak
					}
					return nil
				})
			}
			if err != nil {
				return None, err
			}
			return obj(l), vm.push(l, vm.sub(s.s[prev:]))
		},
	}
	subOp := func(name string) op {
		return func(vm *VM, p *Pattern, a []Value, kw KW) (Value, error) {
			var q params
			if err := vm.parse(name, a, kw, &q, 2, "repl", "string", "count"); err != nil {
				return None, err
			}
			s, err := vm.subject(q[1])
			if err != nil {
				return None, err
			}
			n, err := vm.optInt(q[2], 0)
			if err != nil {
				return None, err
			}
			r, k, err := vm.reSub(p, q[0], s, n)
			if err != nil {
				return None, err
			}
			if name == "subn" {
				return vm.tupleOf(r, Int(int64(k))), nil
			}
			return r, nil
		}
	}
	ops["sub"], ops["subn"] = subOp("sub"), subOp("subn")

	meth, fns := map[string]NativeFn{}, map[string]NativeFn{}
	flagPos := map[string]int{"sub": 4, "subn": 4, "split": 3}
	for n, f := range ops {
		meth[n] = func(vm *VM, a []Value, kw KW) (Value, error) { return f(vm, a[0].ref.(*Pattern), a[1:], kw) }
		fns[n] = func(vm *VM, a []Value, kw KW) (Value, error) {
			var pat, fl Value
			k := KW{}
			for i, x := range kw.names {
				switch x {
				case "pattern":
					pat = kw.vals[i]
				case "flags":
					fl = kw.vals[i]
				default:
					k.names, k.vals = append(k.names, x), append(k.vals, kw.vals[i])
				}
			}
			if pat.ref == nil {
				if len(a) == 0 {
					return None, vm.raise(excTypeError, "%s() missing 1 required positional argument: 'pattern'", n)
				}
				pat, a = a[0], a[1:]
			}
			at := flagPos[n]
			if at == 0 {
				at = 2
			}
			if len(a) == at {
				fl, a = a[at-1], a[:at-1]
			}
			flags, err := vm.optInt(fl, 0)
			if err != nil {
				return None, err
			}
			p, err := vm.reCompile(pat, flags)
			if err != nil {
				return None, err
			}
			return f(vm, p, a, k)
		}
	}
	def(clsPattern, meth)
	fns["compile"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		var q params
		if err := vm.parse("compile", a, kw, &q, 1, "pattern", "flags"); err != nil {
			return None, err
		}
		fl, err := vm.optInt(q[1], 0)
		if err != nil {
			return None, err
		}
		p, err := vm.reCompile(q[0], fl)
		if err != nil {
			return None, err
		}
		return obj(p), nil
	}
	fns["escape"] = one(func(vm *VM, v Value) (Value, error) {
		s, err := vm.strArg(v, "escape()")
		if err != nil {
			return None, err
		}
		vm.work(len(s) / 16)
		if err := vm.reserve(int64(2 * len(s))); err != nil {
			return None, err
		}
		var b strings.Builder
		for i := 0; i < len(s); i++ {
			if strings.IndexByte("()[]{}?*+-|^$\\.&~# \t\n\r\v\f", s[i]) >= 0 {
				b.WriteByte('\\')
			}
			b.WriteByte(s[i])
		}
		return vm.str(b.String()), nil
	}, "escape")
	fns["purge"] = func(vm *VM, a []Value, kw KW) (Value, error) { return None, nil }
	consts := map[string]Value{"error": obj(excPattern), "PatternError": obj(excPattern), "Pattern": obj(clsPattern), "Match": obj(clsMatch)}
	for _, f := range []struct {
		v int
		n []string
	}{{reI, []string{"I", "IGNORECASE"}}, {reM, []string{"M", "MULTILINE"}}, {reS, []string{"S", "DOTALL"}}, {reX, []string{"X", "VERBOSE"}},
		{reA, []string{"A", "ASCII"}}, {reU, []string{"U", "UNICODE"}}, {0, []string{"NOFLAG"}}} {
		for _, n := range f.n {
			consts[n] = Int(int64(f.v))
		}
	}
	shared("re", fns, consts)

	pos := func(name string, f func(vm *VM, m *Match, g int) Value) NativeFn {
		return func(vm *VM, a []Value, kw KW) (Value, error) {
			m := a[0].ref.(*Match)
			g := 0
			if len(a) > 1 {
				i, err := m.group(vm, a[1])
				if err != nil {
					return None, err
				}
				g = i
			}
			return f(vm, m, g), nil
		}
	}
	def(clsMatch, map[string]NativeFn{
		"group": func(vm *VM, a []Value, kw KW) (Value, error) {
			m := a[0].ref.(*Match)
			switch len(a) {
			case 1:
				return m.getItem(vm, Int(0))
			case 2:
				return m.getItem(vm, a[1])
			}
			out := make([]Value, len(a)-1)
			for i, k := range a[1:] {
				v, err := m.getItem(vm, k)
				if err != nil {
					return None, err
				}
				out[i] = v
			}
			return vm.tuple(out), nil
		},
		"groups": func(vm *VM, a []Value, kw KW) (Value, error) {
			var q params
			if err := vm.parse("groups", a[1:], kw, &q, 0, "default"); err != nil {
				return None, err
			}
			m := a[0].ref.(*Match)
			out := make([]Value, m.p.prog.ngroup)
			for i := range out {
				out[i] = vm.capture(m.s, m.caps, i+1, orNone(q[0]))
			}
			return vm.tuple(out), nil
		},
		"groupdict": func(vm *VM, a []Value, kw KW) (Value, error) {
			var q params
			if err := vm.parse("groupdict", a[1:], kw, &q, 0, "default"); err != nil {
				return None, err
			}
			m := a[0].ref.(*Match)
			d := vm.dict()
			for _, n := range m.p.prog.order {
				d.set(vm, vm.str(n), vm.capture(m.s, m.caps, m.p.prog.names[n], orNone(q[0])))
			}
			return obj(d), nil
		},
		"start": pos("start", func(vm *VM, m *Match, g int) Value { return Int(int64(vm.runeIndex(m.s, m.caps[2*g]))) }),
		"end":   pos("end", func(vm *VM, m *Match, g int) Value { return Int(int64(vm.runeIndex(m.s, m.caps[2*g+1]))) }),
		"span": pos("span", func(vm *VM, m *Match, g int) Value {
			return vm.tupleOf(Int(int64(vm.runeIndex(m.s, m.caps[2*g]))), Int(int64(vm.runeIndex(m.s, m.caps[2*g+1]))))
		}),
		"expand": func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) != 2 {
				return None, vm.raise(excTypeError, "expand() takes exactly one argument")
			}
			m := a[0].ref.(*Match)
			t, err := vm.strArg(a[1], "expand()")
			if err != nil {
				return None, err
			}
			parts, err := vm.parseTemplate(m.p, t)
			if err != nil {
				return None, err
			}
			var b strings.Builder
			for _, p := range parts {
				if err := vm.grown(&b); err != nil {
					return None, err
				}
				if p.g < 0 {
					b.WriteString(p.lit)
				} else {
					b.WriteString(vm.capture(m.s, m.caps, p.g, obj(emptyStr)).ref.(*Str).s)
				}
			}
			return vm.str(b.String()), nil
		},
	})
}
