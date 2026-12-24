# Probe mit der echten Agentenschleife

Festgelegt am 24.12.2026, vor dem ersten Ergebnis.

**Frage:** Kommt ein echtes Modell in der Schleife von thinking-core mit Python, dem neuen Prompt und den erhaltenen Variablen zurecht?

- **Umfang:** `glm-5.3-flash`, die 16 Aufgaben aus `RULE.md`, Datensatz 1, je einmal in JavaScript und Python, also 32 Läufe.
- **Schleife:** `agentloop` vom Branch `feat/language`, Skript als Tool-Aufruf, höchstens 12 Runden und 6 Minuten. JavaScript nutzt den Prompt von thinking-core, Python den des Adapters.
- **Hartes Limit:** 300.000 Tokens.
- **Bestanden**, wenn Python mindestens 15 der 16 Aufgaben löst und kein Skript an einer Variable aus einem früheren Skript scheitert.
- **Kein Sprachvergleich:** 16 Paare sind dafür zu wenige. Runden, Tokens und fehlgeschlagene Skripte werden nur gezeigt.

```
go test -modfile=/tmp/lang.mod -mod=mod -tags language ./bench/data    # ohne Modell, lang.mod siehe ../../README.md
go run -modfile=/tmp/lang.mod -mod=mod -tags language ./bench/data -agent -models glm-5.3-flash -reps 1 -limit 300000 -out bench/data/agent.jsonl
```
