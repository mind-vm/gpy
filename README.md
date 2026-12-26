# gpy

> **Archiviert am 26.12.2026.** Dieses Repository wird nicht weiterentwickelt. Die veröffentlichten Versionen bis v0.1.1 bleiben verfügbar.

*A sandboxed Python interpreter in pure Go for scripts written by AI agents: no cgo, no file or network access, limits per run. Early stage, not independently reviewed for security. The documentation is in German.*

Ein Python-Interpreter in reinem Go. Er führt Skripte von KI-Agenten in einer Sandbox aus, als Bibliothek in einer Go-Anwendung oder auf der Kommandozeile.

- **Kein Zugriff nach außen:** keine Dateien, kein Netzwerk, keine Umgebungsvariablen. Skripte erreichen nur die Funktionen, die die Anwendung bereitstellt.
- **Limits pro Lauf:** Speicher, Schritte, Rechenzeit, Gesamtzeit, Rekursion, Ausgabe und Host-Aufrufe
- **Prüfung vor dem Start:** Lint und Typen
- **Pool:** Worker-Prozesse, Grenzen pro Mandant, faire Warteschlange, Sitzungen
- **Ein Binary:** ausführen, prüfen, kompilieren und testen

> **Status: früher Stand.** Der Pool führt Skripte in getrennten Worker-Prozessen aus. Ein Absturz des Interpreters trifft dann nur den einen Lauf. `Program.Run` läuft dagegen im Prozess der Anwendung und ist nur für vertrauenswürdige Skripte gedacht. Unter Linux sperrt ein seccomp-Filter dem Worker Dateien, Netzwerk und neue Prozesse. Vor dem Einsatz mit fremdem Code mehrerer Mandanten fehlt noch eine unabhängige Sicherheitsprüfung. Details im [Fachkonzept](docs/fachkonzept.md).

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

## Pool für viele Mandanten

```go
func main() {
    gpy.WorkerMain() // muss der erste Aufruf in main sein

    pool, err := gpy.NewPool(gpy.PoolConfig{
        MaxConcurrent:    8,
        MemoryBudget:     512 << 20,     // Summe der Speicherlimits aller Läufe
        TenantConcurrent: 2,
        TenantSteps:      2_000_000_000, // pro Minute
    })
    // ...
    defer pool.Close(shutdownCtx)

    res, err := pool.Run(ctx, gpy.Job{
        Tenant: tenantID, Name: "script.py", Source: src, Check: true,
        RunOptions: gpy.RunOptions{Host: host},
    })
}
```

- Die Worker sind dasselbe Programm, das sich selbst noch einmal startet. `WorkerMain` erkennt das und kehrt im Worker nie zurück. Davor darf nichts anderes passieren.
- Host-Funktionen laufen weiterhin direkt in der Anwendung. Der Worker schickt nur Name und Argumente über eine Pipe.
- Der Pool startet, überwacht und ersetzt die Worker. Nach `Close` ist keiner mehr übrig. Stirbt die Anwendung ohne `Close`, beenden sich die Worker selbst.
- Fremde Skripte als `Source` mit `Check: true` übergeben, nicht als `Program`. Dann lesen und prüfen erst die Worker sie.
- Ohne Angabe bekommt ein Mandant höchstens die Hälfte der Plätze und des Speichers für Sitzungen. Negative Werte heben das auf. Für den leeren Namen gilt es nicht.
- `MaxRuns: 1` gibt jedem Lauf einen neuen Prozess. Das kostet rund 5 ms pro Lauf, ein wiederverwendeter Worker rund 0,03 ms (gemessen auf einem Mac).
- `pool.Session` öffnet eine Sitzung, deren Variablen zwischen Läufen erhalten bleiben. Jede Sitzung hat einen eigenen Prozess. Ein erreichtes Limit beendet sie.
- `Keep` und `Vars` geben Variablen von einem Skript an das nächste weiter, ohne einen Prozess zu belegen (siehe unten).
- Eigene Fehler: `ErrBusy`, `ErrClosed`, `ErrSessionLost`, `*QuotaError`, `*CheckError`, `*WorkerError`
- `pool.Stats()` und `PoolConfig.OnRun` liefern Messwerte für das Monitoring.
- In Tests gehört `gpy.WorkerMain()` in `TestMain`.

### Variablen zwischen Skripten erhalten

Modelle schreiben Skripte wie in einem Notebook und erwarten, dass Variablen aus dem vorigen Skript noch da sind:

