// Package flow draws a script as a diagram: steps, filters, branches, loops
// and the functions of the application it calls.
//
// The diagram is made from the syntax tree of the script, so it shows neither
// more nor less than the code does. With the counts of a run (gpy.Result.Counts)
// it also shows what happened: how many rows passed a filter, and how often
// each way was taken. A filter that lets the wrong rows through can then be
// seen without reading Python.
//
// The package does not place the nodes. They and their edges have the form
// graph editors expect: ids, a kind, and named ways out.
package flow

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mind-vm/gpy/internal/syntax"
	txt "github.com/mind-vm/gpy/internal/text"
)

// Words are the words of a diagram in one language.
type Words = txt.Words

// English and German are the words that come with the package.
var English, German = txt.English, txt.German

// Kind is the type of a node.
type Kind string

const (
	Step   Kind = "step"   // plain statements
	Read   Kind = "read"   // calls a function of the application, see Options
	Act    Kind = "act"    // the same, for one that changes something
	Show   Kind = "show"   // the same, for one that shows something
	Input  Kind = "input"  // the same, for one that asks the user
	Filter Kind = "filter" // selects items by conditions
	Branch Kind = "branch" // if and match
	Loop   Kind = "loop"
	Check  Kind = "check" // assert
	Try    Kind = "try"
	Func   Kind = "func" // start of a function, not connected to its calls
	End    Kind = "end"  // return and raise
)

// Call describes a function of the application.
type Call struct {
	Kind  Kind // Read, Act, Show or Input
	Label string
}

// Options configure Of.
type Options struct {
	// Calls describes functions by their name in scripts: "tasks.add".
	Calls map[string]Call
	Words *Words // [English]
}

// Unknown is the count of a place if there was no run.
const Unknown = -1

// Graph is the diagram of a script.
type Graph struct {
	Nodes []*Node
	Edges []*Edge
	Start string // the first node, empty if there is none
	// Ends are the ways that lead out of the script: From, Handle, Label and
	// Count are set.
	Ends []*Edge
	// Places is how many counts the script has.
	Places int
}

// Node is a step of a script.
type Node struct {
	ID    string // stable as long as the code before it stays the same
	Kind  Kind
	Title string   // what it sets, the condition, or Call.Label; may be empty
	Text  []string // more about it, in plain words; of a known call the arguments
	Code  string   // the same in Python, without the statements inside it
	Line  int
	// Filters are the conditions in comprehensions of this step.
	Filters []*Select
	Calls   []string // names of the functions in Options.Calls it uses
	Count   int64    // how often it was reached
	place   int
}

// Select is a comprehension with conditions.
type Select struct {
	Item       string   // "b"
	From       string   // "rows"
	Conditions []string // in plain words; all must hold
	Code       string   // the conditions in Python
	In, Out    int64    // items before and after the conditions
	place      int
}

// Edge leads from one node to the next.
type Edge struct {
	From, To string
	Handle   string // out, yes, no, each, done, ok, error:0, case:0, else
	Label    string // empty for out
	Back     bool   // to the start of a loop
	Count    int64  // how often it was taken; only for labelled edges
	plus     int    // place to count, or -1
	minus    []int
}

// Of draws a script. The error is a *gpy.SyntaxError.
func Of(name, src string, opt Options) (*Graph, error) {
	m, err := syntax.Parse(name, src)
	if err != nil {
		return nil, err
	}
	b := &builder{g: &Graph{}, opt: opt, words: opt.Words}
	if b.words == nil {
		b.words = &English
	}
	b.at, b.g.Places = syntax.Places(m)
	b.names = map[string]bool{}
	syntax.Walk(m.Body, func(s syntax.Stmt) {
		for _, x := range syntax.StmtExprs(s) {
			syntax.WalkExpr(x, func(x syntax.Expr) bool {
				if n, ok := x.(*syntax.Name); ok {
					b.names[n.ID] = true
				}
				return true
			})
		}
	})
	b.block(m.Body)
	b.g.Ends = b.open
	for len(b.funcs) > 0 {
		f := b.funcs[0]
		b.funcs = b.funcs[1:]
		b.function(f)
	}
	b.g.SetCounts(nil)
	return b.g, nil
}

