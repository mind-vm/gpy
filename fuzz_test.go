package gpy_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mind-vm/gpy"
)

// FuzzRun looks for scripts that crash the interpreter or the checker.
// GPY_CORPUS adds the Monty test cases as seeds.
func FuzzRun(f *testing.F) {
	for _, s := range []string{
		"class A:\n  def __init__(s, x): s.x = x\n  def __eq__(s, o): return s.x == o.x\nprint(A(1) == A(2), [A(i) for i in range(3)])",
		"def g(n):\n  try:\n    for i in range(n):\n      x = yield i\n  finally:\n    print(n)\nlist(g(3)); g(2).close(); next(g(1))",
		"import re, json, datetime\nre.sub(r'(a|b)*?c', lambda m: m[0], 'abcabc')\njson.dumps({'a': [1, None, 2.5]}, indent=2)\ndatetime.date(2024,1,1).strftime('%A')",
		"match {'a': [1, 2]}:\n  case {'a': [x, *y], **z}: print(x, y, z)\nf'{1.5:>+10,.2f} {\"a\"!r:^5}'",
		"a = {1, 2} | {3}; b = {**{'x': 1}, 'y': 2}; c, *d = [1, 2, 3]; del b['x']; a -= {1}; d[::-1]; d[0:1] = [4, 5]",
		"for i in range(3):\n  try:\n    if i: continue\n    raise ValueError(i)\n  except ValueError as e: print(repr(e))\n  else: print('else')\n  finally: pass",
		"from datetime import time\ntime.replace()",
		"str.upper(5)",
	} {
		f.Add(s)
	}
	if dir := os.Getenv("GPY_CORPUS"); dir != "" {
		files, _ := filepath.Glob(filepath.Join(dir, "*.py"))
		for _, p := range files {
			if b, err := os.ReadFile(p); err == nil && len(b) < 4000 {
				f.Add(string(b))
			}
		}
	}
	f.Fuzz(func(t *testing.T, src string) {
		gpy.Check("f.py", src, gpy.CheckOptions{})
		p, err := gpy.Compile("f.py", src, gpy.CompileOptions{})
		if err != nil {
			return
		}
		_, err = p.Run(context.Background(), gpy.RunOptions{Limits: gpy.Limits{Steps: 200_000, Memory: 16 << 20, ExecTime: time.Second}})
		var ie *gpy.InternalError
		if errors.As(err, &ie) {
			t.Fatalf("%v\n%s", ie, ie.Stack)
		}
	})
}
