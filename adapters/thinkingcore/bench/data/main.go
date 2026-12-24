// Command data compares JavaScript and Python on questions about data: the
// same loop, model, functions and limits, only the language of the scripts
// differs. See RULE.md.
//
//	go run ./bench/data -models glm-5.3-flash -reps 2
//	go run ./bench/data -show
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mind-vm/gpy"
	"github.com/mind-vm/thinking-core/bench"
)

type message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	// Some models want their thinking back while they call tools.
	Reasoning string `json:"reasoning_content,omitempty"`
}
type toolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}
type reply struct {
	Choices []struct{ Message message }
	Usage   struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	}
}

type script struct {
	Code   string `json:"code"`
	Output string `json:"output"`
	Error  string `json:"error,omitempty"`
}

type result struct {
	Lang, Model, Task string
	Rep               int
	Correct           bool
	Why               string `json:",omitempty"` // what was wrong with the answer
	Error             string `json:",omitempty"` // why there is no answer
	Aborted           bool   `json:",omitempty"` // by the provider or the token limit: only its tokens count
	Answer            string
	Turns             int
	Prompt, Output    int // tokens
	// With -agent: the whole run, and the part of it spent waiting for the model.
	Seconds, ModelSeconds float64  `json:",omitempty"`
	Notes                 []string `json:",omitempty"` // warnings of the agent loop
	Scripts               []script
}

func (r result) key() string { return fmt.Sprint(r.Lang, "|", r.Model, "|", r.Task, "|", r.Rep) }

// budget stops the whole test before it exceeds its tokens.
type budget struct {
	mu          sync.Mutex
	limit, used int
	held        int
	stop        error // set when no further request can succeed
}

var errBudget = errors.New("token limit of the test reached")

func (b *budget) take(n int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stop != nil {
		return b.stop
	}
	if b.used+b.held+n > b.limit {
		return errBudget
	}
	b.held += n
	return nil
}
func (b *budget) settle(n, used int) {
	b.mu.Lock()
	b.held -= n
	b.used += used
	b.mu.Unlock()
}

type client struct {
	url, key string
	tokens   *budget
	pace     <-chan time.Time // one request per tick
	agent    bool             // see runAgent
	pool     *gpy.Pool
}

const (
	maxTurns = 12
	// maxReply is larger for the complex tasks: more thinking.
	maxReplyComplex = 16000
	maxReply        = 8000 // with the thinking of the model
)

func (c client) complete(ctx context.Context, model string, msgs []message, tool any, last int) (reply, error) {
	reserve := max(last, 2000) + maxReply
	if err := c.tokens.take(reserve); err != nil {
		return reply{}, err
	}
	var r reply
	defer func() { c.tokens.settle(reserve, r.Usage.PromptTokens+r.Usage.CompletionTokens) }()
	body, _ := json.Marshal(map[string]any{"model": model, "messages": msgs, "tools": []any{tool}, "max_tokens": maxReply})
	for try := 0; ; try++ {
		select {
		case <-c.pace:
		case <-ctx.Done():
			return r, ctx.Err()
		}
		req, _ := http.NewRequestWithContext(ctx, "POST", c.url+"/chat/completions", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+c.key)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		var b []byte
		status, wait := 0, time.Duration(4<<try)*time.Second
		if err == nil {
			if n, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil {
				wait = time.Duration(n+1) * time.Second
			}
			status = res.StatusCode
			b, err = io.ReadAll(res.Body)
			res.Body.Close()
		}
		if err == nil && status == 200 {
			if err := json.Unmarshal(b, &r); err != nil {
				return r, err
			}
			if len(r.Choices) == 0 {
				return r, errors.New("the reply has no choices")
			}
			return r, nil
		}
		if err == nil {
			err = fmt.Errorf("HTTP %d: %.200s", status, b)
			if status == 401 || status == 402 || bytes.Contains(b, []byte(`"billing_error"`)) {
				c.tokens.mu.Lock()
				c.tokens.stop = err
				c.tokens.mu.Unlock()
				return r, err
			}
		}
		if ctx.Err() != nil || try == 3 || status != 0 && status != 429 && status < 500 {
			return r, err
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
		}
	}
}

// runAgent runs the agent loop of thinking-core instead of the one here. It
// needs the build tag language, see AGENT.md.
var runAgent func(ctx context.Context, c client, l language, model string, d *bench.Data, t bench.Task, rep int) result

