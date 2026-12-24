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
