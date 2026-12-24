package main

import (
	"context"
	"testing"

	"github.com/mind-vm/thinking-core/bench"
)

// The answers come from three programs: in Go, Python and JavaScript.
func TestComplexSolutions(t *testing.T) {
	d := bench.Generate(1)
	for _, l := range languages(t)[:2] {
		for rep := 1; rep <= 40; rep++ {
			for _, k := range complexTasks(rep) {
				ext, params := ".js", "const P = "+k.paramsJSON()+";\n"
				if l.name == "python" {
					ext, params = ".py", "P = "+k.paramsJSON()+"\n"
				}
				out, err := l.start(d)(context.Background(), params+read(t, "prelude"+ext)+read(t, k.ID+ext))
				if err != nil {
					t.Errorf("%s %s %d: %v", l.name, k.ID, rep, err)
				} else if ok, why := k.Check(out); !ok {
					t.Errorf("%s %s %d: %s", l.name, k.ID, rep, why)
				}
				if l.name == "python" && rep <= 3 {
					t.Logf("%d %s %v", rep, k.ID, k.Expected)
				}
				if l.name == "python" && rep == 1 {
					t.Log(k.Prompt)
				}
			}
		}
	}
}
