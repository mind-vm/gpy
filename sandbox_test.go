package gpy_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mind-vm/gpy"
)

func run(t testing.TB, src string, opt gpy.RunOptions) (*gpy.Result, error) {
	t.Helper()
	p, err := gpy.Compile("test.py", src, gpy.CompileOptions{Host: opt.Host})
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	return p.Run(context.Background(), opt)
}

const limit = "LIMIT"

var hostileScripts = map[string]struct{ src, want string }{
	"loop":              {"while True: pass", limit},
	"loop in try":       {"while True:\n  try:\n    while True: pass\n  except BaseException: pass\n  finally: pass", limit},
	"native sum":        {"sum(range(10**15))", limit},
	"native count":      {"import itertools\nlist(itertools.count())", limit},
	"native in":         {"import itertools\n-1 in itertools.count()", limit},
	"zip count":         {"import itertools\nfor x in zip(itertools.count(), itertools.repeat(1)): pass", limit},
	"dict clear loop":   {"d={}\nwhile 1: d[1]=1; d.clear()", limit},
	"regex":             {"import re\nre.match(r'(a+)+$', 'a'*50+'b')", limit},
	"regex nested":      {"import re\nre.search(r'(x*)*y', 'x'*100000)", limit},
	"regex findall":     {"import re\nre.findall(r'a.*b|a', 'a'*200000)", limit},
	"big list":          {"x=[0]*10**12", limit},
	"big str":           {"x='a'*10**12", limit},
	"doubling str":      {"x='a'\nwhile 1: x+=x", limit},
	"doubling list":     {"x=[1]\nwhile 1: x+=x", limit},
	"growing list":      {"x=[]\nwhile 1: x.append('abc'+str(len(x)))", limit},
	"growing dict":      {"x={}\nwhile 1: x[len(x)]=[len(x)]", limit},
	"growing set":       {"x=set()\nwhile 1: x.add(str(len(x)))", limit},
	"growing deque":     {"from collections import deque\nx=deque()\nwhile 1: x.append(x)", limit},
	"linked list":       {"x=None\nwhile 1: x=(x,)", limit},
	"closures":          {"f=None\nwhile 1:\n  def f(g=f): return g", limit},
	"classes":           {"l=[]\nwhile 1:\n  class A: x=[1]\n  l.append(A)", limit},
	"attributes":        {"class A: pass\na=A()\ni=0\nwhile 1:\n  setattr(a,'x'+str(i),i); i+=1", limit},
	"module attrs":      {"import math\ni=0\nwhile 1:\n  setattr(math,'x'+str(i),i); i+=1", limit},
	"ids":               {"while 1: id([])", limit},
	"generators":        {"l=[]\ndef g(): yield\nwhile 1:\n  x=g(); next(x); l.append(x)", limit},
	"join":              {"x=','.join(['a'*1000]*10**6)", limit},
	"replace":           {"x=('a'*10**5).replace('a','b'*10**5)", limit},
	"format width":      {"x=f'{1:>1000000000}'", limit},
	"percent width":     {"x='%1000000000d' % 1", limit},
	"ljust":             {"x='a'.ljust(10**10)", limit},
	"repr bomb":         {"a=['x'*100]\nfor i in range(40): a=[a,a]\nrepr(a)", limit},
	"json bomb":         {"import json\na=['x'*100]\nfor i in range(40): a=[a,a]\njson.dumps(a)", limit},
	"compare bomb":      {"a=[1];b=[1]\nfor i in range(60): a=[a,a]; b=[b,b]\na==b", limit},
	"hash bomb":         {"a=(1,)\nfor i in range(60): a=(a,a)\nhash(a)", limit},
	"copy bomb":         {"from copy import deepcopy\na=(1,[2])\nfor i in range(60): a=(a,a,[a])\nhash(str(a))", limit},
	"sort cmp":          {"import functools\nsorted(range(10**6), key=functools.cmp_to_key(lambda a,b: 0))", limit},
	"permutations":      {"import itertools\nlist(itertools.permutations(range(20)))", limit},
	"product":           {"import itertools\nfor x in itertools.product(range(100), repeat=50): pass", limit},
	"bytes":             {"b=b''\nwhile 1: b+=b'x'*100000", limit},
	"str cat garbage":   {"while 1: x='a'*1000+'b'", limit},
	"slice pinning":     {"l=[]\nwhile 1:\n  s='a'*100000; l.append(s[:5000])", limit},
	"split":             {"x=('a,'*3000000).split(',')", limit},
	"factorial":         {"import math\nmath.factorial(10**7)", "OverflowError|limit"},
	"pow":               {"x=10**10**10", "OverflowError"},
	"shift":             {"x=1<<10**12", "OverflowError"},
	"pow mod":           {"x=pow(3, 1<<900000, (1<<900000)-1)", limit},
	"int digits":        {"str(1<<900000)", "ValueError"},
	"parse digits":      {"int('9'*10**6)", "ValueError"},
	"recursion":         {"def f(): f()\nf()", "RecursionError"},
	"recursion init":    {"class A:\n  def __init__(s): A()\nA()", "RecursionError"},
	"recursion repr":    {"class A:\n  def __repr__(s): return repr(s)\nrepr(A())", "RecursionError"},
	"recursion eq":      {"class A:\n  def __eq__(s,o): return s==o\nA()==A()", "RecursionError"},
	"recursion getattr": {"class A:\n  def __getattr__(s,n): return getattr(s,n+'x')\nA().y", "RecursionError"},
	"recursion sort":    {"def f(x): return sorted([1], key=f)\nf(1)", "RecursionError"},
	"recursion gen":     {"def g():\n  yield from g()\nlist(g())", "RecursionError"},
	"recursion map":     {"m=iter([1])\nfor i in range(20000): m=map(str,m)\nnext(m)", "RecursionError"},
	"recursion chain":   {"import itertools\nm=iter([1])\nfor i in range(20000): m=itertools.chain(m)\nnext(m)", "RecursionError"},
	"recursion zip":     {"m=iter([1])\nfor i in range(20000): m=zip(m)\nnext(m)", "RecursionError"},
	"recursion enum":    {"m=iter([1])\nfor i in range(20000): m=enumerate(m)\nnext(m)", "RecursionError"},
	"recursion filter":  {"m=iter([1])\nfor i in range(20000): m=filter(None,m)\nnext(m)", "RecursionError"},
	"recursion slice":   {"import itertools\nm=iter([1])\nfor i in range(20000): m=itertools.islice(m,1)\nnext(m)", "RecursionError"},
	"recursion partial": {"import functools\nf=print\nfor i in range(100000): f=functools.partial(f)\nf()", "RecursionError"},
	"recursion cache":   {"import functools\nf=print\nfor i in range(100000): f=functools.cache(f)\nf.x", "RecursionError"},
	"recursion bound":   {"f=[].append\nclass A: pass\nfor i in range(100000):\n  a=A(); a.__call__=f; f=a\nf(1)", "TypeError"},
	"deep nest repr":    {"a=[]\nfor i in range(100000): a=[a]\nrepr(a)", "RecursionError"},
	"deep nest eq":      {"a=[];b=[]\nfor i in range(100000): a=[a];b=[b]\na==b", "RecursionError"},
	"deep nest hash":    {"a=()\nfor i in range(100000): a=(a,)\nhash(a)", "RecursionError"},
	"deep nest json":    {"import json\njson.loads('['*100000)", "RecursionError"},
	"deep nest copy":    {"from copy import deepcopy\na=[]\nfor i in range(100000): a=[a]\ndeepcopy(a)", "RecursionError"},
	"deep isinstance":   {"t=(int,)\nfor i in range(100000): t=(t,)\nisinstance('', t)", "RecursionError"},
	"deep union":        {"t=int\nfor i in range(100000): t=list[t]\nrepr(t)", "RecursionError"},
	"deep staticmethod": {"def f(): pass\nfor i in range(100000): f=staticmethod(f)\nclass A: g=f\nA.g", ""},
	"deep regex":        {"import re\nre.compile('('*5000+')'*5000)", "PatternError"},
	"regex size":        {"import re\nre.compile('((a{1000}){1000}b){1000}')", "PatternError"},
	"exception cycle":   {"e=ValueError(); e.args=(e,)\nraise e", "ValueError"},
	"raise from self":   {"e=ValueError(); e.__cause__=e\nraise e", "ValueError"},
	"open":              {"open('/etc/passwd')", "NotImplementedError"},
	"import os":         {"import os", "ModuleNotFoundError"},
	"dunder import":     {"__import__('os')", "NotImplementedError"},
	"subclasses":        {"object.__subclasses__()", "AttributeError"},
	"globals escape":    {"(lambda: 0).__globals__", "AttributeError"},
	"code object":       {"(lambda: 0).__code__", "AttributeError"},
	"frames":            {"import sys\nsys._getframe()", "AttributeError"},
	"builtin class":     {"int.x = 1", "TypeError"},
	"regex backref":     {"import re\nre.search(r'(a*)*\\1b', 'a'*5000)", limit},
	"regex alternation": {"import re\nre.fullmatch(r'(a|aa|a?)+b', 'a'*200)", limit},
	"regex runs":        {"import re\nre.findall(r'\\w+\\s+\\w+@', 'a b '*100000)", ""},
	"decimal growth":    {"from decimal import *\ngetcontext().prec=10**6\nx=Decimal(3)\nwhile 1: x=x*x", "OverflowError"},
	"decimal loop":      {"from decimal import *\ngetcontext().prec=20000\nwhile 1: Decimal(3).sqrt()", limit},
	"decimal ln":        {"from decimal import *\ngetcontext().prec=50000\nwhile 1: Decimal(2).ln()", limit},
	"decimal expand":    {"from decimal import *\nint(Decimal('1e999999'))", "OverflowError"},
	"decimal format":    {"from decimal import *\nformat(Decimal(1), '.999999999f')", limit},
	"decimal text":      {"from decimal import *\nwhile 1: str(Decimal('7'*200000))", limit},
	"stringio":          {"import io\nf=io.StringIO()\nwhile 1: f.write('a'*1000)", limit},
	"stringio insert":   {"import io\nf=io.StringIO('a'*10**6)\nwhile 1: f.seek(0); f.write('b')", limit},
	"csv field":         {"import csv\nlist(csv.reader(['\"'] + ['a'*1000]*1000))", "Error"},
	"csv rows":          {"import csv, itertools\nlist(csv.reader(itertools.repeat('a,b')))", limit},
	"csv recursion":     {"import csv\nr=csv.reader([])\nfor i in range(20000): r=csv.reader(r)\nnext(r)", "RecursionError"},
	"bytearray grow":    {"b=bytearray(b'x')\nwhile 1: b += b", limit},
	"bytearray append":  {"b=bytearray()\nwhile 1: b.append(1)", limit},
	"bytearray size":    {"bytearray(10**12)", limit},
	"bytearray extend":  {"import itertools\nbytearray().extend(itertools.repeat(1))", limit},
	"bytearray insert":  {"b=bytearray(10**6)\nwhile 1: b.insert(0, 1)", limit},
	"bytesio":           {"import io\nf=io.BytesIO()\nwhile 1: f.write(b'a'*1000)", limit},
	"bytesio seek":      {"import io\nf=io.BytesIO()\nf.seek(10**12)\nf.write(b'a')", limit},
	"fraction exponent": {"from fractions import Fraction\nFraction('1e999999999')", "ValueError"},
	"fraction growth":   {"from fractions import Fraction\nx=Fraction(3,2)\nwhile 1: x=x*x", "OverflowError"},
	"zoneinfo path":     {"from zoneinfo import ZoneInfo\nZoneInfo('../../../../etc/passwd')", "ZoneInfoNotFoundError"},
}

