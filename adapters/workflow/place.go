package workflow

import (
	"slices"

	"github.com/mind-vm/gpy/internal/syntax"
)

// waits are the calls a script waits in. A diagram shows each as a step, so
// they must stand where a reader sees when and how often they run.
var waits = map[string]bool{"agent": true, "approve": true, "review": true, "all_of": true, "race": true, "signal": true}

// where is the place of an expression.
type where struct {
	fn    bool // in a function other than workflow()
	maybe bool // whether it runs is decided in the same expression
	each  bool // in a comprehension
}

// place checks that the calls of the vocabulary and the branches stand where
// the diagram can show them.
func (c *checker) place(m *syntax.Module, main *syntax.FunctionDef) {
	for _, s := range m.Body {
		if s != syntax.Stmt(main) {
			c.placeStmt(s, true, false)
		}
	}
	for _, s := range main.Body {
		c.placeStmt(s, false, true)
	}
}

// outside refuses calls of the host before workflow() starts. They would run,
// but no diagram has a place for them.
func (c *checker) outside(m *syntax.Module, funcs map[string]string) {
	var list func(b []syntax.Stmt)
	list = func(b []syntax.Stmt) {
		for _, s := range b {
			for _, x := range syntax.StmtExprs(s) {
				syntax.WalkExpr(x, func(x syntax.Expr) bool {
					switch x := x.(type) {
					case *syntax.Lambda:
						return false
					case *syntax.Call:
						if n := source(x.Fn); funcs[n] != "" {
							c.reject(x.Pos, "call %s() in %s(), not outside of it", n, entry)
						}
					}
					return true
				})
			}
			if _, ok := s.(*syntax.FunctionDef); !ok {
				for _, b := range bodies(s) {
					list(b)
				}
			}
		}
	}
	list(m.Body)
}

// placeStmt checks a statement and those in it. top: directly in workflow().
func (c *checker) placeStmt(s syntax.Stmt, fn, top bool) {
	if c.err != nil {
		return
	}
	var ok *syntax.Call // the call that may stand here, and only here
	switch s := s.(type) {
	case *syntax.ExprStmt:
		if x := word(s.X, "stage"); x != nil && top {
			ok = x
		}
	case *syntax.Return:
		if x := word(s.X, "continue_as_new"); x != nil && !fn {
			ok = x
		}
	case *syntax.If:
		c.labelled(s.Cond, "if", fn)
	case *syntax.Match:
		c.labelled(s.Subject, "match", fn)
		for _, k := range s.Cases {
			if k.Guard != nil { // which guards run depends on the cases before
				c.placeExpr(k.Guard, where{fn: fn, maybe: true}, nil)
			}
		}
	case *syntax.FunctionDef, *syntax.ClassDef:
		fn = true
	}
	for _, x := range syntax.StmtExprs(s) {
		c.placeExpr(x, where{fn: fn}, ok)
	}
	for _, b := range bodies(s) {
		for _, x := range b {
			c.placeStmt(x, fn, false)
		}
	}
}

// labelled requires the label the diagram shows; a condition cannot be turned
// into words reliably.
func (c *checker) labelled(x syntax.Expr, kind string, fn bool) {
	if !fn && word(x, "when") == nil {
		c.reject(x.Position(), `write the condition of %s as when("label", condition), for example %s when("amount over 10000", k["amount"] > 10000): the label is what people read in the diagram`, kind, kind)
	}
}