// SetCounts sets the counts of a run. They are ignored if they do not belong
// to the script. The counts of ways out assume that no condition failed with
// an error.
func (g *Graph) SetCounts(counts []int64) {
	at := func(i int) int64 {
		if i < 0 || len(counts) != g.Places {
			return Unknown
		}
		return counts[i]
	}
	for _, n := range g.Nodes {
		n.Count = at(n.place)
		for _, f := range n.Filters {
			f.In, f.Out = at(f.place), at(f.place+1)
		}
	}
	for _, e := range slices.Concat(g.Edges, g.Ends) {
		if e.Count = at(e.plus); e.Count != Unknown {
			for _, i := range e.minus {
				e.Count -= at(i)
			}
		}
	}
}

type function struct {
	name string
	def  *syntax.FunctionDef
}

type loop struct {
	start  *Node
	breaks []*Edge
}

type builder struct {
	g     *Graph
	opt   Options
	words *Words
	at    map[any]int
	open  []*Edge // ways that lead to the next node
	dead  bool    // the next statement cannot be reached
	loops []*loop
	funcs []function
	class string
	item  string // variable of the innermost loop
	names map[string]bool
}

const (
	maxLines = 12  // of one step
	maxText  = 160 // characters of a line
)

func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > maxText {
		s = string([]rune(s)[:maxText-1]) + "…"
	}
	return s
}

func (b *builder) printer(item string) txt.Printer {
	return txt.Printer{Words: b.words, Item: item, Names: b.names}
}

func (b *builder) plain(x syntax.Expr) string { return clip(b.printer(b.item).Expr(x, txt.Any)) }

// condition is plain for an expression of which only true or false matters.
func (b *builder) condition(x syntax.Expr) string {
	switch x.(type) {
	case *syntax.Name, *syntax.Subscript, *syntax.Attribute:
		return clip(b.printer(b.item).Condition(x))
	}
	return b.plain(x)
}

func python(x syntax.Expr) string { return txt.Printer{}.Expr(x, txt.Any) }

func (b *builder) place(s syntax.Stmt) int { return b.at[s] }

// add appends a node and leads the open ways to it.
func (b *builder) add(s syntax.Stmt, kind Kind, title, code string) *Node {
	n := &Node{ID: "n" + strconv.Itoa(b.place(s)), Kind: kind, Title: clip(title), Code: code, Line: int(s.Position().Line), place: b.place(s)}
	for _, x := range syntax.StmtExprs(s) {
		b.inspect(n, x)
	}
	b.g.Nodes = append(b.g.Nodes, n)
	b.join(n, false)
	b.open = []*Edge{b.way(n, "out", "", -1)}
	return n
}

func (b *builder) way(n *Node, handle, label string, plus int, minus ...int) *Edge {
	return &Edge{From: n.ID, Handle: handle, Label: clip(label), plus: plus, minus: minus}
}

// join leads the open ways to a node.
func (b *builder) join(n *Node, back bool) {
	for _, e := range b.open {
		e.To, e.Back = n.ID, back
		b.g.Edges = append(b.g.Edges, e)
	}
	if b.g.Start == "" {
		b.g.Start = n.ID
	}
	b.open = nil
}

func callName(c *syntax.Call) string {
	switch f := c.Fn.(type) {
	case *syntax.Name:
		return f.ID
	case *syntax.Attribute:
		if m := txt.NameOf(f.X); m != "" {
			return m + "." + f.Name
		}
	}
	return ""
}

