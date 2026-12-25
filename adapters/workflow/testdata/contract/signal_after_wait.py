import time
from workflow import signal

def workflow(input):
    start = time.time()
    p = signal("go")
    return {"n": p["n"], "waited": round((time.time() - start) * 1000)}
