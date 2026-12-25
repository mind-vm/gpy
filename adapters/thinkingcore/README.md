# gpy für thinking-core (Prototyp)

Python-Skripte nutzen damit die Packs von [thinking-core](https://github.com/mind-vm/thinking-core). Der Prototyp ist ein eigenes Go-Modul, damit gpy selbst ohne Abhängigkeiten bleibt. thinking-core wird nicht verändert (getestet mit v0.16.1).

```go
sb := sandbox.New(ext.StoresPack(backend))
sb.SetPolicy(policy)

r, err := thinkingcore.New(sb, thinkingcore.Config{Pool: pool, Tenant: tenantID, Funcs: thinkingcore.Stores})

prompt := r.Prompt()                          // Python-Stubs für das Modell
src, ok := thinkingcore.ExtractScript(reply)  // Skript aus der Antwort
res, err := r.Run(ctx, "script.py", src, thinkingcore.Options{})
```

```python
import stores
[d["title"] for d in stores.list() if "EUR" in stores.read(d["id"])]
```

## In der Agentenschleife

```go
lang, err := thinkingcore.NewLanguage(thinkingcore.Config{Pool: pool, Tenant: tenantID, Funcs: thinkingcore.Stores})

loop := agentloop.New(agentloop.Config{
    Language: lang, // sonst alles wie bisher: Sessions, Steps, Policy, Channel ...
})
```

- **Version:** Der Adapter braucht den Hauptzweig von thinking-core ab PR #229. Eine veröffentlichte Version mit `agentloop.Language` gibt es noch nicht.
- **Variablen bleiben erhalten**, auch nach einem Neustart, denn sie liegen im `state` der Sitzung. Die Schlüssel von `InitialState` werden zu Variablen. Das Modell sieht vor jedem Skript Namen und Typen.
- **Nach einer Python-Ausnahme** bleibt, was das Skript bis dahin gesetzt hat. Nach einem Limit oder Prüffehler gilt der alte Stand.
- **Grenzen der Sandbox** (Speicher, Zeit, zu tiefe Verschachtelung) beenden auch das Python-Skript, `except` und `finally` halten es nicht auf. Sie zählen nur Werte auf der JavaScript-Seite. Für Python gelten `Config.Limits`.
- **`answer(...)`** beendet den Lauf. Freigaben, Wiederholung, Uhr und Zufall kommen wie bei JavaScript aus thinking-core.
- **Nicht dabei:** `UserOutput`, `ReplyAdapter` und `blocks`. `AnswerCheck` bekommt den `state` als Binärblock, aber die Antwort im Klartext.

## So funktioniert es

Das Skript läuft innerhalb einer Ausführung der thinking-core-Sandbox. Jeder Aufruf geht durch deren Gate, genau wie aus JavaScript: Validierung, Policy, Freigaben, `MaxCalls`, Replay und Events.

- **Anhalten:** Wartet ein Aufruf auf eine Freigabe, endet das Python-Skript sofort. `except` und `finally` laufen nicht mehr. Nach der Antwort startet dasselbe Skript neu, frühere Aufrufe kommen aus dem Replay-Cache. `Now` und `Seed` müssen dabei gleich bleiben.
- **Prüfung vor dem Lauf:** Falsche Namen, Argumente und Typen meldet gpy, bevor ein Aufruf stattfindet.
- **Signaturen von Hand:** Packs beschreiben sich in TypeScript. Für Python braucht jede Funktion eine Signatur, siehe `stores.go`.
- **Benannte Parameter:** Nimmt eine Funktion in JavaScript zuletzt ein Objekt (`readFile(path, {offset})`), nennt `Func.Options` dessen Schlüssel. In Python heißt das `read_file(path, offset=5)`. Fehlermeldungen der Packs nennen dann den Python-Namen.
- **Variablen:** Mit `Options.Keep` und `Options.Vars` behält das nächste Skript die Variablen des vorigen.
- **Zahlen:** JavaScript kennt nur Kommazahlen. Ganzzahlen über 2^53 lehnt der Adapter ab, statt sie zu verfälschen.

## Texte mit Backticks

Schreibt ein Modell Dateien aus JavaScript, beendet ein Backtick im Inhalt das Template Literal, und `\n` wird still zum Zeilenumbruch. Python hilft dabei nur teilweise:

| Text in | Backtick im Inhalt | `\n` im Inhalt | scheitert an |
|---|---|---|---|
| `"""..."""` | kein Problem | wird zum Zeilenumbruch, gpy warnt (`newline-escape` in `Result.Warnings`) | `"""` im Inhalt |
| `r"""..."""` | kein Problem | bleibt erhalten | `"""` im Inhalt, Backslash am Ende |

- In den Aufzeichnungen von thinking-core (624 Skripte mit längerem Text) kamen `"""` und `'''` nie vor. Das waren aber vor allem Go-Aufgaben. Python-Dateien enthalten oft Docstrings.
- `ExtractScript` übersteht Codeblöcke im Text: Der Block endet erst dort, wo vollständiges Python steht.
- thinking-core erprobt für JavaScript Heredocs und Zeilenlisten. Damit sanken die Fehler bei neuen Dateien dort von 11 auf 2 bis 3 von 30. Ein Vergleich mit Python muss dagegen antreten, nicht gegen den alten Stand.

## Was fehlt

- Packs, die Funktionen im Runtime ablegen oder goja-Werte zurückgeben
- `writeFile`, `editFile`, `readFile`, `exec` und `grep`: Coding-Agenten nutzen sie am häufigsten
- ein Test mit schwereren Aufgaben und kleineren Modellen. Mit GLM 5.3 Flash löst Python in der echten Schleife [16 von 16 Datenaufgaben](bench/data/AGENT.md), JavaScript ebenso. Beim [Schreiben von Dateien](bench/write/RESULT.md) gab es keinen Vorteil für Python
