package workflow

import (
	"strings"

	"github.com/mind-vm/gpy/internal/syntax"
	"github.com/mind-vm/thinking-core/workflow/mutant"
)

// Mutants implements engine.Language: the same mistakes as for JavaScript, a
// condition turned round, a limit off by one, an approval that is always given
// and an effect that is left out.
func (p *Python) Mutants(code string, effects []string) []mutant.Mutant {
	m, ends, err := syntax.ParseEnds(fileName, code)
	if err != nil {
		return nil // the check has refused it
	}
	isEffect := map[string]bool{}
	for _, e := range effects {
		isEffect[e] = true
	}
	funcs := p.functions(m, assigned(m))
	lines := []int{0} // where each line starts
	for i := range code {
		if code[i] == '\n' {
			lines = append(lines, i+1)
		}
	}
	offset := func(p syntax.Pos) int { return lines[p.Line-1] + int(p.Col) - 1 }
	var edits []mutant.Edit
	branch := map[*syntax.Call]bool{} // must stay a call, see branches
	// A constant, or the call that gives it.
	instead := func(c *syntax.Call, constant, call string) string {
		if branch[c] {
			return call
		}
		return constant
	}
	visit := func(x syntax.Expr) bool {
		switch x := x.(type) {
		case *syntax.Lambda:
			if c, ok := x.Body.(*syntax.Call); ok {
				branch[c] = true
			}
		case *syntax.Call:
			name := source(x.Fn)
			start, end := offset(first(x.Fn)), offset(ends.Expr[x])
			switch {
			case name == "when":
				label, cond := constText(arg(x, 0, "")), arg(x, 1, "condition")
				at, ok := ends.Arg[cond]
				if !ok {
					break
				}
				from, to := offset(at[0]), offset(at[1])
				edits = append(edits, mutant.Negate(label, from, to, "not ("+code[from:to]+")"))
				syntax.WalkExpr(cond, func(x syntax.Expr) bool {
					if c, ok := x.(*syntax.Compare); ok {
						for i, o := range c.Ops {
							if e, ok := mutant.Shift(label, o.String(), offset(ends.Op[c][i])); ok {
								edits = append(edits, e)
							}
						}
					}
					return true
				})
			case name == "approve":
				edits = append(edits, mutant.Approve(constText(arg(x, 0, "")), start, end, instead(x, "True", "bool(1)")))
			case name == "review":
				role, at := constText(arg(x, 0, "")), ends.Arg[arg(x, 1, "data")]
				data := "(" + code[offset(at[0]):offset(at[1])] + ")"
				edits = append(edits, mutant.Approve(role, start, end, `{"approved": True, "data": `+data+`, "edited": [], "expired": False, "withdrawn": False, "reason": ""}`))
				if opens(arg(x, 2, "edit")) {
					// Going on with the own draft loses the correction, and nothing fails.
					edits = append(edits, mutant.Unedit(role, start, end, "{**"+code[start:end]+`, "data": `+data+`, "edited": []}`))
				}
			case isEffect[funcs[name]]:
				edits = append(edits, mutant.Drop(funcs[name], start, end, instead(x, "None", "dict().get(0)")))
			}
		}
		return true
	}
	syntax.Walk(m.Body, func(s syntax.Stmt) {
		for _, x := range syntax.StmtExprs(s) {
			syntax.WalkExpr(x, visit)
		}
	})
	return mutant.Apply(code, edits)
}

// opens tells whether a review lets a person change something.
func opens(edit syntax.Expr) bool {
	if l, ok := edit.(*syntax.List); ok {
		return len(l.Elts) > 0
	}
	k, isConst := edit.(*syntax.Const)
	return edit != nil && !(isConst && k.Val == nil)
}

// first is where an expression that is called begins: a method has the
// position of its own name.
func first(x syntax.Expr) syntax.Pos {
	for {
		a, ok := x.(*syntax.Attribute)
		if !ok {
			return x.Position()
		}
		x = a.X
	}
}

// signature is the Python signature of a function of the host.
func (p *Python) signature(name string) (sig, doc string, ok bool) {
	for _, f := range p.cfg.Funcs {
		if f.Name == name {
			return strings.TrimSuffix(strings.TrimSpace(f.Signature), ":"), f.Doc, true
		}
	}
	return "", "", false
}
