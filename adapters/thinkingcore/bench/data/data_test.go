package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mind-vm/gpy"
	"github.com/mind-vm/thinking-core/bench"
)

func TestMain(m *testing.M) {
	gpy.WorkerMain()
	os.Exit(m.Run())
}

func languages(t testing.TB) []language {
	pool, err := gpy.NewPool(gpy.PoolConfig{MaxConcurrent: 2, MemoryBudget: 512 << 20})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close(context.Background()) })
	return []language{javascript(), python(pool, false), python(pool, true)}
}

func read(t testing.TB, name string) string {
	b, err := os.ReadFile(filepath.Join("solutions", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Every task must be solvable in both languages with what the model gets, and
// the scripts must agree with the answers computed in tasks.go.
func TestSolutions(t *testing.T) {
	for _, l := range languages(t) {
		ext := map[string]string{"javascript": ".js", "python": ".py"}[l.name]
		for seed := uint64(1); seed <= 4; seed++ {
			d := bench.Generate(seed)
			for _, k := range allTasks(d) {
				out, err := l.start(d)(context.Background(), read(t, "prelude"+ext)+read(t, k.ID+ext))
				if err != nil {
					t.Errorf("%s %s: %v", l.name, k.ID, err)
					continue
				}
				if ok, why := k.Check(out); !ok {
					t.Errorf("%s %s, data %d: %s", l.name, k.ID, seed, why)
				}
			}
		}
	}
}

// What a model sees must be the same in both languages: values, state,
// errors, and what happens to state after an error.
func TestSameRules(t *testing.T) {
	d := bench.Generate(1)
	steps := map[string][][3]string{ // code, expected in the output, expected in the error
		"javascript": {
			{`state.a = [1, 2]; state.n = 7; log(listCustomers({page: 8}).customers.length, listCustomers().total)`, "50 400", ""},
			{`log(state.n + 1); state.n = 99; throw new Error("boom")`, "8", "boom"},
			{`log(state.n, state.a.length)`, "7 2", ""},
			{`getCustomer("C9999")`, "", "C9999"},
			{`listInvoices({month: "2026-01", page: 99})`, "", ""},
			{`log(typeof listInvoices({status: "paid"}).invoices[0].amount_cents)`, "number", ""},
		},
		"python": {
			{`state["a"] = [1, 2]; state["n"] = 7; print(len(list_customers(page=8)["customers"]), list_customers()["total"])`, "50 400", ""},
			{"print(state['n'] + 1)\nstate['n'] = 99\nraise ValueError('boom')", "8", "boom"},
			{`print(state["n"], len(state["a"]))`, "7 2", ""},
			{`get_customer("C9999")`, "", "C9999"},
			{`list_invoices(month="2026-01", page=99)`, "", ""},
			{`print(type(list_invoices(status="paid")["invoices"][0]["amount_cents"]).__name__)`, "int", ""},
		},
	}
	for _, l := range languages(t) {
		run := l.start(d)
		for _, s := range steps[l.name] {
			out, err := run(context.Background(), s[0])
			if !strings.Contains(out, s[1]) || (err != nil) != (s[2] != "") || err != nil && !strings.Contains(err.Error(), s[2]) {
				t.Errorf("%s: %s\n got %q, %v\nwant %q, %q", l.name, s[0], out, err, s[1], s[2])
			}
			if err != nil && strings.Contains(err.Error(), "_save_state") {
				t.Errorf("%s: the error shows the hidden call: %v", l.name, err)
			}
		}
	}
}

// The loop against an endpoint that plays the model: it runs the reference
// solution and repeats what the script showed.
func TestLoop(t *testing.T) {
	var tasks = allTasks(bench.Generate(1))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Messages []message
			Tools    []struct{ Function struct{ Name string } }
		}
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &in); err != nil {
			t.Error(err)
		}
		name := in.Tools[0].Function.Name
		m := map[string]any{"role": "assistant"}
		if last := in.Messages[len(in.Messages)-1]; last.Role == "tool" {
			m["content"] = last.Content
		} else {
			ext := map[string]string{"javascript": ".js", "python": ".py"}[name]
			code := ""
			for _, k := range tasks {
				if k.Prompt == last.Content {
					code = read(t, "prelude"+ext) + read(t, k.ID+ext)
				}
			}
			args, _ := json.Marshal(map[string]string{"code": code})
			m["content"] = nil
			m["tool_calls"] = []any{map[string]any{"id": "1", "type": "function", "function": map[string]any{"name": name, "arguments": string(args)}}}
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": m}}, "usage": map[string]any{"prompt_tokens": 1000, "completion_tokens": 100}})
	}))
	defer srv.Close()
	t.Setenv("MELIOUS_API_KEY", "test")
	file := filepath.Join(t.TempDir(), "results.jsonl")
	// The first pass stops at its limit, the second finishes the rest.
	if err := test([]string{"m"}, srv.URL, file, 1, 40_000, 2, 60_000, false, false); err != nil {
		t.Fatal(err)
	}
	first, err := load(file)
	if err != nil || len(first) == 0 || len(first) == 32 {
		t.Fatalf("the limit did not stop the test: %d runs, %v", len(first), err)
	}
	if err := test([]string{"m"}, srv.URL, file, 1, 1_000_000, 2, 60_000, false, false); err != nil {
		t.Fatal(err)
	}
	all, err := load(file)
	finished := 0
	for _, r := range all {
		if r.Aborted {
			continue
		}
		finished++
		if !r.Correct || r.Turns != 2 || r.Prompt+r.Output != 2200 {
			t.Errorf("%s: correct %v (%s) %s, %d turns, %d tokens", r.key(), r.Correct, r.Why, r.Error, r.Turns, r.Prompt+r.Output)
		}
	}
	if err != nil || finished != 32 {
		t.Fatalf("got %d finished runs, want 32: %v", finished, err)
	}
}

// Without credits every request fails: the test must end, not retry each run.
func TestNoCredits(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(429)
		io.WriteString(w, `{"error":{"type":"billing_error","code":"insufficient_quota"}}`)
	}))
	defer srv.Close()
	t.Setenv("MELIOUS_API_KEY", "test")
	file := filepath.Join(t.TempDir(), "results.jsonl")
	if err := test([]string{"m"}, srv.URL, file, 1, 1_000_000, 2, 60_000, false, false); err != nil {
		t.Fatal(err)
	}
	if n := requests.Load(); n > 2 {
		t.Errorf("%d requests after the credits ran out", n)
	}
	if all, _ := load(file); len(all) != 0 {
		t.Errorf("%d runs recorded", len(all))
	}
}
