// Command gpy runs, checks, compiles and tests sandboxed Python scripts.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/mind-vm/gpy"
)

// version is that of the module, or "(devel)" without a tag.
var version = func() string {
	if b, ok := debug.ReadBuildInfo(); ok && b.Main.Version != "" {
		return strings.TrimPrefix(b.Main.Version, "v")
	}
	return "(devel)"
}()

// Exit codes let agents tell the kinds of failure apart.
const (
	exitOK     = 0
	exitScript = 1 // uncaught exception or failed test
	exitCheck  = 2 // syntax or check errors
	exitLimit  = 3 // a limit stopped the run
	exitUsage  = 64
	exitBug    = 70
)

const usage = `gpy runs Python scripts in a sandbox.

Usage:

	gpy run   [flags] file.py|file.gpyc   run a script
	gpy check [flags] file.py|dir ...     find errors without running
	gpy build [flags] file.py             compile to a .gpyc file
	gpy test  [flags] [file.py|dir ...]   run test_* functions
	gpy version

Use "gpy <command> -h" for the flags of a command.
A file name of "-" reads the script from standard input.

Exit codes: 0 ok, 1 script error, 2 check or syntax error, 3 limit exceeded.
`

func main() {
	gpy.WorkerMain() // allows pools to use this command as worker
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := command(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

type app struct {
	ctx      context.Context
	in       io.Reader
	out, err io.Writer
}

func command(ctx context.Context, args []string, in io.Reader, out, errw io.Writer) int {
	a := &app{ctx, in, out, errw}
	if len(args) == 0 {
		fmt.Fprint(errw, usage)
		return exitUsage
	}
	switch args[0] {
	case "run":
		return a.run(args[1:])
	case "check", "vet":
		return a.check(args[1:])
	case "build":
		return a.build(args[1:])
	case "test":
		return a.test(args[1:])
	case "version":
		fmt.Fprintln(out, "gpy", version)
		return exitOK
	case "help", "-h", "--help":
		fmt.Fprint(out, usage)
		return exitOK
	}
	if strings.HasSuffix(args[0], ".py") || strings.HasSuffix(args[0], ".gpyc") {
		return a.run(args)
	}
	fmt.Fprintf(errw, "gpy: unknown command %q\n\n%s", args[0], usage)
	return exitUsage
}

func (a *app) flags(name string) *flag.FlagSet {
	f := flag.NewFlagSet("gpy "+name, flag.ContinueOnError)
	f.SetOutput(a.err)
	return f
}

// parse accepts flags before and after the arguments.
func parse(f *flag.FlagSet, args []string) ([]string, int) {
	var rest []string
	for {
		if err := f.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, exitOK
			}
			return nil, exitUsage
		}
		if f.NArg() == 0 {
			return rest, -1
		}
		rest = append(rest, f.Arg(0))
		args = f.Args()[1:]
	}
}

type size int64

func (s *size) String() string { return strconv.FormatInt(int64(*s), 10) }
func (s *size) Set(v string) error {
	m := int64(1)
	u := strings.ToUpper(strings.TrimSuffix(strings.TrimSuffix(v, "B"), "b"))
	for suffix, f := range map[string]int64{"K": 1 << 10, "M": 1 << 20, "G": 1 << 30} {
		if t, ok := strings.CutSuffix(u, suffix); ok {
			u, m = t, f
		}
	}
	n, err := strconv.ParseInt(u, 10, 64)
	if err != nil || n <= 0 || n > (1<<62)/m {
		return errors.New("want a size such as 64MB")
	}
	*s = size(n * m)
	return nil
}

type inputs map[string]any

func (i inputs) String() string { return "" }
func (i inputs) Set(v string) error {
	k, val, ok := strings.Cut(v, "=")
	if !ok || k == "" {
		return errors.New("want name=value")
	}
	d := json.NewDecoder(strings.NewReader(val))
	d.UseNumber()
	var x any
	if err := d.Decode(&x); err != nil || d.More() {
		x = val // plain text
	}
	i[k] = x
	return nil
}

type limitFlags struct {
	memory, output size
	exec, timeout  time.Duration
	steps          int64
	depth          int
	modules        string
}

func (l *limitFlags) add(f *flag.FlagSet) {
	d := gpy.DefaultLimits
	l.memory, l.output = size(d.Memory), size(d.Output)
	f.Var(&l.memory, "max-memory", "memory the script may hold, e.g. 64MB")
	f.Var(&l.output, "max-output", "text the script may print")
	f.Int64Var(&l.steps, "max-steps", d.Steps, "execution steps, 0 for unlimited")
	f.DurationVar(&l.exec, "max-time", d.ExecTime, "execution time without host calls, 0 for unlimited")
	f.DurationVar(&l.timeout, "timeout", d.Timeout, "total run time, 0 for unlimited")
	f.IntVar(&l.depth, "max-depth", d.Depth, "nested calls")
	f.StringVar(&l.modules, "modules", "", "directory with local modules (default: directory of the script)")
}

