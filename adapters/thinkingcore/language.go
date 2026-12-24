package thinkingcore

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/mind-vm/gpy"
	"github.com/mind-vm/thinking-core/sandbox"
)

// Language makes the agent loop of thinking-core write Python. It implements
// agentloop.Language, to be set in agentloop.Config, without depending on a
// version that has it.
//
// The variables of a script are kept for the next one, in the session's state
// and thus across processes. The keys of RunRequest.InitialState become
// variables.
type Language struct{ cfg Config }

// NewLanguage returns the language. Functions in cfg.Funcs that a run's
// sandbox does not have are left out of its prompt and its scripts.
func NewLanguage(cfg Config) (*Language, error) {
	if cfg.Pool == nil {
		return nil, errors.New("thinkingcore: Pool is required")
	}
	return &Language{cfg}, nil
}

const (
	scriptName = "script.py"
	varsKey    = "__vars" // in the state, the other keys are inputs
)

func (l *Language) Name() string { return "Python" }

func (l *Language) Extract(reply string) (string, bool) { return ExtractScript(reply) }

const (
	textProtocol = "You solve tasks by writing Python. Reply with exactly one ```python block and nothing else, then stop: it runs in a sandbox, and what it prints comes back to you as the next message."
	toolProtocol = "You solve tasks by writing Python. Call the python tool with one script, then stop: it runs in a sandbox, and what it prints comes back to you as the result."
	rules        = ` Continue like that until you call answer(result).

- Variables and imports stay for the next script. Functions and classes do not: define them again.
- print() what you need to read yourself: counts, names, small samples, not whole datasets.
- Python 3.14 with pure standard modules (json, re, math, datetime, collections, statistics, ...). No open(), os, async or packages.
- The functions declared below are built in. Import a module only where it says so.`
)

func (l *Language) Protocol(native bool) string {
	if native {
		return toolProtocol + rules
	}
	return textProtocol + rules
}

// here is the configuration for one sandbox.
func (l *Language) here(sb *sandbox.Sandbox) Config {
	has := map[string]bool{}
	for _, s := range sb.Specs() {
		has[s.Name] = true
	}
	cfg := l.cfg
	cfg.Funcs = nil
	for _, f := range l.cfg.Funcs {
		if has[f.Name] {
			cfg.Funcs = append(cfg.Funcs, f)
		}
	}
	return cfg
}

func (l *Language) API(sb *sandbox.Sandbox) string {
	r := Runner{cfg: l.here(sb)}
	out := "```python\ndef answer(result: str | dict | list) -> None:\n    \"\"\"End the task and give result (markdown or JSON) to the user.\"\"\"\n\n" + r.Prompt()
	out = strings.TrimSpace(out) + "\n```"
	for _, p := range sb.Packs() {
		if p.Name == "context" && p.Prompt != "" { // prose, not declarations
			out += "\n\n" + p.Prompt
		}
	}
	return out
}

func (l *Language) Run(ctx context.Context, sb *sandbox.Sandbox, script string, state json.RawMessage, maxState int) (string, json.RawMessage, error) {
	r, err := New(sb, l.here(sb))
	if err != nil {
		return "", nil, err
	}
	if err := r.host.Func("def answer(result: object) -> None", r.function(sb.Runtime().Get("answer"), 1)); err != nil {
		return "", nil, err
	}
	inputs, vars, err := readState(state)
	if err != nil {
		return "", nil, err
	}
	res, logs, err := r.execute(ctx, scriptName, script, Options{Inputs: inputs, Keep: true, Vars: vars}, true)
	var se *gpy.ScriptError
	switch {
	case err == nil, errors.As(err, &se):
	case errors.Is(err, gpy.ErrVars): // written by an incompatible version
		next, _ := json.Marshal(inputs)
		return logs, next, errors.New("the variables of the earlier scripts are lost, define them again; this script was not run")
	default:
		return logs, nil, explain(err, script)
	}
	next, e := json.Marshal(map[string][]byte{varsKey: res.Vars})
	if e != nil {
		return logs, nil, e
	}
	if maxState == 0 {
		maxState = sandbox.DefaultMaxStateBytes
	}
	if maxState > 0 && len(next) > maxState {
		return logs, nil, fmt.Errorf("the variables take %d bytes, over the limit of %d; keep less (aggregate, or del raw rows once you have what you need) and run again%s", len(next), maxState, largest(res.Vars))
	}
	if err != nil {
		err = explain(err, script)
	}
	return logs, next, err
}

