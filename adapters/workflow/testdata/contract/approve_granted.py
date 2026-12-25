from workflow import approve, stage, when

def workflow(input):
    stage("ask")
    ok = approve("finance", {"invoice": input["id"]}, ttl="2d")
    if when("finance said yes", ok):
        return {"ok": True}
    return {"ok": False}