func (l *limitFlags) limits() gpy.Limits {
	u := func(n int64) int64 {
		if n <= 0 {
			return gpy.Unlimited
		}
		return n
	}
	return gpy.Limits{Memory: int64(l.memory), Output: int(l.output), Steps: u(l.steps), ExecTime: time.Duration(u(int64(l.exec))),
		Timeout: time.Duration(u(int64(l.timeout))), Depth: l.depth}
}

func moduleFS(dir, script string) fs.FS {
	if dir == "" {
		if script == "-" {
			return nil
		}
		dir = filepath.Dir(script)
	}
	return os.DirFS(dir)
}

func (a *app) read(name string) (string, error) {
	if name == "-" {
		b, err := io.ReadAll(a.in)
		return string(b), err
	}
	b, err := os.ReadFile(name)
	return string(b), err
}

func (a *app) fail(err error) int {
	var (
		se *gpy.ScriptError
		le *gpy.LimitError
		sy *gpy.SyntaxError
		ie *gpy.InternalError
	)
	switch {
	case errors.As(err, &se):
		fmt.Fprintln(a.err, se.Format())
		return exitScript
	case errors.As(err, &le):
		fmt.Fprintln(a.err, "gpy:", le)
		for i := len(le.TB) - 1; i >= 0; i-- {
			fmt.Fprintf(a.err, "  File \"%s\", line %d, in %s\n", le.TB[i].File, le.TB[i].Line, le.TB[i].Func)
		}
		return exitLimit
	case errors.As(err, &sy):
		fmt.Fprintln(a.err, sy)
		return exitCheck
	case errors.As(err, &ie):
		fmt.Fprintf(a.err, "gpy: %v\n%s\n", ie, ie.Stack)
		return exitBug
	}
	fmt.Fprintln(a.err, "gpy:", err)
	return exitUsage
}

func (a *app) run(args []string) int {
	f := a.flags("run")
	var l limitFlags
	l.add(f)
	in := inputs{}
	f.Var(in, "input", "global variable `name=value`, value is JSON or text (repeatable)")
	stats := f.Bool("stats", false, "print resource usage to standard error")
	asJSON := f.Bool("json", false, "print the result, output and usage as JSON")
	noCheck := f.Bool("no-check", false, "run even if the check finds errors")
	sleep := f.Bool("sleep", false, "let time.sleep really wait")
	rest, code := parse(f, args)
	if code >= 0 {
		return code
	}
	if len(rest) != 1 {
		fmt.Fprintln(a.err, "gpy run: want exactly one script")
		return exitUsage
	}
	src, err := a.read(rest[0])
	if err != nil {
		return a.fail(err)
	}
	var p *gpy.Program
	if strings.HasSuffix(rest[0], ".gpyc") {
		p, err = gpy.Load([]byte(src))
	} else {
		mods := moduleFS(l.modules, rest[0])
		if !*noCheck {
			var names []string
			for n := range in {
				names = append(names, n)
			}
			bad := false
			for _, d := range gpy.Check(rest[0], src, gpy.CheckOptions{Modules: mods, Inputs: names}) {
				if d.Error {
					fmt.Fprintln(a.err, d)
					bad = true
				}
			}
			if bad {
				return exitCheck
			}
		}
		p, err = gpy.Compile(rest[0], src, gpy.CompileOptions{Modules: mods})
	}
	if err != nil {
		return a.fail(err)
	}
	opt := gpy.RunOptions{Limits: l.limits(), Inputs: in, Sleep: *sleep}
	if !*asJSON {
		opt.Stdout = func(s string) { io.WriteString(a.out, s) }
	}
	r, err := p.Run(a.ctx, opt)
	if *asJSON {
		type usage struct {
			Steps      int64   `json:"steps"`
			ExecMs     float64 `json:"exec_ms"`
			PeakMemory int64   `json:"peak_memory"`
			Allocated  int64   `json:"allocated"`
		}
		o := struct {
			Value     any    `json:"value"`
			Output    string `json:"output"`
			Truncated bool   `json:"truncated,omitempty"`
			Error     string `json:"error,omitempty"`
			Usage     usage  `json:"usage"`
		}{r.Value, r.Output, r.Truncated, "", usage{r.Usage.Steps, float64(r.Usage.ExecTime) / 1e6, r.Usage.PeakMemory, r.Usage.Allocated}}
		if err != nil {
			o.Error = err.Error()
		}
		e := json.NewEncoder(a.out)
		e.SetIndent("", "  ")
		if e.Encode(o) != nil { // e.g. NaN
			o.Value = fmt.Sprint(o.Value)
			e.Encode(o)
		}
	} else if err == nil && r.Value != nil {
		fmt.Fprintln(a.out, r.Value)
	}
	if r.Truncated && !*asJSON {
		fmt.Fprintln(a.err, "gpy: output truncated")
	}
	if *stats {
		u := r.Usage
		fmt.Fprintf(a.err, "steps %d, time %v, peak memory %.1f MB, allocated %.1f MB, traces %d\n", u.Steps, u.ExecTime.Round(time.Microsecond),
			float64(u.PeakMemory)/(1<<20), float64(u.Allocated)/(1<<20), u.Traces)
	}
	if err != nil {
		return a.fail(err)
	}
	return exitOK
}

