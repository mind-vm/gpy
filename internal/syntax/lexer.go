package syntax

import (
	"math/big"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type kind uint8

const (
	tEOF kind = iota
	tNewline
	tIndent
	tDedent
	tName
	tKeyword
	tNumber
	tString
	tFString
	tOp
)

type token struct {
	kind  kind
	text  string
	val   any // number value, string, []byte
	raw   bool
	pos   Pos
	start int // byte offsets into the source
	end   int
}

var keywords = map[string]bool{
	"False": true, "None": true, "True": true, "and": true, "as": true, "assert": true, "async": true,
	"await": true, "break": true, "class": true, "continue": true, "def": true, "del": true, "elif": true,
	"else": true, "except": true, "finally": true, "for": true, "from": true, "global": true, "if": true,
	"import": true, "in": true, "is": true, "lambda": true, "nonlocal": true, "not": true, "or": true,
	"pass": true, "raise": true, "return": true, "try": true, "while": true, "with": true, "yield": true,
}

const (
	maxIndent  = 100
	maxBracket = 200
)

type lexer struct {
	file    string
	src     string
	i       int
	line    int32
	bol     int // offset of the current line start
	colOff  int32
	parens  []byte
	indent  []int
	toks    []token
	ignore  map[int32]bool
	escapes []Pos // see Module.Escapes
}

func (l *lexer) pos() Pos { return Pos{l.line, int32(l.i-l.bol) + 1 + l.colOff} }

func (l *lexer) fail(p Pos, msg string) { panic(&Error{File: l.file, Pos: p, Msg: msg}) }

func (l *lexer) newline() { l.line++; l.bol = l.i; l.colOff = 0 }

func (l *lexer) add(k kind, start int, p Pos) *token {
	l.toks = append(l.toks, token{kind: k, text: l.src[start:l.i], pos: p, start: start, end: l.i})
	return &l.toks[len(l.toks)-1]
}

// run tokenizes the source. In expression mode (f-string fields) no
// indentation handling takes place and newlines are ignored.
func (l *lexer) run(exprMode bool) []token {
	l.indent = []int{0}
	if exprMode {
		l.parens = append(l.parens, '{')
	}
	atBOL := !exprMode
	for {
		if atBOL {
			atBOL = false
			if !l.indentation() {
				if l.i >= len(l.src) {
					break
				}
				atBOL = true
				continue
			}
		}
		for l.i < len(l.src) && (l.src[l.i] == ' ' || l.src[l.i] == '\t' || l.src[l.i] == '\f' || l.src[l.i] == '\r') {
			l.i++
		}
		if l.i >= len(l.src) {
			break
		}
		c := l.src[l.i]
		switch {
		case c == '#':
			l.comment()
		case c == '\n':
			p := l.pos()
			st := l.i
			l.i++
			if len(l.parens) == 0 {
				l.add(tNewline, st, p)
				atBOL = true
			}
			l.newline()
		case c == '\\':
			j := l.i + 1
			if j < len(l.src) && l.src[j] == '\r' {
				j++
			}
			if j >= len(l.src) || l.src[j] != '\n' {
				l.fail(l.pos(), "unexpected character after line continuation character")
			}
			l.i = j + 1
			l.newline()
		case c >= '0' && c <= '9' || c == '.' && l.i+1 < len(l.src) && isDigit(l.src[l.i+1]):
			l.number()
		case c == '"' || c == '\'':
			l.str("")
		case c == '_' || c >= utf8.RuneSelf || isAlpha(c):
			l.name()
		default:
			l.op()
		}
	}
	p := l.pos()
	if len(l.parens) > 0 && !exprMode {
		l.fail(p, "'"+string(l.parens[len(l.parens)-1])+"' was never closed")
	}
	if !exprMode {
		if n := len(l.toks); n > 0 && l.toks[n-1].kind != tNewline {
			l.add(tNewline, l.i, p)
		}
		for len(l.indent) > 1 {
			l.indent = l.indent[:len(l.indent)-1]
			l.add(tDedent, l.i, p)
		}
	}
	l.add(tEOF, l.i, p)
	return l.toks
}

func (l *lexer) comment() {
	st := l.i
	for l.i < len(l.src) && l.src[l.i] != '\n' {
		l.i++
	}
	t := strings.TrimSpace(strings.TrimLeft(l.src[st:l.i], "#"))
	if l.ignore != nil && (strings.HasPrefix(t, "type: ignore") || strings.HasPrefix(t, "noqa")) {
		l.ignore[l.line] = true
	}
}

// indentation handles leading whitespace; it reports false for blank lines.
func (l *lexer) indentation() bool {
	w := 0
	for l.i < len(l.src) {
		switch l.src[l.i] {
		case ' ':
			w++
		case '\t':
			w = (w/8 + 1) * 8
		case '\f', '\r':
		default:
			goto done
		}
		l.i++
	}
done:
	if l.i >= len(l.src) {
		return false
	}
	if l.src[l.i] == '#' {
		l.comment()
		if l.i >= len(l.src) {
			return false
		}
	}
	if l.src[l.i] == '\n' {
		l.i++
		l.newline()
		return false
	}
	top := l.indent[len(l.indent)-1]
	if w > top {
		if len(l.indent) >= maxIndent {
			l.fail(l.pos(), "too many levels of indentation")
		}
		l.indent = append(l.indent, w)
		l.add(tIndent, l.i, l.pos())
	}
	for w < top {
		l.indent = l.indent[:len(l.indent)-1]
		top = l.indent[len(l.indent)-1]
		if w > top {
			l.fail(l.pos(), "unindent does not match any outer indentation level")
		}
		l.add(tDedent, l.i, l.pos())
	}
	return true
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
func isAlpha(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func (l *lexer) name() {
	st, p := l.i, l.pos()
	for l.i < len(l.src) {
		c := l.src[l.i]
		if c == '_' || isAlpha(c) || isDigit(c) {
			l.i++
			continue
		}
		if c < utf8.RuneSelf {
			break
		}
		r, n := utf8.DecodeRuneInString(l.src[l.i:])
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.Is(unicode.Mn, r) {
			if l.i == st {
				l.fail(p, "invalid character '"+string(r)+"'")
			}
			break
		}
		l.i += n
	}
	word := l.src[st:l.i]
	if l.i < len(l.src) && (l.src[l.i] == '"' || l.src[l.i] == '\'') && len(word) <= 2 {
		switch lw := strings.ToLower(word); lw {
		case "r", "u", "b", "f", "br", "rb", "fr", "rf":
			l.i = st
			l.str(lw)
			return
		}
	}
	k := tName
	if keywords[word] {
		k = tKeyword
	}
	l.add(k, st, p)
}

func (l *lexer) number() {
	st, p := l.i, l.pos()
	s := l.src
	if s[l.i] == '0' && l.i+1 < len(s) && strings.IndexByte("xXoObB", s[l.i+1]) >= 0 {
		l.i += 2
		for l.i < len(s) && (isDigit(s[l.i]) || isAlpha(s[l.i]) || s[l.i] == '_') {
			l.i++
		}
		b, ok := new(big.Int).SetString(s[st:l.i], 0)
		if !ok {
			l.fail(p, "invalid number literal")
		}
		l.add(tNumber, st, p).val = normInt(b)
		return
	}
	isFloat := false
	digits := func() {
		for l.i < len(s) && (isDigit(s[l.i]) || s[l.i] == '_') {
			l.i++
		}
	}
	digits()
	if l.i < len(s) && s[l.i] == '.' {
		isFloat = true
		l.i++
		digits()
	}
	if l.i < len(s) && (s[l.i] == 'e' || s[l.i] == 'E') {
		j := l.i + 1
		if j < len(s) && (s[j] == '+' || s[j] == '-') {
			j++
		}
		if j < len(s) && isDigit(s[j]) {
			isFloat = true
			l.i = j
			digits()
		}
	}
	if l.i < len(s) && (isAlpha(s[l.i]) || s[l.i] == '_') {
		// "1if x" style is deprecated; complex literals are not supported.
		l.fail(p, "invalid number literal")
	}
	txt := strings.ReplaceAll(s[st:l.i], "_", "")
	if isFloat {
		f, err := strconv.ParseFloat(txt, 64)
		if err != nil && f == 0 {
			l.fail(p, "invalid number literal")
		}
		l.add(tNumber, st, p).val = f
		return
	}
	if len(txt) > 1 && txt[0] == '0' && strings.Trim(txt, "0") != "" {
		l.fail(p, "leading zeros in decimal integer literals are not permitted")
	}
	if len(txt) > 4300 {
		l.fail(p, "integer literal too large")
	}
	b, _ := new(big.Int).SetString(txt, 10)
	l.add(tNumber, st, p).val = normInt(b)
}

func normInt(b *big.Int) any {
	if b.IsInt64() {
		return b.Int64()
	}
	return b
}

// str scans a string literal; prefix is the lower-cased prefix at l.i.
func (l *lexer) str(prefix string) {
	st, p := l.i, l.pos()
	l.i += len(prefix)
	raw := strings.Contains(prefix, "r")
	isF := strings.Contains(prefix, "f")
	isB := strings.Contains(prefix, "b")
	q := l.src[l.i]
	triple := strings.HasPrefix(l.src[l.i:], strings.Repeat(string(q), 3))
	if triple {
		l.i += 3
	} else {
		l.i++
	}
	body := l.i
	l.scanString(q, triple, isF, raw, p, 0)
	content := l.src[body:l.i]
	if triple && !raw && !isB && strings.Contains(content, "\n") && hasNewlineEscape(content) {
		l.escapes = append(l.escapes, p)
	}
	if triple {
		l.i += 3
	} else {
		l.i++
	}
	if isF {
		t := l.add(tFString, st, p)
		t.raw = raw
		t.val = [2]int{body, body + len(content)}
		return
	}
	content = strings.ReplaceAll(content, "\r\n", "\n")
	if !raw {
		content = l.unescape(content, isB, p)
	}
	t := l.add(tString, st, p)
	if isB {
		t.val = []byte(content)
	} else {
		t.val = strings.ToValidUTF8(content, "\uFFFD")
	}
}

// hasNewlineEscape looks for \n, but not for an escaped backslash before n.
func hasNewlineEscape(s string) bool {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '\\' {
			if s[i+1] == 'n' {
				return true
			}
			i++
		}
	}
	return false
}

// scanString moves l.i to the closing quote.
func (l *lexer) scanString(q byte, triple, isF, raw bool, p Pos, depth int) {
	if depth > 10 {
		l.fail(p, "f-string: expressions nested too deeply")
	}
	for {
		if l.i >= len(l.src) {
			l.fail(p, "unterminated string literal")
		}
		c := l.src[l.i]
		switch {
		case c == '\\':
			l.i++
			if l.i < len(l.src) {
				if l.src[l.i] == '\n' {
					l.i++
					l.newline()
				} else {
					l.i++
				}
			}
		case c == '\n':
			if !triple {
				l.fail(p, "unterminated string literal")
			}
			l.i++
			l.newline()
		case c == q:
			if !triple || strings.HasPrefix(l.src[l.i:], strings.Repeat(string(q), 3)) {
				return
			}
			l.i++
		case isF && c == '{':
			if l.i+1 < len(l.src) && l.src[l.i+1] == '{' {
				l.i += 2
				continue
			}
			l.i++
			l.skipField(q, triple, p, depth)
		default:
			l.i++
		}
	}
}

// skipField skips a replacement field up to and including its closing brace.
func (l *lexer) skipField(q byte, triple bool, p Pos, depth int) {
	nest := 0
	for l.i < len(l.src) {
		c := l.src[l.i]
		switch c {
		case '\'', '"':
			if c == q && !triple {
				// Same quote: nested literal (Python 3.12+), if it closes on this line.
				rest := l.src[l.i+1:]
				if e := strings.IndexByte(rest, c); e < 0 || strings.IndexByte(rest[:e], '\n') >= 0 {
					l.fail(p, "f-string: expecting '}'")
				}
			}
			t3 := strings.HasPrefix(l.src[l.i:], strings.Repeat(string(c), 3))
			f := l.i > 0 && (l.src[l.i-1] == 'f' || l.src[l.i-1] == 'F')
			n := 1
			if t3 {
				n = 3
			}
			l.i += n
			l.scanString(c, t3, f, false, p, depth+1)
			l.i += n
			continue
		case '(', '[', '{':
			nest++
		case ')', ']':
			nest--
		case '}':
			if nest <= 0 {
				l.i++
				return
			}
			nest--
		case '\n':
			l.i++
			l.newline()
			continue
		}
		l.i++
	}
	l.fail(p, "f-string: expecting '}'")
}

func (l *lexer) unescape(s string, isB bool, p Pos) string {
	if strings.IndexByte(s, '\\') < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	hex := func(i, n int) (int, bool) {
		if i+n > len(s) {
			return 0, false
		}
		v, err := strconv.ParseUint(s[i:i+n], 16, 32)
		return int(v), err == nil
	}
	put := func(v int) {
		if isB {
			b.WriteByte(byte(v))
		} else {
			b.WriteRune(rune(v))
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 >= len(s) {
			b.WriteByte(c)
			continue
		}
		i++
		switch e := s[i]; e {
		case '\n':
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case '\\', '\'', '"':
			b.WriteByte(e)
		case 'a':
			b.WriteByte(7)
		case 'b':
			b.WriteByte(8)
		case 'f':
			b.WriteByte(12)
		case 'v':
			b.WriteByte(11)
		case '0', '1', '2', '3', '4', '5', '6', '7':
			v, n := 0, 0
			for n < 3 && i < len(s) && s[i] >= '0' && s[i] <= '7' {
				v = v*8 + int(s[i]-'0')
				i++
				n++
			}
			i--
			put(v)
		case 'x', 'u', 'U':
			n := map[byte]int{'x': 2, 'u': 4, 'U': 8}[e]
			if isB && e != 'x' {
				b.WriteByte('\\')
				b.WriteByte(e)
				continue
			}
			v, ok := hex(i+1, n)
			if !ok || v > unicode.MaxRune {
				l.fail(p, "invalid \\"+string(e)+" escape in string literal")
			}
			put(v)
			i += n
		default:
			b.WriteByte('\\')
			b.WriteByte(e)
		}
	}
	return b.String()
}

var ops3 = []string{"**=", "//=", ">>=", "<<=", "...", "!=", "->", ":=", "**", "//", ">>", "<<", "<=", ">=", "==",
	"+=", "-=", "*=", "/=", "%=", "&=", "|=", "^=", "@="}

func (l *lexer) op() {
	st, p := l.i, l.pos()
	for _, o := range ops3 {
		if strings.HasPrefix(l.src[l.i:], o) {
			l.i += len(o)
			l.add(tOp, st, p)
			return
		}
	}
	c := l.src[l.i]
	switch c {
	case '(', '[', '{':
		if len(l.parens) >= maxBracket {
			l.fail(p, "too many nested parentheses")
		}
		l.parens = append(l.parens, c)
	case ')', ']', '}':
		n := len(l.parens)
		if n == 0 {
			l.fail(p, "unmatched '"+string(c)+"'")
		}
		if o := l.parens[n-1]; o == '(' && c != ')' || o == '[' && c != ']' || o == '{' && c != '}' {
			l.fail(p, "closing parenthesis '"+string(c)+"' does not match opening parenthesis '"+string(o)+"'")
		}
		l.parens = l.parens[:n-1]
	case '+', '-', '*', '/', '%', '&', '|', '^', '~', '<', '>', '=', '.', ',', ':', ';', '@':
	default:
		l.fail(p, "invalid character '"+string(rune(c))+"'")
	}
	l.i++
	l.add(tOp, st, p)
}
