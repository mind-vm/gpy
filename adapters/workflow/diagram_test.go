package workflow

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mind-vm/gpy/adapters/thinkingcore"
	engine "github.com/mind-vm/thinking-core/workflow"
	"github.com/mind-vm/thinking-core/workflow/diagram"
	"github.com/mind-vm/thinking-core/workflow/scenario"
)

// runDrawn simulates a script and draws it. It returns the diagram and the
// nodes the calls of the run were made at, each once in a row.
func runDrawn(t *testing.T, code, rest string) (*diagram.Graph, []string) {
	t.Helper()
	o := engineOptions(t)
	d := engine.Definition{ID: "w", Kind: engine.KindWorkflow, Language: "python", Code: code, Agents: map[string]int{"a": 1, "b": 1},
		Packs: []string{"createInvoice", "notify", "crm.lookup"}, AllowIrreversible: []string{"notify"}}
	g, err := engine.DiagramOf(o, d, nil)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := scenario.Parse([]byte("name: x\nworkflow: w\n" + rest))
	if err != nil {
		t.Fatal(err)
	}
	rep, err := engine.Simulate(context.Background(), o, engine.SimulationInput{Scenario: sc, Definition: d})
	if err != nil {
		t.Fatal(err)
	}
	r := rep.Runs[0]
	if r.Status != "completed" {
		t.Fatalf("%s %s", r.Status, r.Failure)
	}
	var path []string
	for _, c := range r.Calls {
		if c.Agent != "" {
			continue
		}
		var at []diagram.Pos
		for _, s := range c.Sites {
			at = append(at, diagram.Pos{Line: s[0], Col: s[1]})
		}
		id, ok := g.Locate(at)
		if !ok {
			t.Errorf("%s at %v is nowhere in the diagram", c.Name, c.Sites)
		}
		if len(path) == 0 || path[len(path)-1] != id {
			path = append(path, id)
		}
	}
	for _, b := range r.Branches {
		if _, ok := g.WhenAt(diagram.Pos{Line: b.Line, Col: b.Col}); !ok {
			t.Errorf("when(%q) at %d:%d is nowhere in the diagram", b.Label, b.Line, b.Col)
		}
	}
	return g, path
}

// What only Python has: elif, match, with, loops and try with else, a branch
// for every item, and calls through helpers.
func TestDiagramOfPython(t *testing.T) {
	g, path := runDrawn(t, `import io
import crm as kunden
from crm import lookup
from workflow import agent, all_of, stage, when, AgentError

def book(k):
    """Bucht."""
    return create_invoice({"kunde": k, "betrag": 1})

def workflow(input):
    k = kunden.lookup(input["id"])["name"]; lookup("ü"); lookup("b")
    if when("groß", input["n"] > 100):
        agent("a", 1)
    elif when("mittel", input["n"] > 10):
        agent("b", f"{k} {len(k)}")
    stage("je Teil")
    for x in input["teile"]:
        match when("Art", x):
            case "buch" | "heft":
                book(x)
            case str() if len(x) > 3:
                agent("a", x)
            case _:
                break
    else:
        agent("b", "alle")
    alle = all_of([lambda x=x: agent("a", x) for x in input["teile"]], timeout="2h")
    stage("Schluss")
    try:
        with io.StringIO() as f:
            r = agent("b", (
                "zwei Zeilen"))
    except AgentError as e:
        notify("x@example.org", "Fehler", str(e))
    except ValueError:
        raise
    else:
        book("ü"); book(r)
    return {"alle": alle}
`, `input: { id: "1", n: 50, teile: [buch, karte, heft] }
agents: { a: { returns: one }, b: { returns: two } }
functions:
  crm.lookup: { returns: { name: "Ä" } }
  createInvoice: { returns: { id: "1" } }
`)
	want := []string{
		"/code:crm.lookup", "/code:crm.lookup#2", "/code:crm.lookup#3", "/agent:b",
		"je Teil/stage:je Teil", "je Teil/code:1", "je Teil/agent:a", "je Teil/code:1", "je Teil/agent:b",
		"je Teil/agent:a#2", "je Teil/fork:1",
		"Schluss/stage:Schluss", "Schluss/agent:b", "Schluss/code:2", // code:1 opens the file
	}
	if !slices.Equal(path, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(path, "\n"), strings.Join(want, "\n"))
	}
	labels := map[string][]string{}
	for id, arms := range g.Branches {
		for _, a := range arms {
			labels[id] = append(labels[id], a.Handle)
		}
	}
	for id, want := range map[string][]string{
		"/branch:groß":                       {"when:groß", "else"},
		"/branch:mittel":                     {"when:mittel", "else"},
		"je Teil/branch:Art":                 {`when:"buch" | "heft"`, "when:str() if len(x) > 3", "else"},
		"Schluss/branch:bei Fehler":          {"when:bei Fehler: AgentError", "when:bei Fehler: ValueError", "else"},
		`je Teil/branch:x in input["teile"]`: {`when:x in input["teile"]`, "else"},
	} {
		if !slices.Equal(labels[id], want) {
			t.Errorf("%s: %q, want %q (all: %q)", id, labels[id], want, labels)
		}
	}
	for _, n := range g.Nodes {
		if n.ID == "je Teil/agent:a#2" && n.Data["each"] != `x in input["teile"]` || n.ID == "je Teil/fork:1" && n.Data["timeout"] != "2h" {
			t.Errorf("%s: %v", n.ID, n.Data)
		}
	}
	if len(g.Warnings) > 0 {
		t.Error(g.Warnings)
	}
}