func (a *app) check(args []string) int {
	f := a.flags("check")
	asJSON := f.Bool("json", false, "print findings as JSON")
	strict := f.Bool("strict", false, "fail on warnings, too")
	modules := f.String("modules", "", "directory with local modules (default: directory of the script)")
	names := f.String("inputs", "", "comma-separated names the application provides")
	rest, code := parse(f, args)
	if code >= 0 {
		return code
	}
	if len(rest) == 0 {
		rest = []string{"."}
	}
	files, err := expand(rest, func(n string) bool { return strings.HasSuffix(n, ".py") })
	if err != nil {
		return a.fail(err)
	}
	all := []gpy.Diagnostic{}
	for _, n := range files {
		src, err := a.read(n)
		if err != nil {
			return a.fail(err)
		}
		opt := gpy.CheckOptions{Modules: moduleFS(*modules, n)}
		if *names != "" {
			opt.Inputs = strings.Split(*names, ",")
		}
		all = append(all, gpy.Check(n, src, opt)...)
	}
	if *asJSON {
		e := json.NewEncoder(a.out)
		e.SetIndent("", "  ")
		e.Encode(all)
	}
	for _, d := range all {
		if !*asJSON {
			fmt.Fprintln(a.out, d)
		}
		if d.Error || *strict {
			code = exitCheck
		}
	}
	return max(code, exitOK)
}

// expand replaces directories by the matching files below them.
func expand(args []string, match func(string) bool) ([]string, error) {
	var out []string
	for _, p := range args {
		p = strings.TrimSuffix(p, "/...")
		st, err := os.Stat(p)
		if p == "-" || err == nil && !st.IsDir() {
			out = append(out, p)
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := filepath.WalkDir(p, func(f string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && f != p && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			if !d.IsDir() && match(d.Name()) {
				out = append(out, f)
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (a *app) build(args []string) int {
	f := a.flags("build")
	o := f.String("o", "", "output `file` (default: script with .gpyc)")
	modules := f.String("modules", "", "directory with local modules (default: directory of the script)")
	rest, code := parse(f, args)
	if code >= 0 {
		return code
	}
	if len(rest) != 1 {
		fmt.Fprintln(a.err, "gpy build: want exactly one script")
		return exitUsage
	}
	src, err := a.read(rest[0])
	if err != nil {
		return a.fail(err)
	}
	p, err := gpy.Compile(rest[0], src, gpy.CompileOptions{Modules: moduleFS(*modules, rest[0])})
	if err != nil {
		return a.fail(err)
	}
	if *o == "" {
		*o = strings.TrimSuffix(rest[0], ".py") + ".gpyc"
	}
	if err := os.WriteFile(*o, p.Marshal(), 0o644); err != nil {
		return a.fail(err)
	}
	return exitOK
}

func (a *app) test(args []string) int {
	f := a.flags("test")
	var l limitFlags
	l.add(f)
	verbose := f.Bool("v", false, "list passing tests and their output")
	pattern := f.String("run", "", "only run tests whose name contains this text")
	rest, code := parse(f, args)
	if code >= 0 {
		return code
	}
	if len(rest) == 0 {
		rest = []string{"."}
	}
	pass, failed := 0, 0
	for _, p := range rest {
		p = strings.TrimSuffix(p, "/...")
		dir, at := p, "."
		if st, err := os.Stat(p); err != nil {
			return a.fail(err)
		} else if !st.IsDir() {
			dir, at = filepath.Dir(p), filepath.Base(p)
		}
		opt := gpy.CompileOptions{}
		if l.modules != "" {
			opt.Modules = os.DirFS(l.modules)
		}
		err := gpy.Test(a.ctx, os.DirFS(dir), at, opt, gpy.RunOptions{Limits: l.limits()}, func(r gpy.TestResult) {
			if *pattern != "" && !strings.Contains(r.Name, *pattern) {
				return
			}
			name := filepath.Join(dir, r.File) + "::" + r.Name
			if r.Err == nil {
				pass++
				if *verbose {
					fmt.Fprintf(a.out, "ok    %s (%v)\n%s", name, r.Duration.Round(time.Microsecond), r.Output)
				}
				return
			}
			failed++
			fmt.Fprintf(a.out, "FAIL  %s\n%s", name, r.Output)
			var se *gpy.ScriptError
			if errors.As(r.Err, &se) {
				fmt.Fprintln(a.out, se.Format())
			} else {
				fmt.Fprintln(a.out, r.Err)
			}
		})
		if err != nil {
			return a.fail(err)
		}
	}
	fmt.Fprintf(a.out, "%d passed, %d failed\n", pass, failed)
	if failed > 0 {
		return exitScript
	}
	if pass == 0 {
		fmt.Fprintln(a.err, "gpy test: no tests found")
	}
	return exitOK
}
