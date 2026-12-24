const names = ["Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"];
const n = [0, 0, 0, 0, 0, 0, 0];
for (const c of customers()) n[(new Date(c.signup_date + "T00:00:00Z").getUTCDay() + 6) % 7]++;
const best = n.indexOf(Math.max(...n));
show({ weekday: names[best], customers: n[best] });
