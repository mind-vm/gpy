package compile

import (
	"sort"
	"strings"

	"github.com/mind-vm/gpy/internal/syntax"
)

type scopeKind uint8

const (
	scModule scopeKind = iota
	scFunc
	scClass
	scComp
)

type symbol struct {
	name  string
	frame *scope
	slot  int
	cell  bool
}

type scope struct {
	kind     scopeKind
	parent   *scope
	frame    *scope // scope owning the local slots (itself unless scComp)
	syms     map[string]*symbol
	global   map[string]bool
	nonlocal map[string]syntax.Pos
	used     map[string]bool
	names    []string // slot names, frames only
	free     []*symbol
	freeIdx  map[*symbol]int
	class    string // enclosing class name, for private names
	yields   bool
	genexp   bool
	bound    map[string]bool // names assigned in a class body
	comps    []*scope        // comprehension scopes sharing this frame
}

type use struct {
	s    *scope
	name string
}

type analyzer struct {
	file   string
	scopes map[any]*scope
	uses   []use
	cur    *scope
	bound  map[string]bool // global names, only collected for Names
}

func (a *analyzer) fail(p syntax.Pos, msg string) {
	panic(&syntax.Error{File: a.file, Pos: p, Msg: msg})
}

func newScope(kind scopeKind, parent *scope) *scope {
	s := &scope{kind: kind, parent: parent, syms: map[string]*symbol{}}
	if parent != nil {
		s.class = parent.class
	}
	if kind == scComp {
		s.frame = parent.frame
		s.frame.comps = append(s.frame.comps, s)
	} else {
		s.frame = s
		s.freeIdx = map[*symbol]int{}
	}
	return s
}

func mangle(class, name string) string {
	if class == "" || !strings.HasPrefix(name, "__") || strings.HasSuffix(name, "__") || strings.Contains(name, ".") {
		return name
	}
	class = strings.TrimLeft(class, "_")
	if class == "" {
		return name
	}
	return "_" + class + name
}

// find resolves a name. A nil symbol means a global (or class) name.
func (s *scope) find(name string) *symbol {
	for c := s; c != nil; c = c.parent {
		if c.global[name] || c.bound[name] && c == s && c.nonlocal[name].Line == 0 {
			return nil
		}
		if sy := c.syms[name]; sy != nil {
			return sy
		}
	}
	return nil
}

func (s *scope) declare(name string) *symbol {
	if sy := s.syms[name]; sy != nil {
		return sy
	}
	sy := &symbol{name: name, frame: s.frame, slot: len(s.frame.names)}
	s.frame.names = append(s.frame.names, name)
	s.syms[name] = sy
	return sy
}

func (s *scope) temp() int {
	s.frame.names = append(s.frame.names, "")
	return len(s.frame.names) - 1
}

// bind records an assignment to name. Comprehension scopes only hold their
// loop variables, so other bindings go to the enclosing scope.
func (a *analyzer) bind(name string, p syntax.Pos) {
	s := a.cur
	for s.kind == scComp || s.genexp {
		if s.syms[name] != nil {
			a.fail(p, "assignment expression cannot rebind comprehension iteration variable '"+name+"'")
		}
		s = s.parent
	}
	name = mangle(s.class, name)
	if a.bound != nil && (s.kind == scModule || s.global[name]) {
		a.bound[name] = true
	}
	if s.kind == scClass {
		if s.bound == nil {
			s.bound = map[string]bool{}
		}
		s.bound[name] = true
	}
	if s.kind == scFunc && !s.global[name] {
		if _, nl := s.nonlocal[name]; nl {
			a.use(name)
			return
		}
		s.declare(name)
	}
}

func (a *analyzer) use(name string) {
	name = mangle(a.cur.class, name)
	f := a.cur.frame
	if f.used == nil {
		f.used = map[string]bool{}
	}
	f.used[name] = true
	a.uses = append(a.uses, use{a.cur, name})
}