// slower stretches limits in real time for an emulated processor, see
// ci/run.sh. The results must be the same.
var slower = func() time.Duration {
	n, _ := strconv.Atoi(os.Getenv("GPY_SLOWER"))
	return time.Duration(max(n, 1))
}()

// Every script must end with the expected error, quickly, and without
// harming the process.
func TestHostileScripts(t *testing.T) {
	for name, c := range hostileScripts {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			start := time.Now()
			_, err := run(t, c.src, gpy.RunOptions{Limits: gpy.Limits{ExecTime: slower * time.Second, Memory: 32 << 20, Steps: gpy.Unlimited}})
			if d := time.Since(start); d > slower*5*time.Second {
				t.Errorf("took %v", d)
			}
			verdict(t, err, c.want)
		})
	}
}

func verdict(t *testing.T, err error, want string) {
	t.Helper()
	var ie *gpy.InternalError
	// On an emulated processor a script may reach its time limit first.
	// On a busy one that is true for scripts marked with "|limit", which
	// need half of the time to get to their own error.
	want, slow := strings.CutSuffix(want, "|limit")
	if (slow || slower > 1) && errors.As(err, new(*gpy.LimitError)) {
		return
	}
	if errors.As(err, &ie) {
		t.Fatalf("internal error: %v\n%s", ie, ie.Stack)
	}
	var le *gpy.LimitError
	var se *gpy.ScriptError
	switch {
	case want == limit:
		if !errors.As(err, &le) {
			t.Errorf("got %v, want a limit error", err)
		}
	case want == "":
		if err != nil {
			t.Errorf("unexpected error %v", err)
		}
	case !errors.As(err, &se) || se.Type != want:
		t.Errorf("got %.200v, want %s", err, want)
	}
}

