conf = None
def init():
    global conf
    conf = {"a": [1]}
init()
print(conf["a"][0], len(conf))
def outer():
    saved = None
    def set_it():
        nonlocal saved
        saved = (1, 2)
    set_it()
    return saved[1]
print(outer())
def make():
    global made
    made = 5
make()
print(made + 1)
class S:
    count = 0
    def __init__(self):
        S.count += 1
        self.items = []
        self.last = None
    def push(self, x):
        self.items.append(x)
        self.last = x
        return self
s = S().push("a").push(3)
print(s.items[0].upper(), s.last + 1, S.count)
print(s.items[-1] + 1)