```go
var vars []byte // je Agent, darf auch in einer Datenbank liegen
for _, src := range scripts {
    res, err := pool.Run(ctx, gpy.Job{Name: "script.py", Source: src, Check: true,
        RunOptions: gpy.RunOptions{Host: host, Keep: true, Vars: vars}})
    vars = res.Vars // immer übernehmen, auch bei Fehlern
}
```

- **Bleibt erhalten:** Zahlen, Texte, Listen, Tupel, Sets, Dicts, `Counter`, `defaultdict`, `deque`, Datumswerte, `Decimal` und Importe, jeweils mit genauem Typ. Zeigen zwei Namen auf dieselbe Liste, ist es danach auch noch dieselbe.
- **Geht verloren:** eigene Funktionen und Klassen, deren Objekte, Generatoren und Variablen über `Limits.Exchange` (8 MB). Benutzt ein späteres Skript so einen Namen, nennt die Prüfung den Grund.
- **Nach einem Fehler:** Eine Python-Ausnahme behält den Stand bis dahin. Nach einem Limit, Abbruch oder Prüffehler gilt der Stand vor dem Skript.
- **Speichern:** Nur eigene, unveränderte Daten laden. Beschädigte oder von einer unpassenden gpy-Version stammende Daten ergeben `ErrVars`, dann ohne Variablen neu beginnen.

| | `Keep` und `Vars` | `pool.Session` |
|---|---|---|
| Belegt zwischen den Skripten | nur die gespeicherten Bytes | einen Prozess und sein Speicherbudget |
| Funktionen und Klassen | nein | ja |
| Übersteht Limits und Neustarts | ja | nein |

Für Notebooks, in denen Zellen voneinander abhängen:

- `gpy.Names` sagt, welche globalen Namen ein Skript setzt und benutzt, ohne es auszuführen.
- `gpy.MergeVars` stellt aus den Variablen mehrerer Skripte die zusammen, die das nächste braucht.
- Skripte, die nur Funktionen, Klassen und Importe enthalten (`Definitions`), stellt man den abhängigen voran.

### Worker-Prozess oder im Prozess?

Beides nutzt dieselbe API, dieselben Limits und dieselbe Warteschlange. Umgeschaltet wird nur mit `PoolConfig.Isolation`.

| | `WorkerProcess` (Vorgabe) | `InProcess` |
|---|---|---|
| Gedacht für | Server mit vielen Mandanten | Desktop-App für eine Person, eigene Skripte |
| Fataler Fehler im Interpreter | trifft nur einen Lauf | beendet die ganze App |
| Kosten pro Lauf | rund 0,03 ms | rund 0,005 ms |
| Sperren durch den Kernel | ja, unter Linux | nein |
| `WorkerMain` nötig | ja | nein |

Auch im Prozess haben Skripte keinen Zugriff auf Dateien oder Netzwerk, und Speicher- und Zeitlimits greifen. Worker funktionieren ebenso in Desktop-Apps, wenn ein Absturz die App nie mitreißen darf. Unter Windows sind sie noch nicht getestet.

```go
pool, err := gpy.NewPool(gpy.PoolConfig{
    Isolation:     gpy.InProcess,
    MaxConcurrent: 4,    // so viele Jobs gleichzeitig
    Queue:         1000, // die übrigen warten
    TenantQueue:   1000, // nur ein Nutzer, also keine kleinere Grenze
})
```

### Betrieb in Docker

- **Leeres Image:** gpy läuft in `FROM scratch`, nur mit dem Go-Binary. Das [Dockerfile](Dockerfile) zeigt es für die Kommandozeile (rund 9 MB). Braucht die App HTTPS nach außen, müssen CA-Zertifikate mit ins Image.
- **Sperren verlangen:** `RequireSeccomp: true` setzen. Dann startet der Pool nicht, wenn der Filter fehlt. Er braucht Linux auf amd64 oder arm64, aber keine Sonderrechte.
- **Container einschränken:** `--read-only --cap-drop ALL --security-opt no-new-privileges --user 65534`
- **CPU:** `MaxConcurrent` nicht über die CPU-Zahl des Containers setzen. Im Lasttest mit 2 CPUs reagierte die App bei 4 parallelen Läufen bis zu 49 ms verspätet (p99), bei 2 Läufen rund 3 ms.
- **Speicher:** Für die Worker das Doppelte von `MemoryBudget` einplanen, dazu den Bedarf der App. Gemessen: 8 Läufe an der Grenze von je 64 MB belegten zusammen 1.008 MB.
- **Speichermangel:** Der Kernel beendet zuerst Worker, nicht die App.
- **Monitoring:** Die Worker heißen in Prozesslisten `gpy-worker`. Werte pro Mandant liefern `OnRun` und `pool.Stats()`.

