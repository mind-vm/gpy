package flow

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/mind-vm/gpy/internal/syntax"
)

// Words are the words of a diagram in one language.
type Words struct {
	And, Or, Not, In, NotIn string
	None, True, False       string
	Quotes                  [2]string // around texts
	Each                    string    // "for each b in rows"
	While                   string
	Yes, No, Next, Done     string // the ways out of a branch and of a loop
	Forever                 string
	Set                     string // "due is set", for a condition that is only a value
	Try, OK, Error          string
	For, If                 string // "x for x in rows if x > 1"
	Else                    string
	Return, Raise           string
}

// English and German are the words that come with the package.
var (
	English = Words{And: "and", Or: "or", Not: "not", In: "in", NotIn: "not in", None: "empty", True: "yes", False: "no", Quotes: [2]string{"“", "”"},
		Each: "for each", While: "while", Forever: "again and again", For: "for", If: "if", Yes: "yes", No: "no", Next: "each time", Set: "is set", Done: "done", Try: "try", OK: "ok", Error: "error", Else: "otherwise", Return: "result", Raise: "stop with an error"}
	German = Words{And: "und", Or: "oder", Not: "nicht", In: "in", NotIn: "nicht in", None: "leer", True: "ja", False: "nein", Quotes: [2]string{"„", "“"},
		Each: "für jedes", While: "solange", Forever: "immer wieder", For: "für", If: "wenn", Yes: "ja", No: "nein", Next: "je Durchlauf", Set: "ist gesetzt", Done: "fertig", Try: "versuchen", OK: "ohne Fehler", Error: "Fehler", Else: "sonst", Return: "Ergebnis", Raise: "Abbruch mit Fehler"}
)

// printer writes expressions as Python, or in plain words if words is set.
type printer struct {
	words *Words
	item  string // plain: the loop variable whose name is left out
	// names are the variables of the script. A field with such a name keeps
	// the loop variable in front: they are not the same.
	names map[string]bool
	quote byte // in an f-string: the quote for texts
}

// Precedence, weakest first.
const (
	pAny = iota
	pTest
	pOr
	pAnd
	pNot
	pCompare
	pBitOr
	pBitXor
	pBitAnd
	pShift
	pSum
	pTerm
	pUnary
	pPower
	pAtom
)

func opPrec(o syntax.Op) int {
	switch o {
	case syntax.BitOr:
		return pBitOr
	case syntax.BitXor:
		return pBitXor
	case syntax.BitAnd:
		return pBitAnd
	case syntax.LShift, syntax.RShift:
		return pShift
	case syntax.Add, syntax.Sub:
		return pSum
	case syntax.Pow:
		return pPower
	}
	return pTerm
}

func (p printer) list(xs []syntax.Expr) string {
	s := make([]string, len(xs))
	for i, x := range xs {
		s[i] = p.expr(x, pTest)
	}
	return strings.Join(s, ", ")
}

func (p printer) str(s string) string {
	if p.words != nil {
		return p.words.Quotes[0] + s + p.words.Quotes[1]
	}
	q := p.quote
	if q == 0 {
		q = '"'
	}
	return string(q) + escape(s, q) + string(q)
}

func escape(s string, quote byte) string {
	s = strconv.Quote(s)
	s = s[1 : len(s)-1]
	if quote == '\'' {
		s = strings.ReplaceAll(strings.ReplaceAll(s, `\"`, `"`), "'", `\'`)
	}
	return s
}

func (p printer) op(o syntax.Op) string {
	if p.words != nil {
		switch o {
		case syntax.Eq, syntax.Is:
			return "="
		case syntax.Ne, syntax.IsNot:
			return "≠"
		case syntax.Le:
			return "≤"
		case syntax.Ge:
			return "≥"
		case syntax.Mul:
			return "×"
		case syntax.In:
			return p.words.In
		case syntax.NotIn:
			return p.words.NotIn
		case syntax.Not:
			return p.words.Not
		}
	}
	return o.String()
}

func (p printer) word(python, plain string) string {
	if p.words != nil {
		return plain
	}
	return python
}

// field returns the name of a field that is read with a constant key.
func (p printer) field(x, key syntax.Expr) (string, bool) {
	k, ok := key.(*syntax.Const)
	if !ok || p.words == nil {
		return "", false
	}
	s, ok := k.Val.(string)
	if !ok || s == "" {
		return "", false
	}
	if n, ok := x.(*syntax.Name); ok && n.ID == p.item && !p.names[s] {
		return s, true
	}
	return p.expr(x, pAtom) + "." + s, true
}

