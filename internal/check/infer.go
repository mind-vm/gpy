package check

import (
	"fmt"
	"math/big"
	"strings"

	"github.com/mind-vm/gpy/internal/syntax"
	"github.com/mind-vm/gpy/internal/vm"
)

// ---- annotations ----

func (c *checker) annotation(s *scope, x syntax.Expr) *typ {
	switch x := x.(type) {
	case nil:
		return tAny
	case *syntax.Const:
		switch v := x.Val.(type) {
		case nil:
			return tNone
		case string: // forward reference
			m, err := syntax.Parse(c.file, v)
			if err == nil && len(m.Body) == 1 {
				if e, ok := m.Body[0].(*syntax.ExprStmt); ok {
					if _, again := e.X.(*syntax.Const); !again {
						c.quiet++
						defer func() { c.quiet-- }()
						return c.annotation(s, e.X)
					}
				}
			}
		}
		return tAny
	case *syntax.Name:
		b, _ := s.lookup(x.ID)
		if b != nil {
			b.used = true
			if b.t != nil && b.t.k == kClass {
				return inst(b.t.cls)
			}
			return tAny
		}
		switch x.ID {
		case "int", "float", "str", "bool", "bytes", "object":
			return basic(x.ID)
		case "list":
			return list(tAny)
		case "dict":
			return dict(tAny, tAny)
		case "set":
			return set(tAny)
		case "tuple":
			return &typ{k: kTuple, elts: []*typ{tAny}, vary: true}
		}
		c.load(s, x)
		return tAny
	case *syntax.BinOp:
		if x.Op == syntax.BitOr {
			return declared(join(c.annotation(s, x.L), c.annotation(s, x.R)))
		}
	case *syntax.Attribute:
		c.expr(s, x.X)
	case *syntax.Subscript:
		name := ""
		switch h := x.X.(type) {
		case *syntax.Name:
			name = h.ID
			c.load(s, h)
		case *syntax.Attribute:
			name = h.Name
			c.expr(s, h.X)
		}
		args := []syntax.Expr{x.Idx}
		if t, ok := x.Idx.(*syntax.Tuple); ok {
			args = t.Elts
		}
		if name == "Literal" {
			var ts []*typ
			for _, a := range args {
				ts = append(ts, c.quietly(func() *typ { return c.expr(s, a) }))
			}
			return join(ts...)
		}
		ts := make([]*typ, len(args))
		for i, a := range args {
			ts[i] = tAny
			if k, ok := a.(*syntax.Const); ok {
				if _, e := k.Val.(syntax.Ellipsis); e {
					continue
				}
			}
			if _, ok := a.(*syntax.List); !ok {
				ts[i] = c.annotation(s, a)
			}
		}
		switch name {
		case "list", "List":
			return &typ{k: kList, elts: ts[:1]}
		case "set", "Set":
			return &typ{k: kSet, elts: ts[:1]}
		case "dict", "Dict":
			if len(ts) == 2 {
				return &typ{k: kDict, elts: ts}
			}
		case "tuple", "Tuple":
			if len(args) == 2 {
				if k, ok := args[1].(*syntax.Const); ok {
					if _, e := k.Val.(syntax.Ellipsis); e {
						return &typ{k: kTuple, elts: ts[:1], vary: true}
					}
				}
			}
			return tuple(ts...)
		case "Optional":
			return declared(join(ts[0], tNone))
		case "Union":
			return declared(join(ts...))
		case "Annotated", "Final", "Required", "NotRequired":
			return ts[0]
		}
	}
	return tAny
}

func (c *checker) quietly(f func() *typ) *typ {
	c.quiet++
	defer func() { c.quiet-- }()
	return f()
}

func (c *checker) hostFunc(f *syntax.FunctionDef) *typ {
	fn := c.signature(c.globals, f, nil)
	fn.host = true
	return &typ{k: kFunc, fn: fn}
}

func (c *checker) signature(s *scope, f *syntax.FunctionDef, cls *class) *function {
	fn := &function{name: f.Name, npos: len(f.Args.Params), posOnl: f.Args.PosOnly, vararg: f.Args.Vararg != nil, kwarg: f.Args.Kwarg != nil}
	if f.Returns != nil {
		fn.ret = c.annotation(s, f.Returns)
	}
	for i, a := range append(append([]syntax.Arg{}, f.Args.Params...), f.Args.KwOnly...) {
		t := tAny
		if a.Ann != nil {
			t = c.annotation(s, a.Ann)
			if k, ok := a.Default.(*syntax.Const); ok && k.Val == nil {
				t = join(t, tNone) // implicit Optional
			}
		} else if i == 0 && cls != nil {
			t = inst(cls)
		}
		fn.params = append(fn.params, param{a.Name, t, a.Default != nil})
	}
	return fn
}

// ---- statements ----

type env map[*binding]*typ

// snapshot and restore the flow-sensitive types of all visible names.
func (c *checker) snapshot(s *scope) env {
	e := env{}
	for p := s; p != nil; p = p.parent {
		for _, b := range p.names {
			e[b] = b.t
		}
		c.spend(len(p.names))
		if p.kind == "func" {
			break
		}
	}
	return e
}
func (e env) restore() {
	for b, t := range e {
		b.t = t
	}
}

// merge joins the current types with those of e.
func (e env) merge() {
	for b, t := range e {
		switch {
		case b.t == nil:
			b.t = t
		case t != nil && b.decl == nil && (b.t.k == kNone) != (t.k == kNone):
			// "x = None" before a loop or branch is usually paired with a
			// condition the checker cannot see.
			b.t = tAny
		case t != nil:
			b.t = join(b.t, t)
		}
	}
}

// block checks statements and reports whether the end is unreachable.
func (c *checker) block(s *scope, body []syntax.Stmt) bool {
	for i, st := range body {
		if c.stmt(s, st) {
			if i+1 < len(body) {
				c.warn(body[i+1].Position(), "unreachable", "code is unreachable")
				c.quiet++
				c.block(s, body[i+1:])
				c.quiet--
			}
			return true
		}
	}
	return false
}

