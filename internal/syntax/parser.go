package syntax

import (
	"fmt"
	"math/big"
	"strings"
)

// MaxSource is the largest accepted source file in bytes.
const MaxSource = 2 << 20

const (
	maxDepth = 90   // nesting of expressions and statements
	maxChain = 1000 // length of operator, call and elif chains
	maxTall  = 1500 // chains within chains: a + a + ... is as deep as it is long
)

type parser struct {
	file  string
	src   string
	toks  []token
	i     int
	depth int
	tall  int // levels by chains in the expressions since it was last reset
	inFn  int
	loop  int
	ends  *Ends // nil: not wanted
}

// Ends tells where parts of a script end. The tree has only the starts, as
// running a script needs no more.
type Ends struct {
	Stmt map[Stmt]Pos       // after the last character of a statement
	Head map[Stmt]Pos       // by the first statement of a block: after the colon before it
	Expr map[Expr]Pos       // of calls and lambdas
	Arg  map[Expr][2]Pos    // from where to where: arguments of calls, with their parentheses
	Op   map[*Compare][]Pos // where the operators begin
}

// end is the position after the last token that is part of the code.
func (p *parser) end() Pos {
	i := p.i - 1
	for i > 0 && (p.toks[i].kind == tNewline || p.toks[i].kind == tIndent || p.toks[i].kind == tDedent) {
		i--
	}
	t := &p.toks[i]
	s := p.src[t.start:t.end]
	if n := strings.Count(s, "\n"); n > 0 {
		return Pos{t.pos.Line + int32(n), int32(len(s) - strings.LastIndexByte(s, '\n'))}
	}
	return Pos{t.pos.Line, t.pos.Col + int32(len(s))}
}

func (p *parser) argument(x Expr, from Pos) {
	if p.ends != nil {
		p.ends.Arg[x] = [2]Pos{from, p.end()}
	}
}

func (p *parser) ended(x Expr) {
	if p.ends != nil {
		p.ends.Expr[x] = p.end()
	}
}

// Parse parses a source file.
func Parse(file, src string) (m *Module, err error) { return parse(file, src, nil) }

// ParseEnds is Parse with the ends of statements, calls and lambdas.
func ParseEnds(file, src string) (*Module, *Ends, error) {
	e := &Ends{Stmt: map[Stmt]Pos{}, Head: map[Stmt]Pos{}, Expr: map[Expr]Pos{}, Arg: map[Expr][2]Pos{}, Op: map[*Compare][]Pos{}}
	m, err := parse(file, src, e)
	return m, e, err
}

func parse(file, src string, ends *Ends) (m *Module, err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(*Error); ok {
				m, err = nil, e
				return
			}
			panic(r)
		}
	}()
	if len(src) > MaxSource {
		return nil, &Error{File: file, Pos: Pos{1, 1}, Msg: "source too large"}
	}
	src = strings.TrimPrefix(src, "\uFEFF")
	if i := strings.IndexByte(src, 0); i >= 0 {
		return nil, &Error{File: file, Pos: Pos{1, 1}, Msg: "source code cannot contain null bytes"}
	}
	lx := &lexer{file: file, src: src, line: 1, ignore: map[int32]bool{}}
	p := &parser{file: file, src: src, ends: ends}
	p.toks = lx.run(false)
	var body []Stmt
	for p.cur().kind != tEOF {
		if p.cur().kind == tNewline {
			p.i++
			continue
		}
		body = append(body, p.stmt()...)
	}
	return &Module{File: file, Body: body, Ignore: lx.ignore, Escapes: lx.escapes}, nil
}

func (p *parser) cur() *token { return &p.toks[p.i] }
func (p *parser) peek(n int) *token {
	if p.i+n >= len(p.toks) {
		return &p.toks[len(p.toks)-1]
	}
	return &p.toks[p.i+n]
}
func (p *parser) fail(pos Pos, f string, a ...any) {
	panic(&Error{File: p.file, Pos: pos, Msg: fmt.Sprintf(f, a...)})
}
func (p *parser) unexpected() {
	t := p.cur()
	switch t.kind {
	case tEOF, tNewline:
		p.fail(t.pos, "invalid syntax: unexpected end of line")
	case tIndent:
		p.fail(t.pos, "unexpected indent")
	case tDedent:
		p.fail(t.pos, "unexpected unindent")
	}
	p.fail(t.pos, "invalid syntax near '%s'", t.text)
}
func (p *parser) isOp(s string) bool { t := p.cur(); return t.kind == tOp && t.text == s }
func (p *parser) isKw(s string) bool { t := p.cur(); return t.kind == tKeyword && t.text == s }
func (p *parser) op(s string) bool {
	if p.isOp(s) {
		p.i++
		return true
	}
	return false
}
func (p *parser) kw(s string) bool {
	if p.isKw(s) {
		p.i++
		return true
	}
	return false
}
func (p *parser) needOp(s string) {
	if !p.op(s) {
		t := p.cur()
		if s == ":" {
			p.fail(t.pos, "expected ':'")
		}
		if t.kind == tNewline || t.kind == tEOF {
			p.fail(t.pos, "expected '%s'", s)
		}
		p.fail(t.pos, "expected '%s', got '%s'", s, t.text)
	}
}
func (p *parser) needKw(s string) {
	if !p.kw(s) {
		p.fail(p.cur().pos, "expected '%s'", s)
	}
}
func (p *parser) ident() string {
	t := p.cur()
	if t.kind != tName {
		if t.kind == tKeyword {
			p.fail(t.pos, "invalid syntax: '%s' is a keyword", t.text)
		}
		p.unexpected()
	}
	p.i++
	return t.text
}
func (p *parser) enter() {
	p.depth++
	if p.depth > maxDepth {
		p.fail(p.cur().pos, "too many nested expressions or blocks")
	}
}
func (p *parser) leave() { p.depth-- }

// grow adds the levels of a chain that got another link. The tree is walked by
// recursion in many places, some in the process of the application, so its
// depth must be limited and not only the length of each chain.
func (p *parser) grow(tall int, at Pos) int {
	if tall = max(tall, p.tall) + 1; tall > maxTall {
		p.fail(at, "expression too long")
	}
	p.tall = 0
	return tall
}

// ---- statements ----

func (p *parser) block() []Stmt {
	p.needOp(":")
	if p.ends == nil {
		return p.suite()
	}
	head := p.end()
	b := p.suite()
	if len(b) > 0 {
		p.ends.Head[b[0]] = head
	}
	return b
}

