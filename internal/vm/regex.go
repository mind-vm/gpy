package vm

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A backtracking regular expression engine with Python's syntax and
// semantics. Every step counts against the budget of the run, so patterns
// with catastrophic backtracking hit the limits instead of hanging.

const (
	reI = 2
	reM = 8
	reS = 16
	reU = 32
	reX = 64
	reA = 256
)

type reOp uint8

const (
	rChar  reOp = iota
	rAny        // any but newline
	rAll        // any
	rSet        // character class
	rSplit      // try x, then y
	rJmp        // x
	rSave       // slot x
	rBOL        // ^ multiline
	rBOS        // \A or ^
	rEOL        // $ multiline
	rEOS        // \Z
	rEOSNL      // $ at end or before final newline
	rWordB
	rNotWordB
	rRepeat // single character item, x..y times
	rLook   // lookaround or atomic group
	rBackref
	rMark  // remember position in register x
	rCheck // leave the loop to y if no progress since mark x
	rCond  // jump to x if group y did not match
	rMatch
)

type reInst struct {
	op    reOp
	x, y  int
	r     rune
	neg   bool // class, look
	greed bool
	fold  bool
	ascii bool
	set   *reSet
	sub   *reProg
	back  int      // lookbehind width, -1 for lookahead, -2 for atomic
	mask  asciiSet // characters matched by a single character item
	// Filters by the next character, nil if anything may follow: for the
	// branches of a split, and for what comes after a repeat.
	fx, fy *reFirst
}

// asciiSet is a set of characters below 128.
type asciiSet [2]uint64

func (a *asciiSet) has(c byte) bool { return a[c>>6&1]>>(c&63)&1 != 0 }
func (a *asciiSet) add(c byte)      { a[c>>6&1] |= 1 << (c & 63) }

// reFirst is the set of characters that can start a match.
type reFirst struct {
	asciiSet
	other bool // characters from 128
}

func (f *reFirst) allows(s string, pos, end int) bool {
	if f == nil {
		return true
	}
	if pos >= end {
		return false
	}
	if c := s[pos]; c < 128 {
		return f.has(c)
	}
	return f.other
}

type reSet struct {
	ranges []rune // pairs
	class  []byte // d D w W s S
}

type reProg struct {
	ins    []reInst
	ngroup int
	nreg   int
	names  map[string]int
	order  []string
	prefix string // literal every match starts with
	first  *reFirst
	start  bool    // can only match at the start of the text
	run    *reInst // see runItem
}

// firstOf returns the characters with which a match continuing at pc can
// start, or nil if unknown or if more than limit instructions would have to
// be examined.
func (p *reProg) firstOf(pc, limit int) *reFirst {
	f := &reFirst{}
	seen := map[int]bool{}
	var walk func(pc int) bool
	walk = func(pc int) bool {
		for {
			if seen[pc] {
				return true
			}
			if len(seen) == limit {
				return false
			}
			seen[pc] = true
			in := &p.ins[pc]
			switch in.op {
			case rChar, rAny, rAll, rSet:
				f.addItem(in)
				return true
			case rRepeat:
				f.addItem(&in.sub.ins[0])
				if in.x > 0 {
					return true
				}
				pc++
			case rSplit, rCond:
				other := in.y
				if in.op == rCond {
					other = pc + 1
				}
				if !walk(in.x) {
					return false
				}
				pc = other
			case rJmp:
				pc = in.x
			case rLook:
				if in.back == -2 {
					return false
				}
				pc++
			case rBackref, rMatch:
				return false
			case rCheck:
				if !walk(in.y) {
					return false
				}
				pc++
			default: // zero width
				pc++
			}
		}
	}
	if !walk(pc) {
		return nil
	}
	return f
}

func (f *reFirst) addItem(in *reInst) {
	f.asciiSet[0] |= in.mask[0]
	f.asciiSet[1] |= in.mask[1]
	f.other = f.other || in.op != rChar || in.r >= 128 || in.fold
}

// optimize adds the filters to a finished program.
func (p *reProg) optimize() {
	for i := range p.ins {
		switch in := &p.ins[i]; in.op {
		case rSplit:
			in.fx, in.fy = p.firstOf(in.x, 16), p.firstOf(in.y, 16)
		case rRepeat:
			in.fx = p.firstOf(i+1, 16)
		}
	}
}

// runItem returns the item of a leading unbounded repeat such as \w+. If a
// search fails at the start of a run of such characters, it also fails at
// all other positions of the run: they offer nothing but a subset of the
// same continuations. That only holds if nothing depends on where a group
// started.
func (p *reProg) runItem() *reInst {
	if p.dependsOnGroups() {
		return nil
	}
	i := 0
	for p.ins[i].op == rSave {
		i++
	}
	if in := &p.ins[i]; in.op == rRepeat && in.x <= 1 && in.y < 0 {
		return &in.sub.ins[0]
	}
	return nil
}

