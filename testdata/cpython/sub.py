import json, copy
from collections import namedtuple, defaultdict, Counter
class Config(dict):
    def __init__(self, *a, **k):
        super().__init__(*a, **k); self.log = []
    def __setitem__(self, k, v):
        self.log.append(k); super().__setitem__(k.lower(), v)
    def __getattr__(self, n):
        try: return self[n]
        except KeyError: raise AttributeError(n)
c = Config(a=1); c["B"] = 2
print(c, len(c), c.a, c.b, c.log, "b" in c, c == {"a": 1, "b": 2}, isinstance(c, dict), type(c).__name__, sorted(c), json.dumps(c), {**c, "z": 0}, dict(c), c.get("q", 5))
class D(dict):
    def __missing__(self, k): self[k] = k * 2; return self[k]
d = D(); print(d["x"], d, list(d.items()), d.pop("x"), bool(d))
class Stack(list):
    def push(self, x): self.append(x)
    def peek(self): return self[-1]
s = Stack([1, 2]); s.push(3); print(s, s.peek(), len(s), s[0:2], s + [9], [0] + s, s == [1, 2, 3], [1, 2, 3] == s, s.pop(), sum(s), [*s], s.index(2))
s2 = copy.deepcopy(s); s2.push(7); print(s, s2, type(s2).__name__, max(s2), s2 > s)
class Name(str):
    def shout(self): return self.upper() + "!"
n = Name("bob"); print(n, n.shout(), n + "x", n == "bob", {n: 1}["bob"], {"bob": 2}[n], f"{n:>5}|", len(n), n[0], "-".join([n, n]), repr(n), n.replace("b", "c"))
class Money(int):
    def __str__(self): return f"{int(self) / 100:.2f}"
    def __add__(self, o): return Money(int(self) + int(o))
print(Money(250) + 50, Money(5) * 2, Money(3) > 2, [10, 20, 30][Money(1)], hash(Money(7)) == hash(7), sum([Money(1), Money(2)], Money(0)))
class P(namedtuple("P", "x y")):
    def norm(self): return (self.x ** 2 + self.y ** 2) ** 0.5
p = P(3, 4); print(p.norm(), p, p._replace(x=0), p[0], *p, p == (3, 4))
class T(tuple):
    def __new__(cls, *a): return super().__new__(cls, a)
print(T(1, 2), len(T(1)), T(1, 2)[1])
class Tags(set):
    def add(self, x): super().add(x.lower())
t = Tags(); t.add("A"); t.add("a"); print(t, "a" in t, sorted(t | {"b"}), isinstance(t, set))
class DD(defaultdict): pass
dd = DD(list); dd["k"].append(1); print(dd["k"], len(dd))
match c:
    case {"a": v, **rest}: print(v, rest)
try:
    class Bad(dict, list): pass
except TypeError as e: print(e)
