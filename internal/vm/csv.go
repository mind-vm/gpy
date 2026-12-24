package vm

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// The csv module, and io.StringIO, which is mostly used with it.

const (
	quoteMinimal = iota
	quoteAll
	quoteNonNumeric
	quoteNone
	quoteStrings
	quoteNotNull
)

type csvDialect struct {
	hdr
	delim, quote, escape rune // quote and escape: 0 if unset
	term                 string
	quoting              int
	double, skip, strict bool
}

type csvReader struct {
	hdr
	it   Value
	d    *csvDialect
	line int
}

type csvWriter struct {
	hdr
	write Value
	d     *csvDialect
}

var (
	clsCSVDialect = newBuiltinClass("Dialect", "_csv", clsObject)
	clsCSVReader  = newBuiltinClass("reader", "_csv", clsObject)
	clsCSVWriter  = newBuiltinClass("writer", "_csv", clsObject)
	clsStringIO   = newBuiltinClass("StringIO", "_io", clsObject)
	excCSV        = func() *Class {
		c := excClass("Error", excException)
		c.module = "_csv"
		return c
	}()
)

func (*csvDialect) class() *Class    { return clsCSVDialect }
func (*csvReader) class() *Class     { return clsCSVReader }
func (*csvWriter) class() *Class     { return clsCSVWriter }
func (*csvDialect) trace(*tracer)    {}
func (r *csvReader) trace(t *tracer) { t.value(r.it); t.object(r.d) }
func (w *csvWriter) trace(t *tracer) { t.value(w.write); t.object(w.d) }

func (d *csvDialect) attr(vm *VM, n string) (Value, bool, error) {
	char := func(r rune) (Value, bool, error) {
		if r == 0 {
			return None, true, nil
		}
		return vm.str(string(r)), true, nil
	}
	switch n {
	case "delimiter":
		return char(d.delim)
	case "quotechar":
		return char(d.quote)
	case "escapechar":
		return char(d.escape)
	case "lineterminator":
		return vm.str(d.term), true, nil
	case "quoting":
		return Int(int64(d.quoting)), true, nil
	case "doublequote":
		return Bool(d.double), true, nil
	case "skipinitialspace":
		return Bool(d.skip), true, nil
	case "strict":
		return Bool(d.strict), true, nil
	}
	return Value{}, false, nil
}

func (r *csvReader) attr(vm *VM, n string) (Value, bool, error) {
	switch n {
	case "line_num":
		return Int(int64(r.line)), true, nil
	case "dialect":
		return obj(r.d), true, nil
	}
	return Value{}, false, nil
}

func (w *csvWriter) attr(vm *VM, n string) (Value, bool, error) {
	if n == "dialect" {
		return obj(w.d), true, nil
	}
	return Value{}, false, nil
}

var csvParams = []string{"delimiter", "doublequote", "escapechar", "lineterminator", "quotechar", "quoting", "skipinitialspace", "strict"}

