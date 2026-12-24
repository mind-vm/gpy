units = Counter()
for e in usage(from_day="2026-03-01", to_day="2026-03-31"):
    units[e["feature"]] += e["units"]
feature, n = units.most_common(1)[0]
show(feature=feature, units=n)
