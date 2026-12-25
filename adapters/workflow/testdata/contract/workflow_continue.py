from workflow import continue_as_new, stage

def workflow(input):
    stage("page")
    return continue_as_new({"page": input["page"] + 1})