// newDialect combines an object with dialect attributes and keywords.
func (vm *VM) newDialect(base Value, kw KW) (*csvDialect, error) {
	d := &csvDialect{delim: ',', quote: '"', term: "\r\n", double: true}
	if b, ok := base.ref.(*csvDialect); ok {
		if len(kw.names) == 0 {
			return b, nil
		}
		*d = *b
		d.hdr = hdr{}
	}
	vm.charge(120)
	vals := map[string]Value{}
	if _, ok := base.ref.(*csvDialect); !ok && base.ref != nil && !base.isNone() {
		for _, n := range csvParams {
			v, err := vm.getAttr(base, n)
			if err == nil {
				vals[n] = v
			} else if !vm.isExc(err, excAttributeError) {
				return nil, err
			}
		}
	}
	for i, n := range kw.names {
		if !slices.Contains(csvParams, n) {
			return nil, vm.raise(excTypeError, "this function got an unexpected keyword argument '%s'", n)
		}
		vals[n] = kw.vals[i]
	}
	quoteSet := false
	for _, n := range csvParams {
		v, ok := vals[n]
		if !ok {
			continue
		}
		var err error
		switch n {
		case "delimiter", "quotechar", "escapechar":
			var r rune
			or := " or None"
			if n == "delimiter" {
				or = ""
			}
			if s, ok := v.ref.(*Str); ok {
				if s.length() != 1 {
					return nil, vm.raise(excTypeError, "\"%s\" must be a unicode character%s, not a string of length %d", n, or, s.length())
				}
				r, _ = utf8.DecodeRuneInString(s.s)
			} else if !v.isNone() || or == "" {
				return nil, vm.raise(excTypeError, "\"%s\" must be a unicode character%s, not %s", n, or, typeName(v))
			}
			switch n {
			case "delimiter":
				d.delim = r
			case "quotechar":
				d.quote, quoteSet = r, true
			default:
				d.escape = r
			}
		case "lineterminator":
			s, ok := v.ref.(*Str)
			if !ok {
				return nil, vm.raise(excTypeError, "\"lineterminator\" must be a string, not %s", typeName(v))
			}
			d.term = s.s
		case "quoting":
			if _, ok := v.ref.(*intTag); !ok {
				return nil, vm.raise(excTypeError, "\"quoting\" must be an integer, not %s", typeName(v))
			}
			if i, _ := v.asInt(); i < 0 || i > quoteNotNull {
				return nil, vm.raise(excTypeError, "bad \"quoting\" value")
			}
			d.quoting = int(v.n)
		case "doublequote":
			d.double, err = vm.truth(v)
		case "skipinitialspace":
			d.skip, err = vm.truth(v)
		case "strict":
			d.strict, err = vm.truth(v)
		}
		if err != nil {
			return nil, err
		}
	}
	_, quotingSet := vals["quoting"]
	if d.quote == 0 {
		if quoteSet && !quotingSet {
			d.quoting = quoteNone
		} else if d.quoting != quoteNone {
			return nil, vm.raise(excTypeError, "quotechar must be set if quoting enabled")
		}
	}
	for _, c := range []struct {
		r rune
		n string
	}{{d.delim, "delimiter"}, {d.escape, "escapechar"}, {d.quote, "quotechar"}} {
		if c.r == '\n' || c.r == '\r' || c.r == ' ' && d.skip && c.n != "delimiter" {
			return nil, vm.raise(excValueError, "bad %s value", c.n)
		}
		if c.r != 0 && strings.ContainsRune(d.term, c.r) {
			return nil, vm.raise(excValueError, "bad %s or lineterminator value", c.n)
		}
	}
	switch {
	case d.delim == d.escape:
		return nil, vm.raise(excValueError, "bad delimiter or escapechar value")
	case d.delim == d.quote:
		return nil, vm.raise(excValueError, "bad delimiter or quotechar value")
	case d.escape != 0 && d.escape == d.quote:
		return nil, vm.raise(excValueError, "bad escapechar or quotechar value")
	}
	return d, nil
}

const csvFieldLimit = 128 << 10

type csvState uint8

const (
	csvStart csvState = iota
	csvField
	csvEscaped
	csvIn
	csvQuoted
	csvQuotedEscape
	csvQuoteSeen
	csvEnd
	csvAfterNewline
)

