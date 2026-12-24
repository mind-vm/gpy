package syntax

import (
	"fmt"
	"strconv"
	"strings"
)

// Walk calls f for every statement, including nested ones.
func Walk(b []Stmt, f func(Stmt)) {
	for _, s := range b {
		f(s)
		switch s := s.(type) {
		case *If:
			Walk(s.Body, f)
			Walk(s.Else, f)
		case *While:
			Walk(s.Body, f)
			Walk(s.Else, f)
		case *For:
			Walk(s.Body, f)
			Walk(s.Else, f)
		case *Try:
			Walk(s.Body, f)
			for _, h := range s.Handlers {
				Walk(h.Body, f)
			}
			Walk(s.Else, f)
			Walk(s.Finally, f)
		case *With:
			Walk(s.Body, f)
		case *FunctionDef:
			Walk(s.Body, f)
		case *ClassDef:
			Walk(s.Body, f)
		case *Match:
			for _, c := range s.Cases {
				Walk(c.Body, f)
			}
		}
	}
}

// Imports lists the absolute names of all modules a file may import.
func Imports(m *Module, name string, pkg bool) []string {
	var out []string
	Walk(m.Body, func(s Stmt) {
		switch s := s.(type) {
		case *Import:
			for _, n := range s.Names {
				out = append(out, n.Name)
			}
		case *ImportFrom:
			mod := s.Module
			if s.Level > 0 {
				parts := strings.Split(name, ".")
				drop := s.Level
				if pkg {
					drop--
				}
				if drop > len(parts) {
					return
				}
				parts = parts[:len(parts)-drop]
				if mod != "" {
					parts = append(parts, mod)
				}
				mod = strings.Join(parts, ".")
			}
			if mod == "" {
				return
			}
			out = append(out, mod)
			for _, n := range s.Names {
				if n.Name != "*" {
					out = append(out, mod+"."+n.Name) // may be a submodule
				}
			}
		}
	})
	return out
}

// Format renders simple expressions such as type annotations.
func Format(x Expr) string {
	list := func(xs []Expr) string {
		s := make([]string, len(xs))
		for i, e := range xs {
			s[i] = Format(e)
		}
		return strings.Join(s, ", ")
	}
	switch x := x.(type) {
	case *Name:
		return x.ID
	case *Const:
		switch v := x.Val.(type) {
		case nil:
			return "None"
		case bool:
			if v {
				return "True"
			}
			return "False"
		case string:
			return strconv.Quote(v)
		case Ellipsis:
			return "..."
		default:
			return fmt.Sprint(v)
		}
	case *Attribute:
		return Format(x.X) + "." + x.Name
	case *Subscript:
		return Format(x.X) + "[" + Format(x.Idx) + "]"
	case *Tuple:
		return list(x.Elts)
	case *List:
		return "[" + list(x.Elts) + "]"
	case *BinOp:
		return Format(x.L) + " " + x.Op.String() + " " + Format(x.R)
	}
	return "..."
}