func largest(vars []byte) string {
	list, _ := gpy.DescribeVars(vars)
	if len(list) == 0 || len(list) > 20 {
		return ""
	}
	return "\nVariables:\n" + describe(list)
}

func readState(state json.RawMessage) (inputs map[string]any, vars []byte, err error) {
	inputs = map[string]any{}
	if len(state) == 0 {
		return inputs, nil, nil
	}
	d := json.NewDecoder(bytes.NewReader(state))
	d.UseNumber() // 1 must not become 1.0
	if err := d.Decode(&inputs); err != nil {
		return nil, nil, fmt.Errorf("thinkingcore: state: %w", err)
	}
	if s, ok := inputs[varsKey].(string); ok {
		if vars, err = base64.StdEncoding.DecodeString(s); err != nil {
			return nil, nil, fmt.Errorf("thinkingcore: state: %w", err)
		}
	}
	delete(inputs, varsKey)
	return inputs, vars, nil
}

// Shape lists the variables with their types. Imports are left out: the model
// is told that they stay.
func (l *Language) Shape(state json.RawMessage) string {
	inputs, vars, err := readState(state)
	if err != nil {
		return ""
	}
	if len(inputs) > 0 { // before the first script
		p, err := gpy.Compile("", "", gpy.CompileOptions{})
		if err != nil {
			return ""
		}
		res, err := p.Run(context.Background(), gpy.RunOptions{Inputs: inputs, Vars: vars, Keep: true})
		if err != nil {
			return ""
		}
		vars = res.Vars
	}
	list, _ := gpy.DescribeVars(vars)
	return describe(list)
}

const maxShown = 40

func describe(list []gpy.Var) string {
	var b strings.Builder
	n := 0
	for _, v := range list {
		switch v.Type {
		case "module", "type", "function", "builtin_function_or_method":
			continue
		}
		if n++; n <= maxShown {
			fmt.Fprintf(&b, "%s: %s\n", v.Name, v.Type)
		}
	}
	if n > maxShown {
		fmt.Fprintf(&b, "... and %d more\n", n-maxShown)
	}
	return strings.TrimSpace(b.String())
}

// explain turns an error into what the model reads. Errors of the sandbox,
// such as a suspension, stay as they are.
func explain(err error, script string) error {
	var (
		se *gpy.ScriptError
		ce *gpy.CheckError
	)
	lines := strings.Split(script, "\n")
	source := func(n int) string {
		if n < 1 || n > len(lines) || strings.TrimSpace(lines[n-1]) == "" {
			return ""
		}
		return "\n    " + strings.TrimSpace(lines[n-1])
	}
	var b strings.Builder
	switch {
	case errors.As(err, &se):
		for i, t := range se.Traceback {
			if i >= 5 && i < len(se.Traceback)-5 { // a recursion
				continue
			}
			fmt.Fprintf(&b, "%s, line %d, in %s", t.File, t.Line, t.Func)
			if t.File == scriptName {
				b.WriteString(source(t.Line))
			}
			b.WriteString("\n")
		}
		return errors.New(se.Error() + "\n" + strings.TrimSpace(b.String()))
	case errors.As(err, &ce):
		b.WriteString("the script was checked and not run:")
		for _, d := range ce.Diagnostics {
			if d.Error {
				fmt.Fprintf(&b, "\n%s%s", d, source(d.Line))
			}
		}
		return errors.New(b.String())
	}
	return err
}
