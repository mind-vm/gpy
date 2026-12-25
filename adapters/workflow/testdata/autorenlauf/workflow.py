"""Ein Assistent baut einen Workflow, ein zweiter schreibt die Szenarien, die
Engine prüft. Bestätigen und veröffentlichen muss ein Mensch, außerhalb dieses
Ablaufs."""
from workflow import agent, signal, stage, when

RUNDEN = 3


def workflow(input):
    stage("kriterien")
    fall = agent("autor", {"aufgabe": "kriterien", **input})

    stage("bestätigung")
    bestaetigt = signal("authoring.criteria", timeout="7d")
    if when("nicht bestätigt", bestaetigt is None):
        return {"status": "abgebrochen"}

    stage("szenarien")
    agent("szenarien", {"aufgabe": "erste"})

    stage("entwurf")
    befund = None
    for runde in range(RUNDEN):
        agent("autor", {"aufgabe": "vorschlag", "runde": runde + 1})
        befund = signal("authoring.checked", timeout="1h")
        if when("bereit", befund is not None and befund["status"] == "ready"):
            return {"status": "ready", "runden": runde + 1}
        if when("noch eine Runde", befund is not None and runde + 1 < RUNDEN):
            agent("szenarien", {"aufgabe": "lücken", "befunde": befund.get("blockers")})
    return {"status": "blocked", "runden": RUNDEN}
