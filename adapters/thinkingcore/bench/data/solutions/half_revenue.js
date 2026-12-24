const list = ranked(sumBy(invoices({ status: "paid" }), (i) => i.customer_id, (i) => i.amount_cents));
const total = list.reduce((s, [, v]) => s + v, 0);
let running = 0, n = 0;
while (2 * running < total) running += list[n++][1];
show({ customers: n, top_id: list[0][0] });
