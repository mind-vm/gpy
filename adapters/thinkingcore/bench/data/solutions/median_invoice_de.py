from statistics import median_low

de = {c["id"] for c in customers(country="DE")}
rows = [i["amount_cents"] for i in invoices(status="paid") if i["customer_id"] in de]
show(invoice_count=len(rows), median_cents=median_low(rows))
