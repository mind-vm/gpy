import json, random, math, io, copy, contextlib
from contextlib import contextmanager, suppress, nullcontext, closing
from fractions import Fraction
from decimal import Decimal
from io import BytesIO, StringIO


def err(f, *a, **k):
    try:
        return repr(f(*a, **k))
    except Exception as e:
        return f"{type(e).__name__}: {e}"


# bytearray
b = bytearray(b"hello")
b.append(33)
b.extend(b" world")
b += b"!"
b[0] = 72
b[1:3] = b"EEL"
print(b, len(b), b[0], b[-1], b[2:5], type(b[2:5]).__name__)
del b[0]
del b[::2]
print(b, bytes(b), b == bytes(b), bytes(b) == b, b != b"x", b"E" in b, 69 in b)
b.insert(0, 65); b.insert(-1, 66); b.reverse()
print(b, b.pop(), b.pop(0), b)
b.remove(66)
print(b, b.upper(), type(b.upper()).__name__, b.find(b"l"), b.decode(), b.hex())
print(bytearray(3), bytearray([1, 2]), bytearray("ä", "utf-8"), bytearray.fromhex("0aff"), bytearray(b"ab") * 2, bytearray(b"a") + b"b", b"a" + bytearray(b"b"))
print(err(hash, bytearray()), "|", err(bytearray, "x"), "|", err(bytearray().pop), "|", err(bytearray(b"a").append, 256))
print(isinstance(bytearray(), bytes), bytearray(b"a,b").split(b","), sorted(bytearray(b"cab")), list(bytearray(b"ab")), bool(bytearray()))
c = bytearray(b"xy"); d = c; e = c.copy(); f = copy.copy(c); g = copy.deepcopy([c])
c.append(122); c *= 2
print(d, e, f, g, d is c, c > b"xy", int(bytearray(b"12")), bytes(bytearray(b"q")))
c.clear(); print(c, c or "empty")
c[::1] = b"abcd"; c[::2] = b"XY"; print(c)
print(int.from_bytes(bytearray(b"\x01\x00"), "big"), bytearray(b" a ").strip(), b"-".join([bytearray(b"a"), b"b"]))

# BytesIO
f = BytesIO(b"one\ntwo\nthree")
print(f.readline(), f.read(2), f.tell(), f.readlines(), f.read(), f.seek(0), list(f))
f.seek(0, 2); f.write(b"!"); f.seek(1); f.write(bytearray(b"NE")); print(f.getvalue(), f.seek(-2, 2), f.read(), f.truncate(3), f.getvalue())
with BytesIO() as g:
    g.seek(3); g.write(b"x"); g.writelines([b"1", b"2"]); print(g.getvalue(), g.readable(), g.closed)
print(g.closed, err(g.read), "|", err(BytesIO().write, "x"), "|", err(BytesIO().seek, -1))
print(BytesIO(b"abcdef").readline(3), BytesIO(b"a\nb\nc\n").readlines(3), io.SEEK_END)

# json with files
s = StringIO()
json.dump({"b": [1, None], "a": "ä"}, s, indent=2, sort_keys=True, ensure_ascii=False)
s.seek(0)
print(s.getvalue(), json.load(s), json.load(BytesIO(b'[1.5, "x"]')), json.loads(bytearray(b"[1]")), err(json.load, StringIO("{")))

# contextlib
@contextmanager
def tag(name, swallow=()):
    print("<" + name + ">")
    try:
        yield name.upper()
    except swallow as e:
        print("swallowed", type(e).__name__)
    finally:
        print("</" + name + ">")


with tag("a") as t, tag("b"):
    print(t)
with tag("c", ValueError):
    raise ValueError("x")
try:
    with tag("d"):
        raise KeyError("k")
except KeyError as e:
    print("got", e)


@tag("deco")
def work(x):
    return x + 1


print(work(1), work(2), work.__name__)
for bad in (lambda: (yield), lambda: iter(())):
    pass


