// Package check finds likely errors in a script before it runs: a linter
// and a gradual type checker. It reports only what it is sure about;
// everything it does not understand has type Any.
package check

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/mind-vm/gpy/internal/syntax"
	"github.com/mind-vm/gpy/internal/vm"
)

// Diagnostic is one finding.
type Diagnostic struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Col     int    `json:"col"`
	Code    string `json:"code"`
	Error   bool   `json:"error"` // would most likely fail at run time
	Message string `json:"message"`
}

func (d Diagnostic) String() string {
	sev := "warning"
	if d.Error {
		sev = "error"
	}
	return fmt.Sprintf("%s:%d:%d: %s: %s [%s]", d.File, d.Line, d.Col, sev, d.Message, d.Code)
}

// Env describes the surroundings of a script.
type Env struct {
	Funcs   map[string]*syntax.FunctionDef            // host functions
	Modules map[string]map[string]*syntax.FunctionDef // host modules
	Names   []string                                  // inputs and variables of an earlier script
	Lost    map[string]string                         // variables that could not be kept, with the reason
	// Local returns the names bound by a local module, or nil.
	Local func(name string) []string
}

type checker struct {
	file    string
	env     Env
	out     []Diagnostic
	seen    map[string]bool
	ignore  map[int32]bool
	quiet   int
	guarded int // try blocks with handlers around the current code
	globals *scope
	star    bool
	loops   int // passes of loops whose findings are not reported
	hints   int // searches for a similar name
	work    int // steps so far, see spend
}

// maxWork ends a check that takes too long, within about two seconds. A script
// of normal size needs a small part of it.
const maxWork = 20_000_000

// tooMuch is the panic that ends a check.
type tooMuch struct{}

func (c *checker) spend(n int) {
	if c.work += n; c.work > maxWork {
		panic(tooMuch{})
	}
}

// mayHint tells whether to look for a similar name. That compares all names,
// so it is done only for the first findings.
func (c *checker) mayHint() bool {
	if c.quiet > 0 || c.hints >= 20 {
		return false
	}
	c.hints++
	return true
}

type binding struct {
	pos    syntax.Pos
	kind   string // import, var, arg, def, class, unpack
	used   bool
	t      *typ // nil: not known yet
	decl   *typ // declared type
	assign int
	shared bool // set by a function through global or nonlocal
}

type scope struct {
	kind   string // module, func, class, comp
	parent *scope
	names  map[string]*binding
	global map[string]bool
	fn     *function
	cls    *class
	yields bool
	later  []func() // function bodies, checked after the scope
}

// Check analyzes a parsed module.
//
// It ends early if the script is made so that a check would take too long, and
// says so in a warning.
func Check(m *syntax.Module, env Env) []Diagnostic {
	c := &checker{file: m.File, env: env, seen: map[string]bool{}, ignore: m.Ignore}
	c.run(m)
	sort.SliceStable(c.out, func(i, j int) bool {
		a, b := c.out[i], c.out[j]
		return a.Line < b.Line || a.Line == b.Line && a.Col < b.Col
	})
	return c.out
}

func (c *checker) run(m *syntax.Module) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(tooMuch); !ok {
				panic(r)
			}
			c.quiet = 0
			c.warn(syntax.Pos{Line: 1, Col: 1}, "too-complex", "the script is too complex to be checked completely")
		}
	}()
	c.globals = c.newScope("module", nil)
	syntax.Walk(m.Body, func(s syntax.Stmt) { // functions may create globals
		if g, ok := s.(*syntax.Global); ok {
			for _, n := range g.Names {
				c.globals.names[n] = &binding{pos: g.Pos, kind: "global", assign: 2, used: true, shared: true}
			}
		}
	})
	c.collect(c.globals, m.Body)
	c.block(c.globals, m.Body)
	c.finish(c.globals)
	for _, p := range m.Escapes {
		c.warn(p, "newline-escape", `\n in this multi-line text becomes a line break; write r"""...""" if the text shall contain the two characters, for example in source code`)
	}
}

