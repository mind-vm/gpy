data = {"a": 1}
v = data.get("b")
if not v:
    v = [1]
print(v[0])
cur = None
out = []
for w in "a b c".split():
    if cur is None:
        cur = [w]
        continue
    cur.append(w)
out.append(cur)
print(out, len(cur))
x = 5 if out else None
print(x + 1)
start = end = None
for i in range(5):
    if i == 1: start = i
    if i == 3: end = i
print(end - start)
import re
m = re.search(r"(\d+)", "ab 12")
print(int(m.group(1)) + 1)
