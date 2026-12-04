package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
)

func i64(v int64) *int64 { return &v }

func budgetTestUser(t *testing.T, email string) (string, *Budgets, *Usage) {
	t.Helper()
	pool := newTestPool(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE email = $1`, email); err != nil {
		t.Fatalf("cleanup user: %v", err)
	}
	var id string
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (email, password_hash) VALUES ($1, 'hash') RETURNING id`, email).Scan(&id); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	return id, NewBudgets(pool), NewUsage(pool)
}

func insertLedger(t *testing.T, u *Usage, userID, kind string, in, out int, micros int64, at time.Time) {
	t.Helper()
	if _, err := u.pool.Exec(context.Background(),
		`INSERT INTO usage_events (user_id, kind, model, input_tokens, output_tokens, cost_micro_usd, created_at)
		 VALUES ($1, $2, 'm', $3, $4, $5, $6)`, userID, kind, in, out, micros, at); err != nil {
		t.Fatalf("insert ledger row: %v", err)
	}
}

func TestBudgetUpsertKeepsSuspensionAndRoundTripsNulls(t *testing.T) {
	id, budgets, _ := budgetTestUser(t, "budget-upsert@test.dev")
	ctx := context.Background()

	got, err := budgets.Get(ctx, id)
	if err != nil || got.UserID != id || got.Suspended() || got.Limits.DailyTokens != nil {
		t.Fatalf("empty budget = %+v, %v", got, err)
	}

	if err := budgets.SetLimits(ctx, id, BudgetLimits{DailyTokens: i64(1000), MonthlyMicroUSD: i64(0)}, id); err != nil {
		t.Fatalf("set limits: %v", err)
	}
	if err := budgets.Suspend(ctx, id, "abuse", id); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	got, _ = budgets.Get(ctx, id)
	if !got.Suspended() || got.SuspendedReason != "abuse" {
		t.Fatalf("suspension not stored: %+v", got)
	}
	if got.Limits.DailyTokens == nil || *got.Limits.DailyTokens != 1000 ||
		got.Limits.MonthlyTokens != nil ||
		got.Limits.MonthlyMicroUSD == nil || *got.Limits.MonthlyMicroUSD != 0 {
		t.Fatalf("limits lost across suspend: %+v", got.Limits)
	}

	if err := budgets.SetLimits(ctx, id, BudgetLimits{MonthlyTokens: i64(5)}, id); err != nil {
		t.Fatalf("replace limits: %v", err)
	}
	got, _ = budgets.Get(ctx, id)
	if !got.Suspended() {
		t.Fatal("SetLimits must not clear suspension")
	}
	if got.Limits.DailyTokens != nil || got.Limits.MonthlyTokens == nil || *got.Limits.MonthlyTokens != 5 {
		t.Fatalf("limits not replaced wholesale: %+v", got.Limits)
	}

	if err := budgets.Unsuspend(ctx, id, id); err != nil {
		t.Fatalf("unsuspend: %v", err)
	}
	got, _ = budgets.Get(ctx, id)
	if got.Suspended() || got.SuspendedReason != "" || got.Limits.MonthlyTokens == nil {
		t.Fatalf("unsuspend should only clear suspension: %+v", got)
	}
	all, err := budgets.ListAll(ctx)
	if err != nil || all[id].UserID != id {
		t.Fatalf("list all = %v, %v", all, err)
	}
}

func TestBudgetSuspendUnknownUserIsNotFound(t *testing.T) {
	_, budgets, _ := budgetTestUser(t, "budget-unknown@test.dev")
	ctx := context.Background()
	ghost := "99999999-9999-9999-9999-999999999999"
	if err := budgets.Suspend(ctx, ghost, "x", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("suspend ghost = %v, want ErrNotFound", err)
	}
	if err := budgets.SetLimits(ctx, ghost, BudgetLimits{}, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("set limits ghost = %v, want ErrNotFound", err)
	}
	if err := budgets.Unsuspend(ctx, ghost, ""); err != nil {
		t.Fatalf("unsuspend ghost = %v, want nil", err)
	}
}

