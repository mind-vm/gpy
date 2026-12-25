package syntax

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

func TestErrors(t *testing.T) {
	for src, want := range map[string]string{
		"x = (1":                                "never closed",
		"def f(:\n pass":                        "",
		"async def f(): pass":                   "synchronous",
		"if x:\npass":                           "indented block",
		"return 1":                              "outside function",
		"f(a=1, 2)":                             "positional argument",
		"1 = x":                                 "literal",
		"x = 'abc":                              "unterminated",
		"f'{x'":                                 "expecting '}'",
		strings.Repeat("(", 5000):               "too many",
		strings.Repeat("-", 5000) + "1":         "too many",
		"x=" + strings.Repeat("1+", 5000) + "1": "too long",
	} {
		_, err := Parse("t.py", src)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.40q: got %v, want %q", src, err, want)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add("def f(a, *, b=1, **k):\n  return f'{a!r:>{b}} {k=}'\n")
	f.Add("match x:\n  case {'a': [1, *r], **k} if r: pass\n  case A(b=1) | None as z: pass\n")
	f.Add("with (a as b, c): x[1:2, ::3] = lambda *a: (yield)")
	f.Fuzz(func(t *testing.T, s string) { Parse("f.py", s) })
}

func TestEndsOfArguments(t *testing.T) {
	_, ends, err := ParseEnds("a", "f((a) >= 1 <\n  b, k=(c))")
	if err != nil {
		t.Fatal(err)
	}
	var args, ops []string
	for _, a := range ends.Arg {
		args = append(args, fmt.Sprint(a))
	}
	for _, o := range ends.Op {
		ops = append(ops, fmt.Sprint(o))
	}
	sort.Strings(args)
	if s := fmt.Sprint(args, ops); s != "[[{1 3} {2 4}] [{2 8} {2 11}]] [[{1 7} {1 12}]]" {
		t.Error(s)
	}
}

func TestEnds(t *testing.T) {
	src := "a = f(1)  # x\n\nif g(\"ä\"): b(); c = 1\nelse:\n    h(lambda: i(\n        2),\n      3)\n\ns = \"\"\"x\ny\"\"\"; pass\nu = f'{v(1)}'\n"
	m, ends, err := ParseEnds("a", src)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	Walk(m.Body, func(s Stmt) {
		e := ends.Stmt[s]
		got = append(got, fmt.Sprintf("%T %d:%d", s, e.Line, e.Col))
		if h, ok := ends.Head[s]; ok {
			got = append(got, fmt.Sprintf("head %d:%d", h.Line, h.Col))
		}
		for _, x := range StmtExprs(s) {
			WalkExpr(x, func(x Expr) bool {
				if e, ok := ends.Expr[x]; ok {
					got = append(got, fmt.Sprintf("%T %d:%d", x, e.Line, e.Col))
				}
				return true
			})
		}
	})
	want := "*syntax.Assign 1:9, *syntax.Call 1:9, *syntax.If 7:9, *syntax.Call 3:11, *syntax.ExprStmt 3:16, head 3:12, *syntax.Call 3:16, *syntax.Assign 3:23, " +
		"*syntax.ExprStmt 7:9, head 4:6, *syntax.Call 7:9, *syntax.Lambda 6:11, *syntax.Call 6:11, *syntax.Assign 10:5, *syntax.Pass 10:11, *syntax.Assign 11:14, *syntax.Call 11:12"
	if s := strings.Join(got, ", "); s != want {
		t.Errorf("got  %s\nwant %s", s, want)
	}
}
