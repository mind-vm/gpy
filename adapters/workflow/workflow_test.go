package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/mind-vm/gpy"
	"github.com/mind-vm/gpy/adapters/thinkingcore"
	"github.com/mind-vm/thinking-core/agentloop"
	"github.com/mind-vm/thinking-core/sandbox"
	engine "github.com/mind-vm/thinking-core/workflow"
	"github.com/mind-vm/thinking-core/workflow/cmd/workflow/cli"
	"github.com/mind-vm/thinking-core/workflow/examples/rechnungsfreigabe/host"
)

var engineDir string // the source of thinking-core/workflow

func TestMain(m *testing.M) {
	gpy.WorkerMain()
	out, err := exec.Command("go", "list", "-f", "{{.Dir}}", "github.com/mind-vm/thinking-core/workflow").Output()
	if err != nil {
		fmt.Fprintln(os.Stderr, "go list:", err)
		os.Exit(1)
	}
	engineDir = strings.TrimSpace(string(out))
	os.Exit(m.Run())
}

func newPython(t testing.TB, cfg Config) *Python {
	t.Helper()
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close(context.Background()) })
	return p
}

// options are a host with the functions of the example and of the engine's own
// scenarios, in both languages.
func options(t testing.TB) cli.Options {
	caps, effects := host.New(host.Backend{})
	caps["crm.lookup"] = agentloop.Capability{Name: "crm.lookup", Description: "reads a customer",
		Build: func(agentloop.BuildContext) ([]sandbox.Pack, error) {
			return []sandbox.Pack{{Name: "crm.lookup", Description: "reads a customer", Prompt: "declare namespace crm { function lookup(id: string): any }",
				Funcs: []sandbox.FuncSpec{{Name: "crm.lookup", Class: sandbox.Read, Handler: func(sandbox.Call) (any, error) { return nil, nil }}}}}, nil
		}}
	effects["mailEffect"] = engine.Effect{Class: sandbox.Irreversible, Prompt: "declare function mailEffect(to: string): { status: string };",
		Targets: func(a []any) []string { return []string{fmt.Sprint(a[0])} },
		Deliver: func(context.Context, engine.Delivery) error { return nil }}
	return cli.Options{Capabilities: caps, Effects: effects, Languages: map[string]engine.Language{"python": newPython(t, Config{Funcs: []thinkingcore.Func{
		{Name: "createInvoice", Signature: "def create_invoice(rechnung: dict) -> dict"},
		{Name: "notify", Signature: "def notify(to: str, betreff: str, text: str) -> None"},
		{Name: "crm.lookup", Signature: "def lookup(id: str) -> dict"},
		{Name: "mailEffect", Signature: "def mail_effect(to: str) -> dict"},
	}})}}
}

// simulate runs scenarios as the command "workflow simulate" does and returns
// its reports by scenario, without what must differ between languages: the
// script itself and positions in it. Under "coverage" is what the runs went
// through in the diagram, which compares the positions.
func simulate(t *testing.T, o cli.Options, args ...string) map[string]any {
	t.Helper()
	var stdout, stderr bytes.Buffer
	covered := filepath.Join(t.TempDir(), "coverage.json")
	if code := cli.Run(context.Background(), append([]string{"simulate", "--coverage", covered}, args...), &stdout, &stderr, o); code != 0 {
		t.Fatalf("exit code %d\n%s\n%s", code, stderr.String(), stdout.String())
	}
	var reports []map[string]any
	list := stdout.Bytes()
	if list[0] == '{' { // the report of a single scenario
		list = []byte("[" + string(list) + "]")
	}
	if err := json.Unmarshal(list, &reports); err != nil {
		t.Fatal(err)
	}
	var coverage map[string]any
	if err := json.Unmarshal([]byte(read(t, covered)), &coverage); err != nil {
		t.Fatal(err)
	}
	delete(coverage, "code_hash")
	delete(coverage, "codeHash")
	out := map[string]any{"coverage": coverage}
	for _, r := range reports {
		for _, run := range r["runs"].([]any) {
			if x, _ := run.(map[string]any)["expect"].(map[string]any); x == nil || x["passed"] != true {
				t.Errorf("%v: %v", r["scenario"], x)
			}
		}
		out[r["scenario"].(string)] = clean(r)
	}
	return out
}

