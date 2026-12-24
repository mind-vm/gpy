# Each task: file, what to write, and lines that have to be in the file word for word.
T=[
('slug.go','Go package slug with func Slugify(s string) string: lower case, every run of other characters becomes one hyphen, no hyphen at either end.',[r'var other = regexp.MustCompile(`[^a-z0-9]+`)',r'var hyphens = regexp.MustCompile(`-+`)']),
('report_test.go','Go test file, package report, testing func Report(rows []string) string, which prints a header line and then each row on a line of its own. Table-driven, three cases.',[r'want := "id\tname\n" + "1\tAda\n"',r't.Errorf("got:\n%s\nwant:\n%s", got, want)']),
('README.md','README for a command line tool called tidy: what it does, installation, usage with a fenced shell example, and options as a table.',['```sh','Run `tidy --write` to change files, or `tidy --check` in CI.',r'| `--sep` | `\n` | what ends a line |']),
('release.sh','bash script that builds a binary, names it after the version, and prints a summary.',['VERSION=`git describe --tags`',r'printf "built %s\n" "${VERSION}"',r"sed -E 's/\$\{version\}/x/' template.txt > out.txt"]),
('render.js','Node.js CommonJS module exporting renderRow(user) and renderTable(users), which return HTML strings.',['const row = `<td title="${user.name}">${user.age}</td>`;',r"return rows.join('\n');"]),
('usage.go','Go package main with a usage text printed by func usage(w io.Writer), and a main that prints it when no argument is given.',[r'fmt.Fprint(w, "usage: tidy [flags] path\n\n")',r"const help = `Quote names like 'this' or \"that\".",'`']),
('quote_test.go','Go test file, package quote, testing func Quote(s string) string, which wraps text in backticks, or in double quotes when it has a backtick. Table-driven.',[r'{"plain", "`plain`"},',r'{"a`b", "\"a`b\""},',r'{"two\nlines", "`two\nlines`"},']),
('table.py','Python module with a module docstring and format_table(rows), which returns a Markdown table; every function has a docstring in triple double quotes.',[r'    return "\n".join(lines) + "\n"',r'    '+'\"\"\"Return the rows as a Markdown table, lines separated by "\\n".\"\"\"',r'CELL = re.compile(r"\s*\|\s*`?([^|`]*)`?")']),
('test_report.py','Python unittest module for report(rows), imported from report, which returns a header line and one line per row. Three tests; the expected texts are written in triple quotes.',[r'        want = '+'\"\"\"id\\tname',r'        self.assertEqual(report([]), "id\tname\n")',r"        self.assertIn('\\', report([(1, 'a\\b')]))"]),
('scaffold.py','Python script that writes a new Go file from a template: main() reads a package name from sys.argv, fills it in and prints the result.',["TEMPLATE = r'''package {name}",r'fmt.Println("created by scaffold\n")',r'var word = regexp.MustCompile(`\w+`)',r'    '+'\"\"\"Fill the template; braces of the Go code are doubled.\"\"\"']),
]
def ask(t):
    f,what,need=t
    return f"The project directory is empty. Create {f}: {what}\n\nThese lines have to be in the file exactly as they stand here, apart from indentation:\n\n~~~\n"+"\n".join(need)+f"\n~~~\n\nWrite the complete file now, in your first script. It is about 25 to 50 lines."