func (p *reProg) dependsOnGroups() bool {
	for i := range p.ins {
		in := &p.ins[i]
		if in.op == rBackref || in.op == rCond || in.op == rLook && in.sub.dependsOnGroups() {
			return true
		}
	}
	return false
}

// subPrefix marks the program of a lookaround or atomic group.
const subPrefix = "\xff"

type reError struct {
	msg string
	pos int
}

func (e *reError) Error() string { return fmt.Sprintf("%s at position %d", e.msg, e.pos) }

type reParser struct {
	src   []rune
	i     int
	flags int
	p     *reProg
	regs  int
	depth int
	open  map[int]bool
}

const maxReInst = 20000

func compileRe(src string, flags int) (p *reProg, outFlags int, err error) {
	ps := &reParser{src: []rune(src), flags: flags, p: &reProg{names: map[string]int{}}, open: map[int]bool{}}
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(*reError); ok {
				p, err = nil, e
				return
			}
			panic(r)
		}
	}()
	n := ps.alt()
	if ps.i < len(ps.src) {
		ps.fail("unbalanced parenthesis", ps.i)
	}
	ps.emitNode(n)
	ps.emit(reInst{op: rMatch})
	ps.p.nreg = ps.regs
	if ps.flags&reI == 0 {
		var b strings.Builder
		for _, in := range ps.p.ins {
			if in.op == rSave {
				continue
			}
			if in.op != rChar || in.fold {
				break
			}
			b.WriteRune(in.r)
		}
		ps.p.prefix = b.String()
	}
	ps.p.optimize()
	ps.p.first = ps.p.firstOf(0, maxReInst)
	ps.p.run = ps.p.runItem()
	for _, in := range ps.p.ins {
		if in.op != rSave {
			ps.p.start = in.op == rBOS
			break
		}
	}
	return ps.p, ps.flags, nil
}

func (p *reParser) fail(msg string, pos int) { panic(&reError{msg, pos}) }

// syntax tree

type reKind uint8

const (
	nEmpty reKind = iota
	nInst
	nCat
	nAlt
	nRep
	nGroup
	nLook
	nCond
)

type reNode struct {
	kind       reKind
	in         reInst
	subs       []*reNode
	min, max   int // max -1: unbounded
	lazy, poss bool
	group      int
	neg        bool
	back       bool
	atomic     bool
}

func (p *reParser) more() bool { return p.i < len(p.src) }
func (p *reParser) peek() rune {
	if p.i < len(p.src) {
		return p.src[p.i]
	}
	return -1
}

func (p *reParser) alt() *reNode {
	if p.depth++; p.depth > 100 {
		p.fail("pattern nested too deeply", p.i)
	}
	defer func() { p.depth-- }()
	n := &reNode{kind: nAlt, subs: []*reNode{p.cat()}}
	for p.peek() == '|' {
		p.i++
		n.subs = append(n.subs, p.cat())
	}
	if len(n.subs) == 1 {
		return n.subs[0]
	}
	return n
}

func (p *reParser) cat() *reNode {
	n := &reNode{kind: nCat}
	for p.more() {
		c := p.peek()
		if c == '|' || c == ')' {
			break
		}
		if p.flags&reX != 0 {
			if unicode.IsSpace(c) {
				p.i++
				continue
			}
			if c == '#' {
				for p.more() && p.peek() != '\n' {
					p.i++
				}
				continue
			}
		}
		st := p.i
		a := p.atom()
		if a == nil {
			continue
		}
		n.subs = append(n.subs, p.quant(a, st))
	}
	return n
}

func (p *reParser) quant(a *reNode, st int) *reNode {
	for {
		at := p.i
		lo, hi := 0, -1
		switch p.peek() {
		case '*':
		case '+':
			lo = 1
		case '?':
			hi = 1
		case '{':
			j := p.i + 1
			num := func() (int, bool) {
				k := j
				for j < len(p.src) && p.src[j] >= '0' && p.src[j] <= '9' {
					j++
				}
				if k == j {
					return 0, false
				}
				v, err := strconv.Atoi(string(p.src[k:j]))
				if err != nil || v > 1<<30 {
					p.fail("the repetition number is too large", k)
				}
				return v, true
			}
			a1, ok1 := num()
			b1, ok2 := a1, ok1
			if j < len(p.src) && p.src[j] == ',' {
				j++
				b1, ok2 = num()
				if !ok2 {
					b1 = -1
				}
			} else if !ok1 {
				return a
			}
			if j >= len(p.src) || p.src[j] != '}' {
				return a
			}
			if b1 >= 0 && b1 < a1 {
				p.fail("min repeat greater than max repeat", p.i+1)
			}
			lo, hi = a1, b1
			p.i = j
		default:
			return a
		}
		p.i++
		if a.kind == nRep {
			p.fail("multiple repeat", at)
		}
		if a.kind == nInst && (a.in.op >= rBOL && a.in.op <= rNotWordB) || a.kind == nEmpty {
			p.fail("nothing to repeat", at)
		}
		r := &reNode{kind: nRep, subs: []*reNode{a}, min: lo, max: hi}
		if p.peek() == '?' {
			r.lazy = true
			p.i++
		} else if p.peek() == '+' {
			r.poss = true
			p.i++
		}
		a = r
		_ = st
	}
}

