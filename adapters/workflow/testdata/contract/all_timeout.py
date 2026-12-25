from workflow import WorkflowTimeout, agent, all_of

def workflow(input):
    try:
        all_of([lambda: agent("quick", "x"), lambda: agent("slow", "y")], timeout="1h")
        return "finished in time"
    except WorkflowTimeout as e:
        return type(e).__name__