func (r *csvReader) next(vm *VM) (Value, bool, error) {
	if err := vm.enter(); err != nil { // the source may be another reader
		return Value{}, false, err
	}
	defer vm.leave()
	d := r.d
	row := vm.list(nil).ref.(*List)
	defer vm.pin(obj(row))()
	var field strings.Builder
	unquoted := true
	state := csvStart
	save := func() error {
		s := field.String()
		field = strings.Builder{}
		v := Value{}
		if unquoted {
			switch {
			case s == "" && (d.quoting == quoteNotNull || d.quoting == quoteStrings):
				v = None
			case s != "" && (d.quoting == quoteNonNumeric || d.quoting == quoteStrings):
				f, err := vm.parseFloat(s)
				if err != nil {
					return err
				}
				v = f
			}
		}
		unquoted = true
		if v.ref == nil {
			v = vm.str(s)
		}
		return vm.push(row, v)
	}
	add := func(c rune) error {
		if field.Len() >= csvFieldLimit {
			return vm.raise(excCSV, "field larger than field limit (%d)", csvFieldLimit)
		}
		field.WriteRune(c)
		return nil
	}
	const eol = rune(-1)
	step := func(c rune) error {
		newline := c == '\n' || c == '\r'
		finish := func() error {
			state = csvEnd
			if c == eol {
				state = csvStart
			}
			return save()
		}
		switch state {
		case csvAfterNewline:
			if c == eol {
				return nil
			}
			state = csvIn
		case csvStart:
			if c == eol {
				return nil
			}
			if newline {
				state = csvEnd
				return nil
			}
			state = csvField
		}
		switch state {
		case csvField:
			switch {
			case newline || c == eol:
				return finish()
			case c == d.quote && d.quoting != quoteNone:
				unquoted, state = false, csvQuoted
			case c == d.escape && c != 0:
				state = csvEscaped
			case c == ' ' && d.skip:
			case c == d.delim:
				return save()
			default:
				state = csvIn
				return add(c)
			}
		case csvEscaped:
			state = csvIn
			if newline {
				state = csvAfterNewline
			} else if c == eol {
				c = '\n'
			}
			return add(c)
		case csvIn:
			switch {
			case newline || c == eol:
				return finish()
			case c == d.escape && c != 0:
				state = csvEscaped
			case c == d.delim:
				state = csvField
				return save()
			default:
				return add(c)
			}
		case csvQuoted:
			switch {
			case c == eol:
			case c == d.escape && c != 0:
				state = csvQuotedEscape
			case c == d.quote && d.quoting != quoteNone:
				state = csvIn
				if d.double {
					state = csvQuoteSeen
				}
			default:
				return add(c)
			}
		case csvQuotedEscape:
			if c == eol {
				c = '\n'
			}
			state = csvQuoted
			return add(c)
		case csvQuoteSeen:
			switch {
			case c == d.quote && d.quoting != quoteNone:
				state = csvQuoted
				return add(c)
			case c == d.delim:
				state = csvField
				return save()
			case newline || c == eol:
				return finish()
			case d.strict:
				return vm.raise(excCSV, "'%c' expected after '%c'", d.delim, d.quote)
			}
			state = csvIn
			return add(c)
		case csvEnd:
			if c == eol {
				state = csvStart
			} else if !newline {
				return vm.raise(excCSV, "new-line character seen in unquoted field - do you need to open the file with newline=''?")
			}
		}
		return nil
	}
	for {
		v, ok, err := vm.nextValue(r.it)
		if err != nil {
			return Value{}, false, err
		}
		if !ok {
			if field.Len() == 0 && state != csvQuoted {
				return Value{}, false, nil
			}
			if d.strict {
				return Value{}, false, vm.raise(excCSV, "unexpected end of data")
			}
			return obj(row), true, save()
		}
		line, ok := unwrapEnum(v).ref.(*Str)
		if !ok {
			return Value{}, false, vm.raise(excCSV, "iterator should return strings, not %s (the file should be opened in text mode)", typeName(v))
		}
		r.line++
		if err := vm.workCheck(len(line.s)/8 + 1); err != nil {
			return Value{}, false, err
		}
		if state == csvStart && r.fast(line.s) {
			s := strings.TrimRight(line.s, "\r\n")
			for s != "" || field.Len() > 0 {
				f, rest, more := strings.Cut(s, string(d.delim))
				if len(f) > csvFieldLimit {
					return Value{}, false, vm.raise(excCSV, "field larger than field limit (%d)", csvFieldLimit)
				}
				if err := vm.push(row, vm.sub(f)); err != nil {
					return Value{}, false, err
				}
				if s = rest; !more {
					break
				}
				if rest == "" {
					return obj(row), true, vm.push(row, obj(emptyStr))
				}
			}
			return obj(row), true, nil
		}
		for _, c := range line.s {
			if err := step(c); err != nil {
				return Value{}, false, err
			}
		}
		if err := step(eol); err != nil {
			return Value{}, false, err
		}
		if err := vm.reserve(int64(field.Len())); err != nil {
			return Value{}, false, err
		}
		if state == csvStart {
			return obj(row), true, nil
		}
	}
}

