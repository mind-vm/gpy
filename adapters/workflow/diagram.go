package workflow

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mind-vm/gpy/internal/syntax"
	"github.com/mind-vm/gpy/internal/text"
	"github.com/mind-vm/thinking-core/workflow/diagram"
)

// Diagram implements engine.Language.
func (p *Python) Diagram(code string, o diagram.Options) (g *diagram.Graph, err error) {
	// A server draws what people write: a mistake here must not end it.
	defer func() {
		if r := recover(); r != nil {
			g, err = nil, fmt.Errorf("%w: %v", diagram.ErrInternal, r)
		}
	}()
	agents := map[string]bool{}
	for n := range o.Agents {
		agents[n] = true
	}
	if _, err := p.check(code, agents); err != nil {
		return nil, err
	}
	m, ends, err := syntax.ParseEnds(fileName, code)
	if err != nil {
		return nil, err
	}
	own := assigned(m)
	r := &reader{ends: ends, effects: o.Effects, own: own, funcs: p.functions(m, own), params: p.params(), say: text.Printer{Words: &text.German, Values: constants(m)}, thunks: map[*syntax.Lambda]bool{}}
	main := mainOf(m)
	s := diagram.Script{Body: r.stmts(main.Body), End: r.end(main)}
	syntax.Walk(m.Body, func(x syntax.Stmt) {
		switch x := x.(type) {
		case *syntax.FunctionDef:
			if x != main {
				s.Opaque = append(s.Opaque, r.span(x))
			}
		case *syntax.ClassDef:
			s.Opaque = append(s.Opaque, r.span(x))
		}
		for _, e := range syntax.StmtExprs(x) {
			syntax.WalkExpr(e, func(e syntax.Expr) bool {
				if l, ok := e.(*syntax.Lambda); ok && !r.thunks[l] {
					s.Opaque = append(s.Opaque, diagram.Span{From: pos(l.Pos), To: pos(ends.Expr[l])})
				}
				return true
			})
		}
	})
	return diagram.Draw(s, o)
}

func mainOf(m *syntax.Module) *syntax.FunctionDef {
	var main *syntax.FunctionDef
	for _, s := range m.Body {
		if f, ok := s.(*syntax.FunctionDef); ok && f.Name == entry {
			main = f
		}
	}
	return main
}

// functions maps how a script writes the functions of the host to the names
// the engine knows. A name the script gives to something else is not one.
func (p *Python) functions(m *syntax.Module, own map[string]bool) map[string]string {
	global, member := map[string]string{}, map[string]map[string]string{}
	for _, f := range p.cfg.Funcs {
		def := defName.FindStringSubmatch(f.Signature)
		if def == nil {
			continue
		}
		i := strings.LastIndexByte(f.Name, '.')
		if i < 0 {
			global[def[1]] = f.Name
			continue
		}
		mod := strings.ReplaceAll(f.Name[:i], ".", "_") // as thinkingcore names it
		if member[mod] == nil {
			member[mod] = map[string]string{}
		}
		member[mod][def[1]] = f.Name
	}
	out := map[string]string{}
	imported := map[string]bool{}
	add := func(as, name string) {
		out[as] = name
		first, _, _ := strings.Cut(as, ".")
		imported[first] = true
	}
	syntax.Walk(m.Body, func(s syntax.Stmt) {
		switch s := s.(type) {
		case *syntax.Import:
			for _, n := range s.Names {
				as := n.As
				if as == "" {
					as = n.Name
				}
				for fn, name := range member[n.Name] {
					add(as+"."+fn, name)
				}
			}
		case *syntax.ImportFrom:
			for _, n := range s.Names {
				if name, ok := member[s.Module][n.Name]; ok {
					as := n.As
					if as == "" {
						as = n.Name
					}
					add(as, name)
				}
			}
		}
	})
	for as := range out {
		if first, _, _ := strings.Cut(as, "."); own[first] {
			delete(out, as)
		}
	}
	for as, name := range global {
		if !own[as] && !imported[as] {
			out[as] = name
		}
	}
	return out
}

