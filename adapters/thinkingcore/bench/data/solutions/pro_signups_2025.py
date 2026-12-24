show(count=sum(c["signup_date"].startswith("2025") for c in customers(plan="pro")))