// Canceling must work promptly, also inside native operations.
func TestCancelLatency(t *testing.T) {
	for name, src := range map[string]string{
		"loop":  "while True: pass",
		"sum":   "sum(range(10**15))",
		"sort":  "while True: sorted(range(200000), reverse=True)",
		"regex": "import re\nwhile True: re.sub(r'(a|b)*c', '', 'ab'*50000)",
		"join":  "x=['abc']*200000\nwhile True: ''.join(x)",
		"json":  "import json\nx=[{'a': 1.5}]*20000\nwhile True: json.loads(json.dumps(x))",
		"str":   "x='ab'*2000000\nwhile True: x.replace('a','c').upper().split('B')",
		"big":   "x=(1<<900000)-1\nwhile True: x*x if False else (x//3)*3%7",
		"list":  "x=[1]*1000000\nwhile True: x[::-1] == x[:]",
	} {
		t.Run(name, func(t *testing.T) {
			p, err := gpy.Compile("t.py", src, gpy.CompileOptions{})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			var at time.Time
			go func() { time.Sleep(100 * time.Millisecond); at = time.Now(); cancel() }()
			_, err = p.Run(ctx, gpy.RunOptions{Limits: gpy.Limits{ExecTime: gpy.Unlimited, Steps: gpy.Unlimited, Memory: 512 << 20}})
			d := time.Since(at)
			var le *gpy.LimitError
			if !errors.As(err, &le) || !errors.Is(err, context.Canceled) {
				t.Fatalf("got %v", err)
			}
			t.Logf("latency %v", d)
			most := 50 * time.Millisecond
			if slower > 1 { // copying memory is slower still
				most = time.Second
			}
			if d > most && !raceEnabled {
				t.Errorf("cancel took %v", d)
			}
		})
	}
}

