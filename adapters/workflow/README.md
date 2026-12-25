# Workflows für thinking-core in Python (Prototyp)

Die Workflow-Engine von [thinking-core](https://github.com/mind-vm/thinking-core) führt damit Workflows aus, die in Python geschrieben sind: prüfen, veröffentlichen, starten, simulieren, als Ablaufbild mit Live-Stand zeigen vom Assistenten vorschlagen lassen und auf eine neue Version umziehen. **Nur für JavaScript:** Bearbeiten im Ablaufbild und Blueprint.

```python
from workflow import AgentError, WorkflowTimeout, agent, all_of, approve, correlate, signal, stage, when

def workflow(input):
    k = agent("klassifizieren", {"auftrag": input["auftrag"]})
    if when("über Limit", k["betrag"] > 10_000):
        ok = approve("finance", k, ttl="2d")
        if when("nicht freigegeben", not ok):
            return {"status": "abgelehnt"}
    stage("rechnung")
    rechnung = create_invoice(k)  # eine Funktion der Anwendung
    ...
```

Das ganze Beispiel steht in [testdata/rechnungsfreigabe/workflow.py](testdata/rechnungsfreigabe/workflow.py).

```go
python, err := workflow.New(workflow.Config{Funcs: []thinkingcore.Func{
    {Name: "createInvoice", Signature: "def create_invoice(rechnung: dict) -> dict"},
}})
e, err := engine.New(engine.Options{Languages: map[string]engine.Language{"python": python}, ...})
def, err := e.PutDefinition(ctx, tenant, engine.Definition{ID: "rechnung", Kind: engine.KindWorkflow, Language: "python", Code: code, ...})
```

Alle Prozesse, die Workflows veröffentlichen, simulieren oder ausführen, brauchen dieselben `Languages`. Ein Worker ohne Python lässt die Instanzen für die anderen liegen.

## Wortschatz

| Python | Bedeutung |
|---|---|
| `agent(name, input, budget_micros=None, timeout=None)` | startet einen Agenten und wartet auf sein Ergebnis, sonst `AgentError`. Ein Agent, dem die Runden ausgehen, wird nur pausiert: Ohne `timeout` wartet der Workflow, bis sich jemand kümmert, mit `timeout` kommt `WorkflowTimeout` |
| `all_of([lambda: agent(...), ...], timeout=None)` | wartet auf alle, sonst `WorkflowTimeout` oder `AgentError` |
| `race([...], timeout=None)` | wartet auf den ersten: `{"index": ..., "value": ...}` |
| `approve(role, data=None, ttl=None)` | fragt eine Rolle, `False` bei Ablehnung oder Ablauf |
| `review(role, data, edit=[...], confirm=[...], ttl=None)` | wie `approve`, aber die Person darf die Felder aus `edit` ändern. Ergebnis: `{"approved", "data", "edited", "expired", "withdrawn", "reason"}` |
| `remind=`, `then=`, `postpone=` bei `approve` und `review` | erinnern (`"1d"`), nach Ablauf die nächste Rolle fragen (`{"role": "lead", "ttl": "1d"}` oder eine Liste), wie lange man parken darf (`"14d"`, `0` verbietet es) |
| `signal(name, timeout=None)` | wartet auf ein Signal, `None` nach Ablauf |
| `stage(name)`, `when(label, bedingung)` | benennt Abschnitt und Verzweigung für Bericht und Diagramm |
| `correlate(key)`, `continue_as_new(input)`, `version()` | wie in JavaScript |

Fristen sind Text (`"30d"`, `"12h"`, `"15m"`, `"10s"`, `"500ms"`) oder Millisekunden.

## So funktioniert es

- **Dieselbe Engine:** Der Wortschatz ist eine kleine Bibliothek in Python (`workflow.py`) über den Funktionen `wf.*` der Engine. Regeln, Freigaben, Wiederholung und Szenarien sehen dieselben Aufrufe wie bei JavaScript.
- **Warten:** Das Skript endet dort, wo es wartet, und läuft danach von vorn. Frühere Aufrufe werden aus dem Speicher beantwortet, Zufall und Uhr sind dieselben. `except` und `finally` bemerken davon nichts. Die Uhr geht nach dem Warten weiter.
- **Prüfung vor dem Lauf:** Namen des Wortschatzes dürfen weder umbenannt noch überschrieben noch weitergegeben werden. Agenten, Signale, Abschnitte und Verzweigungen brauchen einen ausgeschriebenen Namen. Dazu kommt die Typprüfung von gpy.
- **Ablaufbild:** Es entsteht aus dem Syntaxbaum (`diagram.go`), mit denselben Kästen, Kennungen und Ausgängen wie für JavaScript. gpy meldet bei jedem Aufruf Zeile und Spalte, daher weiß die Engine, an welchem Kasten ein Lauf steht. Neben der Beschriftung, die der Autor schreibt, steht in `data.condition`, was der Code wirklich vergleicht (`k.betrag > GRENZE (1000)`), und in `data.args`, womit er eine Funktion aufruft (`an: input.von`).

## Was das Ablaufbild verlangt

Was ein Bild nicht zeigen könnte, lehnt schon die Prüfung ab, mit Zeile und Vorschlag:

- **Bedingungen:** `if` und `match` in `workflow()` schreiben `when("Text", bedingung)`. Hilfsfunktionen brauchen das nicht.
- **Abschnitte:** `stage(...)` steht als eigene Anweisung direkt in `workflow()`, nicht in `if` oder Schleifen.
- **Warten:** `agent`, `approve`, `signal`, `all_of` und `race` stehen in `workflow()` selbst, nicht in Hilfsfunktionen, nicht hinter `and`/`or` und nicht in einer Comprehension.
- **Zweige:** `all_of` und `race` bekommen eine ausgeschriebene Liste, `[lambda: agent(...), ...]`, oder einen Zweig je Element: `[lambda x=x: agent("a", x) for x in teile]`. Ohne `x=x` bekäme jeder Zweig das letzte Element, auch das meldet die Prüfung.
- **Neustart:** immer `return continue_as_new(...)`.
- **Funktionen der Anwendung** werden nicht außerhalb von `workflow()` aufgerufen.

## Der Assistent schreibt Python

Mit `Authoring: &engine.Authoring{Packs: ..., Language: "python"}` schreibt der Assistent von thinking-core neue Workflows in Python. Was er über die Sprache weiß, steht in [guide.txt](guide.txt), dazu kommen die Agenten, Funktionen und Rollen des Mandanten ([Beispiel](testdata/catalog.golden.txt)).

Die Engine prüft den Vorschlag wie jeden anderen: Szenarien, Kriterien, Abdeckung und **Gegenproben**. Das sind Kopien mit einem absichtlichen Fehler: Bedingung umgekehrt, Grenze um eins verschoben, Freigabe immer erteilt, Wirkung nach außen weggelassen. Merkt kein Szenario den Fehler, ist der Vorschlag blockiert.

Einen ganzen Durchlauf zeigt das Beispiel [Kundenmail](testdata/kundenmail): Mail einordnen, Reklamation erfassen, Antwort freigeben lassen, senden.

## Beispiel: tägliche Übersicht

[tagespost](testdata/tagespost/workflow.py) liest neue Mails, lässt jede von einem Agenten zusammenfassen und schickt eine Übersicht. Es zeigt drei Dinge, die man dabei leicht falsch macht:

- **Eine Mail scheitert oder hängt:** `try` und `timeout` um jeden einzelnen Aufruf. In einem gemeinsamen `all_of` ginge die ganze Übersicht verloren.
- **Mehr als 20 Mails:** Ein Lauf darf höchstens 20 Agenten starten. Der Rest geht mit `continue_as_new` in den nächsten Lauf.
- **Empfänger:** Steht eine Zieladresse auch in einer fremden Mail, wartet die Engine vor dem Senden auf eine Freigabe. Für Post an sich selbst gibt es deshalb eine Funktion ohne Empfänger, den kennt nur die Anwendung.

## Getestet

- **Beispiel Rechnungsfreigabe:** Die acht Szenarien von thinking-core laufen unverändert. Die Berichte sind bis auf Positionen und den Programmtext gleich, ebenso das Ablaufbild und die Kästen, durch die die Läufe gehen.
- **Elf Szenarien der Engine**, unter anderem Freigabe, Fristen, `all_of`, `race`, Signale: ebenso.
- **Vorschläge:** Für die Rechnungsfreigabe urteilt die Engine in beiden Sprachen gleich, auch wenn ein Szenario fehlt. Die Kundenmail geht von den Kriterien über einen blockierten Entwurf bis zur Veröffentlichung.
- **Echte Engine mit Postgres:** Das Beispiel läuft über Freigabe und Zahlung, jeweils mit einem neuen Worker dazwischen. Rechnung und Mail gibt es genau einmal, und der Live-Stand gleicht an jeder Station dem der JavaScript-Fassung.
- **Geschwindigkeit** (M1 Max): Ein Lauf bis zum nächsten Warten dauert in der Simulation rund 2,5 ms, in JavaScript rund 1 ms. Ein Worker merkt sich übersetzte Skripte. Mit 200 Workflows gleichzeitig auf der Engine war kein Unterschied messbar.

Der Test mit der Engine braucht Postgres:

```bash
docker run -d --name gpy-workflow-pg -e POSTGRES_PASSWORD=postgres -p 55432:5432 postgres:17
export WORKFLOW_TEST_DATABASE_URL='postgres://postgres:postgres@localhost:55432/postgres?sslmode=disable'
go test . && go test -run xxx -bench .
```

## Noch offen

- **Bearbeiten im Ablaufbild und Blueprint** gibt es nur für JavaScript.
- **Mandanten:** Der Pool bekommt noch keinen Mandanten, `TenantConcurrent` und ähnliche Grenzen wirken also nicht.
- **Ganze Zahlen über 2^53** lehnen Funktionen der Engine ab, weil sie durch JavaScript gehen.
