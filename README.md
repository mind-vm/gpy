# gpy

Ein Python-Interpreter in reinem Go. Er führt Skripte von KI-Agenten in einer Sandbox aus, als Bibliothek in einer Go-Anwendung oder auf der Kommandozeile.

- **Kein Zugriff nach außen:** keine Dateien, kein Netzwerk, keine Umgebungsvariablen. Skripte erreichen nur die Funktionen, die die Anwendung bereitstellt.
- **Limits pro Lauf:** Speicher, Schritte, Rechenzeit, Gesamtzeit, Rekursion, Ausgabe und Host-Aufrufe
- **Prüfung vor dem Start:** Lint und Typen
- **Ein Binary:** ausführen, prüfen, kompilieren und testen

> **Status: früher Stand.** Die Läufe sind im Prozess der Anwendung isoliert. Das getrennte Worker-Modell aus dem [Fachkonzept](docs/fachkonzept.md) fehlt noch. Ein unentdeckter Fehler im Interpreter kann deshalb die ganze Anwendung beenden. Für fremden Code mehrerer Mandanten ist gpy noch nicht freigegeben.

## Kommandozeile

```bash
go install github.com/mind-vm/gpy/cmd/gpy@latest

gpy run script.py --input name=Anna --max-memory 64MB --stats
gpy check script.py            # auch --json und --strict
gpy build script.py            # erzeugt script.gpyc mit allen lokalen Modulen
gpy test ./tests               # führt test_*-Funktionen aus, jede in eigener Sandbox
```

Exit-Codes: 0 in Ordnung, 1 Skriptfehler, 2 Prüf- oder Syntaxfehler, 3 Limit erreicht.

## In einer Go-Anwendung

```go
host := gpy.NewHost()
host.Func("def list_tasks(done: bool | None = None) -> list[dict]", app.ListTasks)
host.Func("def create_task(title: str) -> int", app.CreateTask)

if findings := gpy.Check("script.py", src, gpy.CheckOptions{Host: host}); len(findings) > 0 {
    // an den Agenten zurückgeben
}

prog, err := gpy.Compile("script.py", src, gpy.CompileOptions{Host: host})
res, err := prog.Run(ctx, gpy.RunOptions{
    Host:   host,
    Inputs: map[string]any{"project": 42},
    Limits: gpy.Limits{Memory: 32 << 20, ExecTime: time.Second},
})
// res.Value, res.Output, res.HostCalls, res.Usage
```

- `app.ListTasks` ist eine normale Go-Funktion, zum Beispiel `func(ctx context.Context, done *bool) ([]Task, error)`. Structs werden über ihre `json`-Namen zu Dicts.
- Den Mandanten legt die Anwendung in den `context`. Er darf nie aus einem Argument des Skripts kommen.
- Ein `Program` ist unveränderlich und darf gleichzeitig in vielen Goroutinen laufen. Jeder Lauf bekommt eine neue Sandbox.
- `res` ist auch bei Fehlern gefüllt. So ist sichtbar, welche Host-Funktionen schon gelaufen sind.
- Fehlertexte von Host-Funktionen sieht das Skript. Sie dürfen keine internen Details enthalten.
- `.gpyc`-Dateien nur laden, wenn sie selbst erzeugt wurden. Die Prüfsumme schützt nicht vor Manipulation.

## Sprachumfang

Unterstützt werden Funktionen, Closures, Klassen mit Mehrfachvererbung, Generatoren, Comprehensions, `match`, `with`, Dekoratoren, f-Strings und lokale Module. Eigene Klassen können von `dict`, `list`, `str`, `int` und anderen eingebauten Typen erben. `typing.Protocol` und die Protokolle über Methoden wie `__iter__` oder `__len__` funktionieren wie in CPython.

Module: `abc`, `base64`, `bisect`, `collections`, `copy`, `dataclasses`, `datetime`, `enum`, `functools`, `hashlib`, `heapq`, `html`, `itertools`, `json`, `math`, `operator`, `random`, `re`, `statistics`, `string`, `sys` (Auszug), `textwrap`, `time`, `types`, `typing`, `zoneinfo`

**Bewusst nicht enthalten:** `async`/`await`, Dateien, `eval`/`exec`, Threads, PyPI-Pakete

**Wichtige Abweichungen von CPython**

- Es fehlen `decimal`, `fractions`, `uuid`, `csv`, komplexe Zahlen, `bytearray`, Metaklassen und reguläre Ausdrücke auf Bytes.
- `random` liefert bei gleichem Startwert andere Zahlen als CPython.
- Mengen behalten die Reihenfolge des Einfügens.
- Ganzzahlen sind auf rund eine Million Bit begrenzt.
- `x ** y` mit Kommazahlen kann in der letzten Stelle abweichen.
- Annotationen einer Klasse stehen zur Laufzeit nur als Text bereit.
- `time.sleep` wartet nur, wenn die Anwendung es erlaubt.
- Die Zeitzone der Sandbox ist UTC.

## Entwicklung

```bash
go test ./...
go test -race .
go test -fuzz FuzzRun -fuzztime 1m .

# Vergleich mit der Testsammlung von Monty (MIT-Lizenz, nicht im Repo)
git clone --depth 1 https://github.com/pydantic/monty /tmp/monty
GPY_CORPUS=/tmp/monty/crates/monty/test_cases go test -run Corpus -v .
```

| Paket | Aufgabe |
|---|---|
| `gpy` | öffentliche API |
| `cmd/gpy` | Kommandozeile |
| `internal/syntax` | Lexer, Parser, AST |
| `internal/compile` | Scope-Analyse, Compiler, Bytecode, `.gpyc` |
| `internal/vm` | VM, Limits, Speicher-Tracer, eingebaute Typen und Module |
| `internal/check` | Lint und Typprüfung |
