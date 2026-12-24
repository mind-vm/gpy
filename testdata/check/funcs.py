def apply(f, *a, **k):
    return f(*a, **k)
def add(a, b=2, *, c=3):
    return a + b + c
print(apply(add, 1, c=5), add(*[1, 2]), add(**{"a": 1, "b": 2}))
ops = {"+": lambda a, b: a + b, "neg": lambda a: -a, "n": 3}
print(ops["+"](1, 2), ops["neg"](2), ops["n"] + 1)
def outer():
    count = 0
    def inc():
        nonlocal count
        count += 1
        return count
    return inc
i = outer(); i(); print(i())
def multi(flag):
    if flag:
        return 1, 2
    return None
a, b = multi(True)
print(a + b)
f = None
f = add
print(f(1))
print(max([(1, "a"), (2, "b")])[1].upper(), min({"a": 2}, key={"a": 2}.get).upper())
