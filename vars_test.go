package gpy

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func keepPools(t testing.TB) map[string]*Pool {
	out := map[string]*Pool{}
	for name, iso := range map[string]Isolation{"worker": WorkerProcess, "in process": InProcess} {
		p, err := NewPool(PoolConfig{MaxConcurrent: 2, Isolation: iso})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { p.Close(context.Background()) })
		out[name] = p
	}
	return out
}

func TestKeepTypes(t *testing.T) {
	const first = `
import json, math as m, statistics
from collections import Counter, defaultdict, deque, OrderedDict
from datetime import date, datetime, time, timedelta, timezone
from decimal import Decimal
from math import sqrt
from statistics import median
from zoneinfo import ZoneInfo
flat = [None, True, False, 0, -5, 2**63 - 1, 2**200, -2**70, 1.5, -0.0, float("inf"), "", "a", "äöü", b"", b"\x00\xff", ...  is None]
nested = {"a": [1, (2, 3), {4, 5}], 7: {"x": None}, (1, "k"): 2, 1.5: "f", None: 0, True: "t", date(2026, 1, 2): 3}
frozen = {frozenset({1, 2}): "fs"}
words = Counter("abracadabra")
groups = defaultdict(list, {"x": [1]})
deep = defaultdict(dict)
order = OrderedDict([("b", 1), ("a", 2)])
last = deque([1, 2, 3], maxlen=3)
free = deque("ab")
span = range(10, 0, -3)
d, dt, tm = date(2024, 2, 29), datetime(2026, 12, 24, 20, 15, 3, 123456), time(8, 30, 1, 5)
aware = datetime(2026, 7, 1, 12, tzinfo=ZoneInfo("Europe/Berlin"))
fixed = datetime(2026, 7, 1, tzinfo=timezone(timedelta(hours=-3), "X"))
utc = datetime(1, 1, 1, tzinfo=timezone.utc)
delta = timedelta(days=-1, microseconds=7)
money = [Decimal("1.10"), Decimal("-0"), Decimal("1E+500"), Decimal("NaN"), Decimal("sNaN"), Decimal("-Infinity")]
shared = [1]
alias = shared
from fractions import Fraction
from io import BytesIO
part = [Fraction(1, 3), Fraction(2)]
raw = bytearray(b"ab")
raw2 = raw
buf = BytesIO(b"one\ntwo")
buf.readline()
rows = [shared, shared]
loop = []
loop.append(loop)
self = {}
self["me"] = (1, self)
kind = int
_private = 1
gone = 1
del gone
seen = {n: (type(v).__name__, repr(v)) for n, v in dict(flat=flat, nested=nested, frozen=frozen, words=words, groups=groups, deep=deep, order=order,
    last=last, free=free, span=span, d=d, dt=dt, tm=tm, aware=aware, fixed=fixed, utc=utc, delta=delta, money=money, kind=kind).items()}
`
	const second = `
now = dict(flat=flat, nested=nested, frozen=frozen, words=words, groups=groups, deep=deep, order=order,
    last=last, free=free, span=span, d=d, dt=dt, tm=tm, aware=aware, fixed=fixed, utc=utc, delta=delta, money=money, kind=kind)
for n, v in now.items():
    assert seen[n] == (type(v).__name__, repr(v)), (n, seen[n], repr(v))
assert nested[7] == {"x": None} and nested[(1, "k")] == 2 and type(nested["a"][1]) is tuple
groups["new"].append(2)
deep["k"]["v"] = 1
assert words.most_common(1) == [("a", 5)]
last.append(4)
assert list(last) == [2, 3, 4]
shared.append(2)
assert alias is shared and rows[0] is shared and rows[1] == [1, 2]
assert loop[0] is loop and self["me"][1] is self
assert m.sqrt(16) == sqrt(16) == 4 and median([1, 2, 9]) == 2 and statistics.mean([1, 3]) == 2 and json.dumps([1]) == "[1]"
assert part[0] + part[1] == Fraction(7, 3) and buf.read() == b"two"
raw.append(99)
assert raw2 == b"abc" and type(raw2) is bytearray
assert Counter("aa")["a"] == 2 and kind("5") == 5 and _private == 1
assert aware.astimezone(timezone.utc).hour == 10 and utc.tzinfo is timezone.utc
assert (deque([1], 2).maxlen, free.maxlen) == (2, None)
"ok"
`
	for name, p := range keepPools(t) {
		run := func(src string, vars []byte) *Result {
			res, err := p.Run(context.Background(), Job{Name: "s.py", Source: src, Check: true, RunOptions: RunOptions{Keep: true, Vars: vars}})
			if err != nil {
				var se *ScriptError
				if errors.As(err, &se) {
					t.Fatal(name, se.Format())
				}
				t.Fatal(name, err)
			}
			return res
		}
		a := run(first, nil)
		if b := run("", a.Vars); !bytes.Equal(a.Vars, b.Vars) {
			t.Errorf("%s: an empty script changed the variables", name)
		}
		if b := run(second, a.Vars); b.Value != "ok" {
			t.Errorf("%s: got %v", name, b.Value)
		}
		// The saved variables are not touched by later runs.
		if b := run(second, a.Vars); b.Value != "ok" {
			t.Errorf("%s: got %v", name, b.Value)
		}
		if _, err := p.Run(context.Background(), Job{Name: "s.py", Source: "gone", Check: true, RunOptions: RunOptions{Vars: a.Vars}}); err == nil {
			t.Errorf("%s: a deleted variable came back", name)
		}
	}
}

