package thinkingcore_test

import (
	"strings"
	"testing"

	"github.com/mind-vm/gpy/adapters/thinkingcore"
)

func TestExtractScript(t *testing.T) {
	const f = "```"
	readme := "write('README.md', r\"\"\"# Title\n\nRun `make` or ${x}:\n\n" + f + "\nmake \\n\n" + f + "\n\n" + f + "python\nprint(1)\n" + f + "\n\"\"\")\nprint('done')"
	for name, c := range map[string]struct{ reply, want string }{
		"plain":          {"Text\n" + f + "python\nx = 1\n" + f + "\nmore\n" + f + "\ny\n" + f, "x = 1"},
		"markdown":       {"I write it.\n\n" + f + "python\n" + readme + "\n" + f + "\nDone.", readme},
		"longer fence":   {"````py\nx = '''\n" + f + "\n'''\n````", "x = '''\n" + f + "\n'''"},
		"windows":        {f + "python\r\nx = 1\r\n" + f, "x = 1"},
		"unclosed":       {f + "python\nx = 1", "x = 1"},
		"syntax error":   {f + "python\nx = (\n" + f + "\nand " + f, "x = ("},
		"other language": {f + "js\nlet x\n" + f + "\n" + f + "python\nx = 2\n" + f, "x = 2"},
	} {
		if got, ok := thinkingcore.ExtractScript(c.reply); !ok || got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
	if s, ok := thinkingcore.ExtractScript("just text " + f + "\nx\n" + f); ok {
		t.Errorf("found %q", s)
	}
	if _, ok := thinkingcore.ExtractScript(f + "python\n'''" + strings.Repeat("\n"+f, 100000)); !ok {
		t.Error("many fences")
	}
}
