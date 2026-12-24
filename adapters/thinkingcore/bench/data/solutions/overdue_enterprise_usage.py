ent = {c["id"] for c in customers(plan="enterprise")}
overdue = Counter(i["customer_id"] for i in invoices(status="overdue") if i["customer_id"] in ent)
units = Counter()
for e in usage(from_day="2026-01-01", to_day="2026-03-31"):
    if e["customer_id"] in overdue:
        units[e["customer_id"]] += e["units"]
best = min(units, key=lambda k: (-units[k], k))
show(id=best, units=units[best], overdue_invoices=overdue[best])