func (c *checker) placeExpr(x syntax.Expr, w where, ok *syntax.Call) {
	syntax.WalkExpr(x, func(x syntax.Expr) bool {
		if c.err != nil {
			return false
		}
		switch x := x.(type) {
		case *syntax.Call:
			c.placeCall(x, w, ok)
			return false
		case *syntax.Lambda:
			for _, a := range slices.Concat(x.Args.Params, x.Args.KwOnly) {
				if a.Default != nil {
					c.placeExpr(a.Default, w, nil)
				}
			}
			w.fn = true
			c.placeExpr(x.Body, w, nil)
			return false
		case *syntax.BoolOp:
			c.placeExpr(x.Vals[0], w, nil)
			w.maybe = true
			for _, v := range x.Vals[1:] {
				c.placeExpr(v, w, nil)
			}
			return false
		case *syntax.IfExp:
			c.placeExpr(x.Cond, w, nil)
			w.maybe = true
			c.placeExpr(x.Then, w, nil)
			c.placeExpr(x.Else, w, nil)
			return false
		case *syntax.Comp:
			c.placeExpr(x.Gens[0].Iter, w, nil)
			w.each = true
			for i, g := range x.Gens {
				if i > 0 {
					c.placeExpr(g.Iter, w, nil)
				}
				for _, f := range g.Ifs {
					c.placeExpr(f, w, nil)
				}
			}
			c.placeExpr(x.Elt, w, nil)
			if x.Val != nil {
				c.placeExpr(x.Val, w, nil)
			}
			return false
		case *syntax.Yield:
			if !w.fn {
				c.reject(x.Pos, "%s() is a plain function and cannot use yield", entry)
			}
		}
		return true
	})
}

func (c *checker) placeCall(x *syntax.Call, w where, ok *syntax.Call) {
	name := ""
	if n, is := x.Fn.(*syntax.Name); is {
		if _, is := words[n.ID]; is {
			name = n.ID
		}
	}
	switch {
	case name == "stage" && x != ok:
		c.reject(x.Pos, "stage() must be a statement of its own directly in %s(), not inside if, loops, functions or expressions: each stage is a section of the diagram", entry)
	case name == "continue_as_new" && x != ok:
		c.reject(x.Pos, "write return continue_as_new(input), directly in %s() and not in another function: it ends this run and starts the next", entry)
	case !waits[name]:
	case w.fn:
		c.reject(x.Pos, "%s() waits, so it must be called in %s() itself and not in another function; agent and approve may also be the branch of all_of or race, as lambda: agent(...)", name, entry)
	case w.maybe:
		c.reject(x.Pos, `%s() must not depend on another part of the same expression; write if when("label", condition): and call it there`, name)
	case w.each:
		c.reject(x.Pos, "%s() waits, so it cannot be called in a comprehension; write a for loop, or all_of([lambda x=x: agent(...) for x in items])", name)
	}
	if c.err != nil {
		return
	}
	args := x.Args
	if name == "all_of" || name == "race" {
		c.branches(x, name, w)
		if len(args) > 0 {
			args = args[1:]
		}
	}
	c.placeExpr(x.Fn, w, nil)
	for _, a := range args {
		c.placeExpr(a, w, nil)
	}
	for _, k := range x.Kw {
		c.placeExpr(k.Val, w, nil)
	}
}

