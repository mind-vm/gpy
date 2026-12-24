from decimal import Decimal, ROUND_HALF_UP


def cents(x):
    return x.quantize(Decimal(1), ROUND_HALF_UP)


D = Decimal
r1, t1, r2, t2 = (D(P[k]) / 10000 for k in ("rate1", "repay1", "rate2", "repay2"))
balance = D(P["principal"])
pay, rate = cents(balance * (r1 + t1) / 12), r1
paid = n = 0
y, m = P["year"], P["month"]
while True:
    n += 1
    i = cents(balance * rate / 12)
    paid += i
    if n > P["grace"]:
        balance = max(D(0), balance + i - pay)
    if m == 12 and y > P["year"]:
        balance = max(D(0), balance - P["extra"])
    if n == P["years"] * 12:
        after, rate = balance, r2
        pay = cents(balance * (r2 + t2) / 12)
    if balance == 0:
        break
    y, m = (y + 1, 1) if m == 12 else (y, m + 1)
show(balance_cents=int(after), interest_cents=int(paid), months=n, paid_off=f"{y}-{m:02}")