func (a *analyzer) resolve() {
	for _, u := range a.uses {
		sy := u.s.find(u.name)
		if sy == nil || sy.frame == u.s.frame {
			continue
		}
		sy.cell = true
		for c := u.s.frame; c != nil && c != sy.frame; c = c.parent.frame {
			if _, ok := c.freeIdx[sy]; !ok {
				c.freeIdx[sy] = len(c.free)
				c.free = append(c.free, sy)
			}
			if c.parent == nil {
				break
			}
		}
	}
	for _, s := range a.scopes {
		for n, p := range s.nonlocal {
			if sy := s.parent.find(n); sy == nil {
				a.fail(p, "no binding for nonlocal '"+n+"' found")
			}
		}
	}
}

func (a *analyzer) in(s *scope, node any, f func()) {
	old := a.cur
	a.cur = s
	a.scopes[node] = s
	f()
	a.cur = old
}

func (a *analyzer) stmts(b []syntax.Stmt) {
	for _, s := range b {
		a.stmt(s)
	}
}

func (a *analyzer) args(ar *syntax.Args) {
	for _, x := range ar.Params {
		a.expr(x.Default)
	}
	for _, x := range ar.KwOnly {
		a.expr(x.Default)
	}
}

func (a *analyzer) function(node any, ar *syntax.Args, body func()) {
	a.args(ar)
	s := newScope(scFunc, a.cur)
	for _, x := range ar.Params {
		s.declare(mangle(s.class, x.Name))
	}
	for _, x := range ar.KwOnly {
		s.declare(mangle(s.class, x.Name))
	}
	if ar.Vararg != nil {
		s.declare(ar.Vararg.Name)
	}
	if ar.Kwarg != nil {
		s.declare(ar.Kwarg.Name)
	}
	a.in(s, node, body)
}

func (a *analyzer) stmt(s syntax.Stmt) {
	switch s := s.(type) {
	case *syntax.ExprStmt:
		a.expr(s.X)
	case *syntax.Assign:
		a.expr(s.Val)
		for _, t := range s.Targets {
			a.target(t)
		}
	case *syntax.AugAssign:
		a.expr(s.Target)
		a.expr(s.Val)
		a.target(s.Target)
	case *syntax.AnnAssign:
		a.expr(s.Val)
		a.target(s.Target)
	case *syntax.Return:
		a.expr(s.X)
	case *syntax.Raise:
		a.expr(s.X)
		a.expr(s.Cause)
	case *syntax.Del:
		for _, t := range s.Targets {
			a.expr(t)
			a.target(t)
		}
	case *syntax.Global:
		f := a.cur.frame
		for _, n := range s.Names {
			if f.kind == scModule {
				continue
			}
			if f.syms[n] != nil || f.used[n] {
				a.fail(s.Pos, "name '"+n+"' is used prior to global declaration")
			}
			if f.global == nil {
				f.global = map[string]bool{}
			}
			f.global[n] = true
		}
	case *syntax.Nonlocal:
		f := a.cur.frame
		if f.kind == scModule {
			a.fail(s.Pos, "nonlocal declaration not allowed at module level")
		}
		for _, n := range s.Names {
			if f.syms[n] != nil || f.used[n] {
				a.fail(s.Pos, "name '"+n+"' is used prior to nonlocal declaration")
			}
			if f.nonlocal == nil {
				f.nonlocal = map[string]syntax.Pos{}
			}
			f.nonlocal[n] = s.Pos
		}
	case *syntax.Import:
		for _, n := range s.Names {
			a.bind(importTarget(n), n.Pos)
		}
	case *syntax.ImportFrom:
		for _, n := range s.Names {
			if n.Name == "*" {
				if a.cur.kind != scModule {
					a.fail(n.Pos, "import * only allowed at module level")
				}
				if a.bound != nil {
					a.bound["*"+s.Module] = true
				}
				continue
			}
			a.bind(aliasName(n), n.Pos)
		}
	case *syntax.If:
		a.expr(s.Cond)
		a.stmts(s.Body)
		a.stmts(s.Else)
	case *syntax.While:
		a.expr(s.Cond)
		a.stmts(s.Body)
		a.stmts(s.Else)
	case *syntax.For:
		a.expr(s.Iter)
		a.target(s.Target)
		a.stmts(s.Body)
		a.stmts(s.Else)
	case *syntax.Try:
		a.stmts(s.Body)
		for _, h := range s.Handlers {
			a.expr(h.Type)
			if h.Name != "" {
				a.bind(h.Name, h.Pos)
			}
			a.stmts(h.Body)
		}
		a.stmts(s.Else)
		a.stmts(s.Finally)
	case *syntax.With:
		for _, it := range s.Items {
			a.expr(it.X)
			if it.Target != nil {
				a.target(it.Target)
			}
		}
		a.stmts(s.Body)
	case *syntax.FunctionDef:
		a.exprs(s.Decorators)
		a.bind(s.Name, s.Pos)
		a.function(s, s.Args, func() { a.stmts(s.Body) })
	case *syntax.ClassDef:
		a.exprs(s.Decorators)
		a.exprs(s.Bases)
		for _, k := range s.Kw {
			a.expr(k.Val)
		}
		a.bind(s.Name, s.Pos)
		c := newScope(scClass, a.cur)
		c.class = s.Name
		c.declare("__class__")
		a.in(c, s, func() { a.stmts(s.Body) })
	case *syntax.Assert:
		a.expr(s.Cond)
		a.expr(s.Msg)
	case *syntax.Match:
		a.expr(s.Subject)
		for _, c := range s.Cases {
			a.pattern(c.Pat)
			a.expr(c.Guard)
			a.stmts(c.Body)
		}
	case *syntax.TypeAlias:
		a.bind(s.Name, s.Pos)
	}
}