func (c client) run(ctx context.Context, l language, model string, d *bench.Data, t bench.Task, rep int) result {
	if c.agent {
		return runAgent(ctx, c, l, model, d, t, rep)
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
	defer cancel()
	out := result{Lang: l.name, Model: model, Task: t.ID, Rep: rep}
	verb := map[string]string{"javascript": "logs", "python": "prints"}[l.name]
	title := map[string]string{"javascript": "JavaScript", "python": "Python"}[l.name]
	tool := map[string]any{"type": "function", "function": map[string]any{"name": l.name,
		"description": "Run one " + title + " script in the sandbox. Returns what the script " + verb + ".",
		"parameters": map[string]any{"type": "object", "required": []string{"code"},
			"properties": map[string]any{"code": map[string]any{"type": "string", "description": "The script."}}}}}
	msgs := []message{{Role: "system", Content: bench.Persona + "\n\n" + l.prompt}, {Role: "user", Content: t.Prompt}}
	exec := l.start(d)
	last := 0
	for out.Turns < maxTurns {
		r, err := c.complete(ctx, model, msgs, tool, last)
		if err != nil {
			out.Error = err.Error()
			// Too slow counts as no answer, a broken connection does not.
			out.Aborted = !errors.Is(err, context.DeadlineExceeded)
			return out
		}
		out.Turns++
		out.Prompt += r.Usage.PromptTokens
		out.Output += r.Usage.CompletionTokens
		last = r.Usage.PromptTokens + r.Usage.CompletionTokens
		m := r.Choices[0].Message
		if len(m.ToolCalls) == 0 {
			out.Answer = m.Content
			out.Correct, out.Why = t.Check(m.Content)
			return out
		}
		m.Role = "assistant"
		for i := range m.ToolCalls {
			m.ToolCalls[i].Type = "function"
		}
		msgs = append(msgs, m)
		for _, call := range m.ToolCalls {
			var args struct{ Code string }
			text := ""
			switch err := json.Unmarshal([]byte(call.Function.Arguments), &args); {
			case call.Function.Name != l.name:
				text = fmt.Sprintf("Error: there is no tool %q; call its function inside a script", call.Function.Name)
			case err != nil:
				text = "Error: the arguments are not a JSON object: " + err.Error()
			default:
				logs, err := exec(ctx, args.Code)
				s := script{Code: args.Code, Output: clipOutput(logs)}
				text = s.Output
				if err != nil {
					s.Error = clipOutput(err.Error())
					text = strings.TrimSpace(text + "\nError: " + s.Error)
				}
				if strings.TrimSpace(text) == "" {
					text = "(the script showed nothing)"
				}
				out.Scripts = append(out.Scripts, s)
			}
			msgs = append(msgs, message{Role: "tool", ToolCallID: call.ID, Content: text})
		}
	}
	out.Error = fmt.Sprintf("no answer after %d turns", maxTurns)
	return out
}

func main() {
	gpy.WorkerMain()
	models := flag.String("models", "glm-5.3-flash,deepseek-v4-flash-0731,deepseek-v4.1-flash", "models, separated by commas")
	url := flag.String("url", "https://api.melious.ai/v1", "OpenAI-compatible endpoint")
	reps := flag.Int("reps", 2, "repetitions, each with data of its own")
	limit := flag.Int("limit", 950_000, "tokens for the whole test, including earlier results in -out")
	parallel := flag.Int("parallel", 6, "runs at the same time")
	rpm := flag.Int("rpm", 100, "requests per minute; the account may send 120")
	file := flag.String("out", "bench/data/results.jsonl", "results; finished runs are not repeated")
	agent := flag.Bool("agent", false, "use the agent loop of thinking-core")
	complex := flag.Bool("complex", false, "the tasks of complex.go, with -agent")
	only := flag.Bool("show", false, "only show the results")
	flag.Parse()
	if *complex {
		taskSet = func(_ *bench.Data, rep int) (out []bench.Task) {
			for _, t := range complexTasks(rep) {
				out = append(out, t.Task)
			}
			return out
		}
	}
	if err := test(strings.Split(*models, ","), *url, *file, *reps, *limit, *parallel, *rpm, *agent, *only); err != nil {
		fmt.Fprintln(os.Stderr, "data:", err)
		os.Exit(1)
	}
}

// taskSet is what a test asks.
var taskSet = func(d *bench.Data, _ int) []bench.Task { return allTasks(d) }

func load(file string) (out []result, err error) {
	f, err := os.Open(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	s.Buffer(nil, 64<<20)
	for s.Scan() {
		var r result
		if err := json.Unmarshal(s.Bytes(), &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, s.Err()
}

func test(models []string, url, file string, reps, limit, parallel, rpm int, agent, only bool) error {
	if agent && !only && runAgent == nil {
		return errors.New("-agent needs the build tag language, see AGENT.md")
	}
	results, err := load(file)
	if err != nil {
		return err
	}
	if !only {
		key := os.Getenv("MELIOUS_API_KEY")
		if key == "" {
			return errors.New("MELIOUS_API_KEY is not set")
		}
		pool, err := gpy.NewPool(gpy.PoolConfig{MaxConcurrent: parallel, MemoryBudget: int64(parallel) * 256 << 20})
		if err != nil {
			return err
		}
		defer pool.Close(context.Background())
		f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		done := map[string]bool{}
		c := client{url, key, &budget{limit: limit}, time.Tick(time.Minute / time.Duration(rpm)), agent, pool}
		for _, r := range results {
			if !r.Aborted {
				done[r.key()] = true
			}
			c.tokens.used += r.Prompt + r.Output
		}
		langs := []language{javascript(), python(pool, false)}
		var wg sync.WaitGroup
		var mu sync.Mutex
		slots := make(chan struct{}, parallel)
		skipped := 0
		for rep := 1; rep <= reps; rep++ {
			d := bench.Generate(uint64(rep))
			for _, t := range taskSet(d, rep) {
				for _, model := range models {
					for _, l := range langs { // side by side, so that a slow provider affects both
						if done[(result{Lang: l.name, Model: model, Task: t.ID, Rep: rep}).key()] {
							continue
						}
						slots <- struct{}{}
						wg.Go(func() {
							defer func() { <-slots }()
							r := c.run(context.Background(), l, model, d, t, rep)
							mu.Lock()
							defer mu.Unlock()
							if r.Aborted {
								if skipped++; skipped <= 10 {
									fmt.Fprintf(os.Stderr, "aborted: %s: %s\n", r.key(), r.Error)
								}
								if r.Turns == 0 {
									return
								}
							}
							b, _ := json.Marshal(r)
							f.Write(append(b, '\n'))
							results = append(results, r)
						})
					}
				}
			}
		}
		wg.Wait()
		fmt.Printf("%d runs aborted, %d tokens used\n\n", skipped, c.tokens.used)
	}
	show(os.Stdout, results)
	return nil
}

var easy = []string{"lookup", "overdue_de", "pro_signups_2025", "top_enterprise_h1", "manager_march", "top_feature_march", "free_api_q2", "overdue_enterprise_usage"}

// margin is the difference in pairs that decides, see RULE.md.
const margin = 10

func show(w io.Writer, all []result) {
	models := []string{}
	tokens := 0
	var results []result
	for _, r := range all {
		if r.Aborted {
			tokens += r.Prompt + r.Output
		} else {
			results = append(results, r)
		}
	}
	right := map[string]bool{}
	for _, r := range results {
		tokens += r.Prompt + r.Output
		right[r.key()] = r.Correct
		if !slices.Contains(models, r.Model) {
			models = append(models, r.Model)
		}
	}
	slices.Sort(models)
	row := func(name string, sel func(result) bool) {
		for _, l := range []string{"javascript", "python"} {
			n, ok, none, turns, tok, bad, scripts := 0, 0, 0, 0, 0, 0, 0
			for _, r := range results {
				if r.Lang != l || !sel(r) {
					continue
				}
				n++
				if r.Correct {
					ok++
				}
				if r.Error != "" {
					none++
				}
				turns += r.Turns
				tok += r.Prompt + r.Output
				for _, s := range r.Scripts {
					scripts++
					if s.Error != "" {
						bad++
					}
				}
			}
			if n > 0 {
				fmt.Fprintf(w, "| %-28s | %-10s | %3d/%-3d | %3d%% | %4d | %5.1f | %6d | %3d/%-3d |\n", name, l, ok, n, 100*ok/n, none, float64(turns)/float64(n), tok/n, bad, scripts)
			}
		}
	}
	fmt.Fprintln(w, "| | language | right | | no answer | turns | tokens/run | failed scripts |\n|---|---|---|---|---|---|---|---|")
	row("all", func(result) bool { return true })
	row("tasks of thinking-core", func(r result) bool { return slices.Contains(easy, r.Task) })
	row("new tasks", func(r result) bool { return !slices.Contains(easy, r.Task) })
	for _, m := range models {
		row(m, func(r result) bool { return r.Model == m })
	}
	onlyJS, onlyPy, pairs := 0, 0, 0
	for _, r := range results {
		if r.Lang != "python" {
			continue
		}
		o := r
		o.Lang = "javascript"
		js, ok := right[o.key()]
		if !ok {
			continue
		}
		pairs++
		if r.Correct && !js {
			onlyPy++
		}
		if js && !r.Correct {
			onlyJS++
		}
	}
	decision := "no difference"
	if onlyPy-onlyJS >= margin {
		decision = "Python is better"
	} else if onlyJS-onlyPy >= margin {
		decision = "JavaScript is better"
	}
	fmt.Fprintf(w, "\n%d pairs: only Python right %d, only JavaScript right %d. Decision: %s. %d tokens.\n", pairs, onlyPy, onlyJS, decision, tokens)
}
