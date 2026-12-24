//go:build language

// The agent loop of thinking-core with Python. It needs a thinking-core that
// has agentloop.Language, which no release has yet; see README.md.

package thinkingcore_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/mind-vm/gpy"
	"github.com/mind-vm/gpy/adapters/thinkingcore"
	"github.com/mind-vm/thinking-core/agentloop"
	"github.com/mind-vm/thinking-core/agentloopmem"
	"github.com/mind-vm/thinking-core/ext"
	"github.com/mind-vm/thinking-core/llm"
	"github.com/mind-vm/thinking-core/sandbox"
)

var _ agentloop.Language = (*thinkingcore.Language)(nil)

// model plays the model: it gives the next reply and keeps every prompt.
type model struct {
	native  bool
	replies []string
	prompts []string
}

func (m *model) Name() string { return "scripted" }
func (m *model) Complete(ctx context.Context, r llm.CompletionRequest) (llm.CompletionResponse, error) {
	return m.Stream(ctx, r, nil)
}
func (m *model) Stream(_ context.Context, r llm.CompletionRequest, _ func(string)) (llm.CompletionResponse, error) {
	var b strings.Builder
	for _, t := range r.Tools {
		fmt.Fprintf(&b, "TOOL %s: %s\n", t.Name, t.Description)
	}
	for _, x := range r.Messages {
		fmt.Fprintf(&b, "--- %s\n%s\n", x.Role, x.Content)
		for _, c := range x.ToolCalls {
			fmt.Fprintf(&b, "CALL %s %s\n", c.Name, c.Arguments)
		}
	}
	m.prompts = append(m.prompts, b.String())
	if len(m.replies) == 0 {
		return llm.CompletionResponse{}, errors.New("no replies left")
	}
	reply := m.replies[0]
	m.replies = m.replies[1:]
	out := llm.CompletionResponse{Content: reply, InputTokens: 1, OutputTokens: 1}
	if code, ok := thinkingcore.ExtractScript(reply); ok && m.native {
		args, _ := json.Marshal(map[string]string{"code": code})
		out.Content, out.ToolCalls = "", []llm.ToolCall{{ID: "1", Name: "python", Arguments: string(args)}}
	}
	return out, nil
}

type builder struct{ docs *docs }

func (b builder) Build(context.Context, agentloop.Session, agentloop.Scope, sandbox.OnEvent) (*sandbox.Sandbox, func(), error) {
	sb := sandbox.New(ext.StoresPack(b.docs))
	sb.SetGate(sandbox.GateConfig{Approvals: later{}})
	return sb, func() {}, nil
}

func block(code string) string { return "```python\n" + code + "\n```" }

// Every phase runs in a new Loop with a new sandbox, as after a restart: the
// variables come from the session's state alone.
func TestLoop(t *testing.T) {
	for _, channel := range []agentloop.Channel{agentloop.ChannelText, agentloop.ChannelTool} {
		t.Run(fmt.Sprint("channel ", channel), func(t *testing.T) {
			pool, err := gpy.NewPool(gpy.PoolConfig{MaxConcurrent: 2})
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close(bg)
			lang, err := thinkingcore.NewLanguage(thinkingcore.Config{Pool: pool, Funcs: thinkingcore.Stores})
			if err != nil {
				t.Fatal(err)
			}
			m := &model{native: channel == agentloop.ChannelTool, replies: []string{
				"I will look at the documents.",
				"First the list.\n\n" + block("import stores\ntitles = [d['title'] for d in stores.list()]\ntext = '''\n```\nnot the end\n```\n'''\nprint(limit, len(titles))"),
				block("def size(id): return len(stores.read(id))\nsizes = {'a': size('a')}\nsizes['b'] = size('b')\nsizes['b'] / 0"),
				block("total = sum(sizes.values()) + missing"),
				block("total = sum(sizes.values())"),
				block("size('a')"),
				block("answer({'titles': titles, 'total': total})"),
			}}
			d := &docs{}
			sessions, steps, cache := agentloopmem.NewSessionStore(nil), agentloopmem.NewStepStore(), sandbox.NewMemoryCallCache()
			step := func(req agentloop.StepRequest) (agentloop.StepResult, error) {
				req.SessionID = "s"
				return agentloop.New(agentloop.Config{LLM: m, Sessions: sessions, Steps: steps, SandboxBuilder: builder{d}, CallCache: cache,
					Channel: channel, Language: lang, RequireScript: true,
					Policy: sandbox.PolicyFunc(func(_ context.Context, c sandbox.Call) sandbox.Decision {
						if c.Name == "stores.read" && c.String(0) == "b" {
							return sandbox.Approve("ask first")
						}
						return sandbox.Allow()
					})}).Step(bg, req)
			}
			res, err := step(agentloop.StepRequest{Message: "How long are the documents?", InitialState: json.RawMessage(`{"limit": 3}`)})
			waits := 0
			for i := 0; i < 40 && res.Outcome != agentloop.OutcomeAnswered; i++ {
				req := agentloop.StepRequest{}
				if res.Outcome == agentloop.OutcomeSuspended {
					waits++
					req.Resume = &agentloop.Resume{Call: res.Suspend.Call, Kind: agentloop.ResumeGranted}
				} else if err != nil {
					t.Fatal(err)
				}
				res, err = step(req)
			}
			if err != nil || res.Outcome != agentloop.OutcomeAnswered {
				t.Fatalf("%v: %v\n%s", res.Outcome, err, m.prompts[len(m.prompts)-1])
			}
			var got struct {
				Titles []string
				Total  int
			}
			if err := json.Unmarshal([]byte(res.FinalText), &got); err != nil || len(got.Titles) != 3 || got.Total != 30+14 {
				t.Errorf("answer %s", res.FinalText)
			}
			if waits != 1 || fmt.Sprint(d.reads) != "[a b]" {
				t.Errorf("%d waits, reads %v: the calls before the wait must not be repeated", waits, d.reads)
			}
			all := strings.Join(m.prompts, "\n=====\n")
			if f := os.Getenv("PROMPTS"); f != "" {
				os.WriteFile(fmt.Sprint(f, channel), []byte(all), 0o644)
			}
			for _, want := range []string{"3 3", "variables set before the error are kept", "ZeroDivisionError", "variables are unchanged", "name 'missing' is not defined",
				"'size' is not defined: it was not kept", "sizes: {a: int, b: int}", "limit: int", "def list() -> list[dict]"} {
				if !strings.Contains(all, want) {
					t.Errorf("the prompts do not have %q", want)
				}
			}
			if bad := regexp.MustCompile(`(?i)javascript|typescript|console\.log|\blog\(|\blogs\b|logged|\bstate\b|__vars|declare `).FindString(all); bad != "" {
				t.Errorf("the prompts speak of %q", bad)
			}
		})
	}
}