// fast reports whether a line can simply be split at the delimiters.
func (r *csvReader) fast(s string) bool {
	d := r.d
	if d.skip || d.quoting > quoteAll && d.quoting != quoteNone {
		return false
	}
	if d.quoting != quoteNone && d.quote != 0 && strings.ContainsRune(s, d.quote) || d.escape != 0 && strings.ContainsRune(s, d.escape) {
		return false
	}
	return !strings.ContainsAny(strings.TrimRight(s, "\r\n"), "\r\n")
}

// row formats one record.
func (w *csvWriter) row(vm *VM, v Value) (string, error) {
	d := w.d
	it, err := vm.iter(v)
	if err != nil {
		if vm.isExc(err, excTypeError) {
			return "", vm.raise(excCSV, "iterable expected, not %s", typeName(v))
		}
		return "", err
	}
	defer vm.pin(it)()
	var b strings.Builder
	n, null := 0, false
	add := func(s string, quoted bool) error {
		var f strings.Builder
		if s == "" && d.delim == ' ' && d.skip {
			if d.quoting == quoteNone {
				return vm.raise(excCSV, "empty field must be quoted if delimiter is a space and skipinitialspace is true")
			}
			quoted = true
		}
		for _, c := range s {
			if c == d.delim || c == d.escape && c != 0 || c == d.quote && c != 0 || c == '\n' || c == '\r' || strings.ContainsRune(d.term, c) {
				escape := d.quoting == quoteNone
				if !escape {
					if c == d.quote {
						if d.double {
							f.WriteRune(c)
						} else {
							escape = true
						}
					} else if c == d.escape && c != 0 {
						escape = true
					}
					quoted = quoted || !escape
				}
				if escape {
					if d.escape == 0 {
						return vm.raise(excCSV, "need to escape, but no escapechar set")
					}
					f.WriteRune(d.escape)
				}
			}
			f.WriteRune(c)
		}
		if n > 0 {
			b.WriteRune(d.delim)
		}
		n++
		if quoted {
			b.WriteRune(d.quote)
		}
		b.WriteString(f.String())
		if quoted {
			b.WriteRune(d.quote)
		}
		if err := vm.reserve(int64(2 * b.Len())); err != nil {
			return err
		}
		return vm.workCheck(len(s)/8 + 1)
	}
	for {
		x, ok, err := vm.nextValue(it)
		if err != nil {
			return "", err
		}
		if !ok {
			break
		}
		_, isStr := unwrapEnum(x).ref.(*Str)
		quoted := d.quoting == quoteAll || d.quoting == quoteStrings && isStr || d.quoting == quoteNotNull && !x.isNone()
		if d.quoting == quoteNonNumeric {
			_, isDec := x.ref.(*Decimal)
			quoted = !isNumber(x) && !isDec
			if o, ok := x.ref.(*Instance); ok {
				for _, m := range []string{"__int__", "__float__", "__index__"} {
					if _, ok := vm.lookup(o.cls, m); ok {
						quoted = false
					}
				}
			}
		}
		s := ""
		null = x.isNone()
		if !null {
			if s, err = vm.toStr(x); err != nil {
				return "", err
			}
		}
		if err := add(s, quoted); err != nil {
			return "", err
		}
	}
	if n > 0 && b.Len() == 0 {
		if d.quoting == quoteNone || null && (d.quoting == quoteStrings || d.quoting == quoteNotNull) {
			return "", vm.raise(excCSV, "single empty field record must be quoted")
		}
		n = 0
		if err := add("", true); err != nil {
			return "", err
		}
	}
	return b.String() + d.term, nil
}

