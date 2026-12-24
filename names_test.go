package gpy

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestNames(t *testing.T) {
	for _, c := range []struct {
		src, sets, uses string
		defs            bool
	}{
		{"x = 1\ny = x + z", "x y", "z", false},
		{"import json, os.path as p\nfrom math import sqrt as s", "json p s", "", true},
		{"from math import *\ndef area(r): return pi * r * r * scale", "", "scale", true},
		{"def f(a, *b, c=d, **e):\n  g = a + h\n  return [i for i in g if i in b]", "f", "d h", true},
		{"def f():\n  global n\n  n = 1\nf()", "f n", "", false},
		{"class A(B):\n  x = 1\n  y = x\n  def m(self): return x + self.y", "A", "B x", true},
		{"rows = [r['k'] for r in data if (last := r)]", "last rows", "data", false},
		{"for a, (b, *c) in pairs: print(a)\nwith q as w: pass\ntry: 1\nexcept E as err: pass", "a b c err w", "E pairs q", false},
		{"total += 1", "total", "", false},
		{"del gone", "gone", "", false},
		{"'text'\ndef f(): pass", "f", "", true},
		{"f'{a!r:>{w}}'", "", "a w", false},
		{"match p:\n  case {'k': v, **rest}: pass\n  case Point(x=0): pass", "rest v", "Point p", false},
		{"", "", "", false},
		{"lambda q: q + r", "", "r", false},
	} {
		n, err := Names("cell", c.src)
		if err != nil {
			t.Errorf("%s: %v", c.src, err)
			continue
		}
		sets := strings.Join(n.Sets, " ")
		if strings.Contains(c.src, "import *") {
			if !strings.Contains(sets, "area") || !strings.Contains(sets, "pi") {
				t.Errorf("%s: sets %s", c.src, sets)
			}
			sets = c.sets
		}
		if sets != c.sets || strings.Join(n.Uses, " ") != c.uses || n.Definitions != c.defs {
			t.Errorf("%s:\n got %+v\nwant %s | %s | %v", c.src, n, c.sets, c.uses, c.defs)
		}
	}
	for src, want := range map[string]string{"a = 1\nb = 'ä'; a + (\n  1)  # sum": "2 11", "(a, b)": "1 1", "f(x).y[1]": "1 1", "a = 1": "0 0", "": "0 0"} {
		if n, err := Names("cell", src); err != nil || fmt.Sprint(n.Line, n.Col) != want {
			t.Errorf("%s: %d %d %v", src, n.Line, n.Col, err)
		}
	}
	n, err := Names("cell", "import os.path, json as j\nfrom math import (\n  sqrt,\n  pi as p,\n)\nfrom datetime import *\nx = 1")
	if err != nil || n.Imports["os"] != "os" || n.Imports["j"] != "json" || n.Imports["sqrt"] != "math:sqrt" || n.Imports["p"] != "math:pi" || n.Imports["date"] != "datetime:date" || n.Imports["x"] != "" {
		t.Errorf("%v %v", n.Imports, err)
	}
	var se *SyntaxError
	if _, err := Names("cell", "x ="); !errors.As(err, &se) {
		t.Errorf("got %v", err)
	}
}

func TestMergeVars(t *testing.T) {
	keep := func(src string, vars []byte) (*Result, error) {
		p, err := Compile("s", src, CompileOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return p.Run(t.Context(), RunOptions{Keep: true, Vars: vars})
	}
	must := func(src string, vars []byte) *Result {
		r, err := keep(src, vars)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	a := must("import json\nx = [1, 2]\ny = x\nz = 'z'\ndef f(): pass", nil).Vars
	b := must("from decimal import Decimal\nz = Decimal('1.10')\nbig = ['abc'] * 3\nother = 1", nil).Vars
	m, err := MergeVars(Limits{}, VarsPart{a, []string{"x", "y", "z", "f", "none"}}, VarsPart{b, []string{"z", "big"}})
	if err != nil {
		t.Fatal(err)
	}
	r := must("y.append(3)\n[x, str(z), big, sorted(n for n in globals() if n[0] != '_')]", m)
	if got := fmt.Sprint(r.Value); got != "[[1 2 3] 1.10 [abc abc abc] [big x y z]]" {
		t.Error(got)
	}
	if d := Check("s", "f()", CheckOptions{Vars: m}); len(d) == 0 || !strings.Contains(d[0].Message, "not kept") {
		t.Errorf("the reason for f is lost: %v", d)
	}
	all, err := MergeVars(Limits{}, VarsPart{Vars: a}, VarsPart{})
	if v, _ := DescribeVars(all); err != nil || len(v) != 4 {
		t.Errorf("%v %v", v, err)
	}
	if _, err := MergeVars(Limits{}, VarsPart{Vars: []byte{99}}); !errors.Is(err, ErrVars) {
		t.Errorf("got %v", err)
	}
	// Two parts that fit alone do not exceed the memory limit together.
	c := must("s = 'x' * 3_000_000", nil).Vars
	d := must("u = 'y' * 3_000_000", nil).Vars
	var le *LimitError
	if _, err := MergeVars(Limits{Memory: 4 << 20}, VarsPart{Vars: c}, VarsPart{Vars: d}); !errors.As(err, &le) {
		t.Errorf("got %v", err)
	}
}
