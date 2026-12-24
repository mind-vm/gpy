free = {c["id"] for c in customers(plan="free")}
units = Counter()
for e in usage(feature="api", from_day="2026-04-01", to_day="2026-06-30"):
    if e["customer_id"] in free:
        units[e["customer_id"]] += e["units"]
top = sorted(units.items(), key=lambda kv: (-kv[1], kv[0]))[:3]
show(top=[{"id": k, "units": v} for k, v in top])
