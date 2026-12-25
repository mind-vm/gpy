package thinkingcore_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mind-vm/goja"
	"github.com/mind-vm/gpy"
	"github.com/mind-vm/gpy/adapters/thinkingcore"
	"github.com/mind-vm/thinking-core/ext"
	"github.com/mind-vm/thinking-core/sandbox"
)

func TestMain(m *testing.M) {
	gpy.WorkerMain()
	os.Exit(m.Run())
}

var bg = context.Background()

type docs struct{ reads []string }

func (d *docs) List() ([]ext.StoreDoc, error) {
	return []ext.StoreDoc{{ID: "a", Title: "Angebot", ChunkCount: 2}, {ID: "b", Title: "Bericht", ChunkCount: 1}, {ID: "x", Title: "Defekt", ChunkCount: 1}}, nil
}

func (d *docs) Read(id string) (string, error) {
	d.reads = append(d.reads, id)
	switch id {
	case "a":
		return "Preis: 1200 EUR\nFrist: 14 Tage", nil
	case "b":
		return "Umsatz: 99,5 €", nil
	case "x":
		return "", errors.New("index is broken")
	}
	return "", nil
}

type setup struct {
	*thinkingcore.Runner
	sb    *sandbox.Sandbox
	docs  *docs
	calls []string // name and verdict of every gated call
}

func each(t *testing.T, f func(t *testing.T, s *setup)) {
	for name, iso := range map[string]gpy.Isolation{"worker": gpy.WorkerProcess, "in process": gpy.InProcess} {
		t.Run(name, func(t *testing.T) {
			pool, err := gpy.NewPool(gpy.PoolConfig{Isolation: iso, MaxConcurrent: 2})
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close(bg)
			s := &setup{docs: &docs{}}
			s.sb = sandbox.New(ext.StoresPack(s.docs))
			s.sb.SetOnEvent(func(e sandbox.Event) {
				if e.Kind == sandbox.EventCall {
					s.calls = append(s.calls, fmt.Sprint(e.Payload["name"], " ", e.Payload["verdict"]))
				}
			})
			if s.Runner, err = thinkingcore.New(s.sb, thinkingcore.Config{Pool: pool, Tenant: "t", Funcs: thinkingcore.Stores}); err != nil {
				t.Fatal(err)
			}
			f(t, s)
		})
	}
}

func TestStores(t *testing.T) {
	each(t, func(t *testing.T, s *setup) {
		res, err := s.Run(bg, "a.py", `
import re, stores
found = {}
for doc in stores.list():
    try:
        text = stores.read(doc["id"])
    except RuntimeError as e:
        print("skipped", doc["title"], "-", e)
        continue
    if m := re.search(r"(\d+) EUR", text):
        found[doc["title"]] = int(m[1])
print(sum(d["chunkCount"] for d in stores.list()), stores.read(document_id="nope") == "")
found
`, thinkingcore.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(res.Value); got != "map[Angebot:1200]" {
			t.Errorf("value %s", got)
		}
		if res.Output != "skipped Defekt - stores.read(\"x\"): index is broken\n4 True\n" {
			t.Errorf("output %q", res.Output)
		}
		if got := strings.Join(s.calls, ","); got != "stores.list allow,stores.read allow,stores.read allow,stores.read allow,stores.list allow,stores.read allow" {
			t.Errorf("events %s", got)
		}
		// JavaScript and Python share the sandbox.
		if logs, _, err := s.sb.ExecuteTurnContext(bg, `log(stores.list().length, typeof __gpy())`, nil); err != nil || !strings.Contains(logs, "3") {
			t.Errorf("%q %v", logs, err)
		}
	})
}

func TestErrors(t *testing.T) {
	each(t, func(t *testing.T, s *setup) {
		// Mistakes are found before anything runs.
		var ce *gpy.CheckError
		if _, err := s.Run(bg, "a.py", "import stores\nstores.list()\nstores.read()", thinkingcore.Options{}); !errors.As(err, &ce) || len(s.calls) != 0 {
			t.Errorf("check: %v, calls %v", err, s.calls)
		}
		var se *gpy.ScriptError
		// The pack's own validation.
		if _, err := s.Run(bg, "a.py", "import stores\nstores.read('')", thinkingcore.Options{}); !errors.As(err, &se) || se.Message != "stores.read: documentId is required" {
			t.Errorf("validation: %v", err)
		}
		if _, err := s.Run(bg, "a.py", "import stores\n1/0", thinkingcore.Options{}); !errors.As(err, &se) || se.Type != "ZeroDivisionError" {
			t.Errorf("script: %v", err)
		}
		var le *gpy.LimitError
		if _, err := s.Run(bg, "a.py", "while True: pass", thinkingcore.Options{}); !errors.As(err, &le) {
			t.Errorf("limit: %v", err)
		}
		ctx, cancel := context.WithTimeout(bg, 50*time.Millisecond)
		defer cancel()
		if _, err := s.Run(ctx, "a.py", "while True: pass", thinkingcore.Options{}); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("cancel: %v", err)
		}
		if res, err := s.Run(bg, "a.py", "1 + 1", thinkingcore.Options{}); err != nil || res.Value != int64(2) {
			t.Errorf("afterwards: %v %v", res, err)
		}
	})
	if _, err := thinkingcore.New(sandbox.New(), thinkingcore.Config{Pool: &gpy.Pool{}, Funcs: thinkingcore.Stores}); err == nil {
		t.Error("missing pack was accepted")
	}
}