func TestBudgetRejectsNegativeCaps(t *testing.T) {
	id, budgets, _ := budgetTestUser(t, "budget-negative@test.dev")
	if err := budgets.SetLimits(context.Background(), id, BudgetLimits{DailyTokens: i64(-1)}, id); err == nil {
		t.Fatal("negative cap must violate the check constraint")
	}
}

func TestWindowSpendHalfOpenEdges(t *testing.T) {
	id, _, usage := budgetTestUser(t, "budget-window@test.dev")
	ctx := context.Background()
	dayStart := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	monthStart := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	insertLedger(t, usage, id, "chat", 100, 0, 7, monthStart.Add(-time.Nanosecond))
	insertLedger(t, usage, id, "chat", 10, 5, 11, monthStart)
	insertLedger(t, usage, id, "title", 20, 0, 13, dayStart.Add(-time.Microsecond))
	insertLedger(t, usage, id, "embedding", 30, 0, 17, dayStart)
	insertLedger(t, usage, id, "workflow", 1, 2, 19, dayStart.Add(10*time.Hour))

	got, err := usage.WindowSpend(ctx, id, dayStart, monthStart)
	if err != nil {
		t.Fatalf("window spend: %v", err)
	}
	want := WindowSpend{DayTokens: 33, DayMicros: 36, MonthTokens: 15 + 20 + 30 + 3, MonthMicros: 11 + 13 + 17 + 19}
	if got != want {
		t.Fatalf("window spend = %+v, want %+v", got, want)
	}

	empty, err := usage.WindowSpend(ctx, id, dayStart.AddDate(0, 1, 0), monthStart.AddDate(0, 1, 0))
	if err != nil || empty != (WindowSpend{}) {
		t.Fatalf("empty window = %+v, %v", empty, err)
	}

	all, err := usage.WindowSpendAll(ctx, dayStart, monthStart)
	if err != nil || all[id] != want {
		t.Fatalf("spend all = %+v (%v), want %+v", all[id], err, want)
	}
}

func TestUserBudgetsMigrationUpDownOnPopulatedDatabase(t *testing.T) {
	pool, dsn := newTempTestDatabase(t)
	ctx := context.Background()
	if err := Migrate(ctx, pool); err != nil {
		t.Fatalf("initial migrate: %v", err)
	}
	db := openGoose(t, dsn)
	defer db.Close()

	const beforeBudgets = int64(20261128100000)
	if err := goose.DownToContext(ctx, db, "migrations", beforeBudgets); err != nil {
		t.Fatalf("down to pre-budgets: %v", err)
	}
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.user_budgets') IS NOT NULL`).Scan(&exists); err != nil || exists {
		t.Fatalf("user_budgets should be gone after Down: exists=%v err=%v", exists, err)
	}

	var userID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (email, password_hash) VALUES ('migrate-budgets@test.dev', 'hash') RETURNING id`).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO usage_events (user_id, kind, model, input_tokens, output_tokens, cost_micro_usd)
		 VALUES ($1, 'chat', 'm', 10, 5, 42)`, userID); err != nil {
		t.Fatalf("insert usage: %v", err)
	}

	if err := goose.UpContext(ctx, db, "migrations"); err != nil {
		t.Fatalf("up budgets: %v", err)
	}
	budgets := NewBudgets(pool)
	if err := budgets.SetLimits(ctx, userID, BudgetLimits{DailyTokens: i64(9)}, userID); err != nil {
		t.Fatalf("set limits after up: %v", err)
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM usage_events WHERE user_id = $1`, userID).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("usage ledger must survive the migration: rows=%d err=%v", rows, err)
	}

	if err := goose.DownToContext(ctx, db, "migrations", beforeBudgets); err != nil {
		t.Fatalf("second down: %v", err)
	}
	if err := goose.UpContext(ctx, db, "migrations"); err != nil {
		t.Fatalf("second up: %v", err)
	}
}
