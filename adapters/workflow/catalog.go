package workflow

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	engine "github.com/mind-vm/thinking-core/workflow"
)

//go:embed guide.txt
var guide string

// Catalog implements engine.Language: what the assistant reads before it
// writes a workflow in Python.
func (p *Python) Catalog(c engine.Catalog) string {
	var b strings.Builder
	b.WriteString(guide)
	b.WriteString("\n# ---- Agents: list the names you call in the draft's agents ----\n")
	if len(c.Agents) == 0 {
		b.WriteString("# (none yet)\n")
	}
	for _, a := range c.Agents {
		fmt.Fprintf(&b, "# agent(%s, input) -> %s", pyText(a.Name), schemaType(a.Schema))
		if d, _, _ := strings.Cut(strings.TrimSpace(a.Description), "\n"); d != "" {
			if r := []rune(d); len(r) > 200 {
				d = string(r[:200]) + "…"
			}
			b.WriteString("  # " + d)
		}
		b.WriteString("\n")
	}
	b.WriteString("\n# ---- Functions of the application: list the pack in the draft's packs ----\n# They are built in: do not import them, unless it says so. Call them in workflow() or in helper functions.\n")
	if len(c.Packs)+len(c.Effects) == 0 {
		b.WriteString("# (none)\n")
	}
	missing := func(name string) { fmt.Fprintf(&b, "# %s cannot be used from Python\n", name) }
	for _, k := range c.Packs {
		for _, f := range k.Funcs {
			name, class, _ := strings.Cut(f, ": ")
			if !p.declare(&b, name, fmt.Sprintf("pack %q, %s", k.Name, class)) {
				missing(name)
			}
		}
	}
	for _, e := range c.Effects {
		note := fmt.Sprintf("pack %q, %s; it is carried out after this step, and the script gets only a receipt", e.Name, e.Class)
		if e.Class == "irreversible" {
			note += ". List it in allow_irreversible too, or the engine asks a person before each call, even after approve() or review()"
		}
		if !p.declare(&b, e.Name, note) {
			missing(e.Name)
		}
	}
	b.WriteString("\n# ---- Roles approve() may name ----\n# ")
	if len(c.Roles) > 0 {
		b.WriteString(strings.Join(c.Roles, ", "))
	} else {
		b.WriteString("none are configured yet; name the role the criteria call for")
	}
	return b.String()
}

func (p *Python) declare(b *strings.Builder, name, note string) bool {
	sig, doc, ok := p.signature(name)
	if !ok {
		return false
	}
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		module := strings.ReplaceAll(name[:i], ".", "_")
		fmt.Fprintf(b, "# import %s, then call %s.%s\n", module, module, name[i+1:])
	}
	if m := defName.FindStringSubmatch(sig); m != nil && m[1] != name {
		note += fmt.Sprintf(". Only the script says %s: in packs, scenarios and the interface its name is %q", m[1], name)
	}
	fmt.Fprintf(b, "%s: ...\n    # %s\n", sig, note)
	if doc != "" {
		b.WriteString("    # " + strings.ReplaceAll(strings.TrimSpace(doc), "\n", "\n    # ") + "\n")
	}
	return true
}

// schemaType is the output schema of an agent as Python would write the value.
// An agent without one answers in text.
func schemaType(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return "str"
	}
	var n map[string]any
	if json.Unmarshal(raw, &n) != nil {
		return "object"
	}
	return nodeType(n)
}

func nodeType(n map[string]any) string {
	if enum, ok := n["enum"].([]any); ok && len(enum) > 0 {
		var s []string
		for _, v := range enum {
			switch v := v.(type) {
			case string:
				s = append(s, pyText(v))
			case nil:
				s = append(s, "None")
			case bool:
				s = append(s, map[bool]string{true: "True", false: "False"}[v])
			default:
				s = append(s, fmt.Sprint(v))
			}
		}
		return strings.Join(s, " | ")
	}
	switch n["type"] {
	case "string":
		return "str"
	case "integer":
		return "int"
	case "number":
		return "float"
	case "boolean":
		return "bool"
	case "null":
		return "None"
	case "array":
		if it, ok := n["items"].(map[string]any); ok {
			return "list[" + nodeType(it) + "]"
		}
		return "list"
	case "object":
		props, _ := n["properties"].(map[string]any)
		if len(props) == 0 {
			return "dict"
		}
		required, _ := n["required"].([]any)
		var s []string
		for k, v := range props {
			sub, _ := v.(map[string]any)
			t := pyText(k) + ": " + nodeType(sub)
			if !slices.Contains(required, any(k)) {
				t += " (may be missing)"
			}
			s = append(s, t)
		}
		sort.Strings(s)
		return "{" + strings.Join(s, ", ") + "}"
	}
	return "object"
}

func pyText(s string) string { // JSON texts are Python texts
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if e.Encode(s) != nil {
		return `""`
	}
	return strings.TrimSpace(b.String())
}
