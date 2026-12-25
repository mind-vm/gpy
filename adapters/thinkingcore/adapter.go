// Package thinkingcore lets Python scripts use the packs of thinking-core.
//
// It is a prototype and a module of its own, so that gpy itself stays free
// of dependencies.
//
// A script runs inside an execution of a sandbox.Sandbox, and every call of a
// pack function goes through that sandbox's gate exactly like a call from
// JavaScript: validation, policy, approvals, call limits, replay and events
// are thinking-core's own code. The adapter only translates values, errors
// and the way a script is stopped.
package thinkingcore

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/mind-vm/goja"
	"github.com/mind-vm/gpy"
	"github.com/mind-vm/thinking-core/sandbox"
)

// Func says how a pack function looks in Python. Packs describe themselves in
// TypeScript, which cannot be translated reliably, so this is written by hand.
type Func struct {
	// Name is the function's name in the sandbox (FuncSpec.Name), for example
	// "stores.list". In Python it becomes stores.list after "import stores".
	// A name without a dot becomes a global function.
	Name string
	// Signature is the Python signature: "def list() -> list[dict]". It is
	// used to check scripts before they run. Parameters with the default
	// None may be left out.
	Signature string
	// Doc describes the function to the model.
	Doc string
	// Options are the keys of the object the function takes as its last
	// argument in JavaScript. The last parameters of Signature stand for them,
	// in this order, and one that is None is left out. With
	// "def read_file(path: str, offset: int | None = None) -> str" and the
	// option "offset", read_file("a", offset=5) calls readFile("a", {offset: 5}).
	Options []string
}

// Config configures a Runner.
type Config struct {
	// Pool runs the scripts, in worker processes or in this process.
	Pool *gpy.Pool
	// Tenant is passed to the pool for its limits per tenant.
	Tenant string
	Limits gpy.Limits
	// Funcs are the pack functions scripts may use. Others cannot be reached.
	Funcs []Func
}

// Runner runs Python scripts with the packs of one sandbox. Like the sandbox
// it must not be used concurrently.
type Runner struct {
	cfg  Config
	sb   *sandbox.Sandbox
	host *gpy.Host
	call goja.Callable // calls a function from JavaScript, see New
	run  *run
	// names turns the names in an error of a pack into the ones of Python.
	names *strings.Replacer
}

type run struct {
	name   string // of the script, in positions
	exec   func()
	cancel context.CancelFunc
	halted error // what stopped the sandbox, see halts
	turn   bool
	now    time.Time
}

const entry = "__gpy"