func importTarget(n syntax.Alias) string {
	if n.As != "" {
		return n.As
	}
	top, _, _ := strings.Cut(n.Name, ".")
	return top
}
func aliasName(n syntax.Alias) string {
	if n.As != "" {
		return n.As
	}
	return n.Name
}

func (a *analyzer) pattern(p syntax.Pattern) {
	name := func(n string) {
		if n != "" {
			a.bind(n, p.Position())
		}
	}
	switch p := p.(type) {
	case *syntax.PatValue:
		a.expr(p.X)
	case *syntax.PatCapture:
		name(p.Name)
	case *syntax.PatStar:
		name(p.Name)
	case *syntax.PatAs:
		a.pattern(p.P)
		name(p.Name)
	case *syntax.PatOr:
		for _, x := range p.Alts {
			a.pattern(x)
		}
	case *syntax.PatSeq:
		for _, x := range p.Elts {
			a.pattern(x)
		}
	case *syntax.PatMap:
		a.exprs(p.Keys)
		for _, x := range p.Vals {
			a.pattern(x)
		}
		name(p.Rest)
	case *syntax.PatClass:
		a.expr(p.Cls)
		for _, x := range p.Args {
			a.pattern(x)
		}
		for _, x := range p.KwPat {
			a.pattern(x)
		}
	}
}

func (a *analyzer) target(x syntax.Expr) {
	switch x := x.(type) {
	case *syntax.Name:
		a.bind(x.ID, x.Pos)
		a.use(x.ID)
	case *syntax.Tuple:
		for _, e := range x.Elts {
			a.target(e)
		}
	case *syntax.List:
		for _, e := range x.Elts {
			a.target(e)
		}
	case *syntax.Starred:
		a.target(x.X)
	default:
		a.expr(x)
	}
}

// compTarget declares comprehension loop variables in the current scope.
func (a *analyzer) compTarget(x syntax.Expr) {
	switch x := x.(type) {
	case *syntax.Name:
		a.cur.declare(mangle(a.cur.class, x.ID))
	case *syntax.Tuple:
		for _, e := range x.Elts {
			a.compTarget(e)
		}
	case *syntax.List:
		for _, e := range x.Elts {
			a.compTarget(e)
		}
	case *syntax.Starred:
		a.compTarget(x.X)
	default:
		a.expr(x)
	}
}