@contextmanager
def twice():
    yield 1
    yield 2


@contextmanager
def never():
    if False:
        yield


@contextmanager
def other():
    try:
        yield
    except ValueError:
        raise TypeError("changed") from None


def use(cm, exc=None):
    with cm:
        if exc:
            raise exc
    return "done"


print(err(use, twice()), "|", err(use, never()), "|", err(use, other(), ValueError("v")), "|", err(use, twice(), ValueError("w")), "|", err(use, tag("s"), StopIteration("stop")))
with suppress(KeyError, IndexError):
    {}["x"]
    print("not reached")
print(err(use, suppress(KeyError), ValueError("through")))
with nullcontext(5) as n, closing(StringIO("z")) as z:
    print(n, z.read())
print(z.closed)

# fractions
F = Fraction
xs = [F(1, 3), F(-7, 2), F(0), F(5), F("3/4"), F("-1.25"), F("1e-3"), F(0.5), F(Decimal("0.1")), F(6, -4)]
print(*xs, sep=" ")
print(*map(repr, xs))
for a in xs:
    for o in (F(2, 3), 2, -3, 0.5):
        row = [err(lambda: a + o), err(lambda: o - a), err(lambda: a * o), err(lambda: a / o), err(lambda: o / a), err(lambda: a // o), err(lambda: a % o), err(lambda: a < o), err(lambda: o >= a), err(lambda: divmod(a, o))]
        print(*row)
    print(a ** 2, err(lambda: a ** -2), err(lambda: round(2 ** a, 9)), int(a), float(a), math.floor(a), math.ceil(a), round(a), round(a, 1), round(a, -1), math.trunc(a), bool(a), abs(a), -a, +a, hash(a) == hash(float(a)) or float(a) != a)
print(F(1, 2) == 0.5, F(2) == 2, 2 == F(2), {F(2): "x"}[2], {0.5: "y"}[F(1, 2)], F(1, 3) == 1 / 3, F(1, 2) == "x", F(1, 2) != F(2, 4))
print(F(3.141592653589793).limit_denominator(1000), F(1, 3).limit_denominator(2), F(0.1).limit_denominator(), F(-22, 7).limit_denominator(5))
print(sum([F(1, 10)] * 10), max(F(1, 3), F(2, 5)), sorted([F(1, 2), 0.3, 1, F(-1)]), F(8, 4).is_integer(), F(3, 6).as_integer_ratio())
print(err(F, 1, 0), "|", err(F, "a/b"), "|", err(F, "1/0"), "|", err(F, None), "|", err(F, 1.5, 2), "|", err(F, float("nan")), "|", err(lambda: F(1) + "x"), "|", err(lambda: F(1, 2) < "x"))
print(f"{F(1, 3)}", f"{F(1, 3):.4f}", f"{F(22, 7):.2e}", f"{F(1, 8):.1%}", F.from_float(0.25), F.from_decimal(Decimal("2.5")))

# random.Random
r1, r2, r3 = random.Random(42), random.Random(42), random.Random(7)
a = [r1.random(), r1.randint(1, 100), r1.choice("abc"), r1.sample(range(50), 3), r1.uniform(1, 2)]
b = [r2.random(), r2.randint(1, 100), r2.choice("abc"), r2.sample(range(50), 3), r2.uniform(1, 2)]
print(a == b, r3.random() == a[0], type(r1).__name__)
random.seed(1); x = random.random(); random.seed(1); random.Random(5).random(); print(random.random() == x)
r1.seed(3); r2.seed(3); l1, l2 = list(range(20)), list(range(20)); r1.shuffle(l1); r2.shuffle(l2); print(l1 == l2, sorted(l1) == list(range(20)))
try:
    raise BrokenPipeError("p")
except ConnectionError as e:
    print(type(e).__name__, isinstance(e, OSError), issubclass(FutureWarning, Warning))