func (p *parser) suite() []Stmt {
	if p.cur().kind != tNewline {
		return p.simpleLine()
	}
	p.i++
	if p.cur().kind != tIndent {
		p.fail(p.cur().pos, "expected an indented block")
	}
	p.i++
	var out []Stmt
	for p.cur().kind != tDedent && p.cur().kind != tEOF {
		if p.cur().kind == tNewline {
			p.i++
			continue
		}
		out = append(out, p.stmt()...)
	}
	if p.cur().kind == tDedent {
		p.i++
	}
	return out
}

func (p *parser) loopBlock() []Stmt {
	p.loop++
	b := p.block()
	p.loop--
	return b
}

func (p *parser) simpleLine() []Stmt {
	var out []Stmt
	for {
		out = append(out, p.simple())
		if p.ends != nil {
			p.ends.Stmt[out[len(out)-1]] = p.end()
		}
		if p.op(";") {
			if p.cur().kind == tNewline {
				break
			}
			continue
		}
		break
	}
	if p.cur().kind != tNewline && p.cur().kind != tEOF {
		p.unexpected()
	}
	if p.cur().kind == tNewline {
		p.i++
	}
	return out
}

func (p *parser) stmt() []Stmt {
	out := p.stmt1()
	if p.ends != nil && len(out) > 0 {
		if last := out[len(out)-1]; p.ends.Stmt[last] == (Pos{}) {
			p.ends.Stmt[last] = p.end()
		}
	}
	return out
}

func (p *parser) stmt1() []Stmt {
	p.enter()
	defer p.leave()
	t := p.cur()
	one := func(s Stmt) []Stmt { return []Stmt{s} }
	if t.kind == tOp && t.text == "@" {
		return one(p.decorated())
	}
	if t.kind == tKeyword {
		switch t.text {
		case "if":
			p.i++
			return one(p.ifStmt(t.pos))
		case "while":
			p.i++
			c := p.namedExpr()
			b := p.loopBlock()
			return one(&While{t.pos, c, b, p.elseBlock()})
		case "for":
			p.i++
			tg := p.targetList()
			p.needKw("in")
			it := p.exprList()
			b := p.loopBlock()
			return one(&For{t.pos, tg, it, b, p.elseBlock()})
		case "try":
			return one(p.try())
		case "with":
			return one(p.with())
		case "def":
			return one(p.funcDef(nil))
		case "class":
			return one(p.classDef(nil))
		case "async", "await":
			p.fail(t.pos, "'%s' is not supported: all calls are synchronous", t.text)
		}
	}
	if t.kind == tName && t.text == "match" {
		if m := p.match(); m != nil {
			return one(m)
		}
	}
	if t.kind == tIndent {
		p.fail(t.pos, "unexpected indent")
	}
	return p.simpleLine()
}

func (p *parser) elseBlock() []Stmt {
	if p.kw("else") {
		return p.block()
	}
	return nil
}

func (p *parser) ifStmt(pos Pos) Stmt {
	root := &If{Pos: pos, Cond: p.namedExpr()}
	root.Body = p.block()
	cur := root
	for n := 0; p.isKw("elif"); n++ {
		if n > maxChain {
			p.fail(p.cur().pos, "too many elif branches")
		}
		pp := p.cur().pos
		p.i++
		next := &If{Pos: pp, Cond: p.namedExpr()}
		next.Body = p.block()
		cur.Else = []Stmt{next}
		cur = next
	}
	cur.Else = p.elseBlock()
	return root
}

func (p *parser) try() Stmt {
	s := &Try{Pos: p.cur().pos}
	p.i++
	s.Body = p.block()
	for p.isKw("except") {
		h := Handler{Pos: p.cur().pos}
		p.i++
		if p.isOp("*") {
			p.fail(p.cur().pos, "'except*' is not supported")
		}
		if !p.isOp(":") {
			h.Type = p.expr()
			if p.isOp(",") { // Python 3.14: except A, B:
				el := []Expr{h.Type}
				for p.op(",") {
					el = append(el, p.expr())
				}
				h.Type = &Tuple{h.Pos, el}
			}
			if p.kw("as") {
				h.Name = p.ident()
			}
		}
		h.Body = p.block()
		if n := len(s.Handlers); n > 0 && s.Handlers[n-1].Type == nil {
			p.fail(s.Handlers[n-1].Pos, "default 'except:' must be last")
		}
		s.Handlers = append(s.Handlers, h)
	}
	if len(s.Handlers) > 0 {
		s.Else = p.elseBlock()
	}
	if p.kw("finally") {
		s.Finally = p.block()
	} else if len(s.Handlers) == 0 {
		p.fail(p.cur().pos, "expected 'except' or 'finally' block")
	}
	return s
}

func (p *parser) with() Stmt {
	s := &With{Pos: p.cur().pos}
	p.i++
	item := func() {
		it := WithItem{X: p.expr()}
		if p.kw("as") {
			it.Target = p.target()
		}
		s.Items = append(s.Items, it)
	}
	if p.isOp("(") {
		// Try the parenthesized form first, then fall back.
		save := p.i
		if p.try1(func() {
			p.i++
			for !p.isOp(")") {
				item()
				if !p.op(",") {
					break
				}
			}
			p.needOp(")")
			if !p.isOp(":") {
				p.unexpected()
			}
		}) {
			s.Body = p.block()
			return s
		}
		p.i = save
		s.Items = nil
	}
	item()
	for p.op(",") {
		item()
	}
	s.Body = p.block()
	return s
}

// try1 runs f and reports whether it parsed without a syntax error.
func (p *parser) try1(f func()) (ok bool) {
	d, fn, lp := p.depth, p.inFn, p.loop
	defer func() {
		if r := recover(); r != nil {
			if _, is := r.(*Error); !is {
				panic(r)
			}
			p.depth, p.inFn, p.loop = d, fn, lp
			ok = false
		}
	}()
	f()
	return true
}

func (p *parser) decorated() Stmt {
	var decs []Expr
	for p.op("@") {
		decs = append(decs, p.namedExpr())
		if p.cur().kind != tNewline {
			p.unexpected()
		}
		p.i++
	}
	switch {
	case p.isKw("def"):
		return p.funcDef(decs)
	case p.isKw("class"):
		return p.classDef(decs)
	case p.isKw("async"):
		p.fail(p.cur().pos, "'async' is not supported: all calls are synchronous")
	}
	p.unexpected()
	return nil
}