// ---- io.StringIO ----

type stringIO struct {
	hdr
	b      []byte
	pos    int // in bytes
	closed bool
}

func (*stringIO) class() *Class     { return clsStringIO }
func (f *stringIO) trace(t *tracer) { t.size += int64(cap(f.b)) }

func (f *stringIO) check(vm *VM) error {
	if f.closed {
		return vm.raise(excValueError, "I/O operation on closed file")
	}
	return nil
}

func (f *stringIO) attr(vm *VM, n string) (Value, bool, error) {
	switch n {
	case "closed":
		return Bool(f.closed), true, nil
	case "newlines", "encoding", "errors":
		return None, true, nil
	case "line_buffering":
		return False, true, nil
	}
	return Value{}, false, nil
}

func (f *stringIO) write(vm *VM, s string) error {
	need := f.pos + len(s)
	if need > cap(f.b) {
		n := need + need/2 + 64
		if err := vm.reserve(int64(n)); err != nil {
			return err
		}
		vm.charge(int64(n))
		b := make([]byte, len(f.b), n)
		copy(b, f.b)
		f.b = b
		vm.work(n / 256)
	}
	if err := vm.workCheck(len(s)/64 + 1); err != nil {
		return err
	}
	if f.pos == len(f.b) {
		f.b = append(f.b, s...)
	} else { // overwrite as many characters as are written
		rest := f.b[f.pos:]
		k := vm.byteOffset(string(rest), utf8.RuneCountInString(s))
		if err := vm.workCheck(len(rest) / 64); err != nil {
			return err
		}
		tail := append([]byte(nil), rest[k:]...)
		f.b = append(append(f.b[:f.pos], s...), tail...)
	}
	f.pos += len(s)
	return nil
}

// line returns the next line including its end, at most limit characters.
func (f *stringIO) line(vm *VM, limit int) string {
	rest := f.b[f.pos:]
	n := slices.Index(rest, '\n') + 1
	if n == 0 {
		n = len(rest)
	}
	if limit >= 0 && limit < n {
		n = min(n, vm.byteOffset(string(rest[:n]), limit))
	}
	f.pos += n
	vm.work(n / 32)
	return string(rest[:n])
}

func (f *stringIO) next(vm *VM) (Value, bool, error) {
	if err := f.check(vm); err != nil {
		return Value{}, false, err
	}
	s := f.line(vm, -1)
	return vm.str(s), s != "", nil
}

