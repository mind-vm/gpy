//go:build language

package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/mind-vm/gpy"
	"github.com/mind-vm/gpy/adapters/thinkingcore"
	"github.com/mind-vm/thinking-core/agentloop"
	"github.com/mind-vm/thinking-core/agentloopmem"
	"github.com/mind-vm/thinking-core/bench"
	"github.com/mind-vm/thinking-core/llm"
	"github.com/mind-vm/thinking-core/sandbox"
)

var (
	params = map[string][]string{
		"list_customers": {"country", "plan", "page"}, "get_customer": {"id"}, "list_invoices": {"customer_id", "status", "month", "page"},
		"query_usage": {"customer_id", "feature", "from_day", "to_day"},
	}
	pythonFuncs = []thinkingcore.Func{
		{Name: "list_customers", Signature: "def list_customers(country: str | None = None, plan: str | None = None, page: int = 1) -> dict",
			Doc: "CRM customers, 50 per page: {'customers': [Customer], 'page', 'total_pages', 'total'}. plan: free, pro, enterprise.\n    Customer: {'id': 'C0042', 'name', 'country': 'DE', 'plan', 'signup_date': 'YYYY-MM-DD', 'account_manager'}"},
		{Name: "get_customer", Signature: "def get_customer(id: str) -> dict", Doc: "One Customer."},
		{Name: "list_invoices", Signature: "def list_invoices(customer_id: str | None = None, status: str | None = None, month: str | None = None, page: int = 1) -> dict",
			Doc: "Invoices for 2026, 200 per page: {'invoices': [Invoice], 'page', 'total_pages', 'total'}. status: paid, open, overdue.\n    Invoice: {'id', 'customer_id', 'month': 'YYYY-MM', 'amount_cents': int, 'status'}"},
		{Name: "query_usage", Signature: "def query_usage(customer_id: str | None = None, feature: str | None = None, from_day: str | None = None, to_day: str | None = None) -> dict",
			Doc: "Usage from 2026-01-01 to 2026-06-30, every match on one page, days inclusive: {'events': [UsageEvent], 'count'}. feature: api, export, dashboard, sso, alerts.\n    UsageEvent: {'customer_id', 'day': 'YYYY-MM-DD', 'feature', 'units': int}"},
	}
)

// jsAPI is the part of prompt-js.txt that declares the functions of the app.
func jsAPI() string {
	_, api, _ := strings.Cut(promptJS, "declare function log(...values: any[]): void;\n")
	api, _, _ = strings.Cut(api, "```")
	return strings.TrimSpace(api)
}

type builder struct {
	d      *bench.Data // nil for the complex tasks: they need no functions
	python bool
}

func (b builder) Build(_ context.Context, _ agentloop.Session, _ agentloop.Scope, onEvent sandbox.OnEvent) (*sandbox.Sandbox, func(), error) {
	pack := sandbox.Pack{Name: "data"}
	if b.d != nil {
		pack.Prompt = jsAPI()
	}
	js := map[string]string{"list_customers": "listCustomers", "get_customer": "getCustomer", "list_invoices": "listInvoices", "query_usage": "queryUsage"}
	for name, ps := range params {
		if b.d == nil {
			break
		}
		spec := sandbox.FuncSpec{Name: js[name], Class: sandbox.Compute, Handler: func(c sandbox.Call) (any, error) {
			if name == "get_customer" {
				return callTool(b.d, name, map[string]any{"id": c.String(0)})
			}
			return callTool(b.d, name, c.Map(0))
		}}
		if b.python { // by position, as the adapter calls
			spec.Name = name
			spec.Handler = func(c sandbox.Call) (any, error) {
				args := map[string]any{}
				for i, p := range ps {
					if v := c.Arg(i); v != nil {
						args[p] = v
					}
				}
				return callTool(b.d, name, args)
			}
		}
		pack.Funcs = append(pack.Funcs, spec)
	}
	sb := sandbox.New(pack)
	sb.SetExecTimeout(30 * time.Second)
	sb.SetOnEvent(onEvent)
	return sb, func() {}, nil
}

// metered holds the model to the budget and the pace of the test.
type metered struct {
	llm.Client
	c      client
	last   int
	tokens *[2]int
	wait   *time.Duration
	reply  int
}

