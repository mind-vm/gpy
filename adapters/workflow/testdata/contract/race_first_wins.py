from workflow import agent, race

def workflow(input):
    return race([lambda: agent("primary", "go"), lambda: agent("backup", "go")])
