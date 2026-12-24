const div = (a, b) => Math.floor((2 * a + b) / (2 * b));
let balance = P.principal, rate = P.rate1, paid = 0, n = 0, after = 0;
let pay = div(balance * (P.rate1 + P.repay1), 120000);
let y = P.year, m = P.month;
for (;;) {
  n++;
  const i = div(balance * rate, 120000);
  paid += i;
  if (n > P.grace) balance = Math.max(0, balance + i - pay);
  if (m === 12 && y > P.year) balance = Math.max(0, balance - P.extra);
  if (n === P.years * 12) {
    after = balance;
    rate = P.rate2;
    pay = div(balance * (P.rate2 + P.repay2), 120000);
  }
  if (balance === 0) break;
  if (++m > 12) { m = 1; y++; }
}
show({ balance_cents: after, interest_cents: paid, months: n, paid_off: y + "-" + String(m).padStart(2, "0") });