func (c *checker) report(p syntax.Pos, err bool, code, f string, a ...any) {
	// In a try block a failure may be what the script expects.
	err = err && c.guarded == 0
	if c.quiet > 0 || c.ignore[p.Line] {
		return
	}
	d := Diagnostic{File: c.file, Line: int(p.Line), Col: int(p.Col), Code: code, Error: err, Message: fmt.Sprintf(f, a...)}
	k := fmt.Sprint(d.Line, ":", d.Col, d.Code, d.Message)
	if !c.seen[k] {
		c.seen[k] = true
		c.out = append(c.out, d)
	}
}
func (c *checker) err(p syntax.Pos, code, f string, a ...any) { c.report(p, true, code, f, a...) }

// clash is err for a finding that may concern only a part of a guessed type,
// see guessed. It is then a warning.
func (c *checker) clash(p syntax.Pos, whole []*typ, code, f string, a ...any) {
	c.report(p, !slices.ContainsFunc(whole, (*typ).guessed), code, f, a...)
}
func (c *checker) warn(p syntax.Pos, code, f string, a ...any) { c.report(p, false, code, f, a...) }

func (c *checker) newScope(kind string, parent *scope) *scope {
	return &scope{kind: kind, parent: parent, names: map[string]*binding{}, global: map[string]bool{}}
}

// ---- name collection ----

func (c *checker) bind(s *scope, n string, p syntax.Pos, kind string) {
	if s.global[n] {
		return // global and nonlocal names are bound elsewhere
	}
	if b := s.names[n]; b != nil {
		b.assign++
		return
	}
	s.names[n] = &binding{pos: p, kind: kind, assign: 1}
}

func (c *checker) bindTarget(s *scope, x syntax.Expr, kind string) {
	switch x := x.(type) {
	case *syntax.Name:
		c.bind(s, x.ID, x.Pos, kind)
	case *syntax.Tuple:
		for _, e := range x.Elts {
			c.bindTarget(s, e, "unpack")
		}
	case *syntax.List:
		for _, e := range x.Elts {
			c.bindTarget(s, e, "unpack")
		}
	case *syntax.Starred:
		c.bindTarget(s, x.X, "unpack")
	}
}

// collect records every name bound directly in a scope.
func (c *checker) collect(s *scope, body []syntax.Stmt) {
	if s.kind == "func" {
		defer func() {
			syntax.Walk(body, func(st syntax.Stmt) {
				if x, ok := st.(*syntax.Nonlocal); ok {
					for _, n := range x.Names {
						if b := s.names[n]; b != nil {
							b.shared = true
						}
					}
				}
			})
		}()
	}
	for _, st := range body {
		switch st := st.(type) {
		case *syntax.Global:
			for _, n := range st.Names {
				s.global[n] = true
			}
		case *syntax.Nonlocal:
			for _, n := range st.Names {
				s.global[n] = true // not local
				for p := s.parent; p != nil; p = p.parent {
					if b := p.names[n]; b != nil && p.kind == "func" {
						b.assign += 2
						b.used = true
						break
					}
				}
			}
		case *syntax.Assign:
			for _, t := range st.Targets {
				c.bindTarget(s, t, "var")
			}
		case *syntax.AugAssign:
			c.bindTarget(s, st.Target, "var")
		case *syntax.AnnAssign:
			c.bindTarget(s, st.Target, "var")
		case *syntax.TypeAlias:
			c.bind(s, st.Name, st.Pos, "def")
		case *syntax.Import:
			for _, n := range st.Names {
				name := n.As
				if name == "" {
					name, _, _ = strings.Cut(n.Name, ".")
				}
				c.bind(s, name, n.Pos, "import")
			}
		case *syntax.ImportFrom:
			for _, n := range st.Names {
				if n.Name == "*" {
					c.star = true
					continue
				}
				name := n.As
				if name == "" {
					name = n.Name
				}
				c.bind(s, name, n.Pos, "import")
				if st.Module == "__future__" || n.As == n.Name && n.As != "" {
					s.names[name].used = true
				}
			}
		case *syntax.FunctionDef:
			for _, x := range st.Decorators {
				c.walrus(s, x)
			}
			for _, a := range append(append([]syntax.Arg{}, st.Args.Params...), st.Args.KwOnly...) {
				c.walrus(s, a.Default)
			}
			c.bind(s, st.Name, st.Pos, "def")
		case *syntax.ClassDef:
			c.bind(s, st.Name, st.Pos, "class")
		case *syntax.If:
			c.walrus(s, st.Cond)
			c.collect(s, st.Body)
			c.collect(s, st.Else)
		case *syntax.While:
			c.walrus(s, st.Cond)
			c.collect(s, st.Body)
			c.collect(s, st.Else)
		case *syntax.For:
			c.bindTarget(s, st.Target, "loop")
			c.collect(s, st.Body)
			c.collect(s, st.Else)
		case *syntax.With:
			for _, it := range st.Items {
				if it.Target != nil {
					c.bindTarget(s, it.Target, "with")
				}
			}
			c.collect(s, st.Body)
		case *syntax.Try:
			c.collect(s, st.Body)
			for _, h := range st.Handlers {
				if h.Name != "" {
					c.bind(s, h.Name, h.Pos, "except")
				}
				c.collect(s, h.Body)
			}
			c.collect(s, st.Else)
			c.collect(s, st.Finally)
		case *syntax.Match:
			for _, k := range st.Cases {
				c.patNames(s, k.Pat)
				c.collect(s, k.Body)
			}
		}
		for _, x := range stmtExprs(st) {
			c.walrus(s, x)
		}
	}
}

