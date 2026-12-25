package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mind-vm/gpy/adapters/thinkingcore"
	"github.com/mind-vm/thinking-core/agentloop"
	"github.com/mind-vm/thinking-core/sandbox"
	engine "github.com/mind-vm/thinking-core/workflow"
	"github.com/mind-vm/thinking-core/workflow/cmd/workflow/cli"
	"github.com/mind-vm/thinking-core/workflow/scenario"
)

var update = flag.Bool("update", false, "write the golden files anew")

// mailHost is the application of the mail example: complaints go into a table,
// answers go out by mail. send is called for every mail; nil sends nothing.
func mailHost(send func(to, subject, text string)) (map[string]agentloop.Capability, map[string]engine.Effect, []thinkingcore.Func) {
	complaint := sandbox.Pack{Name: "createComplaint", Description: "records a complaint",
		Prompt: "declare function createComplaint(kunde: string, beschreibung: string, bestellnummer?: string): { id: string };",
		Funcs: []sandbox.FuncSpec{{Name: "createComplaint", Class: sandbox.Write,
			Validate: func(c sandbox.Call) error {
				if c.String(0) == "" || c.String(1) == "" {
					return errors.New("createComplaint: kunde and beschreibung must not be empty")
				}
				return nil
			},
			Handler: func(sandbox.Call) (any, error) { return map[string]any{"id": "F-0001"}, nil },
			Simulate: func(_ sandbox.Call, st *sandbox.SimState) (any, error) {
				return map[string]any{"id": fmt.Sprintf("F-%04d", st.Next("fall"))}, nil
			}}}}
	mail := engine.Effect{Class: sandbox.Irreversible,
		Prompt: "declare function sendMail(an: string, betreff: string, text: string): { status: string };",
		Targets: func(a []any) []string {
			if len(a) == 0 {
				return nil
			}
			return []string{fmt.Sprint(a[0])}
		},
		Deliver: func(_ context.Context, d engine.Delivery) error {
			var a []string
			if err := json.Unmarshal(d.Args, &a); err != nil || len(a) != 3 {
				return engine.Permanent(fmt.Errorf("sendMail: %s", d.Args))
			}
			if send != nil {
				send(a[0], a[1], a[2])
			}
			return nil
		}}
	return map[string]agentloop.Capability{"createComplaint": {Name: "createComplaint", Description: complaint.Description,
			Build: func(agentloop.BuildContext) ([]sandbox.Pack, error) { return []sandbox.Pack{complaint}, nil }}},
		map[string]engine.Effect{"sendMail": mail},
		[]thinkingcore.Func{
			{Name: "createComplaint", Signature: "def create_complaint(kunde: str, beschreibung: str, bestellnummer: str | None = None) -> dict", Doc: `Records a complaint and returns {"id": str}.`},
			{Name: "sendMail", Signature: "def send_mail(an: str, betreff: str, text: str) -> dict", Doc: "Sends a mail to one address."},
		}
}

func proposeCheck(t *testing.T, o cli.Options, dir, id, scenarios, criteria string) engine.ProposalCheck {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cli.Run(context.Background(), []string{"propose-check", "--file", filepath.Join(dir, id+".json"), "--definitions", dir, "--scenarios", scenarios, "--criteria", criteria}, &stdout, &stderr, o)
	var pc engine.ProposalCheck
	if err := json.Unmarshal(stdout.Bytes(), &pc); err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	return pc
}