func (p *parser) typeParams() []string {
	if !p.op("[") {
		return nil
	}
	var out []string
	for !p.isOp("]") {
		if !p.op("*") {
			p.op("**")
		}
		out = append(out, p.ident())
		if p.op(":") {
			p.expr()
		}
		if p.op("=") {
			p.expr()
		}
		if !p.op(",") {
			break
		}
	}
	p.needOp("]")
	return out
}

func (p *parser) funcDef(decs []Expr) Stmt {
	f := &FunctionDef{Pos: p.cur().pos, Decorators: decs}
	p.i++
	f.Name = p.ident()
	f.TypeParams = p.typeParams()
	p.needOp("(")
	f.Args = p.params(")", true)
	p.needOp(")")
	if p.op("->") {
		f.Returns = p.exprList()
	}
	lp := p.loop
	p.loop = 0
	p.inFn++
	f.Body = p.block()
	p.inFn--
	p.loop = lp
	return f
}

func (p *parser) params(end string, ann bool) *Args {
	a := &Args{}
	seen := map[string]bool{}
	name := func() Arg {
		x := Arg{Pos: p.cur().pos}
		x.Name = p.ident()
		if seen[x.Name] {
			p.fail(x.Pos, "duplicate argument '%s' in function definition", x.Name)
		}
		seen[x.Name] = true
		return x
	}
	annot := func(x *Arg) {
		if ann && p.op(":") {
			p.op("*")
			x.Ann = p.expr()
		}
	}
	star, hasDef := false, false
	for !p.isOp(end) {
		if a.Kwarg != nil {
			p.fail(p.cur().pos, "arguments cannot follow var-keyword argument")
		}
		switch {
		case p.op("/"):
			if a.PosOnly > 0 || star || len(a.Params) == 0 {
				p.fail(p.cur().pos, "invalid use of '/' in parameters")
			}
			a.PosOnly = len(a.Params)
		case p.op("**"):
			x := name()
			annot(&x)
			a.Kwarg = &x
		case p.op("*"):
			if star {
				p.fail(p.cur().pos, "* argument may appear only once")
			}
			star = true
			if p.isOp(",") {
				if n := p.peek(1); n.kind == tOp && (n.text == end || n.text == "**") {
					p.fail(p.cur().pos, "named arguments must follow bare *")
				}
			} else if p.isOp(end) {
				p.fail(p.cur().pos, "named arguments must follow bare *")
			} else {
				x := name()
				annot(&x)
				a.Vararg = &x
			}
		default:
			x := name()
			annot(&x)
			if p.op("=") {
				x.Default = p.expr()
			}
			if star {
				a.KwOnly = append(a.KwOnly, x)
			} else {
				if x.Default != nil {
					hasDef = true
				} else if hasDef {
					p.fail(x.Pos, "parameter without a default follows parameter with a default")
				}
				a.Params = append(a.Params, x)
			}
		}
		if !p.op(",") {
			break
		}
	}
	return a
}

func (p *parser) classDef(decs []Expr) Stmt {
	c := &ClassDef{Pos: p.cur().pos, Decorators: decs}
	p.i++
	c.Name = p.ident()
	c.TypeParams = p.typeParams()
	if p.op("(") {
		c.Bases, c.Kw = p.callArgs()
	}
	lp, fn := p.loop, p.inFn
	p.loop, p.inFn = 0, 0
	c.Body = p.block()
	p.loop, p.inFn = lp, fn
	return c
}

func (p *parser) simple() Stmt {
	t := p.cur()
	if t.kind == tKeyword {
		switch t.text {
		case "pass":
			p.i++
			return &Pass{t.pos}
		case "break", "continue":
			p.i++
			if p.loop == 0 {
				if t.text == "break" {
					p.fail(t.pos, "'break' outside loop")
				}
				p.fail(t.pos, "'continue' not properly in loop")
			}
			if t.text == "break" {
				return &Break{t.pos}
			}
			return &Continue{t.pos}
		case "return":
			p.i++
			if p.inFn == 0 {
				p.fail(t.pos, "'return' outside function")
			}
			r := &Return{Pos: t.pos}
			if !p.endOfSimple() {
				r.X = p.exprList()
			}
			return r
		case "raise":
			p.i++
			r := &Raise{Pos: t.pos}
			if !p.endOfSimple() {
				r.X = p.expr()
				if p.kw("from") {
					r.Cause = p.expr()
				}
			}
			return r
		case "global", "nonlocal":
			p.i++
			names := []string{p.ident()}
			for p.op(",") {
				names = append(names, p.ident())
			}
			if t.text == "global" {
				return &Global{t.pos, names}
			}
			return &Nonlocal{t.pos, names}
		case "del":
			p.i++
			d := &Del{Pos: t.pos}
			for {
				x := p.postfix()
				p.checkDel(x)
				d.Targets = append(d.Targets, x)
				if !p.op(",") || p.endOfSimple() {
					break
				}
			}
			return d
		case "assert":
			p.i++
			a := &Assert{Pos: t.pos, Cond: p.expr()}
			if p.op(",") {
				a.Msg = p.expr()
			}
			return a
		case "import":
			return p.importStmt()
		case "from":
			return p.fromStmt()
		}
	}
	if t.kind == tName && t.text == "type" && p.peek(1).kind == tName {
		if n := p.peek(2); n.kind == tOp && (n.text == "=" || n.text == "[") {
			p.i++
			a := &TypeAlias{Pos: t.pos, Name: p.ident()}
			p.typeParams()
			p.needOp("=")
			a.Val = p.expr()
			return a
		}
	}
	x := p.starExprList()
	switch {
	case p.isOp("="):
		a := &Assign{Pos: t.pos}
		for p.op("=") {
			p.checkTarget(x, true)
			a.Targets = append(a.Targets, x)
			if p.isKw("yield") {
				x = p.yield()
			} else {
				x = p.starExprList()
			}
		}
		if _, ok := x.(*Starred); ok {
			p.fail(x.Position(), "can't use starred expression here")
		}
		a.Val = x
		return a
	case p.isOp(":"):
		switch x.(type) {
		case *Name, *Attribute, *Subscript:
		default:
			p.fail(t.pos, "only single target (not tuple) can be annotated")
		}
		p.i++
		a := &AnnAssign{Pos: t.pos, Target: x}
		st := p.cur().start
		a.Ann = p.expr()
		a.AnnText = strings.TrimSpace(p.src[st:p.toks[p.i-1].end])
		if p.op("=") {
			if p.isKw("yield") {
				a.Val = p.yield()
			} else {
				a.Val = p.starExprList()
			}
		}
		return a
	}
	if c := p.cur(); c.kind == tOp && len(c.text) >= 2 && c.text[len(c.text)-1] == '=' {
		if op, ok := augOps[c.text[:len(c.text)-1]]; ok {
			switch x.(type) {
			case *Name, *Attribute, *Subscript:
			default:
				p.fail(t.pos, "illegal expression for augmented assignment")
			}
			p.i++
			var v Expr
			if p.isKw("yield") {
				v = p.yield()
			} else {
				v = p.exprList()
			}
			return &AugAssign{t.pos, x, op, v}
		}
	}
	if _, ok := x.(*Starred); ok {
		p.fail(x.Position(), "can't use starred expression here")
	}
	return &ExprStmt{t.pos, x}
}

