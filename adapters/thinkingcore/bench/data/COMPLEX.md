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

## Ergebnis (24.12.2026)

**Kein Unterschied.** Von 21 vollständigen Paaren löste nur Python 2 und nur JavaScript 1. Das Limit beendete den Test nach 44 von 48 Läufen, 478.029 Tokens.

| | JavaScript | Python |
|---|---|---|
| richtig | 19 von 22 | 20 von 22 |
| Hypothek | 3 von 6 | 5 von 6 |
| Effektivzins | 6 von 6 | 5 von 6 |
| Projektplan | 5 von 5 | 6 von 6 |
| Aktien | 5 von 5 | 4 von 4 |
| Zeit, Median | 7,1 s | 7,6 s |
| Runden | 2,8 | 3,4 |
| Tokens je Lauf | 8.732 | 10.081 |
| fehlgeschlagene Skripte | 4 von 51 | 9 von 56 |

- **Falsche Antworten:** Alle fünf sind Denkfehler der Modelle, zum Beispiel ein Jahreszins, der noch einmal aufgezinst wurde, oder eine Rate, die jeden Monat neu berechnet wurde.
- **gpy rechnet wie CPython:** Alle 47 fehlerfreien Python-Skripte liefen zum Vergleich auch in CPython. Eine Ausgabe wich ab, in der letzten Stelle einer Potenz.
- **4 der 9 fehlgeschlagenen Python-Skripte lagen an gpy:** Die Prüfung kannte `ROUND_FLOOR` und `ROUND_DOWN` aus `decimal` nicht. Das kostete jeweils eine Runde und ist inzwischen behoben. Tokens, Runden und Zeit von Python sind hier also etwas zu hoch.
- **Vorher gefunden:** Schon die Referenzlösungen zeigten, dass die Prüfung gemischte Werte in Dicts für Fehler hielt. Das wurde vor dem Test behoben.
