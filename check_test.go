package gpy_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mind-vm/gpy"
)

// Each script lists its expected findings as "# want: code" on the line.
func TestCheck(t *testing.T) {
	h := gpy.NewHost()
	must(t, h.Func("def list_tasks(done: bool | None = None) -> list[dict]", func(*bool) []int { return nil }))
	must(t, h.Func("def create_task(title: str, prio: int = 1) -> int", func(string, int) int { return 0 }))
	must(t, h.ModuleFunc("crm", "def find(name: str) -> dict | None", func(string) any { return nil }))
	mods := fstest.MapFS{"util.py": {Data: []byte("def helper(): pass\nX = 1\n")}}
	src := `
import json
import requests  # want: unknown-module
import math  # want: unused-import
import util
import crm
from util import nope  # want: unknown-import unused-import
from datetime import datetime
from collections import defaultdict

create_task("a", prio=2)
create_task(5)  # want: argument-type
create_task()  # want: argument-count
create_task("a", priority=1)  # want: argument-name
for t in list_tasks(done=True):
    print(t["title"], t.get("x"))
c = crm.find("x")
c["name"]  # want: optional-access
if c is not None:
    c["name"]
if not c:
    raise SystemExit
print(c["name"])
crm.fnd("x")  # want: attribute
util.helper(), util.X, util.y  # want: attribute
"a" + 1  # want: operator
"a" * 3, [1] + [2], 1 + 2.5, 3 % 2, "%s" % 1
len(5)  # want: argument-type
[1, 2].push(3)  # want: attribute
"abc".upper().lowr()  # want: attribute
undefined  # want: undefined-name
eval("1")  # want: unsupported
{}[[1]]  # want: unhashable
(1, 2)[5]  # want: index-range
[1]["a"]  # want: index-type
a, b = 1, 2, 3  # want: unpack
for x in 5: pass  # want: not-iterable
None < 3  # want: operator
sorted([3, 1])[0] + 1
write = print
write("""package main  # want: newline-escape
fmt.Println("x\n")
""")
write(r"""package main
fmt.Println("x\n")
""", """one line\n""", """a \\n b
""")
d = defaultdict(list)
d["a"].append(1)

class P:
    def __init__(self, x: int, y: int = 0):
        self.x = x
    def move(self, dx: int) -> "P":
        self.x += dx
        return P(self.x)
    @property
    def double(self) -> int:
        return self.x * 2
    @classmethod
    def origin(cls): return cls(0)
    @staticmethod
    def add(a, b): return a + b

p = P(1)
p.move(2).move("a")  # want: argument-type
p.move()  # want: argument-count
p.z  # want: attribute
p.double + 1, P.origin().x, P.add(1, 2), p.add(1, 2)
P()  # want: argument-count

def f(a: int | None) -> int:  # want: return-type
    if a is None:
        return "x"  # want: return-type
    while a > 3:
        a -= 1

def g(a: int | None) -> int:
    return a + 1  # want: operator

def ok(a: int | None, *args, **kw) -> int:
    if a is None or a < 0:
        return 0
    try:
        return int(json.loads("1")) + a
    except ValueError as e:
        raise RuntimeError("x") from e

def gen() -> list[int]:
    yield 1

def later():
    return defined_later + 1
defined_later = 1
ok(1, 2, 3, z=4), later(), gen(), g(1), f(1), datetime.now().year
total = 0
def inc():
    global total
    total += 1
inc()
y: str = 5  # want: assignment-type
z = [i for i in range(3) if i]
z.append(1)
print(f"{z!r:>10}", f"none")  # want: fstring
if (n := len(z)) > 2: print(n)
sum(["a"])  # want: argument-type
sum(x for x in z)
print(*z, sep=",")
lam = lambda q, *r: q
lam()  # want: argument-count
w = 1  # type: ignore
w + "a"  # noqa
`
	got := map[int][]string{}
	for _, d := range gpy.Check("t.py", src, gpy.CheckOptions{Host: h, Modules: mods}) {
		got[d.Line] = append(got[d.Line], d.Code)
		if !strings.Contains(strings.Split(src, "\n")[d.Line-1], "want:") {
			t.Errorf("unexpected: %v", d)
		}
	}
	for i, l := range strings.Split(src, "\n") {
		if _, w, ok := strings.Cut(l, "# want: "); ok {
			for _, code := range strings.Fields(w) {
				if !strings.Contains(fmt.Sprint(got[i+1]), code) {
					t.Errorf("line %d %q: want %s, got %v", i+1, l, code, got[i+1])
				}
			}
		}
	}
}