// branches checks that every branch of all_of and race is one call that can be
// read from the script.
func (c *checker) branches(x *syntax.Call, name string, w where) {
	list, comp, ok := thunks(x)
	if !ok {
		c.reject(x.Pos, "the first argument of %s() must be a list written out, as %s([lambda: agent(...), lambda: agent(...)]) or %s([lambda x=x: agent(..., x) for x in items])", name, name, name)
		return
	}
	bound := map[string]bool{}
	if comp != nil {
		c.placeExpr(&syntax.Comp{Pos: comp.Pos, Kind: comp.Kind, Elt: &syntax.Const{Pos: comp.Pos}, Gens: comp.Gens}, w, nil)
		for _, g := range comp.Gens {
			syntax.WalkExpr(g.Target, func(x syntax.Expr) bool {
				if n, ok := x.(*syntax.Name); ok {
					bound[n.ID] = true
				}
				return true
			})
		}
	}
	for _, e := range list {
		l, _ := e.(*syntax.Lambda)
		var call *syntax.Call
		if l != nil {
			call, _ = l.Body.(*syntax.Call)
		}
		if call == nil || !defaultsOnly(l.Args) {
			c.reject(e.Position(), "every branch of %s() must be a lambda without parameters and with a single call, as lambda: agent(name, input); put anything else before the %s()", name, name)
			return
		}
		if n, ok := call.Fn.(*syntax.Name); ok {
			if _, isWord := words[n.ID]; isWord && n.ID != "agent" && n.ID != "approve" {
				c.reject(call.Pos, "%s() cannot be a branch of %s(); call it before or after", n.ID, name)
				return
			}
		}
		if arg(call, 3, "timeout") != nil && word(call, "agent") != nil {
			c.reject(call.Pos, "in %s() the timeout belongs to the group: %s([...], timeout=\"10m\")", name, name)
			return
		}
		own := map[string]bool{}
		for _, a := range slices.Concat(l.Args.Params, l.Args.KwOnly) {
			own[a.Name] = true
			c.placeExpr(a.Default, w, nil)
		}
		// Python looks a variable up when the function runs. By then the loop
		// is over, and every branch would get the last item.
		syntax.WalkExpr(l.Body, func(x syntax.Expr) bool {
			if n, ok := x.(*syntax.Name); ok && bound[n.ID] && !own[n.ID] {
				c.reject(n.Pos, "every branch would see the last %s; write lambda %s=%s: ...", n.ID, n.ID, n.ID)
			}
			return c.err == nil
		})
		in := where{fn: true}
		c.placeExpr(call.Fn, in, nil)
		for _, a := range call.Args {
			c.placeExpr(a, in, nil)
		}
		for _, k := range call.Kw {
			c.placeExpr(k.Val, in, nil)
		}
	}
}

func defaultsOnly(a *syntax.Args) bool {
	for _, p := range slices.Concat(a.Params, a.KwOnly) {
		if p.Default == nil {
			return false
		}
	}
	return a.Vararg == nil && a.Kwarg == nil
}

// thunks are the branches of an all_of or race; comp is set if they are made
// by a comprehension.
func thunks(x *syntax.Call) (list []syntax.Expr, comp *syntax.Comp, ok bool) {
	if len(x.Args) == 0 {
		return nil, nil, false
	}
	switch a := x.Args[0].(type) {
	case *syntax.List:
		return a.Elts, nil, true
	case *syntax.Comp:
		if a.Kind == syntax.CompList {
			return []syntax.Expr{a.Elt}, a, true
		}
	}
	return nil, nil, false
}

// word returns x if it is a call of the word of the vocabulary.
func word(x syntax.Expr, name string) *syntax.Call {
	if c, ok := x.(*syntax.Call); ok {
		if n, ok := c.Fn.(*syntax.Name); ok && n.ID == name {
			return c
		}
	}
	return nil
}

// bodies are the statements inside a statement.
func bodies(s syntax.Stmt) [][]syntax.Stmt {
	switch s := s.(type) {
	case *syntax.If:
		return [][]syntax.Stmt{s.Body, s.Else}
	case *syntax.While:
		return [][]syntax.Stmt{s.Body, s.Else}
	case *syntax.For:
		return [][]syntax.Stmt{s.Body, s.Else}
	case *syntax.With:
		return [][]syntax.Stmt{s.Body}
	case *syntax.FunctionDef:
		return [][]syntax.Stmt{s.Body}
	case *syntax.ClassDef:
		return [][]syntax.Stmt{s.Body}
	case *syntax.Try:
		out := [][]syntax.Stmt{s.Body}
		for _, h := range s.Handlers {
			out = append(out, h.Body)
		}
		return append(out, s.Else, s.Finally)
	case *syntax.Match:
		var out [][]syntax.Stmt
		for _, k := range s.Cases {
			out = append(out, k.Body)
		}
		return out
	}
	return nil
}
