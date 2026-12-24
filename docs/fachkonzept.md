# gpy – Fachkonzept

Stand: 24.12.2026 · Status: Schritt 1 umgesetzt, Schritt 2 weitgehend, Rest Entwurf

## 1. Worum es geht

gpy ist ein Python-Interpreter in reinem Go. Er führt Skripte aus, die KI-Agenten geschrieben haben und die niemand vorher geprüft hat. Er läuft auf drei Arten:

- **standalone** als Kommandozeilenprogramm,
- **eingebettet** als Go-Bibliothek in einer Anwendung,
- **als Pool** vieler Sandboxes in einer SaaS-Anwendung mit mehreren Mandanten.

### Die wichtigsten Vorschläge

1. **Ein Interpreter, zwei Isolationsstufen.** Dieselbe API läuft entweder im Prozess der Anwendung oder in getrennten Worker-Prozessen. Für fremden Code mehrerer Mandanten empfehle ich Worker-Prozesse (Abschnitt 4).
2. **Skripte haben von sich aus keinerlei Zugriff nach außen.** Dateien, Netzwerk und Umgebungsvariablen gibt es nur, wenn die Anwendung sie ausdrücklich bereitstellt.
3. **Speicher wird am tatsächlich lebenden Bestand gemessen**, nicht an der Summe aller Allokationen.
4. **CPU wird vor allem in Schritten gemessen.** Go kennt keine CPU-Zeit pro Goroutine. Schritte sind dagegen reproduzierbar und unabhängig von der Serverlast.
5. **Der Pool verwendet Puffer und Prozesse wieder, aber niemals den Zustand eines anderen Laufs.**

### Nicht-Ziele

- Pakete von PyPI, C-Erweiterungen, NumPy oder pandas
- vollständige Kompatibilität mit CPython
- `async`/`await` und `asyncio`: alle Aufrufe sind synchron
- Zugriff auf Dateien, auch kein virtuelles Dateisystem
- dieselbe Geschwindigkeit wie CPython mit JIT

## 2. Vorhandene Ansätze

