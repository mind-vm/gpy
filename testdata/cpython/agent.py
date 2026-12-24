"""Weekly report, the kind of script an agent writes."""
import json, re, random
from collections import defaultdict, Counter
from dataclasses import dataclass, asdict, field
from datetime import date, datetime, timedelta
from enum import Enum
from typing import Iterable, Optional
import statistics
import itertools

RAW = json.dumps([
    {"id": i, "title": f"Task {i}: fix #{i * 7}", "owner": ["anna", "ben", "cem"][i % 3], "due": str(date(2024, 5, 1) + timedelta(days=i * 3)),
     "hours": round(1.5 * (i % 5) + 0.25, 2), "status": "done" if i % 4 else "open", "tags": ["a", "b"][: i % 3]} for i in range(25)])

class Status(Enum):
    OPEN = "open"
    DONE = "done"

@dataclass
class Task:
    id: int
    title: str
    owner: str
    due: date
    hours: float
    status: Status
    tags: list[str] = field(default_factory=list)

    @classmethod
    def parse(cls, d: dict) -> "Task":
        return cls(d["id"], d["title"], d["owner"], date.fromisoformat(d["due"]), d["hours"], Status(d["status"]), d.get("tags", []))

    def late(self, today: date) -> bool:
        return self.status is Status.OPEN and self.due < today

    def ref(self) -> Optional[int]:
        m = re.search(r"#(\d+)", self.title)
        return int(m.group(1)) if m else None

def by_owner(tasks: Iterable[Task]) -> dict[str, list[Task]]:
    out = defaultdict(list)
    for t in tasks:
        out[t.owner].append(t)
    return dict(sorted(out.items()))

tasks = [Task.parse(d) for d in json.loads(RAW)]
today = date(2024, 6, 15)
print(f"{'Owner':<8}|{'Tasks':>6}|{'Hours':>8}|{'Late':>5}")
print("-" * 30)
for owner, ts in by_owner(tasks).items():
    print(f"{owner.title():<8}|{len(ts):>6}|{sum(t.hours for t in ts):>8.2f}|{sum(t.late(today) for t in ts):>5}")
hours = [t.hours for t in tasks]
print(statistics.mean(hours), statistics.median(hours), round(statistics.stdev(hours), 4), max(tasks, key=lambda t: (t.hours, t.id)).title)
print(Counter(tag for t in tasks for tag in t.tags).most_common(), [t.ref() for t in tasks[:4]])
for (y, w), g in itertools.groupby(tasks, key=lambda t: t.due.isocalendar()[:2]):
    ids = [t.id for t in g]
    if len(ids) > 2: print(y, w, ids)
late = sorted((t for t in tasks if t.late(today)), key=lambda t: t.due)
print(json.dumps([{**asdict(t), "due": t.due.isoformat(), "status": t.status.value} for t in late[:2]], indent=2, ensure_ascii=False))
print("\n".join(f"- [{'x' if t.status is Status.DONE else ' '}] {t.title:.12} ({t.due:%d.%m.%Y})" for t in tasks[:5]))
try:
    Task.parse({"id": 1})
except KeyError as e:
    print("missing", e)
matrix = [[1, 2, 3], [4, 5, 6]]
print([*zip(*matrix)], {k: [*v] for k, v in {"a": range(3)}.items()}, tasks[0] == Task.parse(json.loads(RAW)[0]), tasks[3])
