# JavaScript gegen Python: Dateien schreiben

Festgelegt am 24.12.2026, vor dem ersten Ergebnis.

- **Modell:** GLM-5.3 Flash. **Hartes Limit:** 950.000 Tokens für den ganzen Test.
- **Varianten:** `js` (heutiger Prompt von thinking-core), `js-lines` (`writeFile` nimmt ein Array von Zeilen, dort bisher eine der besten Lösungen), `python` (gleiche Funktionen, Hinweis auf `r"""` in der Beschreibung von `write_file`).
- **Aufgaben:** 10 neue Dateien und 10 Änderungen, je 3 Wiederholungen, also 60 je Variante und 180 insgesamt. 6 der 20 Aufgaben betreffen Python-Dateien, 5 davon sind neu und enthalten dreifache Anführungszeichen und `\n`.
- **Fehler:** Der erste Versuch wird abgelehnt oder wirft (laut), oder die Datei ist beschädigt (still). Nach einem lauten Fehler gibt es einen zweiten Versuch, der getrennt gezählt wird.
- **Entscheidung:** Verglichen werden `python` und `js-lines` über alle 60 Aufgaben.
  - Python hat mindestens 6 Fehler weniger: Python lohnt sich, als Nächstes folgen ganze Läufe.
  - Python hat mindestens 6 Fehler mehr: Python wird für das Schreiben von Dateien verworfen.
  - Dazwischen: kein Unterschied. Der Test spricht dann nicht für einen Wechsel.
- Die Aufgaben mit `"""` werden zusätzlich einzeln ausgewiesen, ändern die Entscheidung aber nicht.
