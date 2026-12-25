package workflow

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mind-vm/thinking-core/workflow/diagram"
)

// What the options say about a question nobody answers reaches the engine as it
// does from JavaScript.
func TestUnanswered(t *testing.T) {
	o := engineOptions(t)
	for name, c := range map[string]struct{ js, py, answers string }{
		"handed on": {
			`return approve("finance", { n: 1 }, { ttl: ms("2d"), remind: ms("1d"), then: { role: "lead", ttl: ms("1d"), remind: ms("2h") }, postpone: ms("14d") });`,
			`approve("finance", {"n": 1}, ttl="2d", remind="1d", then={"role": "lead", "ttl": "1d", "remind": "2h"}, postpone="14d")`,
			`"approve:finance": [expire, { decision: approve, role: lead }]`},
		"handed on twice": {
			`return approve("finance", null, { then: [{ role: "lead", ttl: ms("1d") }, { role: "boss", ttl: 5000 }] });`,
			`approve("finance", then=[{"role": "lead", "ttl": "1d"}, {"role": "boss", "ttl": 5000}])`,
			`"approve:finance": [expire, expire, { decision: deny, role: boss }]`},
		"not to be put off": {
			`return review("finance", { n: 1 }, { edit: ["n"], postpone: 0 });`,
			`review("finance", {"n": 1}, edit=["n"], postpone=0)`,
			`"review:finance": withdraw`},
		"no plan": {`return approve("finance", { n: 1 });`, `approve("finance", {"n": 1})`, `"approve:finance": approve`},
	} {
		t.Run(name, func(t *testing.T) {
			rest := "input: null\nanswers: { approvals: { " + c.answers + " } }"
			js := runOne(t, o, "javascript", c.js, rest)
			py := runOne(t, o, "python", "from workflow import approve, review\ndef workflow(input):\n    return "+c.py+"\n", rest)
			if js.Status != "completed" || py.Status != js.Status || string(js.Output) != string(py.Output) {
				t.Fatalf("JavaScript %s %s %s, Python %s %s %s", js.Status, js.Output, js.Failure, py.Status, py.Output, py.Failure)
			}
			if !reflect.DeepEqual(js.Approvals, py.Approvals) || len(js.Calls) != len(py.Calls) {
				t.Errorf("approvals\n%+v\n%+v", js.Approvals, py.Approvals)
			}
			for i := range js.Calls {
				a, b := js.Calls[i], py.Calls[i]
				for len(a.Args) > len(b.Args) && string(a.Args[len(a.Args)-1]) == "null" { // Python leaves out what is missing
					a.Args = a.Args[:len(a.Args)-1]
				}
				if !reflect.DeepEqual(a.Args, b.Args) {
					t.Errorf("%s\n%s\n%s", a.Name, a.Args, b.Args)
				}
			}
		})
	}
	for code, want := range map[string]string{
		`approve("a", ttl="1d", remind="2d")`:           "remind must come before the deadline",
		`approve("a", then="lead")`:                     "then says who is asked next",
		`approve("a", then={"role": "a", "ttl": "1d"})`: "was asked before",
		`approve("a", then={"role": "b"})`:              "the ttl in then",
		`review("a", {"n": 1}, postpone="soon")`:        "review: postpone: expected a duration",
	} {
		r := runOne(t, o, "python", "from workflow import approve, review\ndef workflow(input):\n    return "+code+"\n", "input: null")
		if r.Status != "failed" || !strings.Contains(r.Failure, want) {
			t.Errorf("%s: %s %q", code, r.Status, r.Failure)
		}
	}
}

// An agent that takes too long ends with an exception of its own.
func TestAgentTimeout(t *testing.T) {
	o := engineOptions(t)
	code := `from workflow import AgentError, WorkflowTimeout, agent
def workflow(input):
    try:
        return agent("a", 1, timeout="1h")
    except AgentError:
        return "failed"
    except WorkflowTimeout as e:
        return str(e)
`
	for answers, want := range map[string]string{
		`returns: one`: `"one"`,
		`error: x`:     `"failed"`,
		"llm: [ { script: 'sleep(7200000); answer(1)' } ]": `"agent(\"a\") timed out after 3600000ms and was killed"`,
	} {
		if r := runOne(t, o, "python", code, "input: null\nagents: { a: { "+answers+" } }"); string(r.Output) != want {
			t.Errorf("%s: %s %s %s", answers, r.Status, r.Output, r.Failure)
		}
	}
	p := o.Languages["python"].(*Python)
	if err := p.Check("from workflow import agent, all_of\ndef workflow(input):\n    all_of([lambda: agent('a', timeout='1h')])", map[string]bool{"a": true}); err == nil || !strings.Contains(err.Error(), "the timeout belongs to the group") {
		t.Error(err)
	}
	g, err := p.Diagram(`from workflow import agent, approve, review
def workflow(input):
    agent("a", 1, timeout="10m")
    approve("x", ttl="2d", remind="1d", then=[{"role": "lead", "ttl": "1d"}, input["next"]], postpone=0)
    review("y", {"n": 1}, then={"ttl": "1d", "role": "boss"})
`, diagram.Options{Agents: map[string]diagram.AgentInfo{"a": {}}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]any{}
	for _, n := range g.Nodes {
		for _, k := range []string{"timeout", "ttl", "remind", "then", "postpone"} {
			if v, ok := n.Data[k]; ok {
				got[n.ID+" "+k] = v
			}
		}
	}
	want := map[string]any{"/agent:a timeout": "10m", "/approval:x ttl": "2d", "/approval:x remind": "1d", "/approval:x then": []string{"lead", `input["next"]`}, "/approval:x postpone": "0", "/approval:y then": []string{"boss"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}
