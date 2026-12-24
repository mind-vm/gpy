const days = {};
for (const e of usage()) (days[e.customer_id] ||= new Set()).add(e.day);
let best = { days: 0 };
for (const id of Object.keys(days).sort()) {
  for (const first of [...days[id]].sort()) {
    if (days[id].has(addDays(first, -1))) continue;
    let n = 1;
    while (days[id].has(addDays(first, n))) n++;
    if (n > best.days) best = { id, days: n, first_day: first };
  }
}
show(best);
