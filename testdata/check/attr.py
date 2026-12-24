class Handler:
    callback = None
    rows = None
    double = lambda self, x: x * 2
    def fire(self):
        return self.callback(3)
    def first(self):
        return self.rows[0]
def configure(h):
    h.callback = lambda v: v + 1
    h.rows = [7]
x = Handler()
configure(x)
print(x.fire(), x.first(), x.double(4))