func (p *reParser) inst(in reInst) *reNode {
	in.fold = p.flags&reI != 0
	in.ascii = p.flags&reA != 0
	if in.op <= rSet {
		if in.op == rChar && !in.fold {
			if in.r < 128 {
				in.mask.add(byte(in.r))
			}
		} else {
			for c := range byte(128) {
				if in.slowMatch(rune(c)) {
					in.mask.add(c)
				}
			}
		}
	}
	return &reNode{kind: nInst, in: in}
}

func (p *reParser) name(end rune) string {
	st := p.i
	for p.more() && p.peek() != end {
		p.i++
	}
	if !p.more() {
		p.fail("missing "+string(end)+", unterminated name", st)
	}
	s := string(p.src[st:p.i])
	p.i++
	if s == "" {
		p.fail("missing group name", st)
	}
	if !isIdent(s) && !(s[0] >= '0' && s[0] <= '9') {
		p.fail("bad character in group name "+quoteStr(s), st)
	}
	return s
}

func (p *reParser) atom() *reNode {
	st := p.i
	c := p.src[p.i]
	p.i++
	switch c {
	case '.':
		if p.flags&reS != 0 {
			return p.inst(reInst{op: rAll})
		}
		return p.inst(reInst{op: rAny})
	case '^':
		if p.flags&reM != 0 {
			return p.inst(reInst{op: rBOL})
		}
		return p.inst(reInst{op: rBOS})
	case '$':
		if p.flags&reM != 0 {
			return p.inst(reInst{op: rEOL})
		}
		return p.inst(reInst{op: rEOSNL})
	case '*', '+', '?':
		p.fail("nothing to repeat", st)
	case '[':
		return p.class(st)
	case '\\':
		return p.escape(st)
	case '(':
		return p.group(st)
	}
	return p.inst(reInst{op: rChar, r: c})
}

func (p *reParser) group(st int) *reNode {
	close := func() {
		if p.peek() != ')' {
			p.fail("missing ), unterminated subpattern", st)
		}
		p.i++
	}
	capture := func(name string) *reNode {
		p.p.ngroup++
		if p.p.ngroup > 1000 {
			p.fail("too many groups", st)
		}
		g := p.p.ngroup
		if name != "" {
			if old, ok := p.p.names[name]; ok {
				p.fail(fmt.Sprintf("redefinition of group name %s as group %d; was group %d", quoteStr(name), g, old), st+4)
			}
			p.p.names[name] = g
			p.p.order = append(p.p.order, name)
		}
		p.open[g] = true
		fl := p.flags
		n := &reNode{kind: nGroup, group: g, subs: []*reNode{p.alt()}}
		p.flags = fl
		delete(p.open, g)
		close()
		return n
	}
	if p.peek() != '?' {
		return capture("")
	}
	p.i++
	if !p.more() {
		p.fail("unexpected end of pattern", p.i)
	}
	c := p.src[p.i]
	p.i++
	body := func() *reNode {
		fl := p.flags
		n := p.alt()
		p.flags = fl
		close()
		return n
	}
	switch c {
	case ':':
		return &reNode{kind: nCat, subs: []*reNode{body()}}
	case '>':
		return &reNode{kind: nLook, atomic: true, subs: []*reNode{body()}}
	case '=', '!':
		return &reNode{kind: nLook, neg: c == '!', subs: []*reNode{body()}}
	case '#':
		for p.more() && p.peek() != ')' {
			p.i++
		}
		if !p.more() {
			p.fail("missing ), unterminated comment", st)
		}
		p.i++
		return nil
	case '<':
		if d := p.peek(); d == '=' || d == '!' {
			p.i++
			return &reNode{kind: nLook, back: true, neg: d == '!', subs: []*reNode{body()}}
		}
		p.fail("unknown extension ?<"+string(p.peek()), st+1)
	case 'P':
		switch p.peek() {
		case '<':
			p.i++
			return capture(p.name('>'))
		case '=':
			p.i++
			at := p.i
			n := p.name(')')
			g, ok := p.p.names[n]
			if !ok {
				p.fail("unknown group name "+quoteStr(n), at)
			}
			if p.open[g] {
				p.fail("cannot refer to an open group", at)
			}
			return p.inst(reInst{op: rBackref, x: g})
		}
		p.fail("unknown extension ?P"+string(p.peek()), st+1)
	case '(':
		at := p.i
		n := p.name(')')
		g, ok := p.p.names[n]
		if !ok {
			v, err := strconv.Atoi(n)
			if err != nil {
				p.fail("unknown group name "+quoteStr(n), at)
			}
			g = v
		}
		if g < 1 || g > p.p.ngroup {
			p.fail(fmt.Sprintf("invalid group reference %d", g), at)
		}
		yes := p.cat()
		no := &reNode{kind: nEmpty}
		if p.peek() == '|' {
			p.i++
			no = p.cat()
			if p.peek() == '|' {
				p.fail("conditional backref with more than two branches", p.i)
			}
		}
		close()
		return &reNode{kind: nCond, group: g, subs: []*reNode{yes, no}}
	}
	// inline flags
	on, off, neg := 0, 0, false
	p.i--
	for p.more() {
		c := p.src[p.i]
		p.i++
		f := map[rune]int{'i': reI, 'm': reM, 's': reS, 'x': reX, 'a': reA, 'u': reU, 'L': 4}[c]
		switch {
		case f != 0 && neg:
			off |= f
		case f != 0:
			on |= f
		case c == '-' && !neg:
			neg = true
		case c == ')' && !neg:
			if st != 0 {
				p.fail("global flags not at the start of the expression", st)
			}
			p.flags |= on
			return nil
		case c == ':':
			old := p.flags
			p.flags = p.flags&^off | on
			n := p.alt()
			p.flags = old
			close()
			return &reNode{kind: nCat, subs: []*reNode{n}}
		default:
			p.fail("unknown extension ?"+string(c), st+1)
		}
	}
	p.fail("missing -, : or )", p.i)
	return nil
}

