const manager = Object.fromEntries(customers().map((c) => [c.id, c.account_manager]));
const [name, cents] = ranked(sumBy(invoices({ status: "paid", month: "2026-03" }), (i) => manager[i.customer_id], (i) => i.amount_cents))[0];
show({ account_manager: name, paid_cents: cents });