| Projekt | Was es ist | Was wir übernehmen | Was uns fehlt |
|---|---|---|---|
| [gpython](https://github.com/go-python/gpython) | Port von Python 3.4 nach Go, laut README nur sporadisch gepflegt | Beleg, dass Compiler und VM in Go funktionieren | moderne Syntax, Limits, Abbruch |
| [Monty](https://github.com/pydantic/monty) | Python-Sandbox für KI-Code in Rust, von Pydantic | fachliches Vorbild: Host-Funktionen, Limits, Typprüfung, Worker-Pool | offizielle Go-Anbindung |
| [Goja](https://github.com/dop251/goja) | JavaScript-Interpreter in Go | API-Muster: `Compile` → wiederverwendbares `Program`, getrennte `Runtime`, `Interrupt` | Speicherlimit |
| [starlark-go](https://github.com/google/starlark-go) | Python-ähnliche Konfigurationssprache | Schrittlimit, speicherbare Programme | echtes Python, Speicherlimit |

Zwei Punkte sind für uns besonders lehrreich:

- **Monty** isoliert trotz speichersicherem Rust jede Sitzung in einem eigenen Worker-Prozess. Greifen die Grenzen im Interpreter nicht rechtzeitig, stirbt nur der Worker.
- **Starlark** warnt im README ausdrücklich: Wer fremden Code im selben Adressraum ausführt, vertraut ihm die Stabilität der Anwendung an.

### 2.1 Alternative: Monty als Worker statt eigener Interpreter

**Vorgabe:** kein cgo und kein Binding. Das Community-Binding `gomonty` scheidet damit aus. Es lädt eine Rust-Bibliothek in den Go-Prozess, bezeichnet sich als experimentell und wurde zuletzt im März 2026 geändert.

Es gibt einen Weg ohne Binding: Montys Programm läuft als eigener Prozess (`monty subprocess`) und spricht über stdin/stdout ein dokumentiertes Protobuf-Protokoll, das für Clients in jeder Sprache gedacht ist.

Versuch vom 24.12.2026 mit Monty 1.7.0 auf macOS/arm64:

| Geprüft | Ergebnis |
|---|---|
| Go-Client mit `CGO_ENABLED=0`, Skript ruft Go-Funktion auf | funktioniert |
| Zeitlimit 500 ms bei Endlosschleife | Abbruch nach 500 ms |
| Speicherlimit 10 MB | wachsende Liste bricht ab, kurzlebiger Müll nicht |
| Sauberes Ende, wenn die Pipe zwischen zwei Läufen schließt | funktioniert |
| Anwendung hart beendet, während ein Skript ohne Zeitlimit rechnet | **Worker läuft weiter**, auch nach 10 s |
| Größe des Programms | rund 30 MB pro Plattform |

| | Monty als Worker | Eigener Interpreter |
|---|---|---|
| Interpreter, Standardmodule, Typprüfung, Speicherlimit, Sitzungen, Snapshots | vorhanden | selbst bauen und pflegen |
| Pool-Manager, Mandantenquoten, Zulassung in Go | selbst bauen | selbst bauen |
| Auslieferung | Go-Programm plus Rust-Programm je Plattform | ein Go-Programm |
| Betrieb im selben Prozess | nein | ja |
| Schrittzähler für Quoten | nicht gefunden, nur Zeit | ja |
| Abhängigkeit | Tempo und Protokolländerungen von Pydantic | keine |

Der verwaiste Worker lässt sich vermeiden: Jeder Lauf bekommt zwingend ein Zeitlimit, unter Linux kommt eine Sicherung durch den Kernel hinzu.

**Empfehlung:** Ist ein mitgeliefertes Rust-Programm akzeptabel, sollte gpy zuerst die Go-Schicht über Monty sein: Pool, Quoten, Host-Funktionen, Messwerte. Ein eigener Interpreter lohnt sich, wenn alles in einem reinen Go-Programm oder im selben Prozess laufen muss. Die folgenden Abschnitte zu VM, Speichermessung und Sprachumfang gelten nur für diesen zweiten Fall.

## 3. Anforderungen aus der Arbeit mit Agenten

Ein Agent ist ein anderer Nutzer als ein Mensch: Er schreibt schnell viel Code, macht typische Fehler und braucht verwertbare Rückmeldung.

| Situation | Anforderung an gpy |
|---|---|
| Der Agent verwendet Werkzeuge der Anwendung | Host-Funktionen mit Python-Signatur. Die Signatur dient der Laufzeitprüfung, der Typprüfung und als Beschreibung im Prompt. |
| Der Code enthält Fehler | Prüfung **vor** dem Lauf. Alle Fehler auf einmal, mit Zeile, Fehlercode und Vorschlag, auch als JSON. |
| Der Agent nutzt etwas nicht Unterstütztes | Eine klare Meldung wie „`async with` wird nicht unterstützt“, kein irreführender Folgefehler. |
| Das Skript bricht bei der Hälfte ab | Bisherige Ausgabe, Traceback und Liste der bereits ausgeführten Host-Aufrufe gehen zurück an den Agenten. Sonst wiederholt er womöglich eine Bestellung. |
| Ein Limit greift | Das Ergebnis nennt Limit und Verbrauch. Das Skript kann den Abbruch nicht mit `except` abfangen. |
| Das Skript gibt sehr viel aus | Ausgabelimit mit Kennzeichnung der Kürzung. Das schützt auch das Kontextfenster des Modells. |
| Der Agent arbeitet in mehreren Schritten | `Keep` gibt Variablen als Binärblock an das nächste Skript weiter. Sitzungen behalten zusätzlich Funktionen, belegen aber einen Prozess. |
| Ein Aufruf braucht menschliche Freigabe | Der Lauf muss Minuten oder Tage warten können, ohne Speicher zu belegen (Abschnitt 8). |
| Werkzeuge sind langsam | Wartezeit auf Host-Funktionen zählt nicht als Rechenzeit, hat aber ein eigenes Limit. |
| Ein Lauf soll nachvollziehbar sein | Programm-Hash, Eingaben, Host-Aufrufe und Verbrauch werden protokolliert. |

**Wichtig:** Die Sandbox schützt vor dem Code, nicht vor zu mächtigen Werkzeugen. Eine Host-Funktion `http_get(url)` ohne Prüfung öffnet das interne Netz. Rechte gehören deshalb in jede Host-Funktion, bezogen auf den Mandanten. Der Mandant kommt dabei aus dem Go-`context`, nie aus einem Argument des Skripts.

## 4. Sandboxing

### 4.1 Bedrohungen

| Bedrohung | Beispiel | Schutz |
|---|---|---|
| Zugriff auf das System | `open("/etc/passwd")` | Die Fähigkeit existiert im Interpreter nicht |
| Endlosschleife | `while True: pass` | Schrittlimit, Zeitlimit, Abbruch |
| Eine einzelne teure Operation | `10 ** 10**9`, katastrophaler Regex | Kosten vorab prüfen, eigene unterbrechbare Regex-Engine |
| Speicher füllen | `x = [0] * 10**10`, wachsende Listen | Prüfung vor großen Allokationen, Speicher-Tracer |
| Tiefe Rekursion | verschachtelte Listen, Aufrufe, Quelltext | Tiefenlimit in Parser, Compiler, VM, `repr`, Vergleich und JSON |
| Exponentielle Arbeit bei wenig Speicher | `a = [a, a]` 50-mal, dann vergleichen | Auch eingebaute Operationen verbrauchen Schritte |
| Daten anderer Mandanten | Zustand bleibt im Pool | Kein Zustand wird wiederverwendet |
| Fehler im Interpreter | unerwarteter Panic | `recover`, danach Sandbox verwerfen; Worker-Prozess als zweite Grenze |

### 4.2 Warum `recover` nicht reicht

Go kann einen Panic abfangen. **Drei Fehler beenden aber immer den ganzen Prozess:** Überlauf des Goroutine-Stacks, Speichermangel und gleichzeitiger Zugriff auf eine Map. Läuft gpy in der SaaS-Anwendung selbst, reißt eine Lücke in unseren Limits dann alle Mandanten mit.

Darum zwei Stufen hinter derselben API:

| | Stufe A: im Prozess | Stufe B: Worker-Prozess |
|---|---|---|
| Ablauf | Goroutine in der Anwendung | vorgewärmter Kindprozess, ein Lauf zur selben Zeit |
| Schutz | Sprachgrenze und Limits | zusätzlich Prozessgrenze und Betriebssystem-Limits |
| Folge eines schweren Fehlers | Anwendung stürzt ab | ein Lauf schlägt fehl, der Worker wird ersetzt |
| Host-Aufruf | direkter Go-Aufruf | Nachricht über eine Pipe |
| Grundkosten | sehr gering | ein Go-Prozess pro Worker |
| Geeignet für | CLI, Tests, eigene oder geprüfte Skripte | fremder Code, mehrere Mandanten |

```mermaid
flowchart LR
    subgraph App[SaaS-Anwendung]
        API[gpy-API] --> Pool[Pool-Manager<br/>Quoten, Zulassung]
        Pool --> InProc[Stufe A<br/>Sandbox im Prozess]
        Host[Host-Funktionen<br/>mit Mandantenrechten]
        InProc <--> Host
    end
    Pool <-->|Pipe| W1[Worker 1]
    Pool <-->|Pipe| W2[Worker 2]
    W1 -. Host-Aufruf über den Pool .-> Host
```

### 4.3 Härtung der Worker

- Start mit leerer Umgebung und ohne geerbte Dateideskriptoren. Zugangsdaten bleiben in der Anwendung.
- Host-Funktionen laufen immer in der Anwendung, nie im Worker.
- Die Anwendung behandelt Nachrichten aus dem Worker als nicht vertrauenswürdig und prüft Größe und Form.
- Linux: Speichergrenze über cgroup v2, dazu optional seccomp und Landlock. Wo cgroups nicht verfügbar sind, etwa in manchen Containern, überwacht die Anwendung den Speicher des Workers und beendet ihn.
- macOS: Prozessgrenze und Überwachung, für die Entwicklung ausreichend.
- `RLIMIT_AS` eignet sich nicht, weil die Go-Laufzeit große Adressbereiche reserviert.

Bei sehr hohem Schutzbedarf können die Worker zusätzlich in einem Container oder mit gVisor laufen. Das ist Sache des Betriebs, nicht von gpy.

### 4.4 Uhr, Zufall und Dateien

- **Uhr und Zufall** sind einstellbar: echt, fest oder von der Anwendung geliefert. Das macht Tests und Wiederholungen reproduzierbar.
- **Dateien** gibt es nicht. Daten kommen als Eingaben oder über Host-Funktionen ins Skript.
- **Lokale Module** kommen aus einem Verzeichnis oder `fs.FS`, das die Anwendung vorgibt. `import` sucht nie im System.

## 5. Betriebsarten

### 5.1 Ein Werkzeug für alles

Wie bei Go steckt die ganze Toolchain in einem Binary. Weitere Programme muss niemand installieren.

| Befehl | Aufgabe | Bibliothek |
|---|---|---|
| `gpy run` | Skript oder `.gpyc` ausführen, mit Limits | `Program.Run` |
| `gpy check` | Syntax, Lint und Typen prüfen, auch als JSON | `gpy.Check` |
| `gpy build` | Skript und lokale Module zu einer `.gpyc`-Datei kompilieren | `gpy.Compile`, `Program.Marshal` |
| `gpy test` | `test_*.py` finden und jede Testfunktion in eigener Sandbox ausführen | `gpy.Test` |
| `gpy fmt` | Quelltext einheitlich formatieren | später |
| `gpy doc` | Module, Funktionen und Host-Signaturen anzeigen | später |
| `gpy mod` | gemeinsam genutzte Module versioniert einbinden (nur geprüfte gpy-Module, kein PyPI) | später |

```text
gpy run script.py --timeout 5s --max-memory 64MB --modules ./lib
gpy check --json script.py
gpy build -o report.gpyc report.py
gpy test ./...
```

**Regel:** Jeder Befehl ist nur eine dünne Hülle um die Bibliothek. Alles, was die Kommandozeile kann, kann auch die Anwendung direkt aufrufen.

Eigene Exit-Codes unterscheiden Skriptfehler, Prüffehler und erreichte Limits. Ein Agent mit Shell-Zugriff kann gpy damit direkt verwenden.

### 5.2 Eingebettet und als Pool

Skizze, noch nicht implementiert:

```go
prog, diags, err := gpy.Compile("report.py", src, gpy.CompileOptions{
    Modules: moduleFS,
    Host:    tools, // Signaturen für die Typprüfung
})

pool, err := gpy.NewPool(gpy.PoolConfig{
    Isolation:     gpy.WorkerProcess, // oder gpy.InProcess
    MaxConcurrent: 32,
    MemoryBudget:  4 << 30,           // Summe über alle Läufe
})

res, err := pool.Run(ctx, prog, gpy.RunOptions{
    Tenant: "kunde-42",
    Inputs: map[string]any{"order_id": 4711},
    Limits: gpy.Limits{Memory: 64 << 20, Steps: 50_000_000, ExecTime: 2 * time.Second},
})
// res.Value, res.Output, res.HostCalls, res.Usage
```

Host-Funktionen beschreiben sich mit einer Python-Signatur:

```go
tools.Func(`def get_order(order_id: int) -> dict[str, str]: ...`, getOrder)
```

## 6. Pool und Wiederverwendung

### 6.1 Drei Begriffe

| Begriff | Lebensdauer | Teilbar? |
|---|---|---|
| **Program** | beliebig, unveränderlich | ja, zwischen Läufen und Goroutinen |
| **Sandbox** | ein Lauf | nein |
| **Session** | mehrere Läufe desselben Agenten | nein, fest an Mandant und Agent gebunden |

### 6.2 Was wird wiederverwendet?

| Wird wiederverwendet | Wird immer verworfen |
|---|---|
| kompilierte Programme (Cache) | globale Variablen und Module |
| Stack- und Frame-Puffer, vorher geleert | alle Python-Objekte |
| eingebaute Typen und Funktionen (unveränderlich) | Host-Bindungen, Ausgabe, Zähler |
| Worker-Prozesse | Worker nach Limit durch das Betriebssystem, Panic oder Protokollfehler |

Eine neue Sandbox soll so günstig sein, dass es keinen Grund gibt, eine benutzte zu „säubern“. Worker werden zusätzlich nach N Läufen ersetzt. Mit N = 1 bekommt jeder Lauf einen neuen Prozess. Eine Sitzung behält ihren Worker allein, danach wird er beendet.

### 6.3 Ablauf eines Laufs

```mermaid
stateDiagram-v2
    [*] --> Wartend: Anfrage
    Wartend --> Abgelehnt: Warteschlange voll oder Frist abgelaufen
    Wartend --> Laufend: Platz, Speicherbudget und Quote frei
    Laufend --> WartetAufHost: Host-Funktion
    WartetAufHost --> Laufend: Antwort
    Laufend --> Fertig: Ergebnis oder Python-Fehler
    Laufend --> Abgebrochen: Limit oder Abbruch
    Fertig --> [*]: Puffer leeren, Worker zurück in den Pool
    Abgebrochen --> [*]: Sandbox verwerfen, Worker prüfen oder ersetzen
```

### 6.4 Zulassung und Fairness

- Ein Lauf startet nur, wenn sein **Speicherlimit** noch in das Gesamtbudget passt. So kann der Pool sich nicht selbst überbuchen.
- Pro Mandant gelten Grenzen für gleichzeitige Läufe und für Schritte pro Zeitraum.
- Wartende Mandanten kommen reihum an die Reihe.
- Ist die Warteschlange voll, lehnt der Pool sofort ab, statt unbegrenzt zu puffern.
- Sitzungen haben eine Ablaufzeit. Ihr Speicher zählt auch im Leerlauf zum Budget.

### 6.5 Wer die Worker verwaltet

Der **Pool-Manager** ist Teil der gpy-Bibliothek und läuft in der Anwendung. Ein eigener Dienst oder ein externer Orchestrator ist nicht nötig. Jede Instanz der Anwendung verwaltet nur ihre eigenen Worker.

| Aufgabe | Verhalten |
|---|---|
| Starten | hält eine Mindestzahl bereit und startet bei Last weitere bis zur Obergrenze |
| Überwachen | wartet auf das Ende jedes Prozesses (`Wait`), dadurch bleiben keine Zombies |
| Ersetzen | nach Absturz, Limit, Protokollfehler oder N Läufen; bei wiederholten Startfehlern mit wachsender Pause |
| Abbrechen | erst Abbruchsignal an die VM, nach kurzer Frist `SIGKILL` |
| Verkleinern | beendet länger ungenutzte Worker |
| Herunterfahren | `pool.Close(ctx)` nimmt nichts mehr an, lässt Läufe bis zur Frist enden, beendet dann alle Worker und kehrt erst danach zurück |

**Damit kein Worker übrig bleibt**, auch wenn die Anwendung abstürzt und `Close` nie läuft, greifen mehrere Sicherungen:

1. **Pipe als Lebensleine:** Endet die Anwendung, schließt das Betriebssystem ihre Seite der Pipe. Der Worker überwacht das unabhängig vom laufenden Skript und beendet sich sofort. Das funktioniert unter Linux und macOS. Kein Worker darf die Pipe eines anderen erben, sonst bliebe sie offen.
2. **Eigene Höchstlaufzeit:** Der Worker beendet sich selbst, wenn ein Lauf seine Frist deutlich überschreitet.
3. **Linux zusätzlich:** `Pdeathsig` oder eine gemeinsame cgroup beendet die Worker durch den Kernel. `Pdeathsig` hängt am startenden Thread, nicht am Prozess, und muss entsprechend umgesetzt werden.
4. **Container:** Endet der Container, enden auch alle Prozesse darin.

Worker starten selbst keine weiteren Prozesse.

**Stand der Umsetzung:** 1 bis 3 sind umgesetzt, unter Linux mit `Pdeathsig`. Zusätzlich überwacht jeder Worker seinen eigenen Heap und beendet sich, wenn dieser weit über das Limit wächst. Core-Dumps und das Schreiben von Dateien sind im Worker per `rlimit` gesperrt.

Unter Linux kommen hinzu:

- **seccomp:** Erlaubt ist nur, was die Go-Laufzeit braucht. Netzwerk, neue Prozesse und Signale an andere beenden den Worker sofort. Dateizugriffe schlagen fehl.
- **Speicher:** Der Worker setzt sich ein Kernel-Limit (`RLIMIT_DATA`). Zusätzlich misst die Anwendung alle 50 ms seinen echten Verbrauch.
- **Speichermangel:** Worker sind für den Kernel als erste Opfer markiert (`oom_score_adj`).

Eine cgroup pro Worker entfällt vorerst: In Docker ist das Verzeichnis ohne Sonderrechte schreibgeschützt. Die Grenze für alles zusammen setzt der Container.

## 7. Messen und Begrenzen

### 7.1 Speicher

Go kann nicht angeben, wie viel Speicher eine einzelne Goroutine belegt. gpy muss selbst zählen.

**Verfahren:**

1. Jede Allokation eines Skripts erhöht einen Zähler. Das kostet nur eine Addition.
2. Überschreitet der Zähler die Schwelle, durchläuft ein Tracer alle Objekte, die das Skript noch erreichen kann.
3. Der Zähler wird auf diesen lebenden Bestand zurückgesetzt. Liegt der Bestand über dem Limit, endet der Lauf.
4. Große Einzelallokationen werden **vor** dem Anlegen geprüft.

Eine Schleife, die nur kurzlebige Texte erzeugt, darf also beliebig lange laufen. Eine wachsende Liste wird gestoppt.

**Grenzen des Verfahrens:**

- Es misst geschätzte Objektgrößen, nicht exakte Bytes des Go-Heaps.
- Zwischen zwei Durchläufen ist eine kleine Überschreitung möglich. Vorschlag: höchstens 12,5 % des Limits.
- Der Go-Heap enthält zusätzlich noch nicht aufgeräumten Müll. Für die Serverplanung sollte man das Doppelte des Gesamtbudgets ansetzen. Im Lasttest belegten 8 Läufe an der Grenze von je 64 MB zusammen 1.008 MB. `GOMEMLIMIT` dient als weitere Bremse.
- Teiltexte müssen kopiert werden. Sonst hält ein einzelnes Zeichen unbemerkt einen Megabyte-Text am Leben.

### 7.2 CPU

| Messgröße | Bedeutung | Einsatz |
|---|---|---|
| **Schritte** | gewichtete Zahl ausgeführter Operationen, teure Operationen zählen mehr | Hauptlimit, Quoten, Abrechnung |
| **Rechenzeit** | verstrichene Zeit ohne Wartezeit auf Host-Funktionen | Schutz vor falsch gewichteten Operationen |
| **Gesamtzeit** | alles, inklusive Warten | Frist aus dem Go-`context` |
| **CPU-Zeit** | Messung des Betriebssystems | nur im Worker, dort pro Lauf als Differenz |

Schritte sind bei gleicher gpy-Version und gleichen Eingaben immer gleich. Rechenzeit steigt dagegen, wenn der Server ausgelastet ist. Für Quoten und Abrechnung sind Schritte deshalb fairer.

**Abbruch:** Die VM prüft in kurzen Abständen ein Signal. Eingebaute Operationen, die lange dauern können, müssen das ebenfalls tun. Eine hängende Host-Funktion kann gpy nicht beenden. Sie muss den `context` beachten.

### 7.3 Weitere Limits

Rekursionstiefe, Ausgabemenge, Größe des Quelltexts, Größe von Ganzzahlen, Zahl der Host-Aufrufe sowie Größe der Werte, die zwischen Skript und Anwendung übergeben werden.

### 7.4 Messwerte pro Lauf

`Usage` enthält Schritte, Rechenzeit, Host-Wartezeit, CPU-Zeit (nur Worker), Speicherspitze, Summe der Allokationen, Tracer-Durchläufe, Host-Aufrufe und Ausgabemenge. Der Pool liefert zusätzlich Auslastung, Wartezeit, Ablehnungen, Limit-Abbrüche und ersetzte Worker. Schnittstelle ist ein Go-Interface, damit gpy keine Monitoring-Bibliothek erzwingt. Ein OpenTelemetry-Adapter kann separat folgen.

### 7.5 Startwerte für Limits

Vorschläge, die im Lasttest zu prüfen sind:

| Limit | Vorgabe |
|---|---|
| Speicher | 64 MB |
| Schritte | 200 Mio. (rund 1 s) |
| Rechenzeit | 2 s |
| Gesamtzeit | 60 s |
| Rekursion | 500 |
| Ausgabe | 256 KB |
| Host-Aufrufe | 1.000 |

Es gibt keinen stillen Modus ohne Limits. „Unbegrenzt“ muss man ausdrücklich setzen.

## 8. Lange Wartezeiten und Freigaben

Wartet ein Skript auf eine menschliche Freigabe, soll es weder Goroutine noch Speicher belegen und einen Neustart überstehen. Zwei Wege sind möglich:

| | Snapshot (Monty) | Wiederholung mit Journal (Vorschlag) |
|---|---|---|
| Prinzip | kompletten VM-Zustand speichern | Ergebnisse der Host-Aufrufe speichern, Skript neu starten und Antworten einspielen |
| Aufwand | hoch, jedes Objekt muss serialisierbar sein | gering |
| Kosten beim Fortsetzen | gering | bisherige Rechenarbeit fällt erneut an |
| Voraussetzung | gleiche gpy-Version | gleiche gpy-Version und vollständig reproduzierbarer Lauf |

Ich empfehle das Journal. Agentenskripte rechnen meist wenig und warten viel. Außerdem liefert das Journal das Protokoll aus Abschnitt 3 gleich mit. Weicht ein Aufruf bei der Wiederholung vom Journal ab, bricht der Lauf ab.

Eine Lücke bleibt: Stürzt die Anwendung zwischen Ausführung und Speichern eines Aufrufs ab, ist dessen Ausgang unbekannt. Host-Funktionen mit Wirkung nach außen erhalten deshalb eine stabile Aufruf-ID, um Doppelausführungen zu erkennen.

## 9. Sprache, Typen und Prüfung

### 9.1 Sprachumfang

Maßstab ist das Verhalten von CPython 3.14 für die unterstützte Teilmenge.

- **Version 1:** Funktionen, Closures, Klassen mit Vererbung, Ausnahmen, Generatoren, Comprehensions, f-Strings, `with`, `match`, Dekoratoren, Typannotationen, lokale Module
- **Standardmodule in Version 1:** `math`, `json`, `re`, `datetime`, `time`, `random`, `collections`, `itertools`, `functools`, `dataclasses`, `enum`, `typing`, `string`, `statistics`
- **Nie:** `async`/`await`, Dateizugriff, `eval`, `exec`, Zugriff auf Frames und Bytecode, Threads, `ctypes`

### 9.2 Prüfung vor dem Lauf

- **Lint:** unbekannte Namen, ungenutzte Importe und Variablen, unerreichbarer Code, veränderliche Standardwerte, nicht unterstützte Module
- **Typen:** schrittweise Prüfung. Fehlt eine Annotation, leitet gpy den Typ ab oder behandelt ihn als `Any`. Im Zweifel meldet gpy nichts, denn Fehlalarme schicken Agenten in unnötige Korrekturrunden.
- **Host-Funktionen** werden mit ihrer Signatur geprüft.
- Annotationen werden wie in Python zur Laufzeit nicht erzwungen. Ausnahme: Werte an der Grenze zur Anwendung.

### 9.3 Vorkompilieren

Eine `.gpyc`-Datei enthält Bytecode, alle lokalen Module, die gpy-Version und eine Prüfsumme. Die Prüfsumme erkennt Beschädigung, aber keine Manipulation. gpy lädt deshalb nur selbst erzeugte Dateien. Mandanten liefern immer Quelltext.

## 10. Wenig Allokationen

- Ganzzahlen, Fließkommazahlen und Wahrheitswerte liegen direkt im Wert, ohne eigenes Objekt.
- Python-Aufrufe nutzen einen zusammenhängenden, wiederverwendeten Stack.
- Globale und lokale Variablen werden beim Kompilieren zu festen Positionen.
- Konstanten und eingebaute Objekte werden einmal angelegt und geteilt.
- Methodenaufrufe erzeugen kein Zwischenobjekt.

`unsafe` ist zunächst ausgeschlossen, auch wenn Werte dadurch größer werden. In einer Sandbox wiegt Speichersicherheit schwerer.

## 11. Abnahmekriterien

| Bereich | Kriterium |
|---|---|
| Korrektheit | Testskripte liefern dieselbe Ausgabe wie CPython 3.14, Abweichungen sind dokumentiert |
| Abbruch | Lauf endet spätestens 50 ms nach Abbruch oder Limit, auch in eingebauten Operationen |
| Speicher | gemessener lebender Bestand überschreitet das Limit um höchstens 12,5 % |
| Allokationen | Schleife mit Ganzzahlen und Python-Aufrufen: 0 Allokationen pro Durchlauf |
| Isolation | Sammlung bösartiger Skripte bringt die Anwendung im Worker-Modus nie zum Absturz |
| Mandanten | Nach Wiederverwendung sind keine Daten des vorigen Laufs erreichbar, geprüft mit Race Detector |
| Aufräumen | Nach `Close` und nach `SIGKILL` der Anwendung, auch mitten in einer Endlosschleife, ist spätestens nach 1 s kein Worker mehr übrig |
| Robustheit | Dauer-Fuzzing von Parser, Compiler und VM ohne ungefangenen Fehler |

## 12. Vorgehen

1. **Kern (umgesetzt):** Parser, Compiler, VM und Limits, dazu CLI und Vergleichstests gegen CPython
2. **Prüfung (umgesetzt, erste Fassung):** Lint, Typprüfung, Host-Signaturen, `.gpyc`
3. **Pool im Prozess (umgesetzt):** Zulassung, Quoten, Messwerte, Sitzungen
4. **Worker-Prozesse (umgesetzt, Sicherheitsprüfung offen):** Protokoll, Härtung, Angriffstests. **Erst nach vollständigem Abschluss für fremden Code mehrerer Mandanten freigeben.**
5. **Ausbau:** Journal für Freigaben, weitere Module nach Bedarf
6. **Eigene Bibliothek für Agenten (Idee):** ein getrenntes Modul, zum Beispiel `import gpy`, mit wenigen, typisierten Funktionen: Datensätze gruppieren und als Markdown-Tabelle ausgeben, JSON gegen ein Schema prüfen, HTML zu Text, unscharfe Suche, Kürzen auf ein Token-Budget. Die Standardmodule verhalten sich weiter wie in CPython, weil Sprachmodelle sie so kennen. Die Beschreibung des Moduls muss in den Prompt passen. HTTP, Dateien und Datenbanken bleiben Host-Funktionen. Aufgenommen wird nur, was in Versuchen mit echten Agenten hilft.

   **Verbindung zu thinking-core:** Dort sind Erweiterungen Packs: Name, Beschreibung, Prompt-Text und Go-Funktionen, die alle durch eine gemeinsame Rechteprüfung laufen (`FuncSpec` mit `Class`, `Policy`, `Simulate`). Skills sind Module mit Dokumentation. Beides lässt sich auf gpy abbilden: Funktionen werden zu `Host.ModuleFunc` mit Python-Signatur, Skills zu lokalen `.py`-Modulen mit Docstring. gpy brächte die Limits pro Lauf mit, die goja dort laut ADR-0007 fehlen. Hindernis: Packs hängen heute direkt an goja (`Call.Runtime()`, `Install(*Sandbox)`), ihre Prompts sind TypeScript. Vorschlag: zuerst ein Adapter für die Packs, die nur `Funcs` mit einfachen Daten nutzen, dann mit den vorhandenen Benchmarks prüfen, ob Modelle mit Python besser arbeiten.

Das größte Risiko war die Speichermessung. Ein Test vergleicht sie für 31 Objektarten mit dem echten Go-Heap. Der echte Verbrauch darf die Schätzung dabei höchstens um 20 % übersteigen.

Während der Umsetzung hat ein Skript mit einem Fehlerobjekt, das sich selbst enthielt, den Go-Stack überlaufen lassen und den ganzen Prozess beendet. Der Fall ist behoben und getestet. Er bestätigt aber, dass Schritt 4 Voraussetzung für fremden Code bleibt.

## 13. Offene Entscheidungen

| Nr. | Frage | Empfehlung |
|---|---|---|
| 0 | Eigener Interpreter oder Monty als Worker (Abschnitt 2.1)? | Zuerst den eigenen Kern bauen und mit Montys Testsammlung messen, danach endgültig entscheiden |
| 1 | Läuft gpy in der SaaS-Anwendung mit Code mehrerer Mandanten? | Ja annehmen, Worker-Prozesse als Vorgabe im Pool |
| 2 | Brauchen Agenten Sitzungen mit erhaltenen Variablen? | Ja, aber erst mit dem Pool in Schritt 3 |
| 3 | Müssen Läufe auf menschliche Freigaben warten und Neustarts überstehen? | Journal statt Snapshot, Lauf von Anfang an reproduzierbar auslegen |
| 4 | Sind parallele Werkzeugaufrufe nötig? | **Entschieden (24.12.2026):** nein, alles synchron |
| 5 | Wird nach Verbrauch abgerechnet? | Schritte als Einheit |
| 6 | Welche Plattform läuft in Produktion, und sind cgroups im Container verfügbar? | **Entschieden (24.12.2026):** Linux in Docker, dort ohne eigene cgroups |
