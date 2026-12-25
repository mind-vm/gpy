package workflow

import (
	"context"
	"fmt"
	"strings"
	"testing"

	engine "github.com/mind-vm/thinking-core/workflow"
	"github.com/mind-vm/thinking-core/workflow/scenario"
)

func runOne(t testing.TB, o engine.Options, language, code, rest string) scenario.Result {
	t.Helper()
	sc, err := scenario.Parse([]byte("name: x\nworkflow: w\n" + rest))
	if err != nil {
		t.Fatal(err)
	}
	rep, err := engine.Simulate(context.Background(), o, engine.SimulationInput{Scenario: sc, Agents: map[string]engine.Definition{
		"a": {ID: "a", Kind: engine.KindAgent, Version: 1, Model: "m"}, "b": {ID: "b", Kind: engine.KindAgent, Version: 1, Model: "m"}}, Definition: engine.Definition{
		ID: "w", Kind: engine.KindWorkflow, Language: language, Code: code, Agents: map[string]int{"a": 1, "b": 1}, Packs: []string{"createInvoice", "notify"}, AllowIrreversible: []string{"notify"}}})
	if err != nil {
		t.Fatal(err)
	}
	return rep.Runs[0]
}

func engineOptions(t testing.TB) engine.Options {
	o := options(t)
	return engine.Options{Capabilities: o.Capabilities, Effects: o.Effects, Languages: o.Languages}
}

func TestRun(t *testing.T) {
	o := engineOptions(t)
	for name, c := range map[string]struct{ code, rest, status, output, failure string }{
		// A script that waits is stopped where it is. It must not notice.
		"waiting cannot be caught": {code: `
from workflow import agent
def workflow(input):
    try:
        return agent("a", 1)
    except:
        return "caught"
    finally:
        create_invoice({"kunde": "x", "betrag": 1})
`, rest: "input: null\nagents: { a: { returns: one } }", status: "completed", output: `"one"`},
		// The values before a wait are the same after it.
		"runs again alike": {code: `
import random, time
from datetime import datetime
from workflow import agent
def workflow(input):
    before = [random.random(), random.randint(1, 10**9), time.time(), datetime.now().isoformat(), list({"b", "a", "c"})]
    echo = agent("a", before)
    calls = agent("b", before)
    return [echo, calls]
`, rest: "input: null\nagents: { a: { returns: one }, b: { returns: two } }", status: "completed", output: `["one","two"]`},
		"numbers": {code: `
def workflow(input):
    return [input["n"] + 1, input["f"], type(input["n"]).__name__, input["big"], "ü"]
`, rest: "input: { n: 1, f: 1.5, big: 9007199254740993 }", status: "completed", output: `[2,1.5,"int",9007199254740993,"ü"]`},
		"budget": {code: `
from workflow import agent
def workflow(input):
    return agent("a", 1, budget_micros=5000)
`, rest: "input: null\nagents: { a: { returns: one } }", status: "completed", output: `"one"`},
		"error": {code: `
def total(k):
    return k["betrag"] * 2
def workflow(input):
    return total({})
`, rest: "input: null", status: "failed", failure: "KeyError: 'betrag' (line 2)"},
		"not JSON": {code: "def workflow(input):\n    return {1, 2}\n", rest: "input: null", status: "failed", failure: "not JSON serializable"},
		"endless":  {code: "def workflow(input):\n    while True: pass\n", rest: "input: null", status: "failed", failure: "limit"},
		"a wrong role is an error, not a no": {code: `
from workflow import approve
def workflow(input):
    return approve("a b", {})
`, rest: "input: null", status: "failed", failure: "approve: the role must be"},
	} {
		t.Run(name, func(t *testing.T) {
			r := runOne(t, o, "python", strings.TrimPrefix(c.code, "\n"), c.rest)
			if r.Status != c.status || string(r.Output) != c.output || !strings.Contains(r.Failure, c.failure) {
				t.Errorf("%s %s %q", r.Status, r.Output, r.Failure)
			}
			if name == "waiting cannot be caught" {
				n := 0
				for _, c := range r.Calls {
					if c.Name == "createInvoice" {
						n++
					}
				}
				if n != 1 {
					t.Errorf("%d invoices", n)
				}
			}
		})
	}
}

// A workflow runs again from the top after every wait, so n agents in a row
// cost n*n/2 answered calls. This is the part where Python could be slower.
func BenchmarkAgentsInARow(b *testing.B) {
	o := engineOptions(b)
	for _, n := range []int{1, 10, 20} {
		for lang, code := range map[string]string{
			"javascript": fmt.Sprintf(`let s = 0; for (let i = 0; i < %d; i++) { s += agent("a", i).length; } return s;`, n),
			"python":     fmt.Sprintf("from workflow import agent\ndef workflow(input):\n    s = 0\n    for i in range(%d):\n        s += len(agent(\"a\", i))\n    return s\n", n),
		} {
			b.Run(fmt.Sprintf("%s/%d", lang, n), func(b *testing.B) {
				for b.Loop() {
					if r := runOne(b, o, lang, code, "input: null\nagents: { a: { returns: one } }"); string(r.Output) != fmt.Sprint(3*n) {
						b.Fatalf("%s %q", r.Output, r.Failure)
					}
				}
			})
		}
	}
}
