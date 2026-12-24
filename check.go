package gpy

import (
	"errors"
	"io/fs"
	"strings"

	"github.com/mind-vm/gpy/internal/check"
	"github.com/mind-vm/gpy/internal/compile"
	"github.com/mind-vm/gpy/internal/syntax"
	"github.com/mind-vm/gpy/internal/vm"
)

// Diagnostic is one finding of Check. Error marks problems that would most
// likely make the script fail; the others are warnings.
type Diagnostic = check.Diagnostic

// CheckOptions configure Check.
type CheckOptions struct {
	Modules fs.FS    // local modules, as in CompileOptions
	Host    *Host    // host functions the script may use
	Inputs  []string // names of the inputs
	Vars    []byte   // variables of an earlier script, as in RunOptions
}

// Check looks for errors without running the script: syntax errors, unknown
// names and modules, wrong arguments and types, and common mistakes. Code
// without annotations is checked as far as types can be inferred.
func Check(name, src string, opt CheckOptions) []Diagnostic {
	m, err := syntax.Parse(name, src)
	if err == nil {
		_, err = compile.Compile(m, "__main__", false, true)
	}
	if err != nil {
		var se *syntax.Error
		if errors.As(err, &se) {
			return []Diagnostic{{File: name, Line: int(se.Pos.Line), Col: int(max(se.Pos.Col, 1)), Code: "syntax", Error: true, Message: se.Msg}}
		}
		return []Diagnostic{{File: name, Line: 1, Col: 1, Code: "syntax", Error: true, Message: err.Error()}}
	}
	env := check.Env{Names: opt.Inputs, Local: localNames(opt.Modules)}
	if names, lost, err := vm.VarNames(opt.Vars); err == nil {
		env.Names, env.Lost = append(names, env.Names...), lost
	}
	if opt.Host != nil {
		env.Funcs = map[string]*syntax.FunctionDef{}
		for n, f := range opt.Host.funcs {
			env.Funcs[n] = f.def
		}
		env.Modules = map[string]map[string]*syntax.FunctionDef{}
		for m, fs := range opt.Host.modules {
			env.Modules[m] = map[string]*syntax.FunctionDef{}
			for n, f := range fs {
				env.Modules[m][n] = f.def
			}
		}
	}
	return check.Check(m, env)
}

// localNames returns a function listing the names bound by a local module.
// "*" stands for names that cannot be determined.
func localNames(fsys fs.FS) func(string) []string {
	cache := map[string][]string{}
	return func(mod string) []string {
		if fsys == nil {
			return nil
		}
		if n, ok := cache[mod]; ok {
			return n
		}
		base := strings.ReplaceAll(mod, ".", "/")
		src, err := fs.ReadFile(fsys, base+".py")
		if err != nil {
			src, err = fs.ReadFile(fsys, base+"/__init__.py")
		}
		if err != nil {
			if st, e := fs.Stat(fsys, base); e == nil && st.IsDir() {
				cache[mod] = []string{"*"}
			} else {
				cache[mod] = nil
			}
			return cache[mod]
		}
		names := []string{"*"}
		if m, err := syntax.Parse(base+".py", string(src)); err == nil {
			names = check.Names(m)
		}
		cache[mod] = names
		return names
	}
}
