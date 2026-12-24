from decimal import *
import json, copy, datetime
class M(Decimal):
    def __add__(self, o): return M(super().__add__(o))
    def eur(self): return f"{self:.2f} EUR"
x = M("1.5") + 1
print(x, type(x).__name__, x.eur(), isinstance(x, Decimal), x == Decimal("2.5"), repr(x), M(2) * 3)
print(json.loads('{"a": 1.10}', parse_float=Decimal))
try: json.dumps(Decimal(1))
except TypeError as e: print(e)
for f in (lambda: Decimal(1) + 1.5, lambda: Decimal(1) < "a", lambda: datetime.date(2020, 1, 1) + 1, lambda: Decimal("x"), lambda: Decimal(1) / 0, lambda: Decimal(None)):
    try: f()
    except Exception as e: print(type(e).__name__, e, type(e).__mro__[1].__name__, isinstance(e, ArithmeticError))
print(copy.deepcopy([Decimal("1.0")]), hash(Decimal("1e999999")) == hash(Decimal("10e999998")), Decimal(7).__rsub__(10))
with localcontext(prec=5) as c:
    c.traps[Inexact] = True
    try: Decimal(1) / 3
    except Inexact as e: print("inexact", e.args)
print(getcontext(), sum([Decimal("1.10")] * 3), round(Decimal("2.675"), 2), f"{Decimal('1234567.891'):>15,.2f}|{Decimal('0.256'):.1%}")
print(sorted([Decimal("2"), Decimal("-1"), 1]), min(Decimal(3), 2), Decimal("3") in [1, 3], {Decimal(1): "a"}[1], "%s %.2f %d" % (Decimal("1.50"), Decimal("1.555"), Decimal("7.9")))
print(Decimal("1.1").as_tuple(), Decimal.from_float(0.1), Decimal(0.5), float(Decimal("0.1")), int(Decimal("-7.9")), -Decimal("0"), abs(Decimal("-1.20")), pow(Decimal(3), 4, 5), divmod(Decimal(7), 2))
