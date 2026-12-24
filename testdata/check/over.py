class V:
    def __init__(self, x): self.x = x
    def __add__(self, o): return V(self.x + (o.x if isinstance(o, V) else o))
    def __radd__(self, o): return self + o
    def __lt__(self, o): return self.x < o.x
    def __getitem__(self, i): return self.x
    def __iter__(self): return iter([self.x])
    def __len__(self): return 1
    def __call__(self): return self.x
    def __contains__(self, y): return y == self.x
print((V(1) + 2).x, (2 + V(1)).x, V(1) < V(2), V(3)[0], list(V(4)), len(V(1)), V(5)(), 5 in V(5), sum([V(1), V(2)]).x)
class D(dict):
    def __missing__(self, k): return k * 2
d = D(); print(d["a"] + "b"); d.extra = 1; print(d.extra)