func (p *reParser) hex(n, st int) rune {
	if p.i+n > len(p.src) {
		p.fail("incomplete escape "+string(p.src[st:]), st)
	}
	v, err := strconv.ParseUint(string(p.src[p.i:p.i+n]), 16, 32)
	if err != nil {
		p.fail("incomplete escape "+string(p.src[st:p.i]), st)
	}
	p.i += n
	return rune(v)
}

// simpleEsc handles escapes valid inside and outside classes.
func (p *reParser) simpleEsc(c rune, st int) (rune, bool) {
	switch c {
	case 'n':
		return '\n', true
	case 't':
		return '\t', true
	case 'r':
		return '\r', true
	case 'f':
		return '\f', true
	case 'v':
		return '\v', true
	case 'a':
		return 7, true
	case 'x':
		return p.hex(2, st), true
	case 'u':
		return p.hex(4, st), true
	case 'U':
		return p.hex(8, st), true
	}
	return 0, false
}

func (p *reParser) escape(st int) *reNode {
	if !p.more() {
		p.fail("bad escape (end of pattern)", st)
	}
	c := p.src[p.i]
	p.i++
	switch c {
	case 'd', 'D', 'w', 'W', 's', 'S':
		return p.inst(reInst{op: rSet, set: &reSet{class: []byte{byte(c)}}})
	case 'b':
		return p.inst(reInst{op: rWordB})
	case 'B':
		return p.inst(reInst{op: rNotWordB})
	case 'A':
		return p.inst(reInst{op: rBOS})
	case 'Z', 'z':
		return p.inst(reInst{op: rEOS})
	}
	if r, ok := p.simpleEsc(c, st); ok {
		return p.inst(reInst{op: rChar, r: r})
	}
	if c == '0' {
		v := rune(0)
		for n := 0; n < 2 && p.peek() >= '0' && p.peek() <= '7'; n++ {
			v = v*8 + p.peek() - '0'
			p.i++
		}
		return p.inst(reInst{op: rChar, r: v})
	}
	if c >= '1' && c <= '9' {
		g := int(c - '0')
		if d := p.peek(); d >= '0' && d <= '9' {
			g = g*10 + int(d-'0')
			p.i++
		}
		if g > p.p.ngroup {
			p.fail(fmt.Sprintf("invalid group reference %d", g), st+1)
		}
		if p.open[g] {
			p.fail("cannot refer to an open group", st)
		}
		return p.inst(reInst{op: rBackref, x: g})
	}
	if c < 128 && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
		p.fail("bad escape \\"+string(c), st)
	}
	return p.inst(reInst{op: rChar, r: c})
}

