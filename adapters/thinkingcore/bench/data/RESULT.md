# Ergebnis: Fragen zu Daten

Gemessen am 24.12.2026 nach `RULE.md`: 192 Läufe, 865.028 Tokens, kein Lauf abgebrochen.

**Kein Unterschied.** Alle 96 Paare sind in beiden Sprachen richtig, auch die 8 neuen Aufgaben. Die Aufgaben sind für diese Modelle zu leicht. Der Test zeigt also nicht, ob eine Sprache bei schwereren Aufgaben oder kleineren Modellen hilft.

| | Sprache | richtig | Runden | Tokens je Lauf | fehlgeschlagene Skripte |
|---|---|---|---|---|---|
| alle | JavaScript | 96/96 | 2,8 | 4.252 | 0 von 175 |
| alle | Python | 96/96 | 3,1 | 4.758 | 7 von 204 |
| neue Aufgaben | JavaScript | 48/48 | 2,8 | 4.141 | 0 von 86 |
| neue Aufgaben | Python | 48/48 | 3,1 | 4.624 | 4 von 101 |
| deepseek-v4-flash-0731 | JavaScript | 32/32 | 3,0 | 5.437 | 0 von 66 |
| deepseek-v4-flash-0731 | Python | 32/32 | 3,0 | 5.504 | 1 von 66 |
| deepseek-v4.1-flash | JavaScript | 32/32 | 3,2 | 5.054 | 0 von 72 |
| deepseek-v4.1-flash | Python | 32/32 | 3,7 | 5.941 | 5 von 89 |
| glm-5.3-flash | JavaScript | 32/32 | 2,2 | 2.264 | 0 von 37 |
| glm-5.3-flash | Python | 32/32 | 2,5 | 2.828 | 1 von 49 |

## Beobachtungen, nicht Teil der Entscheidung

- Python brauchte im Mittel 12 % mehr Tokens, weil die Modelle mehr Runden machten. Der geschriebene Code war etwa gleich lang (836 gegen 884 Zeichen je Lauf).
- 6 der 7 fehlgeschlagenen Skripte benutzten eine Variable aus einem früheren Skript desselben Laufs. Die Modelle arbeiteten also wie in einem Notebook, obwohl der Prompt sagt, dass nur `state` erhalten bleibt. In JavaScript kam das nicht vor. Das siebte zog zwei Datumstexte voneinander ab.
- **Nachtrag:** gpy kann Variablen inzwischen erhalten (`Keep`). Alle 204 aufgezeichneten Skripte wurden damit ohne Modell wiederholt (`REPLAY=1 go test -run Replay -v ./bench/data`): Es scheitert nur noch 1 statt 7, die übrigen Ausgaben sind gleich. Ob die Modelle damit weniger Runden brauchen, ist nicht gemessen.
- In allen 7 Fällen kam das Modell danach trotzdem zur richtigen Antwort.