var augOps = map[string]Op{"+": Add, "-": Sub, "*": Mul, "/": Div, "//": FloorDiv, "%": Mod, "**": Pow,
	"<<": LShift, ">>": RShift, "&": BitAnd, "|": BitOr, "^": BitXor, "@": MatMul}

func (p *parser) endOfSimple() bool {
	t := p.cur()
	return t.kind == tNewline || t.kind == tEOF || t.kind == tOp && t.text == ";"
}

func (p *parser) dotted() string {
	n := p.ident()
	for p.op(".") {
		n += "." + p.ident()
	}
	return n
}

func (p *parser) importStmt() Stmt {
	s := &Import{Pos: p.cur().pos}
	p.i++
	for {
		a := Alias{Pos: p.cur().pos}
		a.Name = p.dotted()
		if p.kw("as") {
			a.As = p.ident()
		}
		s.Names = append(s.Names, a)
		if !p.op(",") {
			return s
		}
	}
}

func (p *parser) fromStmt() Stmt {
	s := &ImportFrom{Pos: p.cur().pos}
	p.i++
	for {
		if p.op(".") {
			s.Level++
		} else if p.op("...") {
			s.Level += 3
		} else {
			break
		}
	}
	if !p.isKw("import") {
		s.Module = p.dotted()
	} else if s.Level == 0 {
		p.unexpected()
	}
	p.needKw("import")
	if p.isOp("*") {
		s.Names = []Alias{{Pos: p.cur().pos, Name: "*"}}
		p.i++
		return s
	}
	par := p.op("(")
	for {
		a := Alias{Pos: p.cur().pos}
		a.Name = p.ident()
		if p.kw("as") {
			a.As = p.ident()
		}
		s.Names = append(s.Names, a)
		if !p.op(",") || par && p.isOp(")") {
			break
		}
	}
	if par {
		p.needOp(")")
	}
	return s
}

func (p *parser) checkDel(x Expr) {
	switch x := x.(type) {
	case *Name, *Attribute, *Subscript:
	case *Tuple:
		for _, e := range x.Elts {
			p.checkDel(e)
		}
	case *List:
		for _, e := range x.Elts {
			p.checkDel(e)
		}
	default:
		p.fail(x.Position(), "cannot delete expression")
	}
}

func (p *parser) checkTarget(x Expr, top bool) {
	switch x := x.(type) {
	case *Name, *Attribute, *Subscript:
	case *Tuple:
		p.checkTargets(x.Elts)
	case *List:
		p.checkTargets(x.Elts)
	case *Starred:
		if top {
			p.fail(x.Pos, "starred assignment target must be in a list or tuple")
		}
		p.checkTarget(x.X, false)
	case *Const:
		p.fail(x.Pos, "cannot assign to literal")
	case *Call:
		p.fail(x.Pos, "cannot assign to function call")
	case *Compare:
		p.fail(x.Pos, "cannot assign to comparison")
	default:
		p.fail(x.Position(), "cannot assign to expression")
	}
}
func (p *parser) checkTargets(xs []Expr) {
	stars := 0
	for _, e := range xs {
		if _, ok := e.(*Starred); ok {
			if stars++; stars > 1 {
				p.fail(e.Position(), "multiple starred expressions in assignment")
			}
		}
		p.checkTarget(e, false)
	}
}

func (p *parser) target() Expr {
	x := p.postfix()
	p.checkTarget(x, true)
	return x
}

func (p *parser) targetList() Expr {
	pos := p.cur().pos
	one := func() Expr {
		if p.isOp("*") {
			sp := p.cur().pos
			p.i++
			return &Starred{sp, p.postfix()}
		}
		return p.postfix()
	}
	x := one()
	if !p.isOp(",") {
		p.checkTarget(x, true)
		return x
	}
	el := []Expr{x}
	for p.op(",") {
		if p.isKw("in") {
			break
		}
		el = append(el, one())
	}
	t := &Tuple{pos, el}
	p.checkTarget(t, true)
	return t
}

// ---- match ----

func (p *parser) match() Stmt {
	save := p.i
	m := &Match{Pos: p.cur().pos}
	if !p.try1(func() {
		p.i++
		m.Subject = p.starExprList()
		p.needOp(":")
		if p.cur().kind != tNewline || p.peek(1).kind != tIndent || p.peek(2).kind != tName || p.peek(2).text != "case" {
			p.unexpected()
		}
	}) {
		p.i = save
		return nil
	}
	p.i += 2
	for p.cur().kind == tName && p.cur().text == "case" {
		c := Case{Pos: p.cur().pos}
		p.i++
		pp := p.cur().pos
		c.Pat = p.patTop()
		if p.isOp(",") {
			el := []Pattern{c.Pat}
			for p.op(",") {
				if p.isOp(":") || p.isKw("if") {
					break
				}
				el = append(el, p.patTop())
			}
			c.Pat = &PatSeq{pp, el}
		} else if _, ok := c.Pat.(*PatStar); ok {
			p.fail(pp, "can't use starred pattern here")
		}
		if p.kw("if") {
			c.Guard = p.namedExpr()
		}
		c.Body = p.block()
		m.Cases = append(m.Cases, c)
	}
	if p.cur().kind != tDedent {
		p.fail(p.cur().pos, "expected 'case'")
	}
	p.i++
	return m
}

