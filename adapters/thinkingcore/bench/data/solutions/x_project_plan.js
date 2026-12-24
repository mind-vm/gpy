const off = new Set(P.holidays);
const end = {}, started = new Set(), busy = {};
let idle = 0, last = "";
for (let day = P.start; Object.keys(end).length < P.jobs.length; day = addDays(day, 1)) {
  const w = new Date(day + "T00:00:00Z").getUTCDay();
  if (w === 0 || w === 6 || off.has(day)) continue;
  for (const team of ["A", "B"]) {
    if (!busy[team]) {
      const job = P.jobs.find((j) => j.team === team && !started.has(j.id) && j.after.every((p) => end[p] && end[p] < day));
      if (job) { started.add(job.id); busy[team] = { id: job.id, left: job.days }; }
    }
    if (!busy[team]) { if (team === "A") idle++; continue; }
    if (--busy[team].left === 0) { end[busy[team].id] = last = day; busy[team] = null; }
  }
}
show({ end: last, last_task: Object.keys(end).filter((i) => end[i] === last).sort()[0], idle_days_a: idle });