func (p *reParser) class(st int) *reNode {
	s := &reSet{}
	neg := false
	if p.peek() == '^' {
		neg = true
		p.i++
	}
	first := true
	for {
		if !p.more() {
			p.fail("unterminated character set", st)
		}
		at := p.i
		c := p.src[p.i]
		p.i++
		if c == ']' && !first {
			break
		}
		first = false
		one := func(c rune, at int) (rune, byte) {
			if c != '\\' {
				return c, 0
			}
			if !p.more() {
				p.fail("bad escape (end of pattern)", at)
			}
			e := p.src[p.i]
			p.i++
			if strings.ContainsRune("dDwWsS", e) {
				return 0, byte(e)
			}
			if e == 'b' {
				return 8, 0
			}
			if r, ok := p.simpleEsc(e, at); ok {
				return r, 0
			}
			if e >= '0' && e <= '7' {
				v := e - '0'
				for n := 0; n < 2 && p.peek() >= '0' && p.peek() <= '7'; n++ {
					v = v*8 + p.peek() - '0'
					p.i++
				}
				return v, 0
			}
			if e < 128 && unicode.IsLetter(e) {
				p.fail("bad escape \\"+string(e), at)
			}
			return e, 0
		}
		lo, cl := one(c, at)
		if p.peek() == '-' && p.i+1 < len(p.src) && p.src[p.i+1] != ']' {
			p.i++
			c2 := p.src[p.i]
			p.i++
			hi, cl2 := one(c2, p.i-1)
			if cl != 0 || cl2 != 0 || hi < lo {
				p.fail("bad character range "+string(p.src[at:p.i]), at)
			}
			s.ranges = append(s.ranges, lo, hi)
			continue
		}
		if cl != 0 {
			s.class = append(s.class, cl)
		} else {
			s.ranges = append(s.ranges, lo, lo)
		}
	}
	return p.inst(reInst{op: rSet, set: s, neg: neg})
}

// ---- code generation ----

func (p *reParser) emit(in reInst) int {
	if len(p.p.ins) >= maxReInst {
		p.fail("pattern too large", 0)
	}
	p.p.ins = append(p.p.ins, in)
	return len(p.p.ins) - 1
}

func (n *reNode) single() bool { return n.kind == nInst && n.in.op <= rSet }

func (n *reNode) unwrap() *reNode {
	for n.kind == nCat && len(n.subs) == 1 {
		n = n.subs[0]
	}
	return n
}

func (p *reParser) emitNode(n *reNode) {
	switch n.kind {
	case nInst:
		p.emit(n.in)
	case nCat:
		for _, s := range n.subs {
			p.emitNode(s)
		}
	case nAlt:
		var ends []int
		for i, s := range n.subs {
			if i == len(n.subs)-1 {
				p.emitNode(s)
				break
			}
			sp := p.emit(reInst{op: rSplit})
			p.p.ins[sp].x = sp + 1
			p.emitNode(s)
			ends = append(ends, p.emit(reInst{op: rJmp}))
			p.p.ins[sp].y = len(p.p.ins)
		}
		for _, e := range ends {
			p.p.ins[e].x = len(p.p.ins)
		}
	case nGroup:
		p.emit(reInst{op: rSave, x: 2 * n.group})
		p.emitNode(n.subs[0])
		p.emit(reInst{op: rSave, x: 2*n.group + 1})
	case nLook:
		back := -1
		if n.atomic {
			back = -2
		}
		if n.back {
			lo, hi := n.subs[0].width()
			if lo != hi {
				p.fail("look-behind requires fixed-width pattern", 0)
			}
			back = lo
		}
		p.emit(reInst{op: rLook, neg: n.neg, back: back, sub: p.subProg(n.subs[0])})
	case nCond:
		c := p.emit(reInst{op: rCond, y: n.group})
		p.emitNode(n.subs[0])
		j := p.emit(reInst{op: rJmp})
		p.p.ins[c].x = len(p.p.ins)
		p.emitNode(n.subs[1])
		p.p.ins[j].x = len(p.p.ins)
	case nRep:
		if n.poss {
			c := *n
			c.poss = false
			p.emit(reInst{op: rLook, back: -2, sub: p.subProg(&c)})
			return
		}
		s := n.subs[0].unwrap()
		if s.single() {
			in := s.in
			p.emit(reInst{op: rRepeat, x: n.min, y: n.max, greed: !n.lazy, sub: &reProg{ins: []reInst{in}}})
			return
		}
		for range n.min {
			p.emitNode(s)
		}
		split := func() int {
			sp := p.emit(reInst{op: rSplit})
			return sp
		}
		set := func(sp, body, end int) {
			if n.lazy {
				p.p.ins[sp].x, p.p.ins[sp].y = end, body
			} else {
				p.p.ins[sp].x, p.p.ins[sp].y = body, end
			}
		}
		if n.max < 0 {
			reg := p.regs
			p.regs++
			sp := split()
			p.emit(reInst{op: rMark, x: reg})
			p.emitNode(s)
			check := p.emit(reInst{op: rCheck, x: reg})
			p.emit(reInst{op: rJmp, x: sp})
			p.p.ins[check].y = len(p.p.ins)
			set(sp, sp+1, len(p.p.ins))
			return
		}
		var sps []int
		for range n.max - n.min {
			sps = append(sps, split())
			p.emitNode(s)
		}
		for _, sp := range sps {
			set(sp, sp+1, len(p.p.ins))
		}
	}
}

