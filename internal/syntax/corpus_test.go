package syntax

import (
	"os"
	"path/filepath"
	"testing"
)

// TestCorpus parses every Python file below GPY_CORPUS.
func TestCorpus(t *testing.T) {
	dir := os.Getenv("GPY_CORPUS")
	if dir == "" {
		t.Skip("GPY_CORPUS not set")
	}
	ok, n := 0, 0
	filepath.WalkDir(dir, func(p string, d os.DirEntry, _ error) error {
		if filepath.Ext(p) == ".py" {
			b, _ := os.ReadFile(p)
			n++
			if _, err := Parse(filepath.Base(p), string(b)); err != nil {
				t.Log(err)
			} else {
				ok++
			}
		}
		return nil
	})
	t.Logf("%d/%d parsed", ok, n)
}
