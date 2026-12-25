from workflow import agent, all_of, stage

def workflow(input):
    stage("fan out")
    thinker, scorer = all_of([lambda: agent("thinker", "read it"), lambda: agent("scorer", "rate it")])
    stage("done")
    return {"thinker": thinker, "scorer": scorer}