func (p *parser) patTop() Pattern {
	p.enter()
	defer p.leave()
	pos := p.cur().pos
	if p.op("*") {
		n := p.ident()
		if n == "_" {
			n = ""
		}
		return &PatStar{pos, n}
	}
	x := p.patAtom()
	if p.isOp("|") {
		alts := []Pattern{x}
		for p.op("|") {
			alts = append(alts, p.patAtom())
		}
		x = &PatOr{pos, alts}
	}
	if p.kw("as") {
		x = &PatAs{pos, x, p.ident()}
	}
	return x
}

func (p *parser) patSeq(end string) []Pattern {
	var el []Pattern
	stars := 0
	for !p.isOp(end) {
		x := p.patTop()
		if _, ok := x.(*PatStar); ok {
			if stars++; stars > 1 {
				p.fail(x.Position(), "multiple starred expressions in sequence pattern")
			}
		}
		el = append(el, x)
		if !p.op(",") {
			break
		}
	}
	p.needOp(end)
	return el
}

func (p *parser) patAtom() Pattern {
	t := p.cur()
	switch t.kind {
	case tNumber, tString, tFString:
		return &PatValue{t.pos, p.arith()}
	case tKeyword:
		switch t.text {
		case "None", "True", "False":
			return &PatValue{t.pos, p.atom()}
		}
	case tName:
		p.i++
		if !p.isOp(".") && !p.isOp("(") {
			if t.text == "_" {
				return &PatCapture{t.pos, ""}
			}
			return &PatCapture{t.pos, t.text}
		}
		var x Expr = &Name{t.pos, t.text}
		for p.op(".") {
			x = &Attribute{t.pos, x, p.ident()}
		}
		if !p.op("(") {
			return &PatValue{t.pos, x}
		}
		c := &PatClass{Pos: t.pos, Cls: x}
		for !p.isOp(")") {
			if p.cur().kind == tName && p.peek(1).kind == tOp && p.peek(1).text == "=" {
				c.KwName = append(c.KwName, p.ident())
				p.i++
				c.KwPat = append(c.KwPat, p.patTop())
			} else {
				if len(c.KwPat) > 0 {
					p.fail(p.cur().pos, "positional patterns follow keyword patterns")
				}
				c.Args = append(c.Args, p.patTop())
			}
			if !p.op(",") {
				break
			}
		}
		p.needOp(")")
		return c
	case tOp:
		switch t.text {
		case "-":
			return &PatValue{t.pos, p.arith()}
		case "[":
			p.i++
			return &PatSeq{t.pos, p.patSeq("]")}
		case "(":
			p.i++
			if p.op(")") {
				return &PatSeq{t.pos, nil}
			}
			x := p.patTop()
			_, star := x.(*PatStar)
			if p.isOp(",") {
				p.i++
				return &PatSeq{t.pos, append([]Pattern{x}, p.patSeq(")")...)}
			}
			p.needOp(")")
			if star {
				return &PatSeq{t.pos, []Pattern{x}}
			}
			return x
		case "{":
			p.i++
			m := &PatMap{Pos: t.pos}
			for !p.isOp("}") {
				if p.op("**") {
					m.Rest = p.ident()
				} else {
					k, ok := p.patAtom().(*PatValue)
					if !ok {
						p.fail(p.cur().pos, "mapping pattern keys may only match literals and attribute lookups")
					}
					p.needOp(":")
					m.Keys = append(m.Keys, k.X)
					m.Vals = append(m.Vals, p.patTop())
				}
				if !p.op(",") {
					break
				}
			}
			p.needOp("}")
			return m
		}
	}
	p.unexpected()
	return nil
}

// ---- expressions ----

// starExprList parses an expression list where elements may be starred.
func (p *parser) starExprList() Expr {
	if p.isKw("yield") {
		return p.yield()
	}
	pos := p.cur().pos
	x := p.starOrNamed()
	if !p.isOp(",") {
		return x
	}
	el := []Expr{x}
	for p.op(",") {
		if !p.startsExpr() {
			break
		}
		el = append(el, p.starOrNamed())
	}
	return &Tuple{pos, el}
}

func (p *parser) exprList() Expr {
	x := p.starExprList()
	if s, ok := x.(*Starred); ok {
		p.fail(s.Pos, "can't use starred expression here")
	}
	return x
}

func (p *parser) startsExpr() bool {
	t := p.cur()
	switch t.kind {
	case tName, tNumber, tString, tFString:
		return true
	case tKeyword:
		switch t.text {
		case "None", "True", "False", "not", "lambda", "await":
			return true
		}
	case tOp:
		switch t.text {
		case "(", "[", "{", "-", "+", "~", "...", "*":
			return true
		}
	}
	return false
}

func (p *parser) starOrNamed() Expr {
	if t := p.cur(); p.op("*") {
		return &Starred{t.pos, p.binary(3)}
	}
	return p.namedExpr()
}

func (p *parser) namedExpr() Expr {
	t := p.cur()
	if t.kind == tName && p.peek(1).kind == tOp && p.peek(1).text == ":=" {
		p.i += 2
		return &NamedExpr{t.pos, &Name{t.pos, t.text}, p.expr()}
	}
	return p.expr()
}

func (p *parser) yield() Expr {
	t := p.cur()
	p.i++
	if p.inFn == 0 {
		p.fail(t.pos, "'yield' outside function")
	}
	if p.kw("from") {
		return &Yield{t.pos, p.expr(), true}
	}
	if !p.startsExpr() {
		return &Yield{Pos: t.pos}
	}
	return &Yield{t.pos, p.starExprList(), false}
}

func (p *parser) expr() Expr {
	p.enter()
	defer p.leave()
	t := p.cur()
	if p.isKw("lambda") {
		p.i++
		a := p.params(":", false)
		p.needOp(":")
		p.inFn++
		b := p.expr()
		p.inFn--
		l := &Lambda{t.pos, a, b}
		p.ended(l)
		return l
	}
	x := p.or()
	if p.isKw("if") {
		p.i++
		c := p.or()
		if !p.kw("else") {
			p.fail(p.cur().pos, "expected 'else' after 'if' expression")
		}
		return &IfExp{t.pos, c, x, p.expr()}
	}
	return x
}

func (p *parser) or() Expr {
	pos := p.cur().pos
	x := p.and()
	if !p.isKw("or") {
		return x
	}
	v := []Expr{x}
	for p.kw("or") {
		v = append(v, p.and())
	}
	return &BoolOp{pos, false, v}
}

