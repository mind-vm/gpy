package syntax

import (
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
