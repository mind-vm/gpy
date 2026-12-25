package compile

import (
	"math"
	"strings"

	"github.com/mind-vm/gpy/internal/syntax"
)

// unit is the state shared by all code objects of one module.
type unit struct {
	file     string
	name     string
	pkg      bool
	an       *analyzer
	globals  []string
	globalIx map[string]int
	total    int
	places   map[any]int // numbers of the places to count, or nil
}

func (u *unit) global(name string) int {
	i, ok := u.globalIx[name]
	if !ok {
		i = len(u.globals)
		u.globals = append(u.globals, name)
		u.globalIx[name] = i
	}
	return i
}

type blockKind uint8

const (
	blLoop blockKind = iota
	blFor
	blFinally
	blWith
	blExcept
	blName // handler that binds its exception to a name
)

type block struct {
	kind   blockKind
	brk    *label
	cont   *label
	final  []syntax.Stmt
	slot   int // with
	name   string
	ex     int // number of exceptions being handled outside
	start  int // open protected range
	ranges [][2]int
	depth  int
}

type label struct {
	pc    int
	refs  []int
	depth int
}

type compiler struct {
	u        *unit
	s        *scope
	c        *Code
	depth    int
	line     int32
	col      int32
	barrier  int
	blocks   []*block
	constIx  map[any]int
	nameIx   map[string]int
	qual     string
	inExcept []int // slots of the handled exceptions
}

// Compile compiles a parsed module. If value is set, the value of a trailing
// expression statement becomes the result of the module.
func Compile(m *syntax.Module, name string, pkg, value bool) (mod *Module, err error) {
	return CompileWith(m, name, pkg, value, false, nil)
}

// CompileWith is Compile for a module whose first global slots are given. If
// count is set, the module counts how often it reaches each of its places.
func CompileWith(m *syntax.Module, name string, pkg, value, count bool, globals []string) (mod *Module, err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(*syntax.Error); ok {
				mod, err = nil, e
				return
			}
			panic(r)
		}
	}()
	an := &analyzer{file: m.File, scopes: map[any]*scope{}}
	u := &unit{file: m.File, name: name, pkg: pkg, an: an, globalIx: map[string]int{}}
	for _, g := range globals {
		u.global(g)
	}
	places := 0
	if count {
		u.places, places = syntax.Places(m)
	}
	root := newScope(scModule, nil)
	an.in(root, m, func() { an.stmts(m.Body) })
	an.resolve()
	c := u.newCompiler(root, "<module>", KindModule, syntax.Pos{Line: 1})
	body := c.docstring(m.Body)
	u.global("__name__")
	u.global("__doc__")
	var last *syntax.ExprStmt
	if value && len(body) > 0 {
		if x, ok := body[len(body)-1].(*syntax.ExprStmt); ok {
			last, body = x, body[:len(body)-1]
		}
	}
	c.stmts(body)
	if last != nil {
		c.at(last.Pos)
		c.count(last, 0)
		c.expr(last.X)
		c.emit(OpReturn, 0)
	} else {
		c.returnNone()
	}
	code := c.finish()
	return &Module{Name: name, File: m.File, Package: pkg, Globals: u.globals, Places: places, Code: code}, nil
}

func (u *unit) newCompiler(s *scope, name string, kind Kind, p syntax.Pos) *compiler {
	return &compiler{u: u, s: s, line: p.Line, qual: name, constIx: map[any]int{}, nameIx: map[string]int{},
		c: &Code{Name: name, Qual: name, File: u.file, Kind: kind, Line: p.Line, ClassCell: -1}}
}

func (c *compiler) docstring(b []syntax.Stmt) []syntax.Stmt {
	if len(b) > 0 {
		if x, ok := b[0].(*syntax.ExprStmt); ok {
			if k, ok := x.X.(*syntax.Const); ok {
				if s, ok := k.Val.(string); ok {
					c.c.Doc, c.c.HasDoc = s, true
					if len(b) > 1 || c.c.Kind != KindModule {
						return b[1:]
					}
				}
			}
		}
	}
	return b
}

func (c *compiler) finish() *Code {
	c.c.LocalNames = c.s.names
	for _, sy := range c.symbols() {
		if sy.cell {
			c.c.Cells = append(c.c.Cells, int32(sy.slot))
		}
	}
	for _, sy := range c.s.free {
		c.c.FreeNames = append(c.c.FreeNames, sy.name)
		if sy.frame == c.s.parent.frame {
			c.c.FreeSrc = append(c.c.FreeSrc, int32(sy.slot))
		} else {
			c.c.FreeSrc = append(c.c.FreeSrc, ^int32(c.s.parent.frame.freeIdx[sy]))
		}
	}
	return c.c
}

// symbols lists the symbols of this frame in slot order.
func (c *compiler) symbols() []*symbol {
	out := make([]*symbol, len(c.s.names))
	add := func(s *scope) {
		for _, sy := range s.syms {
			out[sy.slot] = sy
		}
	}
	add(c.s)
	for _, s := range c.s.comps {
		add(s)
	}
	res := out[:0]
	for _, sy := range out {
		if sy != nil {
			res = append(res, sy)
		}
	}
	return res
}

func (c *compiler) fail(p syntax.Pos, msg string) {
	panic(&syntax.Error{File: c.u.file, Pos: p, Msg: msg})
}

func (c *compiler) at(p syntax.Pos) {
	if p.Line > 0 {
		c.line, c.col = p.Line, p.Col
	}
}

// ---- emission ----

