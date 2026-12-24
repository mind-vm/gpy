signed = {c["id"] for c in customers() if c["signup_date"][:4] == "2025"}
active = signed & {e["customer_id"] for e in usage(from_day="2026-06-01", to_day="2026-06-30")}
show(signed_up=len(signed), active=len(active), percent=100 * len(active) // len(signed))
