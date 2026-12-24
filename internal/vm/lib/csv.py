from io import StringIO
from _csv import Error, make_dialect, make_reader, make_writer
from _csv import QUOTE_MINIMAL, QUOTE_ALL, QUOTE_NONNUMERIC, QUOTE_NONE, QUOTE_STRINGS, QUOTE_NOTNULL

__version__ = '1.0'
_limit = 131072


class Dialect:
    delimiter = None
    quotechar = None
    escapechar = None
    doublequote = None
    skipinitialspace = None
    lineterminator = None
    quoting = None

    def __init__(self):
        try:
            make_dialect(self)
        except TypeError as e:
            raise Error(str(e)) from None


class excel(Dialect):
    delimiter = ','
    quotechar = '"'
    doublequote = True
    skipinitialspace = False
    lineterminator = '\r\n'
    quoting = QUOTE_MINIMAL


class excel_tab(excel):
    delimiter = '\t'


class unix_dialect(excel):
    lineterminator = '\n'
    quoting = QUOTE_ALL


_dialects = {'excel': make_dialect(excel), 'excel-tab': make_dialect(excel_tab), 'unix': make_dialect(unix_dialect)}


def register_dialect(name, dialect=None, **fmtparams):
    if not isinstance(name, str):
        raise TypeError('dialect name must be a string')
    _dialects[name] = make_dialect(_resolve(dialect), **fmtparams)


def unregister_dialect(name):
    if name not in _dialects:
        raise Error('unknown dialect')
    del _dialects[name]


def get_dialect(name):
    if name not in _dialects:
        raise Error('unknown dialect')
    return _dialects[name]


def list_dialects():
    return list(_dialects)


def field_size_limit(new=None):
    if new is not None and new != _limit:
        raise NotImplementedError('the field size limit cannot be changed')
    return _limit


def _resolve(dialect):
    return get_dialect(dialect) if isinstance(dialect, str) else dialect


def reader(iterable, /, dialect='excel', **fmtparams):
    return make_reader(iterable, _resolve(dialect), **fmtparams)


def writer(fileobj, /, dialect='excel', **fmtparams):
    return make_writer(fileobj, _resolve(dialect), **fmtparams)


def _names(names):
    if names is not None and iter(names) is names:
        return list(names)
    return names


class DictReader:
    def __init__(self, f, fieldnames=None, restkey=None, restval=None, dialect='excel', **fmtparams):
        self._fieldnames = _names(fieldnames)
        self.restkey = restkey
        self.restval = restval
        self.reader = reader(f, dialect, **fmtparams)
        self.dialect = dialect
        self.line_num = 0

    @property
    def fieldnames(self):
        if self._fieldnames is None:
            self._fieldnames = next(self.reader, None)
        self.line_num = self.reader.line_num
        return self._fieldnames

    @fieldnames.setter
    def fieldnames(self, value):
        self._fieldnames = value

    def __iter__(self):
        return self

    def __next__(self):
        names = self.fieldnames
        row = next(self.reader)
        while not row:  # blank lines are skipped
            row = next(self.reader)
        self.line_num = self.reader.line_num
        record = dict(zip(names, row))
        if len(row) > len(names):
            record[self.restkey] = row[len(names):]
        for name in names[len(row):]:
            record[name] = self.restval
        return record


class DictWriter:
    def __init__(self, f, fieldnames, restval='', extrasaction='raise', dialect='excel', **fmtparams):
        extrasaction = extrasaction.lower()
        if extrasaction not in ('raise', 'ignore'):
            raise ValueError(f"extrasaction ({extrasaction}) must be 'raise' or 'ignore'")
        self.fieldnames = _names(fieldnames)
        self.restval = restval
        self.extrasaction = extrasaction
        self.writer = writer(f, dialect, **fmtparams)

    def _row(self, record):
        if self.extrasaction == 'raise':
            extra = [name for name in record if name not in self.fieldnames]
            if extra:
                raise ValueError('dict contains fields not in fieldnames: ' + ', '.join(repr(name) for name in extra))
        return [record.get(name, self.restval) for name in self.fieldnames]

    def writeheader(self):
        return self.writer.writerow(self.fieldnames)

    def writerow(self, record):
        return self.writer.writerow(self._row(record))

    def writerows(self, records):
        return self.writer.writerows(map(self._row, records))


class Sniffer:
    preferred = [',', '\t', ';', ' ', ':', '|']

    def sniff(self, sample, delimiters=None):
        """Finds the delimiter that splits the lines into the same number of fields."""
        candidates = [c for c in self.preferred if delimiters is None or c in delimiters]
        candidates += [c for c in delimiters or '' if c not in candidates]
        quote = '"' if sample.count('"') >= sample.count("'") else "'"
        best, best_score = None, 0
        for delimiter in candidates:
            rows = [row for row in make_reader(StringIO(sample[:20000]), delimiter=delimiter, quotechar=quote) if row]
            if len(rows) > 1 and not sample.endswith('\n'):
                rows.pop()  # may be cut off
            if not rows or len(rows[0]) < 2:
                continue
            score = sum(len(row) == len(rows[0]) for row in rows) / len(rows)
            if score > best_score:
                best, best_score = delimiter, score
        if best is None or best_score < 0.8:
            raise Error('Could not determine delimiter')
        first = sample.split('\n', 1)[0]

        class dialect(excel):
            delimiter = best
            quotechar = quote
            skipinitialspace = first.count(best) == first.count(best + ' ')

        return dialect

    def has_header(self, sample):
        """Tells whether the first row looks different from the following ones."""
        rows = [row for row in reader(StringIO(sample), self.sniff(sample)) if row][:21]
        header, body = rows[0], [row for row in rows[1:] if len(row) == len(rows[0])]
        votes = 0
        for i, title in enumerate(header):
            values = [row[i] for row in body]
            if not values:
                continue
            if all(map(_number, values)):
                votes += -1 if _number(title) else 1
            elif len({len(v) for v in values}) == 1:
                votes += -1 if len(title) == len(values[0]) else 1
        return votes > 0


def _number(text):
    try:
        float(text)
        return True
    except ValueError:
        return False