func (a *analyzer) exprs(xs []syntax.Expr) {
	for _, x := range xs {
		a.expr(x)
	}
}

func (a *analyzer) expr(x syntax.Expr) {
	if x == nil {
		return
	}
	switch x := x.(type) {
	case *syntax.Name:
		a.use(x.ID)
	case *syntax.JoinedStr:
		a.exprs(x.Parts)
	case *syntax.FormattedValue:
		a.expr(x.X)
		a.expr(x.Spec)
	case *syntax.BinOp:
		a.expr(x.L)
		a.expr(x.R)
	case *syntax.UnaryOp:
		a.expr(x.X)
	case *syntax.BoolOp:
		a.exprs(x.Vals)
	case *syntax.Compare:
		a.expr(x.L)
		a.exprs(x.Rest)
	case *syntax.Call:
		if isSuper(x) && a.cur.frame.kind == scFunc {
			a.use("__class__")
			if len(a.cur.frame.names) > 0 {
				a.use(a.cur.frame.names[0])
			}
		}
		a.expr(x.Fn)
		a.exprs(x.Args)
		for _, k := range x.Kw {
			a.expr(k.Val)
		}
	case *syntax.Attribute:
		a.expr(x.X)
	case *syntax.Subscript:
		a.expr(x.X)
		a.expr(x.Idx)
	case *syntax.Slice:
		a.expr(x.Lo)
		a.expr(x.Hi)
		a.expr(x.Step)
	case *syntax.List:
		a.exprs(x.Elts)
	case *syntax.Tuple:
		a.exprs(x.Elts)
	case *syntax.Set:
		a.exprs(x.Elts)
	case *syntax.Dict:
		a.exprs(x.Keys)
		a.exprs(x.Vals)
	case *syntax.Comp:
		a.expr(x.Gens[0].Iter)
		kind := scComp
		if x.Kind == syntax.CompGen {
			kind = scFunc
		}
		s := newScope(kind, a.cur)
		if kind == scFunc {
			s.declare(".0")
			s.genexp = true
		}
		a.in(s, x, func() {
			for i, g := range x.Gens {
				if i > 0 {
					a.expr(g.Iter)
				}
				a.compTarget(g.Target)
				a.exprs(g.Ifs)
			}
			a.expr(x.Elt)
			a.expr(x.Val)
		})
	case *syntax.Lambda:
		a.function(x, x.Args, func() { a.expr(x.Body) })
	case *syntax.IfExp:
		a.expr(x.Cond)
		a.expr(x.Then)
		a.expr(x.Else)
	case *syntax.NamedExpr:
		a.expr(x.Val)
		a.bind(x.Target.ID, x.Pos)
		a.use(x.Target.ID)
	case *syntax.Starred:
		a.expr(x.X)
	case *syntax.Yield:
		if a.cur.kind == scComp {
			a.fail(x.Pos, "'yield' inside comprehension")
		}
		a.cur.frame.yields = true
		a.expr(x.X)
	}
}

// isSuper matches a zero-argument super() call.
func isSuper(c *syntax.Call) bool {
	n, ok := c.Fn.(*syntax.Name)
	return ok && n.ID == "super" && len(c.Args) == 0 && len(c.Kw) == 0
}

// Names lists the global names a module binds and those it uses without
// binding them, including uses in functions. Star imports are listed as "*"
// followed by the name of the module.
func Names(m *syntax.Module) (sets, uses []string, err error) {
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(*syntax.Error)
			if !ok {
				panic(r)
			}
			err = e
		}
	}()
	a := &analyzer{file: m.File, scopes: map[any]*scope{}, bound: map[string]bool{}}
	root := newScope(scModule, nil)
	a.in(root, m, func() { a.stmts(m.Body) })
	a.resolve()
	used := map[string]bool{}
	for _, u := range a.uses {
		inClass := u.s.kind == scClass && u.s.bound[u.name]
		if u.s.find(u.name) == nil && !inClass && !a.bound[u.name] {
			used[u.name] = true
		}
	}
	return sorted(a.bound), sorted(used), nil
}

func sorted(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for n := range m {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
