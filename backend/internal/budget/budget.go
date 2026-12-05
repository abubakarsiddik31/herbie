// Package budget is the pure logic behind per-user spend caps: resolving a
// user's effective limits, judging spend against them, and sizing the token
// ceiling a new run may consume. It does no I/O; callers feed it ledger
// totals and in-flight reservations.
package budget

import (
	"math"
	"time"
)

// Limits are effective caps after defaults are applied. Zero means
// unlimited for that dimension. Tokens are input+output; USD is micro-USD.
type Limits struct {
	DailyTokens     int64
	MonthlyTokens   int64
	DailyMicroUSD   int64
	MonthlyMicroUSD int64
}

// Unlimited reports whether no dimension is capped.
func (l Limits) Unlimited() bool {
	return l.DailyTokens <= 0 && l.MonthlyTokens <= 0 && l.DailyMicroUSD <= 0 && l.MonthlyMicroUSD <= 0
}

// Overrides are a user's stored caps: nil inherits the default, 0 is
// explicitly unlimited, a positive value is the cap.
type Overrides struct {
	DailyTokens     *int64
	MonthlyTokens   *int64
	DailyMicroUSD   *int64
	MonthlyMicroUSD *int64
}

// Resolve applies overrides on top of the defaults.
func Resolve(o Overrides, def Limits) Limits {
	pick := func(v *int64, d int64) int64 {
		if v == nil {
			return d
		}
		return *v
	}
	return Limits{
		DailyTokens:     pick(o.DailyTokens, def.DailyTokens),
		MonthlyTokens:   pick(o.MonthlyTokens, def.MonthlyTokens),
		DailyMicroUSD:   pick(o.DailyMicroUSD, def.DailyMicroUSD),
		MonthlyMicroUSD: pick(o.MonthlyMicroUSD, def.MonthlyMicroUSD),
	}
}

// Spend is ledger usage inside the current UTC day and month.
type Spend struct {
	DayTokens   int64
	MonthTokens int64
	DayMicros   int64
	MonthMicros int64
}

type Window string

const (
	Daily   Window = "daily"
	Monthly Window = "monthly"
)

type Metric string

const (
	Tokens Metric = "tokens"
	USD    Metric = "usd"
)

type State string

const (
	StateOK       State = "ok"
	StateWarn     State = "warn"
	StateExceeded State = "exceeded"
)

// Breach names the dimension that decided a verdict. Used is in the
// dimension's own unit (tokens or micro-USD).
type Breach struct {
	Window Window
	Metric Metric
	Limit  int64
	Used   int64
}

// Status is the verdict for a user's spend. Breach is set unless State is ok.
type Status struct {
	State  State
	Breach *Breach
}

// Windows returns the current UTC day and month starts and the instants they
// reset. Windows are half-open: [start, next).
func Windows(now time.Time) (dayStart, nextDay, monthStart, nextMonth time.Time) {
	u := now.UTC()
	dayStart = time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	nextDay = dayStart.AddDate(0, 0, 1)
	monthStart = time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
	nextMonth = monthStart.AddDate(0, 1, 0)
	return
}

// ResetsAt is when a breached window rolls over.
func ResetsAt(now time.Time, w Window) time.Time {
	_, nextDay, _, nextMonth := Windows(now)
	if w == Monthly {
		return nextMonth
	}
	return nextDay
}

type dim struct {
	window Window
	metric Metric
	limit  int64
	used   int64
}

func (l Limits) dims(s Spend) []dim {
	return []dim{
		{Daily, Tokens, l.DailyTokens, s.DayTokens},
		{Daily, USD, l.DailyMicroUSD, s.DayMicros},
		{Monthly, Tokens, l.MonthlyTokens, s.MonthTokens},
		{Monthly, USD, l.MonthlyMicroUSD, s.MonthMicros},
	}
}

// warnThreshold is ceil(limit*pct/100) without overflowing for any int64.
func warnThreshold(limit int64, pct int) int64 {
	q, r := limit/100, limit%100
	return q*int64(pct) + (r*int64(pct)+99)/100
}

// Evaluate judges spend against limits. A dimension blocks when used >=
// limit and warns when used reaches warnPct percent of it. When several
// dimensions block, the one that resets last is reported (that is when the
// user can run again); among warnings, the fullest wins.
func Evaluate(l Limits, s Spend, warnPct int) Status {
	var exceeded, warn *dim
	for _, d := range l.dims(s) {
		d := d
		if d.limit <= 0 {
			continue
		}
		switch {
		case d.used >= d.limit:
			if exceeded == nil || (d.window == Monthly && exceeded.window == Daily) {
				exceeded = &d
			}
		case warnPct > 0 && d.used >= warnThreshold(d.limit, warnPct):
			if warn == nil || float64(d.used)/float64(d.limit) > float64(warn.used)/float64(warn.limit) {
				warn = &d
			}
		}
	}
	switch {
	case exceeded != nil:
		return Status{StateExceeded, &Breach{exceeded.window, exceeded.metric, exceeded.limit, exceeded.used}}
	case warn != nil:
		return Status{StateWarn, &Breach{warn.window, warn.metric, warn.limit, warn.used}}
	}
	return Status{State: StateOK}
}

// Held is spend promised to in-flight runs that the ledger cannot see yet.
type Held struct {
	Tokens int64
	Micros int64
}

// Decision is the outcome of admitting one run.
type Decision struct {
	// Blocked is set when no headroom remains in some dimension.
	Blocked bool
	Breach  Breach
	// Ceiling is the most tokens the run may use; Limited is true when a
	// budget (not just the per-run hard stop) set it.
	Ceiling int64
	Limited bool
	// Reserve is what to hold against the user while the run is in flight.
	Reserve Held
}

// Admit decides whether a run may start and how many tokens it may spend.
// microsPerToken is the worst-case price of one token (USD per 1M tokens
// equals micro-USD per token); hardCap is the per-run token stop that always
// applies. Headroom per dimension is limit - used - held; a run is blocked
// when any dimension has none, otherwise its ceiling is the tightest
// headroom in tokens (USD headroom divided by the token price), capped at
// hardCap.
func Admit(l Limits, s Spend, held Held, microsPerToken float64, hardCap int64) Decision {
	ceiling := hardCap
	limited := false
	for _, d := range l.dims(s) {
		if d.limit <= 0 {
			continue
		}
		reserved := held.Tokens
		if d.metric == USD {
			reserved = held.Micros
		}
		headroom := d.limit - d.used - reserved
		if headroom <= 0 {
			return Decision{Blocked: true, Breach: Breach{d.window, d.metric, d.limit, d.used + reserved}}
		}
		cand := headroom
		if d.metric == USD {
			if microsPerToken <= 0 {
				continue
			}
			cand = int64(math.Floor(float64(headroom) / microsPerToken))
			if cand <= 0 {
				return Decision{Blocked: true, Breach: Breach{d.window, d.metric, d.limit, d.used + reserved}}
			}
		}
		if cand < ceiling {
			ceiling, limited = cand, true
		}
	}
	return Decision{
		Ceiling: ceiling,
		Limited: limited,
		Reserve: Held{Tokens: ceiling, Micros: int64(math.Ceil(float64(ceiling) * microsPerToken))},
	}
}
