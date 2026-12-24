package gpy_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mind-vm/gpy"
)

// The .out files hold the output of CPython 3.14 for the script next to them.
func TestAgainstCPython(t *testing.T) {
	files, _ := filepath.Glob("testdata/cpython/*.py")
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			src, _ := os.ReadFile(f)
			want, err := os.ReadFile(strings.TrimSuffix(f, ".py") + ".out")
			must(t, err)
			r, err := run(t, string(src), gpy.RunOptions{})
			must(t, err)
			g, w := strings.Split(r.Output, "\n"), strings.Split(string(want), "\n")
			for i := range max(len(g), len(w)) {
				if i >= len(g) || i >= len(w) || g[i] != w[i] {
					t.Fatalf("line %d:\n got %q\nwant %q", i+1, g[min(i, len(g)-1)], w[min(i, len(w)-1)])
				}
			}
		})
	}
}