func (c *checker) patNames(s *scope, p syntax.Pattern) {
	name := func(n string) {
		if n != "" {
			c.bind(s, n, p.Position(), "unpack")
		}
	}
	switch p := p.(type) {
	case *syntax.PatCapture:
		name(p.Name)
	case *syntax.PatStar:
		name(p.Name)
	case *syntax.PatAs:
		c.patNames(s, p.P)
		name(p.Name)
	case *syntax.PatOr:
		for _, x := range p.Alts {
			c.patNames(s, x)
		}
	case *syntax.PatSeq:
		for _, x := range p.Elts {
			c.patNames(s, x)
		}
	case *syntax.PatMap:
		for _, x := range p.Vals {
			c.patNames(s, x)
		}
		name(p.Rest)
	case *syntax.PatClass:
		for _, x := range append(append([]syntax.Pattern{}, p.Args...), p.KwPat...) {
			c.patNames(s, x)
		}
	}
}

func stmtExprs(s syntax.Stmt) []syntax.Expr {
	switch s := s.(type) {
	case *syntax.ExprStmt:
		return []syntax.Expr{s.X}
	case *syntax.Assign:
		return append([]syntax.Expr{s.Val}, s.Targets...)
	case *syntax.AugAssign:
		return []syntax.Expr{s.Val}
	case *syntax.AnnAssign:
		return []syntax.Expr{s.Val}
	case *syntax.Return:
		return []syntax.Expr{s.X}
	case *syntax.Assert:
		return []syntax.Expr{s.Cond, s.Msg}
	case *syntax.For:
		return []syntax.Expr{s.Iter}
	}
	return nil
}

// walrus binds names assigned with := inside an expression.
func (c *checker) walrus(s *scope, x syntax.Expr) {
	syntax.WalkExpr(x, func(e syntax.Expr) bool {
		if n, ok := e.(*syntax.NamedExpr); ok {
			c.bind(s, n.Target.ID, n.Pos, "var")
		}
		_, lam := e.(*syntax.Lambda)
		return !lam
	})
}

// finish checks deferred function bodies and unused names.
func (c *checker) finish(s *scope) {
	for i := 0; i < len(s.later); i++ {
		s.later[i]()
	}
	for n, b := range s.names {
		if b.used || strings.HasPrefix(n, "_") {
			continue
		}
		switch {
		case b.kind == "import":
			c.warn(b.pos, "unused-import", "'%s' is imported but never used", n)
		case b.kind == "var" && s.kind == "func":
			c.warn(b.pos, "unused-variable", "local variable '%s' is assigned but never used", n)
		}
	}
}