// assigned are the names a script gives to something of its own.
func assigned(m *syntax.Module) map[string]bool {
	own := map[string]bool{}
	target := func(x syntax.Expr) {
		if x == nil {
			return
		}
		syntax.WalkExpr(x, func(x syntax.Expr) bool {
			switch x := x.(type) {
			case *syntax.Name:
				own[x.ID] = true
			case *syntax.Attribute, *syntax.Subscript: // changes a value, not the name
				return false
			}
			return true
		})
	}
	syntax.Walk(m.Body, func(s syntax.Stmt) {
		switch s := s.(type) {
		case *syntax.FunctionDef:
			own[s.Name] = true
		case *syntax.ClassDef:
			own[s.Name] = true
		case *syntax.Assign:
			for _, t := range s.Targets {
				target(t)
			}
		case *syntax.AnnAssign:
			target(s.Target)
		case *syntax.For:
			target(s.Target)
		case *syntax.With:
			for _, i := range s.Items {
				target(i.Target)
			}
		}
	})
	return own
}

// quiet are the functions of Python that only look at a value or change its
// type. A step that does no more needs no box.
var quiet = map[string]bool{
	"bool": true, "dict": true, "enumerate": true, "float": true, "int": true, "isinstance": true, "len": true, "list": true,
	"range": true, "repr": true, "set": true, "str": true, "tuple": true, "type": true, "zip": true,
}

// reader turns the syntax tree of Python into the neutral one of the diagram.
type reader struct {
	ends    *syntax.Ends
	effects map[string]bool
	own     map[string]bool
	funcs   map[string]string
	params  map[string][]string // by the name the engine knows
	say     text.Printer        // for people
	thunks  map[*syntax.Lambda]bool
}

// constants are the names at the top of a script that never change, with their
// value as written: LIMIT = 10_000.
func constants(m *syntax.Module) map[string]string {
	times := map[string]int{}
	count := func(x syntax.Expr) {
		if x != nil {
			syntax.WalkExpr(x, func(x syntax.Expr) bool {
				if n, ok := x.(*syntax.Name); ok {
					times[n.ID]++
				}
				return true
			})
		}
	}
	args := func(a *syntax.Args) {
		for _, p := range slices.Concat(a.Params, a.KwOnly) {
			times[p.Name]++
		}
	}
	syntax.Walk(m.Body, func(s syntax.Stmt) {
		switch s := s.(type) {
		case *syntax.Assign:
			for _, t := range s.Targets {
				count(t)
			}
		case *syntax.AnnAssign:
			count(s.Target)
		case *syntax.AugAssign:
			count(s.Target)
		case *syntax.For:
			count(s.Target)
		case *syntax.With:
			for _, i := range s.Items {
				count(i.Target)
			}
		case *syntax.FunctionDef:
			times[s.Name]++
			args(s.Args)
		case *syntax.ClassDef:
			times[s.Name]++
		case *syntax.Try:
			for _, h := range s.Handlers {
				times[h.Name]++
			}
		case *syntax.Match: // its patterns bind names
			for _, k := range s.Cases {
				bound(k.Pat, func(n string) { times[n]++ })
			}
		}
		for _, x := range syntax.StmtExprs(s) {
			syntax.WalkExpr(x, func(x syntax.Expr) bool {
				switch x := x.(type) {
				case *syntax.NamedExpr:
					times[x.Target.ID]++
				case *syntax.Lambda:
					args(x.Args)
				case *syntax.Comp:
					for _, g := range x.Gens {
						count(g.Target)
					}
				}
				return true
			})
		}
	})
	out := map[string]string{}
	for _, s := range m.Body {
		var name, val syntax.Expr
		switch s := s.(type) {
		case *syntax.Assign:
			if len(s.Targets) == 1 {
				name, val = s.Targets[0], s.Val
			}
		case *syntax.AnnAssign:
			name, val = s.Target, s.Val
		}
		if n := text.NameOf(name); n != "" && times[n] == 1 && plainValue(val) {
			out[n] = text.Printer{Words: &text.German}.Expr(val, text.Any)
		}
	}
	return out
}

// plainValue tells whether a reader can take x for a value: a number, a text,
// arithmetic with them, or Decimal("1.5").
func plainValue(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.Const:
		return true
	case *syntax.UnaryOp:
		return plainValue(x.X)
	case *syntax.BinOp:
		return plainValue(x.L) && plainValue(x.R)
	case *syntax.Call:
		f := source(x.Fn)
		if f != "Decimal" && f != "decimal.Decimal" && f != "timedelta" && f != "datetime.timedelta" {
			return false
		}
		for _, a := range x.Args {
			if !plainValue(a) {
				return false
			}
		}
		for _, k := range x.Kw {
			if !plainValue(k.Val) {
				return false
			}
		}
		return true
	}
	return false
}

