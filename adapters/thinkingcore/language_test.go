package thinkingcore

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mind-vm/gpy"
	"github.com/mind-vm/thinking-core/sandbox"
)

func newPool(t *testing.T) *gpy.Pool {
	p, err := gpy.NewPool(gpy.PoolConfig{MaxConcurrent: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close(context.Background()) })
	return p
}

func TestLanguage(t *testing.T) {
	calls := 0
	newSandbox := func() *sandbox.Sandbox {
		return sandbox.New(sandbox.Pack{Name: "shop", Funcs: []sandbox.FuncSpec{{Name: "shop.price", Class: sandbox.Compute,
			Handler: func(c sandbox.Call) (any, error) { calls++; return c.Int(0, 0) * 2, nil }}}})
	}
	l, err := NewLanguage(Config{Pool: newPool(t), Funcs: []Func{
		{Name: "shop.price", Signature: "def price(id: int) -> int", Doc: "Price in cents."},
		{Name: "gone.away", Signature: "def away() -> int", Doc: "Not in this sandbox."},
	}})
	if err != nil {
		t.Fatal(err)
	}
	sb := newSandbox()
	if api := l.API(sb); !strings.Contains(api, "# import shop, then call shop.price(...)\ndef price(id: int) -> int") || strings.Contains(api, "away") {
		t.Errorf("API:\n%s", api)
	}
	state := json.RawMessage(`{"customer": {"id": 7, "tags": ["a"]}}`)
	if got := l.Shape(state); got != "customer: {id: int, tags: list[str] (1)}" {
		t.Errorf("shape %q", got)
	}
	steps := []struct{ src, logs, err, answer, shape string }{
		{"import shop\nfrom collections import Counter\nn = shop.price(customer['id'])\nc = Counter('aab')\ndef twice(x): return 2 * x\nprint(n, twice(n))", "14 28", "", "", "c: Counter[str, int] (2)\ncustomer: {id: int, tags: list[str] (1)}\nn: int"},
		{"print(c['a'], shop.price(n), Counter('x'))", "2 28 Counter({'x': 1})", "", "", ""},
		{"print(twice(2))", "", "the script was checked and not run:\nscript.py:1:7: error: name 'twice' is not defined: it was not kept from the earlier script (function), define it again [undefined-name]\n    print(twice(2))", "", ""},
		{"n = 5\nprint('before')\nm = n / 0", "before", "ZeroDivisionError: division by zero\nscript.py, line 3, in <module>\n    m = n / 0", "", "c: Counter[str, int] (2)\ncustomer: {id: int, tags: list[str] (1)}\nn: int"},
		{"n = 6\nwhile True: pass", "", "limit exceeded", "", ""},
		{"print(n)", "5", "", "", ""},
		{"big = 'x' * 5_000_000", "", "over the limit of 4194304", "", ""},
		{"answer({'n': n})", "", "", "{\n  \"n\": 5\n}", ""},
		{"answer('done')", "", "", "done", ""},
	}
	for i, s := range steps {
		if i == 3 {
			sb = newSandbox() // another process
		}
		logs, next, err := l.Run(context.Background(), sb, s.src, state, 0)
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		if logs != s.logs || (msg == "") != (s.err == "") || !strings.Contains(msg, s.err) {
			t.Fatalf("%d: %s\n got %q, %q\nwant %q, %q", i, s.src, logs, msg, s.logs, s.err)
		}
		answer, _ := sb.TakeAnswer()
		if strings.Join(strings.Fields(answer), "") != strings.Join(strings.Fields(s.answer), "") {
			t.Errorf("%d: answer %q, want %q", i, answer, s.answer)
		}
		if next != nil {
			state = next
		}
		if got := l.Shape(state); s.shape != "" && got != s.shape {
			t.Errorf("%d: shape\n%s\nwant\n%s", i, got, s.shape)
		}
	}
	if calls != 2 {
		t.Errorf("%d calls", calls)
	}
	// The clock and the dice belong to the turn: the same script sees the
	// same again.
	var seen []string
	for range 2 {
		sb.SetDeterminism(&sandbox.Determinism{Start: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Seed: 9})
		logs, _, err := l.Run(context.Background(), sb, "import random, datetime\nprint(datetime.datetime.now(), random.random())", nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, logs)
	}
	if seen[0] != seen[1] || !strings.HasPrefix(seen[0], "2026-01-02 03:04:05") {
		t.Errorf("got %q", seen)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, next, err := l.Run(ctx, sb, "x = 1", nil, 0); !errors.Is(err, context.Canceled) || next != nil {
		t.Errorf("got %s, %v", next, err)
	}
	// Variables of another version.
	_, next, err := l.Run(context.Background(), sb, "x = 1", json.RawMessage(`{"__vars": "YWJj", "k": 1}`), 0)
	if err == nil || string(next) != `{"k":1}` {
		t.Errorf("got %s, %v", next, err)
	}
}
