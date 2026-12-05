package budget

import (
	"testing"
	"time"
)

func p(v int64) *int64 { return &v }

func TestResolveNullZeroAndDefault(t *testing.T) {
	def := Limits{DailyTokens: 100, MonthlyTokens: 1000, DailyMicroUSD: 5, MonthlyMicroUSD: 50}
	got := Resolve(Overrides{DailyTokens: nil, MonthlyTokens: p(0), DailyMicroUSD: p(7)}, def)
	want := Limits{DailyTokens: 100, MonthlyTokens: 0, DailyMicroUSD: 7, MonthlyMicroUSD: 50}
	if got != want {
		t.Fatalf("Resolve = %+v, want %+v", got, want)
	}
	if !Resolve(Overrides{DailyTokens: p(0), MonthlyTokens: p(0), DailyMicroUSD: p(0), MonthlyMicroUSD: p(0)}, def).Unlimited() {
		t.Fatal("explicit zeros must override non-zero defaults to unlimited")
	}
	if !Resolve(Overrides{}, Limits{}).Unlimited() {
		t.Fatal("zero default with no override is unlimited")
	}
}

func TestEvaluateBoundaries(t *testing.T) {
	l := Limits{DailyTokens: 100}
	cases := []struct {
		used int64
		want State
	}{
		{0, StateOK},
		{79, StateOK},
		{80, StateWarn},
		{99, StateWarn},
		{100, StateExceeded},
		{101, StateExceeded},
	}
	for _, c := range cases {
		got := Evaluate(l, Spend{DayTokens: c.used}, 80)
		if got.State != c.want {
			t.Errorf("used=%d: state %s, want %s", c.used, got.State, c.want)
		}
		if (got.State == StateOK) != (got.Breach == nil) {
			t.Errorf("used=%d: breach presence mismatch: %+v", c.used, got)
		}
	}
}

func TestEvaluateLimitMinusOneAndPlusOne(t *testing.T) {
	l := Limits{MonthlyMicroUSD: 1000}
	if s := Evaluate(l, Spend{MonthMicros: 999}, 100); s.State != StateOK {
		t.Fatalf("limit-1 with a 100%% threshold = %s, want ok", s.State)
	}
	if s := Evaluate(l, Spend{MonthMicros: 999}, 80); s.State != StateWarn {
		t.Fatalf("limit-1 = %s, want warn", s.State)
	}
	if s := Evaluate(l, Spend{MonthMicros: 1000}, 100); s.State != StateExceeded {
		t.Fatalf("limit = %s, want exceeded", s.State)
	}
	if s := Evaluate(l, Spend{MonthMicros: 1001}, 100); s.State != StateExceeded {
		t.Fatalf("limit+1 = %s, want exceeded", s.State)
	}
}

func TestEvaluateWarnThresholdRoundsUp(t *testing.T) {
	// 80% of 7 is 5.6, so 5 is below the threshold and 6 is at it.
	l := Limits{DailyTokens: 7}
	if s := Evaluate(l, Spend{DayTokens: 5}, 80); s.State != StateOK {
		t.Fatalf("5/7 = %s, want ok", s.State)
	}
	if s := Evaluate(l, Spend{DayTokens: 6}, 80); s.State != StateWarn {
		t.Fatalf("6/7 = %s, want warn", s.State)
	}
}

func TestEvaluateHugeLimitsDoNotOverflow(t *testing.T) {
	const max = int64(9_223_372_036_854_775_807)
	l := Limits{DailyTokens: max}
	if s := Evaluate(l, Spend{DayTokens: max - 1}, 80); s.State != StateWarn {
		t.Fatalf("near-max = %s, want warn", s.State)
	}
	if s := Evaluate(l, Spend{DayTokens: 1}, 80); s.State != StateOK {
		t.Fatalf("tiny use of max cap = %s, want ok", s.State)
	}
}