// inspect finds the filters and the known calls in an expression.
func (b *builder) inspect(n *Node, x syntax.Expr) {
	syntax.WalkExpr(x, func(x syntax.Expr) bool {
		switch x := x.(type) {
		case *syntax.Call:
			name := callName(x)
			if _, ok := b.opt.Calls[name]; ok && !slices.Contains(n.Calls, name) {
				n.Calls = append(n.Calls, name)
			}
		case *syntax.Comp:
			in := b.printer(txt.ItemOf(x))
			for i, g := range x.Gens {
				if len(g.Ifs) == 0 {
					continue
				}
				f := &Select{Item: txt.Printer{}.Target(g.Target), From: b.plain(g.Iter), place: b.at[x] + 2*i}
				var code []string
				for _, c := range g.Ifs {
					parts := []syntax.Expr{c}
					if and, ok := c.(*syntax.BoolOp); ok && and.And {
						parts = and.Vals
					}
					for _, y := range parts {
						f.Conditions = append(f.Conditions, clip(in.Condition(y)))
					}
					code = append(code, txt.Printer{}.Expr(c, txt.Not))
				}
				f.Code = strings.Join(code, " and ")
				n.Filters = append(n.Filters, f)
			}
		}
		return true
	})
}

func (b *builder) block(body []syntax.Stmt) {
	for _, s := range body {
		b.stmt(s)
		if b.dead {
			break
		}
	}
	b.dead = false
}

// inner draws the statements inside another one, reached by the given way,
// and returns the ways out.
func (b *builder) inner(way *Edge, body []syntax.Stmt) []*Edge {
	b.open = []*Edge{way}
	b.block(body)
	out := b.open
	b.open = nil
	return out
}

func (b *builder) first(body []syntax.Stmt) int { return b.place(body[0]) }

func (b *builder) stmt(s syntax.Stmt) {
	w := b.words
	switch s := s.(type) {
	case *syntax.Pass, *syntax.Global, *syntax.Nonlocal, *syntax.Import, *syntax.ImportFrom, *syntax.TypeAlias:
	case *syntax.FunctionDef:
		b.funcs = append(b.funcs, function{b.class + s.Name, s})
	case *syntax.ClassDef:
		old := b.class
		b.class += s.Name + "."
		for _, x := range s.Body {
			if f, ok := x.(*syntax.FunctionDef); ok {
				b.funcs = append(b.funcs, function{b.class + f.Name, f})
			}
		}
		b.class = old
	case *syntax.If:
		n := b.add(s, Branch, b.condition(s.Cond), "if "+python(s.Cond)+":")
		yes := b.first(s.Body)
		out := b.inner(b.way(n, "yes", w.Yes, yes), s.Body)
		b.open = append(out, b.inner(b.way(n, "no", w.No, n.place, yes), s.Else)...)
		b.dead = len(b.open) == 0
	case *syntax.For:
		p := txt.Printer{}
		n := b.add(s, Loop, w.Each+" "+p.Target(s.Target)+" "+w.In+" "+b.plain(s.Iter), "for "+p.Target(s.Target)+" in "+python(s.Iter)+":")
		b.repeat(n, s.Body, s.Else, true, txt.NameOf(s.Target))
	case *syntax.While:
		k, ok := s.Cond.(*syntax.Const)
		title, ends := w.While+" "+b.condition(s.Cond), !ok || k.Val != true
		if !ends {
			title = w.Forever
		}
		b.repeat(b.add(s, Loop, title, "while "+python(s.Cond)+":"), s.Body, s.Else, ends, "")
	case *syntax.Try:
		b.try(s)
	case *syntax.With:
		var items []string
		for _, i := range s.Items {
			t := python(i.X)
			if i.Target != nil {
				t += " as " + python(i.Target)
			}
			items = append(items, t)
		}
		n := b.add(s, Step, "", "with "+strings.Join(items, ", ")+":")
		n.Text = []string{clip(strings.Join(items, ", "))}
		b.block(s.Body)
		b.dead = len(b.open) == 0
	case *syntax.Match:
		n := b.add(s, Branch, b.plain(s.Subject), "match "+python(s.Subject)+":")
		var out []*Edge
		var taken []int
		always := false
		for i, c := range s.Cases {
			p := b.printer(b.item)
			label := p.Pattern(c.Pat)
			if c.Guard != nil {
				label += " " + w.And + " " + p.Expr(c.Guard, txt.Not)
			}
			if k, ok := c.Pat.(*syntax.PatCapture); ok && c.Guard == nil {
				always = true
				if k.Name == "" {
					label = w.Else
				}
			}
			taken = append(taken, b.first(c.Body))
			out = append(out, b.inner(b.way(n, "case:"+strconv.Itoa(i), label, b.first(c.Body)), c.Body)...)
		}
		if !always {
			out = append(out, b.way(n, "else", w.Else, n.place, taken...))
		}
		b.open = out
		b.dead = len(out) == 0
	case *syntax.Return:
		title, code := w.Return, "return"
		if s.X != nil {
			title += ": " + b.plain(s.X)
			code += " " + python(s.X)
		}
		b.add(s, End, title, code)
		b.open, b.dead = nil, true
	case *syntax.Raise:
		title, code := w.Raise, "raise"
		if s.X != nil {
			title += ": " + b.plain(s.X)
			code += " " + python(s.X)
		}
		b.add(s, End, title, code)
		b.open, b.dead = nil, true
	case *syntax.Break:
		l := b.loops[len(b.loops)-1]
		l.breaks = append(l.breaks, b.open...)
		b.open, b.dead = nil, true
	case *syntax.Continue:
		b.join(b.loops[len(b.loops)-1].start, true)
		b.dead = true
	case *syntax.Assert:
		n := b.add(s, Check, b.condition(s.Cond), "assert "+python(s.Cond))
		if s.Msg != nil {
			n.Text = []string{b.plain(s.Msg)}
			n.Code += ", " + python(s.Msg)
		}
	default:
		b.simple(s)
	}
}

