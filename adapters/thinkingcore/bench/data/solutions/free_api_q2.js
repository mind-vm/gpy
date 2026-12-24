const free = new Set(customers({ plan: "free" }).map((c) => c.id));
const rows = usage({ feature: "api", from_day: "2026-04-01", to_day: "2026-06-30" }).filter((e) => free.has(e.customer_id));
show({ top: ranked(sumBy(rows, (e) => e.customer_id, (e) => e.units)).slice(0, 3).map(([id, units]) => ({ id, units })) });
