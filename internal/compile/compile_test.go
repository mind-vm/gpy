package compile

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/mind-vm/gpy/internal/syntax"
)

func TestCorpus(t *testing.T) {
	dir := os.Getenv("GPY_CORPUS")
	if dir == "" {
		t.Skip("GPY_CORPUS not set")
	}
	ok, n := 0, 0
	filepath.WalkDir(dir, func(p string, d os.DirEntry, _ error) error {
		if filepath.Ext(p) != ".py" {
			return nil
		}
		b, _ := os.ReadFile(p)
		m, err := syntax.Parse(filepath.Base(p), string(b))
		if err != nil {
			return nil
		}
		n++
		mod, err := Compile(m, "__main__", false, true)
		if err != nil {
			t.Log(err)
			return nil
		}
		ok++
		pr := &Program{Main: mod}
		q, err := Unmarshal(pr.Marshal())
		if err != nil || !reflect.DeepEqual(q.Main.Code.Ins, mod.Code.Ins) || string(q.Marshal()) != string(pr.Marshal()) {
			t.Errorf("%s: marshal round trip failed: %v", p, err)
		}
		return nil
	})
	t.Logf("%d/%d compiled", ok, n)
}

func FuzzCompile(f *testing.F) {
	f.Add("def f(a, *, b=1, **k):\n  try:\n    return [x for x in a if (y := x)]\n  finally:\n    with a as b: pass\n")
	f.Add("class A(B):\n  def __init__(s):\n    super().__init__()\n    for i in s:\n      try: break\n      except A as e: continue\n")
	f.Add("match x:\n  case {'a': [1, *r], **k} if r: pass\n  case A(b=1) | None: pass\n")
	f.Fuzz(func(t *testing.T, s string) {
		m, err := syntax.Parse("f.py", s)
		if err == nil {
			Compile(m, "m", false, true)
		}
	})
}