// The tracer's estimate must cover what the Go heap really holds.
func TestMemoryEstimate(t *testing.T) {
	const lim = 64 << 20
	for name, body := range map[string]string{
		"ints":       "x.append(i)",
		"strings":    "x.append('value %d' % i)",
		"long str":   "x.append('a' * 1000 + str(i))",
		"unicode":    "x.append('ä' * 100 + str(i))",
		"slices":     "s = 'abc' * 10000; x.append(s[i % 100:i % 100 + 50])",
		"split":      "x.append(('ab,' * 100).split(','))",
		"lists":      "x.append([i, i + 1])",
		"tuples":     "x.append((i, i + 1, i + 2))",
		"dicts":      "x.append({'a': i, 'b': i})",
		"big dicts":  "x.append({k: k for k in range(50)})",
		"dict":       "d[i] = i",
		"str dict":   "d[str(i)] = i",
		"sets":       "x.append({i, i + 1})",
		"objects":    "x.append(P(i))",
		"dataclass":  "x.append(D(i, 2))",
		"closures":   "x.append(lambda: i)",
		"generators": "g = gen(); next(g); x.append(g)",
		"bound":      "x.append(x.append)",
		"exceptions": "x.append(ValueError(i))",
		"bigints":    "x.append(10 ** 100 + i)",
		"deques":     "x.append(deque([i]))",
		"iterators":  "x.append(iter([i]))",
		"maps":       "x.append(map(str, [i]))",
		"counters":   "x.append(Counter('abcab'))",
		"namedtuple": "x.append(N(i, 2))",
		"dates":      "x.append(datetime(2024, 1, 1) + timedelta(seconds=i))",
		"matches":    "x.append(re.match('a(b)', 'abc'))",
		"json":       "x.append(json.loads('{\"a\": [1, 2, {\"b\": null}]}'))",
		"bytes":      "x.append(b'abc' * 100)",
		"partials":   "x.append(partial(print, i))",
		"classes":    "x.append(type('T', (), {'a': 1}))",
		"decimals":   "x.append(Decimal(i) / 7)",
		"stringio":   "f = StringIO(); f.write('abc' * 50); x.append(f)",
		"csv":        "x.append(next(csv.reader(['a,b,c', '1,2,3'])))",
	} {
		t.Run(name, func(t *testing.T) {
			src := `
from collections import deque, Counter, namedtuple
from dataclasses import dataclass
from datetime import datetime, timedelta
from functools import partial
from decimal import Decimal
from io import StringIO
import re, json, csv
class P:
    def __init__(self, a): self.a = a; self.b = a
@dataclass
class D:
    a: int
    b: int
N = namedtuple('N', 'a b')
def gen():
    yield 1
x = []; d = {}; i = 0
def fill(n):
    global i
    for _ in range(n):
        i += 1
        ` + body + `
while used() < 24 * 2**20: fill(500)
measure()
`
			var m *meter
			h := gpy.NewHost()
			var real, est int64
			var base runtime.MemStats
			must(t, h.Func("def used() -> int", func() int64 { return m.used() }))
			must(t, h.Func("def measure()", func() {
				runtime.GC()
				runtime.GC()
				var s runtime.MemStats
				runtime.ReadMemStats(&s)
				real = int64(s.HeapAlloc) - int64(base.HeapAlloc)
				est = m.live()
			}))
			p, err := gpy.Compile("t.py", src, gpy.CompileOptions{Host: h})
			if err != nil {
				t.Fatal(err)
			}
			runtime.GC()
			runtime.GC()
			runtime.ReadMemStats(&base)
			m = &meter{}
			_, err = p.Run(context.Background(), gpy.RunOptions{Host: h, Observe: m.observe,
				Limits: gpy.Limits{Memory: lim, Steps: gpy.Unlimited, ExecTime: 20 * time.Second, HostCalls: gpy.Unlimited}})
			if err != nil {
				t.Fatal(err)
			}
			ratio := float64(real) / float64(est)
			t.Logf("%-11s real %5.1f MB  estimate %5.1f MB  ratio %.2f", name, float64(real)/(1<<20), float64(est)/(1<<20), ratio)
			if ratio > 1.2 && real > 4<<20 && !raceEnabled { // it makes small objects larger
				t.Errorf("estimate too low: real/estimate = %.2f", ratio)
			}
		})
	}
}