func TestDiagramRefuses(t *testing.T) {
	p := newPython(t, Config{Funcs: []thinkingcore.Func{{Name: "crm.lookup", Signature: "def lookup(id: str) -> dict"}}})
	if _, err := p.Diagram("def workflow(input):\n    if input: pass", diagram.Options{}); err == nil || !strings.Contains(err.Error(), "line 2:") {
		t.Error(err)
	}
	// A name of its own is not the function of the host.
	g, err := p.Diagram("from crm import lookup\nlookup = str\ndef workflow(input):\n    return lookup(input)", diagram.Options{})
	if err != nil || len(g.Nodes) != 1 {
		t.Errorf("%v %v", g, err)
	}
}

// The label of a branch is the author's. What is compared, and what a function
// is called with, comes from the code.
func TestDiagramSaysWhatTheCodeDoes(t *testing.T) {
	_, _, funcs := mailHost(nil)
	p := newPython(t, Config{Funcs: funcs})
	g, err := p.Diagram(`from decimal import Decimal
from workflow import approve, review, when
GRENZE = 1000
SATZ: Decimal = Decimal("0.19") * 2
n = 1
def netto(k, SATZ2=n):
    return k
def workflow(input):
    n = 2
    if when("über 100 Euro", input["betrag"] > GRENZE and n <= SATZ):
        create_complaint(input["von"], beschreibung=f"Fall {n}")
    elif when("leer", not input.get("text")):
        send_mail(*input["mail"])
    if when("abgelehnt", not approve("finance", input, ttl="2d")):
        return "nein"
    if when("frei", review("sales", {"a": 1})["approved"]):
        return "ja"
`, diagram.Options{Effects: map[string]bool{"sendMail": true}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, n := range g.Nodes {
		if c, ok := n.Data["condition"]; ok {
			got[n.ID] = c.(string)
		}
		if a, ok := n.Data["args"]; ok {
			got[n.ID] = strings.Join(a.([]string), "; ")
		}
	}
	want := map[string]string{
		"/branch:über 100 Euro": "input.betrag > GRENZE (1000) und n ≤ SATZ (Decimal(„0.19“) × 2)",
		"/branch:leer":          "nicht input.text",
		"/code:createComplaint": "kunde: input.von; beschreibung: „Fall {n}“",
		"/effect:sendMail":      "*input.mail",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	for id, arms := range map[string]string{"/approval:finance": "rejected", "/approval:sales": "approved"} {
		if !slices.ContainsFunc(g.Edges, func(e *diagram.Edge) bool {
			return e.Source == id && e.SourceHandle == arms && strings.HasPrefix(e.Target, "/end:")
		}) {
			t.Errorf("%s has no way %s to an end", id, arms)
		}
	}
	if len(g.Warnings) > 0 {
		t.Error(g.Warnings)
	}
}
