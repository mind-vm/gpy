manager = {c["id"]: c["account_manager"] for c in customers()}
paid = Counter()
for i in invoices(status="paid", month="2026-03"):
    paid[manager[i["customer_id"]]] += i["amount_cents"]
name, cents = paid.most_common(1)[0]
show(account_manager=name, paid_cents=cents)
