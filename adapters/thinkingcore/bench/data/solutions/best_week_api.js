const units = sumBy(usage({ feature: "api" }), (e) => e.day, (e) => e.units);
let best = { units: -1 };
for (let first = "2026-01-01"; first <= "2026-06-24"; first = addDays(first, 1)) {
  let total = 0;
  for (let k = 0; k < 7; k++) total += units[addDays(first, k)] || 0;
  if (total > best.units) best = { first_day: first, units: total };
}
show(best);