func (p printer) expr(x syntax.Expr, min int) string {
	s, prec := p.print(x)
	if prec < min {
		return "(" + s + ")"
	}
	return s
}

// condition writes an expression of which only true or false matters.
func (p printer) condition(x syntax.Expr) string {
	s := p.expr(x, pNot)
	switch x.(type) {
	case *syntax.Name, *syntax.Subscript, *syntax.Attribute:
		if p.words != nil {
			s += " " + p.words.Set
		}
	}
	return s
}

func (p printer) print(x syntax.Expr) (string, int) {
	w := p.words
	if w == nil {
		w = &Words{For: "for", If: "if", Else: "else", And: "and", Or: "or", Not: "not", None: "None", True: "True", False: "False"}
	}
	switch x := x.(type) {
	case *syntax.Name:
		return x.ID, pAtom
	case *syntax.Const:
		s, n := p.constant(x.Val, w)
		if s[0] == '-' {
			n = pUnary
		}
		return s, n
	case *syntax.JoinedStr:
		return p.joined(x), pAtom
	case *syntax.BinOp:
		n := opPrec(x.Op)
		if x.Op == syntax.Pow {
			return p.expr(x.L, pAtom) + " ** " + p.expr(x.R, pUnary), n
		}
		return p.expr(x.L, n) + " " + p.op(x.Op) + " " + p.expr(x.R, n+1), n
	case *syntax.UnaryOp:
		if x.Op == syntax.Not {
			return w.Not + " " + p.expr(x.X, pNot), pNot
		}
		return x.Op.String() + p.expr(x.X, pUnary), pUnary
	case *syntax.BoolOp:
		n, word := pOr, w.Or
		if x.And {
			n, word = pAnd, w.And
		}
		s := make([]string, len(x.Vals))
		for i, v := range x.Vals {
			s[i] = p.expr(v, n+1)
		}
		return strings.Join(s, " "+word+" "), n
	case *syntax.Compare:
		s := p.expr(x.L, pBitOr)
		for i, o := range x.Ops {
			s += " " + p.op(o) + " " + p.expr(x.Rest[i], pBitOr)
		}
		return s, pCompare
	case *syntax.Call:
		if a, ok := x.Fn.(*syntax.Attribute); ok && a.Name == "get" && len(x.Args) == 1 && len(x.Kw) == 0 {
			if s, ok := p.field(a.X, x.Args[0]); ok {
				return s, pAtom
			}
		}
		var s []string
		for _, a := range x.Args {
			if g, ok := a.(*syntax.Comp); ok && g.Kind == syntax.CompGen && len(x.Args) == 1 && len(x.Kw) == 0 {
				s = append(s, p.comp(g)) // needs no second parentheses
				continue
			}
			s = append(s, p.expr(a, pTest))
		}
		for _, k := range x.Kw {
			if k.Name == "" {
				s = append(s, "**"+p.expr(k.Val, pBitOr))
			} else {
				s = append(s, k.Name+p.word("=", ": ")+p.expr(k.Val, pTest))
			}
		}
		return p.expr(x.Fn, pAtom) + "(" + strings.Join(s, ", ") + ")", pAtom
	case *syntax.Attribute:
		if c, ok := x.X.(*syntax.Const); ok {
			if _, ok := c.Val.(string); !ok { // 1.real is not Python
				return "(" + p.expr(x.X, pAny) + ")." + x.Name, pAtom
			}
		}
		return p.expr(x.X, pAtom) + "." + x.Name, pAtom
	case *syntax.Subscript:
		if s, ok := p.field(x.X, x.Idx); ok {
			return s, pAtom
		}
		idx := ""
		if t, ok := x.Idx.(*syntax.Tuple); ok && len(t.Elts) > 0 {
			idx = p.elems(t.Elts)
		} else {
			idx = p.expr(x.Idx, pAny)
		}
		return p.expr(x.X, pAtom) + "[" + idx + "]", pAtom
	case *syntax.Slice:
		part := func(x syntax.Expr) string {
			if x == nil {
				return ""
			}
			return p.expr(x, pTest)
		}
		s := part(x.Lo) + ":" + part(x.Hi)
		if x.Step != nil {
			s += ":" + part(x.Step)
		}
		return s, pAtom
	case *syntax.List:
		return "[" + p.list(x.Elts) + "]", pAtom
	case *syntax.Tuple:
		return "(" + p.elems(x.Elts) + ")", pAtom
	case *syntax.Set:
		return "{" + p.list(x.Elts) + "}", pAtom
	case *syntax.Dict:
		s := make([]string, len(x.Vals))
		for i, v := range x.Vals {
			if x.Keys[i] == nil {
				s[i] = "**" + p.expr(v, pBitOr)
			} else {
				s[i] = p.expr(x.Keys[i], pTest) + ": " + p.expr(v, pTest)
			}
		}
		return "{" + strings.Join(s, ", ") + "}", pAtom
	case *syntax.Comp:
		b := [2]string{"(", ")"}
		switch x.Kind {
		case syntax.CompList:
			b = [2]string{"[", "]"}
		case syntax.CompSet, syntax.CompDict:
			b = [2]string{"{", "}"}
		}
		return b[0] + p.comp(x) + b[1], pAtom
	case *syntax.Lambda:
		s := "lambda"
		if a := p.args(x.Args); a != "" {
			s += " " + a
		}
		return s + ": " + p.expr(x.Body, pTest), pTest
	case *syntax.IfExp:
		return p.expr(x.Then, pOr) + " " + w.If + " " + p.expr(x.Cond, pOr) + " " + w.Else + " " + p.expr(x.Else, pTest), pTest
	case *syntax.NamedExpr:
		return "(" + x.Target.ID + " := " + p.expr(x.Val, pTest) + ")", pAtom
	case *syntax.Starred:
		return "*" + p.expr(x.X, pBitOr), pTest
	case *syntax.Yield:
		s := "yield"
		if x.From {
			s += " from"
		}
		if x.X != nil {
			s += " " + p.expr(x.X, pTest)
		}
		return "(" + s + ")", pAtom
	}
	return "...", pAtom
}