func (s *scope) lookup(n string) (*binding, *scope) {
	for c := s; c != nil; c = c.parent {
		if c.kind == "class" && c != s {
			continue
		}
		if b := c.names[n]; b != nil && !(c.global[n] && c.kind != "module") {
			return b, c
		}
	}
	return nil, nil
}

func (c *checker) load(s *scope, x *syntax.Name) *typ {
	if b, _ := s.lookup(x.ID); b != nil {
		b.used = true
		if b.decl != nil && b.t == nil {
			return b.decl
		}
		switch {
		case b.t == nil, b.shared && b.t.k == kNone:
			return tAny
		case b.shared:
			return soften(b.t)
		}
		return b.t
	}
	for _, n := range c.env.Names { // these replace host functions
		if n == x.ID {
			return tAny
		}
	}
	if f := c.env.Funcs[x.ID]; f != nil {
		return c.hostFunc(f)
	}
	if builtinNames[x.ID] {
		if vm.Unavailable(x.ID) {
			c.err(x.Pos, "unsupported", "%s() is not available in the sandbox", x.ID)
			return tAny
		}
		switch x.ID {
		case "int", "float", "str", "bool", "bytes", "list", "dict", "set", "tuple", "object":
			return &typ{k: kClass, cls: builtinClass(x.ID)}
		}
		return &typ{k: kBasic, name: "builtin " + x.ID}
	}
	switch x.ID {
	case "__name__", "__file__", "__doc__", "__class__", "__qualname__", "__module__":
		return tAny
	}
	if !c.star {
		hint := ""
		if r, ok := c.env.Lost[x.ID]; ok {
			hint = fmt.Sprintf(": it was not kept from the earlier script (%s), define it again", r)
		} else if g := c.closest(s, x.ID); g != "" {
			hint = fmt.Sprintf(", did you mean '%s'?", g)
		} else if vm.HasModule(x.ID) {
			hint = fmt.Sprintf(", did you forget 'import %s'?", x.ID)
		}
		c.err(x.Pos, "undefined-name", "name '%s' is not defined%s", x.ID, hint)
	}
	return tAny
}

var builtinClasses = map[string]*class{}

func init() {
	for _, n := range []string{"int", "float", "str", "bool", "bytes", "list", "dict", "set", "tuple", "object"} {
		builtinClasses[n] = &class{name: n, opaque: true}
	}
}

func builtinClass(n string) *class { return builtinClasses[n] }

var builtinNames = func() map[string]bool {
	m := map[string]bool{}
	for _, n := range vm.Builtins() {
		m[n] = true
	}
	return m
}()

func (c *checker) closest(s *scope, n string) string {
	if !c.mayHint() {
		return ""
	}
	best, bd := "", 3
	if len(n) < 4 {
		bd = 2
	}
	try := func(x string) {
		c.spend(1)
		if d := distance(n, x, 3); x != n && (d < bd || d == bd && best != "" && x < best) {
			best, bd = x, d
		}
	}
	for p := s; p != nil; p = p.parent {
		for x := range p.names {
			try(x)
		}
	}
	for x := range c.env.Funcs {
		try(x)
	}
	for x := range builtinNames {
		if !vm.Unavailable(x) {
			try(x)
		}
	}
	return best
}

func distance(a, b string, limit int) int {
	if len(a)-len(b) >= limit || len(b)-len(a) >= limit || len(a) > 100 {
		return limit
	}
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			d := 1
			if a[i-1] == b[j-1] {
				d = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+d)
		}
		prev = cur
	}
	return prev[len(b)]
}

// Names lists the names a module binds at top level. "*" is included when
// the list may be incomplete.
func Names(m *syntax.Module) []string {
	c := &checker{file: m.File, seen: map[string]bool{}}
	c.globals = c.newScope("module", nil)
	c.collect(c.globals, m.Body)
	out := []string{"__name__"}
	for n := range c.globals.names {
		out = append(out, n)
	}
	if c.star {
		out = append(out, "*")
	}
	syntax.Walk(m.Body, func(s syntax.Stmt) {
		if g, ok := s.(*syntax.Global); ok {
			out = append(out, g.Names...)
		}
	})
	return out
}
