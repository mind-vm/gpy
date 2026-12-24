const flows = [];
for (let k = 1; k <= P.n; k++) flows.push(P.pay + (k % 12 === 0 ? P.premium : 0) + (k === P.n ? P.balloon : 0));
const value = (i) => flows.reduce((s, c, k) => s + c / Math.pow(1 + i, (k + 1) / 12), 0);
let lo = 0, hi = 1;
for (let j = 0; j < 100; j++) {
  const mid = (lo + hi) / 2;
  if (value(mid) > P.net) lo = mid; else hi = mid;
}
show({ rate_bp: Math.round(lo * 10000), cost_cents: flows.reduce((a, b) => a + b, 0) - P.net });