// The policy and the call limit of the sandbox apply to Python.
func TestGate(t *testing.T) {
	each(t, func(t *testing.T, s *setup) {
		s.sb.SetPolicy(sandbox.PolicyFunc(func(_ context.Context, c sandbox.Call) sandbox.Decision {
			if c.Name == "stores.read" && c.String(0) == "b" {
				return sandbox.Deny("this document is confidential")
			}
			return sandbox.Allow()
		}))
		s.sb.SetGate(sandbox.GateConfig{MaxCalls: 3})
		res, err := s.Run(bg, "a.py", `
import stores
out = []
for id in "abaa":
    try:
        out.append(len(stores.read(id)))
    except RuntimeError as e:
        out.append(str(e))
out`, thinkingcore.Options{})
		if err != nil {
			t.Fatal(err)
		}
		v := res.Value.([]any)
		if v[1] != "stores.read: this document is confidential" || v[2] != int64(30) || !strings.Contains(fmt.Sprint(v[3]), "already made 3 host calls") {
			t.Errorf("%v", v)
		}
		if got := fmt.Sprint(s.docs.reads); got != "[a a]" {
			t.Errorf("reads %s", got)
		}
	})
}

type later struct{}

func (later) RequestApproval(_ context.Context, c sandbox.Call, question, reason string) (bool, error) {
	return false, sandbox.Suspend(sandbox.SuspendApproval, sandbox.ApprovalPayload{Func: c.Name, Question: question})
}

// A call that waits for a person stops the script for good. Run again with
// the answer, it repeats none of the earlier calls.
func TestSuspend(t *testing.T) {
	each(t, func(t *testing.T, s *setup) {
		s.sb.SetPolicy(sandbox.PolicyFunc(func(_ context.Context, c sandbox.Call) sandbox.Decision {
			if c.Name == "stores.read" && c.String(0) == "b" {
				return sandbox.Approve("ask first")
			}
			return sandbox.Allow()
		}))
		s.sb.SetGate(sandbox.GateConfig{Approvals: later{}})
		s.sb.SetSession(sandbox.Session{ID: "s", Seq: 1})
		s.sb.SetReplayCache(sandbox.NewMemoryCallCache())
		src := `
import stores, random, time
key = (random.random(), time.time())
a = stores.read("a")
try:
    b = stores.read("b")
except BaseException:
    stores.read("caught")
finally:
    stores.read("finally")
[len(a), b, key]`
		opt := thinkingcore.Options{Now: time.Unix(1e9, 0), Seed: 7}
		_, err := s.Run(bg, "a.py", src, opt)
		var susp *sandbox.Suspension
		if !errors.As(err, &susp) || susp.Call.Name != "stores.read" || susp.Call.Index != 1 {
			t.Fatalf("got %v", err)
		}
		if got := fmt.Sprint(s.docs.reads); got != "[a]" {
			t.Fatalf("the script went on: %s", got)
		}
		s.sb.SetResolutions(map[int]sandbox.Resolution{1: {Kind: "granted", At: time.Now()}})
		res, err := s.Run(bg, "a.py", src, opt)
		if err != nil {
			t.Fatal(err)
		}
		if v := res.Value.([]any); v[0] != int64(30) || v[1] != "Umsatz: 99,5 €" {
			t.Errorf("%v", v)
		}
		if got := fmt.Sprint(s.docs.reads); got != "[a b finally]" { // a was not read twice
			t.Errorf("reads %s", got)
		}
	})
}

