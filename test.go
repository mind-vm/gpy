package gpy

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"time"

	"github.com/mind-vm/gpy/internal/syntax"
)

// TestResult is the outcome of one test function.
type TestResult struct {
	File     string
	Name     string
	Err      error // nil if the test passed
	Output   string
	Duration time.Duration
	Usage    Usage
}

// Test finds test_*.py and *_test.py files below dir and runs every top
// level function named test_* in a sandbox of its own. done is called after
// each test. Modules are resolved relative to opt.Modules, or to fsys.
func Test(ctx context.Context, fsys fs.FS, dir string, copt CompileOptions, ropt RunOptions, done func(TestResult)) error {
	if copt.Modules == nil {
		copt.Modules = fsys
	}
	return fs.WalkDir(fsys, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		n := d.Name()
		if d.IsDir() {
			if p != dir && strings.HasPrefix(n, ".") {
				return fs.SkipDir
			}
			return nil
		}
		if p != dir && !(strings.HasSuffix(n, ".py") && (strings.HasPrefix(n, "test_") || strings.HasSuffix(n, "_test.py"))) {
			return nil
		}
		return testFile(ctx, fsys, p, copt, ropt, done)
	})
}

func testFile(ctx context.Context, fsys fs.FS, p string, copt CompileOptions, ropt RunOptions, done func(TestResult)) error {
	src, err := fs.ReadFile(fsys, path.Clean(p))
	if err != nil {
		return err
	}
	m, err := syntax.Parse(p, string(src))
	if err != nil {
		done(TestResult{File: p, Name: "compile", Err: err})
		return nil
	}
	for _, s := range m.Body {
		f, ok := s.(*syntax.FunctionDef)
		if !ok || !strings.HasPrefix(f.Name, "test_") {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		r := TestResult{File: p, Name: f.Name}
		// The call goes after the source, so line numbers stay correct.
		prog, err := Compile(p, string(src)+fmt.Sprintf("\n%s()\n", f.Name), copt)
		if err != nil {
			r.Err = err
			done(r)
			continue
		}
		t := time.Now()
		res, err := prog.Run(ctx, ropt)
		r.Err, r.Output, r.Usage, r.Duration = err, res.Output, res.Usage, time.Since(t)
		done(r)
	}
	return nil
}