func (b *builder) repeat(n *Node, body, els []syntax.Stmt, ends bool, item string) {
	l := &loop{start: n}
	b.loops = append(b.loops, l)
	old := b.item
	b.item = item
	b.open = b.inner(b.way(n, "each", b.words.Next, b.first(body)), body)
	b.join(n, true)
	b.item = old
	b.loops = b.loops[:len(b.loops)-1]
	var out []*Edge
	if ends {
		out = b.inner(b.way(n, "done", b.words.Done, -1), els)
	}
	b.open = append(out, l.breaks...)
	b.dead = len(b.open) == 0
}

func (b *builder) try(s *syntax.Try) {
	if len(s.Handlers) == 0 {
		b.block(s.Body)
	} else {
		n := b.add(s, Try, b.words.Try, "try:")
		out := b.inner(b.way(n, "ok", b.words.OK, -1), append(slices.Clone(s.Body), s.Else...))
		for i, h := range s.Handlers {
			label := b.words.Error
			if h.Type != nil {
				label += ": " + b.plain(h.Type)
			}
			out = append(out, b.inner(b.way(n, "error:"+strconv.Itoa(i), label, b.first(h.Body)), h.Body)...)
		}
		b.open = out
	}
	ended := len(b.open) == 0
	if len(s.Finally) > 0 {
		b.block(s.Finally)
		if ended {
			b.open = nil
		}
	}
	b.dead = len(b.open) == 0
}

func (b *builder) function(f function) {
	old := *b
	b.open, b.loops, b.class, b.item = nil, nil, f.name+".", ""
	start := b.g.Start
	s := f.def
	args := txt.Printer{}.Args(s.Args)
	n := b.add(s, Func, f.name+"("+args+")", "def "+s.Name+"("+args+"):")
	b.g.Start = start
	body := s.Body
	if len(body) > 1 && isText(body[0]) {
		n.Text = []string{clip(body[0].(*syntax.ExprStmt).X.(*syntax.Const).Val.(string))}
		body = body[1:] // the docstring is not counted
	}
	if n.place = b.first(body); isText(body[0]) {
		n.place = -1
	}
	b.block(body)
	b.open, b.loops, b.class, b.item = old.open, old.loops, old.class, old.item
}

func isText(s syntax.Stmt) bool {
	x, ok := s.(*syntax.ExprStmt)
	if !ok {
		return false
	}
	k, ok := x.X.(*syntax.Const)
	if !ok {
		return false
	}
	_, ok = k.Val.(string)
	return ok
}

