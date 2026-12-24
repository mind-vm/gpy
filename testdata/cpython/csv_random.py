import csv, io
bad = 0
out = []
class RNG:  # same numbers everywhere
    def __init__(self, s): self.s = s
    def next(self, n):
        self.s = (self.s * 1103515245 + 12345) % 2**31
        return (self.s >> 8) % n
r = RNG(7)
def text():
    return ''.join('ab, ";\\\n\r\t1é'[r.next(12)] for _ in range(r.next(6)))
for i in range(700):
    kw = {}
    if r.next(3) == 0: kw['delimiter'] = ';\t '[r.next(3)]
    if r.next(3) == 0: kw['quoting'] = r.next(6)
    if r.next(3) == 0: kw['escapechar'] = '\\'
    if r.next(4) == 0: kw['doublequote'] = False
    if r.next(4) == 0: kw['skipinitialspace'] = True
    if r.next(5) == 0: kw['strict'] = True
    if r.next(5) == 0: kw['lineterminator'] = '\n'
    f = io.StringIO()
    try:
        w = csv.writer(f, **kw)
        for _ in range(r.next(3)):
            w.writerow([[text(), 1, 2.5, None, True][min(r.next(8), 4) if r.next(2) else 0] for _ in range(r.next(4))])
        s = f.getvalue()
    except (csv.Error, ValueError, TypeError) as e:
        s = type(e).__name__ + str(e)
    t = ''.join(text() + '\n' for _ in range(r.next(3))) if r.next(2) else s
    try:
        rd = csv.reader(io.StringIO(t), **kw)
        rows = list(rd)
        rows.append(rd.line_num)
    except (csv.Error, ValueError, TypeError) as e:
        rows = type(e).__name__ + str(e)
    print(i, sorted(kw.items()), ascii(s), ascii(t), ascii(rows))
