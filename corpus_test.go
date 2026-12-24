package gpy_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/mind-vm/gpy"
)

// outOfScope matches Monty test files for features gpy leaves out on
// purpose: async, files, complex, decimal and Monty's own internals.
var outOfScope = regexp.MustCompile(`^(refcount|gc|async|asyncio|complex|decimal|pathlib|open|io|os|pydantic|csv|tomllib|unicodedata|annotationlib|hashlib|binascii|base64|fs|mount|file|ext_call|ext|host|bytearray|ast|heap|errno|repl|monty|lazy|exec|eval|class__metaclass|sleep|prelude|import__lazy|import__relative|import__monty)`)

// TestMontyCorpus measures compatibility with the test cases of Monty
// (github.com/pydantic/monty, crates/monty/test_cases, MIT license).
// Set GPY_CORPUS to that directory; GPY_CORPUS_V=1 lists the failures.
func TestMontyCorpus(t *testing.T) {
	dir := os.Getenv("GPY_CORPUS")
	if dir == "" {
		t.Skip("GPY_CORPUS not set")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.py"))
	type outcome struct{ name, msg string }
	var mu sync.Mutex
	var fails []outcome
	total, skipped := 0, 0
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for _, f := range files {
		name := filepath.Base(f)
		b, _ := os.ReadFile(f)
		src := string(b)
		if outOfScope.MatchString(name) || regexp.MustCompile(`(?m)^\s*(async def|import (asyncio|decimal|pathlib|io|os|csv)\b|from (asyncio|decimal|pathlib|io|os|csv|pydantic)\b)`).MatchString(src) {
			skipped++
			continue
		}
		total++
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			if msg := runCase(name, src); msg != "" {
				mu.Lock()
				fails = append(fails, outcome{name, msg})
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	sort.Slice(fails, func(i, j int) bool { return fails[i].name < fails[j].name })
	if os.Getenv("GPY_CORPUS_V") != "" {
		for _, f := range fails {
			fmt.Printf("%-48s %.170s\n", f.name, strings.ReplaceAll(f.msg, "\n", " | "))
		}
	}
	t.Logf("%d of %d in-scope files pass (%d files out of scope)", total-len(fails), total, skipped)
}

func runCase(name, src string) string {
	want := ""
	if i := strings.Index(src, "TRACEBACK:\n"); i >= 0 {
		tb := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(src[i:]), "\"'"))
		lines := strings.Split(tb, "\n")
		want = lines[len(lines)-1]
	} else if m := regexp.MustCompile(`(?m)^# Raise=(.*)$`).FindStringSubmatch(src); m != nil {
		want = m[1]
	}
	p, err := gpy.Compile(name, src, gpy.CompileOptions{})
	if err == nil {
		_, err = p.Run(context.Background(), gpy.RunOptions{Limits: gpy.Limits{ExecTime: 20e9, Steps: 2e9, Memory: 1 << 30, Depth: 1000}})
	}
	var ie *gpy.InternalError
	if errors.As(err, &ie) {
		return fmt.Sprintf("INTERNAL %v %s", ie.Panic, stackLine(ie.Stack))
	}
	if want == "" {
		if err != nil {
			line := ""
			var se *gpy.ScriptError
			if errors.As(err, &se) && len(se.Traceback) > 0 {
				line = fmt.Sprintf("line %d: ", se.Traceback[0].Line)
				ls := strings.Split(src, "\n")
				if n := se.Traceback[0].Line; n <= len(ls) {
					line += "`" + strings.TrimSpace(ls[n-1]) + "` "
				}
			}
			return line + err.Error()
		}
		return ""
	}
	if err == nil {
		return "no error, want " + want
	}
	got := err.Error()
	if i := strings.Index(got, "SyntaxError"); i >= 0 {
		got = got[i:]
	}
	if got != want && !strings.HasPrefix(want, strings.SplitN(got, ":", 2)[0]+"(") {
		return "error " + got + " WANT " + want
	}
	return ""
}

func stackLine(b []byte) string {
	n := 0
	for _, l := range strings.Split(string(b), "\n") {
		if strings.Contains(l, "internal/vm/") && strings.Contains(l, ".go:") {
			if n++; n == 2 {
				return strings.TrimSpace(l)
			}
		}
	}
	return ""
}
