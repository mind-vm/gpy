const units = usage({ feature: "export", from_day: "2026-05-01", to_day: "2026-05-31" }).map((e) => e.units).sort((a, b) => a - b);
show({ events: units.length, p90_units: units[Math.ceil(0.9 * units.length) - 1] });
