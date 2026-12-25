package workflow

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mind-vm/gpy/adapters/thinkingcore"
)

func TestCheck(t *testing.T) {
	p := newPython(t, Config{Funcs: []thinkingcore.Func{{Name: "createInvoice", Signature: "def create_invoice(rechnung: dict) -> dict"}}})
	agents := map[string]bool{"greet": true, "write": true}
	imports := "from workflow import agent, all_of, approve, correlate, signal, stage, when, AgentError\n"
	body := func(lines string) string {
		return imports + "def workflow(input):\n    " + strings.ReplaceAll(lines, "\n", "\n    ") + "\n"
	}
	for name, c := range map[string]struct{ code, want string }{
		"fine":             {body("stage('a')\nk = agent('greet', input)\ncreate_invoice(k)\ntry:\n    [x] = all_of([lambda: agent('write', k)])\nexcept AgentError as e:\n    pass\nwhile when('open', signal('go')):\n    pass"), ""},
		"helper":           {imports + "def text(n: int) -> str:\n    return f'{n:.2f}'\ndef workflow(input):\n    return text(1)\n", ""},
		"other workflow":   {"def helper(x):\n    class A:\n        def workflow(self): pass\ndef workflow(input): return 1", ""},
		"syntax":           {"def workflow(input):\n    return )", "line 2: syntax error"},
		"no function":      {"x = 1", "def workflow(input):"},
		"no parameter":     {"def workflow():\n    return 1", "exactly one parameter"},
		"two parameters":   {"def workflow(a, b):\n    return 1", "exactly one parameter"},
		"nested only":      {"def f():\n    def workflow(input): pass", "a workflow is a function"},
		"unknown agent":    {body("agent('nobody')"), `line 3: agent("nobody") names an agent this workflow does not declare. Declared: greet, write`},
		"agent variable":   {body("n = 'greet'\nagent(n)"), "line 4: the first argument of agent() must be a text written out"},
		"agent f-string":   {body("agent(f'greet')"), "must be a text written out"},
		"agent keyword":    {body("agent(name='greet')"), "must be a text written out"},
		"agent star":       {body("agent(*['greet'])"), "must be a text written out"},
		"signal name":      {body("signal('a b')"), "the signal name"},
		"passed on":        {body("f = agent"), "line 3: agent can only be called"},
		"argument":         {body("return list(map(stage, ['a']))"), "stage can only be called"},
		"assigned":         {body("stage = 1"), "stage can only be called"},
		"unpacked":         {body("a, stage = 1, 2"), "stage can only be called"},
		"loop variable":    {body("for signal in []: pass"), "signal can only be called"},
		"comprehension":    {body("[1 for signal in []]"), "signal can only be called"},
		"walrus":           {body("(stage := 1)"), "stage"},
		"parameter":        {body("f = lambda agent: 1"), "line 3: agent belongs to the vocabulary"},
		"function":         {body("def approve(): pass"), "approve belongs to the vocabulary"},
		"class":            {body("class when: pass"), "when belongs to the vocabulary"},
		"except as":        {body("try: pass\nexcept ValueError as stage: pass"), "stage belongs to the vocabulary"},
		"with as":          {body("import io\nwith io.StringIO() as stage: pass"), "stage can only be called"},
		"match":            {body("match input:\n    case [stage]: pass"), "stage belongs to the vocabulary"},
		"deleted":          {body("del stage"), "stage can only be called"},
		"import engine":    {"import wf\ndef workflow(input): wf.stage('a')", "line 1: module wf belongs to the engine"},
		"import engine 2":  {"def workflow(input):\n    from wf import stage", "line 2: module wf belongs to the engine"},
		"import whole":     {"import workflow as w\ndef workflow(input): w.stage('a')", "import the names you need"},
		"import as":        {"from workflow import agent as a\ndef workflow(input): a('x')", "import agent under its own name"},
		"import private":   {"from workflow import _parallel\ndef workflow(input): pass", "workflow has no _parallel; it has: AgentError, WorkflowTimeout, agent"},
		"import host":      {"from workflow import create_invoice\ndef workflow(input): pass", "line 1: create_invoice is built in; use it without an import"},
		"import star":      {"from workflow import *\ndef workflow(input): pass", "workflow has no *"},
		"approve variable": {body("r = 'x'\napprove(r)"), "the first argument of approve() must be a text"},
		"if":               {body("if input: pass"), "line 3: write the condition of if as when("},
		"elif":             {body("if when('a', input): pass\nelif input: pass"), "line 4: write the condition of if"},
		"match without":    {body("match input:\n    case 1: pass"), "write the condition of match"},
		"if in helper":     {imports + "def f(x):\n    if x: return 1\n    return 2 if x else 3\ndef workflow(input):\n    return f(1) if input else 2", ""},
		"stage in if":      {body("if when('a', input):\n    stage('b')"), "stage() must be a statement of its own"},
		"stage in helper":  {imports + "def f(): stage('b')\ndef workflow(input): f()", "stage() must be a statement of its own"},
		"agent in helper":  {imports + "def f(): return agent('greet')\ndef workflow(input): return f()", "line 2: agent() waits, so it must be called in workflow() itself"},
		"agent in module":  {imports + "x = agent('greet')\ndef workflow(input): return x", "line 2: agent() waits"},
		"agent in lambda":  {body("f = lambda: agent('greet')\nreturn f()"), "agent() waits, so it must be called in workflow() itself"},
		"agent in or":      {body("return input or agent('greet')"), "must not depend on another part"},
		"agent in ?":       {body("return agent('greet') if input else 1"), "must not depend on another part"},
		"agent first":      {body("return agent('greet') or 1"), ""},
		"agent in list":    {body("return [agent('greet', x) for x in input]"), "write a for loop"},
		"agent over":       {body("return [x for x in agent('greet')]"), ""},
		"case guard":       {body("match when('a', input):\n    case x if approve('b'): pass"), "must not depend on another part"},
		"continue alone":   {"from workflow import continue_as_new, when\n" + "def workflow(input):\n    continue_as_new(1)", "write return continue_as_new(input)"},
		"continue in if":   {"from workflow import continue_as_new, when\n" + "def workflow(input):\n    if when('a', input):\n        return continue_as_new(1)", ""},
		"branches":         {body("xs = []\nall_of(xs)"), "line 4: the first argument of all_of() must be a list written out"},
		"branch call":      {body("all_of([agent('greet')])"), "every branch of all_of() must be a lambda"},
		"branch value":     {body("all_of([lambda: 1])"), "every branch of all_of() must be a lambda"},
		"branch signal":    {body("all_of([lambda: signal('a')])"), "signal() cannot be a branch of all_of()"},
		"branch nested":    {body("all_of([lambda: all_of([])])"), "all_of() cannot be a branch of all_of()"},
		"branch argument":  {body("all_of([lambda: agent('greet', agent('write'))])"), "agent() waits"},
		"branch late":      {body("all_of([lambda: agent('greet', x) for x in input])"), "line 3: every branch would see the last x; write lambda x=x: ..."},
		"branch bound":     {body("all_of([lambda x=x: agent('greet', x) for x in input])"), ""},
		"host outside":     {"k = create_invoice({})\ndef workflow(input):\n    return k", "line 1: call create_invoice() in workflow()"},
		"review":           {"from workflow import review\ndef workflow(input):\n    return review('a')", "line 3: review() takes a role and the data"},
		"yield":            {body("yield 1"), "cannot use yield"},
		"import hides":     {"from math import floor as agent\ndef workflow(input): pass", "agent belongs to the vocabulary"},
		"answer":           {body("__answer('x')"), "names that start with __"},
		"types":            {body("create_invoice(1)"), "line 3:"},
		"undefined":        {body("return nothing"), "nothing"},
		"not imported":     {"def workflow(input): race([])", "race"},
	} {
		err := p.Check(c.code, agents)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
	}
	got, err := p.Signals(body("signal('b')\nif when('x', signal('a', '1h')): signal('b')"))
	if err != nil || !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("signals %v %v", got, err)
	}
	if got, err := p.Signals(body("return 1")); err != nil || got == nil || len(got) != 0 {
		t.Errorf("no signals: %#v %v", got, err)
	}
}
