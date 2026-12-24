// Command pyrun runs a Python script against files in memory. It reads
// {"code", "files"} and writes {"files", "err", "warnings"}: what the model
// would have written and what it would have been told.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/mind-vm/gpy"
)

func main() {
	var in struct {
		Code  string
		Files map[string]string
	}
	if err := json.NewDecoder(os.Stdin).Decode(&in); err != nil {
		panic(err)
	}
	if in.Files == nil {
		in.Files = map[string]string{}
	}
	h := gpy.NewHost()
	must := func(err error) {
		if err != nil {
			panic(err)
		}
	}
	f := in.Files
	read := func(p string) (string, error) {
		if t, ok := f[p]; ok {
			return t, nil
		}
		return "", errors.New("no such file")
	}
	must(h.Func("def write_file(path: str, content: str) -> bool", func(p, t string) bool { f[p] = t; return true }))
	must(h.Func("def edit_file(path: str, find: str, replace: str, replace_all: bool = False) -> int", func(p, find, repl string, all bool) (int, error) {
		t, ok := f[p]
		n := strings.Count(t, find)
		switch {
		case !ok:
			return 0, errors.New("no such file " + p)
		case find == "":
			return 0, errors.New("the text to find must not be empty")
		case n == 0:
			return 0, fmt.Errorf("%s does not contain that text", p)
		case n > 1 && !all:
			return 0, fmt.Errorf("that text appears %d times in %s", n, p)
		}
		f[p] = strings.ReplaceAll(t, find, repl)
		return n, nil
	}))
	must(h.Func("def read_file(path: str, offset: int | None = None, limit: int | None = None) -> str", func(p string, _, _ *int) (string, error) { return read(p) }))
	must(h.Func("def read_files(paths: list[str]) -> dict[str, str]", func(ps []string) map[string]string {
		out := map[string]string{}
		for _, p := range ps {
			out[p] = f[p]
		}
		return out
	}))
	must(h.Func("def list_dir(path: str = '.') -> list[dict]", func(string) []any { return []any{} }))
	must(h.Func("def glob(pattern: str) -> list[str]", func(string) []string {
		out := []string{}
		for p := range f {
			out = append(out, p)
		}
		return out
	}))
	must(h.Func("def grep(pattern: str, files: str | None = None, limit: int | None = None, ignore_case: bool = False, context: int = 0) -> list[dict]",
		func(string, *string, *int, bool, int) []any { return []any{} }))
	must(h.Func("def run(argv: list[str], cwd: str | None = None, timeout_ms: int = 30000, stdin: str | None = None, env: dict | None = None) -> dict",
		func([]string, *string, int, *string, map[string]any) map[string]any {
			return map[string]any{"code": 0, "stdout": "", "stderr": "", "timed_out": false}
		}))
	must(h.Func("def note(text: str) -> None", func(string) {}))
	must(h.Func("def answer(result) -> None", func(any) {}))

	out := struct {
		Files    map[string]string `json:"files"`
		Err      string            `json:"err"`
		Warnings []string          `json:"warnings"`
	}{Files: f}
	pool, err := gpy.NewPool(gpy.PoolConfig{Isolation: gpy.InProcess})
	must(err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := pool.Run(ctx, gpy.Job{Name: "script.py", Source: in.Code, Check: true,
		RunOptions: gpy.RunOptions{Host: h, Inputs: map[string]any{"state": map[string]any{}}}})
	var se *gpy.ScriptError
	if errors.As(err, &se) {
		out.Err = se.Format()
	} else if err != nil {
		out.Err = err.Error()
		var sy *gpy.SyntaxError
		if errors.As(err, &sy) {
			out.Err = "SyntaxError: " + out.Err
		}
	}
	for _, w := range res.Warnings {
		out.Warnings = append(out.Warnings, w.Code)
	}
	must(json.NewEncoder(os.Stdout).Encode(out))
}