func effect(op Op, a int) int {
	switch op {
	case OpDup, OpPushNull, OpLoadConst, OpLoadLocal, OpLoadCell, OpLoadFree, OpLoadGlobal,
		OpLoadMethod, OpForIter, OpImport, OpImportFrom:
		return 1
	case OpDup2, OpLoadLocal2:
		return 2
	case OpPop, OpStoreLocal, OpStoreCell, OpStoreFree, OpStoreGlobal, OpStoreName, OpDelAttr, OpBinary, OpInplace,
		OpCompare, OpSubscr, OpJumpIfFalse, OpJumpIfTrue, OpJumpIfFalseOrPop, OpJumpIfTrueOrPop, OpListAppend, OpSetAdd,
		OpListExtend, OpSetUpdate, OpDictUpdate, OpKwMerge, OpReturn, OpReraise, OpMatchExc, OpImportStar:
		return -1
	case OpStoreAttr, OpDelSubscr, OpCompareJF, OpDictPut, OpMatchClass:
		return -2
	case OpMatchKey:
		return -1
	case OpStoreSubscr:
		return -3
	case OpBuildSlice, OpBuildList, OpBuildTuple, OpBuildSet, OpBuildString:
		return 1 - a
	case OpBuildDict:
		return 1 - 2*a
	case OpUnpackSeq:
		return a - 1
	case OpUnpackEx:
		return a>>8 + a&255
	case OpCall:
		return -a - 1
	case OpCallKw:
		return -a - 2
	case OpCallEx:
		return -2 - a
	case OpRaise:
		return -a
	case OpAssertFail:
		return -a
	case OpFormat:
		return -(a >> 8)
	case OpMatchRest:
		return -a
	case OpSuper:
		return -1
	}
	return 0
}

func (c *compiler) emit(op Op, a int) int {
	if n := len(c.c.Ins); n > c.barrier {
		prev := c.c.Ins[n-1]
		po, pa := Op(prev&255), int(prev>>8)
		merged := true
		switch {
		case op == OpLoadLocal && po == OpLoadLocal && a < 4096 && pa < 4096:
			c.c.Ins[n-1] = uint32(OpLoadLocal2) | uint32(pa<<12|a)<<8
		case op == OpBinary && po == OpLoadConst && pa < 1<<16:
			c.c.Ins[n-1] = uint32(OpBinaryConst) | uint32(pa<<8|a)<<8
		case op == OpJumpIfFalse && po == OpCompare:
			c.c.Ins[n-1] = uint32(OpCompareJF) | uint32(pa<<19)<<8
		default:
			merged = false
		}
		if merged {
			c.adjust(effect(op, a))
			c.c.Lines[n-1], c.c.Cols[n-1] = c.line, c.col
			return n - 1
		}
	}
	if a < 0 || a >= 1<<24 || len(c.c.Ins) >= MaxCode {
		c.fail(syntax.Pos{Line: c.line, Col: 1}, "code block too large")
	}
	if c.u.total++; c.u.total > maxTotal {
		c.fail(syntax.Pos{Line: c.line, Col: 1}, "program too large")
	}
	c.c.Ins = append(c.c.Ins, uint32(op)|uint32(a)<<8)
	c.c.Lines = append(c.c.Lines, c.line)
	c.c.Cols = append(c.c.Cols, c.col)
	c.adjust(effect(op, a))
	return len(c.c.Ins) - 1
}

func (c *compiler) adjust(d int) {
	c.depth += d
	if c.depth > c.c.MaxStack {
		c.c.MaxStack = c.depth
	}
	if c.depth < 0 {
		panic("compile: negative stack depth")
	}
}

func (c *compiler) jump(op Op, l *label) {
	i := c.emit(op, 0)
	l.depth = c.depth
	switch op {
	case OpForIter:
		l.depth = c.depth - 2
	case OpJumpIfFalseOrPop, OpJumpIfTrueOrPop:
		l.depth = c.depth + 1
	}
	if l.pc >= 0 {
		c.patch(i, l.pc)
	} else {
		l.refs = append(l.refs, i)
	}
}

func (c *compiler) patch(i, pc int) { c.c.Ins[i] |= uint32(pc) << 8 }

func newLabel() *label { return &label{pc: -1, depth: -1} }

// mark places a label; the stack depth is taken from the jumps leading here.
func (c *compiler) mark(l *label) {
	l.pc = len(c.c.Ins)
	c.barrier = l.pc
	if l.depth >= 0 {
		c.depth = l.depth
	}
	for _, r := range l.refs {
		c.patch(r, l.pc)
	}
	l.refs = nil
}

func (c *compiler) konst(v any) int {
	key := v
	switch x := v.(type) {
	case float64:
		key = [2]uint64{1, math.Float64bits(x)}
	case nil, bool, int64, string, syntax.Ellipsis:
	default:
		c.c.Consts = append(c.c.Consts, v)
		return len(c.c.Consts) - 1
	}
	if i, ok := c.constIx[key]; ok {
		return i
	}
	i := len(c.c.Consts)
	c.c.Consts = append(c.c.Consts, v)
	c.constIx[key] = i
	return i
}

func (c *compiler) load(v any) { c.emit(OpLoadConst, c.konst(v)) }

func (c *compiler) name(n string) int {
	if i, ok := c.nameIx[n]; ok {
		return i
	}
	i := len(c.c.Names)
	c.c.Names = append(c.c.Names, n)
	c.nameIx[n] = i
	return i
}

func (c *compiler) attr(n string) int { return c.name(mangle(c.s.class, n)) }

func (c *compiler) returnNone() {
	c.load(nil)
	c.emit(OpReturn, 0)
}

type access uint8

const (
	acLoad access = iota
	acStore
	acDel
)

