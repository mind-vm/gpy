from collections import Counter, defaultdict
from datetime import date, timedelta
import json


def pages(fn, key, **kw):
    out, page = [], 1
    while True:
        r = fn(page=page, **kw)
        out += r[key]
        if page >= r["total_pages"]:
            return out
        page += 1


def customers(**kw):
    return pages(list_customers, "customers", **kw)


def invoices(**kw):
    return pages(list_invoices, "invoices", **kw)


def usage(**kw):
    return query_usage(**kw)["events"]


def show(**kw):
    print(json.dumps(kw))