// What ends a script in JavaScript ends it in Python too, whatever it catches,
// and the sandbox can be used again.
func TestLimits(t *testing.T) {
	for name, c := range map[string]struct {
		js   string
		want func(error) bool
	}{
		"memory": {`(function () { var a = []; for (;;) a.push("x" + a.length); })()`, func(err error) bool {
			var stop *goja.InterruptedError
			if !errors.As(err, &stop) {
				return false
			}
			_, ok := stop.Value().(*goja.MemoryLimitError)
			return ok
		}},
		"nested values": {`(function () { var a = []; for (var i = 0; i < 100000; i++) a = [a]; return JSON.stringify(a); })()`, func(err error) bool {
			var deep *goja.StackOverflowError
			return errors.As(err, &deep)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			pool, err := gpy.NewPool(gpy.PoolConfig{Isolation: gpy.InProcess})
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close(bg)
			calls := 0
			sb := sandbox.New(sandbox.Pack{Name: "js", Funcs: []sandbox.FuncSpec{
				{Name: "js.eval", Class: sandbox.Compute, NoSimulation: "test", Handler: func(c sandbox.Call) (any, error) {
					calls++
					v, err := c.Runtime().RunString(c.String(0))
					if err != nil {
						return nil, err
					}
					return v.Export(), nil
				}},
			}})
			if name == "memory" {
				sb.SetMemoryLimit(4 << 20)
			}
			r, err := thinkingcore.New(sb, thinkingcore.Config{Pool: pool, Funcs: []thinkingcore.Func{{Name: "js.eval", Signature: "def eval(code: str)"}}})
			if err != nil {
				t.Fatal(err)
			}
			src := fmt.Sprintf("import js\ntry:\n    js.eval(%q)\nexcept BaseException:\n    js.eval('1')\nfinally:\n    js.eval('2')\n", c.js)
			if _, err = r.Run(bg, "a.py", src, thinkingcore.Options{}); !c.want(err) {
				t.Errorf("got %T %v", err, err)
			}
			if calls != 1 {
				t.Errorf("the script went on: %d calls", calls)
			}
			res, err := r.Run(bg, "b.py", "import js\njs.eval('1 + 1')", thinkingcore.Options{})
			if err != nil || res.Value != int64(2) {
				t.Errorf("afterwards: %v %v", res, err)
			}
		})
	}
}

// Values keep their meaning on the way through JavaScript.
func TestValues(t *testing.T) {
	pool, err := gpy.NewPool(gpy.PoolConfig{Isolation: gpy.InProcess})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close(bg)
	var got []any
	sb := sandbox.New(sandbox.Pack{Name: "echo", Funcs: []sandbox.FuncSpec{
		{Name: "echo", Class: sandbox.Compute, Handler: func(c sandbox.Call) (any, error) { got = c.Args; return c.Arg(0), nil }},
		{Name: "a.b.c", Class: sandbox.Compute, Handler: func(c sandbox.Call) (any, error) { return c.Len(), nil }},
	}})
	r, err := thinkingcore.New(sb, thinkingcore.Config{Pool: pool, Funcs: []thinkingcore.Func{
		{Name: "echo", Signature: "def echo(value, second=None)"}, {Name: "a.b.c", Signature: "def c(x=None, y=None) -> int"}}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := r.Run(bg, "v.py", `
import a_b
v = {"n": 5, "f": 1.5, "s": "ü", "l": [1, None, True, {"k": []}], "neg": -2**53}
out = [echo(v) == v, a_b.c(), a_b.c(None, 2), a_b.c(1), echo(None)]
for bad in (2**53 + 1, 2**80, float("nan")):
    try:
        echo([bad])
    except (OverflowError, ValueError) as e:
        out.append(type(e).__name__)
out`, thinkingcore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if s := fmt.Sprint(res.Value); s != "[true 0 2 1 <nil> OverflowError OverflowError ValueError]" {
		t.Errorf("%s (last arguments %v)", s, got)
	}
}

func TestPrompt(t *testing.T) {
	each(t, func(t *testing.T, s *setup) {
		want := "# import stores, then call stores.list(...)\ndef list() -> list[dict]:\n    \"\"\"List the indexed"
		if p := s.Prompt(); !strings.HasPrefix(p, want) || strings.Count(p, "import") != 1 {
			t.Error(p)
		}
	})
}
