package syntax

// WalkExpr calls f for an expression and those in it, until f returns false.
// Defaults of lambda parameters are left out.
func WalkExpr(x Expr, f func(Expr) bool) {
	if x == nil || !f(x) {
		return
	}
	all := func(xs ...Expr) {
		for _, e := range xs {
			if e != nil {
				WalkExpr(e, f)
			}
		}
	}
	switch x := x.(type) {
	case *JoinedStr:
		all(x.Parts...)
	case *FormattedValue:
		all(x.X, x.Spec)
	case *BinOp:
		all(x.L, x.R)
	case *UnaryOp:
		all(x.X)
	case *BoolOp:
		all(x.Vals...)
	case *Compare:
		all(x.L)
		all(x.Rest...)
	case *Call:
		all(x.Fn)
		all(x.Args...)
		for _, k := range x.Kw {
			all(k.Val)
		}
	case *Attribute:
		all(x.X)
	case *Subscript:
		all(x.X, x.Idx)
	case *Slice:
		all(x.Lo, x.Hi, x.Step)
	case *List:
		all(x.Elts...)
	case *Tuple:
		all(x.Elts...)
	case *Set:
		all(x.Elts...)
	case *Dict:
		all(x.Keys...)
		all(x.Vals...)
	case *Comp:
		all(x.Elt, x.Val)
		for _, g := range x.Gens {
			all(g.Iter)
			all(g.Ifs...)
		}
	case *IfExp:
		all(x.Cond, x.Then, x.Else)
	case *NamedExpr:
		all(x.Val)
	case *Starred:
		all(x.X)
	case *Yield:
		all(x.X)
	case *Lambda:
		all(x.Body)
	}
}

// StmtExprs lists the expressions of a statement itself, without those of the
// statements in it.
func StmtExprs(s Stmt) []Expr {
	var out []Expr
	add := func(xs ...Expr) {
		for _, x := range xs {
			if x != nil {
				out = append(out, x)
			}
		}
	}
	args := func(a *Args) {
		for _, p := range a.Params {
			add(p.Default)
		}
		for _, p := range a.KwOnly {
			add(p.Default)
		}
	}
	switch s := s.(type) {
	case *ExprStmt:
		add(s.X)
	case *Assign:
		add(s.Val)
		add(s.Targets...)
	case *AugAssign:
		add(s.Target, s.Val)
	case *AnnAssign:
		add(s.Target, s.Val)
	case *Return:
		add(s.X)
	case *Raise:
		add(s.X, s.Cause)
	case *Del:
		add(s.Targets...)
	case *If:
		add(s.Cond)
	case *While:
		add(s.Cond)
	case *For:
		add(s.Iter, s.Target)
	case *Try:
		for _, h := range s.Handlers {
			add(h.Type)
		}
	case *With:
		for _, i := range s.Items {
			add(i.X, i.Target)
		}
	case *FunctionDef:
		add(s.Decorators...)
		args(s.Args)
	case *ClassDef:
		add(s.Decorators...)
		add(s.Bases...)
		for _, k := range s.Kw {
			add(k.Val)
		}
	case *Assert:
		add(s.Cond, s.Msg)
	case *Match:
		add(s.Subject)
		for _, c := range s.Cases {
			add(c.Guard)
		}
	}
	return out
}

// Places numbers the places of a module whose executions can be counted: every
// statement (key: the Stmt) and every loop of a comprehension (key: the *Comp).
// Loop i of a comprehension has two numbers: at 2*i for the items, and after it
// for the items that passed its conditions. The numbers depend only on the
// source, so the compiler and those who read the counts agree on them.
func Places(m *Module) (at map[any]int, n int) {
	at = map[any]int{}
	Walk(m.Body, func(s Stmt) {
		at[s] = n
		n++
		for _, x := range StmtExprs(s) {
			WalkExpr(x, func(x Expr) bool {
				if c, ok := x.(*Comp); ok {
					at[c] = n
					n += 2 * len(c.Gens)
				}
				return true
			})
		}
	})
	return at, n
}