func TestEvaluateUnlimitedIsAlwaysOK(t *testing.T) {
	if s := Evaluate(Limits{}, Spend{DayTokens: 1 << 40, DayMicros: 1 << 40}, 80); s.State != StateOK {
		t.Fatalf("unlimited = %s", s.State)
	}
}

func TestEvaluateReportsLatestResetAmongExceeded(t *testing.T) {
	l := Limits{DailyTokens: 10, MonthlyTokens: 100}
	got := Evaluate(l, Spend{DayTokens: 10, MonthTokens: 100}, 80)
	if got.State != StateExceeded || got.Breach.Window != Monthly || got.Breach.Metric != Tokens {
		t.Fatalf("breach = %+v, want monthly tokens", got.Breach)
	}
	got = Evaluate(l, Spend{DayTokens: 10, MonthTokens: 50}, 80)
	if got.Breach.Window != Daily {
		t.Fatalf("only daily exceeded, breach = %+v", got.Breach)
	}
}

func TestEvaluateExceededBeatsWarn(t *testing.T) {
	l := Limits{DailyTokens: 100, MonthlyMicroUSD: 100}
	got := Evaluate(l, Spend{DayTokens: 90, MonthMicros: 100}, 80)
	if got.State != StateExceeded || got.Breach.Metric != USD {
		t.Fatalf("got %+v", got)
	}
}

func TestEvaluateWarnPicksFullestDimension(t *testing.T) {
	l := Limits{DailyTokens: 100, MonthlyTokens: 100}
	got := Evaluate(l, Spend{DayTokens: 81, MonthTokens: 95}, 80)
	if got.State != StateWarn || got.Breach.Window != Monthly {
		t.Fatalf("got %+v", got)
	}
}

func TestWindowsUTCRollover(t *testing.T) {
	loc := time.FixedZone("UTC+5", 5*3600)
	cases := []struct {
		name                 string
		now                  time.Time
		dayStart, monthStart time.Time
		nextDay, nextMonth   time.Time
	}{
		{
			name:       "last second of the day",
			now:        time.Date(2026, 12, 4, 23, 59, 59, 0, time.UTC),
			dayStart:   time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC),
			nextDay:    time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC),
			monthStart: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			nextMonth:  time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		},
		{
			name:       "first instant of the next day",
			now:        time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC),
			dayStart:   time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC),
			nextDay:    time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC),
			monthStart: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			nextMonth:  time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		},
		{
			name:       "month rollover",
			now:        time.Date(2026, 11, 30, 23, 59, 59, 0, time.UTC),
			dayStart:   time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC),
			nextDay:    time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			monthStart: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
			nextMonth:  time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		},
		{
			name:       "year rollover",
			now:        time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
			dayStart:   time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
			nextDay:    time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC),
			monthStart: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
			nextMonth:  time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC),
		},
		{
			name:       "last second of the year",
			now:        time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC),
			dayStart:   time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC),
			nextDay:    time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
			monthStart: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			nextMonth:  time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		},
		{
			name:       "non-UTC input is normalised",
			now:        time.Date(2026, 12, 5, 3, 0, 0, 0, loc), // 22:00Z on the 4th
			dayStart:   time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC),
			nextDay:    time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC),
			monthStart: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			nextMonth:  time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ds, nd, ms, nm := Windows(c.now)
			if !ds.Equal(c.dayStart) || !nd.Equal(c.nextDay) || !ms.Equal(c.monthStart) || !nm.Equal(c.nextMonth) {
				t.Fatalf("Windows(%s) = %s %s %s %s", c.now, ds, nd, ms, nm)
			}
			if !ResetsAt(c.now, Daily).Equal(c.nextDay) || !ResetsAt(c.now, Monthly).Equal(c.nextMonth) {
				t.Fatalf("ResetsAt mismatch for %s", c.now)
			}
			if ds.Location() != time.UTC {
				t.Fatalf("day start not UTC: %s", ds.Location())
			}
		})
	}
}