type meter struct{ u func() gpy.MemoryUse }

func (m *meter) observe(f func() gpy.MemoryUse) { m.u = f }
func (m *meter) used() int64                    { return m.u().Counted }
func (m *meter) live() int64                    { return m.u().Live() }

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// One program runs concurrently in many sandboxes without shared state.
func TestConcurrentRuns(t *testing.T) {
	src := `
import json, re, statistics
from dataclasses import dataclass
from enum import Enum
class Color(Enum):
    RED = 'r'
@dataclass
class P:
    x: int
    tags: list
counter = 0
def work(n):
    global counter
    for i in range(n):
        counter += 1
        p = P(i, [tenant])
        assert json.loads(json.dumps({'k': p.x}))['k'] == i
        assert re.sub(r'\d+', 'N', f'a{i}b') == 'aNb'
    return counter
assert 'leak' not in globals()
leak = tenant
r = work(200)
statistics.mean([1, 2, 3])
Color.RED.label = tenant
(tenant, r, Color.RED.label)
`
	p, err := gpy.Compile("t.py", src, gpy.CompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 20 {
				id := fmt.Sprintf("t%d-%d", g, i)
				r, err := p.Run(context.Background(), gpy.RunOptions{Inputs: map[string]any{"tenant": id}})
				if err != nil {
					t.Errorf("%v", err)
					return
				}
				if s := fmt.Sprint(r.Value); s != fmt.Sprintf("[%s 200 %s]", id, id) {
					t.Errorf("got %s for %s", s, id)
				}
			}
		}()
	}
	wg.Wait()
}