func init() {
	clsStringIO.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("StringIO", a, kw, &p, 0, "initial_value", "newline"); err != nil {
			return None, err
		}
		f := &stringIO{}
		vm.charge(80)
		if p[0].ref != nil && !p[0].isNone() {
			s, ok := p[0].ref.(*Str)
			if !ok {
				return None, vm.raise(excTypeError, "initial_value must be str or None, not %s", typeName(p[0]))
			}
			t := s.s
			if p[1].ref != nil && p[1].isNone() {
				t = strings.ReplaceAll(strings.ReplaceAll(t, "\r\n", "\n"), "\r", "\n")
			}
			if err := f.write(vm, t); err != nil {
				return None, err
			}
			f.pos = 0
		}
		return obj(f), nil
	}
	meth := func(name string, need, most int, f func(vm *VM, f *stringIO, a []Value) (Value, error)) {
		def(clsStringIO, map[string]NativeFn{name: func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a)-1 < need || len(a)-1 > most || len(kw.names) > 0 {
				return None, vm.raise(excTypeError, "StringIO.%s() got an invalid number of arguments (%d given)", name, len(a)-1+len(kw.names))
			}
			o := a[0].ref.(*stringIO)
			if name != "close" && name != "__exit__" {
				if err := o.check(vm); err != nil {
					return None, err
				}
			}
			return f(vm, o, a[1:])
		}})
	}
	optional := func(vm *VM, a []Value) (int, error) {
		if len(a) == 0 {
			return -1, nil
		}
		return vm.optInt(a[0], -1)
	}
	meth("write", 1, 1, func(vm *VM, f *stringIO, a []Value) (Value, error) {
		s, ok := unwrapEnum(a[0]).ref.(*Str)
		if !ok {
			return None, vm.raise(excTypeError, "string argument expected, got '%s'", typeName(a[0]))
		}
		return Int(int64(s.length())), f.write(vm, s.s)
	})
	meth("writelines", 1, 1, func(vm *VM, f *stringIO, a []Value) (Value, error) {
		return None, vm.each(a[0], func(v Value) error {
			s, ok := unwrapEnum(v).ref.(*Str)
			if !ok {
				return vm.raise(excTypeError, "string argument expected, got '%s'", typeName(v))
			}
			return f.write(vm, s.s)
		})
	})
	meth("getvalue", 0, 0, func(vm *VM, f *stringIO, a []Value) (Value, error) {
		if err := vm.reserve(int64(len(f.b))); err != nil {
			return None, err
		}
		vm.work(len(f.b) / 256)
		return vm.str(string(f.b)), nil
	})
	meth("read", 0, 1, func(vm *VM, f *stringIO, a []Value) (Value, error) {
		n, err := optional(vm, a)
		if err != nil {
			return None, err
		}
		rest := f.b[f.pos:]
		if err := vm.reserve(int64(len(rest))); err != nil {
			return None, err
		}
		s := string(rest)
		if n >= 0 {
			s = strings.Clone(s[:vm.byteOffset(s, n)])
		}
		f.pos += len(s)
		return vm.str(s), vm.workCheck(len(rest) / 256)
	})
	meth("readline", 0, 1, func(vm *VM, f *stringIO, a []Value) (Value, error) {
		n, err := optional(vm, a)
		return vm.str(f.line(vm, n)), err
	})
	meth("readlines", 0, 1, func(vm *VM, f *stringIO, a []Value) (Value, error) {
		l := vm.list(nil).ref.(*List)
		defer vm.pin(obj(l))()
		for f.pos < len(f.b) {
			if err := vm.push(l, vm.str(f.line(vm, -1))); err != nil {
				return None, err
			}
		}
		return obj(l), nil
	})
	meth("tell", 0, 0, func(vm *VM, f *stringIO, a []Value) (Value, error) {
		return Int(int64(utf8.RuneCount(f.b[:f.pos]))), vm.workCheck(f.pos / 64)
	})
	meth("seek", 1, 2, func(vm *VM, f *stringIO, a []Value) (Value, error) {
		n, err := vm.index(a[0], "")
		if err != nil {
			return None, err
		}
		whence := 0
		if len(a) > 1 {
			if whence, err = vm.index(a[1], ""); err != nil {
				return None, err
			}
		}
		switch {
		case whence == 0 && n < 0:
			return None, vm.raise(excValueError, "Negative seek position %d", n)
		case whence < 0 || whence > 2:
			return None, vm.raise(excValueError, "Invalid whence (%d, should be 0, 1 or 2)", whence)
		case whence > 0 && n != 0:
			return None, vm.raise(excOSError, "Can't do nonzero cur-relative seeks")
		case whence == 0: // positions beyond the end are not supported
			f.pos = vm.byteOffset(string(f.b), n)
		case whence == 2:
			f.pos = len(f.b)
		}
		return Int(int64(utf8.RuneCount(f.b[:f.pos]))), vm.workCheck(len(f.b) / 64)
	})
	meth("truncate", 0, 1, func(vm *VM, f *stringIO, a []Value) (Value, error) {
		n, err := optional(vm, a)
		if err != nil {
			return None, err
		}
		at := f.pos
		if n >= 0 {
			at = vm.byteOffset(string(f.b), n)
		}
		f.b = f.b[:at]
		f.pos = min(f.pos, at)
		return Int(int64(utf8.RuneCount(f.b))), vm.workCheck(len(f.b) / 64)
	})
	yes := func(v Value) func(vm *VM, f *stringIO, a []Value) (Value, error) {
		return func(*VM, *stringIO, []Value) (Value, error) { return v, nil }
	}
	meth("flush", 0, 0, yes(None))
	meth("readable", 0, 0, yes(True))
	meth("writable", 0, 0, yes(True))
	meth("seekable", 0, 0, yes(True))
	meth("isatty", 0, 0, yes(False))
	meth("close", 0, 0, func(vm *VM, f *stringIO, a []Value) (Value, error) {
		f.closed, f.b, f.pos = true, nil, 0
		return None, nil
	})
	meth("__enter__", 0, 0, func(vm *VM, f *stringIO, a []Value) (Value, error) { return obj(f), nil })
	meth("__exit__", 0, 3, func(vm *VM, f *stringIO, a []Value) (Value, error) {
		f.closed, f.b, f.pos = true, nil, 0
		return None, nil
	})
	shared("_io", nil, map[string]Value{"StringIO": obj(clsStringIO)})

	// ---- _csv ----
	dialect := func(vm *VM, a []Value, kw KW) (*csvDialect, error) {
		var base Value
		if len(a) > 0 {
			base = a[0]
		}
		return vm.newDialect(base, kw)
	}
	def(clsCSVWriter, map[string]NativeFn{
		"writerow": func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) != 2 {
				return None, vm.raise(excTypeError, "_csv.writer.writerow() takes exactly one argument (%d given)", len(a)-1)
			}
			w := a[0].ref.(*csvWriter)
			s, err := w.row(vm, a[1])
			if err != nil {
				return None, err
			}
			return vm.callArgs(w.write, vm.str(s))
		},
		"writerows": func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) != 2 {
				return None, vm.raise(excTypeError, "_csv.writer.writerows() takes exactly one argument (%d given)", len(a)-1)
			}
			w := a[0].ref.(*csvWriter)
			return None, vm.each(a[1], func(v Value) error {
				s, err := w.row(vm, v)
				if err != nil {
					return err
				}
				_, err = vm.callArgs(w.write, vm.str(s))
				return err
			})
		},
	})
	shared("_csv", map[string]NativeFn{
		"make_dialect": func(vm *VM, a []Value, kw KW) (Value, error) { d, err := dialect(vm, a, kw); return obj(d), err },
		"make_reader": func(vm *VM, a []Value, kw KW) (Value, error) {
			it, err := vm.iter(a[0])
			if err != nil {
				return None, err
			}
			defer vm.pin(it)()
			d, err := dialect(vm, a[1:], kw)
			vm.charge(80)
			return obj(&csvReader{it: it, d: d}), err
		},
		"make_writer": func(vm *VM, a []Value, kw KW) (Value, error) {
			w, err := vm.getAttr(a[0], "write")
			if err != nil || !vm.callable(w) {
				if err != nil && !vm.isExc(err, excAttributeError) {
					return None, err
				}
				return None, vm.raise(excTypeError, "argument 1 must have a \"write\" method")
			}
			defer vm.pin(w)()
			d, err := dialect(vm, a[1:], kw)
			vm.charge(80)
			return obj(&csvWriter{write: w, d: d}), err
		},
	}, map[string]Value{"Error": obj(excCSV), "Dialect": obj(clsCSVDialect), "QUOTE_MINIMAL": Int(quoteMinimal), "QUOTE_ALL": Int(quoteAll),
		"QUOTE_NONNUMERIC": Int(quoteNonNumeric), "QUOTE_NONE": Int(quoteNone), "QUOTE_STRINGS": Int(quoteStrings), "QUOTE_NOTNULL": Int(quoteNotNull)})
}
