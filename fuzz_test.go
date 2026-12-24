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
		"from decimal import *\nwith localcontext(prec=5, rounding=ROUND_UP) as c:\n  c.traps[Inexact] = False\n  print(Decimal('1.25') ** 3 / 7, Decimal(2).sqrt().quantize(Decimal('0.1')), Decimal(3).ln(), f'{Decimal(-5):+010,.2f}', c.flags)",
		"from decimal import Decimal as D\nD('nan').as_tuple(); D('1e5').shift(2).rotate(-1).scaleb(3); divmod(D(7), 2); hash(D('0.5')); pow(D(3), 4, 5); D((1, (1, 2), -1)).next_plus().logb()",
		"import csv, io\nf = io.StringIO('a,\"b\"\\r\\n1;2')\nr = csv.reader(f, delimiter=';', quoting=4, escapechar='x')\nprint(list(r), r.line_num)\nw = csv.DictWriter(f, ['a']); w.writeheader(); w.writerow({'a': None}); f.seek(1); f.truncate(3); f.getvalue()",
		"import re\nre.findall(r'(?i)(?:(a+)|b*?)+(?=c)|\\b\\w+(?<!x)|(?P<n>[^a-c\\s]{2,})(?P=n)', 'aab bcc zzzz AC')\nre.split(r'(\\s)|,', 'a, b')",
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