func clean(v any) any {
	switch v := v.(type) {
	case map[string]any:
		if v["type"] == "execute_js" {
			delete(v, "content")
		}
		for _, k := range []string{"line", "col", "sites", "wall_ms", "definition_hash"} {
			delete(v, k)
		}
		if a, ok := v["args"].([]any); ok { // JavaScript passes a missing stage as null
			for len(a) > 0 && a[len(a)-1] == nil {
				a = a[:len(a)-1]
			}
			v["args"] = a
		}
		for k, x := range v {
			v[k] = clean(x)
		}
	case []any:
		for i := range v {
			v[i] = clean(v[i])
		}
	}
	return v
}

func same(t *testing.T, js, py any) {
	t.Helper()
	diff(t, "", js, py)
}

func diff(t *testing.T, path string, js, py any) {
	t.Helper()
	switch a := js.(type) {
	case map[string]any:
		if b, ok := py.(map[string]any); ok {
			keys := map[string]bool{}
			for _, m := range []map[string]any{a, b} {
				for k := range m {
					keys[k] = true
				}
			}
			for k := range keys {
				diff(t, path+"."+k, a[k], b[k])
			}
			return
		}
	case []any:
		if b, ok := py.([]any); ok && len(a) == len(b) {
			for i := range a {
				diff(t, fmt.Sprintf("%s[%d]", path, i), a[i], b[i])
			}
			return
		}
	}
	if !reflect.DeepEqual(js, py) {
		t.Errorf("%s: JavaScript %v, Python %v", path, js, py)
	}
}

func write(t *testing.T, file, text string) string {
	t.Helper()
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func read(t *testing.T, file ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(file...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The lead example of thinking-core, with its own scenarios and unchanged
// except for the script.
func TestRechnungsfreigabe(t *testing.T) {
	o := options(t)
	example := filepath.Join(engineDir, "examples", "rechnungsfreigabe")
	dir := t.TempDir()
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

	scenarios := filepath.Join(example, "scenarios")
	js := simulate(t, o, "--definitions", example, "--scenario", scenarios)
	py := simulate(t, o, "--definitions", dir, "--scenario", scenarios)
	if len(py) != 8+1 {
		t.Errorf("%d scenarios", len(py))
	}
	for name := range js {
		t.Run(name, func(t *testing.T) { same(t, js[name], py[name]) })
	}

	t.Run("diagram", func(t *testing.T) {
		shape := func(dir string) any {
			var stdout, stderr bytes.Buffer
			if code := cli.Run(context.Background(), []string{"diagram", "--file", filepath.Join(dir, "rechnungsfreigabe.json"), "--definitions", dir}, &stdout, &stderr, o); code != 0 {
				t.Fatal(stderr.String())
			}
			var g map[string]any
			if err := json.Unmarshal(stdout.Bytes(), &g); err != nil {
				t.Fatal(err)
			}
			return drawn(g)
		}
		same(t, shape(example), shape(dir))
	})
}

// drawn leaves out of a diagram what is written differently in another
// language, or is only there for JavaScript: positions, edits and expressions.
func drawn(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for _, k := range []string{"src", "edits", "codeHash", "code_hash", "result", "ttl", "timeout"} {
			delete(v, k)
		}
		for k, x := range v {
			v[k] = drawn(x)
		}
	case []any:
		for i := range v {
			v[i] = drawn(v[i])
		}
	}
	return v
}

var codeBlock = regexp.MustCompile(`(?m)^  code: \|\n(?:(?:    .*)?\n)+`)

// The engine's own scenarios, with the same workflow in Python: not only must
// they pass, the engine must also have seen the same calls.
func TestContract(t *testing.T) {
	o := options(t)
	files, _ := filepath.Glob("testdata/contract/*.py")
	agents := t.TempDir()
	for _, a := range []string{"thinker", "scorer", "quick", "slow", "primary", "backup"} {
		write(t, filepath.Join(agents, a+".json"), `{"id": "`+a+`", "model": "m", "system_prompt": "You help."}`)
	}
	if len(files) == 0 {
		t.Fatal("no scripts")
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".py")
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(engineDir, "testdata", "simulate", name+".yaml")
			code := "  language: python\n  code: |\n    " + strings.ReplaceAll(strings.TrimSpace(read(t, f)), "\n", "\n    ") + "\n"
			src := read(t, file)
			if len(codeBlock.FindAllString(src, -1)) != 1 {
				t.Fatal("no code in the scenario")
			}
			py := write(t, filepath.Join(t.TempDir(), name+".yaml"), codeBlock.ReplaceAllLiteralString(src, code))
			same(t, simulate(t, o, "--definitions", agents, "--scenario", file), simulate(t, o, "--definitions", agents, "--scenario", py))
		})
	}
}