// params are the names of the parameters of the functions of the host.
func (p *Python) params() map[string][]string {
	out := map[string][]string{}
	for _, f := range p.cfg.Funcs {
		m, err := syntax.Parse("signature", strings.TrimSuffix(strings.TrimSpace(f.Signature), ":")+": pass\n")
		if err != nil || len(m.Body) != 1 {
			continue // New has refused it
		}
		if d, ok := m.Body[0].(*syntax.FunctionDef); ok {
			for _, a := range slices.Concat(d.Args.Params, d.Args.KwOnly) {
				out[f.Name] = append(out[f.Name], a.Name)
			}
		}
	}
	return out
}

// args are the arguments of a call in words: "an: input.von".
func (r *reader) args(x *syntax.Call, params []string) []string {
	var out []string
	for i, a := range x.Args {
		s := r.say.Expr(a, text.Any)
		if _, star := a.(*syntax.Starred); !star && i < len(params) {
			s = params[i] + ": " + s
		}
		out = append(out, s)
	}
	for _, k := range x.Kw {
		if k.Name == "" {
			out = append(out, "**"+r.say.Expr(k.Val, text.Any))
		} else {
			out = append(out, k.Name+": "+r.say.Expr(k.Val, text.Any))
		}
	}
	return out
}

func pos(p syntax.Pos) diagram.Pos { return diagram.Pos{Line: int(p.Line), Col: int(p.Col)} }

func (r *reader) end(s syntax.Stmt) diagram.Pos {
	if e, ok := r.ends.Stmt[s]; ok {
		return pos(e)
	}
	// An elif is a statement only in the tree. It ends with what is in it.
	b := bodies(s)
	for i := len(b) - 1; i >= 0; i-- {
		if n := len(b[i]); n > 0 {
			return r.end(b[i][n-1])
		}
	}
	return pos(s.Position())
}

func (r *reader) span(s syntax.Stmt) diagram.Span {
	return diagram.Span{From: pos(s.Position()), To: r.end(s)}
}

// head is a statement up to the colon before its body.
func (r *reader) head(from syntax.Pos, body []syntax.Stmt) diagram.Span {
	return diagram.Span{From: pos(from), To: pos(r.ends.Head[body[0]])}
}

func source(x syntax.Expr) string {
	if x == nil {
		return ""
	}
	return text.Printer{}.Expr(x, text.Any)
}

func (r *reader) stmts(list []syntax.Stmt) []diagram.Stmt {
	var out []diagram.Stmt
	for _, s := range list {
		out = append(out, r.stmt(s))
	}
	return out
}

func (r *reader) stmt(s syntax.Stmt) diagram.Stmt {
	d := diagram.Stmt{Span: r.span(s)}
	switch s := s.(type) {
	case *syntax.If:
		d.Kind, d.Head, d.Test = diagram.StmtIf, r.head(s.Pos, s.Body), r.test(s.Cond)
		d.Test.Span = d.Head
		d.Body, d.Else = r.stmts(s.Body), r.stmts(s.Else)
	case *syntax.Match:
		d.Kind, d.Test = diagram.StmtSwitch, r.test(s.Subject)
		d.Head = diagram.Span{From: pos(s.Pos), To: pos(s.Cases[0].Pos)}
		d.Test.Span = d.Head
		for _, k := range s.Cases {
			c := diagram.Case{Label: text.Printer{}.Pattern(k.Pat), Span: r.head(k.Pos, k.Body), Body: r.stmts(k.Body)}
			if k.Guard != nil {
				c.Label += " if " + source(k.Guard)
				c.Calls = r.calls(k.Guard)
			} else if _, ok := k.Pat.(*syntax.PatCapture); ok {
				c.Default = true
			}
			d.Cases = append(d.Cases, c)
		}
	case *syntax.While:
		d.Kind, d.Loop, d.Head, d.Test = diagram.StmtLoop, "while", r.head(s.Pos, s.Body), r.test(s.Cond)
		d.Test.Span = d.Head
		if k, ok := s.Cond.(*syntax.Const); ok && (k.Val == true || k.Val == int64(1)) {
			d.Test.Label, d.Test.Always = "unbegrenzt", true
		}
		d.Body, d.Else = r.stmts(s.Body), r.stmts(s.Else)
	case *syntax.For:
		d.Kind, d.Loop, d.Head = diagram.StmtLoop, "for-of", r.head(s.Pos, s.Body)
		d.Test = diagram.Test{Span: d.Head, Label: text.Printer{}.Target(s.Target) + " in " + source(s.Iter), Calls: r.calls(s.Iter), Once: true}
		d.Body, d.Else = r.stmts(s.Body), r.stmts(s.Else)
	case *syntax.Try:
		d.Kind, d.Head = diagram.StmtTry, r.head(s.Pos, s.Body)
		d.Body, d.Else, d.Finally = r.stmts(s.Body), r.stmts(s.Else), r.stmts(s.Finally)
		for _, h := range s.Handlers {
			d.Handlers = append(d.Handlers, diagram.Handler{Label: source(h.Type), Body: r.stmts(h.Body)})
		}
	case *syntax.With:
		d.Kind = diagram.StmtBlock
		open := diagram.Stmt{Span: r.head(s.Pos, s.Body)}
		for _, i := range s.Items {
			open.Calls = append(open.Calls, r.calls(i.X)...)
		}
		d.Body = append([]diagram.Stmt{open}, r.stmts(s.Body)...)
	case *syntax.Return:
		d.Kind, d.Text = diagram.StmtReturn, source(s.X)
		r.values(&d, s.X, s.X)
	case *syntax.Raise:
		d.Kind, d.Text = diagram.StmtThrow, source(s.X)
		r.values(&d, nil, s.X, s.Cause)
	case *syntax.Break:
		d.Kind = diagram.StmtBreak
	case *syntax.Continue:
		d.Kind = diagram.StmtContinue
	case *syntax.ExprStmt:
		r.values(&d, s.X, s.X)
	case *syntax.Assign:
		r.values(&d, s.Val, append([]syntax.Expr{s.Val}, s.Targets...)...)
		if _, ok := s.Val.(*syntax.Call); ok && len(s.Targets) == 1 {
			d.Sets = text.NameOf(s.Targets[0])
		}
	case *syntax.AnnAssign:
		r.values(&d, s.Val, s.Val, s.Target)
		if _, ok := s.Val.(*syntax.Call); ok {
			d.Sets = text.NameOf(s.Target)
		}
	case *syntax.AugAssign:
		r.values(&d, s.Val, s.Val, s.Target)
	default:
		r.values(&d, nil, syntax.StmtExprs(s)...)
	}
	return d
}

