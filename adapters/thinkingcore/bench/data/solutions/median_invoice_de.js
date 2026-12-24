const de = new Set(customers({ country: "DE" }).map((c) => c.id));
const rows = invoices({ status: "paid" }).filter((i) => de.has(i.customer_id)).map((i) => i.amount_cents).sort((a, b) => a - b);
show({ invoice_count: rows.length, median_cents: rows[Math.floor((rows.length - 1) / 2)] });