func (p *reParser) subProg(n *reNode) *reProg {
	old := p.p.ins
	p.p.ins = nil
	p.emitNode(n)
	p.emit(reInst{op: rMatch})
	sub := &reProg{ins: p.p.ins, prefix: subPrefix}
	sub.optimize()
	p.p.ins = old
	if len(old)+len(sub.ins) > maxReInst {
		p.fail("pattern too large", 0)
	}
	return sub
}

const widthInf = 1 << 40

func (n *reNode) width() (int, int) {
	switch n.kind {
	case nInst:
		if n.in.op <= rSet {
			return 1, 1
		}
		if n.in.op == rBackref {
			return 0, widthInf
		}
	case nCat, nGroup:
		lo, hi := 0, 0
		for _, s := range n.subs {
			a, b := s.width()
			lo, hi = min(lo+a, widthInf), min(hi+b, widthInf)
		}
		return lo, hi
	case nAlt, nCond:
		lo, hi := widthInf, 0
		for _, s := range n.subs {
			a, b := s.width()
			lo, hi = min(lo, a), max(hi, b)
		}
		return lo, hi
	case nRep:
		a, b := n.subs[0].width()
		if n.max < 0 {
			return min(a*n.min, widthInf), widthInf
		}
		return min(a*n.min, widthInf), min(b*n.max, widthInf)
	case nLook:
		if n.atomic {
			return n.subs[0].width()
		}
	}
	return 0, 0
}

// ---- matching ----

func isWord(r rune, ascii bool) bool {
	if r < 128 {
		return r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
	}
	return !ascii && (unicode.IsLetter(r) || unicode.IsNumber(r))
}

func (s *reSet) has(r rune, ascii bool) bool {
	for i := 0; i < len(s.ranges); i += 2 {
		if r >= s.ranges[i] && r <= s.ranges[i+1] {
			return true
		}
	}
	for _, c := range s.class {
		var ok bool
		switch c | 32 {
		case 'd':
			ok = r >= '0' && r <= '9' || r >= 128 && !ascii && unicode.IsDigit(r)
		case 'w':
			ok = isWord(r, ascii)
		case 's':
			if ascii {
				ok = r < 128 && isSpace(r)
			} else {
				ok = isSpace(r)
			}
		}
		if ok == (c >= 'a') {
			return true
		}
	}
	return false
}

func (in *reInst) matches(r rune) bool {
	if r < 128 {
		return in.mask.has(byte(r))
	}
	return in.slowMatch(r)
}

func (in *reInst) slowMatch(r rune) bool {
	switch in.op {
	case rChar:
		return r == in.r || in.fold && in.lower(r) == in.lower(in.r)
	case rAny:
		return r != '\n'
	case rAll:
		return true
	}
	ok := in.set.has(r, in.ascii)
	if !ok && in.fold {
		ok = in.set.has(in.lower(r), in.ascii) || (r < 128 || !in.ascii) && in.set.has(unicode.ToUpper(r), in.ascii)
	}
	return ok != in.neg
}

func (in *reInst) lower(r rune) rune {
	if in.ascii && r >= 128 {
		return r
	}
	return unicode.ToLower(r)
}

type reEntry struct {
	pc   int32 // -1: restore caps[reg]=pos, -2: restore regs[reg]=pos
	reg  int32
	pos  int
	lo   int // for greedy repeats: may give back down to lo
	more int // for lazy repeats: characters that may still be taken
	kind uint8
}

type matcher struct {
	vm   *VM
	s    string
	end  int
	caps []int
	regs []int
	last int
	// stack holds the open alternatives; it is kept between matches.
	stack []reEntry
	// notEmpty rejects an empty match of the whole pattern at this offset.
	notEmpty int
}

func (m *matcher) at(i int) (rune, int) {
	if i >= m.end {
		return -1, 0
	}
	if c := m.s[i]; c < 128 {
		return rune(c), 1
	}
	return utf8.DecodeRuneInString(m.s[i:m.end])
}
func (m *matcher) before(i int) rune {
	if i <= 0 {
		return -1
	}
	if c := m.s[i-1]; c < 128 {
		return rune(c)
	}
	r, _ := utf8.DecodeLastRuneInString(m.s[:i])
	return r
}