// values fills in the calls of a statement. top is the expression the
// statement is about: the call in f(), f()["x"] and f().x.
func (r *reader) values(d *diagram.Stmt, top syntax.Expr, all ...syntax.Expr) {
	for _, x := range all {
		d.Calls = append(d.Calls, r.calls(x)...)
	}
	for top != nil {
		switch x := top.(type) {
		case *syntax.Call:
			c := r.call(x)
			d.Top = &c
			return
		case *syntax.Attribute:
			top = x.X
		case *syntax.Subscript:
			top = x.X
		default:
			return
		}
	}
}

func (r *reader) test(x syntax.Expr) diagram.Test {
	t := diagram.Test{Calls: r.calls(x)}
	w := word(x, "when")
	if w == nil {
		t.Label = source(x)
		return t
	}
	t.Label = constText(arg(w, 0, ""))
	at := pos(w.Pos)
	t.When = &at
	cond := arg(w, 1, "condition")
	if _, ok := cond.(*syntax.BoolOp); ok {
		t.Condition = r.say.Expr(cond, text.Any) // Condition would put it in parentheses
	} else {
		t.Condition = r.say.Condition(cond)
	}
	if n, ok := cond.(*syntax.UnaryOp); ok && n.Op == syntax.Not {
		cond, t.Not = n.X, true
	}
	t.Var = text.NameOf(cond)
	// The answer of review() is a dict, and its yes the entry "approved".
	if s, ok := cond.(*syntax.Subscript); ok && constText(s.Idx) == "approved" && text.NameOf(s.X) != "" {
		t.Var = text.NameOf(s.X) + ".approved"
	}
	// The approval may be asked for in the condition itself.
	ask := word(cond, "approve")
	if s, ok := cond.(*syntax.Subscript); ok && constText(s.Idx) == "approved" {
		ask = word(s.X, "review")
	}
	if ask != nil {
		c := r.call(ask)
		t.Asks = &c
	}
	return t
}

// calls are the calls an expression makes itself, in the order of the script,
// not those of the functions it defines.
func (r *reader) calls(x syntax.Expr) []diagram.Call {
	var out []diagram.Call
	if x == nil {
		return nil
	}
	syntax.WalkExpr(x, func(x syntax.Expr) bool {
		switch x := x.(type) {
		case *syntax.Lambda:
			return false
		case *syntax.Call:
			out = append(out, r.call(x))
		}
		return true
	})
	return out
}

