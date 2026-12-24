# Verzwickte Aufgaben

Festgelegt am 24.12.2026, vor dem ersten Ergebnis.

**Frage:** Lösen Modelle Aufgaben mit vielen abhängigen Schritten und genauen Regeln mit Python oder JavaScript besser?

- **Aufgaben** (`complex.go`), alle Angaben stehen im Text:
  - Hypothek mit tilgungsfreier Zeit, Sondertilgung und neuem Zins
  - Effektivzins eines Kredits mit Gebühren und Schlussrate
  - Projektplan mit zwei Teams, Abhängigkeiten und Feiertagen
  - Aktienverkäufe nach FIFO mit Split, Verlustvortrag und Steuer
- **Richtige Werte:** drei unabhängige Programme in Go, Python und JavaScript kommen bei 40 Varianten je Aufgabe auf dieselben Zahlen.
- **Umfang:** `glm-5.3-flash` und `deepseek-v4.1-flash`, 4 Aufgaben × 3 Varianten × 2 Sprachen, also 24 Paare und 48 Läufe in der Schleife von thinking-core.
- **Hartes Limit:** 500.000 Tokens. Höchstens 12 Runden und 6 Minuten je Lauf.
- **Entscheidung:** Eine Sprache ist besser, wenn sie in mindestens 6 Paaren mehr allein richtig liegt. Sonst: kein Unterschied. Zeit, Tokens und fehlgeschlagene Skripte werden gezeigt.
- **Einschränkung:** Geldbeträge sind in Cent gefragt, damit JavaScript ohne Dezimalzahlen keinen Nachteil hat.

```
go run -modfile=/tmp/lang.mod -mod=mod -tags language ./bench/data -agent -complex -models glm-5.3-flash,deepseek-v4.1-flash -reps 3 -parallel 4 -limit 500000 -out bench/data/complex.jsonl
```
