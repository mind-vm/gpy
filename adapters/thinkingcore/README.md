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

## So funktioniert es

Das Skript läuft innerhalb einer Ausführung der thinking-core-Sandbox. Jeder Aufruf geht durch deren Gate, genau wie aus JavaScript: Validierung, Policy, Freigaben, `MaxCalls`, Replay und Events.

- **Anhalten:** Wartet ein Aufruf auf eine Freigabe, endet das Python-Skript sofort. `except` und `finally` laufen nicht mehr. Nach der Antwort startet dasselbe Skript neu, frühere Aufrufe kommen aus dem Replay-Cache. `Now` und `Seed` müssen dabei gleich bleiben.
- **Prüfung vor dem Lauf:** Falsche Namen, Argumente und Typen meldet gpy, bevor ein Aufruf stattfindet.
- **Signaturen von Hand:** Packs beschreiben sich in TypeScript. Für Python braucht jede Funktion eine Signatur, siehe `stores.go`.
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

- `state` zwischen Skripten und `answer()`, also die Einbindung in die Agentenschleife
- Packs, die Funktionen im Runtime ablegen oder goja-Werte zurückgeben
- `writeFile`, `editFile`, `readFile`, `exec` und `grep`: Coding-Agenten nutzen sie am häufigsten
- ein Vergleich ganzer Läufe mit echten Modellen. Beim Schreiben von Dateien zeigte ein [erster Test](bench/write/RESULT.md) keinen Vorteil für Python
