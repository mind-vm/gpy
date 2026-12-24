# name, file, instruction, original text, lines to have word for word afterwards, original lines that may go
B='`'
T=[
('regexp','slug.go','Underscores must be kept. Replace the two regular expressions by the two lines below and drop nothing else.',r'''package slug

import (
	"regexp"
	"strings"
)

var other = regexp.MustCompile(`[^a-z0-9]+`)
var hyphens = regexp.MustCompile(`-+`)

// Slugify turns a title into a URL slug.
func Slugify(s string) string {
	s = strings.ToLower(s)
	s = other.ReplaceAllString(s, "-")
	s = hyphens.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}
''',[r'var other = regexp.MustCompile(`[^a-z0-9_]+`)',r'var hyphens = regexp.MustCompile(`-{2,}`)'],['var other','var hyphens']),
('add cases','quote_test.go','Add the three cases below after the first one.',r'''package quote

import "testing"

func TestQuote(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"plain", "`plain`"},
	} {
		if got := Quote(tc.in); got != tc.want {
			t.Errorf("Quote(%q) = %q, want %q\n", tc.in, got, tc.want)
		}
	}
}
''',[r'{"a`b", "\"a`b\""},',r'{"two\nlines", "`two\nlines`"},',r'{"", "``"},'],[]),
('readme','README.md','Replace the usage section\'s text and shell block by the lines below, and keep the rest.',r'''# tidy

Tidies files.

## Usage

Run tidy with a path.

```sh
tidy .
```

## Options

| Option | Default |
|---|---|
| `--sep` | `\n` |
''',['Run `tidy --write` to change files, or `tidy --check` in CI:','```sh',r"tidy --check . | grep -v '\.git/'",'```'],['Run tidy with a path.','tidy .']),
('shell','release.sh','Take the version from git and print the summary as below.',r'''#!/usr/bin/env bash
set -euo pipefail

VERSION=dev
OUT="dist/tidy-${VERSION}"

mkdir -p dist
go build -ldflags "-X main.version=${VERSION}" -o "$OUT" .
echo built
''',['VERSION=`git describe --tags --always`',r'printf "built %s\n\tsize %s\n" "$OUT" "$(du -h "$OUT" | cut -f1)"'],['VERSION=dev','echo built']),
('js','render.js','Escape the name, with the helper below, and set the title.',r'''const row = (user) => `<td>${user.name}</td><td>${user.age}</td>`;

function renderTable(users) {
  const rows = users.map(row);
  return `<table>\n${rows.join('\n')}\n</table>`;
}

module.exports = { row, renderTable };
''',[r"const esc = (s) => String(s).replace(/[&<>\"'`]/g, (c) => `&#${c.charCodeAt(0)};`);",'const row = (user) => `<td title="${esc(user.name)}">${esc(user.name)}</td><td>${user.age}</td>`;'],['const row = ']),
('python','parse.py','Entries may hold spaces around the backticks now. Change the expression and the output as below.',r'''import re
import sys

ENTRY = re.compile(r"^(\w+)=`([^`]*)`$", re.M)


def parse(text):
    """Return the entries, one per line; "\\n" inside an entry stays."""
    return [f"{k}: {v}" for k, v in ENTRY.findall(text)]


def main():
    entries = parse(sys.stdin.read())
    sys.stdout.write("\n".join(entries))


if __name__ == "__main__":
    main()
''',[r'ENTRY = re.compile(r"^(\w+)\s*=\s*`([^`]*)`\s*$", re.M)',r'sys.stdout.write("\n".join(entries) + "\n")'],['ENTRY =','sys.stdout.write']),
('usage','usage.go','Add the two options below to the help text, under the first one, and end the usage line as below.',r'''package main

import (
	"fmt"
	"io"
)

const help = `Options:
  --write   change files
`

func usage(w io.Writer) {
	fmt.Fprint(w, "usage: tidy path\n")
	fmt.Fprint(w, help)
}
''',[r'''--sep     what ends a line, "\n" by default''',"--quote   ' or \"",r'fmt.Fprint(w, "usage: tidy [options] path\n\n")'],['fmt.Fprint(w, "usage']),
('new test','report_test.go','Add a test for an empty report at the end of the file, func TestReportEmpty, with the lines below in it.',r'''package report

import "testing"

func TestReport(t *testing.T) {
	got := Report([]string{"1\tAda"})
	want := "id\tname\n" + "1\tAda\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
''',[r'if got := Report(nil); got != "id\tname\n" {',r't.Errorf("an empty report has to keep its header:\n%q", got)'],[]),
('docstring','table.py','Give the function the docstring below, and end the text with a line break as in the last line below.',r'''import re


def format_table(rows):
    "Return a table."
    lines = ["| " + " | ".join(r) + " |" for r in rows]
    return "\n".join(lines)
''',['    '+'\"\"\"Return the rows as a Markdown table.',r'    Lines are separated by "\n", cells with a "|" are escaped as "\\|".','    '+'\"\"\"',r'    return "\n".join(lines) + "\n"'],['"Return a table."','return "\\n".join']),
('expected text','test_report.py','Add the test below at the end of the class.',r'''import unittest

from report import report


class ReportTest(unittest.TestCase):
    def test_empty(self):
        self.assertEqual(report([]), "id\tname\n")
''',['    def test_rows(self):','        want = '+'\"\"\"id\\tname','1\\tAda \\\\ Bob','\"\"\"',r'        self.assertEqual(report([(1, "Ada \\ Bob")]), want)'],[]),
]
def messages(t):
    n,f,what,old,need,_=t
    return [{'role':'user','content':f"In {f}: {what}\n\nThese lines have to be in the file afterwards exactly as they stand here, apart from indentation:\n\n~~~\n"+"\n".join(need)+"\n~~~\n\nMake the change in your next script after reading the file. There is nothing to run or test here."},
     {'role':'assistant','content':'','tool_calls':[{'id':'c1','type':'function','function':{'name':'javascript','arguments':'{"code":"note(\\"I read the file first, then I make the change.\\");\\nlog(readFile(\\"'+f+'\\"));"}'}}]},
     {'role':'tool','tool_call_id':'c1','content':old.rstrip('\n')}]
