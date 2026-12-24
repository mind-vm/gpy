n = Counter(date.fromisoformat(c["signup_date"]).weekday() for c in customers())
best = min(n, key=lambda k: (-n[k], k))
names = ["Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"]
show(weekday=names[best], customers=n[best])
