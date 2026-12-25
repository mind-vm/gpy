package flow_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mind-vm/gpy"
	"github.com/mind-vm/gpy/flow"
)

func TestMain(m *testing.M) {
	gpy.WorkerMain()
	os.Exit(m.Run())
}

// text writes a diagram as one line per node, followed by its ways out.
func text(g *flow.Graph) string {
	var b strings.Builder
	way := func(e *flow.Edge) {
		fmt.Fprintf(&b, "  %s -> %s", e.Handle, e.To)
		if e.Count != flow.Unknown {
			fmt.Fprintf(&b, " %d", e.Count)
		}
		if e.Back {
			b.WriteString(" back")
		}
		b.WriteString("\n")
	}
	for _, n := range g.Nodes {
		fmt.Fprintf(&b, "%s %s %d [%s] %s\n", n.ID, n.Kind, n.Count, n.Title, strings.Join(n.Text, "; "))
		for _, f := range n.Filters {
			fmt.Fprintf(&b, "  %s of %s: %s (%d of %d)\n", f.Item, f.From, strings.Join(f.Conditions, "; "), f.Out, f.In)
		}
		for _, e := range g.Edges {
			if e.From == n.ID {
				way(e)
			}
		}
		for _, e := range g.Ends {
			if e.From == n.ID {
				way(e)
			}
		}
	}
	return b.String()
}

const orders = `import json
rows = [{"id": i, "open": i % 2 == 0, "days": i} for i in range(10)]
late = [r for r in rows if r["open"] and r["days"] > 3]
known = {4}
for r in late:
    if r["id"] in known:
        continue
    add(f"Ask for {r['id']}", due=None)
assert late
`