func (m *metered) Stream(ctx context.Context, r llm.CompletionRequest, f func(string)) (out llm.CompletionResponse, err error) {
	reserve := max(m.last, 2000) + m.reply
	if err := m.c.tokens.take(reserve); err != nil {
		return out, err
	}
	n := m.reply
	r.MaxTokens = &n
	start := time.Now()
	out, err = m.Client.Stream(ctx, r, f)
	*m.wait += time.Since(start)
	used := int(out.InputTokens) + int(out.OutputTokens)
	m.last = used
	m.tokens[0] += int(out.InputTokens)
	m.tokens[1] += int(out.OutputTokens)
	m.c.tokens.settle(reserve, used)
	if err != nil && strings.Contains(err.Error(), "billing_error") {
		m.c.tokens.mu.Lock()
		m.c.tokens.stop = err
		m.c.tokens.mu.Unlock()
	}
	return out, err
}

type paced struct{ pace <-chan time.Time }

func (p paced) RoundTrip(r *http.Request) (*http.Response, error) {
	select {
	case <-p.pace:
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	return http.DefaultTransport.RoundTrip(r)
}

func init() {
	runAgent = func(ctx context.Context, c client, l language, model string, d *bench.Data, t bench.Task, rep int) result {
		out := result{Lang: l.name, Model: model, Task: t.ID, Rep: rep}
		fail := func(err error) result {
			out.Error, out.Aborted = err.Error(), true
			return out
		}
		inner, err := llm.NewOpenAI(llm.Config{APIKey: c.key, BaseURL: c.url, ChatModel: model, RetryBaseDelay: 4 * time.Second, HTTPClient: &http.Client{Transport: paced{c.pace}}})
		if err != nil {
			return fail(err)
		}
		reply, message := maxReply, bench.Persona+"\n\n"+t.Prompt
		if strings.HasPrefix(t.ID, complexPrefix) {
			d, reply, message = nil, maxReplyComplex, t.Prompt
		}
		var tokens [2]int
		var wait time.Duration
		cfg := agentloop.Config{
			LLM: &metered{Client: inner, c: c, tokens: &tokens, wait: &wait, reply: reply}, Model: model, Channel: agentloop.ChannelTool, RequireScript: true,
			Sessions: agentloopmem.NewSessionStore(nil), Steps: agentloopmem.NewStepStore(), Policy: sandbox.PolicyFunc(func(context.Context, sandbox.Call) sandbox.Decision { return sandbox.Allow() }),
			SandboxBuilder: builder{d, l.name == "python"}, MaxIterations: maxTurns, RunTimeout: 6 * time.Minute,
		}
		if l.name == "python" {
			if cfg.Language, err = thinkingcore.NewLanguage(thinkingcore.Config{Pool: c.pool, Funcs: pythonFuncs,
				Limits: gpy.Limits{Memory: 256 << 20, Steps: gpy.Unlimited, ExecTime: 30 * time.Second, Output: 4 << 20, HostCalls: gpy.Unlimited, Exchange: 64 << 20}}); err != nil {
				return fail(err)
			}
		}
		start := time.Now()
		res, err := agentloop.New(cfg).Run(ctx, agentloop.RunRequest{SessionID: "s", Message: message, OnEvent: func(e agentloop.RunEvent) {
			switch e.Type {
			case "llm_call":
				out.Turns++
			case "execute_js":
				out.Scripts = append(out.Scripts, script{Code: e.Content})
			case "execute_js_result":
				s := &out.Scripts[len(out.Scripts)-1]
				if s.Output = e.Content; strings.HasPrefix(e.Content, "Error: ") {
					s.Error = e.Content
				}
			case "warning":
				out.Notes = append(out.Notes, e.Content)
			}
		}})
		out.Seconds, out.ModelSeconds = time.Since(start).Seconds(), wait.Seconds()
		out.Prompt, out.Output, out.Answer = tokens[0], tokens[1], res.FinalText
		switch {
		case err == nil:
			out.Correct, out.Why = t.Check(res.FinalText)
		case res.Status == "max_iterations", errors.Is(err, agentloop.ErrNoScript), errors.Is(err, agentloop.ErrEmptyResponse), errors.Is(err, agentloop.ErrRunTimeout):
			out.Error = err.Error()
		default:
			return fail(err)
		}
		return out
	}
}
