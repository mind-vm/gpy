const signed = customers().filter((c) => c.signup_date.startsWith("2025"));
const june = new Set(usage({ from_day: "2026-06-01", to_day: "2026-06-30" }).map((e) => e.customer_id));
const active = signed.filter((c) => june.has(c.id)).length;
show({ signed_up: signed.length, active, percent: Math.floor((100 * active) / signed.length) });