func (p *parser) and() Expr {
	pos := p.cur().pos
	x := p.not()
	if !p.isKw("and") {
		return x
	}
	v := []Expr{x}
	for p.kw("and") {
		v = append(v, p.not())
	}
	return &BoolOp{pos, true, v}
}

func (p *parser) not() Expr {
	t := p.cur()
	if p.kw("not") {
		p.enter()
		defer p.leave()
		return &UnaryOp{t.pos, Not, p.not()}
	}
	x := p.binary(3)
	at := p.cur().pos
	op, ok := p.cmpOp()
	if !ok {
		return x
	}
	c := &Compare{Pos: t.pos, L: x}
	for ok {
		if p.ends != nil {
			p.ends.Op[c] = append(p.ends.Op[c], at)
		}
		c.Ops = append(c.Ops, op)
		c.Rest = append(c.Rest, p.binary(3))
		at = p.cur().pos
		op, ok = p.cmpOp()
	}
	return c
}

func (p *parser) cmpOp() (Op, bool) {
	t := p.cur()
	if t.kind == tOp {
		var o Op
		switch t.text {
		case "==":
			o = Eq
		case "!=":
			o = Ne
		case "<":
			o = Lt
		case "<=":
			o = Le
		case ">":
			o = Gt
		case ">=":
			o = Ge
		default:
			return 0, false
		}
		p.i++
		return o, true
	}
	if t.kind == tKeyword {
		switch t.text {
		case "in":
			p.i++
			return In, true
		case "is":
			p.i++
			if p.kw("not") {
				return IsNot, true
			}
			return Is, true
		case "not":
			if n := p.peek(1); n.kind == tKeyword && n.text == "in" {
				p.i += 2
				return NotIn, true
			}
		}
	}
	return 0, false
}

func binPrec(s string) (Op, int) {
	switch s {
	case "|":
		return BitOr, 3
	case "^":
		return BitXor, 4
	case "&":
		return BitAnd, 5
	case "<<":
		return LShift, 6
	case ">>":
		return RShift, 6
	case "+":
		return Add, 7
	case "-":
		return Sub, 7
	case "*":
		return Mul, 8
	case "/":
		return Div, 8
	case "//":
		return FloorDiv, 8
	case "%":
		return Mod, 8
	case "@":
		return MatMul, 8
	}
	return 0, 0
}

func (p *parser) arith() Expr { return p.binary(7) }

func (p *parser) binary(min int) Expr {
	pos := p.cur().pos
	outer := p.tall
	p.tall = 0
	x := p.unary()
	tall := p.tall
	p.tall = 0
	defer func() { p.tall = max(outer, tall) }()
	for n := 0; ; n++ {
		t := p.cur()
		if t.kind != tOp {
			return x
		}
		op, pr := binPrec(t.text)
		if pr == 0 || pr < min {
			return x
		}
		if n > maxChain {
			p.fail(t.pos, "expression too long")
		}
		p.i++
		x = &BinOp{pos, op, x, p.binary(pr + 1)}
		tall = p.grow(tall, t.pos)
	}
}

func (p *parser) unary() Expr {
	t := p.cur()
	if t.kind == tOp {
		var op Op
		switch t.text {
		case "-":
			op = Neg
		case "+":
			op = UPos
		case "~":
			op = Invert
		default:
			return p.power()
		}
		p.enter()
		defer p.leave()
		p.i++
		x := p.unary()
		if c, ok := x.(*Const); ok && op == Neg {
			switch v := c.Val.(type) {
			case int64:
				if v != -1<<63 {
					return &Const{t.pos, -v}
				}
			case float64:
				return &Const{t.pos, -v}
			case *big.Int:
				return &Const{t.pos, normInt(new(big.Int).Neg(v))}
			}
		}
		return &UnaryOp{t.pos, op, x}
	}
	return p.power()
}

func (p *parser) power() Expr {
	pos := p.cur().pos
	x := p.postfix()
	if p.op("**") {
		p.enter()
		defer p.leave()
		return &BinOp{pos, Pow, x, p.unary()}
	}
	return x
}

func (p *parser) postfix() Expr {
	outer := p.tall
	p.tall = 0
	x := p.atom()
	tall := p.tall
	p.tall = 0
	defer func() { p.tall = max(outer, tall) }()
	for n := 0; ; n++ {
		t := p.cur()
		if t.kind != tOp {
			return x
		}
		if n > maxChain {
			p.fail(t.pos, "expression too long")
		}
		switch t.text {
		case "(":
			p.i++
			c := &Call{Pos: t.pos, Fn: x}
			c.Pos = x.Position()
			c.Args, c.Kw = p.callArgs()
			p.ended(c)
			x = c
		case ".":
			p.i++
			nt := p.cur()
			x = &Attribute{nt.pos, x, p.ident()}
		case "[":
			p.i++
			x = &Subscript{x.Position(), x, p.subscript()}
			p.needOp("]")
		default:
			return x
		}
		tall = p.grow(tall, t.pos)
	}
}

func (p *parser) subscript() Expr {
	pos := p.cur().pos
	x := p.sliceItem()
	if !p.isOp(",") {
		if s, ok := x.(*Starred); ok {
			return &Tuple{pos, []Expr{s}}
		}
		return x
	}
	el := []Expr{x}
	for p.op(",") {
		if p.isOp("]") {
			break
		}
		el = append(el, p.sliceItem())
	}
	return &Tuple{pos, el}
}

func (p *parser) sliceItem() Expr {
	pos := p.cur().pos
	var lo Expr
	if !p.isOp(":") {
		lo = p.starOrNamed()
		if !p.isOp(":") {
			return lo
		}
	}
	p.needOp(":")
	s := &Slice{Pos: pos, Lo: lo}
	stop := func() bool { return p.isOp(":") || p.isOp("]") || p.isOp(",") }
	if !stop() {
		s.Hi = p.expr()
	}
	if p.op(":") && !stop() {
		s.Step = p.expr()
	}
	return s
}

