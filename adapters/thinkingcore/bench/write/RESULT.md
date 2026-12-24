# Ergebnis: JavaScript gegen Python beim Schreiben von Dateien

24.12.2026, GLM-5.3 Flash, 180 Aufgaben, 587.448 Tokens. Regeln und Aufgaben standen vorher fest, siehe [RULE.md](RULE.md).

**Entscheidung nach Regel: kein Unterschied** zwischen Python und `js-lines` (8 gegen 3 Fehler, die Grenze lag bei 6). Der Test spricht nicht für einen Wechsel.

| Variante | Fehler von 60 | laut | still beschädigt | richtig | zweiter Versuch hilft |
|---|---:|---:|---:|---:|---:|
| `js`, heutiger Prompt | 9 | 4 | 5 | 39 | 3 von 4 |
| `js-lines`, Zeilen-Array | **3** | 1 | 2 | **52** | 1 von 1 |
| `python`, `r"""` | 8 | 8 | **0** | 44 | 5 von 8 |

„Richtig“ und „Fehler“ ergeben nicht 60: In den übrigen Fällen hat das Modell nichts geschrieben oder eine verlangte Zeile abgewandelt. Solche Fälle zählen laut Regel nicht als Fehler (`js` 12, `js-lines` 5, `python` 8).

| Fehler nach Aufgabe | `js` | `js-lines` | `python` |
|---|---:|---:|---:|
| neue Dateien (30) | 5 | 2 | 7 |
| Änderungen (30) | 4 | 1 | 1 |
| mit dreifachen Anführungszeichen (18) | 2 | 0 | 5 |

## Woran Python scheiterte

Nachträglich sortiert, also nur ein Hinweis:

- **4 von 8:** Das Modell wollte die gerade geschriebene Python-Datei im selben Skript importieren oder mit `exec` ausprobieren. Das betrifft nur Python-Dateien.
- **2 von 8:** Anführungszeichen oder Backslash falsch gesetzt.
- **1 von 8:** eine Textstelle für `edit_file`, die zweimal vorkommt.
- **1 von 8:** `import note`, obwohl `note` eine globale Funktion ist.

Python hat keine Datei still beschädigt. Alle Fehler fielen vor oder während des Laufs auf.

## Grenzen

- ein Modell, kleine Dateien, nur das Schreiben. Ob Modelle insgesamt besseres Python als JavaScript schreiben, zeigt das nicht.
- Die Python-Fassung des Prompts ist neu und wurde nicht erprobt, die JavaScript-Fassung ist über viele Läufe gereift.
- Der naheliegende Satz „Geschriebene Dateien kannst du hier nicht importieren, führe sie mit `run` aus“ fehlt im Prompt. Er wurde nicht nachträglich ergänzt, weil das die Messung verfälscht hätte.

## Danach

`prompt-py-short.txt` ist eine kürzere Fassung mit den zwei fehlenden Hinweisen (geschriebene Dateien nicht importieren, eingebaute Funktionen nicht importieren). Sie nennt nur Funktionen, die es wirklich gibt. **Sie ist nicht gemessen.** Start: `python3 wtest.py 0,1,2 python-short`.
