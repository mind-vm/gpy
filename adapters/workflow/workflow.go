// Package workflow lets the workflow engine of thinking-core run workflows
// written in Python.
//
// It is an early stage. A workflow is
// a function workflow(input) that uses the vocabulary of module workflow, see
// workflow.py. It runs inside the sandbox of the engine, so every call passes
// the same gate, policy, approvals and replay as one from JavaScript.
package workflow

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"testing/fstest"

	"github.com/mind-vm/goja"
	"github.com/mind-vm/gpy"
	"github.com/mind-vm/gpy/adapters/thinkingcore"
	"github.com/mind-vm/thinking-core/agentloop"
	"github.com/mind-vm/thinking-core/sandbox"
	engine "github.com/mind-vm/thinking-core/workflow"
)

//go:embed workflow.py
var vocabulary []byte

const (
	module     = "workflow"  // what scripts import
	engineName = "wf"        // the engine's functions, only for the vocabulary
	entry      = "workflow"  // the function of the script
	fileName   = "script.py" // not that of the vocabulary: positions are told apart by it
)

// builtin are the functions behind the vocabulary. A trailing None is left
// out, as in JavaScript.
var builtin = []thinkingcore.Func{
	{Name: "wf.stage", Signature: "def stage(name: object) -> None"},
	{Name: "wf.approve", Signature: "def approve(role: object, data: object = None, ttl: object = None, plan: object = None) -> bool"},
	{Name: "wf.review", Signature: "def review(role: object, data: object, ttl: object, edit: object, confirm: object, plan: object = None) -> dict"},
	{Name: "wf.spawn", Signature: "def spawn(name: object, input: object = None, options: object = None, stage: object = None) -> str"},
	{Name: "wf.wait", Signature: "def wait(kind: str, ids: list, stage: object = None, timeout: object = None) -> dict"},
	{Name: "wf.signal", Signature: "def signal(name: object, timeout: object = None) -> dict"},
	{Name: "wf.correlate", Signature: "def correlate(key: object) -> None"},
	{Name: "wf.continueAsNew", Signature: "def continue_as_new(input: object = None) -> None"},
}

// Config configures Python.
type Config struct {
	// Pool runs the scripts. Its Modules are not used. Unless Isolation is
	// gpy.InProcess, main must call gpy.WorkerMain first.
	Pool   gpy.PoolConfig
	Limits gpy.Limits
	// Funcs says how the functions of the host look in Python: those of its
	// packs and its effects. Name is the name in the engine, which policies and
	// scenarios know; the name in Signature is what scripts call.
	Funcs []thinkingcore.Func
}

// Python is the language, for engine.Options.Languages.
type Python struct {
	cfg  Config
	pool *gpy.Pool
	host *gpy.Host // signatures only, for the check
}

var (
	_ engine.Language    = (*Python)(nil)
	_ agentloop.Language = (*Python)(nil)
)

// New starts the interpreter. Close it when no workflow runs any more.
func New(cfg Config) (*Python, error) {
	cfg.Pool.Modules = modules()
	p := &Python{cfg: cfg, host: gpy.NewHost()}
	for _, f := range cfg.Funcs {
		if strings.HasPrefix(f.Name, engineName+".") {
			return nil, fmt.Errorf("workflow: %s belongs to the engine", f.Name)
		}
		if err := thinkingcore.Declare(p.host, f); err != nil {
			return nil, err
		}
	}
	pool, err := gpy.NewPool(cfg.Pool)
	if err != nil {
		return nil, err
	}
	p.pool = pool
	return p, nil
}

// Close ends the interpreter.
func (p *Python) Close(ctx context.Context) error { return p.pool.Close(ctx) }

func modules() fs.FS {
	return fstest.MapFS{module + ".py": &fstest.MapFile{Data: vocabulary, Mode: 0o444}}
}

// Name implements agentloop.Language.
func (p *Python) Name() string { return "Python" }

// Scripts implements engine.Language.
func (p *Python) Scripts() agentloop.Language { return p }

// defName finds the Python name of a function.
var defName = regexp.MustCompile(`^\s*def\s+(\w+)`)

// before is the line the engine expects before the author's code.
const before = "# workflow\n"

// Program implements engine.Language. Run adds the call.
func (p *Python) Program(code string) string { return before + code }

// Run implements agentloop.Language: one run of a workflow, from its start
// until it ends or waits.
func (p *Python) Run(ctx context.Context, sb *sandbox.Sandbox, code string, state json.RawMessage, _ int) (string, json.RawMessage, error) {
	has := map[string]bool{}
	for _, s := range sb.Specs() {
		has[s.Name] = true
	}
	cfg := thinkingcore.Config{Pool: p.pool, Limits: p.cfg.Limits}
	cfg.Funcs = append(cfg.Funcs, builtin...)
	for _, f := range p.cfg.Funcs {
		if has[f.Name] { // a pack the definition does not name is not there
			cfg.Funcs = append(cfg.Funcs, f)
		}
	}
	r, err := thinkingcore.New(sb, cfg)
	if err != nil {
		return "", nil, err
	}
	for _, g := range [][3]string{
		{"__wfBranch", engineName, "def branch(label: str, value: bool) -> None"},
		{"version", engineName, "def version() -> int"},
		{"answer", "", "def __answer(result: str) -> None"},
	} {
		if err := r.Global(g[0], g[1], g[2]); err != nil {
			return "", nil, err
		}
	}
	// The log of when() starts again with every run, as the script does.
	if begin, ok := goja.AssertFunction(sb.Runtime().Get("__wfBranchBegin")); ok {
		if _, err := begin(goja.Undefined()); err != nil {
			return "", nil, err
		}
	}
	var in struct {
		Input any `json:"input"`
	}
	if len(state) > 0 {
		d := json.NewDecoder(strings.NewReader(string(state)))
		d.UseNumber() // 1 must not become 1.0
		if err := d.Decode(&in); err != nil {
			return "", nil, fmt.Errorf("workflow: input: %w", err)
		}
	}
	src := code + "\n\nimport json as __json\n__answer(__json.dumps(" + entry + "(__input), ensure_ascii=False, separators=(\",\", \":\")))\n"
	_, logs, err := r.RunTurn(ctx, fileName, src, thinkingcore.Options{Inputs: map[string]any{"__input": in.Input}})
	if err != nil {
		return logs, nil, explain(err, code)
	}
	return logs, nil, nil
}

// Protocol, API, Extract and Shape are for agents, whose scripts a model
// writes. A workflow asks none.
func (p *Python) Protocol(bool) string          { return "" }
func (p *Python) API(*sandbox.Sandbox) string   { return "" }
func (p *Python) Extract(string) (string, bool) { return "", false }
func (p *Python) Shape(json.RawMessage) string  { return "" }

// explain names the line of the author's code an error comes from. Errors of the
// sandbox, such as a suspension, stay as they are.
func explain(err error, code string) error {
	var se *gpy.ScriptError
	if !errors.As(err, &se) {
		return err
	}
	last := strings.Count(code, "\n") + 1
	for i := len(se.Traceback) - 1; i >= 0; i-- {
		if t := se.Traceback[i]; t.File == fileName && t.Func != "<module>" && t.Line <= last {
			return fmt.Errorf("%s (line %d)", se.Error(), t.Line-1)
		}
	}
	return errors.New(se.Error())
}
