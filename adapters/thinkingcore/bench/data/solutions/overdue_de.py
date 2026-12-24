de = {c["id"] for c in customers(country="DE")}
rows = [i["amount_cents"] for i in invoices(status="overdue") if i["customer_id"] in de]
show(invoice_count=len(rows), total_cents=sum(rows))