func (c *checker) stmt(s *scope, st syntax.Stmt) bool {
	c.spend(1)
	switch st := st.(type) {
	case *syntax.ExprStmt:
		c.expr(s, st.X)
		switch x := st.X.(type) {
		case *syntax.Compare:
			if len(x.Ops) == 1 && x.Ops[0] == syntax.Eq {
				c.warn(x.Pos, "useless-comparison", "result of comparison is unused, did you mean '='?")
			}
		case *syntax.Call:
			if n, ok := x.Fn.(*syntax.Name); ok && (n.ID == "exit" || n.ID == "quit") {
				return true
			}
			if a, ok := x.Fn.(*syntax.Attribute); ok && a.Name == "exit" {
				if m, ok := a.X.(*syntax.Name); ok && m.ID == "sys" {
					return true
				}
			}
		}
	case *syntax.Assign:
		t := c.expr(s, st.Val)
		for _, tg := range st.Targets {
			c.assign(s, tg, t)
		}
	case *syntax.AugAssign:
		l := c.expr(s, st.Target)
		r := c.expr(s, st.Val)
		t := c.binop(st.Pos, st.Op, l, r, true)
		if n, ok := st.Target.(*syntax.Name); ok {
			if b, _ := s.lookup(n.ID); b != nil && b.assign == 1 && b.kind == "var" {
				b.used = false
			}
		}
		c.assign(s, st.Target, t)
	case *syntax.AnnAssign:
		t := c.annotation(s, st.Ann)
		if n, ok := st.Target.(*syntax.Name); ok {
			if b := s.names[n.ID]; b != nil {
				b.decl = t
				if s.cls != nil {
					s.cls.attrs[n.ID] = t
				}
			}
		}
		if st.Val != nil {
			v := c.expr(s, st.Val)
			if n, ok := st.Target.(*syntax.Name); ok && !assignable(t, v) && !c.isField(st.Val) {
				c.warn(st.Val.Position(), "assignment-type", "cannot assign %s to '%s' of type %s", v, n.ID, t)
			}
			if n, ok := st.Target.(*syntax.Name); ok {
				if b := s.names[n.ID]; b != nil {
					b.t = t
				}
			} else {
				c.assign(s, st.Target, t)
			}
		}
	case *syntax.Return:
		t := tNone
		p := st.Pos
		if st.X != nil {
			t = c.expr(s, st.X)
			p = st.X.Position()
		}
		f := s
		for f != nil && f.fn == nil {
			f = f.parent
		}
		if f != nil && f.fn.ret != nil && !f.yields && !assignable(f.fn.ret, t) {
			c.warn(p, "return-type", "%s() should return %s, not %s", f.fn.name, f.fn.ret, t)
		}
		return true
	case *syntax.Raise:
		if st.X != nil {
			t := c.expr(s, st.X)
			for _, p := range parts(t) {
				switch p.k {
				case kBasic:
					if known[p.name] {
						c.clash(st.X.Position(), []*typ{t}, "raise-type", "exceptions must derive from BaseException, not %s", p)
					}
				case kList, kDict, kTuple, kSet:
					c.clash(st.X.Position(), []*typ{t}, "raise-type", "exceptions must derive from BaseException, not %s", p)
				}
			}
			if n, ok := st.X.(*syntax.Name); ok && n.ID == "NotImplemented" {
				c.err(n.Pos, "raise-type", "use 'raise NotImplementedError' instead of 'raise NotImplemented'")
			}
		}
		if st.Cause != nil {
			c.expr(s, st.Cause)
		}
		return true
	case *syntax.Break, *syntax.Continue:
		return true
	case *syntax.Del:
		for _, t := range st.Targets {
			c.expr(s, t)
		}
	case *syntax.Import:
		for _, n := range st.Names {
			c.importModule(n.Pos, n.Name)
			name := n.As
			if name == "" {
				name, _, _ = strings.Cut(n.Name, ".")
				if name != n.Name {
					continue
				}
			}
			c.set(s, name, &typ{k: kModule, name: n.Name})
		}
	case *syntax.ImportFrom:
		c.importFrom(s, st)
	case *syntax.If:
		c.expr(s, st.Cond)
		before := c.snapshot(s)
		c.narrow(s, st.Cond, true)
		typing := isTypeChecking(st.Cond)
		if typing {
			c.quiet++
		}
		d1 := c.block(s, st.Body)
		if typing {
			c.quiet--
		}
		after := c.snapshot(s)
		before.restore()
		c.narrow(s, st.Cond, false)
		d2 := c.block(s, st.Else)
		switch {
		case d1 && d2:
			return true
		case d2:
			after.restore()
		case !d1:
			after.merge()
		}
	case *syntax.While:
		c.expr(s, st.Cond)
		c.loop(s, func() {
			c.narrow(s, st.Cond, true)
			c.block(s, st.Body)
		})
		c.block(s, st.Else)
		if k, ok := st.Cond.(*syntax.Const); ok && (k.Val == true || k.Val == int64(1)) && !hasBreak(st.Body) {
			return true
		}
	case *syntax.For:
		t := c.elem(st.Iter.Position(), c.expr(s, st.Iter))
		c.loop(s, func() {
			c.assign(s, st.Target, t)
			c.block(s, st.Body)
		})
		c.block(s, st.Else)
	case *syntax.With:
		for _, it := range st.Items {
			c.expr(s, it.X)
			if it.Target != nil {
				c.assign(s, it.Target, tAny)
			}
		}
		c.block(s, st.Body) // an exit method may swallow exceptions
	case *syntax.Try:
		before := c.snapshot(s)
		if len(st.Handlers) > 0 {
			c.guarded++
		}
		d := c.block(s, st.Body)
		if len(st.Handlers) > 0 {
			c.guarded--
		}
		body := c.snapshot(s)
		if !d {
			d = c.block(s, st.Else)
		}
		end := c.snapshot(s)
		all := d
		for i, h := range st.Handlers {
			before.restore()
			body.merge()
			if h.Type == nil && i == len(st.Handlers)-1 {
				c.warn(h.Pos, "bare-except", "bare 'except:' also hides unexpected errors, use 'except Exception:'")
			}
			if h.Type != nil {
				c.expr(s, h.Type)
			}
			if h.Name != "" {
				c.set(s, h.Name, tAny)
			}
			if !c.block(s, h.Body) {
				if all {
					end = c.snapshot(s)
				} else {
					end.merge()
					end = c.snapshot(s)
				}
				all = false
			}
		}
		end.restore()
		if c.block(s, st.Finally) {
			return true
		}
		return all
	case *syntax.FunctionDef:
		if s.cls != nil { // conditional method
			c.function(s, st, s.cls)
			s.cls.attrs[st.Name] = tAny
			break
		}
		c.function(s, st, nil)
	case *syntax.ClassDef:
		c.class(s, st)
	case *syntax.Assert:
		c.expr(s, st.Cond)
		if t, ok := st.Cond.(*syntax.Tuple); ok && len(t.Elts) > 0 {
			c.warn(t.Pos, "assert-tuple", "assertion on a tuple is always true")
		}
		if st.Msg != nil {
			c.expr(s, st.Msg)
		}
		c.narrow(s, st.Cond, true)
		if k, ok := st.Cond.(*syntax.Const); ok && k.Val == false {
			return true
		}
	case *syntax.Match:
		c.expr(s, st.Subject)
		before := c.snapshot(s)
		var end env
		dead := true
		total := false
		for _, k := range st.Cases {
			before.restore()
			c.pattern(s, k.Pat)
			if k.Guard != nil {
				c.expr(s, k.Guard)
			}
			if _, ok := k.Pat.(*syntax.PatCapture); ok && k.Guard == nil {
				total = true
			}
			if !c.block(s, k.Body) {
				if end != nil {
					end.merge()
				}
				end = c.snapshot(s)
				dead = false
			}
		}
		if !total {
			if end != nil {
				before.restore()
				end.merge()
			} else {
				before.restore()
			}
			return false
		}
		if end != nil {
			end.restore()
		}
		return dead
	case *syntax.TypeAlias:
		c.annotation(s, st.Val)
	}
	return false
}

func isTypeChecking(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.Name:
		return x.ID == "TYPE_CHECKING"
	case *syntax.Attribute:
		return x.Name == "TYPE_CHECKING"
	}
	return false
}

func hasBreak(b []syntax.Stmt) bool {
	for _, s := range b {
		switch s := s.(type) {
		case *syntax.Break:
			return true
		case *syntax.If:
			if hasBreak(s.Body) || hasBreak(s.Else) {
				return true
			}
		case *syntax.With:
			if hasBreak(s.Body) {
				return true
			}
		case *syntax.Try:
			if hasBreak(s.Body) || hasBreak(s.Else) || hasBreak(s.Finally) {
				return true
			}
			for _, h := range s.Handlers {
				if hasBreak(h.Body) {
					return true
				}
			}
		case *syntax.Match:
			for _, k := range s.Cases {
				if hasBreak(k.Body) {
					return true
				}
			}
		case *syntax.For:
			if hasBreak(s.Else) {
				return true
			}
		case *syntax.While:
			if hasBreak(s.Else) {
				return true
			}
		}
	}
	return false
}

// loop checks a loop body with the types reached after earlier iterations.
//
// A loop within a pass that only finds types is checked once: with all passes
// at every level, their number would be a power of the depth.
func (c *checker) loop(s *scope, body func()) {
	before := c.snapshot(s)
	if c.loops > 0 {
		body()
		before.merge()
		return
	}
	c.quiet++
	c.loops++
	for range 2 {
		body()
		before.merge()
	}
	c.loops--
	c.quiet--
	start := c.snapshot(s)
	body()
	start.merge()
}

func (c *checker) pattern(s *scope, p syntax.Pattern) {
	switch p := p.(type) {
	case *syntax.PatValue:
		c.expr(s, p.X)
	case *syntax.PatCapture:
		if p.Name != "" {
			c.set(s, p.Name, tAny)
		}
	case *syntax.PatStar:
		if p.Name != "" {
			c.set(s, p.Name, list(tAny))
		}
	case *syntax.PatAs:
		c.pattern(s, p.P)
		c.set(s, p.Name, tAny)
	case *syntax.PatOr:
		for _, x := range p.Alts {
			c.pattern(s, x)
		}
	case *syntax.PatSeq:
		for _, x := range p.Elts {
			c.pattern(s, x)
		}
	case *syntax.PatMap:
		for i, x := range p.Vals {
			c.expr(s, p.Keys[i])
			c.pattern(s, x)
		}
		if p.Rest != "" {
			c.set(s, p.Rest, dict(tAny, tAny))
		}
	case *syntax.PatClass:
		c.expr(s, p.Cls)
		for _, x := range append(append([]syntax.Pattern{}, p.Args...), p.KwPat...) {
			c.pattern(s, x)
		}
	}
}