func TestHostFunctions(t *testing.T) {
	type Task struct {
		ID    int    `json:"id"`
		Title string `json:"title"`
		Done  bool   `json:"done"`
	}
	tasks := []Task{{1, "Angebot", false}}
	type tenantKey struct{}
	h := gpy.NewHost()
	must(t, h.Func("def list_tasks(done: bool | None = None) -> list[dict]", func(ctx context.Context, done *bool) ([]Task, error) {
		if ctx.Value(tenantKey{}) != "acme" {
			return nil, errors.New("no tenant")
		}
		var out []Task
		for _, x := range tasks {
			if done == nil || x.Done == *done {
				out = append(out, x)
			}
		}
		return out, nil
	}))
	must(t, h.Func("def create_task(title: str, *, done: bool = False) -> int", func(title string, done bool) (int, error) {
		if title == "" {
			return 0, gpy.Raise("ValueError", "title must not be empty")
		}
		tasks = append(tasks, Task{len(tasks) + 1, title, done})
		return len(tasks), nil
	}))
	must(t, h.ModuleFunc("crm", "def fail()", func() error { return errors.New("offline") }))
	must(t, h.Func("def crash()", func() { panic("secret detail") }))
	src := `
import crm
create_task("Rechnung", done=True)
errors = []
for f in (lambda: create_task(""), lambda: create_task(5), lambda: create_task(), lambda: create_task("a", x=1), crm.fail, crash):
    try: f()
    except Exception as e: errors.append(f"{type(e).__name__}: {e}")
print([t["title"] for t in list_tasks()], len(list_tasks(done=True)))
errors
`
	p, err := gpy.Compile("t.py", src, gpy.CompileOptions{Host: h})
	must(t, err)
	r, err := p.Run(context.WithValue(context.Background(), tenantKey{}, "acme"), gpy.RunOptions{Host: h})
	must(t, err)
	if r.Output != "['Angebot', 'Rechnung'] 1\n" {
		t.Errorf("output %q", r.Output)
	}
	want := []string{"ValueError: title must not be empty", "TypeError: create_task() argument 'title' must be str, not int",
		"TypeError: create_task() missing required argument: 'title'", "TypeError: create_task() got an unexpected keyword argument 'x'",
		"RuntimeError: crm.fail: offline", "RuntimeError: crash: host function failed"}
	for i, e := range r.Value.([]any) {
		if e != want[i] {
			t.Errorf("error %d: %v, want %v", i, e, want[i])
		}
	}
	if len(r.HostCalls) != 9 || r.HostCalls[0].Name != "create_task" || r.HostCalls[0].ID != 1 {
		t.Errorf("calls: %d", len(r.HostCalls))
	}
}

