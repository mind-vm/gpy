const paid = sumBy(invoices({ status: "paid" }), (i) => i.month, (i) => i.amount_cents);
const months = Object.keys(paid).sort();
let best = { increase_cents: -Infinity };
for (let i = 1; i < months.length; i++) {
  const inc = paid[months[i]] - paid[months[i - 1]];
  if (inc > best.increase_cents) best = { month: months[i], increase_cents: inc };
}
show(best);