func (c *checker) isField(x syntax.Expr) bool {
	k, ok := x.(*syntax.Call)
	if !ok {
		return false
	}
	switch f := k.Fn.(type) {
	case *syntax.Name:
		return f.ID == "field"
	case *syntax.Attribute:
		return f.Name == "field"
	}
	return false
}

func (c *checker) set(s *scope, n string, t *typ) {
	b := s.names[n]
	if b == nil || s.global[n] {
		// global or nonlocal: other code may change it at any time
		if b, _ := s.lookup(n); b != nil {
			b.t = tAny
		}
		return
	}
	if b.decl != nil && (t.k == kAny || b.decl.k != kUnion && assignable(b.decl, t)) {
		t = b.decl
	}
	b.t = t
	if s.cls != nil {
		s.cls.attrs[n] = t
	}
}

func (c *checker) assign(s *scope, x syntax.Expr, t *typ) {
	switch x := x.(type) {
	case *syntax.Name:
		if b := s.names[x.ID]; b != nil && b.decl != nil && !assignable(b.decl, t) {
			c.warn(x.Pos, "assignment-type", "cannot assign %s to '%s' of type %s", t, x.ID, b.decl)
		}
		c.set(s, x.ID, t)
	case *syntax.Tuple, *syntax.List:
		var elts []syntax.Expr
		if l, ok := x.(*syntax.List); ok {
			elts = l.Elts
		} else {
			elts = x.(*syntax.Tuple).Elts
		}
		star := false
		for _, e := range elts {
			if _, ok := e.(*syntax.Starred); ok {
				star = true
			}
		}
		if t.k == kTuple && !t.vary {
			if !star && len(t.elts) != len(elts) {
				c.err(x.Position(), "unpack", "cannot unpack %d values into %d targets", len(t.elts), len(elts))
			}
			if !star && len(t.elts) == len(elts) {
				for i, e := range elts {
					c.assign(s, e, t.elts[i])
				}
				return
			}
		}
		et := c.elem(x.Position(), t)
		for _, e := range elts {
			if st, ok := e.(*syntax.Starred); ok {
				c.assign(s, st.X, list(et))
			} else {
				c.assign(s, e, et)
			}
		}
	case *syntax.Attribute:
		o := c.expr(s, x.X)
		for _, p := range parts(o) {
			switch {
			case p.k == kInst:
				if old, ok := p.cls.attrs[x.Name]; ok && (old.k == kNone) != (t.k == kNone) {
					p.cls.attrs[x.Name] = tAny
				} else if ok {
					p.cls.attrs[x.Name] = join(old, t)
				} else {
					p.cls.attrs[x.Name] = t
				}
			case p.k == kClass && p.cls.def != nil:
				p.cls.attrs[x.Name] = tAny
			case p.k == kBasic && known[p.name], p.k == kList, p.k == kDict, p.k == kTuple, p.k == kNone:
				c.clash(x.Pos, []*typ{o}, "attribute", "cannot set attribute '%s' on %s", x.Name, p)
			}
		}
	case *syntax.Subscript:
		o := c.expr(s, x.X)
		k := c.expr(s, x.Idx)
		for _, p := range parts(o) {
			switch {
			case p.k == kTuple, p.k == kBasic && (p.name == "str" || p.name == "bytes" || p.name == "int" || p.name == "float"):
				c.clash(x.Pos, []*typ{o}, "item-assignment", "%s does not support item assignment", p)
			case p.k == kDict && len(parts(o)) == 1:
				if n, ok := x.X.(*syntax.Name); ok {
					if b := s.names[n.ID]; b != nil && b.decl == nil {
						b.t = dict(widen(p.elts[0], k), widen(p.elts[1], t))
					}
				}
			case p.k == kList && len(parts(o)) == 1:
				if n, ok := x.X.(*syntax.Name); ok {
					if b := s.names[n.ID]; b != nil && b.decl == nil {
						b.t = list(widen(p.elts[0], t))
					}
				}
			}
		}
	case *syntax.Starred:
		c.assign(s, x.X, list(tAny))
	}
}

// widen is join, but an unknown element type stays unknown.
func widen(a, b *typ) *typ {
	if a.k == kAny {
		return tAny
	}
	return join(a, b)
}

func (c *checker) importModule(p syntax.Pos, name string) {
	if vm.HasModule(name) || c.env.Modules[name] != nil || c.env.Local != nil && c.env.Local(name) != nil {
		return
	}
	c.err(p, "unknown-module", "module '%s' is not available in the sandbox", name)
}

func (c *checker) moduleNames(name string) (map[string]bool, bool) {
	var names []string
	switch {
	case c.env.Modules[name] != nil:
		for n := range c.env.Modules[name] {
			names = append(names, n)
		}
	case vm.HasModule(name):
		names = vm.ModuleNames(name)
	case c.env.Local != nil && c.env.Local(name) != nil:
		names = c.env.Local(name)
	default:
		return nil, false
	}
	m := map[string]bool{}
	for _, n := range names {
		if n == "*" {
			return nil, false
		}
		m[n] = true
	}
	return m, true
}

func (c *checker) importFrom(s *scope, st *syntax.ImportFrom) {
	if st.Level > 0 {
		return
	}
	c.importModule(st.Pos, st.Module)
	names, ok := c.moduleNames(st.Module)
	for _, n := range st.Names {
		if n.Name == "*" {
			continue
		}
		if ok && !names[n.Name] && !vm.HasModule(st.Module+"."+n.Name) && (c.env.Local == nil || c.env.Local(st.Module+"."+n.Name) == nil) {
			c.err(n.Pos, "unknown-import", "cannot import '%s' from '%s'%s", n.Name, st.Module, c.suggest(n.Name, names))
		}
		as := n.As
		if as == "" {
			as = n.Name
		}
		t := tAny
		if f := c.env.Modules[st.Module][n.Name]; f != nil {
			t = c.hostFunc(f)
		}
		c.set(s, as, t)
	}
}

func (c *checker) suggest(n string, names map[string]bool) string {
	if !c.mayHint() {
		return ""
	}
	c.spend(len(names))
	best, bd := "", 3
	for x := range names {
		if d := distance(n, x, 3); d < bd || d == bd && best != "" && x < best {
			best, bd = x, d
		}
	}
	if best == "" {
		return ""
	}
	return fmt.Sprintf(", did you mean '%s'?", best)
}

func (c *checker) defaults(s *scope, a *syntax.Args) {
	for _, p := range append(append([]syntax.Arg{}, a.Params...), a.KwOnly...) {
		if p.Default == nil {
			continue
		}
		c.expr(s, p.Default)
		switch p.Default.(type) {
		case *syntax.List, *syntax.Dict, *syntax.Set, *syntax.Comp:
			c.warn(p.Default.Position(), "mutable-default", "mutable default for '%s' is shared between calls, use None", p.Name)
		}
	}
}