func TestLimitsReport(t *testing.T) {
	r, err := run(t, "print('before')\nfor i in range(10): print('x'*50)\nwhile True: pass", gpy.RunOptions{Limits: gpy.Limits{Steps: 5000, Output: 100}})
	var le *gpy.LimitError
	if !errors.As(err, &le) || le.Kind != "steps" || !strings.HasPrefix(r.Output, "before") || len(r.Output) != 100 || !r.Truncated {
		t.Errorf("%v %q", err, r.Output)
	}
	if r.Usage.Steps < 5000 || r.Usage.Steps > 7000 {
		t.Errorf("steps %d", r.Usage.Steps)
	}
	// Steps do not depend on timing.
	var first int64
	for range 3 {
		r, err := run(t, "x=[str(i) for i in range(5000)]\nsorted(x)\n{k: 1 for k in x}", gpy.RunOptions{})
		must(t, err)
		if first == 0 {
			first = r.Usage.Steps
		} else if r.Usage.Steps != first {
			t.Errorf("steps differ: %d %d", first, r.Usage.Steps)
		}
	}
}

// Integer loops and calls must not allocate per iteration.
func TestAllocations(t *testing.T) {
	prog := func(n int) *gpy.Program {
		p, err := gpy.Compile("t.py", fmt.Sprintf(`
def f(a, b): return a + b
def main():
    t = 0.0
    n = 0
    for i in range(%d):
        n = f(n, i) %% 1000003
        t = t * 0.5 + n
        if n > 5 and i != 7: n += 1
    return n
main()`, n), gpy.CompileOptions{})
		must(t, err)
		return p
	}
	count := func(p *gpy.Program) float64 {
		return testing.AllocsPerRun(5, func() {
			if _, err := p.Run(context.Background(), gpy.RunOptions{}); err != nil {
				t.Fatal(err)
			}
		})
	}
	a, b := count(prog(1000)), count(prog(100000))
	t.Logf("allocations per run: %v and %v", a, b)
	if b-a > 5 {
		t.Errorf("loop allocates: %v vs %v", a, b)
	}
}

func BenchmarkSmallRun(b *testing.B) {
	p, err := gpy.Compile("t.py", "x = [i * 2 for i in range(10)]\nsum(x)", gpy.CompileOptions{})
	must(b, err)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := p.Run(context.Background(), gpy.RunOptions{}); err != nil {
			b.Fatal(err)
		}
	}
}

// Single operations on large values take long but count few steps. The time
// limit and a cancellation must end the script all the same.
func TestLateOperations(t *testing.T) {
	for name, src := range map[string]string{
		"hash of set":   "f = frozenset(range(300_000))\nhash((f,) * 1_000_000)",
		"hash of bytes": "b = b'a' * 30_000_000\nwhile True: hash(b)",
		"maketrans":     "s = 'ab' * 1_000_000\nwhile True: str.maketrans(s, s)",
		"escape":        "import re\ns = 'ab' * 5_000_000\nwhile True: re.escape(s)",
		"format":        "s = 'ab' * 5_000_000\nwhile True: '%s' % s",
		"bits":          "a = (1 << 1_000_000) - 1\nwhile True: a.bit_count()",
		"float":         "from decimal import Decimal\na = Decimal('7' * 100_000)\nwhile True: float(a)",
		"random":        "import random\nwhile True: random.getrandbits(1_000_000)",
		"bases":         "class A: pass\ntype('C', tuple([type('B%d' % i, (A,), {}) for i in range(3000)]), {})",
		"named tuple":   "from collections import namedtuple\nP = namedtuple('P', 'a b')\nx = 1\nfor i in range(40): x = P(x, x)\nrepr(x)",
		"date":          "import datetime\nf'{datetime.datetime(2020, 1, 1):{\"%c\" * 1_000_000}}'",
	} {
		p, err := gpy.Compile("a.py", src, gpy.CompileOptions{})
		if err != nil {
			t.Fatal(name, err)
		}
		for _, cancel := range []bool{false, true} {
			opt := gpy.RunOptions{Limits: gpy.Limits{ExecTime: 200 * time.Millisecond, Steps: gpy.Unlimited, Memory: 256 << 20}}
			if cancel {
				opt.Limits.ExecTime, opt.Limits.Timeout = gpy.Unlimited, 200*time.Millisecond
			}
			start := time.Now()
			_, err := p.Run(context.Background(), opt)
			var le *gpy.LimitError
			if !errors.As(err, &le) || le.Kind != "time" && le.Kind != "canceled" {
				t.Errorf("%s: %v", name, err)
			}
			if d := time.Since(start); d > 2*time.Second*slower {
				t.Errorf("%s ended after %v", name, d)
			}
		}
	}
}

