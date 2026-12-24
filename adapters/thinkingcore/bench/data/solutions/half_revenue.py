paid = Counter()
for i in invoices(status="paid"):
    paid[i["customer_id"]] += i["amount_cents"]
total, running = sum(paid.values()), 0
for n, (cid, cents) in enumerate(paid.most_common(), 1):
    running += cents
    if 2 * running >= total:
        break
show(customers=n, top_id=paid.most_common(1)[0][0])