### Ablauf als Diagramm

Das Paket `flow` macht aus einem Skript ein Diagramm: Schritte, Filter, Verzweigungen, Schleifen und die Aufrufe der Anwendung. Es entsteht aus dem Syntaxbaum und zeigt deshalb genau das, was der Code tut. Bedingungen stehen in Worten da, auf Deutsch oder Englisch.

```go
g, err := flow.Of("skript.py", src, flow.Options{
	Words: &flow.German,
	Calls: map[string]flow.Call{"tasks.add": {Kind: flow.Act, Label: "Aufgabe anlegen"}},
})
```

- Mit `Count: true` in `CompileOptions` oder `Job` zählt der Lauf, wie oft jede Stelle erreicht wurde. `g.SetCounts(res.Counts)` trägt das ein: „3 von 12 Zeilen“, „ja 2, nein 1“. So fällt ein falscher Filter auch jemandem auf, der kein Python liest. Ohne `Count` kostet das nichts.
- Funktionen des Skripts stehen als eigene Abläufe daneben. Die Wege durch eine Verzweigung sind nur genau, wenn keine Bedingung mit einem Fehler abbrach.
- Das Paket ordnet die Knoten nicht an. Das macht ein Editor für Graphen, zum Beispiel [Flowit](https://github.com/mind-vm/flowit).

## Sprachumfang

Unterstützt werden Funktionen, Closures, Klassen mit Mehrfachvererbung, Generatoren, Comprehensions, `match`, `with`, Dekoratoren, f-Strings und lokale Module. Eigene Klassen können von `dict`, `list`, `str`, `int` und anderen eingebauten Typen erben. `typing.Protocol` und die Protokolle über Methoden wie `__iter__` oder `__len__` funktionieren wie in CPython.

Module: `abc`, `base64`, `bisect`, `collections`, `contextlib` (Auszug), `copy`, `csv`, `dataclasses`, `datetime`, `decimal`, `enum`, `fractions`, `functools`, `hashlib`, `heapq`, `html`, `io` (`StringIO` und `BytesIO`), `itertools`, `json`, `math`, `operator`, `random`, `re`, `statistics`, `string`, `sys` (Auszug), `textwrap`, `time`, `types`, `typing`, `zoneinfo`

**Bewusst nicht enthalten:** `async`/`await`, Dateien, `eval`/`exec`, Threads, PyPI-Pakete

**Wichtige Abweichungen von CPython**

- Es fehlen `uuid`, komplexe Zahlen, `memoryview`, Metaklassen und reguläre Ausdrücke auf Bytes.
- `decimal` verhält sich wie in CPython, auch bei Rundung und Signalen. Ausnahmen sind seltene Fälle von `**` mit extremem Unterlauf. Werte vom Typ `Decimal` kommen in der Anwendung als Text an, damit keine Stelle verloren geht.
- `csv.Sniffer` arbeitet einfacher als in CPython.
- `random` liefert bei gleichem Startwert andere Zahlen als CPython.
- Mengen behalten die Reihenfolge des Einfügens.
- Ganzzahlen sind auf rund eine Million Bit begrenzt.
- `x ** y` mit Kommazahlen kann in der letzten Stelle abweichen.
- Annotationen einer Klasse stehen zur Laufzeit nur als Text bereit.
- `time.sleep` wartet nur, wenn die Anwendung es erlaubt.
- Die Zeitzone der Sandbox ist UTC.

## Entwicklung

Es gibt keine CI auf GitHub. Vor jedem Push laufen die Prüfungen lokal:

```bash
make          # listet alle Ziele
make ci       # alles, rund 4 Minuten, braucht Docker
make quick    # rund 20 Sekunden, ohne Docker, Race-Prüfung und Fuzzing
```

`make amd64` startet virtuelle Maschinen mit einem echten amd64-Kernel, auch auf einem Mac mit ARM-Prozessor. Nur so lässt sich der seccomp-Filter dort prüfen. Zeitgrenzen in den Tests sind darin verlängert, weil der Prozessor nachgebildet wird.

Vergleich mit der Testsammlung von Monty (MIT-Lizenz, nicht im Repo):

```bash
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
| `adapters/thinkingcore` | Prototyp: Packs von thinking-core in Python (eigenes Go-Modul) |

## Lizenz

[MIT](LICENSE). Hinweise zu fremden Teilen stehen in [THIRD_PARTY.md](THIRD_PARTY.md).