func TestKeepRules(t *testing.T) {
	h := NewHost()
	if err := h.Func("def customers(n: int) -> list", func(n int) []int { return make([]int, n) }); err != nil {
		t.Fatal(err)
	}
	if err := h.ModuleFunc("shop", "def price() -> int", func() int { return 5 }); err != nil {
		t.Fatal(err)
	}
	type step struct {
		src, out, err string // err: part of the error
		opt           RunOptions
	}
	steps := []step{
		{src: "import shop\nfrom shop import price\nn = 1\ndef helper(): pass\nclass Box: pass\nbox = Box()\ngen = (i for i in [1])"},
		{src: "print(n, shop.price(), price(), len(customers(2)))", out: "1 5 5 2"},
		{src: "helper()", err: "name 'helper' is not defined: it was not kept from the earlier script (function), define it again"},
		{src: "box", err: "(Box)"},
		{src: "Box()", err: "(class)"},
		{src: "gen", err: "(generator)"},
		{src: "def helper(): return 3\nprint(helper())", out: "3"},
		{src: "helper()", err: "(function)"},
		// An exception keeps what was done before it.
		{src: "n += 1\nn = n / 0", err: "ZeroDivisionError"},
		{src: "print(n)", out: "2"},
		// A limit does not: the state of such a script is unknown.
		{src: "n = 50\nwhile True: pass", err: "", opt: RunOptions{Limits: Limits{Steps: 10_000}}},
		{src: "n = )", err: "syntax"},
		{src: "print(n)", out: "2"},
		{src: "n = 60\nraise SystemExit"},
		{src: "print(n)", out: "60"},
		// Inputs win over variables, variables over functions.
		{src: "print(n)", out: "7", opt: RunOptions{Inputs: map[string]any{"n": 7}}},
		{src: "print(n)", out: "7"},
		{src: "customers = [1, 2]"},
		{src: "print(customers[0], len(customers))", out: "1 2"},
		{src: "del customers"},
		{src: "big = 'x' * 100_000\nsmall = 1", opt: RunOptions{Limits: Limits{Exchange: 50_000}}},
		{src: "print(small)", out: "1"},
		{src: "big", err: "(too large)"},
		{src: "a = []\nfor _ in range(1000): a = [a]\nb = [1]"},
		{src: "print(b)", out: "[1]"},
		{src: "len(a)", err: "(nested too deeply)"},
		{src: "t = ([],)\nt[0].append(t)\nu = [1]\nw = u"},
		{src: "print(w is u)", out: "True"},
		{src: "t", err: "(contains itself)"},
	}
	for name, p := range keepPools(t) {
		var vars []byte
		for i, s := range steps {
			o := s.opt
			o.Host, o.Keep, o.Vars = h, true, vars
			res, err := p.Run(context.Background(), Job{Name: "s.py", Source: s.src, Check: true, RunOptions: o})
			var le *LimitError
			if errors.As(err, &le) != (o.Limits.Steps > 0) {
				t.Fatalf("%s %d: %s: %v", name, i, s.src, err)
			}
			if err != nil && le == nil && (s.err == "" || !strings.Contains(err.Error(), s.err)) || err == nil && s.err != "" {
				t.Fatalf("%s %d: %s\n got %v\nwant %q", name, i, s.src, err, s.err)
			}
			if got := strings.TrimSpace(res.Output); got != s.out {
				t.Fatalf("%s %d: %s: got %q, want %q", name, i, s.src, got, s.out)
			}
			vars = res.Vars
		}
	}
}