func TestDiagram(t *testing.T) {
	h := gpy.NewHost()
	var added []string
	if err := h.Func("def add(title: str, due: str | None = None) -> None", func(title string, _ *string) { added = append(added, title) }); err != nil {
		t.Fatal(err)
	}
	g, err := flow.Of("s", orders, flow.Options{Calls: map[string]flow.Call{"add": {Kind: flow.Act, Label: "Add a task"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, count := range []bool{false, true} {
		res := run(t, orders, h, count)
		g.SetCounts(res.Counts)
		want := `n1 step 1 [] rows = [{“id”: i, “open”: i % 2 = 0, “days”: i} for i in range(10)]
  out -> n4
n4 filter 1 [late] 
  r of rows: open is set; days > 3 (3 of 10)
  out -> n7
n7 step 1 [] known = {4}
  out -> n8
n8 loop 1 [for each r in late] 
  each -> n9 3
  done -> n12
n9 branch 3 [id in known] 
  yes -> n8 1 back
  no -> n11 2
n11 act 2 [Add a task] “Ask for {id}”, due: empty
  out -> n8 back
n12 check 1 [late is set] 
  out -> 
`
		if !count {
			want = strings.NewReplacer("step 1", "step -1", "filter 1", "filter -1", "loop 1", "loop -1", "branch 3", "branch -1", "act 2", "act -1", "check 1", "check -1",
				"3 of 10", "-1 of -1", "n9 3", "n9", "n8 1 back", "n8 back", "n11 2", "n11").Replace(want)
		}
		if got := text(g); got != want {
			t.Errorf("got\n%s\nwant\n%s", got, want)
		}
	}
}

func run(t *testing.T, src string, h *gpy.Host, count bool) *gpy.Result {
	t.Helper()
	p, err := gpy.Compile("s", src, gpy.CompileOptions{Host: h, Count: count})
	if err != nil {
		t.Fatal(err)
	}
	if p, err = gpy.Load(p.Marshal()); err != nil {
		t.Fatal(err)
	}
	res, err := p.Run(context.Background(), gpy.RunOptions{Host: h})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestWays(t *testing.T) {
	for _, c := range []struct{ name, src, want string }{
		{"elif", "for x in range(5):\n  if x == 0: a = 1\n  elif x == 1: pass\n  else: a = 2\nb = 1", `n0 loop 1 [for each x in range(5)] 
  each -> n1 5
  done -> n6
n1 branch 5 [x = 0] 
  yes -> n2 1
  no -> n3 4
n2 step 1 [] a = 1
  out -> n0 back
n3 branch 4 [x = 1] 
  no -> n5 3
  yes -> n0 1 back
n5 step 3 [] a = 2
  out -> n0 back
n6 step 1 [] b = 1
  out -> 
`},
		{"while", "n = 0\nwhile True:\n  n += 1\n  if n == 3: break\nprint(n)", `n0 step 1 [] n = 0
  out -> n1
n1 loop 1 [again and again] 
  each -> n2 3
n2 step 3 [] n += 1
  out -> n3
n3 branch 3 [n = 3] 
  no -> n1 2 back
  yes -> n5 1
n5 step 1 [] print(n)
  out -> 
`},
		{"try", "for x in ['1', 'a']:\n  try:\n    n = int(x)\n  except ValueError as e:\n    n = 0\n  finally:\n    y = 1", `n0 loop 1 [for each x in [“1”, “a”]] 
  each -> n1 2
  done -> 
n1 try 2 [try] 
  ok -> n2
  error:0 -> n3 1
n2 step 2 [] n = int(x)
  out -> n4
n3 step 1 [] n = 0
  out -> n4
n4 step 2 [] y = 1
  out -> n0 back
`},
		{"match", "for x in [1, 2, 'a', None]:\n  match x:\n    case 1 | 2: a = 1\n    case str() if x: a = 2", `n0 loop 1 [for each x in [1, 2, “a”, empty]] 
  each -> n1 4
  done -> 
n1 branch 4 [x] 
  case:0 -> n2 2
  case:1 -> n3 1
  else -> n0 1 back
n2 step 2 [] a = 1
  out -> n0 back
n3 step 1 [] a = 2
  out -> n0 back
`},
		{"function", "def f(x):\n  'Doubles.'\n  if x: return x * 2\n  return 0\nclass A:\n  def g(self): return 1\nf(1) + f(0) + f(2)", `n8 step 1 [] f(1) + f(0) + f(2)
  out -> 
n0 func 3 [f(x)] Doubles.
  out -> n2
n2 branch 3 [x is set] 
  yes -> n3 2
  no -> n4 1
n3 end 2 [result: x × 2] 
n4 end 1 [result: 0] 
n6 func 0 [A.g(self)] 
  out -> n7
n7 end 0 [result: 1] 
`},
		// The field has the name of a variable: the two must not look the same.
		{"names", "team = 'a'\nrows = [{'team': 'a', 'n': 1}]\nx = [r for r in rows if r['team'] == team and r['n']]", `n0 step 1 [] team = “a”; rows = [{“team”: “a”, “n”: 1}]
  out -> n2
n2 filter 1 [x] 
  r of rows: r.team = team; n is set (1 of 1)
  out -> 
`},
		{"nested", "x = sum(b for a in [[1, 2], [3]] if len(a) > 1 for b in a if b > 1)", `n0 filter 1 [x] sum(b for a in [[1, 2], [3]] if len(a) > 1 for b in a if b > 1)
  a of [[1, 2], [3]]: len(a) > 1 (1 of 2)
  b of a: b > 1 (1 of 2)
  out -> 
`},
	} {
		t.Run(c.name, func(t *testing.T) {
			g, err := flow.Of("s", c.src, flow.Options{})
			if err != nil {
				t.Fatal(err)
			}
			g.SetCounts(run(t, c.src, nil, true).Counts)
			if got := text(g); got != c.want {
				t.Errorf("got\n%s\nwant\n%s", got, c.want)
			}
		})
	}
}

// Workers count too, also up to the point where a script is stopped.
func TestCountsFromWorker(t *testing.T) {
	p, err := gpy.NewPool(gpy.PoolConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	job := gpy.Job{Name: "s", Source: "x = [i for i in range(300) if i % 3 == 0]\n1 / 0\nx = 1", Count: true}
	res, err := p.Run(context.Background(), job)
	var se *gpy.ScriptError
	if !errors.As(err, &se) || fmt.Sprint(res.Counts) != "[1 300 100 1 0]" {
		t.Errorf("%v %v", res.Counts, err)
	}
	job.Count = false
	if res, _ = p.Run(context.Background(), job); res.Counts != nil {
		t.Errorf("counts without being asked: %v", res.Counts)
	}
	if job.Program, err = gpy.Compile("s", job.Source, gpy.CompileOptions{Count: true}); err != nil {
		t.Fatal(err)
	}
	if res, _ = p.Run(context.Background(), job); len(res.Counts) != 5 {
		t.Errorf("program: %v", res.Counts)
	}
}

func check(t *testing.T, name, src string) {
	g, err := flow.Of(name, src, flow.Options{Words: &flow.German})
	if err != nil {
		return
	}
	nodes := map[string]bool{}
	for _, n := range g.Nodes {
		if nodes[n.ID] {
			t.Fatalf("%s: two nodes %s", name, n.ID)
		}
		nodes[n.ID] = true
	}
	ways := map[string]bool{}
	for _, e := range g.Edges {
		if !nodes[e.From] || !nodes[e.To] {
			t.Fatalf("%s: edge %+v leads nowhere", name, e)
		}
		if w := e.From + "#" + e.Handle; ways[w] {
			t.Fatalf("%s: two ways %s", name, w)
		} else {
			ways[w] = true
		}
	}
	into := map[string]bool{g.Start: true}
	for _, e := range g.Edges {
		into[e.To] = true
	}
	for _, n := range g.Nodes {
		if n.Kind != flow.Func && !into[n.ID] {
			t.Fatalf("%s: nothing leads to line %d", name, n.Line)
		}
	}
	p, err := gpy.Compile(name, src, gpy.CompileOptions{Count: true})
	if err != nil {
		return
	}
	res, err := p.Run(context.Background(), gpy.RunOptions{Limits: gpy.Limits{Steps: 200_000, Memory: 16 << 20}})
	var ie *gpy.InternalError
	if errors.As(err, &ie) {
		t.Fatalf("%s: %v\n%s", name, ie, ie.Stack)
	}
	if len(res.Counts) != g.Places && g.Places > 0 {
		t.Fatalf("%s: %d counts for %d places", name, len(res.Counts), g.Places)
	}
	g.SetCounts(res.Counts)
	for _, n := range g.Nodes {
		for _, f := range n.Filters {
			if f.Out > f.In {
				t.Fatalf("%s:%d: %d of %d", name, n.Line, f.Out, f.In)
			}
		}
	}
	for _, e := range g.Edges {
		if e.Count < flow.Unknown {
			t.Fatalf("%s: edge %+v", name, e)
		}
	}
}

func TestInvariants(t *testing.T) {
	files, _ := filepath.Glob("../testdata/*/*.py")
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		check(t, f, string(src))
	}
	if len(files) < 10 {
		t.Error("no test data")
	}
}

func FuzzFlow(f *testing.F) {
	f.Add(orders)
	files, _ := filepath.Glob("../testdata/*/*.py")
	for _, p := range files {
		if b, err := os.ReadFile(p); err == nil && len(b) < 4000 {
			f.Add(string(b))
		}
	}
	f.Fuzz(func(t *testing.T, src string) { check(t, "f.py", src) })
}

func ExampleOf() {
	src := `
orders = [{"id": 1, "days": 3}, {"id": 2, "days": 20}, {"id": 3, "days": 31}]
late = [o for o in orders if o["days"] > 14]
`
	g, _ := flow.Of("orders.py", src, flow.Options{})
	p, _ := gpy.Compile("orders.py", src, gpy.CompileOptions{Count: true})
	res, _ := p.Run(context.Background(), gpy.RunOptions{})
	g.SetCounts(res.Counts)
	for _, n := range g.Nodes {
		for _, f := range n.Filters {
			fmt.Printf("%s: %d of %d %s, where %s\n", n.Title, f.Out, f.In, f.From, strings.Join(f.Conditions, " and "))
		}
	}
	// Output: late: 2 of 3 orders, where days > 14
}
