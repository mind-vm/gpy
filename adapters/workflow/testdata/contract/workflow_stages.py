import crm
from workflow import stage

def workflow(input):
    stage("lookup")
    k = crm.lookup(input["order"])
    stage("notify")
    r = mail_effect(k["email"])
    return {"customer": k["id"], "receipt": r["status"]}
