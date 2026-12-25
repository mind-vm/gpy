"""Liest neue Mails und schickt eine Übersicht: was zu tun ist, was nur zur
Kenntnis ist und was nicht gelesen werden konnte."""
from workflow import AgentError, WorkflowTimeout, agent, all_of, continue_as_new, stage, when

BATCH = 20  # so viele Agenten darf ein Lauf starten


def section(title: str, lines: list) -> list:
    return [title] + [f"- {x}" for x in lines] + [""] if lines else []


def workflow(input):
    stage("holen")
    # Ein Folgelauf bekommt die übrigen Mails und das bisherige Ergebnis.
    state = input or {"mails": read_mails(), "todo": [], "info": [], "failed": []}
    todo, info, failed = state["todo"], state["info"], state["failed"]

    stage("lesen")
    for mail in state["mails"][:BATCH]:
        # Einzeln und mit Frist: Eine Mail, die scheitert, hält die anderen
        # nicht auf. In einem all_of für alle ginge die ganze Übersicht verloren.
        try:
            [r] = all_of([lambda mail=mail: agent("lesen", mail)], timeout="10m")
        except (AgentError, WorkflowTimeout):
            failed.append(mail["betreff"])
            continue
        (todo if r["handeln"] else info).append(r["zusammenfassung"])
    rest = state["mails"][BATCH:]
    if when("noch mehr Mails", rest):
        return continue_as_new({"mails": rest, "todo": todo, "info": info, "failed": failed})

    stage("übersicht")
    if when("nichts Neues", not (todo or info or failed)):
        return {"mails": 0}
    # Ohne Empfänger: Die Anwendung kennt ihn, der Ablauf kann ihn nicht ändern.
    send_digest("\n".join(section("Handeln", todo) + section("Zur Kenntnis", info) + section("Nicht gelesen", failed)))
    return {"mails": len(todo) + len(info) + len(failed)}
