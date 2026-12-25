package workflow

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/mind-vm/gpy"
	"github.com/mind-vm/gpy/internal/syntax"
)

// words are the functions of the vocabulary. The value tells whether the first
// argument must be written out, because the engine or a reader needs it from
// the text.
var words = map[string]bool{
	"agent": true, "signal": true, "stage": true, "when": true,
	"approve": true, "review": true, "all_of": false, "race": false, "correlate": false, "continue_as_new": false, "version": false,
}

// errorNames are the exceptions of the vocabulary; they may be used as values.
var errorNames = []string{"WorkflowTimeout", "AgentError"}

var signalName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// Check implements engine.Language. A name of the vocabulary has to be what it
// says: imported under its own name, never assigned, and only called. It
// also refuses what a diagram could not show, see place.
func (p *Python) Check(code string, agents map[string]bool) error {
	_, err := p.check(code, agents)
	return err
}

// Signals implements engine.Language.
func (p *Python) Signals(code string) ([]string, error) {
	return p.check(code, nil)
}

type checker struct {
	agents  map[string]bool // nil: not checked
	signals []string
	builtin map[string]bool // functions of the host without a module
	err     error
}

func (c *checker) reject(at syntax.Pos, format string, a ...any) {
	if c.err == nil {
		c.err = fmt.Errorf("line %d: %s", at.Line, fmt.Sprintf(format, a...))
	}
}

func (p *Python) check(code string, agents map[string]bool) ([]string, error) {
	m, err := syntax.Parse(fileName, code)
	if err != nil {
		var se *gpy.SyntaxError
		if errors.As(err, &se) {
			return nil, fmt.Errorf("line %d: syntax error: %s", se.Pos.Line, se.Msg)
		}
		return nil, err
	}
	c := &checker{agents: agents, signals: []string{}, builtin: map[string]bool{}}
	for _, f := range p.cfg.Funcs {
		if d := defName.FindStringSubmatch(f.Signature); d != nil && !strings.Contains(f.Name, ".") {
			c.builtin[d[1]] = true
		}
	}
	c.module(m)
	c.outside(m, p.functions(m, assigned(m)))
	if c.err != nil {
		return nil, c.err
	}
	for _, d := range gpy.Check(fileName, code, gpy.CheckOptions{Modules: modules(), Host: p.host}) {
		if d.Error {
			return nil, fmt.Errorf("line %d: %s", d.Line, d.Message)
		}
	}
	sort.Strings(c.signals)
	return slices.Compact(c.signals), nil
}

func (c *checker) module(m *syntax.Module) {
	main := mainOf(m)
	if main == nil {
		c.reject(syntax.Pos{Line: 1}, "a workflow is a function: def %s(input):", entry)
		return
	}
	if a := main.Args; len(a.Params) != 1 || a.Vararg != nil || len(a.KwOnly) > 0 || a.Kwarg != nil || len(main.Decorators) > 0 {
		c.reject(main.Pos, "write the function as def %s(input):, with exactly one parameter", entry)
		return
	}
	syntax.Walk(m.Body, c.stmt)
	c.place(m, main)
}

// bind refuses a name that would hide one of the vocabulary.
func (c *checker) bind(name string, at syntax.Pos) {
	_, word := words[name]
	switch {
	case word || slices.Contains(errorNames, name):
		c.reject(at, "%s belongs to the vocabulary of workflows; use another name", name)
	case strings.HasPrefix(name, "__"):
		c.reject(at, "names that start with __ are not available in a workflow")
	}
}

func (c *checker) args(a *syntax.Args) {
	for _, list := range [][]syntax.Arg{a.Params, a.KwOnly} {
		for _, p := range list {
			c.bind(p.Name, p.Pos)
		}
	}
	for _, p := range []*syntax.Arg{a.Vararg, a.Kwarg} {
		if p != nil {
			c.bind(p.Name, p.Pos)
		}
	}
}

