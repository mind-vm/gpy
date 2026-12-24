const de = new Set(customers({ country: "DE" }).map((c) => c.id));
const rows = invoices({ status: "overdue" }).filter((i) => de.has(i.customer_id));
show({ invoice_count: rows.length, total_cents: rows.reduce((s, i) => s + i.amount_cents, 0) });
