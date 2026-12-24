package main

import (
	"context"
	"testing"

	"github.com/mind-vm/thinking-core/bench"
)

// How long the reference solutions take, with the calls of the functions:
//
//	go test -run xxx -bench Solutions ./bench/data
//
// Both languages call the same Go functions, which copy their results.
func BenchmarkSolutions(b *testing.B) {
	d := bench.Generate(1)
	for _, k := range allTasks(d) {
		for _, l := range languages(b)[:2] {
			ext := map[string]string{"javascript": ".js", "python": ".py"}[l.name]
			code := read(b, "prelude"+ext) + read(b, k.ID+ext)
			b.Run(k.ID+"/"+l.name, func(b *testing.B) {
				for b.Loop() {
					if _, err := l.start(d)(context.Background(), code); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
