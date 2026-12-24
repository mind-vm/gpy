# JavaScript gegen Python: Fragen zu Daten

Festgelegt am 24.12.2026, vor dem ersten Ergebnis.

**Frage:** Lösen Modelle Datenaufgaben mit Python häufiger richtig als mit JavaScript?

- **Modelle:** `glm-5.3-flash`, `deepseek-v4-flash-0731`, `deepseek-v4.1-flash`. Geplant waren drei kleinere Modelle. Sie sind im Abo nicht enthalten, deshalb wurde die Auswahl vor dem ersten Ergebnis geändert.
- **Aufgaben:** die 8 aus `thinking-core/bench` und 8 neue (`tasks.go`): Median, Wochentag, längste Serie, Veränderung zum Vormonat, Perzentil, Kohorte, gleitendes Fenster, laufende Summe.
- **Umfang:** 16 Aufgaben × 3 Modelle × 2 Datensätze, also 96 Paare und 192 Läufe.
- **Gleich in beiden Varianten:** Schleife, Daten, Funktionen, `state`, Zeitlimit je Skript (30 s), gekürzte Ausgabe (16 KB), höchstens 12 Runden und 6 Minuten je Lauf. Nur die Sprache, die Schreibweise der Funktionen und die dazu passenden Hinweise unterscheiden sich.
- **Hartes Limit:** 950.000 Tokens. Danach zählen nur vollständige Paare. Zuerst läuft der erste Datensatz mit allen Aufgaben und Modellen.
- **Richtig** ist ein Lauf, wenn die Antwort genau stimmt. Keine Antwort nach 12 Runden oder 6 Minuten ist falsch. Bricht der Anbieter ab, wird der Lauf wiederholt und nur sein Verbrauch zählt.
- **Entscheidung** über alle Paare:
  - Python allein richtig in mindestens 10 Paaren mehr als JavaScript allein: Python lohnt sich für Datenaufgaben.
  - Umgekehrt: Python wird dafür verworfen.
  - Dazwischen: kein Unterschied.
- Die Prompts werden während des Tests nicht geändert. Runden, Tokens, fehlgeschlagene Skripte und die Werte je Modell werden gezeigt, ändern die Entscheidung aber nicht.

## Einschränkungen

- Die 8 neuen Aufgaben hat der Autor von gpy ausgesucht. Sie sind übliche Auswertungen, könnten aber Python bevorzugen, weil es `statistics` und `datetime` mitbringt. Die Werte für alte und neue Aufgaben stehen deshalb getrennt.
- Die JavaScript-Variante ist nicht der Prompt von thinking-core, sondern ein gleich kurzer mit direkten Funktionen. Der Test vergleicht die Sprachen, nicht die Produkte.
- Größere Modelle lösen die 8 alten Aufgaben schon zu 97 bis 99 Prozent. Lösen beide Sprachen fast alles, sagt „kein Unterschied“ wenig aus, vor allem nichts über kleinere Modelle.
- Mit 96 Paaren fällt nur ein Unterschied ab etwa 10 Prozentpunkten auf.

## Ausführen

Aus `adapters/thinkingcore`, mit `MELIOUS_API_KEY` in der Umgebung:

```
go test ./bench/data        # ohne Modell: alle Aufgaben sind in beiden Sprachen lösbar
go run ./bench/data         # der Test; ein zweiter Aufruf setzt ihn fort
go run ./bench/data -show   # nur die Ergebnisse
```