func (c *checker) function(s *scope, f *syntax.FunctionDef, cls *class) *typ {
	static, clsM, prop := false, false, false
	plain := true
	for _, d := range f.Decorators {
		c.expr(s, d)
		n, _ := d.(*syntax.Name)
		switch {
		case n != nil && n.ID == "staticmethod":
			static = true
		case n != nil && n.ID == "classmethod":
			clsM = true
		case n != nil && n.ID == "property":
			prop = true
		case n != nil && (n.ID == "abstractmethod" || n.ID == "override"):
		default:
			plain = false
		}
	}
	c.defaults(s, f.Args)
	var self *class
	if !static && !clsM {
		self = cls
	}
	fn := c.signature(s, f, self)
	for i, p := range append(append([]syntax.Arg{}, f.Args.Params...), f.Args.KwOnly...) {
		if p.Default != nil && p.Ann != nil {
			t := c.quietly(func() *typ { return c.expr(s, p.Default) })
			if !assignable(fn.params[i].t, t) {
				c.warn(p.Default.Position(), "assignment-type", "default of '%s' is %s, expected %s", p.Name, t, fn.params[i].t)
			}
		}
	}
	in := c.newScope("func", s)
	in.fn = fn
	in.yields = yields(f.Body)
	for i, p := range append(append([]syntax.Arg{}, f.Args.Params...), f.Args.KwOnly...) {
		in.names[p.Name] = &binding{pos: p.Pos, kind: "arg", t: fn.params[i].t, assign: 1}
		if p.Ann != nil {
			in.names[p.Name].decl = fn.params[i].t
		}
		if i == 0 && clsM && cls != nil {
			in.names[p.Name].t = &typ{k: kClass, cls: cls}
		}
	}
	if a := f.Args.Vararg; a != nil {
		in.names[a.Name] = &binding{pos: a.Pos, kind: "arg", t: &typ{k: kTuple, elts: []*typ{c.annotation(s, a.Ann)}, vary: true}, assign: 1}
	}
	if a := f.Args.Kwarg; a != nil {
		in.names[a.Name] = &binding{pos: a.Pos, kind: "arg", t: dict(tStr, c.annotation(s, a.Ann)), assign: 1}
	}
	for _, n := range f.TypeParams {
		in.names[n] = &binding{pos: f.Pos, kind: "arg", used: true, assign: 1}
	}
	// The body runs later, when globals may have changed.
	outer := s
	for outer.kind != "module" && outer.kind != "func" {
		outer = outer.parent
	}
	quiet := c.quiet
	outer.later = append(outer.later, func() {
		q := c.quiet
		c.quiet = quiet
		defer func() { c.quiet = q }()
		c.collect(in, f.Body)
		saved := outer.forgetVars()
		end := c.block(in, f.Body)
		saved.restore()
		if !end && fn.ret != nil && !in.yields && !assignable(fn.ret, tNone) && !isStub(f.Body) && !abstract(f) {
			c.warn(f.Pos, "return-type", "%s() should return %s, but can reach the end without return", f.Name, fn.ret)
		}
		c.finish(in)
	})
	var t *typ
	switch {
	case !plain:
		t = tAny
	case prop:
		t = tAny
		if fn.ret != nil {
			t = fn.ret
		}
	default:
		if in.yields {
			g := *fn
			g.ret = nil
			fn = &g
		}
		if cls != nil && !static {
			g := *fn
			g.bound = true
			fn = &g
		}
		t = &typ{k: kFunc, fn: fn}
	}
	if cls == nil {
		c.set(s, f.Name, t)
	}
	return t
}

// forgetVars drops the inferred types of variables that are assigned more
// than once: a function body may see any of the values.
func (s *scope) forgetVars() env {
	e := env{}
	for p := s; p != nil; p = p.parent {
		for _, b := range p.names {
			if b.assign > 1 && b.t != nil {
				e[b] = b.t
				b.t = b.decl
			}
		}
	}
	return e
}