// callArgs parses arguments after "(" up to and including ")".
func (p *parser) callArgs() ([]Expr, []Keyword) {
	var args []Expr
	var kw []Keyword
	seen := map[string]bool{}
	unpack := false
	for !p.isOp(")") {
		t := p.cur()
		switch {
		case p.op("*"):
			if unpack {
				p.fail(t.pos, "iterable argument unpacking follows keyword argument unpacking")
			}
			args = append(args, &Starred{t.pos, p.expr()})
		case p.op("**"):
			unpack = true
			kw = append(kw, Keyword{"", p.expr()})
		case t.kind == tName && p.peek(1).kind == tOp && p.peek(1).text == "=":
			if seen[t.text] {
				p.fail(t.pos, "keyword argument repeated: %s", t.text)
			}
			seen[t.text] = true
			p.i += 2
			from := p.cur().pos
			kw = append(kw, Keyword{t.text, p.expr()})
			p.argument(kw[len(kw)-1].Val, from)
		default:
			x := p.namedExpr()
			if p.isKw("for") || p.isKw("async") {
				x = &Comp{Pos: t.pos, Kind: CompGen, Elt: x, Gens: p.compFor()}
				if len(args) > 0 || len(kw) > 0 || !p.isOp(")") && !(p.isOp(",") && p.peek(1).text == ")") {
					p.fail(t.pos, "Generator expression must be parenthesized")
				}
			}
			if len(kw) > 0 {
				if unpack {
					p.fail(t.pos, "positional argument follows keyword argument unpacking")
				}
				p.fail(t.pos, "positional argument follows keyword argument")
			}
			args = append(args, x)
			p.argument(x, t.pos)
		}
		if !p.op(",") {
			break
		}
	}
	p.needOp(")")
	return args, kw
}

func (p *parser) compFor() []CompFor {
	var gens []CompFor
	for {
		if p.isKw("async") {
			p.fail(p.cur().pos, "'async' is not supported: all calls are synchronous")
		}
		if !p.kw("for") {
			return gens
		}
		if len(gens) > 30 {
			p.fail(p.cur().pos, "too many nested loops in comprehension")
		}
		g := CompFor{Target: p.targetList()}
		p.needKw("in")
		g.Iter = p.or()
		for p.kw("if") {
			t := p.cur()
			if t.kind == tName && p.peek(1).text == ":=" {
				p.fail(t.pos, "walrus in comprehension condition must be parenthesized")
			}
			g.Ifs = append(g.Ifs, p.or())
		}
		gens = append(gens, g)
	}
}

func (p *parser) atom() Expr {
	t := p.cur()
	switch t.kind {
	case tName:
		p.i++
		return &Name{t.pos, t.text}
	case tNumber:
		p.i++
		return &Const{t.pos, t.val}
	case tString, tFString:
		return p.strings()
	case tKeyword:
		switch t.text {
		case "None":
			p.i++
			return &Const{t.pos, nil}
		case "True":
			p.i++
			return &Const{t.pos, true}
		case "False":
			p.i++
			return &Const{t.pos, false}
		case "await":
			p.fail(t.pos, "'await' is not supported: all calls are synchronous")
		}
	case tOp:
		switch t.text {
		case "...":
			p.i++
			return &Const{t.pos, Ellipsis{}}
		case "(":
			p.enter()
			defer p.leave()
			p.i++
			if p.op(")") {
				return &Tuple{t.pos, nil}
			}
			if p.isKw("yield") {
				y := p.yield()
				p.needOp(")")
				return y
			}
			x := p.starOrNamed()
			if p.isKw("for") || p.isKw("async") {
				p.noStar(x)
				g := &Comp{Pos: t.pos, Kind: CompGen, Elt: x, Gens: p.compFor()}
				p.needOp(")")
				return g
			}
			if p.isOp(",") {
				el := []Expr{x}
				for p.op(",") {
					if p.isOp(")") {
						break
					}
					el = append(el, p.starOrNamed())
				}
				p.needOp(")")
				return &Tuple{t.pos, el}
			}
			p.needOp(")")
			p.noStar(x)
			return x
		case "[":
			p.enter()
			defer p.leave()
			p.i++
			if p.op("]") {
				return &List{t.pos, nil}
			}
			x := p.starOrNamed()
			if p.isKw("for") || p.isKw("async") {
				p.noStar(x)
				g := &Comp{Pos: t.pos, Kind: CompList, Elt: x, Gens: p.compFor()}
				p.needOp("]")
				return g
			}
			el := []Expr{x}
			for p.op(",") {
				if p.isOp("]") {
					break
				}
				el = append(el, p.starOrNamed())
			}
			p.needOp("]")
			return &List{t.pos, el}
		case "{":
			p.enter()
			defer p.leave()
			return p.brace()
		}
	}
	p.unexpected()
	return nil
}

func (p *parser) noStar(x Expr) {
	if _, ok := x.(*Starred); ok {
		p.fail(x.Position(), "cannot use starred expression here")
	}
}

func (p *parser) brace() Expr {
	pos := p.cur().pos
	p.i++
	if p.op("}") {
		return &Dict{Pos: pos}
	}
	if !p.isOp("**") {
		x := p.starOrNamed()
		if !p.isOp(":") {
			if p.isKw("for") || p.isKw("async") {
				p.noStar(x)
				g := &Comp{Pos: pos, Kind: CompSet, Elt: x, Gens: p.compFor()}
				p.needOp("}")
				return g
			}
			el := []Expr{x}
			for p.op(",") {
				if p.isOp("}") {
					break
				}
				el = append(el, p.starOrNamed())
			}
			p.needOp("}")
			return &Set{pos, el}
		}
		p.i++
		v := p.expr()
		if p.isKw("for") || p.isKw("async") {
			g := &Comp{Pos: pos, Kind: CompDict, Elt: x, Val: v, Gens: p.compFor()}
			p.needOp("}")
			return g
		}
		d := &Dict{pos, []Expr{x}, []Expr{v}}
		if p.op(",") {
			p.dictRest(d)
		}
		p.needOp("}")
		return d
	}
	d := &Dict{Pos: pos}
	p.dictRest(d)
	p.needOp("}")
	return d
}

func (p *parser) dictRest(d *Dict) {
	for !p.isOp("}") {
		if p.op("**") {
			d.Keys = append(d.Keys, nil)
			d.Vals = append(d.Vals, p.binary(3))
		} else {
			d.Keys = append(d.Keys, p.expr())
			p.needOp(":")
			d.Vals = append(d.Vals, p.expr())
		}
		if !p.op(",") {
			return
		}
	}
}

// ---- strings ----

