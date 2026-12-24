def f(x: float) -> float:
    total: int = 0
    total = total + x
    return total
def g(items: list[int]) -> str:
    items = ",".join(str(i) for i in items)
    return items
def h(d: str) -> int:
    if d == "a":
        return 1
    elif d == "b":
        return 2
    else:
        raise ValueError(d)
def k(n: int) -> int:
    while True:
        n += 1
        if n > 5:
            return n
def m(xs: list = None, name: str = None):
    xs = xs or []
    return len(xs), name
print(f(1.5), g([1, 2]), h("a"), k(1), m())