func (p printer) elems(xs []syntax.Expr) string {
	s := p.list(xs)
	if len(xs) == 1 {
		s += ","
	}
	return s
}

func (p printer) constant(v any, w *Words) (string, int) {
	switch v := v.(type) {
	case nil:
		return w.None, pAtom
	case bool:
		if v {
			return w.True, pAtom
		}
		return w.False, pAtom
	case string:
		return p.str(v), pAtom
	case []byte:
		var b strings.Builder
		for _, c := range v {
			if c >= ' ' && c < 0x7f && c != '\\' && c != '"' && c != '\'' {
				b.WriteByte(c)
			} else {
				fmt.Fprintf(&b, `\x%02x`, c)
			}
		}
		q := p.quote
		if q == 0 {
			q = '"'
		}
		return "b" + string(q) + b.String() + string(q), pAtom
	case float64:
		s := strconv.FormatFloat(v, 'g', -1, 64)
		if strings.Contains(s, "Inf") {
			s = "1e999"
		} else if !strings.ContainsAny(s, ".e") {
			s += ".0"
		}
		return s, pAtom
	case int64:
		return strconv.FormatInt(v, 10), pAtom
	case *big.Int:
		return v.String(), pAtom
	}
	return "...", pAtom
}

func (p printer) joined(x *syntax.JoinedStr) string {
	if p.words != nil {
		return p.words.Quotes[0] + p.parts(x, 0) + p.words.Quotes[1]
	}
	q := byte('"')
	if p.quote == '"' {
		q = '\''
	}
	return "f" + string(q) + p.parts(x, q) + string(q)
}

func (p printer) parts(x *syntax.JoinedStr, quote byte) string {
	var b strings.Builder
	in := p
	in.quote = '\''
	if quote == '\'' {
		in.quote = '"'
	}
	for _, y := range x.Parts {
		switch y := y.(type) {
		case *syntax.Const:
			s, _ := y.Val.(string)
			if p.words == nil {
				s = strings.NewReplacer("{", "{{", "}", "}}").Replace(escape(s, quote))
			}
			b.WriteString(s)
		case *syntax.FormattedValue:
			s := in.expr(y.X, pTest)
			if strings.HasPrefix(s, "{") {
				s = " " + s
			}
			b.WriteString("{" + s)
			if p.words == nil {
				if y.Conv != 0 {
					b.WriteString("!" + string(y.Conv))
				}
				if j, ok := y.Spec.(*syntax.JoinedStr); ok {
					b.WriteString(":" + p.parts(j, quote))
				}
			}
			b.WriteString("}")
		}
	}
	return b.String()
}

