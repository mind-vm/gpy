# Zeit bis zur Lösung

Festgelegt am 24.12.2026, vor dem ersten Ergebnis.

**Frage:** Kommt ein Modell mit Python oder mit JavaScript schneller zur richtigen Antwort?

- **Umfang:** `glm-5.3-flash`, die 16 Aufgaben, 3 Datensätze, beide Sprachen, also 48 Paare und 96 Läufe. Schleife und Prompts wie in `AGENT.md`.
- **Gemessen:** die Zeit vom Start des Laufs bis zur Antwort, dazu der Anteil des Wartens auf das Modell. Wiederholte Anfragen nach Fehlern des Anbieters zählen mit.
- **Reihenfolge:** Es laufen höchstens zwei Läufe gleichzeitig. Die beiden Sprachen einer Aufgabe starten direkt nacheinander, damit Schwankungen des Anbieters beide treffen.
- **Hartes Limit:** 600.000 Tokens.
- **Entscheidung:** Verglichen werden die Paare, die in beiden Sprachen richtig sind. Eine Sprache ist schneller, wenn sie in mindestens zwei Dritteln dieser Paare vorn liegt (bei 48 Paaren 32, das entspricht etwa p < 0,05). Sonst: kein Unterschied nachweisbar.

```
go run -modfile=/tmp/lang.mod -mod=mod -tags language ./bench/data -agent -models glm-5.3-flash -reps 3 -parallel 2 -limit 600000 -out bench/data/timing.jsonl
```

## Ergebnis (24.12.2026)

**Kein Unterschied nachweisbar.** Alle 96 Läufe sind richtig. Python war in 27 der 48 Paare schneller, JavaScript in 21; nötig wären 32. 382.494 Tokens, kein Lauf abgebrochen.

| | JavaScript | Python |
|---|---|---|
| Zeit bis zur Lösung, Median | 3,1 s | 3,3 s |
| Mittel | 3,5 s | 3,3 s |
| längster Lauf | 11,8 s | 7,1 s |
| davon nicht Warten auf das Modell, Mittel | 38 ms | 36 ms |
| Runden | 2,8 | 2,9 |
| geschriebene Tokens je Lauf | 461 | 295 |
| fehlgeschlagene Skripte | 1 von 125 | 3 von 114 |

- Rund 99 % der Zeit wartet der Lauf auf das Modell. Wie schnell der Interpreter rechnet, spielt bei diesen Aufgaben keine Rolle.
- Das Modell schreibt in Python rund ein Drittel weniger. Schneller wird es dadurch hier nicht: Eine Runde dauert in beiden Sprachen etwa 1,2 s.
- Kein Skript scheiterte an einer Variable aus einem früheren Skript.
- Ein Modell, ein Anbieter, ein Abend, leichte Aufgaben.
