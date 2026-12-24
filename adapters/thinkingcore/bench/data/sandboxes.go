package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mind-vm/gpy"
	"github.com/mind-vm/thinking-core/bench"
	"github.com/mind-vm/thinking-core/sandbox"
)

//go:embed prompt-js.txt
var promptJS string

//go:embed prompt-py.txt
var promptPy string

// language is one side of the comparison. Everything else is shared.
type language struct {
	name   string // also the name of the tool
	prompt string
	start  func(d *bench.Data) runner
}

// runner executes the scripts of one run. The error is what the script did
// wrong, the text what it printed.
type runner func(ctx context.Context, code string) (string, error)

const maxOutput = 16 << 10 // of one script, shown to the model

var tools = func() map[string]bench.Tool {
	m := map[string]bench.Tool{}
	for _, t := range bench.Tools() {
		m[t.Name] = t
	}
	return m
}()

// callTool answers with whole numbers as integers: Python shows the
// difference, JavaScript does not have it.
func callTool(d *bench.Data, name string, args map[string]any) (any, error) {
	v, err := tools[name].Call(d, args)
	if err != nil {
		return nil, err
	}
	return integers(v), nil
}

func integers(v any) any {
	switch v := v.(type) {
	case float64:
		if v == float64(int64(v)) {
			return int64(v)
		}
	case []any:
		for i := range v {
			v[i] = integers(v[i])
		}
	case map[string]any:
		for k := range v {
			v[k] = integers(v[k])
		}
	}
	return v
}

func javascript() language {
	return language{"javascript", promptJS, func(d *bench.Data) runner {
		var funcs []sandbox.FuncSpec
		for js, name := range map[string]string{"listCustomers": "list_customers", "getCustomer": "get_customer", "listInvoices": "list_invoices", "queryUsage": "query_usage"} {
			funcs = append(funcs, sandbox.FuncSpec{Name: js, Class: sandbox.Compute, Handler: func(c sandbox.Call) (any, error) {
				args := c.Map(0)
				if name == "get_customer" {
					args = map[string]any{"id": c.String(0)}
				} else if c.Arg(0) != nil && args == nil {
					return nil, fmt.Errorf("%s: pass the options as an object", js)
				}
				return callTool(d, name, args)
			}})
		}
		sb := sandbox.New(sandbox.Pack{Name: "data", Funcs: funcs})
		sb.SetMaxLogBytes(-1)
		sb.SetExecTimeout(30 * time.Second)
		var state json.RawMessage
		return func(ctx context.Context, code string) (string, error) {
			logs, next, err := sb.ExecuteTurnContext(ctx, code, state)
			if next != nil {
				state = next
			}
			return logs, err
		}
	}}
}

// python keeps the variables between the scripts of a run if keep is set.
// The recorded test ran without.
func python(pool *gpy.Pool, keep bool) language {
	return language{"python", promptPy, func(d *bench.Data) runner {
		h := gpy.NewHost()
		must := func(err error) {
			if err != nil {
				panic(err)
			}
		}
		call := func(name string, kv ...any) (any, error) {
			args := map[string]any{}
			for i := 0; i < len(kv); i += 2 {
				if s, ok := kv[i+1].(*string); ok {
					if s != nil {
						args[kv[i].(string)] = *s
					}
				} else {
					args[kv[i].(string)] = kv[i+1]
				}
			}
			return callTool(d, name, args)
		}
		must(h.Func("def list_customers(country: str | None = None, plan: str | None = None, page: int = 1) -> dict",
			func(country, plan *string, page int) (any, error) {
				return call("list_customers", "country", country, "plan", plan, "page", page)
			}))
		must(h.Func("def get_customer(id: str) -> dict", func(id string) (any, error) { return call("get_customer", "id", id) }))
		must(h.Func("def list_invoices(customer_id: str | None = None, status: str | None = None, month: str | None = None, page: int = 1) -> dict",
			func(customer, status, month *string, page int) (any, error) {
				return call("list_invoices", "customer_id", customer, "status", status, "month", month, "page", page)
			}))
		must(h.Func("def query_usage(customer_id: str | None = None, feature: str | None = None, from_day: str | None = None, to_day: str | None = None) -> dict",
			func(customer, feature, from, to *string) (any, error) {
				return call("query_usage", "customer_id", customer, "feature", feature, "from_day", from, "to_day", to)
			}))
		state := map[string]any{}
		must(h.Func("def _save_state(state: dict) -> None", func(s map[string]any) error {
			b, err := json.Marshal(s)
			if err != nil {
				return gpy.Raise("TypeError", "state must hold JSON values only: %v", err)
			}
			dec := json.NewDecoder(bytes.NewReader(b))
			dec.UseNumber()
			state = map[string]any{}
			return dec.Decode(&state)
		}))
		var vars []byte
		return func(ctx context.Context, code string) (string, error) {
			res, err := pool.Run(ctx, gpy.Job{Name: "script.py", Source: code + "\n_save_state(state)\n", Check: true, RunOptions: gpy.RunOptions{
				Keep: keep, Vars: vars, Host: h, Inputs: map[string]any{"state": state},
				Limits: gpy.Limits{Memory: 256 << 20, Steps: gpy.Unlimited, ExecTime: 30 * time.Second, Output: 4 << 20, HostCalls: gpy.Unlimited, Exchange: 64 << 20}}})
			vars = res.Vars
			var se *gpy.ScriptError
			if errors.As(err, &se) {
				err = errors.New(se.Format())
			}
			return strings.TrimSuffix(res.Output, "\n"), err
		}
	}}
}

// clipOutput keeps the start and the end, like thinking-core.
func clipOutput(s string) string {
	if len(s) <= maxOutput {
		return s
	}
	head := maxOutput * 3 / 4
	return strings.ToValidUTF8(s[:head], "") + fmt.Sprintf("\n... %d bytes left out; print less ...\n", len(s)-maxOutput) + strings.ToValidUTF8(s[len(s)-(maxOutput-head):], "")
}