// run matches p at pos and returns the end position, or -1.
func (m *matcher) run(p *reProg, pos int, full bool) (int, error) {
	stack := m.stack
	base := len(stack)
	defer func() { m.stack = stack[:base] }()
	push := func(e reEntry) error {
		if len(stack) == cap(stack) && len(stack) >= 1024 {
			n := int64(2 * len(stack) * 48)
			if err := m.vm.reserve(n); err != nil {
				return err
			}
			m.vm.charge(n / 2)
		}
		stack = append(stack, e)
		return nil
	}
	pc := 0
	for {
		if err := m.vm.tick(); err != nil {
			return -1, err
		}
		in := &p.ins[pc]
		ok := true
		switch in.op {
		case rChar, rAny, rAll, rSet:
			r, n := m.at(pos)
			if ok = n > 0 && in.matches(r); ok {
				pos += n
				pc++
			}
		case rSplit:
			if !in.fx.allows(m.s, pos, m.end) {
				pc = in.y
				break
			}
			if !in.fy.allows(m.s, pos, m.end) {
				pc = in.x
				break
			}
			if err := push(reEntry{pc: int32(in.y), pos: pos}); err != nil {
				return -1, err
			}
			pc = in.x
		case rJmp:
			pc = in.x
		case rSave:
			if err := push(reEntry{pc: -1, reg: int32(in.x), pos: m.caps[in.x], lo: m.last}); err != nil {
				return -1, err
			}
			m.caps[in.x] = pos
			if in.x&1 == 1 {
				m.last = in.x / 2
			}
			pc++
		case rBOL:
			ok = pos == 0 || m.s[pos-1] == '\n'
			pc++
		case rBOS:
			ok = pos == 0
			pc++
		case rEOL:
			ok = pos == m.end || m.s[pos] == '\n'
			pc++
		case rEOS:
			ok = pos == m.end
			pc++
		case rEOSNL:
			ok = pos == m.end || pos == m.end-1 && m.s[pos] == '\n'
			pc++
		case rWordB, rNotWordB:
			r, n := m.at(pos)
			a := n > 0 && isWord(r, in.ascii)
			b := pos > 0 && isWord(m.before(pos), in.ascii)
			ok = (a != b) == (in.op == rWordB)
			pc++
		case rBackref:
			a, b := m.caps[2*in.x], m.caps[2*in.x+1]
			if a < 0 || b < 0 {
				ok = false
				break
			}
			g := m.s[a:b]
			m.vm.work(len(g) / 32)
			if len(g) <= m.end-pos && (m.s[pos:pos+len(g)] == g || in.fold && strings.EqualFold(m.s[pos:pos+len(g)], g)) {
				pos += len(g)
				pc++
			} else {
				ok = false
			}
		case rMark:
			if err := push(reEntry{pc: -2, reg: int32(in.x), pos: m.regs[in.x]}); err != nil {
				return -1, err
			}
			m.regs[in.x] = pos
			pc++
		case rCheck:
			if pc++; m.regs[in.x] == pos {
				pc = in.y
			}
		case rCond:
			if m.caps[2*in.y+1] < 0 {
				pc = in.x
			} else {
				pc++
			}
		case rRepeat:
			item := &in.sub.ins[0]
			n, st := 0, pos
			for n < in.x {
				r, w := m.at(pos)
				if w == 0 || !item.matches(r) {
					break
				}
				pos += w
				n++
			}
			if n < in.x {
				m.vm.work(n / 8)
				ok = false
				break
			}
			if in.greed {
				lo := pos
				for in.y < 0 || n < in.y {
					if pos < m.end && m.s[pos] < 128 {
						if !item.mask.has(m.s[pos]) {
							break
						}
						pos++
						n++
						if n&1023 == 0 {
							if err := m.vm.workCheck(128); err != nil {
								return -1, err
							}
						}
						continue
					}
					r, w := m.at(pos)
					if w == 0 || !item.matches(r) {
						break
					}
					pos += w
					n++
					if n&1023 == 0 {
						if err := m.vm.workCheck(128); err != nil {
							return -1, err
						}
					}
				}
				if pos > lo {
					if err := push(reEntry{pc: int32(pc + 1), pos: pos, lo: lo, kind: 1}); err != nil {
						return -1, err
					}
				}
			} else if in.y < 0 || n < in.y {
				more := -1
				if in.y >= 0 {
					more = in.y - n
				}
				if err := push(reEntry{pc: int32(pc), pos: pos, more: more, kind: 2}); err != nil {
					return -1, err
				}
			}
			m.vm.work((pos - st) / 8)
			pc++
		case rLook:
			at := pos
			if in.back >= 0 {
				for range in.back {
					if at <= 0 {
						at = -1
						break
					}
					_, w := utf8.DecodeLastRuneInString(m.s[:at])
					at -= w
				}
			}
			e := -1
			saved, last := append([]int(nil), m.caps...), m.last
			if at >= 0 {
				var err error
				m.stack = stack
				e, err = m.run(in.sub, at, false)
				stack = m.stack
				if err != nil {
					return -1, err
				}
				if in.back >= 0 && e >= 0 && e != pos {
					e = -1
				}
			}
			ok = (e >= 0) != in.neg
			if !ok || in.neg {
				copy(m.caps, saved)
				m.last = last
			} else {
				for i := range saved {
					if saved[i] != m.caps[i] {
						if err := push(reEntry{pc: -1, reg: int32(i), pos: saved[i], lo: last}); err != nil {
							return -1, err
						}
					}
				}
				if in.back == -2 {
					pos = e
				}
			}
			pc++
		case rMatch:
			if pos == m.notEmpty && p.prefix != subPrefix || full && pos != m.end {
				ok = false
				break
			}
			return pos, nil
		}
		if ok {
			continue
		}
		// backtrack
		for {
			n := len(stack) - 1
			if n < base {
				return -1, nil
			}
			e := &stack[n]
			if e.pc == -1 {
				m.caps[e.reg], m.last = e.pos, e.lo
				stack = stack[:n]
				continue
			}
			if e.pc == -2 {
				m.regs[e.reg] = e.pos
				stack = stack[:n]
				continue
			}
			switch e.kind {
			case 1: // give one character back
				next := p.ins[e.pc-1].fx
				at, found := e.pos, false
				for !found && at > e.lo {
					w := 1
					if m.s[at-1] >= 128 {
						_, w = utf8.DecodeLastRuneInString(m.s[:at])
					}
					at -= w
					found = next.allows(m.s, at, m.end)
				}
				if err := m.vm.workCheck((e.pos - at) / 8); err != nil {
					return -1, err
				}
				e.pos = at
				pos, pc = at, int(e.pc)
				if at <= e.lo {
					stack = stack[:n]
				}
				if !found {
					continue
				}
			case 2: // take one more character
				in := &p.ins[e.pc]
				r, w := m.at(e.pos)
				if w == 0 || !in.sub.ins[0].matches(r) {
					stack = stack[:n]
					continue
				}
				e.pos += w
				pos, pc = e.pos, int(e.pc)+1
				if e.more > 0 {
					if e.more--; e.more == 0 {
						stack = stack[:n]
					}
				}
			default:
				pos, pc = e.pos, int(e.pc)
				stack = stack[:n]
			}
			break
		}
	}
}