// Scripts of the corpus that run without error should not be rejected.
func TestCheckCorpus(t *testing.T) {
	dir := os.Getenv("GPY_CORPUS")
	if dir == "" {
		t.Skip("GPY_CORPUS not set")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.py"))
	n, bad := 0, 0
	for _, f := range files {
		b, _ := os.ReadFile(f)
		name := filepath.Base(f)
		if outOfScope.MatchString(name) || runCase(name, string(b)) != "" || regexp.MustCompile(`TRACEBACK|# Raise`).Match(b) {
			continue
		}
		n++
		lines := strings.Split(string(b), "\n")
		first := true
		for _, d := range gpy.Check(name, string(b), gpy.CheckOptions{}) {
			// Lines inside try blocks usually provoke the error on purpose.
			if !d.Error || d.Line < 2 || inTry(lines, d.Line-1) {
				continue
			}
			if first {
				bad++
				first = false
			}
			if os.Getenv("GPY_CORPUS_V") != "" {
				fmt.Printf("%.200s   %.80s\n", d, strings.TrimSpace(lines[d.Line-1]))
			}
		}
	}
	t.Logf("%d of %d running scripts have errors reported", bad, n)
}

func inTry(lines []string, i int) bool {
	for k := i; k >= 0 && k > i-12; k-- {
		if s := strings.TrimSpace(lines[k]); strings.HasPrefix(s, "try:") || strings.Contains(s, "lambda") {
			return true
		}
	}
	return false
}

// Ordinary scripts about which the checker cannot know enough must run. The
// finding about a guessed type is a warning at most.
func TestCheckGuesses(t *testing.T) {
	src := `best = None
for i in [3, 1, 2]:
    if best is None or i > best[0]:
        best = (i, str(i))
print(best[0], best[1].upper())

best_day, best_total = None, -1
for d, t in {"a": 3}.items():
    if t > best_total:
        best_day, best_total = d, t
print(best_day.upper(), best_total + 1)

P = {"a": 1, "b": "x", "c": [1, 2], "d": None, "e": {"f": 2}}
print(P["a"] + 1, P["b"].upper(), P["c"][0], P["e"]["f"], len(P["c"]))
for x in P["c"]:
    print(x)
print(sorted(P["c"]), sum(P["c"]), max(P["a"], 3))

found = False
item = None
for x in [{"id": 1}]:
    if x["id"] == 1:
        item = x
        found = True
if found:
    print(item["id"] + 1)
print(item.get("id"))

class Node:
    def __init__(self, v):
        self.v = v
        self.next = None
a, b = Node(1), Node(2)
a.next = b
print(a.next.v + 1)
import re
print(re.match(r"\d+", "12a").group())
stats = {"count": 0, "names": [], "last": None}
stats["count"] += 1
stats["names"].append("x")
stats["last"] = "2026"
print(stats["last"][:2], stats["names"][0] + "y")

import heapq
from collections import deque
q = [(0, "a", None)]
heapq.heappush(q, (1, "b", {"k": 1}))
while q:
    t, name, data = heapq.heappop(q)
    if data:
        print(t + 1, data["k"] + 1)
d = deque([(1, "x")])
n, s = d.popleft()
print(n + 1, s + "y")

events = [{"kind": "buy", "n": 5, "price": 10}, {"kind": "sell", "n": 2, "price": 12}]
print(sum(e["n"] * e["price"] for e in events))
for e in events:
    e["total"] = e["n"] * e["price"]
print(events[0]["total"] + 1)

def find(xs, k):
    for x in xs:
        if x["id"] == k:
            return x
print(find([{"id": 1, "v": 2}], 1)["v"] + 1)
def calc(a, mode="x"):
    if mode == "x":
        return a * 2
    return "none"
print(calc(2) + 1)

rows = [("a", 3, 1.5), ("b", 4, 2.5)]
print(sum(r[1] * r[2] for r in rows))
for row in rows:
    row = list(row)
    print(row[1] + 1)
lots = [[5, "x"]]
lots[0][0] -= 1
print(lots[0][0] * 2)

busy = {"A": None, "B": None}
for t in "AB":
    if busy[t] is None:
        busy[t] = ["x", 2]
    busy[t][1] -= 1
print(busy["A"][1])
`
	for _, d := range gpy.Check("t.py", src, gpy.CheckOptions{}) {
		if d.Error {
			t.Error(d)
		}
	}
	if _, err := run(t, src, gpy.RunOptions{}); err != nil {
		t.Error(err)
	}
	d := gpy.Check("t.py", "import random\nv = 'a' if random.random() < 0.5 else 5\nv + 1", gpy.CheckOptions{})
	if len(d) != 1 || d[0].Error || d[0].Code != "operator" {
		t.Errorf("got %v, want a warning", d)
	}
	// With an annotation it is an error.
	d = gpy.Check("t.py", "def f(v: int | str) -> None:\n    v + 1\ndef g(v: dict | None) -> None:\n    v['a']", gpy.CheckOptions{})
	if len(d) != 2 || !d[0].Error || !d[1].Error {
		t.Errorf("got %v, want two errors", d)
	}
}

// The checker must know every name a module has when it is imported.
func TestCheckModuleNames(t *testing.T) {
	mods := "bisect collections copy csv dataclasses datetime decimal enum functools heapq io itertools json math operator random re statistics string sys textwrap time typing zoneinfo"
	for _, m := range strings.Fields(mods) {
		res, err := run(t, "import "+m+"\n[n for n in dir("+m+") if not n.startswith('_')]", gpy.RunOptions{})
		names, _ := res.Value.([]any)
		if err != nil || len(names) == 0 {
			t.Errorf("%s: no names, got %v, %v", m, res.Value, err)
		}
		src := "import " + m + "\n"
		for _, n := range names {
			src += fmt.Sprintf("print(%s.%s)\n", m, n)
		}
		for _, d := range gpy.Check("t.py", src, gpy.CheckOptions{}) {
			if d.Error {
				t.Errorf("%s: %s", m, d.Message)
			}
		}
	}
}

// Scripts that run in CPython although something about them looks wrong. The
// .out files hold its output.
func TestCheckAccepts(t *testing.T) {
	files, _ := filepath.Glob("testdata/check/*.py")
	if len(files) < 10 {
		t.Fatal(files)
	}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(strings.TrimSuffix(f, ".py") + ".out")
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range gpy.Check(f, string(src), gpy.CheckOptions{}) {
			if d.Error {
				t.Error(d)
			}
		}
		if res, err := run(t, string(src), gpy.RunOptions{}); err != nil || res.Output != string(want) {
			t.Errorf("%s: %v\n%s", f, err, res.Output)
		}
	}
}

