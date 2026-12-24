const [feature, units] = ranked(sumBy(usage({ from_day: "2026-03-01", to_day: "2026-03-31" }), (e) => e.feature, (e) => e.units))[0];
show({ feature, units });