// New prepares a sandbox for running Python.
func New(sb *sandbox.Sandbox, cfg Config) (*Runner, error) {
	if cfg.Pool == nil {
		return nil, errors.New("thinkingcore: Pool is required")
	}
	r := &Runner{cfg: cfg, sb: sb, host: gpy.NewHost()}
	rt := sb.Runtime()
	// A halted sandbox is only noticed by running JavaScript code: goja then
	// stops with an interrupt, before the next instruction.
	v, err := rt.RunString("(function (f, args) { var v = f.apply(undefined, args); return v; })")
	if err != nil {
		return nil, err
	}
	r.call, _ = goja.AssertFunction(v)
	// Not enumerable, so the sandbox neither lists nor resets it. A later
	// Runner on the same sandbox replaces it.
	if err := rt.GlobalObject().DefineDataProperty(entry, rt.ToValue(func(goja.FunctionCall) goja.Value {
		if r.run != nil && r.run.exec != nil {
			f := r.run.exec
			r.run.exec = nil // a script cannot start itself again
			f()
		}
		return goja.Undefined()
	}), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_FALSE); err != nil {
		return nil, err
	}

	r.names = pythonNames(cfg.Funcs)
	specs := map[string]sandbox.FuncSpec{}
	for _, s := range sb.Specs() {
		specs[s.Name] = s
	}
	for _, f := range cfg.Funcs {
		spec, ok := specs[f.Name]
		if !ok {
			return nil, fmt.Errorf("thinkingcore: the sandbox has no function %q", f.Name)
		}
		if err := r.bind(spec, f); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func (r *Runner) bind(spec sandbox.FuncSpec, f Func) error {
	path := spec.Global
	if path == "" {
		path = spec.Name
	}
	var fn goja.Value = r.sb.Runtime().GlobalObject()
	for _, p := range strings.Split(path, ".") {
		o, ok := fn.(*goja.Object)
		if !ok || o.Get(p) == nil {
			return fmt.Errorf("thinkingcore: %s is not bound in the sandbox", path)
		}
		fn = o.Get(p)
	}
	n, err := paramCount(f.Signature)
	if err != nil {
		return err
	}
	if len(f.Options) > n {
		return fmt.Errorf("thinkingcore: %s has %d options and only %d parameters", f.Name, len(f.Options), n)
	}
	goFn := r.function(fn, n, f.Options)
	module, _ := splitName(f.Name)
	if module == "" {
		return r.host.Func(f.Signature, goFn)
	}
	return r.host.ModuleFunc(module, f.Signature, goFn)
}

// splitName turns "mcp.github.search" into the module mcp_github and search.
func splitName(name string) (module, fn string) {
	i := strings.LastIndexByte(name, '.')
	if i < 0 {
		return "", name
	}
	return strings.ReplaceAll(name[:i], ".", "_"), name[i+1:]
}

// paramCount finds the number of parameters by registering functions with a
// growing number of them: gpy knows how to read signatures.
func paramCount(signature string) (int, error) {
	var err error
	for n := range 17 {
		if err = gpy.NewHost().Func(signature, variadic(n, nil)); err == nil {
			return n, nil
		}
	}
	return 0, fmt.Errorf("thinkingcore: %w", err)
}

var (
	ctxType = reflect.TypeFor[context.Context]()
	anyType = reflect.TypeFor[any]()
	errType = reflect.TypeFor[error]()
)

// Declare adds a function to a host by its signature only. It cannot be
// called; it is there for gpy.Check, which needs no sandbox.
func Declare(h *gpy.Host, f Func) error {
	n, err := paramCount(f.Signature)
	if err != nil {
		return err
	}
	fn := variadic(n, func(context.Context, []any) (any, error) { return nil, errors.New("thinkingcore: only declared") })
	module, _ := splitName(f.Name)
	if module == "" {
		return h.Func(f.Signature, fn)
	}
	return h.ModuleFunc(module, f.Signature, fn)
}

// variadic returns func(ctx, any, any, ...) (any, error) with n parameters.
func variadic(n int, f func(ctx context.Context, args []any) (any, error)) any {
	in := []reflect.Type{ctxType}
	for range n {
		in = append(in, anyType)
	}
	t := reflect.FuncOf(in, []reflect.Type{anyType, errType}, false)
	return reflect.MakeFunc(t, func(v []reflect.Value) []reflect.Value {
		args := make([]any, n)
		for i := range args {
			args[i] = v[i+1].Interface()
		}
		ctx, _ := v[0].Interface().(context.Context)
		res, err := f(ctx, args)
		out := []reflect.Value{reflect.New(anyType).Elem(), reflect.New(errType).Elem()}
		if res != nil {
			out[0].Set(reflect.ValueOf(res))
		}
		if err != nil {
			out[1].Set(reflect.ValueOf(err))
		}
		return out
	}).Interface()
}

// function calls a gated function of the sandbox. It runs on the goroutine
// that executes the sandbox, as goja requires: gpy calls host functions on
// the goroutine that called Pool.Run.
func (r *Runner) function(fn goja.Value, n int, options []string) any {
	return variadic(n, func(ctx context.Context, args []any) (any, error) {
		rt := r.sb.Runtime()
		if len(options) > 0 {
			opts := map[string]any{}
			for i, v := range args[n-len(options):] {
				if v != nil {
					opts[options[i]] = v
				}
			}
			args = append([]any{}, args[:n-len(options)]...)
			if len(opts) > 0 {
				args = append(args, opts)
			}
		}
		for len(args) > 0 && args[len(args)-1] == nil {
			args = args[:len(args)-1] // left out in Python, missing in JavaScript
		}
		vals := make([]any, len(args))
		for i, a := range args {
			v, err := toJS(a)
			if err != nil {
				return nil, err
			}
			vals[i] = rt.ToValue(v)
		}
		// The runtime sees only this call, so it is told where the script made
		// it: positions in modules, which are not the author's, are left out.
		sites := []sandbox.Pos{}
		for _, s := range gpy.CallSites(ctx) {
			if s.File == r.run.name {
				sites = append(sites, sandbox.Pos{Line: s.Line, Col: s.Col})
			}
		}
		r.sb.SetCallSites(sites)
		v, err := r.call(goja.Undefined(), fn, rt.NewArray(vals...))
		r.sb.SetCallSites(nil)
		if halts(err) {
			// Suspended, timed out, canceled, or over a limit of the sandbox.
			// JavaScript cannot catch that, so Python must not either:
			// canceling its context ends it.
			r.run.halted = err
			r.run.cancel()
			return nil, err
		}
		r.readClock()
		if err != nil {
			return nil, gpy.Raise("RuntimeError", "%s", r.translate(message(err)))
		}
		if goja.IsUndefined(v) || goja.IsNull(v) {
			return nil, nil
		}
		return v.Export(), nil
	})
}

// readClock takes over the clock of the sandbox, in a turn. It goes on while a
// script waits for days, so it is read again after every call.
func (r *Runner) readClock() {
	if r.run.turn {
		r.run.now = time.UnixMilli(r.js("Date", "now").ToInteger()).UTC()
	}
}

// halts tells whether an error ends the sandbox: an interrupt, which is also
// what the memory limit ends with, or too many nested calls.
func halts(err error) bool {
	var stop *goja.InterruptedError
	var deep *goja.StackOverflowError
	return errors.As(err, &stop) || errors.As(err, &deep)
}

// message is the text of a JavaScript exception without its stack.
func message(err error) string {
	var ex *goja.Exception
	if errors.As(err, &ex) {
		if o, ok := ex.Value().(*goja.Object); ok {
			if m := o.Get("message"); m != nil && !goja.IsUndefined(m) {
				return m.String()
			}
		}
		return ex.Value().String()
	}
	return err.Error()
}

// pythonNames maps the names of functions that are called differently in
// Python, as they appear in errors: "readFile: no such file", "call readFile(".
func pythonNames(funcs []Func) *strings.Replacer {
	var pairs []string
	for _, f := range funcs {
		m := defName.FindStringSubmatch(f.Signature)
		if m == nil || strings.Contains(f.Name, ".") || m[1] == f.Name {
			continue
		}
		pairs = append(pairs, " "+f.Name+":", " "+m[1]+":", " "+f.Name+"(", " "+m[1]+"(")
	}
	return strings.NewReplacer(pairs...)
}

var defName = regexp.MustCompile(`^\s*def\s+(\w+)`)

// translate puts Python's names into an error of a pack. Only before the first
// quote or line break: what follows may be the text of a file, which the
// model will search for as it reads it here.
func (r *Runner) translate(msg string) string {
	end := len(msg)
	if i := strings.IndexAny(msg, "\"'`\n"); i >= 0 {
		end = i
	}
	return r.names.Replace(" " + msg[:end])[1:] + msg[end:]
}

// toJS converts what gpy passes to host functions. JavaScript has only
// floating point numbers, so large integers are refused instead of changed.
func toJS(v any) (any, error) {
	switch v := v.(type) {
	case int64:
		if v > 1<<53 || v < -1<<53 {
			return nil, gpy.Raise("OverflowError", "integer %d is too large for this function; pass it as text", v)
		}
	case *big.Int:
		return nil, gpy.Raise("OverflowError", "integer is too large for this function; pass it as text")
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, gpy.Raise("ValueError", "nan and inf cannot be passed to this function")
		}
	case []byte:
		return base64.StdEncoding.EncodeToString(v), nil
	case time.Time:
		return v.Format(time.RFC3339Nano), nil
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			y, err := toJS(x)
			if err != nil {
				return nil, err
			}
			out[i] = y
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, x := range v {
			y, err := toJS(x)
			if err != nil {
				return nil, err
			}
			out[k] = y
		}
		return out, nil
	}
	return v, nil
}

// Options configure one run.
type Options struct {
	Inputs map[string]any
	// Now and Seed make the run repeatable. A script that may be suspended
	// needs both to be the same when it runs again, because the calls before
	// the suspension are answered from the sandbox's replay cache by their
	// position.
	Now  time.Time
	Seed uint64
	// Keep saves the variables of the script in Result.Vars, and Vars are
	// those of the script before. A suspended script returns the Vars it was
	// given, as it needs them again.
	Keep bool
	Vars []byte
}

// Run checks and executes a script. The error is a *gpy.CheckError or
// *gpy.ScriptError the model can act on, a *sandbox.Suspension if a call waits
// for something, or another error of the sandbox or the pool. After a
// suspension, pass the answers with Sandbox.SetResolutions and run the same
// script again.
func (r *Runner) Run(ctx context.Context, name, src string, opt Options) (*gpy.Result, error) {
	res, _, err := r.execute(ctx, name, src, opt, false)
	return res, err
}

// execute runs a script. In a turn of the agent loop the sandbox decides the
// clock and the seed, which it stores for a script that runs again, and takes
// the output as its log.
func (r *Runner) execute(ctx context.Context, name, src string, opt Options, turn bool) (*gpy.Result, string, error) {
	if opt.Now.IsZero() {
		opt.Now = time.Now()
	}
	pyCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	res := &gpy.Result{Vars: opt.Vars}
	var err error
	ran := false
	r.run = &run{name: name, cancel: cancel, turn: turn, now: opt.Now}
	defer func() { r.run = nil }()
	r.run.exec = func() {
		ran = true
		r.readClock()
		if turn {
			opt.Seed = uint64(r.js("Math", "random").ToFloat() * (1 << 53))
		}
		res, err = r.cfg.Pool.Run(pyCtx, gpy.Job{Tenant: r.cfg.Tenant, Name: name, Source: src, Check: true, RunOptions: gpy.RunOptions{
			Limits: r.cfg.Limits, Inputs: opt.Inputs, Keep: opt.Keep, Vars: opt.Vars, Host: r.host, Seed: &opt.Seed, Now: func() time.Time { return r.run.now }}})
		if r.run.halted != nil {
			panic(r.run.halted) // continue to stop the sandbox
		}
		if out := strings.TrimRight(res.Output, "\n"); turn && out != "" {
			r.js("", "log", r.sb.Runtime().ToValue(out))
		}
	}
	logs, _, execErr := r.sb.ExecuteTurnContext(ctx, entry+"()", nil)
	if execErr != nil {
		return res, logs, execErr
	}
	if !ran {
		return res, logs, errors.New("thinkingcore: the sandbox did not run the script")
	}
	return res, logs, err
}

// RunTurn is Run for one turn of the agent loop: the sandbox decides the clock
// and the seed, which it stores for a script that runs again, and what the
// script prints is its log.
func (r *Runner) RunTurn(ctx context.Context, name, src string, opt Options) (*gpy.Result, string, error) {
	return r.execute(ctx, name, src, opt, true)
}

// Global offers a function that is bound in the sandbox but is not a function
// of a pack, such as answer. It does not pass the gate, so the host must have
// put it there for scripts to call. An empty module makes it a global function.
func (r *Runner) Global(global, module, signature string) error {
	fn := r.sb.Runtime().Get(global)
	if _, ok := goja.AssertFunction(fn); !ok {
		return fmt.Errorf("thinkingcore: the sandbox has no function %q", global)
	}
	n, err := paramCount(signature)
	if err != nil {
		return err
	}
	if module == "" {
		return r.host.Func(signature, r.function(fn, n, nil))
	}
	return r.host.ModuleFunc(module, signature, r.function(fn, n, nil))
}

// js calls a function of the sandbox itself, such as Date.now.
func (r *Runner) js(object, name string, args ...goja.Value) goja.Value {
	o := r.sb.Runtime().GlobalObject()
	if object != "" {
		o = o.Get(object).ToObject(r.sb.Runtime())
	}
	fn, ok := goja.AssertFunction(o.Get(name))
	if !ok {
		panic(fmt.Errorf("thinkingcore: the sandbox has no %s.%s", object, name))
	}
	v, err := fn(o, args...)
	if err != nil {
		panic(err)
	}
	return v
}

// Prompt describes the functions to a model, as Python stubs.
func (r *Runner) Prompt() string {
	var b strings.Builder
	last := ""
	for _, f := range r.cfg.Funcs {
		module, name := splitName(f.Name)
		if module != last && module != "" {
			fmt.Fprintf(&b, "# import %s, then call %s.%s(...)\n", module, module, name)
		}
		last = module
		sig := strings.TrimSuffix(strings.TrimSpace(f.Signature), ":")
		fmt.Fprintf(&b, "%s:\n    \"\"\"%s\"\"\"\n\n", sig, f.Doc)
	}
	return strings.TrimSpace(b.String())
}
