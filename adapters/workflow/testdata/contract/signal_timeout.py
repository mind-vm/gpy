from datetime import datetime
from workflow import signal

def workflow(input):
    start = datetime.now()
    p = signal("go", timeout="2h")
    return {"got": p, "waited": round((datetime.now() - start).total_seconds() * 1000)}
