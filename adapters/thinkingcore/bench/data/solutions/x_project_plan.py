day = date.fromisoformat(P["start"])
off = {date.fromisoformat(h) for h in P["holidays"]}
todo = {j["id"]: j for j in P["jobs"]}
end, busy, idle = {}, {"A": None, "B": None}, 0
while len(end) < len(P["jobs"]):
    if day.weekday() < 5 and day not in off:
        for team in "AB":
            if busy[team] is None:
                ready = [i for i, j in todo.items() if j["team"] == team and all(p in end and end[p] < day for p in j["after"])]
                if ready:
                    job = todo.pop(min(ready))
                    busy[team] = [job["id"], job["days"]]
            if busy[team] is None:
                idle += team == "A"
            else:
                busy[team][1] -= 1
                if busy[team][1] == 0:
                    end[busy[team][0]] = day
                    busy[team] = None
    day += timedelta(days=1)
last = max(end.values())
show(end=str(last), last_task=min(i for i, d in end.items() if d == last), idle_days_a=idle)