type reMode uint8

const (
	modeSearch reMode = iota
	modeMatch
	modeFull
)

func (vm *VM) newMatcher(p *Pattern, s string, end int) *matcher {
	return &matcher{vm: vm, s: s, end: end, caps: make([]int, 2*(p.prog.ngroup+1)), regs: make([]int, p.prog.nreg)}
}

// find looks for a match starting at or after pos and leaves it in m.caps.
// notEmptyAt excludes an empty match at that position.
func (m *matcher) find(p *reProg, pos int, mode reMode, notEmptyAt int) (bool, error) {
	vm, s, end := m.vm, m.s, m.end
	for i := pos; i <= end; {
		if mode == modeSearch {
			if p.start && i > 0 {
				return false, nil
			}
			from := i
			if p.prefix != "" {
				j := strings.Index(s[i:end], p.prefix)
				if j < 0 {
					vm.work((end - i) / 64)
					return false, nil
				}
				i += j
			} else if p.first != nil {
				for i < end && !p.first.allows(s, i, end) {
					i++ // the first byte of other characters is never skipped wrongly
				}
				if i == end {
					return false, vm.workCheck((end - from) / 16)
				}
			}
			if err := vm.workCheck((i - from) / 16); err != nil {
				return false, err
			}
		}
		for k := range m.caps {
			m.caps[k] = -1
		}
		m.last = 0
		m.notEmpty = -1
		if i == notEmptyAt {
			m.notEmpty = i
		}
		e, err := m.run(p, i, mode == modeFull)
		if err != nil {
			return false, err
		}
		if e >= 0 {
			m.caps[0], m.caps[1] = i, e
			return true, nil
		}
		if mode != modeSearch || i >= end {
			break
		}
		from := i
		if p.run != nil {
			for {
				r, w := m.at(i)
				if w == 0 || !p.run.matches(r) {
					break
				}
				i += w
			}
			vm.work((i - from) / 8)
		}
		if i == from {
			_, w := m.at(i)
			i += w
		}
	}
	return false, nil
}
