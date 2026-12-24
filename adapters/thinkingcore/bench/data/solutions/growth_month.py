paid = Counter()
for i in invoices(status="paid"):
    paid[i["month"]] += i["amount_cents"]
months = sorted(paid)
grow, month = max((paid[b] - paid[a], b) for a, b in zip(months, months[1:]))
show(month=month, increase_cents=grow)
