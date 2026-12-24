ent = {c["id"] for c in customers(plan="enterprise")}
paid = Counter()
for i in invoices(status="paid"):
    if i["customer_id"] in ent and i["month"] <= "2026-06":
        paid[i["customer_id"]] += i["amount_cents"]
top = sorted(paid.items(), key=lambda kv: (-kv[1], kv[0]))[:5]
show(top=[{"id": k, "paid_cents": v} for k, v in top])
