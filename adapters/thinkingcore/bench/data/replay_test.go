package main

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/mind-vm/thinking-core/bench"
)

// The recorded Python scripts of a finished test run again without a model.
// Scripts that used a variable of an earlier script must work now.
func TestReplay(t *testing.T) {
	results, _ := load("results.jsonl")
	if len(results) == 0 {
		t.Skip("no recorded results")
	}
	if os.Getenv("REPLAY") == "" {
		t.Skip("set REPLAY=1")
	}
	l := languages(t)[2] // with variables kept
	data := map[int]*bench.Data{1: bench.Generate(1), 2: bench.Generate(2)}
	scripts, before, after, changed := 0, 0, 0, 0
	for _, r := range results {
		if r.Lang != "python" {
			continue
		}
		run := l.start(data[r.Rep])
		for _, s := range r.Scripts {
			scripts++
			out, err := run(context.Background(), s.Code)
			if s.Error != "" {
				before++
			}
			if err != nil {
				after++
				t.Logf("%s: %v", r.key(), err)
			}
			if s.Error == "" && strings.TrimSpace(clipOutput(out)) != strings.TrimSpace(s.Output) {
				changed++
				t.Logf("%s: output changed\n%.300s\n---\n%.300s", r.key(), s.Output, out)
			}
		}
	}
	t.Logf("%d scripts, failed before %d, now %d, output changed %d", scripts, before, after, changed)
}
