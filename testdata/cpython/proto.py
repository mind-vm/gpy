from typing import Protocol, runtime_checkable, Iterable, Iterator, Sized, Callable, Sequence, Mapping, Hashable
from abc import ABC, abstractmethod
@runtime_checkable
class Drawable(Protocol):
    def draw(self) -> str: ...
class Circle:
    def draw(self): return "o"
class Rock: pass
def render(d: Drawable) -> str: return d.draw()
print(render(Circle()), isinstance(Circle(), Drawable), isinstance(Rock(), Drawable), isinstance(5, Drawable))
class NotCheckable(Protocol):
    def f(self): ...
try: print(isinstance(Circle(), NotCheckable))
except TypeError as e: print("TypeError", e)
class HasName(Protocol):
    name: str
class Dog:
    def __init__(self): self.name = "rex"
print((lambda a: a.name)(Dog()))
class Seq:
    def __init__(self, n): self.n = n
    def __len__(self): return self.n
    def __getitem__(self, i):
        if i >= self.n: raise IndexError
        return i * i
    def __contains__(self, x): return x == 4
    def __reversed__(self): return iter([9])
    def __iter__(self): return (i for i in range(self.n))
    def __call__(self, *a): return a
    def __enter__(self): return self
    def __exit__(self, *a): print("exit", a[0]); return True
    def __hash__(self): return 1
    def __eq__(self, o): return self.n == o.n
    def __lt__(self, o): return self.n < o.n
    def __bool__(self): return False
    def __format__(self, s): return f"<{s}>"
    def __index__(self): return 2
s = Seq(4)
print(len(s), s[2], 4 in s, list(reversed(s)), list(s), s(1, 2), bool(s), f"{s:abc}", [5, 6, 7][s], {s: 1}[Seq(4)], sorted([Seq(3), Seq(1)])[0].n)
with s: raise ValueError
print(isinstance(s, Iterable), isinstance(s, Sized), isinstance(s, Callable), isinstance(s, Iterator), isinstance([], Sequence), isinstance({}, Mapping), isinstance([], Hashable), isinstance(s, Hashable))
class Shape(ABC):
    @abstractmethod
    def area(self): ...
try: Shape()
except TypeError as e: print(e)
class It:
    def __iter__(self): return self
    def __next__(self): raise StopIteration
print(isinstance(It(), Iterator), list(It()), issubclass(Circle, Drawable))