func TestAdmitBlocksAtLimit(t *testing.T) {
	l := Limits{DailyTokens: 100}
	for _, tc := range []struct {
		used    int64
		blocked bool
	}{{98, false}, {99, false}, {100, true}, {101, true}} {
		d := Admit(l, Spend{DayTokens: tc.used}, Held{}, 0, 300_000)
		if d.Blocked != tc.blocked {
			t.Errorf("used=%d blocked=%v want %v", tc.used, d.Blocked, tc.blocked)
		}
	}
}

func TestAdmitCeilingIsTightestHeadroomCappedAtHardStop(t *testing.T) {
	d := Admit(Limits{DailyTokens: 1_000_000}, Spend{}, Held{}, 0, 300_000)
	if d.Blocked || d.Ceiling != 300_000 || d.Limited {
		t.Fatalf("roomy budget: %+v", d)
	}
	d = Admit(Limits{DailyTokens: 1_000, MonthlyTokens: 400}, Spend{DayTokens: 100, MonthTokens: 100}, Held{}, 0, 300_000)
	if d.Ceiling != 300 || !d.Limited {
		t.Fatalf("tight budget: %+v", d)
	}
	if d.Reserve.Tokens != 300 {
		t.Fatalf("reserve = %+v", d.Reserve)
	}
}

func TestAdmitUSDHeadroomConvertsToTokens(t *testing.T) {
	// $1.00 left at $10/M max rate = 10 micro-USD per token -> 100,000 tokens.
	l := Limits{DailyMicroUSD: 2_000_000}
	d := Admit(l, Spend{DayMicros: 1_000_000}, Held{}, 10, 300_000)
	if d.Blocked || d.Ceiling != 100_000 || !d.Limited {
		t.Fatalf("usd ceiling: %+v", d)
	}
	if d.Reserve.Micros != 1_000_000 {
		t.Fatalf("usd reserve = %+v", d.Reserve)
	}
	// Less than one token's worth of headroom is no headroom.
	d = Admit(l, Spend{DayMicros: 2_000_000 - 5}, Held{}, 10, 300_000)
	if !d.Blocked || d.Breach.Metric != USD {
		t.Fatalf("sub-token headroom should block: %+v", d)
	}
}

func TestAdmitFreeModelIgnoresUSDHeadroomButNotExhaustion(t *testing.T) {
	l := Limits{DailyMicroUSD: 100}
	d := Admit(l, Spend{DayMicros: 50}, Held{}, 0, 300_000)
	if d.Blocked || d.Ceiling != 300_000 {
		t.Fatalf("free model with usd headroom: %+v", d)
	}
	if d := Admit(l, Spend{DayMicros: 100}, Held{}, 0, 300_000); !d.Blocked {
		t.Fatal("exhausted usd cap must block even a free model")
	}
}

func TestAdmitCountsReservedAgainstHeadroom(t *testing.T) {
	l := Limits{DailyTokens: 1000}
	d := Admit(l, Spend{DayTokens: 100}, Held{Tokens: 800}, 0, 300_000)
	if d.Blocked || d.Ceiling != 100 {
		t.Fatalf("held counts against headroom: %+v", d)
	}
	d = Admit(l, Spend{DayTokens: 100}, Held{Tokens: 900}, 0, 300_000)
	if !d.Blocked || d.Breach.Used != 1000 || d.Breach.Limit != 1000 {
		t.Fatalf("fully held budget must block: %+v", d)
	}
}

func TestAdmitReportsBreachWindowAndMetric(t *testing.T) {
	d := Admit(Limits{DailyTokens: 10, MonthlyMicroUSD: 5}, Spend{DayTokens: 3, MonthMicros: 5}, Held{}, 1, 300_000)
	if !d.Blocked || d.Breach.Window != Monthly || d.Breach.Metric != USD || d.Breach.Limit != 5 || d.Breach.Used != 5 {
		t.Fatalf("breach = %+v", d.Breach)
	}
}