func (c *checker) stmt(s syntax.Stmt) {
	switch s := s.(type) {
	case *syntax.Import:
		for _, n := range s.Names {
			first, _, _ := strings.Cut(n.Name, ".")
			switch first {
			case engineName:
				c.reject(s.Pos, "module %s belongs to the engine; import from %s", engineName, module)
			case module:
				c.reject(s.Pos, "import the names you need: from %s import agent, approve", module)
			}
			c.bind(n.As, s.Pos)
		}
	case *syntax.ImportFrom:
		if s.Module == engineName {
			c.reject(s.Pos, "module %s belongs to the engine; import from %s", engineName, module)
		}
		for _, n := range s.Names {
			_, word := words[n.Name]
			switch {
			case s.Module != module:
				if n.As != "" {
					c.bind(n.As, s.Pos)
				} else {
					c.bind(n.Name, s.Pos)
				}
			case !word && c.builtin[n.Name]:
				c.reject(s.Pos, "%s is built in; use it without an import", n.Name)
			case !word && !slices.Contains(errorNames, n.Name):
				c.reject(s.Pos, "%s has no %s; it has: %s", module, n.Name, strings.Join(vocabularyNames(), ", "))
			case n.As != "" && n.As != n.Name:
				c.reject(s.Pos, "import %s under its own name, so that a reader and the diagram know what is called", n.Name)
			}
		}
	case *syntax.FunctionDef:
		c.bind(s.Name, s.Pos)
		c.args(s.Args)
	case *syntax.ClassDef:
		c.bind(s.Name, s.Pos)
	case *syntax.Try:
		for _, h := range s.Handlers {
			c.bind(h.Name, h.Pos)
		}
	case *syntax.Global:
		for _, n := range s.Names {
			c.bind(n, s.Pos)
		}
	case *syntax.Match:
		for _, k := range s.Cases {
			c.pattern(k.Pat)
		}
	}
	for _, x := range syntax.StmtExprs(s) {
		c.expr(x)
	}
}

func (c *checker) pattern(p syntax.Pattern) {
	bound(p, func(name string) { c.bind(name, p.Position()) })
}

// bound calls f for every name a pattern gives a value.
func bound(p syntax.Pattern, f func(name string)) {
	one := func(name string) {
		if name != "" {
			f(name)
		}
	}
	all := func(ps []syntax.Pattern) {
		for _, x := range ps {
			bound(x, f)
		}
	}
	switch p := p.(type) {
	case *syntax.PatCapture:
		one(p.Name)
	case *syntax.PatStar:
		one(p.Name)
	case *syntax.PatAs:
		one(p.Name)
		bound(p.P, f)
	case *syntax.PatSeq:
		all(p.Elts)
	case *syntax.PatOr:
		all(p.Alts)
	case *syntax.PatMap:
		one(p.Rest)
		all(p.Vals)
	case *syntax.PatClass:
		all(p.Args)
		all(p.KwPat)
	}
}

// expr visits an expression with the targets of assignments, which are names
// as any other: a name of the vocabulary is only right as the function of a
// call.
func (c *checker) expr(x syntax.Expr) {
	called := map[*syntax.Name]bool{}
	syntax.WalkExpr(x, func(x syntax.Expr) bool {
		switch x := x.(type) {
		case *syntax.Call:
			if n, ok := x.Fn.(*syntax.Name); ok {
				if _, word := words[n.ID]; word {
					called[n] = true
					c.call(n, x)
				}
			}
		case *syntax.Name:
			if _, word := words[x.ID]; word && !called[x] {
				c.reject(x.Pos, "%s can only be called, as %s(...); do not assign it or pass it on", x.ID, x.ID)
			}
			if strings.HasPrefix(x.ID, "__") {
				c.reject(x.Pos, "names that start with __ are not available in a workflow")
			}
		case *syntax.NamedExpr:
			c.bind(x.Target.ID, x.Pos)
		case *syntax.Lambda:
			c.args(x.Args)
		case *syntax.Comp:
			for _, g := range x.Gens {
				c.expr(g.Target)
			}
		}
		return c.err == nil
	})
}

func (c *checker) call(n *syntax.Name, call *syntax.Call) {
	if n.ID == "review" && arg(call, 1, "data") == nil {
		c.reject(n.Pos, `review() takes a role and the data the person reads: review("sales", {"subject": s, "body": b}, edit=["body"])`)
	}
	if !words[n.ID] {
		return
	}
	var name string
	if len(call.Args) > 0 {
		if k, ok := call.Args[0].(*syntax.Const); ok {
			name, _ = k.Val.(string)
		}
	}
	switch {
	case name == "":
		c.reject(n.Pos, "the first argument of %s() must be a text written out, not a variable", n.ID)
	case n.ID == "agent" && c.agents != nil && !c.agents[name]:
		var have []string
		for a := range c.agents {
			have = append(have, a)
		}
		sort.Strings(have)
		c.reject(n.Pos, "agent(%q) names an agent this workflow does not declare. Declared: %s", name, strings.Join(have, ", "))
	case n.ID == "signal":
		if !signalName.MatchString(name) {
			c.reject(n.Pos, "the signal name %q must be 1 to 64 letters, digits, '_', '.' or '-'", name)
		}
		c.signals = append(c.signals, name)
	}
}

func vocabularyNames() []string {
	names := slices.Clone(errorNames)
	for n := range words {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