// simple draws a statement that has no others in it. Plain ones in a row
// become one node.
func (b *builder) simple(s syntax.Stmt) {
	var value syntax.Expr
	var target, code, text string
	p := txt.Printer{}
	switch s := s.(type) {
	case *syntax.ExprStmt:
		value = s.X
		code, text = python(s.X), b.plain(s.X)
	case *syntax.Assign:
		value = s.Val
		var t, u []string
		for _, x := range s.Targets {
			t = append(t, p.Target(x))
			u = append(u, b.printer(b.item).Target(x))
		}
		target = strings.Join(u, " = ")
		code, text = strings.Join(t, " = ")+" = "+python(s.Val), target+" = "+b.plain(s.Val)
	case *syntax.AnnAssign:
		if s.Val == nil {
			return
		}
		value, target = s.Val, b.plain(s.Target)
		code, text = python(s.Target)+": "+s.AnnText+" = "+python(s.Val), target+" = "+b.plain(s.Val)
	case *syntax.AugAssign:
		op := " " + s.Op.String() + "= "
		code, text = python(s.Target)+op+python(s.Val), b.plain(s.Target)+op+b.plain(s.Val)
	case *syntax.Del:
		for i, x := range s.Targets {
			if i > 0 {
				code += ", "
			}
			code += python(x)
		}
		code = "del " + code
		text = code
	}
	probe := &Node{}
	for _, x := range syntax.StmtExprs(s) {
		b.inspect(probe, x)
	}
	kind := Step
	if len(probe.Filters) > 0 {
		kind = Filter
	}
	title := target
	for _, k := range []Kind{Input, Read, Show, Act} { // the last has priority
		for _, name := range probe.Calls {
			if c := b.opt.Calls[name]; c.Kind == k && (kind != Filter || k == Act || k == Show) {
				kind = k
				if k == Act || k == Show {
					title = c.Label
				}
			}
		}
	}
	if kind == Step {
		title = ""
	}
	// Continue the node before, if this follows directly.
	if len(b.open) == 1 && b.open[0].Handle == "out" && len(b.g.Nodes) > 0 && len(probe.Filters) == 0 && (kind == Step || kind == Show) {
		if n := b.g.Nodes[len(b.g.Nodes)-1]; n.ID == b.open[0].From && n.Kind == kind && n.Title == clip(title) && len(n.Filters) == 0 && len(n.Text) < maxLines && !strings.HasPrefix(n.Code, "with ") {
			n.Text = append(n.Text, b.detail(value, text))
			n.Code += "\n" + code
			for _, c := range probe.Calls {
				if !slices.Contains(n.Calls, c) {
					n.Calls = append(n.Calls, c)
				}
			}
			return
		}
	}
	n := b.add(s, kind, title, code)
	switch {
	case kind == Filter && b.isFilter(value):
		// The filter says it all.
	case kind == Step:
		n.Text = []string{clip(text)}
	case target != "" && title == target:
		n.Text = []string{b.detail(value, b.plain(value))}
	default:
		n.Text = []string{b.detail(value, text)}
	}
}

// detail describes a call that has a label by its arguments.
func (b *builder) detail(value syntax.Expr, text string) string {
	c, ok := value.(*syntax.Call)
	if !ok {
		return clip(text)
	}
	if _, known := b.opt.Calls[callName(c)]; !known {
		return clip(text)
	}
	if s := b.plain(&syntax.Call{Fn: &syntax.Name{}, Args: c.Args, Kw: c.Kw}); len(s) > 2 && strings.HasPrefix(s, "(") {
		return strings.TrimSuffix(s[1:], ")")
	}
	return ""
}

// isFilter tells whether a value is nothing but a filter: [x for x in xs if c].
func (b *builder) isFilter(x syntax.Expr) bool {
	c, ok := x.(*syntax.Comp)
	return ok && c.Kind != syntax.CompDict && len(c.Gens) == 1 && txt.NameOf(c.Elt) != "" && txt.NameOf(c.Elt) == txt.NameOf(c.Gens[0].Target)
}
