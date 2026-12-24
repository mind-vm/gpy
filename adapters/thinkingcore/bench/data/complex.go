package main

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/mind-vm/thinking-core/bench"
)

// complexTask is a calculation of many steps with exact rules. Everything the
// model needs is in the prompt; params are the same numbers for the reference
// solutions.
type complexTask struct {
	bench.Task
	params map[string]any
}

const complexPrefix = "x_"

func complexTasks(rep int) []complexTask {
	r := rand.New(rand.NewPCG(uint64(rep), 77))
	return []complexTask{mortgage(r), effectiveRate(r), projectPlan(r), shares(r)}
}

// half divides non-negative numbers and rounds half up.
func half(a, b int) int { return (2*a + b) / (2 * b) }

func euros(cents int) string { return fmt.Sprintf("%d.%02d EUR", cents/100, cents%100) }
func percent(bp int) string  { return fmt.Sprintf("%d.%02d%%", bp/100, bp%100) }

func mortgage(r *rand.Rand) complexTask {
	principal := (300 + r.IntN(200)) * 1000 * 100
	rate1, repay1 := 310+r.IntN(90), 180+10*r.IntN(8)
	rate2, repay2 := rate1+45+r.IntN(80), 250+10*r.IntN(10)
	grace, years := 6+r.IntN(7), 8+r.IntN(5)
	extra := (30 + 5*r.IntN(6)) * 100 * 100
	startYear, startMonth := 2024, 2+r.IntN(9)

	balance, interest, months, fixed := principal, 0, 0, 0
	payment := half(principal*(rate1+repay1), 120000)
	rate := rate1
	y, m := startYear, startMonth
	for balance > 0 {
		if months == years*12 {
			fixed = balance
			rate = rate2
			payment = half(balance*(rate2+repay2), 120000)
		}
		months++
		i := half(balance*rate, 120000)
		interest += i
		if months > grace {
			balance -= min(payment-i, balance)
		}
		if m == 12 && y > startYear {
			balance -= min(extra, balance)
		}
		if balance > 0 {
			if m++; m > 12 {
				y, m = y+1, 1
			}
		}
	}
	first := time.Month(startMonth).String()
	return complexTask{bench.Task{ID: complexPrefix + "mortgage", Shape: "simulation, rounding", Prompt: fmt.Sprintf(`A mortgage of %s is paid out on 1 %s %d.
- Payments are due at the end of every month, the first at the end of %s %d.
- The interest of a month is the balance at its start times the annual rate divided by 12, rounded to the cent (half up).
- The rate is %s for the first %d years (%d payments), and %s after that.
- In the first %d months only the interest is paid.
- After that the monthly payment is the original loan times (%s + %s) divided by 12, rounded to the cent (half up). It covers the interest first, the rest reduces the balance.
- When the rate changes, the monthly payment is calculated anew once: the balance at that time times (%s + %s) divided by 12, rounded in the same way.
- At the end of every December, starting with December %d, an extra repayment of %s reduces the balance after the regular payment, also in the interest-only months.
- No payment is larger than what is still owed.

What is the balance after the first %d payments (with any extra repayment made by then), the total interest paid until the loan is paid off, the number of months until the balance is zero, and the month in which that happens?`,
		euros(principal), first, startYear, first, startYear, percent(rate1), years, years*12, percent(rate2), grace, percent(rate1), percent(repay1), percent(rate2), percent(repay2), startYear+1, euros(extra), years*12) +
		format + `{"balance_cents": <integer>, "interest_cents": <integer>, "months": <integer>, "paid_off": "YYYY-MM"}`,
		Expected: map[string]any{"balance_cents": fixed, "interest_cents": interest, "months": months, "paid_off": fmt.Sprintf("%d-%02d", y, m)}},
		map[string]any{"principal": principal, "rate1": rate1, "repay1": repay1, "rate2": rate2, "repay2": repay2, "grace": grace, "years": years, "extra": extra, "year": startYear, "month": startMonth}}
}

