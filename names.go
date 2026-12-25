package gpy

import (
	"sort"
	"strings"

	"github.com/mind-vm/gpy/internal/compile"
	"github.com/mind-vm/gpy/internal/syntax"
	"github.com/mind-vm/gpy/internal/vm"
)

// ScriptNames describes how a script depends on others, see Names.
type ScriptNames struct {
	// Sets are the global variables the script may set, with its functions,
	// classes and imports.
	Sets []string
	// Uses are the global names it uses but does not set. Builtins are left
	// out. Names used only in functions are included.
	Uses []string
	// Imports tells where the names in Sets come from that are imported at
	// the top level: "math" for a module, "math:sqrt" for a name in it.
	Imports map[string]string
	// Definitions is true if the script only imports modules and defines
	// functions and classes. Such a script can be put in front of others,
	// as functions are not kept in Result.Vars.
	Definitions bool
	// Line and Col are the start of the expression the script ends with, whose
	// value is Result.Value. They are 0 if it ends with another statement.
	// Lines and columns (in bytes) count from 1.
	Line, Col int
}

// Names finds the global names a script sets and uses, without running it.
// An application can tell from that which scripts depend on each other, for
// example the cells of a notebook. The error is a *SyntaxError.
func Names(name, src string) (ScriptNames, error) {
	m, err := syntax.Parse(name, src)
	if err != nil {
		return ScriptNames{}, err
	}
	sets, uses, err := compile.Names(m)
	if err != nil {
		return ScriptNames{}, err
	}
	out := ScriptNames{Definitions: definitions(m.Body)}
	if n := len(m.Body); n > 0 {
		if x, ok := m.Body[n-1].(*syntax.ExprStmt); ok {
			out.Line, out.Col = int(x.Pos.Line), int(x.Pos.Col)
		}
	}
	out.Imports = map[string]string{}
	for _, s := range m.Body {
		switch s := s.(type) {
		case *syntax.Import:
			for _, a := range s.Names {
				if a.As != "" {
					out.Imports[a.As] = a.Name
				} else {
					first, _, _ := strings.Cut(a.Name, ".")
					out.Imports[first] = first
				}
			}
		case *syntax.ImportFrom:
			for _, a := range s.Names {
				if a.Name == "*" {
					for _, n := range vm.ModuleNames(s.Module) {
						out.Imports[n] = s.Module + ":" + n
					}
				} else if a.As != "" {
					out.Imports[a.As] = s.Module + ":" + a.Name
				} else {
					out.Imports[a.Name] = s.Module + ":" + a.Name
				}
			}
		}
	}
	known := map[string]bool{"__name__": true, "__doc__": true, "__file__": true}
	for _, n := range vm.Builtins() {
		known[n] = true
	}
	for _, n := range sets {
		if mod, star := strings.CutPrefix(n, "*"); star {
			for _, n := range vm.ModuleNames(mod) {
				if !known[n] {
					out.Sets = append(out.Sets, n)
				}
				known[n] = true
			}
			continue
		}
		known[n] = true
		out.Sets = append(out.Sets, n)
	}
	sort.Strings(out.Sets)
	for _, n := range uses {
		if !known[n] {
			out.Uses = append(out.Uses, n)
		}
	}
	return out, nil
}

func definitions(body []syntax.Stmt) bool {
	found := false
	for i, s := range body {
		switch s := s.(type) {
		case *syntax.Import, *syntax.ImportFrom, *syntax.FunctionDef, *syntax.ClassDef, *syntax.TypeAlias:
			found = true
		case *syntax.ExprStmt:
			if c, ok := s.X.(*syntax.Const); !ok || i > 0 {
				return false
			} else if _, ok := c.Val.(string); !ok {
				return false
			}
		case *syntax.Pass:
		default:
			return false
		}
	}
	return found
}

// VarsPart selects variables from Result.Vars, see MergeVars.
type VarsPart struct {
	Vars  []byte
	Names []string // nil selects all
}

// MergeVars combines variables of several scripts for RunOptions.Vars. A name
// in a later part replaces the one before. Names that do not exist are
// ignored. The limits are those of a run. It reads the variables in the
// application, so give it a short ExecTime if scripts are not trusted.
func MergeVars(limits Limits, parts ...VarsPart) ([]byte, error) {
	l := limits.internal()
	in := make([]vm.VarsPart, len(parts))
	for i, p := range parts {
		in[i] = vm.VarsPart(p)
	}
	return vm.MergeVars(in, l)
}