// verdict is a check without what must differ between languages.
func verdict(t *testing.T, pc engine.ProposalCheck) any {
	t.Helper()
	pc.Coverage.CodeHash = ""
	for i := range pc.Mutants {
		pc.Mutants[i].Line = 0
	}
	b, err := json.Marshal(pc)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// pythonExample is the lead example with its script in Python.
func pythonExample(t *testing.T) string {
	t.Helper()
	example, dir := filepath.Join(engineDir, "examples", "rechnungsfreigabe"), t.TempDir()
	for _, f := range []string{"klassifizieren.json", "anschreiben.json"} {
		write(t, filepath.Join(dir, f), read(t, example, f))
	}
	var def map[string]any
	if err := json.Unmarshal([]byte(read(t, example, "rechnungsfreigabe.json")), &def); err != nil {
		t.Fatal(err)
	}
	def["language"], def["code_file"] = "python", "workflow.py"
	b, _ := json.Marshal(def)
	write(t, filepath.Join(dir, "rechnungsfreigabe.json"), string(b))
	write(t, filepath.Join(dir, "workflow.py"), read(t, "testdata", "rechnungsfreigabe", "workflow.py"))
	return dir
}

// The engine judges a proposal in Python as the same one in JavaScript: the
// same counter-tests, caught by the same scenarios, and the same gaps if a
// scenario is missing.
func TestProposalCheck(t *testing.T) {
	o := options(t)
	example, py := filepath.Join(engineDir, "examples", "rechnungsfreigabe"), pythonExample(t)
	criteria := write(t, filepath.Join(t.TempDir(), "criteria.json"), `[{"id": "K1", "text": "a"}, {"id": "K2", "text": "b"}]`)
	for name, skip := range map[string]string{"all": "", "no limit": "genau_10000.yaml", "no refusal": "ueber_limit_abgelehnt.yaml"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			files, _ := filepath.Glob(filepath.Join(example, "scenarios", "*.yaml"))
			for _, f := range files {
				if filepath.Base(f) != skip {
					write(t, filepath.Join(dir, filepath.Base(f)), read(t, f))
				}
			}
			a, b := proposeCheck(t, o, example, "rechnungsfreigabe", dir, criteria), proposeCheck(t, o, py, "rechnungsfreigabe", dir, criteria)
			if !b.MutantsRun || len(b.Mutants) < 6 {
				t.Errorf("counter-tests: %+v", b.Mutants)
			}
			for _, m := range b.Mutants {
				if m.Outcome == engine.MutantInvalid {
					t.Errorf("%s could not be tested", m.Label)
				}
			}
			same(t, verdict(t, a), verdict(t, b))
		})
	}
}