func effectiveRate(r *rand.Rand) complexTask {
	for {
		amount := (15 + r.IntN(30)) * 1000 * 100
		fee, account := (200+10*r.IntN(30))*100, 250+50*r.IntN(6)
		n, balloon := 36+6*r.IntN(5), amount/5
		pay := half((amount-balloon)*(100+n/6+r.IntN(5)), 100*n)
		value := func(i float64) float64 {
			v := 0.0
			for k := 1; k <= n; k++ {
				c := float64(pay + account)
				if k%12 == 0 {
					c += 4900
				}
				if k == n {
					c += float64(balloon)
				}
				v += c / math.Pow(1+i, float64(k)/12)
			}
			return v
		}
		net := float64(amount - fee)
		lo, hi := 0.0, 2.0
		for range 200 {
			if mid := (lo + hi) / 2; value(mid) > net {
				lo = mid
			} else {
				hi = mid
			}
		}
		bp := lo * 10000
		if math.Abs(bp-math.Floor(bp)-0.5) < 0.05 || bp < 200 { // no close calls
			continue
		}
		cost := n*(pay+account) + n/12*4900 + balloon - (amount - fee)
		return complexTask{bench.Task{ID: complexPrefix + "effective_rate", Shape: "root finding", Prompt: fmt.Sprintf(`A loan of %s is paid out minus a processing fee of %s. The borrower then pays at the end of each of the next %d months: an instalment of %s and an account fee of %s. An insurance premium of %s is added to every 12th payment (months 12, 24, ...). The last payment also contains a final instalment of %s.

The effective annual rate i is the rate at which the amount actually received equals the sum of all payments, each divided by (1 + i) to the power of (number of months / 12). What is i in basis points (1%% = 100 basis points), rounded to the nearest whole number, and how much more does the borrower pay in total than they received?`,
			euros(amount), euros(fee), n, euros(pay), euros(account), euros(4900), euros(balloon)) +
			format + `{"rate_bp": <integer>, "cost_cents": <integer>}`,
			Expected: map[string]any{"rate_bp": int(math.Round(bp)), "cost_cents": cost}},
			map[string]any{"net": amount - fee, "n": n, "pay": pay + account, "premium": 4900, "balloon": balloon}}
	}
}

func projectPlan(r *rand.Rand) complexTask {
	type job struct {
		ID, Team string
		Days     int
		After    []string
	}
	start := day("2026-03-02").AddDate(0, 0, 7*r.IntN(4))
	var jobs []job
	for i := range 14 {
		j := job{ID: fmt.Sprintf("T%02d", i+1), Team: string("AB"[r.IntN(2)]), Days: 1 + r.IntN(6), After: []string{}}
		for k := max(0, i-5); k < i; k++ {
			if r.IntN(10) < 3 {
				j.After = append(j.After, jobs[k].ID)
			}
		}
		jobs = append(jobs, j)
	}
	holidays := []string{"2026-04-03", "2026-04-06", "2026-05-01", "2026-05-14", "2026-05-25"}
	off := map[string]bool{}
	for _, h := range holidays {
		off[h] = true
	}
	finished, begun := map[string]time.Time{}, map[string]bool{}
	left := map[string]int{}
	now := map[string]string{}
	idle, last := 0, time.Time{}
	waiting := 0 // idle days since the last work
	for d := start; len(finished) < len(jobs); d = d.AddDate(0, 0, 1) {
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday || off[d.Format(time.DateOnly)] {
			continue
		}
		for _, team := range []string{"A", "B"} {
			if now[team] == "" {
				for _, j := range jobs {
					ready := j.Team == team && !begun[j.ID]
					for _, p := range j.After {
						f, ok := finished[p]
						ready = ready && ok && f.Before(d)
					}
					if ready {
						now[team], left[j.ID], begun[j.ID] = j.ID, j.Days, true
						break
					}
				}
			}
			if id := now[team]; id == "" {
				if team == "A" {
					waiting++
				}
			} else if left[id]--; left[id] == 0 {
				finished[id], now[team], last = d, "", d
			}
		}
		idle = waiting
	}
	latest := ""
	for _, j := range jobs { // the task that ends last, lowest id first
		if latest == "" && finished[j.ID].Equal(last) {
			latest = j.ID
		}
	}
	var lines []string
	for _, j := range jobs {
		after := "nothing"
		if len(j.After) > 0 {
			after = strings.Join(j.After, ", ")
		}
		lines = append(lines, fmt.Sprintf("%s: team %s, %d days, after %s", j.ID, j.Team, j.Days, after))
	}
	var list []any
	for _, j := range jobs {
		list = append(list, map[string]any{"id": j.ID, "team": j.Team, "days": j.Days, "after": j.After})
	}
	return complexTask{bench.Task{ID: complexPrefix + "project_plan", Shape: "scheduling, dates", Prompt: fmt.Sprintf(`Two teams, A and B, work through these tasks. The project starts on %s.

%s

- Work is done from Monday to Friday, but not on these holidays: %s.
- A team works on one task at a time and does not interrupt it. A task of n days takes n working days, the day it starts included.
- A task can start on the first working day after all tasks it depends on have ended.
- On every working day a team without a task starts the one with the lowest number among its tasks that can start on that day. If there is none, it is idle on that day.

On which date does the last task end, which task is that (the lowest number if several end on that date), and on how many working days from the start to that date, both included, is team A idle?`,
		start.Format(time.DateOnly), strings.Join(lines, "\n"), strings.Join(holidays, ", ")) +
		format + `{"end": "YYYY-MM-DD", "last_task": "<id>", "idle_days_a": <integer>}`,
		Expected: map[string]any{"end": last.Format(time.DateOnly), "last_task": latest, "idle_days_a": idle}},
		map[string]any{"start": start.Format(time.DateOnly), "jobs": list, "holidays": holidays}}
}

