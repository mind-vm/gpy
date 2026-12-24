package main

import (
	"slices"
	"sort"
	"time"

	"github.com/mind-vm/thinking-core/bench"
)

const format = "\n\nReply with the final answer as a JSON object of exactly this form, and nothing else: "

// moreTasks are ordinary analytics questions. The tasks of thinking-core only
// join, filter and sum, which small models already solve. Each answer is
// computed here from the data, and by the scripts in solutions.
func moreTasks(d *bench.Data) []bench.Task {
	paid := map[string]int{}    // customer
	byMonth := map[string]int{} // month
	var de []int
	total := 0
	for _, i := range d.Invoices {
		if i.Status != "paid" {
			continue
		}
		c, _ := d.Customer(i.CustomerID)
		paid[i.CustomerID] += i.AmountCents
		byMonth[i.Month] += i.AmountCents
		total += i.AmountCents
		if c.Country == "DE" {
			de = append(de, i.AmountCents)
		}
	}
	slices.Sort(de)

	weekdays := map[time.Weekday]int{}
	for _, c := range d.Customers {
		weekdays[day(c.SignupDate).Weekday()]++
	}
	best := time.Monday
	for i := range 7 {
		if w := time.Weekday((i + 1) % 7); weekdays[w] > weekdays[best] {
			best = w
		}
	}

	active := map[string]map[string]bool{}
	june := map[string]bool{}
	api := map[string]int{}
	var export []int
	for _, e := range d.Usage {
		if active[e.CustomerID] == nil {
			active[e.CustomerID] = map[string]bool{}
		}
		active[e.CustomerID][e.Day] = true
		if e.Day >= "2026-06-01" {
			june[e.CustomerID] = true
		}
		if e.Feature == "api" {
			api[e.Day] += e.Units
		}
		if e.Feature == "export" && e.Day[:7] == "2026-05" {
			export = append(export, e.Units)
		}
	}
	slices.Sort(export)
	streakID, streakDay, streak := "", "", 0
	for _, c := range d.Customers {
		for first := range active[c.ID] {
			n := 0
			for t := day(first); active[c.ID][t.Format(time.DateOnly)]; t = t.AddDate(0, 0, 1) {
				n++
			}
			if n > streak || n == streak && c.ID == streakID && first < streakDay {
				streakID, streakDay, streak = c.ID, first, n
			}
		}
	}

	months := keys(byMonth)
	growMonth, grow := "", 0
	for i := 1; i < len(months); i++ {
		if g := byMonth[months[i]] - byMonth[months[i-1]]; g > grow {
			growMonth, grow = months[i], g
		}
	}

	signed, kept := 0, 0
	for _, c := range d.Customers {
		if c.SignupDate[:4] == "2025" {
			signed++
			if june[c.ID] {
				kept++
			}
		}
	}

	winDay, winUnits := "", -1
	for t := day("2026-01-01"); !t.After(day("2026-06-24")); t = t.AddDate(0, 0, 1) {
		sum := 0
		for i := range 7 {
			sum += api[t.AddDate(0, 0, i).Format(time.DateOnly)]
		}
		if sum > winUnits {
			winDay, winUnits = t.Format(time.DateOnly), sum
		}
	}

	ids := keys(paid)
	sort.SliceStable(ids, func(i, j int) bool { return paid[ids[i]] > paid[ids[j]] })
	half, sum := 0, 0
	for sum*2 < total {
		sum += paid[ids[half]]
		half++
	}

	return []bench.Task{
		{ID: "median_invoice_de", Shape: "join, median",
			Prompt:   "What is the median amount of the paid invoices of customers based in Germany (DE)? If their number is even, take the lower of the two middle values." + format + `{"invoice_count": <integer>, "median_cents": <integer>}`,
			Expected: map[string]any{"invoice_count": len(de), "median_cents": de[(len(de)-1)/2]}},
		{ID: "signup_weekday", Shape: "dates, group-by, argmax",
			Prompt:   "On which day of the week did most customers sign up, counting all customers and all years? On a tie take the day that comes first in a week starting on Monday." + format + `{"weekday": "<English name>", "customers": <integer>}`,
			Expected: map[string]any{"weekday": best.String(), "customers": weekdays[best]}},
		{ID: "usage_streak", Shape: "dates, runs per group",
			Prompt:   "Which customer has the longest run of consecutive calendar days with at least one usage event of any feature on every day? Give the customer id, the length in days and the first day of the run. Break ties by customer id ascending, then by the earlier first day." + format + `{"id": "<customer id>", "days": <integer>, "first_day": "YYYY-MM-DD"}`,
			Expected: map[string]any{"id": streakID, "days": streak, "first_day": streakDay}},
		{ID: "growth_month", Shape: "group-by, difference to the previous row",
			Prompt:   "Sum the paid invoices of 2026 per month. Which month grew the most compared with the month before it, in cents, and by how much?" + format + `{"month": "YYYY-MM", "increase_cents": <integer>}`,
			Expected: map[string]any{"month": growMonth, "increase_cents": grow}},
		{ID: "p90_export", Shape: "filter, percentile",
			Prompt:   "Look at the single usage events of the feature export in May 2026. What is the 90th percentile of their units by the nearest-rank method: sorted ascending, the value at position ceil(0.9 * n), counting from 1?" + format + `{"events": <integer>, "p90_units": <integer>}`,
			Expected: map[string]any{"events": len(export), "p90_units": export[(9*len(export)+9)/10-1]}},
		{ID: "retention_2025", Shape: "cohort, join, share",
			Prompt:   "Of the customers who signed up during 2025, how many had at least one usage event in June 2026, and what share is that in whole percent, rounded down?" + format + `{"signed_up": <integer>, "active": <integer>, "percent": <integer>}`,
			Expected: map[string]any{"signed_up": signed, "active": kept, "percent": 100 * kept / signed}},
		{ID: "best_week_api", Shape: "rolling window over days",
			Prompt:   "Which 7 consecutive calendar days, all between 2026-01-01 and 2026-06-30, had the most usage units of the feature api across all customers? Give the first of the 7 days and the total. Take the earliest on a tie." + format + `{"first_day": "YYYY-MM-DD", "units": <integer>}`,
			Expected: map[string]any{"first_day": winDay, "units": winUnits}},
		{ID: "half_revenue", Shape: "group-by, sort, running total",
			Prompt:   "Sum the paid invoices of 2026 per customer. What is the smallest number of customers that together account for at least half of the total, and which customer paid the most?" + format + `{"customers": <integer>, "top_id": "<customer id>"}`,
			Expected: map[string]any{"customers": half, "top_id": ids[0]}},
	}
}

func allTasks(d *bench.Data) []bench.Task { return append(bench.Tasks(d), moreTasks(d)...) }

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func keys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