var kinds = map[string]string{
	"agent": diagram.CallAgent, "approve": diagram.CallApprove, "review": diagram.CallReview, "all_of": diagram.CallAll, "race": diagram.CallRace,
	"signal": diagram.CallSignal, "stage": diagram.CallStage, "continue_as_new": diagram.CallContinue,
}

func (r *reader) call(x *syntax.Call) diagram.Call {
	c := diagram.Call{Written: source(x.Fn), At: pos(x.Pos), Span: diagram.Span{From: pos(x.Pos), To: pos(r.ends.Expr[x])}}
	if _, ok := words[c.Written]; ok {
		c.Kind = kinds[c.Written]
		c.Silent = c.Kind == "" // when, correlate, version
	} else if name, ok := r.funcs[c.Written]; ok {
		c.Kind, c.Name = diagram.CallPack, name
		if r.effects[name] {
			c.Kind = diagram.CallEffect
		}
		c.Args = r.args(x, r.params[name])
	} else {
		c.Silent = quiet[c.Written] && !r.own[c.Written]
	}
	switch c.Kind {
	case diagram.CallAgent:
		c.Name, c.Deadline = constText(arg(x, 0, "")), deadline(arg(x, 3, "timeout"))
	case diagram.CallStage:
		c.Name = constText(arg(x, 0, ""))
	case diagram.CallApprove:
		c.Name, c.Deadline = constText(arg(x, 0, "")), deadline(arg(x, 2, "ttl"))
		c.Remind, c.Then, c.Postpone = deadline(arg(x, 3, "remind")), handOvers(arg(x, 4, "then")), deadline(arg(x, 5, "postpone"))
	case diagram.CallReview:
		c.Name, c.Deadline = constText(arg(x, 0, "")), deadline(arg(x, 4, "ttl"))
		c.Remind, c.Then, c.Postpone = deadline(arg(x, 5, "remind")), handOvers(arg(x, 6, "then")), deadline(arg(x, 7, "postpone"))
	case diagram.CallSignal:
		c.Name, c.Deadline = constText(arg(x, 0, "")), deadline(arg(x, 1, "timeout"))
	case diagram.CallContinue:
		c.Next = source(arg(x, 0, "input"))
	case diagram.CallAll, diagram.CallRace:
		c.Deadline = deadline(arg(x, 1, "timeout"))
		list, comp, _ := thunks(x)
		for _, e := range list {
			l := e.(*syntax.Lambda)
			r.thunks[l] = true
			b := diagram.Branch{Span: diagram.Span{From: pos(l.Pos), To: pos(r.ends.Expr[l])}, Call: r.call(l.Body.(*syntax.Call))}
			if comp != nil {
				b.Each = each(comp)
			}
			c.Branches = append(c.Branches, b)
		}
	}
	return c
}

// handOvers are the roles an unanswered question goes on to, in order. One that
// is not written out is shown as its source.
func handOvers(then syntax.Expr) []string {
	if k, ok := then.(*syntax.Const); then == nil || ok && k.Val == nil {
		return nil
	}
	list := []syntax.Expr{then}
	if l, ok := then.(*syntax.List); ok {
		list = l.Elts
	}
	var out []string
	for _, x := range list {
		name := source(x)
		if d, ok := x.(*syntax.Dict); ok {
			for i, k := range d.Keys {
				if constText(k) == "role" {
					name = deadline(d.Vals[i]) // a text without its quotes, or the source
				}
			}
		}
		out = append(out, name)
	}
	return out
}

// each writes what a comprehension goes through, without its value.
func each(x *syntax.Comp) string {
	var out []string
	for _, g := range x.Gens {
		s := text.Printer{}.Target(g.Target) + " in " + source(g.Iter)
		for _, f := range g.Ifs {
			s += " if " + source(f)
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

// arg is an argument by its place or its name, nil if it is missing.
func arg(x *syntax.Call, i int, name string) syntax.Expr {
	if i < len(x.Args) {
		return x.Args[i]
	}
	if k := slices.IndexFunc(x.Kw, func(k syntax.Keyword) bool { return name != "" && k.Name == name }); k >= 0 {
		return x.Kw[k].Val
	}
	return nil
}

func constText(x syntax.Expr) string {
	if k, ok := x.(*syntax.Const); ok {
		s, _ := k.Val.(string)
		return s
	}
	return ""
}

// deadline leaves out the quotes of "2d". None is no deadline.
func deadline(x syntax.Expr) string {
	if s := constText(x); s != "" {
		return s
	}
	if k, ok := x.(*syntax.Const); ok && k.Val == nil {
		return ""
	}
	return source(x)
}