func shares(r *rand.Rand) complexTask {
	type lot struct{ n, cost int }
	var (
		lots   []lot
		events []any
		lines  []string
		gains  = map[int]int{}
	)
	held, price := 0, 8000+r.IntN(4000)
	d := day("2022-01-10").AddDate(0, 0, r.IntN(20))
	splitAt := 9 + r.IntN(5)
	for i := range 24 {
		price = max(1500, price*(82+r.IntN(37))/100)
		fee := 490 + 100*r.IntN(12)
		date := d.Format(time.DateOnly)
		switch {
		case i == splitAt:
			for k := range lots {
				lots[k].n *= 3
			}
			held *= 3
			price /= 3
			events = append(events, map[string]any{"date": date, "kind": "split", "n": 3})
			lines = append(lines, date+" split 1:3")
		case held < 60 || r.IntN(100) < 45 && i < 22:
			n := 20 + r.IntN(90)
			lots = append(lots, lot{n, n*price + fee})
			held += n
			events = append(events, map[string]any{"date": date, "kind": "buy", "n": n, "price": price, "fee": fee})
			lines = append(lines, fmt.Sprintf("%s buy %d at %s, fee %s", date, n, euros(price), euros(fee)))
		default:
			n := 10 + r.IntN(held-20)
			held -= n
			gain := n*price - fee
			for left := n; left > 0; {
				l := &lots[0]
				take := min(left, l.n)
				cost := half(l.cost*take, l.n)
				gain -= cost
				l.cost -= cost
				l.n -= take
				left -= take
				if l.n == 0 {
					lots = lots[1:]
				}
			}
			gains[d.Year()] += gain
			events = append(events, map[string]any{"date": date, "kind": "sell", "n": n, "price": price, "fee": fee})
			lines = append(lines, fmt.Sprintf("%s sell %d at %s, fee %s", date, n, euros(price), euros(fee)))
		}
		d = d.AddDate(0, 0, 25+r.IntN(50))
	}
	total, tax, loss, cost := 0, 0, 0, 0
	for y := 2022; y <= d.Year(); y++ {
		g := gains[y]
		total += g
		if g += loss; g < 0 {
			loss = g
			continue
		}
		loss = 0
		tax += max(0, g-100000) * 26375 / 100000
	}
	for _, l := range lots {
		cost += l.cost
	}
	return complexTask{bench.Task{ID: complexPrefix + "shares", Shape: "event log, FIFO, carry", Prompt: `These are all transactions in one share, in order:

` + strings.Join(lines, "\n") + `

- Shares are sold first in, first out. Every purchase is a lot whose cost is the number of shares times the price plus the fee.
- If a sale takes only a part of a lot, the cost of that part is the lot's remaining cost times the shares taken divided by the lot's remaining shares, rounded to the cent (half up). The rest of the cost stays with the lot.
- A split 1:3 triples the number of shares in every lot and leaves its cost as it is.
- The gain of a sale is the proceeds minus its fee minus the cost of the shares sold.
- Tax is calculated per calendar year, from the first to the last. A loss carried forward from earlier years is first set off against the gains of the year. If the result is negative, it is carried forward and no tax is due. Otherwise 1000.00 EUR of it are free, the rest is taxed at 26.375%, rounded down to the cent.

What is the sum of all gains and losses of the sales before tax, the total tax, the number of shares left and their remaining cost?` +
		format + `{"gain_cents": <integer>, "tax_cents": <integer>, "shares": <integer>, "cost_cents": <integer>}`,
		Expected: map[string]any{"gain_cents": total, "tax_cents": tax, "shares": held, "cost_cents": cost}},
		map[string]any{"events": events}}
}

// paramsJSON is used by the reference solutions.
func (t complexTask) paramsJSON() string {
	b, err := json.Marshal(t.params)
	if err != nil {
		panic(err)
	}
	return string(b)
}
