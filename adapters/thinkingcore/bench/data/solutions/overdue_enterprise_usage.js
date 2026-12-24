const ent = new Set(customers({ plan: "enterprise" }).map((c) => c.id));
const overdue = sumBy(invoices({ status: "overdue" }).filter((i) => ent.has(i.customer_id)), (i) => i.customer_id, () => 1);
const rows = usage({ from_day: "2026-01-01", to_day: "2026-03-31" }).filter((e) => overdue[e.customer_id]);
const [id, units] = ranked(sumBy(rows, (e) => e.customer_id, (e) => e.units))[0];
show({ id, units, overdue_invoices: overdue[id] });
