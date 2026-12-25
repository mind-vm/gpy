from workflow import review, stage

def workflow(input):
    stage("reply")
    sender = read_inbox()
    r = review("sales", {"to": sender, "body": "teh reply"}, edit=["to", "body"])
    return mail_effect(r["data"]["to"])
