import csv, io
data = 'name,qty,price\r\n"Smith, J.",3,1.50\r\nMüller,,2\r\n\r\n"multi\nline","4 ""x""",5\r\nlong,1,2,3,4\r\n'
r = csv.DictReader(io.StringIO(data))
print(r.fieldnames, r.line_num)
for row in r:
    print(r.line_num, row)
out = io.StringIO()
w = csv.DictWriter(out, fieldnames=['b', 'a'], extrasaction='ignore', delimiter=';')
print(w.writeheader(), w.writerow({'a': 1, 'b': 'x;y', 'c': 0}))
w.writerows([{'a': None}, {'b': 2.5}])
print(repr(out.getvalue()))
try:
    csv.DictWriter(out, ['a']).writerow({'z': 1})
except ValueError as e:
    print(e)
print(csv.list_dialects(), csv.reader([], 'excel-tab').dialect.delimiter == '\t')
for sample in ('a;b;c\n1;2;3\n4;5;6\n', 'a\tb\n1\t2\n', "x, y, z\n1, 2, 3\n4, 5, 6\n"):
    d = csv.Sniffer().sniff(sample)
    print(repr(d.delimiter), d.skipinitialspace, csv.Sniffer().has_header(sample), list(csv.reader(io.StringIO(sample), d)))
f = io.StringIO('eins\nzwei\ndrei')
print(f.readline(), f.tell(), f.read(3), list(f), f.read(), f.seek(0), f.readlines())
f.seek(2); print(f.write('ÄÖ'), f.getvalue(), f.seek(0, 2), f.truncate(4), f.getvalue())
with io.StringIO() as g:
    print('a', 1, sep='-', file=g)
    print(repr(g.getvalue()), g.closed)
print(g.closed)
try:
    g.write('x')
except ValueError as e:
    print(e)
