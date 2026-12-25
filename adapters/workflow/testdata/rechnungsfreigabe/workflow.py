from workflow import agent, all_of, approve, correlate, signal, stage, when, WorkflowTimeout, AgentError

LIMIT = 10_000


def workflow(input):
    k = agent("klassifizieren", {"auftrag": input["auftrag"]})
    stage("prüfung")
    if when("über Limit", k["betrag"] > LIMIT):
        ok = approve("finance", {"kunde": k["kunde"], "betrag": k["betrag"]}, ttl="2d")
        if when("nicht freigegeben", not ok):
            return {"status": "abgelehnt"}

    stage("rechnung")
    rechnung = create_invoice(k)
    correlate(rechnung["id"])
    text = f"Guten Tag, anbei die Rechnung {rechnung['id']}."
    try:
        [brief] = all_of([lambda: agent("anschreiben", {"kunde": k["kunde"], "rechnung": rechnung["id"]})], timeout="10m")
        text = brief["text"]
    except (WorkflowTimeout, AgentError):
        pass  # Der Standardtext bleibt stehen.

    stage("versand")
    notify(k["email"], f"Rechnung {rechnung['id']}", text)

    stage("zahlung")
    zahlung = signal("zahlungseingang", timeout=input.get("mahnfrist", "30d"))
    if when("bezahlt", zahlung):
        return {"status": "bezahlt", "rechnung": rechnung["id"]}
    notify(k["email"], f"Zahlungserinnerung {rechnung['id']}", f"Die Rechnung {rechnung['id']} ist noch offen.")
    return {"status": "erinnert", "rechnung": rechnung["id"]}
