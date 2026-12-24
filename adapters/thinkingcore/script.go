package thinkingcore

import (
	"regexp"
	"strings"

	"github.com/mind-vm/gpy"
)

var fence = regexp.MustCompile("^\\s*(`{3,}|~{3,})\\s*(\\S*)")

// ExtractScript returns the first Python block of a model's reply.
//
// A script that writes Markdown contains fences of its own, so the first
// closing fence is often not the right one. A block therefore ends at the
// first fence at which it is complete Python: a text in triple quotes that is
// still open cannot be cut in two. If nothing is complete, the block up to the
// first fence is returned, so that the model gets its syntax error.
func ExtractScript(reply string) (src string, ok bool) {
	lines := strings.Split(strings.ReplaceAll(reply, "\r\n", "\n"), "\n")
	start, mark := -1, ""
	for i, l := range lines {
		m := fence.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		if lang := strings.ToLower(m[2]); lang == "python" || lang == "py" || lang == "python3" {
			start, mark = i+1, m[1]
			break
		}
	}
	if start < 0 {
		return "", false
	}
	first, tries := -1, 0
	for i := start; i < len(lines) && tries < 50; i++ {
		t := strings.TrimSpace(lines[i])
		if len(t) < len(mark) || strings.Trim(t, mark[:1]) != "" {
			continue
		}
		if first < 0 {
			first = i
		}
		tries++
		src := strings.Join(lines[start:i], "\n")
		if _, err := gpy.Compile("script.py", src, gpy.CompileOptions{}); err == nil {
			return src, true
		}
	}
	if first < 0 { // the closing fence is missing
		first = len(lines)
	}
	return strings.Join(lines[start:first], "\n"), true
}