func TestKeepOffAndBadData(t *testing.T) {
	for name, p := range keepPools(t) {
		run := func(o RunOptions, src string) (*Result, error) {
			return p.Run(context.Background(), Job{Name: "s.py", Source: src, Check: true, RunOptions: o})
		}
		if res, err := run(RunOptions{}, "x = 1"); err != nil || res.Vars != nil {
			t.Errorf("%s: got %v, %v", name, res.Vars, err)
		}
		res, err := run(RunOptions{Keep: true}, "x = [1, 'abc', {2: 3}]")
		if err != nil {
			t.Fatal(err)
		}
		if r, err := run(RunOptions{Vars: res.Vars}, "x = 2"); err != nil || !bytes.Equal(r.Vars, res.Vars) {
			t.Errorf("%s: variables changed without Keep: %v", name, err)
		}
		for i := 1; i < len(res.Vars); i++ {
			if _, err := run(RunOptions{Vars: res.Vars[:i]}, "1"); !errors.Is(err, ErrVars) {
				t.Errorf("%s: cut at %d: %v", name, i, err)
			}
		}
		// The memory limit covers restored variables.
		big, err := run(RunOptions{Keep: true}, "x = [[i] for i in range(100_000)]")
		if err != nil {
			t.Fatal(err)
		}
		_, err = run(RunOptions{Vars: big.Vars, Limits: Limits{Memory: 1 << 20}}, "1")
		var le *LimitError
		if !errors.As(err, &le) || le.Kind != "memory" {
			t.Errorf("%s: got %v, want a memory limit", name, err)
		}
	}
}

func FuzzVars(f *testing.F) {
	p, err := Compile("s.py", "import math\nfrom collections import Counter, defaultdict, deque\nfrom datetime import *\nfrom decimal import Decimal\na = [1, 'xyz', (2, 'xyz'), {3}, frozenset({4}), 2.5, 2**90, b'ab']\nb = {1: a, 'k': a}\nc = Counter('aab')\nd = defaultdict(int, x=1)\ne = deque([1], 2)\ng = [date(2026,1,1), datetime.now(timezone.utc), timedelta(1), time(1), Decimal('1.5'), range(3)]\nfrom fractions import Fraction\nh = [Fraction(1, 2), bytearray(b'x')]", CompileOptions{})
	if err != nil {
		f.Fatal(err)
	}
	res, err := p.Run(context.Background(), RunOptions{Keep: true})
	if err != nil {
		f.Fatal(err)
	}
	f.Add(res.Vars)
	show, err := Compile("t.py", "str(globals())\nhash(str(globals()))", CompileOptions{})
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		lim := Limits{Memory: 8 << 20, ExecTime: time.Second}
		r, err := show.Run(context.Background(), RunOptions{Vars: b, Keep: true, Limits: lim})
		var ie *InternalError
		if errors.As(err, &ie) {
			t.Fatalf("%v\n%s", ie, ie.Stack)
		}
		if err != nil {
			return
		}
		// What was accepted can be saved and loaded again.
		if _, err := show.Run(context.Background(), RunOptions{Vars: r.Vars, Limits: Limits{Memory: 64 << 20}}); errors.Is(err, ErrVars) {
			t.Fatalf("saved variables were refused: %q -> %q", b, r.Vars)
		}
	})
}

func BenchmarkKeep(b *testing.B) {
	p, _ := Compile("s.py", "rows = [{'id': f'C{i:05}', 'amount_cents': i * 7, 'status': 'paid'} for i in range(20_000)]", CompileOptions{})
	res, err := p.Run(context.Background(), RunOptions{Keep: true})
	if err != nil {
		b.Fatal(err)
	}
	q, _ := Compile("s.py", "", CompileOptions{})
	b.SetBytes(int64(len(res.Vars)))
	for b.Loop() {
		if _, err := q.Run(context.Background(), RunOptions{Keep: true, Vars: res.Vars}); err != nil {
			b.Fatal(err)
		}
	}
}

func TestDescribeVars(t *testing.T) {
	p, err := Compile("s.py", `
import json
from collections import Counter
rows = [{"id": "C1", "units": 3, "tags": ["a"]}, {"id": "C2"}]
by_day = {f"2026-01-{i:02}": i for i in range(1, 32)}
pair = (1, "a")
c = Counter("ab")
none, empty, n = None, [], 1.5
deep = [[[[[1]]]]]
s = {1, 2}
`, CompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	res, err := p.Run(context.Background(), RunOptions{Keep: true})
	if err != nil {
		t.Fatal(err)
	}
	vars, err := DescribeVars(res.Vars)
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, v := range vars {
		got += v.Name + ": " + v.Type + "\n"
	}
	const want = `Counter: type
by_day: dict[str, int] (31)
c: Counter[str, int] (2)
deep: list[list[list[list (1)] (1)] (1)] (1)
empty: empty list
json: module
n: float
none: NoneType
pair: (int, str)
rows: list[{id: str, units: int, tags: list[str] (1)}] (2)
s: set[int] (2)
`
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}