func isStub(b []syntax.Stmt) bool {
	for _, s := range b {
		switch s := s.(type) {
		case *syntax.Pass:
		case *syntax.ExprStmt:
			if _, ok := s.X.(*syntax.Const); !ok {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func abstract(f *syntax.FunctionDef) bool {
	for _, d := range f.Decorators {
		if n, ok := d.(*syntax.Name); ok && n.ID == "abstractmethod" {
			return true
		}
	}
	return false
}

func yields(b []syntax.Stmt) bool {
	found := false
	var visit func([]syntax.Stmt)
	visit = func(b []syntax.Stmt) {
		for _, s := range b {
			for _, x := range stmtExprs(s) {
				syntax.WalkExpr(x, func(e syntax.Expr) bool {
					if _, ok := e.(*syntax.Yield); ok {
						found = true
					}
					_, lam := e.(*syntax.Lambda)
					return !lam
				})
			}
			switch s := s.(type) {
			case *syntax.If:
				visit(s.Body)
				visit(s.Else)
			case *syntax.While:
				visit(s.Body)
				visit(s.Else)
			case *syntax.For:
				visit(s.Body)
				visit(s.Else)
			case *syntax.With:
				visit(s.Body)
			case *syntax.Try:
				visit(s.Body)
				for _, h := range s.Handlers {
					visit(h.Body)
				}
				visit(s.Else)
				visit(s.Finally)
			case *syntax.Match:
				for _, k := range s.Cases {
					visit(k.Body)
				}
			}
		}
	}
	visit(b)
	return found
}

func (c *checker) class(s *scope, d *syntax.ClassDef) {
	k := &class{name: d.Name, attrs: map[string]*typ{}, def: d}
	for _, b := range d.Bases {
		t := c.expr(s, b)
		switch {
		case t.k == kClass && t.cls.def != nil:
			k.bases = append(k.bases, t.cls)
			t.cls.extended = true
			k.data = k.data || t.cls.data
			k.enum = k.enum || t.cls.enum
			k.fields = append(k.fields, t.cls.fields...)
		case t.k == kClass && t.cls.name == "object":
		default:
			k.opaque = true
		}
	}
	for _, kw := range d.Kw {
		c.expr(s, kw.Val)
	}
	own := false
	for _, x := range d.Decorators {
		c.expr(s, x)
		if call, ok := x.(*syntax.Call); ok {
			for _, kw := range call.Kw {
				if k2, ok := kw.Val.(*syntax.Const); ok && kw.Name == "kw_only" && k2.Val == true {
					k.kwOnly = true
				}
			}
			x = call.Fn
		}
		n, _ := x.(*syntax.Name)
		if a, ok := x.(*syntax.Attribute); ok {
			n = &syntax.Name{ID: a.Name}
		}
		if n != nil && n.ID == "dataclass" {
			k.data, own = true, true
		} else if n == nil || n.ID != "total_ordering" && n.ID != "final" {
			k.opaque = true
		}
	}
	k.opaque = k.opaque || len(d.TypeParams) > 0
	t := &typ{k: kClass, cls: k}
	c.set(s, d.Name, t)
	in := c.newScope("class", s)
	in.cls = k
	c.collect(in, d.Body)
	for n := range in.names {
		if _, ok := k.attrs[n]; !ok {
			k.attrs[n] = tAny
		}
	}
	// Attributes assigned through self anywhere in the class.
	c.selfAttrs(k, d.Body)
	for _, st := range d.Body {
		if f, ok := st.(*syntax.FunctionDef); ok {
			if f.Name == "__new__" || f.Name == "__getattr__" || f.Name == "__getattribute__" || f.Name == "__setattr__" {
				k.opaque = true
			}
			k.attrs[f.Name] = c.function(in, f, k)
			if b := in.names[f.Name]; b != nil {
				b.t = tAny // not bound inside the class body
			}
			continue
		}
		c.stmt(in, st)
		if a, ok := st.(*syntax.AnnAssign); ok && own {
			if n, ok := a.Target.(*syntax.Name); ok {
				if h, ok := a.Ann.(*syntax.Subscript); ok {
					if x, ok := h.X.(*syntax.Name); ok && x.ID == "ClassVar" {
						continue
					}
				}
				if strings.HasPrefix(a.AnnText, "ClassVar") || strings.HasPrefix(a.AnnText, "KW_ONLY") || strings.HasPrefix(a.AnnText, "InitVar") {
					k.opaque = k.opaque || !strings.HasPrefix(a.AnnText, "ClassVar")
					continue
				}
				p := param{n.ID, k.attrs[n.ID], a.Val != nil}
				if c.isField(a.Val) {
					p.def = false
					for _, kw := range a.Val.(*syntax.Call).Kw {
						switch kw.Name {
						case "default", "default_factory":
							p.def = true
						case "init", "kw_only":
							k.opaque = true
						}
					}
				}
				replaced := false
				for i := range k.fields {
					if k.fields[i].name == p.name {
						k.fields[i], replaced = p, true
					}
				}
				if !replaced {
					k.fields = append(k.fields, p)
				}
			}
		}
	}
}

func (c *checker) selfAttrs(k *class, body []syntax.Stmt) {
	for _, st := range body {
		f, ok := st.(*syntax.FunctionDef)
		if !ok || len(f.Args.Params) == 0 {
			continue
		}
		self := f.Args.Params[0].Name
		var target func(x syntax.Expr)
		target = func(x syntax.Expr) {
			switch x := x.(type) {
			case *syntax.Attribute:
				if n, ok := x.X.(*syntax.Name); ok && n.ID == self {
					if _, ok := k.attrs[x.Name]; !ok {
						k.attrs[x.Name] = tAny
					}
				}
			case *syntax.Tuple:
				for _, e := range x.Elts {
					target(e)
				}
			case *syntax.List:
				for _, e := range x.Elts {
					target(e)
				}
			case *syntax.Starred:
				target(x.X)
			}
		}
		syntax.Walk(f.Body, func(s syntax.Stmt) {
			switch s := s.(type) {
			case *syntax.Assign:
				for _, t := range s.Targets {
					target(t)
				}
			case *syntax.AugAssign:
				target(s.Target)
			case *syntax.AnnAssign:
				target(s.Target)
			case *syntax.For:
				target(s.Target)
			case *syntax.With:
				for _, it := range s.Items {
					if it.Target != nil {
						target(it.Target)
					}
				}
			}
			for _, x := range stmtExprs(s) {
				syntax.WalkExpr(x, func(e syntax.Expr) bool {
					if call, ok := e.(*syntax.Call); ok {
						if n, ok := call.Fn.(*syntax.Name); ok && n.ID == "setattr" {
							k.opaque = true
						}
					}
					return true
				})
			}
		})
	}
}

// ---- narrowing ----

func (c *checker) narrow(s *scope, x syntax.Expr, yes bool) {
	set := func(e syntax.Expr, f func(*typ) *typ) {
		n, ok := e.(*syntax.Name)
		if !ok {
			return
		}
		if b, _ := s.lookup(n.ID); b != nil {
			t := b.t
			if t == nil {
				t = b.decl
			}
			if t != nil {
				b.t = f(t)
			}
		}
	}
	switch x := x.(type) {
	case *syntax.Name:
		set(x, func(t *typ) *typ {
			if yes {
				return without(t, isNone)
			}
			return t
		})
	case *syntax.NamedExpr:
		c.narrow(s, x.Target, yes)
	case *syntax.UnaryOp:
		if x.Op == syntax.Not {
			c.narrow(s, x.X, !yes)
		}
	case *syntax.BoolOp:
		if x.And == yes {
			for _, v := range x.Vals {
				c.narrow(s, v, yes)
			}
		}
	case *syntax.Compare:
		if len(x.Ops) != 1 {
			return
		}
		k, ok := x.Rest[0].(*syntax.Const)
		if !ok || k.Val != nil {
			return
		}
		op := x.Ops[0]
		if op == syntax.Is || op == syntax.IsNot || op == syntax.Eq || op == syntax.Ne {
			if (op == syntax.Is || op == syntax.Eq) == yes {
				set(x.L, func(t *typ) *typ { return tNone })
			} else {
				set(x.L, func(t *typ) *typ { return without(t, isNone) })
			}
		}
	case *syntax.Call:
		n, ok := x.Fn.(*syntax.Name)
		if !ok || n.ID != "isinstance" || len(x.Args) != 2 {
			return
		}
		var ts []*typ
		var add func(e syntax.Expr) bool
		add = func(e syntax.Expr) bool {
			switch e := e.(type) {
			case *syntax.Tuple:
				for _, y := range e.Elts {
					if !add(y) {
						return false
					}
				}
				return true
			case *syntax.Name, *syntax.BinOp:
				t := c.quietly(func() *typ { return c.annotation(s, e) })
				ts = append(ts, t)
				return t.k != kAny
			}
			return false
		}
		if !add(x.Args[1]) {
			if yes {
				set(x.Args[0], func(*typ) *typ { return tAny })
			}
			return
		}
		want := join(ts...)
		match := func(t *typ) bool {
			for _, w := range parts(want) {
				if t.k == w.k && t.name == w.name && t.cls == w.cls || t.k == kInst && w.k == kInst && t.cls.sub(w.cls) || t.k == kBasic && t.name == "bool" && w.name == "int" {
					return true
				}
			}
			return false
		}
		if yes {
			set(x.Args[0], func(t *typ) *typ {
				if t.k == kAny {
					return want
				}
				r := without(t, func(p *typ) bool { return !match(p) })
				if r.k == kAny {
					return want
				}
				return r
			})
		} else {
			set(x.Args[0], func(t *typ) *typ {
				if t.k == kAny {
					return t
				}
				return without(t, match)
			})
		}
	}
}

// ---- expressions ----

func (c *checker) elem(p syntax.Pos, t *typ) *typ {
	var out []*typ
	for _, x := range parts(t) {
		switch x.k {
		case kList, kSet:
			out = append(out, x.elts[0])
		case kDict:
			out = append(out, x.elts[0])
		case kTuple:
			if len(x.elts) == 0 {
				return tAny
			}
			out = append(out, plain(join(x.elts...)))
		case kNone:
			c.clash(p, []*typ{t}, "not-iterable", "%s", iterMsg(t, x))
			return tAny
		case kBasic:
			switch x.name {
			case "str":
				out = append(out, tStr)
			case "bytes":
				out = append(out, tInt)
			case "int", "float", "bool":
				c.clash(p, []*typ{t}, "not-iterable", "%s", iterMsg(t, x))
				return tAny
			case "dict_keys", "dict_values", "dict_items", "range", "iter":
				out = append(out, x.elts[0])
			default:
				return tAny
			}
		case kFunc:
			c.clash(p, []*typ{t}, "not-iterable", "function '%s' is not iterable, did you forget to call it?", x.fn.name)
			return tAny
		case kInst:
			if !x.cls.isOpaque() && !x.cls.extended {
				_, i := x.cls.find("__iter__")
				_, g := x.cls.find("__getitem__")
				if !i && !g {
					c.clash(p, []*typ{t}, "not-iterable", "'%s' object is not iterable", x.cls.name)
				}
			}
			return tAny
		default:
			return tAny
		}
	}
	return join(out...)
}

func iterMsg(t, x *typ) string {
	if t.k == kUnion {
		return fmt.Sprintf("value of type %s may be %s, which is not iterable", t, x)
	}
	return fmt.Sprintf("%s is not iterable", x)
}

func (c *checker) expr(s *scope, x syntax.Expr) *typ {
	c.spend(1)
	switch x := x.(type) {
	case nil:
		return tNone
	case *syntax.Const:
		switch x.Val.(type) {
		case nil:
			return tNone
		case bool:
			return tBool
		case int64, *big.Int:
			return tInt
		case float64:
			return tFloat
		case string:
			return tStr
		case []byte:
			return tBytes
		}
		return tAny
	case *syntax.Name:
		return c.load(s, x)
	case *syntax.JoinedStr:
		has := false
		for _, p := range x.Parts {
			if f, ok := p.(*syntax.FormattedValue); ok {
				has = true
				c.expr(s, f.X)
				if f.Spec != nil {
					c.quiet++
					c.expr(s, f.Spec)
					c.quiet--
				}
			}
		}
		if !has && len(x.Parts) > 0 {
			c.warn(x.Pos, "fstring", "f-string has no placeholders")
		}
		return tStr
	case *syntax.BinOp:
		l, r := c.expr(s, x.L), c.expr(s, x.R)
		return c.binop(x.Pos, x.Op, l, r, false)
	case *syntax.UnaryOp:
		t := c.expr(s, x.X)
		if x.Op == syntax.Not {
			return tBool
		}
		for _, p := range parts(t) {
			if p.k == kBasic && (p.name == "str" || p.name == "bytes") || p.k == kList || p.k == kDict || p.k == kTuple || p.k == kNone {
				c.clash(x.Pos, []*typ{t}, "operator", "operator '%s' is not supported for %s", x.Op, p)
				return tAny
			}
		}
		if t.k == kBasic && t.name == "bool" {
			return tInt
		}
		return t
	case *syntax.BoolOp:
		before := c.snapshot(s)
		var ts []*typ
		for i, v := range x.Vals {
			t := c.expr(s, v)
			if i < len(x.Vals)-1 {
				c.narrow(s, v, x.And)
				if !x.And {
					t = without(t, isNone)
				}
			}
			ts = append(ts, t)
		}
		before.restore()
		return join(ts...)
	case *syntax.Compare:
		return c.compare(s, x)
	case *syntax.Call:
		return c.call(s, x)
	case *syntax.Attribute:
		return c.attribute(s, x)
	case *syntax.Subscript:
		return c.subscript(s, x)
	case *syntax.Slice:
		for _, e := range []syntax.Expr{x.Lo, x.Hi, x.Step} {
			if e != nil {
				c.expr(s, e)
			}
		}
		return basic("slice")
	case *syntax.List:
		return list(c.elts(s, x.Elts))
	case *syntax.Set:
		return set(c.elts(s, x.Elts))
	case *syntax.Tuple:
		ts := make([]*typ, len(x.Elts))
		star := false
		for i, e := range x.Elts {
			if st, ok := e.(*syntax.Starred); ok {
				ts[i] = c.elem(st.Pos, c.expr(s, st.X))
				star = true
			} else {
				ts[i] = c.expr(s, e)
			}
		}
		if star {
			return &typ{k: kTuple, elts: []*typ{join(ts...)}, vary: true}
		}
		return tuple(ts...)
	case *syntax.Dict:
		var ks, vs []*typ
		seen := map[any]bool{}
		for i, k := range x.Keys {
			v := c.expr(s, x.Vals[i])
			if k == nil {
				ks, vs = append(ks, tAny), append(vs, tAny)
				continue
			}
			kt := c.expr(s, k)
			c.hashable(k.Position(), kt, "dict key")
			if lit, ok := k.(*syntax.Const); ok {
				switch lit.Val.(type) {
				case string, int64, bool:
					if seen[lit.Val] {
						c.warn(lit.Pos, "duplicate-key", "duplicate key %s in dict", syntax.Format(lit))
					}
					seen[lit.Val] = true
				}
			}
			ks, vs = append(ks, kt), append(vs, v)
		}
		if len(ks) == 0 {
			return dict(tAny, tAny)
		}
		return dict(join(ks...), join(vs...))
	case *syntax.Comp:
		return c.comp(s, x)
	case *syntax.Lambda:
		c.defaults(s, x.Args)
		in := c.newScope("func", s)
		for _, p := range append(append([]syntax.Arg{}, x.Args.Params...), x.Args.KwOnly...) {
			in.names[p.Name] = &binding{pos: p.Pos, kind: "arg", assign: 1, used: true}
		}
		for _, p := range []*syntax.Arg{x.Args.Vararg, x.Args.Kwarg} {
			if p != nil {
				in.names[p.Name] = &binding{pos: p.Pos, kind: "arg", assign: 1, used: true}
			}
		}
		saved := s.forgetVars()
		c.expr(in, x.Body)
		saved.restore()
		for _, f := range in.later {
			f()
		}
		fn := &function{name: "<lambda>", npos: len(x.Args.Params), vararg: x.Args.Vararg != nil, kwarg: x.Args.Kwarg != nil}
		for _, p := range append(append([]syntax.Arg{}, x.Args.Params...), x.Args.KwOnly...) {
			fn.params = append(fn.params, param{p.Name, tAny, p.Default != nil})
		}
		return &typ{k: kFunc, fn: fn}
	case *syntax.IfExp:
		c.expr(s, x.Cond)
		before := c.snapshot(s)
		c.narrow(s, x.Cond, true)
		a := c.expr(s, x.Then)
		before.restore()
		c.narrow(s, x.Cond, false)
		b := c.expr(s, x.Else)
		before.restore()
		return join(a, b)
	case *syntax.NamedExpr:
		t := c.expr(s, x.Val)
		f := s
		for f.kind == "comp" {
			f = f.parent
		}
		c.set(f, x.Target.ID, t)
		return t
	case *syntax.Starred:
		c.expr(s, x.X)
	case *syntax.Yield:
		if x.X != nil {
			c.expr(s, x.X)
		}
	}
	return tAny
}

func (c *checker) elts(s *scope, xs []syntax.Expr) *typ {
	ts := make([]*typ, 0, min(len(xs), 100))
	for _, e := range xs {
		var t *typ
		if st, ok := e.(*syntax.Starred); ok {
			t = c.elem(st.Pos, c.expr(s, st.X))
		} else {
			t = c.expr(s, e)
		}
		if len(ts) < 100 {
			ts = append(ts, t)
		}
	}
	return join(ts...)
}

func (c *checker) hashable(p syntax.Pos, t *typ, what string) {
	if t.k == kList || t.k == kDict || t.k == kSet {
		c.err(p, "unhashable", "%s cannot be used as a %s", t, what)
	}
}

func (c *checker) comp(s *scope, x *syntax.Comp) *typ {
	in := c.newScope("comp", s)
	saved := c.snapshot(s)
	for i, g := range x.Gens {
		from := in
		if i == 0 {
			from = s
		}
		t := c.elem(g.Iter.Position(), c.expr(from, g.Iter))
		c.bindTarget(in, g.Target, "loop")
		c.assign(in, g.Target, t)
		for _, f := range g.Ifs {
			c.expr(in, f)
			c.narrow(in, f, true)
		}
	}
	t := c.expr(in, x.Elt)
	var v *typ
	if x.Kind == syntax.CompDict {
		v = c.expr(in, x.Val)
	}
	for b, old := range saved {
		if b.kind != "var" {
			b.t = old
		}
	}
	s.later = append(s.later, in.later...)
	switch x.Kind {
	case syntax.CompList:
		return list(t)
	case syntax.CompSet:
		c.hashable(x.Pos, t, "set element")
		return set(t)
	case syntax.CompDict:
		return dict(t, v)
	}
	return &typ{k: kBasic, name: "iter", elts: []*typ{t}}
}

func (c *checker) compare(s *scope, x *syntax.Compare) *typ {
	l := c.expr(s, x.L)
	left := x.L
	for i, op := range x.Ops {
		right := x.Rest[i]
		r := c.expr(s, right)
		switch op {
		case syntax.Eq, syntax.Ne:
			if k, ok := right.(*syntax.Const); ok && k.Val == nil {
				c.warn(x.Pos, "none-comparison", "compare with None using '%s'", map[syntax.Op]string{syntax.Eq: "is", syntax.Ne: "is not"}[op])
			}
		case syntax.Is, syntax.IsNot:
			for _, e := range []syntax.Expr{left, right} {
				if k, ok := e.(*syntax.Const); ok {
					switch k.Val.(type) {
					case int64, string, float64:
						c.warn(x.Pos, "is-literal", "use '%s' to compare with a literal", map[syntax.Op]string{syntax.Is: "==", syntax.IsNot: "!="}[op])
					}
				}
			}
		case syntax.In, syntax.NotIn:
			for _, p := range parts(r) {
				if p.k == kNone || p.k == kBasic && (p.name == "int" || p.name == "float" || p.name == "bool") {
					c.clash(x.Pos, []*typ{r}, "operator", "%s", strings.Replace(iterMsg(r, p), "iterable", "a container", 1))
					break
				}
			}
		default:
			if a, b, ok := unordered(l, r); ok {
				c.clash(x.Pos, []*typ{l, r}, "operator", "'%s' is not supported between %s and %s", op, a, b)
			}
		}
		l, left = r, right
	}
	for _, p := range parts(l) {
		if p.k == kAny || p.k == kInst {
			return tAny
		}
	}
	return tBool
}

// unordered finds a pair of types that cannot be compared with <.
func unordered(l, r *typ) (*typ, *typ, bool) {
	num := func(t *typ) bool {
		return t.k == kBasic && (t.name == "int" || t.name == "float" || t.name == "bool")
	}
	class := func(t *typ) string {
		switch {
		case t.k == kNone:
			return "None"
		case num(t):
			return "num"
		case t.k == kBasic && known[t.name]:
			return t.name
		case t.k == kList || t.k == kTuple || t.k == kDict || t.k == kSet:
			return t.runtime()
		}
		return ""
	}
	for _, a := range parts(l) {
		for _, b := range parts(r) {
			x, y := class(a), class(b)
			if x == "" || y == "" {
				continue
			}
			if x != y || x == "None" || x == "dict" {
				return a, b, true
			}
		}
	}
	return nil, nil, false
}

func (c *checker) binop(pos syntax.Pos, op syntax.Op, l, r *typ, inplace bool) *typ {
	var out []*typ
	for _, a := range parts(l) {
		for _, b := range parts(r) {
			t, ok := binType(op, a, b, inplace)
			if !ok {
				hint := ""
				if op == syntax.Add && (a.name == "str" && b.k == kBasic || b.name == "str" && a.k == kBasic) {
					hint = ", convert with str() or use an f-string"
				}
				if l.k == kUnion || r.k == kUnion {
					hint = fmt.Sprintf(" (the operands are %s and %s)", l, r)
				}
				c.clash(pos, []*typ{l, r}, "operator", "operator '%s' is not supported between %s and %s%s", op, a, b, hint)
				return tAny
			}
			out = append(out, t)
		}
	}
	return after(join(out...), l, r)
}

func binType(op syntax.Op, a, b *typ, inplace bool) (*typ, bool) {
	simple := func(t *typ) bool {
		return t.k == kNone || t.k == kBasic && known[t.name] || t.k == kList || t.k == kTuple || t.k == kDict || t.k == kSet
	}
	if !simple(a) || !simple(b) {
		if a.k == kFunc && simple(b) || b.k == kFunc && simple(a) {
			return tAny, false
		}
		return tAny, true
	}
	num := func(t *typ) int {
		if t.k == kBasic {
			switch t.name {
			case "bool", "int":
				return 1
			case "float":
				return 2
			}
		}
		return 0
	}
	x, y := num(a), num(b)
	if x > 0 && y > 0 {
		switch op {
		case syntax.Div:
			return tFloat, true
		case syntax.Pow:
			if x == 1 && y == 1 {
				return tAny, true // negative exponents give floats
			}
			return tFloat, true
		case syntax.BitAnd, syntax.BitOr, syntax.BitXor:
			if a.name == "bool" && b.name == "bool" {
				return tBool, true
			}
			return tInt, x == 1 && y == 1
		case syntax.LShift, syntax.RShift:
			return tInt, x == 1 && y == 1
		case syntax.MatMul:
			return tAny, false
		}
		if max(x, y) == 2 {
			return tFloat, true
		}
		return tInt, true
	}
	switch op {
	case syntax.Add:
		if inplace && a.k == kList {
			switch b.k {
			case kList, kSet:
				return list(widen(a.elts[0], b.elts[0])), true
			case kTuple, kDict:
				return list(tAny), true
			}
			if b.name == "str" {
				return list(tAny), true
			}
			return tAny, false
		}
		if a.k != b.k || a.k == kNone || a.k == kDict || a.k == kSet || a.k == kBasic && a.name != b.name {
			return tAny, false
		}
		if a.k == kList {
			return list(widen(a.elts[0], b.elts[0])), true
		}
		if a.k == kTuple {
			if a.vary || b.vary {
				return tAny, true
			}
			return tuple(append(append([]*typ{}, a.elts...), b.elts...)...), true
		}
		return a, true
	case syntax.Mul:
		seq := func(t *typ) bool { return t.k == kList || t.k == kTuple || t.name == "str" || t.name == "bytes" }
		wrap := func(t *typ) *typ {
			if t.k == kTuple {
				return &typ{k: kTuple, elts: []*typ{tAny}, vary: true}
			}
			return t
		}
		if seq(a) && y == 1 {
			return wrap(a), true
		}
		if seq(b) && x == 1 {
			return wrap(b), true
		}
	case syntax.Mod:
		if a.name == "str" {
			return tStr, true
		}
		if a.name == "bytes" {
			return tAny, true
		}
	case syntax.Sub, syntax.BitAnd, syntax.BitXor:
		if a.k == kSet && b.k == kSet {
			return a, true
		}
	case syntax.BitOr:
		if a.k == kSet && b.k == kSet {
			return set(widen(a.elts[0], b.elts[0])), true
		}
		if a.k == kDict && inplace {
			return dict(tAny, tAny), true
		}
		if a.k == kDict && b.k == kDict {
			return dict(widen(a.elts[0], b.elts[0]), widen(a.elts[1], b.elts[1])), true
		}
		if a.k == kNone || b.k == kNone {
			return tAny, false
		}
	}
	return tAny, false
}

func (c *checker) attribute(s *scope, x *syntax.Attribute) *typ {
	o := c.expr(s, x.X)
	var out []*typ
	for _, p := range parts(o) {
		t := c.attrOf(x, o, p)
		if t == nil {
			return tAny
		}
		out = append(out, t)
	}
	return after(join(out...), o)
}

func (c *checker) attrOf(x *syntax.Attribute, whole, p *typ) *typ {
	switch p.k {
	case kNone:
		if whole.k == kUnion {
			c.clash(x.Pos, []*typ{whole}, "optional-access", "value may be None here (type %s), check it before using '.%s'", whole, x.Name)
		} else {
			c.err(x.Pos, "attribute", "None has no attribute '%s'", x.Name)
		}
		return nil
	case kModule:
		if f := c.env.Modules[p.name][x.Name]; f != nil {
			return c.hostFunc(f)
		}
		names, ok := c.moduleNames(p.name)
		if ok && !names[x.Name] && !strings.HasPrefix(x.Name, "__") && !vm.HasModule(p.name+"."+x.Name) && (c.env.Local == nil || c.env.Local(p.name+"."+x.Name) == nil) {
			c.err(x.Pos, "attribute", "module '%s' has no attribute '%s'%s", p.name, x.Name, c.suggest(x.Name, names))
		}
		return tAny
	case kInst:
		if t, ok := p.cls.find(x.Name); ok {
			switch {
			case t.k == kNone, t.k == kFunc && t.fn.name == "<lambda>":
				return tAny // None is mostly a placeholder
			case t.k == kFunc, t.k == kClass:
				return t
			}
			return soften(t)
		}
		if p.cls.enum || p.cls.isOpaque() || p.cls.extended || strings.HasPrefix(x.Name, "__") {
			return tAny
		}
		names := map[string]bool{}
		var add func(k *class)
		add = func(k *class) {
			for n := range k.attrs {
				names[n] = true
			}
			for _, b := range k.bases {
				add(b)
			}
		}
		add(p.cls)
		c.clash(x.Pos, []*typ{whole}, "attribute", "'%s' object has no attribute '%s'%s", p.cls.name, x.Name, c.suggest(x.Name, names))
		return nil
	case kClass:
		if p.cls.def == nil {
			return tAny
		}
		if t, ok := p.cls.find(x.Name); ok {
			if t.k == kFunc && t.fn.bound {
				return tAny // unbound method or classmethod
			}
			return t
		}
		return tAny
	}
	n := p.runtime()
	attrs := attrCache[n]
	if attrs == nil {
		return tAny
	}
	if !attrs[x.Name] {
		c.clash(x.Pos, []*typ{whole}, "attribute", "%s has no attribute '%s'%s", p, x.Name, c.suggest(x.Name, attrs))
		return nil
	}
	if f := methodRet[n+"."+x.Name]; f != nil {
		return &typ{k: kBasic, name: "method", elts: []*typ{f(p)}}
	}
	return tAny
}

func (c *checker) subscript(s *scope, x *syntax.Subscript) *typ {
	o := c.expr(s, x.X)
	i := c.expr(s, x.Idx)
	slice := false
	if _, ok := x.Idx.(*syntax.Slice); ok {
		slice = true
	}
	var out []*typ
	for _, p := range parts(o) {
		switch {
		case p.k == kNone:
			if o.k == kUnion {
				c.clash(x.Pos, []*typ{o}, "optional-access", "value may be None here (type %s), check it before using [...]", o)
			} else {
				c.err(x.Pos, "subscript", "None is not subscriptable")
			}
			return tAny
		case p.k == kBasic && (p.name == "int" || p.name == "float" || p.name == "bool"), p.k == kSet, p.k == kFunc:
			c.clash(x.Pos, []*typ{o}, "subscript", "%s is not subscriptable", p)
			return tAny
		case p.k == kDict:
			if i.k == kList || i.k == kDict || i.k == kSet {
				c.hashable(x.Idx.Position(), i, "dict key")
			}
			out = append(out, p.elts[1])
		case p.k == kList, p.k == kTuple, p.k == kBasic && p.name == "str":
			if !slice {
				for _, q := range parts(i) {
					if q.k == kBasic && (q.name == "str" || q.name == "float") || q.k == kNone || q.k == kList {
						c.clash(x.Idx.Position(), []*typ{o, i}, "index-type", "%s indices must be integers, not %s", p.runtime(), q)
						return tAny
					}
				}
			}
			switch {
			case slice && p.k == kTuple:
				out = append(out, tAny)
			case slice:
				out = append(out, p)
			case p.k == kList:
				out = append(out, p.elts[0])
			case p.k == kTuple:
				if k, ok := x.Idx.(*syntax.Const); ok && !p.vary {
					if n, ok := k.Val.(int64); ok {
						if n < 0 {
							n += int64(len(p.elts))
						}
						if n < 0 || n >= int64(len(p.elts)) {
							c.clash(x.Idx.Position(), []*typ{o}, "index-range", "index is out of range for %s", p)
							return tAny
						}
						out = append(out, p.elts[n])
						break
					}
				}
				out = append(out, tAny)
			default:
				out = append(out, tStr)
			}
		default:
			return tAny
		}
	}
	return join(out...)
}

func (c *checker) call(s *scope, x *syntax.Call) *typ {
	ft := c.expr(s, x.Fn)
	args := make([]*typ, len(x.Args))
	star := false
	for i, a := range x.Args {
		if st, ok := a.(*syntax.Starred); ok {
			c.elem(st.Pos, c.expr(s, st.X))
			star = true
			args[i] = tAny
		} else {
			args[i] = c.expr(s, a)
		}
	}
	kw := make([]*typ, len(x.Kw))
	for i, k := range x.Kw {
		kw[i] = c.expr(s, k.Val)
		star = star || k.Name == ""
	}
	// Mutating methods may widen the element type of a list or set.
	if a, ok := x.Fn.(*syntax.Attribute); ok {
		if n, ok := a.X.(*syntax.Name); ok {
			if b := s.names[n.ID]; b != nil && b.decl == nil && b.t != nil {
				switch {
				case b.t.k == kList && (a.Name == "append" || a.Name == "insert") && len(args) > 0:
					b.t = list(widen(b.t.elts[0], args[len(args)-1]))
				case b.t.k == kList && a.Name == "extend", b.t.k == kSet && (a.Name == "update" || a.Name == "add"):
					b.t = &typ{k: b.t.k, elts: []*typ{tAny}}
				case b.t.k == kDict && (a.Name == "update" || a.Name == "setdefault"):
					b.t = dict(tAny, tAny)
				}
			}
		}
	}
	var out []*typ
	for _, f := range parts(ft) {
		switch f.k {
		case kFunc:
			c.arguments(x, f.fn, args, kw, star)
			if f.fn.ret == nil {
				return tAny
			}
			out = append(out, f.fn.ret)
		case kClass:
			if f.cls.def == nil {
				return c.convert(x, f.cls.name, args)
			}
			c.construct(x, f.cls, args, kw, star)
			if f.cls.enum {
				return tAny
			}
			out = append(out, inst(f.cls))
		case kNone, kList, kDict, kTuple, kSet:
			c.clash(x.Pos, []*typ{ft}, "not-callable", "%s is not callable", f)
			return tAny
		case kModule:
			c.clash(x.Pos, []*typ{ft}, "not-callable", "module '%s' is not callable", f.name)
			return tAny
		case kBasic:
			if known[f.name] {
				c.err(x.Pos, "not-callable", "%s is not callable", f)
				return tAny
			}
			if f.name == "method" {
				out = append(out, f.elts[0])
				continue
			}
			return c.builtin(x, strings.TrimPrefix(f.name, "builtin "), args)
		default:
			return tAny
		}
	}
	return join(out...)
}

func (c *checker) construct(x *syntax.Call, k *class, args, kw []*typ, star bool) {
	if k.isOpaque() || k.enum {
		return
	}
	if t, ok := k.find("__init__"); ok {
		if t.k == kFunc {
			f := *t.fn
			f.name = k.name
			c.arguments(x, &f, args, kw, star)
		}
		return
	}
	if _, ok := k.find("__new__"); ok {
		return
	}
	f := &function{name: k.name}
	if k.data {
		f.params = k.fields
		f.npos = len(k.fields)
		if k.kwOnly {
			f.npos = 0
		}
	}
	c.arguments(x, f, args, kw, star)
}

func (c *checker) arguments(x *syntax.Call, f *function, args, kw []*typ, star bool) {
	params, npos := f.params, f.npos
	if f.bound && len(params) > 0 && npos > 0 {
		params, npos = params[1:], npos-1
	}
	given := make([]bool, len(params))
	check := func(p syntax.Pos, i int, t *typ) {
		given[i] = true
		if !assignable(params[i].t, t) {
			// Python does not enforce the annotations of the script itself.
			c.report(p, f.host && !t.guessed(), "argument-type", "argument '%s' of %s() must be %s, not %s", params[i].name, f.name, params[i].t, t)
		}
	}
	for i, t := range args {
		if _, ok := x.Args[i].(*syntax.Starred); ok {
			break
		}
		if i >= npos {
			if !f.vararg {
				c.err(x.Args[i].Position(), "argument-count", "%s() takes %d positional argument%s, but %d were given", f.name, npos, plural(npos), len(args))
			}
			break
		}
		check(x.Args[i].Position(), i, t)
	}
	for i, k := range x.Kw {
		if k.Name == "" {
			continue
		}
		found := false
		for j, p := range params {
			if p.name != k.Name || j < f.posOnl {
				continue
			}
			found = true
			if given[j] {
				c.err(k.Val.Position(), "argument-count", "%s() got multiple values for argument '%s'", f.name, k.Name)
			} else {
				check(k.Val.Position(), j, kw[i])
			}
		}
		if !found && !f.kwarg {
			names := map[string]bool{}
			for _, p := range params {
				names[p.name] = true
			}
			c.err(k.Val.Position(), "argument-name", "%s() has no parameter '%s'%s", f.name, k.Name, c.suggest(k.Name, names))
		}
	}
	if star {
		return
	}
	var miss []string
	for i, p := range params {
		if !given[i] && !p.def {
			miss = append(miss, "'"+p.name+"'")
		}
	}
	if len(miss) > 0 {
		c.err(x.Pos, "argument-count", "%s() is missing argument%s %s", f.name, plural(len(miss)), strings.Join(miss, ", "))
	}
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// convert handles calls of builtin types.
func (c *checker) convert(x *syntax.Call, name string, args []*typ) *typ {
	if len(args) > 0 && (name == "int" || name == "float") {
		for _, p := range parts(args[0]) {
			if p.k == kNone || p.k == kList || p.k == kDict || p.k == kTuple || p.k == kSet {
				c.clash(x.Args[0].Position(), args[:1], "argument-type", "%s() cannot convert %s", name, args[0])
				break
			}
		}
	}
	switch name {
	case "int", "float", "str", "bool", "bytes":
		return basic(name)
	case "list", "set", "tuple":
		e := tAny
		if len(args) == 1 && len(x.Kw) == 0 {
			e = c.elem(x.Args[0].Position(), args[0])
		}
		switch name {
		case "list":
			return list(e)
		case "set":
			return set(e)
		}
		return &typ{k: kTuple, elts: []*typ{e}, vary: true}
	case "dict":
		return dict(tAny, tAny)
	}
	return tAny
}

func (c *checker) builtin(x *syntax.Call, name string, args []*typ) *typ {
	pos := x.Pos
	if len(args) > 0 {
		pos = x.Args[0].Position()
	}
	iter := func() *typ {
		if len(args) == 0 {
			return tAny
		}
		return c.elem(pos, args[0])
	}
	switch name {
	case "len":
		if len(args) == 1 {
			for _, p := range parts(args[0]) {
				if p.k == kNone || p.k == kBasic && (p.name == "int" || p.name == "float" || p.name == "bool") || p.k == kFunc || p.name == "iter" {
					c.clash(pos, args[:1], "argument-type", "object of type %s has no len()", args[0])
					break
				}
			}
		}
		return tInt
	case "repr", "chr", "hex", "bin", "oct", "ascii", "format":
		return tStr
	case "ord", "id", "hash":
		return tInt
	case "isinstance", "callable", "hasattr", "issubclass":
		return tBool
	case "any", "all":
		iter()
		return tBool
	case "print", "setattr", "delattr":
		return tNone
	case "range":
		for i, a := range args {
			for _, p := range parts(a) {
				if p.k == kNone || p.k == kList || p.k == kBasic && (p.name == "str" || p.name == "float") {
					c.clash(x.Args[i].Position(), []*typ{a}, "argument-type", "range() needs integers, not %s", a)
					break
				}
			}
		}
		return &typ{k: kBasic, name: "range", elts: []*typ{tInt}}
	case "sorted":
		return list(iter())
	case "reversed":
		return &typ{k: kBasic, name: "iter", elts: []*typ{iter()}}
	case "enumerate":
		return &typ{k: kBasic, name: "iter", elts: []*typ{tuple(tInt, iter())}}
	case "zip":
		ts := make([]*typ, len(args))
		for i, a := range args {
			if _, ok := x.Args[i].(*syntax.Starred); ok {
				return tAny
			}
			ts[i] = c.elem(x.Args[i].Position(), a)
		}
		return &typ{k: kBasic, name: "iter", elts: []*typ{tuple(ts...)}}
	case "sum":
		t := iter()
		if t.k == kBasic && t.name == "str" {
			c.err(pos, "argument-type", "sum() cannot add strings, use ''.join()")
			return tAny
		}
		if t.k == kBasic && t.name == "bool" {
			return tInt
		}
		if len(args) == 1 && t.k == kBasic && (t.name == "int" || t.name == "float") {
			return t
		}
		return tAny
	case "min", "max":
		if len(x.Kw) == 0 && len(args) == 1 {
			return iter()
		}
		if len(x.Kw) == 0 && len(args) > 1 {
			return join(args...)
		}
	case "abs":
		if len(args) == 1 {
			return args[0]
		}
	case "input", "open", "eval", "exec":
		return tAny
	}
	return tAny
}
