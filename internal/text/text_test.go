package text

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mind-vm/gpy/internal/syntax"
)

// dump writes a syntax tree without the positions.
func dump(b *strings.Builder, v reflect.Value) {
	switch v.Kind() {
	case reflect.Interface, reflect.Pointer:
		if v.IsNil() {
			b.WriteString("nil")
			return
		}
		if s, ok := v.Interface().(fmt.Stringer); ok {
			b.WriteString(s.String())
			return
		}
		dump(b, v.Elem())
	case reflect.Struct:
		b.WriteString(v.Type().Name() + "{")
		for i := range v.NumField() {
			if v.Type().Field(i).Name != "Pos" {
				dump(b, v.Field(i))
				b.WriteString(",")
			}
		}
		b.WriteString("}")
	case reflect.Slice:
		b.WriteString("[")
		for i := range v.Len() {
			dump(b, v.Index(i))
			b.WriteString(",")
		}
		b.WriteString("]")
	default:
		fmt.Fprintf(b, "%#v", v.Interface())
	}
}

func tree(x syntax.Expr) string {
	var b strings.Builder
	dump(&b, reflect.ValueOf(x))
	return b.String()
}

// The text of an expression has to mean the same: parsed again it gives the
// same tree. The test data of the interpreter has every kind of expression.
func TestTextIsSource(t *testing.T) {
	files, _ := filepath.Glob("../../testdata/*/*.py")
	more, _ := filepath.Glob("../../testdata/*/*/*.py")
	files = append(files, more...)
	n := 0
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		m, err := syntax.Parse(f, string(src))
		if err != nil {
			continue
		}
		syntax.Walk(m.Body, func(s syntax.Stmt) {
			x, ok := s.(*syntax.ExprStmt)
			var e syntax.Expr
			if ok {
				e = x.X
			} else if a, ok := s.(*syntax.Assign); ok {
				e = a.Val
			} else if i, ok := s.(*syntax.If); ok {
				e = i.Cond
			} else if i, ok := s.(*syntax.Assert); ok {
				e = i.Cond
			} else {
				return
			}
			if strings.Contains(tree(e), "Yield") {
				return // only in functions
			}
			text := Printer{}.Expr(e, Any)
			m, err := syntax.Parse("text", text)
			if err != nil {
				t.Errorf("%s:%d: %s\n%v", f, s.Position().Line, text, err)
				return
			}
			n++
			if got := tree(m.Body[0].(*syntax.ExprStmt).X); got != tree(e) {
				t.Errorf("%s:%d: %s\n got %s\nwant %s", f, s.Position().Line, text, got, tree(e))
			}
			Printer{Words: &German}.Expr(e, Any)
		})
	}
	if n < 400 {
		t.Errorf("only %d expressions compared", n)
	}
}

func TestTextOfExpressions(t *testing.T) {
	for _, src := range []string{
		"-1 ** 2", "(-1) ** 2", "2 ** -1", "2 ** 3 ** 4", "(2 ** 3) ** 4", "a - (b - c)", "a - b - c", "(a, b)[0]", "a[1:2, ::3]", "a[()]", "a[(1,)]", "()", "(1,)",
		"not (a and b) or c", "(a or b) and c", "not a == b", "(not a) == b", "a < b < c", "(a < b) < c", "lambda: 0", "lambda a, /, b=1, *c, d=2, **e: (a, b)", "(lambda x: x)(1)",
		"a if b else c if d else e", "(a if b else c) if d else e", "[x for x in (a if b else c) if (d if e else f)]", "[y for x in z for y in x if y if x]", "{k: v for k, v in d.items()}",
		"f(x for x in y)", "f((x for x in y), 1)", "f(*a, b=1, **c)", "f((y := 1), z=(w := 2))", "{**a, 'b': 1}", "{1, *a}", "[*a, *b]", "(1).real", "1.5.real", "'a'.upper()", "1e300 * 1e300", "1e999", "10 ** 30",
		"f'{a!r:>{w}} {{x}} {b[\"k\"]} {f\"{c}\"}'", "f'{ {1: 2}[1] }'", "f'{(lambda: 1)()}'", "'\\'\\\"\\n\\\\ä\\x00'", "b'\\x00\\'a\"'", "a @ b // c % d", "~a & b | c ^ d << 1 >> 2", "...", "a is not None", "a not in b",
	} {
		m, err := syntax.Parse("t", src)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		want := m.Body[0].(*syntax.ExprStmt).X
		text := Printer{}.Expr(want, Any)
		if m, err = syntax.Parse("t", text); err != nil {
			t.Errorf("%s: %s: %v", src, text, err)
		} else if got := m.Body[0].(*syntax.ExprStmt).X; tree(got) != tree(want) {
			t.Errorf("%s became %s", src, text)
		}
	}
}
