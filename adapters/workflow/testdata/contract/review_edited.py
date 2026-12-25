from workflow import review, stage, when

def workflow(input):
    stage("draft")
    r = review("sales", {"to": input["to"], "body": "teh offer", "n": 5}, edit=["body", "n"], ttl="2d")
    if when("released", r["approved"]):
        return {"body": r["data"]["body"], "to": r["data"]["to"], "n": r["data"]["n"], "edited": r["edited"]}
    return {"released": False, "expired": r["expired"], "reason": r["reason"]}