func (c *compiler) variable(n string, ac access) {
	n = mangle(c.s.class, n)
	sy := c.s.find(n)
	class := c.s.kind == scClass && !c.s.frame.global[n] && (sy == nil || sy.frame != c.s.frame)
	if class {
		if _, nl := c.s.frame.nonlocal[n]; nl {
			class = false
		}
	}
	if class {
		switch ac {
		case acStore:
			c.emit(OpStoreName, c.name(n))
			return
		case acDel:
			c.emit(OpDelName, c.name(n))
			return
		}
		c.emit(OpLoadName, c.name(n))
		c.barrier = len(c.c.Ins)
	}
	pick := func(l, s, d Op) Op { return [...]Op{l, s, d}[ac] }
	switch {
	case sy == nil:
		c.emit(pick(OpLoadGlobal, OpStoreGlobal, OpDelGlobal), c.u.global(n))
	case sy.frame != c.s.frame:
		c.emit(pick(OpLoadFree, OpStoreFree, OpDelFree), c.s.frame.freeIdx[sy])
	case sy.cell:
		c.emit(pick(OpLoadCell, OpStoreCell, OpDelCell), sy.slot)
	default:
		c.emit(pick(OpLoadLocal, OpStoreLocal, OpDelLocal), sy.slot)
	}
	c.barrier = max(c.barrier, b2i(class)*len(c.c.Ins))
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ---- blocks ----

func (c *compiler) push(b *block) *block {
	b.depth = c.depth
	b.start = len(c.c.Ins)
	b.ex = len(c.inExcept)
	c.blocks = append(c.blocks, b)
	return b
}

// pop closes a block and registers its handler ranges.
func (c *compiler) pop(b *block) {
	c.blocks = c.blocks[:len(c.blocks)-1]
	b.close(len(c.c.Ins))
}

func (b *block) close(pc int) {
	if pc > b.start {
		b.ranges = append(b.ranges, [2]int{b.start, pc})
	}
	b.start = pc
}

// handler starts the exception handler of b; the exception is on the stack.
func (c *compiler) handler(b *block) {
	pc := len(c.c.Ins)
	c.barrier = pc
	for _, r := range b.ranges {
		c.c.Exc = append(c.c.Exc, ExcEntry{int32(r[0]), int32(r[1]), int32(pc), int32(b.depth)})
	}
	c.depth = b.depth
	c.adjust(1)
}

// unwind runs the cleanup code of all blocks from the innermost down to
// index stop (exclusive of blocks below it).
func (c *compiler) unwind(stop int) {
	saved := c.blocks
	ex := c.inExcept
	for i := len(saved) - 1; i >= stop; i-- {
		b := saved[i]
		b.close(len(c.c.Ins))
		c.blocks = saved[:i:i]
		c.inExcept = ex[:b.ex:b.ex]
		switch b.kind {
		case blName:
			c.unbind(b.name)
		case blFinally:
			c.stmts(b.final)
		case blWith:
			c.emit(OpWithExit, b.slot)
		}
	}
	c.blocks = saved
	c.inExcept = ex
}

func (c *compiler) reopen(stop int) {
	for _, b := range c.blocks[stop:] {
		b.start = len(c.c.Ins)
	}
	c.barrier = len(c.c.Ins)
}

// ---- statements ----

func (c *compiler) stmts(b []syntax.Stmt) {
	for _, s := range b {
		c.stmt(s)
	}
}

// count counts a place, see syntax.Places.
func (c *compiler) count(node any, i int) {
	if at, ok := c.u.places[node]; ok {
		c.emit(OpCount, at+i)
	}
}

func (c *compiler) stmt(s syntax.Stmt) {
	c.at(s.Position())
	c.count(s, 0)
	switch s := s.(type) {
	case *syntax.ExprStmt:
		if _, ok := s.X.(*syntax.Const); ok {
			return
		}
		c.expr(s.X)
		c.emit(OpPop, 0)
	case *syntax.Assign:
		if len(s.Targets) == 1 && c.parallelAssign(s.Targets[0], s.Val) {
			return
		}
		c.expr(s.Val)
		for i, t := range s.Targets {
			if i < len(s.Targets)-1 {
				c.emit(OpDup, 0)
			}
			c.store(t)
		}
	case *syntax.AugAssign:
		c.augAssign(s)
	case *syntax.AnnAssign:
		if s.Val != nil {
			c.expr(s.Val)
			c.store(s.Target)
		}
		if n, ok := s.Target.(*syntax.Name); ok && c.s.kind == scClass {
			c.emit(OpAnnot, c.konst(Tuple{mangle(c.s.class, n.ID), s.AnnText}))
		}
	case *syntax.Return:
		if s.X != nil {
			c.expr(s.X)
		} else {
			c.load(nil)
		}
		tmp := -1
		for _, b := range c.blocks {
			if b.kind == blFinally && tmp < 0 {
				// The finally block may leave through break or continue, so
				// the result must not stay on the stack.
				tmp = c.s.temp()
				c.emit(OpStoreLocal, tmp)
			}
		}
		c.unwind(0)
		if tmp >= 0 {
			c.emit(OpLoadLocal, tmp)
		}
		c.emit(OpReturn, 0)
		c.reopen(0)
	case *syntax.Raise:
		n := 0
		d := c.depth
		if s.X != nil {
			c.expr(s.X)
			n = 1
			if s.Cause != nil {
				c.expr(s.Cause)
				n = 2
			}
		} else if k := len(c.inExcept); k > 0 {
			c.emit(OpLoadLocal, c.inExcept[k-1])
			c.emit(OpReraise, 0)
			c.depth = d
			return
		}
		c.emit(OpRaise, n)
		c.depth = d
	case *syntax.Del:
		for _, t := range s.Targets {
			c.del(t)
		}
	case *syntax.Break, *syntax.Continue:
		_, isBrk := s.(*syntax.Break)
		i := len(c.blocks) - 1
		for c.blocks[i].kind > blFor {
			i--
		}
		b := c.blocks[i]
		d := c.depth
		c.unwind(i + 1)
		if isBrk {
			if b.kind == blFor {
				c.emit(OpPop, 0)
			}
			c.jump(OpJump, b.brk)
		} else {
			c.jump(OpJump, b.cont)
		}
		c.depth = d
		c.reopen(i + 1)
	case *syntax.Import:
		for _, n := range s.Names {
			c.at(n.Pos)
			c.emit(OpImport, c.name(n.Name)<<1|b2i(n.As != ""))
			c.variable(importTarget(n), acStore)
		}
	case *syntax.ImportFrom:
		mod := c.u.resolveRelative(c, s)
		c.emit(OpImport, c.name(mod)<<1|1)
		for _, n := range s.Names {
			if n.Name == "*" {
				c.emit(OpImportStar, 0)
				return
			}
			c.emit(OpImportFrom, c.name(n.Name))
			c.variable(aliasName(n), acStore)
		}
		c.emit(OpPop, 0)
	case *syntax.If:
		els, end := newLabel(), newLabel()
		c.cond(s.Cond, els)
		c.stmts(s.Body)
		if len(s.Else) > 0 {
			c.jump(OpJump, end)
			c.mark(els)
			c.stmts(s.Else)
			c.mark(end)
		} else {
			c.mark(els)
		}
	case *syntax.While:
		top, els, end := newLabel(), newLabel(), newLabel()
		b := c.push(&block{kind: blLoop, brk: end, cont: top})
		c.mark(top)
		if k, ok := s.Cond.(*syntax.Const); !ok || k.Val != true {
			c.cond(s.Cond, els)
		}
		c.stmts(s.Body)
		c.at(s.Pos)
		c.jump(OpJump, top)
		c.pop(b)
		c.mark(els)
		c.stmts(s.Else)
		c.mark(end)
	case *syntax.For:
		c.expr(s.Iter)
		c.emit(OpGetIter, 0)
		top, els, end := newLabel(), newLabel(), newLabel()
		b := c.push(&block{kind: blFor, brk: end, cont: top})
		c.mark(top)
		c.at(s.Pos)
		c.jump(OpForIter, els)
		c.store(s.Target)
		c.stmts(s.Body)
		c.at(s.Pos)
		c.jump(OpJump, top)
		c.pop(b)
		c.mark(els)
		c.stmts(s.Else)
		c.mark(end)
	case *syntax.Try:
		c.try(s)
	case *syntax.With:
		c.with(s.Items, s.Body)
	case *syntax.FunctionDef:
		c.decorators(s.Decorators)
		c.function(s, s.Name, s.Args, func(fc *compiler) {
			fc.stmts(fc.docstring(s.Body))
			fc.returnNone()
		})
		for range s.Decorators {
			c.emit(OpCall, 1)
		}
		c.variable(s.Name, acStore)
	case *syntax.ClassDef:
		c.class(s)
	case *syntax.Assert:
		ok := newLabel()
		c.expr(s.Cond)
		c.jump(OpJumpIfTrue, ok)
		if s.Msg != nil {
			c.expr(s.Msg)
		}
		c.emit(OpAssertFail, b2i(s.Msg != nil))
		c.mark(ok)
	case *syntax.Match:
		c.match(s)
	case *syntax.TypeAlias:
		c.load(nil)
		c.variable(s.Name, acStore)
	}
}

func (u *unit) resolveRelative(c *compiler, s *syntax.ImportFrom) string {
	if s.Level == 0 {
		return s.Module
	}
	parts := strings.Split(u.name, ".")
	drop := s.Level
	if u.pkg {
		drop--
	}
	if u.name == "__main__" || drop > len(parts) || drop == len(parts) && s.Module == "" {
		c.fail(s.Pos, "attempted relative import with no known parent package")
	}
	parts = parts[:len(parts)-drop]
	if s.Module != "" {
		parts = append(parts, s.Module)
	}
	return strings.Join(parts, ".")
}

// parallelAssign compiles "a, b = x, y" without building a tuple.
func (c *compiler) parallelAssign(t, v syntax.Expr) bool {
	tt, ok1 := t.(*syntax.Tuple)
	vt, ok2 := v.(*syntax.Tuple)
	if !ok1 || !ok2 || len(tt.Elts) != len(vt.Elts) || len(tt.Elts) < 2 || len(tt.Elts) > 4 {
		return false
	}
	seen := map[string]bool{}
	for i, e := range tt.Elts {
		n, ok := e.(*syntax.Name)
		if !ok || seen[n.ID] {
			return false
		}
		seen[n.ID] = true
		if _, st := vt.Elts[i].(*syntax.Starred); st {
			return false
		}
	}
	for _, e := range vt.Elts {
		c.expr(e)
	}
	for i := len(tt.Elts) - 1; i >= 0; i-- {
		c.store(tt.Elts[i])
	}
	return true
}

func (c *compiler) store(t syntax.Expr) {
	switch t := t.(type) {
	case *syntax.Name:
		c.variable(t.ID, acStore)
	case *syntax.Attribute:
		c.expr(t.X)
		c.at(t.Pos)
		c.emit(OpStoreAttr, c.attr(t.Name))
	case *syntax.Subscript:
		c.expr(t.X)
		c.expr(t.Idx)
		c.at(t.Pos)
		c.emit(OpStoreSubscr, 0)
	case *syntax.Tuple:
		c.unpack(t.Elts)
	case *syntax.List:
		c.unpack(t.Elts)
	case *syntax.Starred:
		c.store(t.X)
	}
}

func (c *compiler) unpack(el []syntax.Expr) {
	star := -1
	for i, e := range el {
		if _, ok := e.(*syntax.Starred); ok {
			star = i
		}
	}
	if star >= 0 {
		if star > 255 || len(el)-star-1 > 255 {
			c.fail(el[0].Position(), "too many targets in starred assignment")
		}
		c.emit(OpUnpackEx, star<<8|(len(el)-star-1))
	} else {
		c.emit(OpUnpackSeq, len(el))
	}
	for _, e := range el {
		c.store(e)
	}
}

func (c *compiler) del(t syntax.Expr) {
	c.at(t.Position())
	switch t := t.(type) {
	case *syntax.Name:
		c.variable(t.ID, acDel)
	case *syntax.Attribute:
		c.expr(t.X)
		c.emit(OpDelAttr, c.attr(t.Name))
	case *syntax.Subscript:
		c.expr(t.X)
		c.expr(t.Idx)
		c.emit(OpDelSubscr, 0)
	case *syntax.Tuple:
		for _, e := range t.Elts {
			c.del(e)
		}
	case *syntax.List:
		for _, e := range t.Elts {
			c.del(e)
		}
	}
}

func (c *compiler) augAssign(s *syntax.AugAssign) {
	switch t := s.Target.(type) {
	case *syntax.Name:
		c.variable(t.ID, acLoad)
		c.expr(s.Val)
		c.at(s.Pos)
		c.emit(OpInplace, int(s.Op))
		c.variable(t.ID, acStore)
	case *syntax.Attribute:
		c.expr(t.X)
		c.emit(OpDup, 0)
		c.emit(OpLoadAttr, c.attr(t.Name))
		c.expr(s.Val)
		c.at(s.Pos)
		c.emit(OpInplace, int(s.Op))
		c.emit(OpSwap, 0)
		c.emit(OpStoreAttr, c.attr(t.Name))
	case *syntax.Subscript:
		c.expr(t.X)
		c.expr(t.Idx)
		c.emit(OpDup2, 0)
		c.emit(OpSubscr, 0)
		c.expr(s.Val)
		c.at(s.Pos)
		c.emit(OpInplace, int(s.Op))
		c.emit(OpRot3, 0)
		c.emit(OpStoreSubscr, 0)
	}
}

// handled records that the exception in slot is being handled since start.
func (c *compiler) handled(start, slot int) {
	if pc := len(c.c.Ins); pc > start {
		c.c.Handled = append(c.c.Handled, Handled{int32(start), int32(pc), int32(slot)})
	}
}

func (c *compiler) try(s *syntax.Try) {
	if len(s.Finally) > 0 {
		end := newLabel()
		b := c.push(&block{kind: blFinally, final: s.Finally})
		if len(s.Handlers) > 0 {
			c.tryExcept(s)
		} else {
			c.stmts(s.Body)
		}
		c.pop(b)
		d := c.depth
		c.stmts(s.Finally)
		c.jump(OpJump, end)
		c.handler(b)
		e := c.s.temp()
		c.emit(OpStoreLocal, e)
		c.inExcept = append(c.inExcept, e)
		fstart := len(c.c.Ins)
		c.stmts(s.Finally)
		c.handled(fstart, e)
		c.inExcept = c.inExcept[:len(c.inExcept)-1]
		c.emit(OpLoadLocal, e)
		c.emit(OpReraise, 0)
		c.depth = d
		c.mark(end)
		return
	}
	c.tryExcept(s)
}

func (c *compiler) tryExcept(s *syntax.Try) {
	end := newLabel()
	b := c.push(&block{kind: blExcept})
	c.stmts(s.Body)
	c.pop(b)
	d := c.depth
	c.stmts(s.Else)
	c.jump(OpJump, end)
	c.handler(b)
	e := c.s.temp()
	c.emit(OpStoreLocal, e)
	c.inExcept = append(c.inExcept, e)
	caught := false
	hstart := len(c.c.Ins)
	for _, h := range s.Handlers {
		next := newLabel()
		c.at(h.Pos)
		if h.Type != nil {
			c.emit(OpLoadLocal, e)
			c.expr(h.Type)
			c.emit(OpMatchExc, 0)
			c.jump(OpJumpIfFalse, next)
		} else {
			caught = true
		}
		if h.Name != "" {
			c.emit(OpLoadLocal, e)
			c.variable(h.Name, acStore)
		}
		if h.Name != "" {
			c.push(&block{kind: blName, name: h.Name})
		}
		c.stmts(h.Body)
		if h.Name != "" {
			c.blocks = c.blocks[:len(c.blocks)-1]
			c.unbind(h.Name)
		}
		c.emit(OpClearLocal, e)
		c.jump(OpJump, end)
		c.mark(next)
		c.depth = d
	}
	c.handled(hstart, e)
	c.inExcept = c.inExcept[:len(c.inExcept)-1]
	if !caught {
		c.emit(OpLoadLocal, e)
		c.emit(OpReraise, 0)
	}
	c.depth = d
	c.mark(end)
}

// unbind removes the exception name at the end of a handler.
func (c *compiler) unbind(name string) {
	c.load(nil)
	c.variable(name, acStore)
	c.variable(name, acDel)
}

func (c *compiler) with(items []syntax.WithItem, body []syntax.Stmt) {
	if len(items) == 0 {
		c.stmts(body)
		return
	}
	it := items[0]
	slot := c.s.temp()
	c.expr(it.X)
	c.emit(OpWithEnter, slot)
	d := c.depth - 1
	b := c.push(&block{kind: blWith, slot: slot})
	b.depth = d
	if it.Target != nil {
		c.store(it.Target)
	} else {
		c.emit(OpPop, 0)
	}
	c.with(items[1:], body)
	c.pop(b)
	end := newLabel()
	c.emit(OpWithExit, slot)
	c.jump(OpJump, end)
	c.handler(b)
	e := c.s.temp()
	c.emit(OpDup, 0)
	c.emit(OpStoreLocal, e)
	c.emit(OpWithExc, slot)
	c.jump(OpJumpIfTrue, end)
	c.emit(OpLoadLocal, e)
	c.emit(OpReraise, 0)
	c.depth = d
	c.mark(end)
}

func (c *compiler) decorators(ds []syntax.Expr) {
	for _, d := range ds {
		c.expr(d)
		c.emit(OpPushNull, 0)
	}
}

func (c *compiler) qualify(name string) string {
	switch c.c.Kind {
	case KindModule:
		return name
	case KindClass:
		return c.qual + "." + name
	}
	return c.qual + ".<locals>." + name
}

func (c *compiler) function(node any, name string, ar *syntax.Args, body func(*compiler)) {
	for _, x := range ar.Params {
		if x.Default != nil {
			c.expr(x.Default)
		}
	}
	s := c.u.an.scopes[node]
	kind := KindFunction
	if s.yields {
		kind = KindGenerator
	}
	fc := c.u.newCompiler(s, name, kind, node.(syntax.Node).Position())
	fc.qual = c.qualify(name)
	fc.c.Qual = fc.qual
	k := fc.c
	k.NPos, k.NPosOnly, k.NKwOnly = len(ar.Params), ar.PosOnly, len(ar.KwOnly)
	k.VarArgs, k.KwArgs = ar.Vararg != nil, ar.Kwarg != nil
	for _, x := range ar.Params {
		if x.Default != nil {
			k.NDefaults++
		}
	}
	for _, x := range ar.KwOnly {
		k.KwDefaults = k.KwDefaults || x.Default != nil
	}
	pops := k.NDefaults
	if k.KwDefaults {
		pops += k.NKwOnly
		for _, x := range ar.KwOnly {
			if x.Default != nil {
				c.expr(x.Default)
			} else {
				c.emit(OpPushNull, 0)
			}
		}
	}
	body(fc)
	c.emit(OpMakeFunction, c.konst(fc.finish()))
	c.adjust(1 - pops)
}

func (c *compiler) class(s *syntax.ClassDef) {
	c.decorators(s.Decorators)
	d := c.depth
	desc := Tuple{s.Name, int64(len(s.Bases))}
	for _, b := range s.Bases {
		if _, ok := b.(*syntax.Starred); ok {
			c.fail(b.Position(), "starred base classes are not supported")
		}
		c.expr(b)
	}
	for _, k := range s.Kw {
		if k.Name == "" {
			c.fail(s.Pos, "** in class definition is not supported")
		}
		if k.Name == "metaclass" {
			if n, ok := k.Val.(*syntax.Name); ok && n.ID == "ABCMeta" {
				continue
			}
			c.fail(s.Pos, "metaclasses are not supported")
		}
		desc = append(desc, k.Name)
		c.expr(k.Val)
	}
	cs := c.u.an.scopes[s]
	fc := c.u.newCompiler(cs, s.Name, KindClass, s.Pos)
	fc.qual = c.qualify(s.Name)
	fc.c.Qual = fc.qual
	if cs.syms["__class__"].cell {
		fc.c.ClassCell = int32(cs.syms["__class__"].slot)
	}
	fc.stmts(fc.docstring(s.Body))
	fc.returnNone()
	c.at(s.Pos)
	c.emit(OpMakeFunction, c.konst(fc.finish()))
	c.adjust(1)
	c.emit(OpBuildClass, c.konst(desc))
	c.depth = d + 1
	for range s.Decorators {
		c.emit(OpCall, 1)
	}
	c.variable(s.Name, acStore)
}

// ---- match ----

type capture struct {
	name string
	slot int
}

func (c *compiler) match(s *syntax.Match) {
	c.expr(s.Subject)
	subj := c.s.temp()
	c.emit(OpStoreLocal, subj)
	end := newLabel()
	for _, k := range s.Cases {
		c.at(k.Pos)
		next := newLabel()
		var caps []capture
		c.pattern(k.Pat, subj, next, &caps)
		for _, cp := range caps {
			c.emit(OpLoadLocal, cp.slot)
			c.variable(cp.name, acStore)
		}
		if k.Guard != nil {
			c.cond(k.Guard, next)
		}
		c.stmts(k.Body)
		c.jump(OpJump, end)
		c.mark(next)
	}
	c.mark(end)
	c.emit(OpClearLocal, subj)
}

func (c *compiler) capture(caps *[]capture, p syntax.Pos, name string, slot int) {
	if name == "" {
		return
	}
	for _, x := range *caps {
		if x.name == name {
			c.fail(p, "multiple assignments to name '"+name+"' in pattern")
		}
	}
	*caps = append(*caps, capture{name, slot})
}

func (c *compiler) pattern(p syntax.Pattern, subj int, fail *label, caps *[]capture) {
	c.at(p.Position())
	switch p := p.(type) {
	case *syntax.PatValue:
		c.emit(OpLoadLocal, subj)
		c.expr(p.X)
		op := syntax.Eq
		if k, ok := p.X.(*syntax.Const); ok {
			if _, b := k.Val.(bool); b || k.Val == nil {
				op = syntax.Is
			}
		}
		c.emit(OpCompare, int(op))
		c.jump(OpJumpIfFalse, fail)
	case *syntax.PatCapture:
		c.capture(caps, p.Pos, p.Name, subj)
	case *syntax.PatAs:
		c.pattern(p.P, subj, fail, caps)
		c.capture(caps, p.Pos, p.Name, subj)
	case *syntax.PatOr:
		ok := newLabel()
		var first []capture
		for i, a := range p.Alts {
			next := newLabel()
			var mine []capture
			c.pattern(a, subj, next, &mine)
			if i == 0 {
				first = make([]capture, len(mine))
				for j, m := range mine {
					first[j] = capture{m.name, c.s.temp()}
				}
			}
			if len(mine) != len(first) {
				c.fail(p.Pos, "alternative patterns bind different names")
			}
			for _, m := range mine {
				slot := -1
				for _, f := range first {
					if f.name == m.name {
						slot = f.slot
					}
				}
				if slot < 0 {
					c.fail(p.Pos, "alternative patterns bind different names")
				}
				c.emit(OpLoadLocal, m.slot)
				c.emit(OpStoreLocal, slot)
			}
			c.jump(OpJump, ok)
			c.mark(next)
		}
		c.jump(OpJump, fail)
		c.mark(ok)
		for _, f := range first {
			c.capture(caps, p.Pos, f.name, f.slot)
		}
	case *syntax.PatSeq:
		star := -1
		for i, e := range p.Elts {
			if _, ok := e.(*syntax.PatStar); ok {
				star = i
			}
		}
		n := len(p.Elts)
		c.emit(OpLoadLocal, subj)
		if star >= 0 {
			c.emit(OpMatchSeq, (n-1)<<1|1)
		} else {
			c.emit(OpMatchSeq, n<<1)
		}
		c.jump(OpJumpIfFalse, fail)
		if n == 0 {
			return
		}
		c.emit(OpLoadLocal, subj)
		if star >= 0 {
			if star > 255 || n-star-1 > 255 {
				c.fail(p.Pos, "pattern too large")
			}
			c.emit(OpUnpackEx, star<<8|(n-star-1))
		} else {
			c.emit(OpUnpackSeq, n)
		}
		slots := make([]int, n)
		for i := range slots {
			slots[i] = c.s.temp()
			c.emit(OpStoreLocal, slots[i])
		}
		for i, e := range p.Elts {
			if st, ok := e.(*syntax.PatStar); ok {
				c.capture(caps, st.Pos, st.Name, slots[i])
			} else {
				c.pattern(e, slots[i], fail, caps)
			}
		}
	case *syntax.PatMap:
		c.emit(OpLoadLocal, subj)
		c.emit(OpMatchMap, 0)
		c.jump(OpJumpIfFalse, fail)
		for i, k := range p.Keys {
			v := c.s.temp()
			c.emit(OpLoadLocal, subj)
			c.expr(k)
			c.emit(OpMatchKey, v)
			c.jump(OpJumpIfFalse, fail)
			c.pattern(p.Vals[i], v, fail, caps)
		}
		if p.Rest != "" {
			r := c.s.temp()
			c.emit(OpLoadLocal, subj)
			for _, k := range p.Keys {
				c.expr(k)
			}
			c.emit(OpMatchRest, len(p.Keys))
			c.emit(OpStoreLocal, r)
			c.capture(caps, p.Pos, p.Rest, r)
		}
	case *syntax.PatClass:
		t := c.s.temp()
		c.emit(OpLoadLocal, subj)
		c.expr(p.Cls)
		desc := Tuple{int64(len(p.Args))}
		for _, k := range p.KwName {
			desc = append(desc, k)
		}
		c.load(desc)
		c.emit(OpMatchClass, t)
		c.jump(OpJumpIfFalse, fail)
		for i, e := range append(append([]syntax.Pattern{}, p.Args...), p.KwPat...) {
			v := c.s.temp()
			c.emit(OpLoadLocal, t)
			c.load(int64(i))
			c.emit(OpSubscr, 0)
			c.emit(OpStoreLocal, v)
			c.pattern(e, v, fail, caps)
		}
	}
}

// ---- expressions ----

// cond jumps to els when x is false and falls through otherwise.
func (c *compiler) cond(x syntax.Expr, els *label) {
	switch x := x.(type) {
	case *syntax.UnaryOp:
		if x.Op == syntax.Not {
			c.expr(x.X)
			c.jump(OpJumpIfTrue, els)
			return
		}
	case *syntax.BoolOp:
		if x.And {
			for _, v := range x.Vals {
				c.cond(v, els)
			}
			return
		}
		yes := newLabel()
		for _, v := range x.Vals[:len(x.Vals)-1] {
			c.expr(v)
			c.jump(OpJumpIfTrue, yes)
		}
		c.cond(x.Vals[len(x.Vals)-1], els)
		c.mark(yes)
		return
	}
	c.expr(x)
	c.jump(OpJumpIfFalse, els)
}

func (c *compiler) exprs(xs []syntax.Expr) {
	for _, x := range xs {
		c.expr(x)
	}
}

func hasStar(xs []syntax.Expr) bool {
	for _, x := range xs {
		if _, ok := x.(*syntax.Starred); ok {
			return true
		}
	}
	return false
}

// maxInline is the number of elements a literal may keep on the stack.
const maxInline = 200

// listOf builds a list on the stack from elements that may be starred.
func (c *compiler) listOf(xs []syntax.Expr) {
	n := 0
	for n < len(xs) && n < maxInline {
		if _, ok := xs[n].(*syntax.Starred); ok {
			break
		}
		c.expr(xs[n])
		n++
	}
	c.emit(OpBuildList, n)
	for _, x := range xs[n:] {
		if s, ok := x.(*syntax.Starred); ok {
			c.expr(s.X)
			c.emit(OpListExtend, 0)
		} else {
			c.expr(x)
			c.emit(OpListAppend, 0)
		}
	}
}

func (c *compiler) expr(x syntax.Expr) {
	p := x.Position()
	c.at(p)
	switch x := x.(type) {
	case *syntax.Const:
		c.load(x.Val)
	case *syntax.Name:
		c.variable(x.ID, acLoad)
	case *syntax.JoinedStr:
		if len(x.Parts) > maxInline {
			c.expr(&syntax.JoinedStr{Pos: x.Pos, Parts: x.Parts[:maxInline]})
			c.expr(&syntax.JoinedStr{Pos: x.Pos, Parts: x.Parts[maxInline:]})
			c.emit(OpBuildString, 2)
			return
		}
		for _, e := range x.Parts {
			c.expr(e)
		}
		c.emit(OpBuildString, len(x.Parts))
	case *syntax.FormattedValue:
		c.expr(x.X)
		if x.Spec != nil {
			c.expr(x.Spec)
		}
		c.emit(OpFormat, int(x.Conv)|b2i(x.Spec != nil)<<8)
	case *syntax.BinOp:
		c.expr(x.L)
		c.expr(x.R)
		c.at(p)
		c.emit(OpBinary, int(x.Op))
	case *syntax.UnaryOp:
		c.expr(x.X)
		c.emit(OpUnary, int(x.Op))
	case *syntax.BoolOp:
		end := newLabel()
		op := OpJumpIfTrueOrPop
		if x.And {
			op = OpJumpIfFalseOrPop
		}
		for i, v := range x.Vals {
			c.expr(v)
			if i < len(x.Vals)-1 {
				c.jump(op, end)
			}
		}
		c.mark(end)
	case *syntax.Compare:
		c.expr(x.L)
		if len(x.Ops) == 1 {
			c.expr(x.Rest[0])
			c.at(p)
			c.emit(OpCompare, int(x.Ops[0]))
			return
		}
		clean, end := newLabel(), newLabel()
		for i, op := range x.Ops {
			c.expr(x.Rest[i])
			if i < len(x.Ops)-1 {
				c.emit(OpDup, 0)
				c.emit(OpRot3, 0)
				c.emit(OpCompare, int(op))
				c.jump(OpJumpIfFalseOrPop, clean)
			} else {
				c.emit(OpCompare, int(op))
			}
		}
		c.jump(OpJump, end)
		c.mark(clean)
		c.emit(OpSwap, 0)
		c.emit(OpPop, 0)
		c.mark(end)
	case *syntax.Call:
		c.call(x)
	case *syntax.Attribute:
		c.expr(x.X)
		c.at(p)
		c.emit(OpLoadAttr, c.attr(x.Name))
	case *syntax.Subscript:
		c.expr(x.X)
		c.expr(x.Idx)
		c.at(p)
		c.emit(OpSubscr, 0)
	case *syntax.Slice:
		for _, e := range []syntax.Expr{x.Lo, x.Hi, x.Step} {
			if e == nil {
				c.load(nil)
			} else {
				c.expr(e)
			}
		}
		c.emit(OpBuildSlice, 3)
	case *syntax.List:
		c.listOf(x.Elts)
	case *syntax.Tuple:
		if t, ok := constTuple(x); ok {
			c.load(t)
			return
		}
		if hasStar(x.Elts) || len(x.Elts) > maxInline {
			c.listOf(x.Elts)
			c.emit(OpListToTuple, 0)
			return
		}
		c.exprs(x.Elts)
		c.emit(OpBuildTuple, len(x.Elts))
	case *syntax.Set:
		if hasStar(x.Elts) || len(x.Elts) > maxInline {
			c.emit(OpBuildSet, 0)
			for _, e := range x.Elts {
				if s, ok := e.(*syntax.Starred); ok {
					c.expr(s.X)
					c.emit(OpSetUpdate, 0)
				} else {
					c.expr(e)
					c.emit(OpSetAdd, 0)
				}
			}
			return
		}
		c.exprs(x.Elts)
		c.emit(OpBuildSet, len(x.Elts))
	case *syntax.Dict:
		// Build in chunks to bound the stack for large literals.
		plain := len(x.Keys) <= maxInline
		for _, k := range x.Keys {
			plain = plain && k != nil
		}
		if plain {
			for i, k := range x.Keys {
				c.expr(k)
				c.expr(x.Vals[i])
			}
			c.emit(OpBuildDict, len(x.Keys))
			return
		}
		c.emit(OpBuildDict, 0)
		for i, k := range x.Keys {
			if k == nil {
				c.expr(x.Vals[i])
				c.emit(OpDictUpdate, 0)
			} else {
				c.expr(k)
				c.expr(x.Vals[i])
				c.emit(OpDictPut, 0)
			}
		}
	case *syntax.Comp:
		c.comp(x)
	case *syntax.Lambda:
		c.function(x, "<lambda>", x.Args, func(fc *compiler) {
			fc.expr(x.Body)
			fc.emit(OpReturn, 0)
		})
	case *syntax.IfExp:
		els, end := newLabel(), newLabel()
		c.cond(x.Cond, els)
		c.expr(x.Then)
		c.jump(OpJump, end)
		c.mark(els)
		c.expr(x.Else)
		c.mark(end)
	case *syntax.NamedExpr:
		c.expr(x.Val)
		c.emit(OpDup, 0)
		c.variable(x.Target.ID, acStore)
	case *syntax.Yield:
		if x.X != nil {
			c.expr(x.X)
		} else {
			c.load(nil)
		}
		if x.From {
			c.emit(OpGetIter, 1)
			c.load(nil)
			c.emit(OpYieldFrom, 0) // [iter, sent] -> [result]
			c.adjust(-1)
		} else {
			c.emit(OpYield, 0)
		}
		c.barrier = len(c.c.Ins)
	case *syntax.Starred:
		c.fail(p, "can't use starred expression here")
	}
}

func constTuple(x *syntax.Tuple) (Tuple, bool) {
	t := make(Tuple, 0, len(x.Elts))
	for _, e := range x.Elts {
		switch e := e.(type) {
		case *syntax.Const:
			t = append(t, e.Val)
		case *syntax.Tuple:
			s, ok := constTuple(e)
			if !ok {
				return nil, false
			}
			t = append(t, s)
		default:
			return nil, false
		}
	}
	return t, true
}

func (c *compiler) call(x *syntax.Call) {
	if isSuper(x) && c.s.frame.kind == scFunc && c.s.find("__class__") != nil && c.c.NPos > 0 && c.s.frame.names[0] != ".0" {
		c.variable("__class__", acLoad)
		c.variable(c.s.frame.names[0], acLoad)
		c.at(x.Pos)
		c.emit(OpSuper, 0)
		return
	}
	if a, ok := x.Fn.(*syntax.Attribute); ok {
		c.expr(a.X)
		c.at(a.Pos)
		c.emit(OpLoadMethod, c.attr(a.Name))
	} else {
		c.expr(x.Fn)
		c.emit(OpPushNull, 0)
	}
	ex := hasStar(x.Args) || len(x.Args)+len(x.Kw) > maxInline
	for _, k := range x.Kw {
		ex = ex || k.Name == ""
	}
	if ex {
		c.listOf(x.Args)
		if len(x.Kw) > 0 {
			c.emit(OpBuildDict, 0)
			for _, k := range x.Kw {
				if k.Name == "" {
					c.expr(k.Val)
					c.emit(OpKwMerge, 0)
				} else {
					c.load(k.Name)
					c.expr(k.Val)
					c.emit(OpBuildDict, 1)
					c.emit(OpKwMerge, 0)
				}
			}
		}
		c.at(x.Pos)
		c.emit(OpCallEx, b2i(len(x.Kw) > 0))
		return
	}
	c.exprs(x.Args)
	if len(x.Kw) == 0 {
		c.at(x.Pos)
		c.emit(OpCall, len(x.Args))
		return
	}
	names := make(Tuple, len(x.Kw))
	for i, k := range x.Kw {
		names[i] = k.Name
		c.expr(k.Val)
	}
	c.at(x.Pos)
	c.load(names)
	c.emit(OpCallKw, len(x.Args)+len(x.Kw))
}

func (c *compiler) comp(x *syntax.Comp) {
	s := c.u.an.scopes[x]
	if x.Kind == syntax.CompGen {
		fc := c.u.newCompiler(s, "<genexpr>", KindGenerator, x.Pos)
		fc.qual = c.qualify("<genexpr>")
		fc.c.Qual = fc.qual
		fc.c.NPos = 1
		fc.compLoop(x, 0, 0, true)
		fc.returnNone()
		c.emit(OpMakeFunction, c.konst(fc.finish()))
		c.adjust(1)
		c.emit(OpPushNull, 0)
		c.expr(x.Gens[0].Iter)
		c.emit(OpGetIter, 0)
		c.at(x.Pos)
		c.emit(OpCall, 1)
		return
	}
	switch x.Kind {
	case syntax.CompList:
		c.emit(OpBuildList, 0)
	case syntax.CompSet:
		c.emit(OpBuildSet, 0)
	case syntax.CompDict:
		c.emit(OpBuildDict, 0)
	}
	c.expr(x.Gens[0].Iter)
	c.emit(OpGetIter, 0)
	old := c.s
	c.s = s
	c.compLoop(x, 0, 1, false)
	c.s = old
}

func (c *compiler) compLoop(x *syntax.Comp, i, n int, gen bool) {
	if i == len(x.Gens) {
		c.expr(x.Elt)
		if gen {
			c.emit(OpYield, 0)
			c.barrier = len(c.c.Ins)
			c.emit(OpPop, 0)
			return
		}
		switch x.Kind {
		case syntax.CompList:
			c.emit(OpListAppend, n)
		case syntax.CompSet:
			c.emit(OpSetAdd, n)
		case syntax.CompDict:
			c.expr(x.Val)
			c.emit(OpDictPut, n)
		}
		return
	}
	g := x.Gens[i]
	if i > 0 {
		c.expr(g.Iter)
		c.emit(OpGetIter, 0)
		n++
	} else if gen {
		c.emit(OpLoadLocal, 0)
		n++
	}
	top, end := newLabel(), newLabel()
	c.mark(top)
	c.at(g.Target.Position())
	c.jump(OpForIter, end)
	c.count(x, 2*i)
	c.store(g.Target)
	for _, f := range g.Ifs {
		c.cond(f, top)
	}
	c.count(x, 2*i+1)
	c.compLoop(x, i+1, n, gen)
	c.jump(OpJump, top)
	c.mark(end)
}
