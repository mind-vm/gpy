package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommands(t *testing.T) {
	dir := t.TempDir()
	write := func(name, src string) string {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("lib.py", "from pkg.sub import N\ndef twice(x): return x * N\n")
	write("pkg/__init__.py", "")
	write("pkg/sub.py", "from . import const\nN = const.TWO\n")
	write("pkg/const.py", "TWO = 2\n")
	ok := write("ok.py", "import lib\nprint('hi', name)\nlib.twice(21)\n")
	bad := write("bad.py", "x = undefined_name\n")
	fail := write("fail.py", "def f():\n    raise ValueError('no')\nf()\n")
	loop := write("loop.py", "while True: pass\n")
	write("t/test_a.py", "def test_ok(): assert 1 + 1 == 2\ndef test_bad(): assert 1 == 2, 'math'\ndef helper(): pass\n")
	gpyc := filepath.Join(dir, "out.gpyc")

	for _, c := range []struct {
		args string
		code int
		out  string
	}{
		{"run --input name=Bob " + ok, exitOK, "hi Bob\n42\n"},
		{"run " + bad, exitCheck, "undefined-name"},
		{"run --no-check " + bad, exitScript, "NameError: name 'undefined_name' is not defined"},
		{"run " + fail, exitScript, "line 2, in f\nValueError: no"},
		{"run --max-steps 1000 " + loop, exitLimit, "step limit exceeded"},
		{"run --max-steps 0 --max-time 50ms " + loop, exitLimit, "execution time limit exceeded"},
		{"check " + ok + " --inputs name", exitOK, ""},
		{"check --json " + bad, exitCheck, `"code": "undefined-name"`},
		{"build " + ok + " -o " + gpyc, exitOK, ""},
		{"run --input name=[1,2] --json " + gpyc, exitOK, `"value": 42`},
		{"test " + filepath.Join(dir, "t"), exitScript, "AssertionError: math\n1 passed, 1 failed"},
		{"test --run ok " + filepath.Join(dir, "t") + "/...", exitOK, "1 passed, 0 failed"},
		{"version", exitOK, "gpy "},
		{"nope", exitUsage, "unknown command"},
	} {
		var out bytes.Buffer
		if code := command(context.Background(), strings.Fields(c.args), strings.NewReader(""), &out, &out); code != c.code || !strings.Contains(out.String(), c.out) {
			t.Errorf("gpy %s: exit %d, want %d; output:\n%s", c.args, code, c.code, out.String())
		}
	}
}
