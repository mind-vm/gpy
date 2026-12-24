import math

units = sorted(e["units"] for e in usage(feature="export", from_day="2026-05-01", to_day="2026-05-31"))
show(events=len(units), p90_units=units[math.ceil(0.9 * len(units)) - 1])
