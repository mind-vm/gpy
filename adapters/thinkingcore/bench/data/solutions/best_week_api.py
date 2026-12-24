units = Counter()
for e in usage(feature="api"):
    units[date.fromisoformat(e["day"])] += e["units"]
best = None
first = date(2026, 1, 1)
while first <= date(2026, 6, 24):
    total = sum(units[first + timedelta(days=k)] for k in range(7))
    if best is None or total > best[1]:
        best = (first, total)
    first += timedelta(days=1)
show(first_day=str(best[0]), units=best[1])
