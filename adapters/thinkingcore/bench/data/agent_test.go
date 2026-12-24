//go:build language

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mind-vm/thinking-core/bench"
)

// The agent loop with an endpoint that plays the model: every task is solved
// with the reference solution, whose result goes to answer().
func TestAgent(t *testing.T) {
	tasks := allTasks(bench.Generate(1))
	seen := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Messages []struct{ Role, Content string }
			Tools    []struct{ Function struct{ Name string } }
		}
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &in); err != nil {
			t.Error(err)
		}
		name := in.Tools[0].Function.Name
		if !seen[name] {
			seen[name] = true
			if f := os.Getenv("PROMPTS"); f != "" {
				os.WriteFile(f+"-"+name+".txt", []byte(in.Messages[0].Content+"\n\n=== "+in.Messages[1].Role+"\n"+in.Messages[1].Content), 0o644)
			}
		}
		ext, code := map[string]string{"javascript": ".js", "python": ".py"}[name], ""
		for _, k := range tasks {
			if strings.HasSuffix(in.Messages[1].Content, k.Prompt) {
				code = read(t, "prelude"+ext) + read(t, k.ID+ext)
			}
		}
		// The solutions print their result with show().
		code = map[string]string{
			"javascript": strings.Replace(code, "log(JSON.stringify(o))", "answer(o)", 1),
			"python":     strings.Replace(code, "print(json.dumps(kw))", "answer(kw)", 1),
		}[name]
		args, _ := json.Marshal(map[string]string{"code": code})
		chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "finish_reason": "tool_calls", "delta": map[string]any{"role": "assistant",
			"tool_calls": []any{map[string]any{"index": 0, "id": "1", "type": "function", "function": map[string]any{"name": name, "arguments": string(args)}}}}}},
			"usage": map[string]any{"prompt_tokens": 1000, "completion_tokens": 100}})
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
	}))
	defer srv.Close()
	t.Setenv("MELIOUS_API_KEY", "test")
	file := filepath.Join(t.TempDir(), "agent.jsonl")
	if err := test([]string{"m"}, srv.URL, file, 1, 1_000_000, 1, 60_000, true, false); err != nil {
		t.Fatal(err)
	}
	all, err := load(file)
	if err != nil || len(all) != 32 {
		t.Fatalf("%d runs, %v", len(all), err)
	}
	for _, r := range all {
		if !r.Correct || r.Seconds <= r.ModelSeconds || r.ModelSeconds <= 0 || r.Turns != 1 || r.Prompt+r.Output != 1100 {
			t.Errorf("%s: %s %s, %d turns, %d tokens %v", r.key(), r.Why, r.Error, r.Turns, r.Prompt+r.Output, r.Scripts)
		}
	}
}
