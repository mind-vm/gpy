from workflow import agent, review, stage, when


def workflow(input):
    stage("einordnen")
    mail = agent("einordnen", {"betreff": input["betreff"], "text": input["text"]})
    if when("keine Reklamation", mail["art"] != "reklamation"):
        return {"status": "nicht zuständig", "art": mail["art"]}

    stage("erfassen")
    fall = create_complaint(input["von"], mail["zusammenfassung"], mail.get("bestellnummer"))

    stage("antworten")
    entwurf = agent("antwort", {"zusammenfassung": mail["zusammenfassung"], "fall": fall["id"]})
    r = review("kundenservice", {"an": input["von"], "mail": input["text"], "antwort": entwurf["text"]}, edit=["antwort"], ttl="2d")
    if when("nicht freigegeben", not r["approved"]):
        return {"status": "offen", "fall": fall["id"]}

    # Der Empfänger kommt aus dem Umschlag der Mail, nie aus ihrem Text.
    send_mail(input["von"], f"Re: {input['betreff']}", r["data"]["antwort"])
    return {"status": "beantwortet", "fall": fall["id"]}
