function pages(fn, key, opts) {
  const out = [];
  for (let page = 1; ; page++) {
    const r = fn({ ...opts, page });
    out.push(...r[key]);
    if (page >= r.total_pages) return out;
  }
}
const customers = (o) => pages(listCustomers, "customers", o);
const invoices = (o) => pages(listInvoices, "invoices", o);
const usage = (o) => queryUsage(o).events;
const show = (o) => log(JSON.stringify(o));
const sumBy = (rows, key, val) => {
  const m = {};
  for (const r of rows) m[key(r)] = (m[key(r)] || 0) + val(r);
  return m;
};
const ranked = (m) => Object.entries(m).sort((a, b) => b[1] - a[1] || (a[0] < b[0] ? -1 : 1));
const addDays = (d, n) => new Date(Date.parse(d + "T00:00:00Z") + n * 864e5).toISOString().slice(0, 10);