// comp writes a comprehension without its brackets.
func (p printer) comp(x *syntax.Comp) string {
	in := p
	in.item = itemOf(x)
	word := [3]string{" for ", " in ", " if "}
	if p.words != nil {
		word = [3]string{" " + p.words.For + " ", " " + p.words.In + " ", " " + p.words.If + " "}
	}
	s := in.expr(x.Elt, pTest)
	if x.Kind == syntax.CompDict {
		s += ": " + in.expr(x.Val, pTest)
	}
	for i, g := range x.Gens {
		from := in
		if i == 0 {
			from = p
		}
		s += word[0] + p.target(g.Target) + word[1] + from.expr(g.Iter, pOr)
		for _, c := range g.Ifs {
			s += word[2] + in.expr(c, pOr)
		}
	}
	return s
}

// itemOf returns the variable whose fields need no prefix.
func itemOf(x *syntax.Comp) string {
	if len(x.Gens) == 1 {
		return nameOf(x.Gens[0].Target)
	}
	return ""
}

func nameOf(x syntax.Expr) string {
	if n, ok := x.(*syntax.Name); ok {
		return n.ID
	}
	return ""
}

// target writes what is assigned to; a tuple needs no parentheses.
func (p printer) target(x syntax.Expr) string {
	if t, ok := x.(*syntax.Tuple); ok && len(t.Elts) > 0 {
		return p.elems(t.Elts)
	}
	return p.expr(x, pTest)
}

func (p printer) args(a *syntax.Args) string {
	var s []string
	add := func(prefix string, x syntax.Arg) {
		t := prefix + x.Name
		if x.Default != nil {
			t += "=" + p.expr(x.Default, pTest)
		}
		s = append(s, t)
	}
	for i, x := range a.Params {
		add("", x)
		if a.PosOnly > 0 && i == a.PosOnly-1 {
			s = append(s, "/")
		}
	}
	if a.Vararg != nil {
		add("*", *a.Vararg)
	} else if len(a.KwOnly) > 0 {
		s = append(s, "*")
	}
	for _, x := range a.KwOnly {
		add("", x)
	}
	if a.Kwarg != nil {
		add("**", *a.Kwarg)
	}
	return strings.Join(s, ", ")
}

func (p printer) pattern(x syntax.Pattern) string {
	list := func(xs []syntax.Pattern) string {
		s := make([]string, len(xs))
		for i, x := range xs {
			s[i] = p.pattern(x)
		}
		return strings.Join(s, ", ")
	}
	switch x := x.(type) {
	case *syntax.PatValue:
		return p.expr(x.X, pBitOr)
	case *syntax.PatCapture:
		if x.Name == "" {
			return p.word("_", p.wordsElse())
		}
		return x.Name
	case *syntax.PatStar:
		if x.Name == "" {
			return "*_"
		}
		return "*" + x.Name
	case *syntax.PatSeq:
		return "[" + list(x.Elts) + "]"
	case *syntax.PatMap:
		var s []string
		for i, k := range x.Keys {
			s = append(s, p.expr(k, pTest)+": "+p.pattern(x.Vals[i]))
		}
		if x.Rest != "" {
			s = append(s, "**"+x.Rest)
		}
		return "{" + strings.Join(s, ", ") + "}"
	case *syntax.PatClass:
		s := []string{}
		if len(x.Args) > 0 {
			s = append(s, list(x.Args))
		}
		for i, n := range x.KwName {
			s = append(s, n+"="+p.pattern(x.KwPat[i]))
		}
		return p.expr(x.Cls, pAtom) + "(" + strings.Join(s, ", ") + ")"
	case *syntax.PatOr:
		s := make([]string, len(x.Alts))
		for i, a := range x.Alts {
			s[i] = p.pattern(a)
		}
		return strings.Join(s, p.word(" | ", " "+p.wordsOr()+" "))
	case *syntax.PatAs:
		return "(" + p.pattern(x.P) + " as " + x.Name + ")"
	}
	return "..."
}

func (p printer) wordsElse() string {
	if p.words == nil {
		return ""
	}
	return p.words.Else
}

func (p printer) wordsOr() string {
	if p.words == nil {
		return ""
	}
	return p.words.Or
}
