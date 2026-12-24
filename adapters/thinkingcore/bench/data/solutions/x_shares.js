let lots = [];
const gains = {};
for (const e of P.events) {
  if (e.kind === "buy") lots.push({ n: e.n, cost: e.n * e.price + e.fee });
  else if (e.kind === "split") lots.forEach((l) => { l.n *= e.n; });
  else {
    let left = e.n, gain = e.n * e.price - e.fee;
    while (left > 0) {
      const l = lots[0], take = Math.min(left, l.n);
      const cost = Math.floor((2 * l.cost * take + l.n) / (2 * l.n));
      l.n -= take; l.cost -= cost; gain -= cost; left -= take;
      if (l.n === 0) lots.shift();
    }
    const y = e.date.slice(0, 4);
    gains[y] = (gains[y] || 0) + gain;
  }
}
let tax = 0, carry = 0;
for (let y = 2022; y < 2032; y++) {
  carry += gains[y] || 0;
  if (carry >= 0) { tax += Math.floor((Math.max(0, carry - 100000) * 26375) / 100000); carry = 0; }
}
const sum = (f) => lots.reduce((s, l) => s + f(l), 0);
show({ gain_cents: Object.values(gains).reduce((a, b) => a + b, 0), tax_cents: tax, shares: sum((l) => l.n), cost_cents: sum((l) => l.cost) });
