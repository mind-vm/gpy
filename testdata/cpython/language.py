from dataclasses import dataclass, field
from collections import Counter, defaultdict, deque
from enum import Enum
import math, itertools, functools

def fib(n): return n if n < 2 else fib(n-1) + fib(n-2)
print(fib(20), 2**100, 7//-2, -7%3, 1e16, 0.1+0.2, round(2.5), f"{3.14159:.2f} {42:>6} {1234567:,}")

@dataclass(order=True)
class P:
    x: int
    y: int = 2
    tags: list = field(default_factory=list)
p = P(1); q = P(1, 3)
print(p, p < q, p == P(1))

class Color(Enum):
    RED = 1
    BLUE = 2
print(Color.RED, list(Color), Color(2).name, Color["RED"].value)

class A:
    def __init__(self, v): self.v = v
    @property
    def double(self): return self.v * 2
    def __add__(self, o): return A(self.v + o.v)
    def __repr__(self): return f"A({self.v!r})"
class B(A):
    def __init__(self, v):
        super().__init__(v)
        self.w = v
    @classmethod
    def make(cls): return cls(9)
print(A(1) + A(2), B(3).double, B.make().w)

def gen(n):
    try:
        for i in range(n):
            x = yield i
            if x: print("got", x)
    finally:
        print("closed")
g = gen(3); next(g); g.send("hi"); g.close()
def d():
    r = yield from gen(2)
    yield "end"
print(list(d()))
try:
    {}["a"]
except (ValueError, KeyError) as e:
    print(repr(e), e)
finally:
    print("fin")
print({k: v for k, v in zip("abc", range(3))}, [x*y for x in range(3) for y in range(2) if x], {1,2} | {3})
match {"type": "circle", "r": 3, "z": [1,2,3]}:
    case {"type": "circle", "r": r, "z": [a, *rest]} if r > 1:
        print("circle", r, a, rest)
a, *b, c = range(5); print(a, b, c)
print(Counter("hello").most_common(2), deque([1,2,3], maxlen=2))
dd = defaultdict(list); dd["a"].append(1); print(dd)
print(sorted(["b","A","c"], key=str.lower, reverse=True), " x ".strip(), "a,b".split(","), "%05.1f|%s" % (3.14159, "x"))
fs = [lambda i=i: i for i in range(3)]; print([f() for f in fs])
def outer():
    n = 0
    def inc():
        nonlocal n
        n += 1
        return n
    return inc
i = outer(); i(); print(i())
@functools.lru_cache(maxsize=None)
def f(n): return 1 if n < 2 else f(n-1) + f(n-2)
print(f(90), f.cache_info())
for k, grp in itertools.groupby([1,1,2,3,3]): print(k, list(grp), end=" ")
print()
print(math.factorial(20), math.sqrt(2), list(itertools.permutations([1,2,3], 2)))
