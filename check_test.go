package gpy_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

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