// What cannot work stays an error, so that the model learns of it before
// anything has happened.
func TestCheckErrors(t *testing.T) {
	h := gpy.NewHost()
	must(t, h.Func("def rows(limit: int = 10) -> list[dict]", func(int) []int { return nil }))
	for src, code := range map[string]string{
		"'a' + 1":                                        "operator",
		"rows(limit='x')":                                "argument-type",
		"rows(5, 6)":                                     "argument-count",
		"for r in rows():\n    r.title":                  "attribute",
		"n = 5\nn.append(1)":                             "attribute",
		"x = [1]\nx.push(2)":                             "attribute",
		"totl = 1\nprint(total)":                         "undefined-name",
		"def f(a, b): pass\nf(1)":                        "argument-count",
		"import json\njson.parse('1')":                   "attribute",
		"import numpy":                                   "unknown-module",
		"open('x')":                                      "unsupported",
		"try:\n    rows()\nfinally:\n    len(5)":         "argument-type",
		"try:\n    rows()\nexcept KeyError:\n    len(5)": "argument-type",
	} {
		d := gpy.Check("t.py", src, gpy.CheckOptions{Host: h})
		found := false
		for _, x := range d {
			found = found || x.Error && x.Code == code
		}
		if !found {
			t.Errorf("%q: want error %s, got %v", src, code, d)
		}
	}
}

// Reading a script happens in the application if it calls Check, Compile or
// flow.Of itself, so no script may make that take long or go deep.
func TestCheckEffort(t *testing.T) {
	r := strings.Repeat
	nested := func(head, body string) string {
		b := "a = [1]\nx = 1\n"
		for i := range 80 {
			b += r(" ", i) + head + "\n"
		}
		return b + r(r(" ", 80)+body+"\n", 50)
	}
	many := func(f string, n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, f, i)
		}
		return b.String()
	}
	for name, c := range map[string]struct{ src, want string }{
		"while":        {nested("while a:", "x = [x]"), ""},
		"for":          {nested("for x in a:", "x = [x]"), ""},
		"names":        {many("unknown%d\n", 30_000) + many("unknowm%d = 1\n", 30_000), "did you mean"},
		"long names":   {r("a", 500_000) + "b\n" + r("a", 500_000) + "c = 1\n", "is not defined"},
		"branches":     {"a = 1\n" + many("v%d = 1\n", 20_000) + r("if a: v1 = 2\nelse: v1 = 'x'\n", 20_000), "too-complex"},
		"sum":          {"a = 1\na" + r(" + a", 1000) + "\n", ""},
		"nested chain": {"a = 1\n(a" + r(" + a", 900) + ")" + r(".real", 900) + "\n", "expression too long"},
		"side by side": {"a = 1\n[(a" + r(" + a", 900) + "), (a" + r(" + a", 900) + ")]\n", ""},
		"f-string":     {"a = 1\nf'{a" + r(" + a", 900) + "}{(a" + r(" + a", 900) + ")" + r(".real", 900) + "}'\n", "expression too long"},
		"default":      {"a = 1\nlambda x=(a" + r(" + a", 900) + ")" + r(".real", 900) + ": x\n", "expression too long"},
	} {
		start := time.Now()
		found := gpy.Check("a.py", c.src, gpy.CheckOptions{})
		took := time.Since(start)
		var b strings.Builder
		for _, d := range found {
			b.WriteString(d.Code + " " + d.Message + "\n")
		}
		all := b.String()
		if !strings.Contains(all, c.want) || c.want == "" && (strings.Contains(all, "too long") || strings.Contains(all, "too-complex")) {
			t.Errorf("%s: %.300s", name, all)
		}
		if took > 20*time.Second*time.Duration(slower) {
			t.Errorf("%s took %v", name, took)
		}
	}
}
