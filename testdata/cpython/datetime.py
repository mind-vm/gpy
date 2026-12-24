from datetime import *
from zoneinfo import ZoneInfo
import statistics as st, textwrap, heapq, bisect, hashlib, base64, html
d = date(2024, 2, 29); print(d, repr(d), d + timedelta(days=366), d.strftime("%A %d %B %Y %j %U %W"), d.isocalendar(), d.weekday())
t = datetime(2024, 3, 31, 1, 30, tzinfo=ZoneInfo("Europe/Berlin")); print(t, t.astimezone(timezone.utc), repr(t), (t + timedelta(hours=2)).isoformat())
print(datetime.strptime("2024-05-01 13:45:10.25 +0200", "%Y-%m-%d %H:%M:%S.%f %z"), datetime.fromisoformat("2024-01-02T03:04:05Z"))
print(timedelta(days=-1, seconds=5), repr(timedelta(hours=1.5)), timedelta(hours=5)/2, timedelta(1)//timedelta(hours=7), -timedelta(1), abs(timedelta(-2)), timedelta(days=3)*1.5)
print(datetime(2024,1,1) - datetime(2023,1,1), date(2024,1,1) < date(2024,1,2), f"{datetime(2024,1,2,15):%H:%M %p}", datetime(2024,1,1).timestamp() if 0 else "")
print(st.mean([1,2,3,4]), st.stdev([1.5,2.5,4]), st.median([1,3,2,4]), st.quantiles([1,2,3,4,5]), st.pvariance([1,2,3]))
print(textwrap.fill("The quick brown fox jumps over the lazy dog and well-known runs", 20), textwrap.dedent("  a\n    b\n  c"), textwrap.shorten("Hello  world foo bar", 15))
h = [5,1,4]; heapq.heapify(h); heapq.heappush(h, 0); print(heapq.heappop(h), h, heapq.nlargest(2, [3,1,2]), list(heapq.merge([1,4],[2,3])), bisect.bisect([1,2,3], 2))
print(hashlib.sha256(b"x").hexdigest(), base64.b64encode(b"hi"), html.escape("<a href='x'>"))
for bad in ["2024-13-01", "x"]:
    try: date.fromisoformat(bad)
    except ValueError as e: print(e)
