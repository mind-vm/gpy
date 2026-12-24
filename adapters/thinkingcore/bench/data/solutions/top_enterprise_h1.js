const ent = new Set(customers({ plan: "enterprise" }).map((c) => c.id));
const rows = invoices({ status: "paid" }).filter((i) => ent.has(i.customer_id) && i.month <= "2026-06");
show({ top: ranked(sumBy(rows, (i) => i.customer_id, (i) => i.amount_cents)).slice(0, 5).map(([id, paid_cents]) => ({ id, paid_cents })) });
