from collections import deque

lots, gains = deque(), Counter()
for e in P["events"]:
    if e["kind"] == "buy":
        lots.append([e["n"], e["n"] * e["price"] + e["fee"]])
    elif e["kind"] == "split":
        for lot in lots:
            lot[0] *= e["n"]
    else:
        left, gain = e["n"], e["n"] * e["price"] - e["fee"]
        while left:
            lot = lots[0]
            take = min(left, lot[0])
            cost = (2 * lot[1] * take + lot[0]) // (2 * lot[0])
            lot[0] -= take
            lot[1] -= cost
            gain -= cost
            left -= take
            if not lot[0]:
                lots.popleft()
        gains[e["date"][:4]] += gain
tax = carry = 0
for year in range(2022, 2032):
    carry += gains[str(year)]
    if carry >= 0:
        tax += max(0, carry - 100000) * 26375 // 100000
        carry = 0
show(gain_cents=sum(gains.values()), tax_cents=tax, shares=sum(n for n, _ in lots), cost_cents=sum(c for _, c in lots))
