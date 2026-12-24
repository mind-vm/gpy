days = defaultdict(set)
for e in usage():
    days[e["customer_id"]].add(date.fromisoformat(e["day"]))
runs = []
for cid, seen in days.items():
    for first in seen:
        if first - timedelta(days=1) not in seen:
            n = 1
            while first + timedelta(days=n) in seen:
                n += 1
            runs.append((-n, cid, first.isoformat()))
n, cid, first = min(runs)
show(id=cid, days=-n, first_day=first)