// A single call must not get far beyond the memory limit either.
func TestMemoryInOneCall(t *testing.T) {
	for name, src := range map[string]string{
		"sub":        "import re\nre.sub('(a+)', '\\\\1' * 1_000_000, 'a' * 10_000_000)",
		"expand":     "import re\nre.match('(a+)', 'a' * 10_000_000).expand('\\\\1' * 1_000_000)",
		"splitlines": "('\\n' * 20_000_000).splitlines()",
		"split":      "(' a' * 10_000_000).split()",
		"product":    "import itertools\nitertools.product(*([range(1_000_000)] * 1000))",
		"strftime":   "import datetime\ndatetime.datetime(2020, 1, 1).strftime('%Y%B' * 10_000_000)",
	} {
		p, err := gpy.Compile("a.py", src, gpy.CompileOptions{})
		if err != nil {
			t.Fatal(name, err)
		}
		_, err = p.Run(context.Background(), gpy.RunOptions{Limits: gpy.Limits{ExecTime: 20 * time.Second * slower, Steps: gpy.Unlimited}})
		var le *gpy.LimitError
		if !errors.As(err, &le) || le.Kind != "memory" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRandomLarge(t *testing.T) {
	p, err := gpy.Compile("a.py", `
import random
from functools import cmp_to_key
low = sum(random.randint(0, 10**20) < 5 * 10**19 for _ in range(1000))
bits = [random.getrandbits(k) < 2**k for k in (1, 63, 64, 65, 128, 1000) for _ in range(50)]
try:
    sorted([1, 2], key=cmp_to_key(lambda a, b: None))
except TypeError:
    bits.append(True)
[400 < low < 600, all(bits), len(bits)]
`, gpy.CompileOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := p.Run(context.Background(), gpy.RunOptions{}); err != nil || fmt.Sprint(res.Value) != "[true true 301]" {
		t.Errorf("%v %v", res.Value, err)
	}
}

// The last resort of a worker: an operation that does not look at the time at
// all. Waiting for the application is none.
func TestOverdue(t *testing.T) {
	h := gpy.NewHost()
	if err := h.Func("def wait()", func() { time.Sleep(600 * time.Millisecond) }); err != nil {
		t.Fatal(err)
	}
	for src, want := range map[string]bool{
		"wait()":             false,
		"while True: pass":   false,
		"while True: wait()": false,
		"print(1)":           true, // Stdout stands for such an operation
	} {
		p, err := gpy.Compile("a.py", src, gpy.CompileOptions{Host: h})
		if err != nil {
			t.Fatal(err)
		}
		var called atomic.Bool
		opt := gpy.RunOptions{Host: h, Limits: gpy.Limits{ExecTime: 50 * time.Millisecond, Timeout: 2 * time.Second},
			Stdout: func(string) { time.Sleep(time.Second * slower) }}
		opt.SetOverdue(200*time.Millisecond*slower, func() { called.Store(true) })
		p.Run(context.Background(), opt)
		if called.Load() != want {
			t.Errorf("%s: %v", src, called.Load())
		}
	}
}
