# Workflows für thinking-core in Python (Prototyp)

Die Workflow-Engine von [thinking-core](https://github.com/mind-vm/thinking-core) führt damit Workflows aus, die in Python geschrieben sind. **Bisher nur in der Simulation:** Veröffentlichen, Starten und Diagramme gibt es dort noch allein für JavaScript.

```python
from workflow import AgentError, WorkflowTimeout, agent, all_of, approve, correlate, signal, stage, when

def workflow(input):
    k = agent("klassifizieren", {"auftrag": input["auftrag"]})
    if when("über Limit", k["betrag"] > 10_000):
        if not approve("finance", k, ttl="2d"):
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
report, err := engine.Simulate(ctx, engine.Options{Languages: map[string]engine.Language{"python": python}, ...}, input)
```

## Wortschatz

| Python | Bedeutung |
|---|---|
| `agent(name, input, budget_micros=None)` | startet einen Agenten und wartet auf sein Ergebnis, sonst `AgentError` |
| `all_of([lambda: agent(...), ...], timeout=None)` | wartet auf alle, sonst `WorkflowTimeout` oder `AgentError` |
| `race([...], timeout=None)` | wartet auf den ersten: `{"index": ..., "value": ...}` |
| `approve(role, data=None, ttl=None)` | fragt eine Rolle, `False` bei Ablehnung oder Ablauf |
| `signal(name, timeout=None)` | wartet auf ein Signal, `None` nach Ablauf |
| `stage(name)`, `when(label, bedingung)` | benennt Abschnitt und Verzweigung für Bericht und Diagramm |
| `correlate(key)`, `continue_as_new(input)`, `version()` | wie in JavaScript |

Fristen sind Text (`"30d"`, `"12h"`, `"15m"`, `"10s"`, `"500ms"`) oder Millisekunden.

## So funktioniert es

- **Dieselbe Engine:** Der Wortschatz ist eine kleine Bibliothek in Python (`workflow.py`) über den Funktionen `wf.*` der Engine. Regeln, Freigaben, Wiederholung und Szenarien sehen dieselben Aufrufe wie bei JavaScript.
- **Warten:** Das Skript endet dort, wo es wartet, und läuft danach von vorn. Frühere Aufrufe werden aus dem Speicher beantwortet, Zufall und Uhr sind dieselben. `except` und `finally` bemerken davon nichts. Die Uhr geht nach dem Warten weiter.
- **Prüfung vor dem Lauf:** Namen des Wortschatzes dürfen weder umbenannt noch überschrieben noch weitergegeben werden. Agenten, Signale, Abschnitte und Verzweigungen brauchen einen ausgeschriebenen Namen. Dazu kommt die Typprüfung von gpy.

## Getestet

- **Beispiel Rechnungsfreigabe:** Die acht Szenarien von thinking-core laufen unverändert. Die Berichte sind bis auf Positionen und den Programmtext gleich.
- **Elf Szenarien der Engine**, unter anderem Freigabe, Fristen, `all_of`, `race`, Signale: ebenso.
- **Geschwindigkeit** (`go test -bench .`, M1 Max): Ein Lauf bis zum nächsten Warten dauert etwa 4 ms, in JavaScript etwa 1 ms.

## Noch offen

- **Positionen:** Berichte enthalten für Python keine Zeilen von Aufrufen und Verzweigungen. Diagramme und die Anzeige laufender Workflows brauchen sie.
- **Prüfung:** Wartende Aufrufe in Hilfsfunktionen sind noch erlaubt, ein Diagramm könnte sie nicht zeigen.
- **Mandanten:** Der Pool bekommt noch keinen Mandanten, `TenantConcurrent` und ähnliche Grenzen wirken also nicht.
- **Ganze Zahlen über 2^53** lehnen Funktionen der Engine ab, weil sie durch JavaScript gehen.
