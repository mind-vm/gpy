from workflow import AgentError, agent, stage

def workflow(input):
    caught = None
    try:
        agent("thinker", "try this")
    except AgentError as e:
        caught = str(e)
    stage("after")
    return {"caught": caught}