func (p *parser) strings() Expr {
	pos := p.cur().pos
	var parts []Expr
	var buf []byte
	isF, isB, any := false, false, false
	flush := func() {
		if len(buf) > 0 {
			parts = append(parts, &Const{pos, string(buf)})
			buf = buf[:0:0]
		}
	}
	for {
		t := p.cur()
		if t.kind == tString {
			b, bytes := t.val.([]byte)
			if any && bytes != isB {
				p.fail(t.pos, "cannot mix bytes and nonbytes literals")
			}
			isB = bytes
			if bytes {
				buf = append(buf, b...)
			} else {
				buf = append(buf, t.val.(string)...)
			}
		} else if t.kind == tFString {
			if any && isB {
				p.fail(t.pos, "cannot mix bytes and nonbytes literals")
			}
			isF = true
			r := t.val.([2]int)
			for _, x := range p.fparts(p.src[r[0]:r[1]], t, r[0], t.raw, 0) {
				if c, ok := x.(*Const); ok {
					buf = append(buf, c.Val.(string)...)
				} else {
					flush()
					parts = append(parts, x)
				}
			}
		} else {
			break
		}
		any = true
		p.i++
	}
	if isB {
		return &Const{pos, append([]byte{}, buf...)}
	}
	if !isF {
		return &Const{pos, string(buf)}
	}
	flush()
	return &JoinedStr{pos, parts}
}

// position of byte offset off in the source, relative to token t.
func (p *parser) at(t *token, off int) Pos {
	seg := p.src[t.start:off]
	n := strings.Count(seg, "\n")
	if n == 0 {
		return Pos{t.pos.Line, t.pos.Col + int32(len(seg))}
	}
	return Pos{t.pos.Line + int32(n), int32(len(seg) - strings.LastIndexByte(seg, '\n'))}
}

func (p *parser) fparts(s string, t *token, base int, raw bool, depth int) []Expr {
	if depth > 2 {
		p.fail(t.pos, "f-string: expressions nested too deeply")
	}
	var out []Expr
	var lit []byte
	lx := &lexer{file: p.file, src: s, line: t.pos.Line}
	flush := func() {
		if len(lit) > 0 {
			str := strings.ReplaceAll(string(lit), "\r\n", "\n")
			if !raw {
				str = lx.unescape(str, false, t.pos)
			}
			out = append(out, &Const{t.pos, str})
			lit = nil
		}
	}
	i := 0
	for i < len(s) {
		c := s[i]
		if c == '\\' && !raw && i+1 < len(s) {
			if s[i+1] == 'N' && i+2 < len(s) && s[i+2] == '{' {
				p.fail(t.pos, "\\N escapes are not supported")
			}
			if s[i+1] != '{' && s[i+1] != '}' {
				lit = append(lit, c, s[i+1])
				i += 2
				continue
			}
			lit = append(lit, '\\', '\\')
			i++
			continue
		}
		if c == '}' {
			if depth == 0 && (i+1 >= len(s) || s[i+1] != '}') {
				p.fail(p.at(t, base+i), "f-string: single '}' is not allowed")
			}
			lit = append(lit, '}')
			i += 2
			continue
		}
		if c != '{' {
			lit = append(lit, c)
			i++
			continue
		}
		if i+1 < len(s) && s[i+1] == '{' && depth == 0 {
			lit = append(lit, '{')
			i += 2
			continue
		}
		// replacement field
		st := i + 1
		e, nest := st, 0
	scan:
		for ; e < len(s); e++ {
			switch s[e] {
			case '\'', '"':
				sub := &lexer{file: p.file, src: s, i: e, line: 1}
				q := s[e]
				tr := strings.HasPrefix(s[e:], strings.Repeat(string(q), 3))
				n := 1
				if tr {
					n = 3
				}
				sub.i += n
				sub.scanString(q, tr, e > 0 && (s[e-1] == 'f' || s[e-1] == 'F'), false, t.pos, 0)
				e = sub.i + n - 1
			case '(', '[', '{':
				nest++
			case ')', ']':
				nest--
			case '}':
				if nest == 0 {
					break scan
				}
				nest--
			case '!':
				if nest == 0 && e+1 < len(s) && s[e+1] != '=' {
					break scan
				}
			case ':':
				if nest == 0 {
					break scan
				}
			case '=':
				if nest == 0 {
					nx := e + 1
					if nx < len(s) && s[nx] == '=' {
						e++
						continue
					}
					if e > st && strings.IndexByte("!<>=", s[e-1]) >= 0 {
						continue
					}
					break scan
				}
			}
		}
		if e >= len(s) {
			p.fail(p.at(t, base+i), "f-string: expecting '}'")
		}
		src := s[st:e]
		if strings.TrimSpace(src) == "" {
			p.fail(p.at(t, base+st), "f-string: valid expression required before '}'")
		}
		at := p.at(t, base+st)
		fv := &FormattedValue{Pos: at, X: p.sub(src, base+st, at)}
		debug := false
		if s[e] == '=' {
			debug = true
			e++
			for e < len(s) && s[e] == ' ' {
				e++
			}
			if !raw {
				lit = append(lit, strings.ReplaceAll(s[st:e], "\\", "\\\\")...)
			} else {
				lit = append(lit, s[st:e]...)
			}
		}
		if e < len(s) && s[e] == '!' {
			if e+1 >= len(s) || strings.IndexByte("rsa", s[e+1]) < 0 {
				p.fail(at, "f-string: invalid conversion character")
			}
			fv.Conv = s[e+1]
			e += 2
		}
		if e < len(s) && s[e] == ':' {
			e++
			st, nest := e, 0
			for ; e < len(s); e++ {
				if s[e] == '{' {
					nest++
				} else if s[e] == '}' {
					if nest == 0 {
						break
					}
					nest--
				}
			}
			if e >= len(s) {
				p.fail(at, "f-string: expecting '}'")
			}
			fv.Spec = &JoinedStr{at, p.fparts(s[st:e], t, base+st, raw, depth+1)}
		} else if debug && fv.Conv == 0 {
			fv.Conv = 'r'
		}
		if e >= len(s) || s[e] != '}' {
			p.fail(at, "f-string: expecting '}'")
		}
		flush()
		out = append(out, fv)
		i = e + 1
	}
	flush()
	return out
}

// sub parses an f-string expression.
func (p *parser) sub(src string, off int, at Pos) Expr {
	p.enter()
	defer p.leave()
	lx := &lexer{file: p.file, src: src, line: at.Line, colOff: at.Col - 1}
	q := &parser{file: p.file, src: src, toks: lx.run(true), depth: p.depth, inFn: p.inFn, ends: p.ends}
	x := q.exprList()
	if q.cur().kind != tEOF {
		q.unexpected()
	}
	p.tall = max(p.tall, q.tall)
	return x
}