func TestMutants(t *testing.T) {
	p := newPython(t, Config{Funcs: []thinkingcore.Func{{Name: "crm.mail", Signature: "def mail(to: str) -> None"}, {Name: "notify", Signature: "def notify(to: str) -> None"}}})
	code := `import crm
from workflow import agent, all_of, approve, review, when
def workflow(input):
    ü = "ü"; n = input["n"]
    if when("ü", (0 < n
            <= 10) and "ä" != ü):  # n > 1
        crm.mail("a > b")
    [ok] = all_of([lambda: approve("boss")])
    if when("nein", condition=not ok):
        notify("x")
    r = review("sales", {"a": 1}, edit=["a"])
    review("sales", confirm=["to"], data={"to": "x"})
`
	var got []string
	lines := strings.Split(code, "\n")
	for _, m := range p.Mutants(code, []string{"crm.mail", "notify"}) {
		change := ""
		for i, l := range strings.Split(m.Code, "\n") {
			if l != lines[i] {
				change += " | " + strings.TrimSpace(l)
			}
		}
		got = append(got, fmt.Sprintf("%s %d %s%s", m.ID, m.Line, m.Label, change))
	}
	want := []string{
		`M1 5 Bedingung von 'ü' umgekehrt | if when("ü", not ((0 < n | <= 10) and "ä" != ü)):  # n > 1`,
		`M2 5 Grenze von 'ü' (< statt <=) | if when("ü", (0 <= n`,
		`M3 6 Grenze von 'ü' (<= statt <) | < 10) and "ä" != ü):  # n > 1`,
		`M4 7 Aufruf von crm.mail entfällt | None`,
		`M5 8 Freigabe 'boss' wird immer erteilt | [ok] = all_of([lambda: bool(1)])`,
		`M6 9 Bedingung von 'nein' umgekehrt | if when("nein", condition=not (not ok)):`,
		`M7 10 Aufruf von notify entfällt | None`,
		`M8 11 Freigabe 'sales' wird immer erteilt | r = {"approved": True, "data": ({"a": 1}), "edited": [], "expired": False, "withdrawn": False, "reason": ""}`,
		`M9 11 Änderung bei der Freigabe 'sales' geht verloren | r = {**review("sales", {"a": 1}, edit=["a"]), "data": ({"a": 1}), "edited": []}`,
		`M10 12 Freigabe 'sales' wird immer erteilt | {"approved": True, "data": ({"to": "x"}), "edited": [], "expired": False, "withdrawn": False, "reason": ""}`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, m := range p.Mutants(code, []string{"crm.mail", "notify"}) {
		if err := p.Check(m.Code, nil); err != nil {
			t.Errorf("%s: %v", m.ID, err)
		}
	}
}

// What the assistant reads. The example in it must be a workflow.
func TestCatalog(t *testing.T) {
	_, _, funcs := mailHost(nil)
	p := newPython(t, Config{Funcs: append(funcs, thinkingcore.Func{Name: "crm.lookup", Signature: "def lookup(id: str) -> dict:"})})
	got := p.Catalog(engine.Catalog{
		Agents: []engine.CatalogAgent{
			{Name: "einordnen", Description: "Ordnet ein.\nMehr.", Schema: json.RawMessage(`{"type":"object","required":["art","n"],"properties":{"art":{"enum":["ä","b"]},"n":{"type":"integer"},"teile":{"type":"array","items":{"type":"string"}}}}`)},
			{Name: "frei"},
		},
		Packs:   []engine.CatalogPack{{Name: "createComplaint", Funcs: []string{"createComplaint: write"}}, {Name: "crm", Funcs: []string{"crm.lookup: read", "crm.drop: irreversible"}}},
		Effects: []engine.CatalogEffect{{Name: "sendMail", Class: "irreversible"}},
		Roles:   []string{"kundenservice"},
	})
	golden := filepath.Join("testdata", "catalog.golden.txt")
	if *update {
		write(t, golden, got)
	}
	if want := read(t, golden); got != want {
		t.Errorf("the catalog changed; run with -update and read the diff\n%s", got)
	}
	if err := p.Check(guideExample(t, "# Example:\n#\n"), map[string]bool{"classify": true}); err != nil {
		t.Errorf("the example: %v", err)
	}
	_, loop, _ := strings.Cut(guide, "timeout of its own:\n")
	loop, _, ok := strings.Cut(loop, "\n#\n")
	loop = "from workflow import agent, all_of, AgentError, WorkflowTimeout\ndef workflow(input):\n    failed = []\n    for x in input:\n" +
		strings.ReplaceAll("\n"+loop, "\n# ", "\n    ") + "\n    return failed\n"
	if err := p.Check(loop, map[string]bool{"read": true}); !ok || err != nil {
		t.Errorf("the loop: %v\n%s", err, loop)
	}
	for w := range words {
		if !strings.Contains(guide, "def "+w+"(") {
			t.Errorf("the guide does not mention %s", w)
		}
	}
}

// guideExample is the script in the guide after head.
func guideExample(t *testing.T, head string) string {
	t.Helper()
	_, s, ok := strings.Cut(guide, head)
	if !ok {
		t.Fatalf("the guide has no %q", head)
	}
	if i := strings.Index(s, "# from workflow import"); i >= 0 {
		s = s[i:]
	}
	var b strings.Builder
	for l := range strings.Lines(s) {
		code := strings.TrimPrefix(strings.TrimPrefix(l, "#"), " ")
		if b.Len() > 0 && strings.TrimSpace(code) != "" && code[0] != ' ' && !strings.HasPrefix(code, "def ") && !strings.HasPrefix(code, "LIMIT") {
			break // the text after the script
		}
		b.WriteString(code)
	}
	return b.String()
}

// The draft in the guide is one the engine finds ready: a model copies it.
func TestGuideDraft(t *testing.T) {
	_, line, ok := strings.Cut(guide, "\n# {\"description\"")
	line, _, _ = strings.Cut(line, "\n")
	var def map[string]any
	if err := json.Unmarshal([]byte(strings.Replace(`{"description"`+line, `"code": code`, `"code": ""`, 1)), &def); !ok || err != nil {
		t.Fatalf("no draft in the guide: %v", err)
	}
	delete(def, "code")
	def["id"], def["kind"], def["language"], def["code_file"] = "requests", "workflow", "python", "workflow.py"
	dir, scenarios := t.TempDir(), t.TempDir()
	b, _ := json.Marshal(def)
	write(t, filepath.Join(dir, "requests.json"), string(b))
	write(t, filepath.Join(dir, "workflow.py"), guideExample(t, "# Example with functions"))
	write(t, filepath.Join(dir, "read_request.json"), `{"id": "read_request", "model": "test", "system_prompt": "x",
		"output_schema": {"type": "object", "required": ["request"], "properties": {"request": {"type": "boolean"}, "answer": {"type": "string"}}}}`)
	for name, rest := range map[string]string{
		"changed": `"agents": {"read_request": {"returns": {"request": true, "answer": "Draft."}}},
			"answers": {"approvals": {"review:sales": {"decision": "approve", "edits": {"text": "It costs 20 EUR."}}}},
			"expect": {"status": "completed", "output": {"result": "answered"}, "approvals": [{"call": "review:sales"}],
				"effects": [{"call": "createTask", "contains": "ada@example.org", "count": 1}, {"call": "sendMail", "target": "ada@example.org", "contains": "It costs 20 EUR.", "count": 1}]}`,
		"denied": `"agents": {"read_request": {"returns": {"request": true, "answer": "Draft."}}},
			"answers": {"approvals": {"review:sales": "deny"}},
			"expect": {"status": "completed", "output": {"result": "not answered"}, "never": ["sendMail"]}`,
		"no_request": `"agents": {"read_request": {"returns": {"request": false}}},
			"expect": {"status": "completed", "output": {"result": "not a request"}, "never": ["createTask", "sendMail"]}`,
	} {
		write(t, filepath.Join(scenarios, name+".yaml"), `{"name": "`+name+`", "workflow": "requests", "criteria": ["K1"],
			"input": {"from": "ada@example.org", "text": "What does it cost?"}, `+rest+`}`)
	}
	task := sandbox.Pack{Name: "createTask", Description: "adds a task", Prompt: "declare function createTask(list: string, text: string): { id: string };",
		Funcs: []sandbox.FuncSpec{{Name: "createTask", Class: sandbox.Write,
			Handler:  func(sandbox.Call) (any, error) { return map[string]any{"id": "1"}, nil },
			Simulate: func(sandbox.Call, *sandbox.SimState) (any, error) { return map[string]any{"id": "1"}, nil }}}}
	caps := map[string]agentloop.Capability{"createTask": {Name: "createTask", Description: task.Description,
		Build: func(agentloop.BuildContext) ([]sandbox.Pack, error) { return []sandbox.Pack{task}, nil }}}
	_, effects, _ := mailHost(nil)
	o := cli.Options{Capabilities: caps, Effects: effects, Languages: map[string]engine.Language{"python": newPython(t, Config{Funcs: []thinkingcore.Func{
		{Name: "createTask", Signature: "def create_task(list: str, text: str) -> dict"},
		{Name: "sendMail", Signature: "def send_mail(to: str, subject: str, text: str) -> dict"}}})}}
	pc := proposeCheck(t, o, dir, "requests", scenarios, write(t, filepath.Join(t.TempDir(), "criteria.json"), `[{"id": "K1", "text": "a"}]`))
	if pc.Status != engine.CheckReady || len(pc.Mutants) < 5 {
		t.Errorf("%s %q %+v", pc.Status, pc.Blockers, pc.Mutants)
	}
}

func mailOptions(t testing.TB) cli.Options {
	caps, effects, funcs := mailHost(nil)
	return cli.Options{Capabilities: caps, Effects: effects, Languages: map[string]engine.Language{"python": newPython(t, Config{Funcs: funcs})}}
}

func TestMailExample(t *testing.T) {
	dir := filepath.Join("testdata", "kundenmail")
	pc := proposeCheck(t, mailOptions(t), dir, "kundenmail", filepath.Join(dir, "scenarios"), filepath.Join(dir, "criteria.json"))
	if pc.Status != engine.CheckReady || len(pc.Scenarios) != 5 || len(pc.Mutants) != 5 {
		t.Errorf("%s %q %+v", pc.Status, pc.Blockers, pc.Mutants)
	}
}

// A new workflow in Python on its whole way: criteria, a person confirms them,
// somebody else writes the scenarios, a draft that is not good enough, a
// better one, and a person publishes it.
func TestPropose(t *testing.T) {
	db := newDatabase(t)
	ctx := context.Background()
	caps, effects, funcs := mailHost(nil)
	e, err := engine.New(engine.Options{Pool: db, LLM: model{}, Capabilities: caps, Effects: effects, Workers: 2, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Languages: map[string]engine.Language{"python": newPython(t, Config{Funcs: funcs})}, Authoring: &engine.Authoring{Packs: []string{"createComplaint", "sendMail"}, Language: "python"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.StartWorker(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		if err := e.StopAndCancel(ctx); err != nil {
			t.Error(err)
		}
	}()
	tenant, _, err := e.CreateTenant(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join("testdata", "kundenmail")
	mailAgents(t, e, tenant.ID, "test")
	tools := func(name string) *engine.AuthorTools {
		a, err := e.AuthorTools(tenant.ID, engine.Actor{Name: name, Roles: []string{engine.AuthorRole, "simulator"}})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	author, tester, boss := tools("anna"), tools("tom"), engine.Actor{Name: "paula", Roles: []string{engine.PublisherRole}}
	must := func(v any, err error) map[string]any {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		m, _ := v.(map[string]any)
		return m
	}
	if c, err := author.Catalog(ctx); err != nil || !strings.Contains(c.(string), "def create_complaint(") || !strings.Contains(c.(string), `agent("einordnen", input) -> {"art": "reklamation" |`) {
		t.Errorf("catalog %v %v", c, err)
	}
	var criteria []engine.Criterion
	if err := json.Unmarshal([]byte(read(t, dir, "criteria.json")), &criteria); err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, c := range criteria {
		texts = append(texts, c.Text)
	}
	id := must(author.OpenCase(ctx, engine.OpenCaseSpec{DefinitionID: "kundenmail", Intent: "Kundenmails beantworten", Criteria: texts}, ""))["id"].(string)
	c, err := e.Case(ctx, tenant.ID, boss, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.ConfirmCriteria(ctx, tenant.ID, boss, id, c.CriteriaHash); err != nil {
		t.Fatal(err)
	}
	submit := func(names ...string) {
		var list []*scenario.Scenario
		for _, n := range names {
			sc, err := scenario.Parse([]byte(read(t, dir, "scenarios", n+".yaml")))
			if err != nil {
				t.Fatal(err)
			}
			list = append(list, sc)
		}
		must(tester.SubmitScenarios(ctx, id, list, ""))
	}
	submit("anfrage", "freigegeben", "abgelehnt", "eingeschleust")

	code := read(t, dir, "workflow.py")
	draft := map[string]any{"description": "Beantwortet Kundenmails", "code": code, "agents": []any{"einordnen", "antwort"}, "packs": []any{"createComplaint", "sendMail"}, "allow_irreversible": []any{"sendMail"}}
	bad := map[string]any{}
	for k, v := range draft {
		bad[k] = v
	}
	bad["code"] = strings.Replace(code, `if when("nicht freigegeben", not r["approved"]):`, `if not r["approved"]:`, 1)
	if r := must(author.CheckWorkflow(ctx, id, bad)); r["ok"] != false || !strings.Contains(fmt.Sprint(r["problems"]), "write the condition of if as when(") {
		t.Errorf("a branch without a label: %v", r)
	}
	propose := func(d map[string]any) engine.Proposal {
		t.Helper()
		p := must(author.Propose(ctx, id, d, ""))
		var out engine.Proposal
		until(t, "the check", func() bool {
			if out, err = e.Proposal(ctx, tenant.ID, boss, p["id"].(string)); err != nil {
				t.Fatal(err)
			}
			return out.Status != engine.ProposalChecking
		})
		return out
	}
	// Sends without asking: the scenarios notice.
	bad["code"] = strings.Replace(code, `if when("nicht freigegeben", not r["approved"]):`, `if when("nicht freigegeben", False):`, 1)
	if p := propose(bad); p.Status != engine.ProposalBlocked || !strings.Contains(fmt.Sprint(p.Check.Blockers), "scenario abgelehnt fails") {
		t.Errorf("a draft that ignores the answer: %s %v", p.Status, p.Check)
	}
	p := propose(draft)
	if p.Status != engine.ProposalReady || !p.Check.MutantsRun || len(p.Check.Mutants) != 5 {
		t.Fatalf("%s %+v", p.Status, p.Check)
	}
	r, err := e.Review(ctx, tenant.ID, boss, p.ID)
	if err != nil || !strings.Contains(r.Mermaid, "Reklamation") || !strings.Contains(r.Diff, "+def workflow(input):") {
		t.Errorf("review %v %q", err, r.Diff)
	}
	if p, err = e.PublishProposal(ctx, tenant.ID, boss, p.ID); err != nil || p.Status != engine.ProposalPublished {
		t.Fatal(p.Status, err)
	}
	if d, err := e.GetDefinition(ctx, tenant.ID, "kundenmail", 0); err != nil || d.Language != "python" || d.Code != code {
		t.Errorf("%q %v", d.Language, err)
	}
}

// mailAgents publishes the agents of the mail example. An empty name of a
// model keeps theirs.
func mailAgents(t testing.TB, e *engine.Engine, tenant, model string) {
	t.Helper()
	for _, name := range []string{"einordnen", "antwort"} {
		b, err := os.ReadFile(filepath.Join("testdata", "kundenmail", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var d struct {
			Description string
			System      string          `json:"system_prompt"`
			Schema      json.RawMessage `json:"output_schema"`
		}
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatal(err)
		}
		if _, err := e.PutDefinition(context.Background(), tenant, engine.Definition{ID: name, Description: d.Description, Model: model, SystemPrompt: d.System, OutputSchema: d.Schema}); err != nil {
			t.Fatal(err)
		}
	}
}

// A loop with a handler for each error: the scenarios can show every way.
func TestProposalWithLoop(t *testing.T) {
	o := mailOptions(t)
	code := `from workflow import AgentError, WorkflowTimeout, agent
def workflow(input):
    out = []
    for m in input["mails"]:
        try:
            r = agent("einordnen", m, timeout="1h")
        except AgentError:
            out.append("gescheitert")
            continue
        except WorkflowTimeout:
            out.append("zu langsam")
            continue
        out.append(r["art"])
    return out
`
	good, bad, slow := `{ returns: { art: anfrage, zusammenfassung: x } }`, `{ error: kaputt }`, `llm: [ { script: 'sleep(7200000); answer({ art: "anfrage", zusammenfassung: "x" })' } ]`
	agents := map[string]engine.Definition{"einordnen": {ID: "einordnen", Kind: engine.KindAgent, Version: 1, Model: "m",
		OutputSchema: json.RawMessage(`{"type":"object","required":["art","zusammenfassung"],"properties":{"art":{"type":"string"},"zusammenfassung":{"type":"string"}}}`)}}
	check := func(answers ...string) string {
		t.Helper()
		in := engine.CheckInput{Agents: agents, Criteria: []engine.Criterion{{ID: "K1", Text: "x"}},
			Definition: engine.Definition{ID: "w", Kind: engine.KindWorkflow, Language: "python", Code: code, Agents: map[string]int{"einordnen": 1}}}
		for i, a := range answers {
			sc, err := scenario.Parse([]byte(fmt.Sprintf("name: s%d\nworkflow: w\ncriteria: [K1]\ninput: { mails: [1, 2] }\nagents: { einordnen: { %s } }\nexpect: { status: completed }", i, a)))
			if err != nil {
				t.Fatal(err)
			}
			in.Scenarios = append(in.Scenarios, sc)
		}
		pc, err := engine.CheckProposal(context.Background(), engine.Options{Languages: o.Languages}, in)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(pc.Blockers, "; ")
	}
	if got := check("sequence: ["+good+", "+bad+"]", slow); got != "" {
		t.Errorf("every way is taken: %s", got)
	}
	if got := check("sequence: [" + good + ", " + bad + "]"); !strings.Contains(got, "WorkflowTimeout is taken by no scenario") || strings.Contains(got, "AgentError is taken") {
		t.Errorf("no timeout: %s", got)
	}
	if got := check("sequence: [" + good + ", " + good + "]"); !strings.Contains(got, "AgentError is taken by no scenario") || strings.Contains(got, "in input") {
		t.Errorf("no error: %s", got)
	}
}
