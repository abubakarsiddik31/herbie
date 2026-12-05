package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// BudgetLimits are one user's cap overrides. nil inherits the configured
// default, 0 is explicitly unlimited, a positive value is the cap. Token caps
// count input+output tokens; USD caps are micro-USD.
type BudgetLimits struct {
	DailyTokens     *int64
	MonthlyTokens   *int64
	DailyMicroUSD   *int64
	MonthlyMicroUSD *int64
}

// UserBudget is one user's stored override row plus suspension state. A user
// without a row reads back as the zero value (all caps inherited, active).
type UserBudget struct {
	UserID          string
	Limits          BudgetLimits
	SuspendedAt     *time.Time
	SuspendedReason string
	UpdatedBy       *string
	UpdatedAt       time.Time
}

// Suspended reports whether the account is administratively suspended.
func (b UserBudget) Suspended() bool { return b.SuspendedAt != nil }

// WindowSpend is a user's ledger totals for the current UTC day and month.
type WindowSpend struct {
	DayTokens   int64
	MonthTokens int64
	DayMicros   int64
	MonthMicros int64
}

type Budgets struct{ pool *pgxpool.Pool }

func NewBudgets(pool *pgxpool.Pool) *Budgets { return &Budgets{pool: pool} }

const budgetCols = `user_id, daily_tokens, monthly_tokens, daily_micro_usd, monthly_micro_usd,
	suspended_at, suspended_reason, updated_by, updated_at`

func scanBudget(row pgx.Row) (UserBudget, error) {
	var b UserBudget
	err := row.Scan(&b.UserID, &b.Limits.DailyTokens, &b.Limits.MonthlyTokens,
		&b.Limits.DailyMicroUSD, &b.Limits.MonthlyMicroUSD,
		&b.SuspendedAt, &b.SuspendedReason, &b.UpdatedBy, &b.UpdatedAt)
	return b, err
}

// Get returns the user's stored budget row, or an empty budget (everything
// inherited, not suspended) when none exists.
func (b *Budgets) Get(ctx context.Context, userID string) (UserBudget, error) {
	row, err := scanBudget(b.pool.QueryRow(ctx,
		`SELECT `+budgetCols+` FROM user_budgets WHERE user_id = $1`, userID))
	if errors.Is(err, pgxErrNoRows) {
		return UserBudget{UserID: userID}, nil
	}
	if err != nil {
		return UserBudget{}, fmt.Errorf("get user budget: %w", err)
	}
	return row, nil
}

// ListAll returns every stored budget row keyed by user ID.
func (b *Budgets) ListAll(ctx context.Context) (map[string]UserBudget, error) {
	rows, err := b.pool.Query(ctx, `SELECT `+budgetCols+` FROM user_budgets`)
	if err != nil {
		return nil, fmt.Errorf("list user budgets: %w", err)
	}
	defer rows.Close()
	out := map[string]UserBudget{}
	for rows.Next() {
		row, err := scanBudget(rows)
		if err != nil {
			return nil, fmt.Errorf("scan user budget: %w", err)
		}
		out[row.UserID] = row
	}
	return out, rows.Err()
}

func isForeignKeyViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

// SetLimits upserts the four cap overrides, leaving suspension untouched.
// ErrNotFound means the user does not exist.
func (b *Budgets) SetLimits(ctx context.Context, userID string, l BudgetLimits, updatedBy string) error {
	_, err := b.pool.Exec(ctx,
		`INSERT INTO user_budgets (user_id, daily_tokens, monthly_tokens, daily_micro_usd, monthly_micro_usd, updated_by, updated_at)
		 VALUES ($1, $2, $3, $4, $5, NULLIF($6, '')::uuid, now())
		 ON CONFLICT (user_id) DO UPDATE SET
		   daily_tokens = EXCLUDED.daily_tokens,
		   monthly_tokens = EXCLUDED.monthly_tokens,
		   daily_micro_usd = EXCLUDED.daily_micro_usd,
		   monthly_micro_usd = EXCLUDED.monthly_micro_usd,
		   updated_by = EXCLUDED.updated_by,
		   updated_at = now()`,
		userID, l.DailyTokens, l.MonthlyTokens, l.DailyMicroUSD, l.MonthlyMicroUSD, updatedBy)
	if isForeignKeyViolation(err) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("set user budget: %w", err)
	}
	return nil
}

// Suspend blocks the account until Unsuspend, keeping its caps. ErrNotFound
// means the user does not exist.
func (b *Budgets) Suspend(ctx context.Context, userID, reason, updatedBy string) error {
	_, err := b.pool.Exec(ctx,
		`INSERT INTO user_budgets (user_id, suspended_at, suspended_reason, updated_by, updated_at)
		 VALUES ($1, now(), $2, NULLIF($3, '')::uuid, now())
		 ON CONFLICT (user_id) DO UPDATE SET
		   suspended_at = now(),
		   suspended_reason = EXCLUDED.suspended_reason,
		   updated_by = EXCLUDED.updated_by,
		   updated_at = now()`,
		userID, reason, updatedBy)
	if isForeignKeyViolation(err) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("suspend user: %w", err)
	}
	return nil
}

// Unsuspend clears the suspension; a user without a row is already active.
func (b *Budgets) Unsuspend(ctx context.Context, userID, updatedBy string) error {
	_, err := b.pool.Exec(ctx,
		`UPDATE user_budgets
		    SET suspended_at = NULL, suspended_reason = '', updated_by = NULLIF($2, '')::uuid, updated_at = now()
		  WHERE user_id = $1`, userID, updatedBy)
	if err != nil {
		return fmt.Errorf("unsuspend user: %w", err)
	}
	return nil
}

// WindowSpend sums the user's ledger since monthStart, with the day split
// out at dayStart. Windows are half-open [start, next): a row stamped exactly
// at a boundary belongs to the window that starts there. Tokens are input +
// output across every ledger kind.
func (u *Usage) WindowSpend(ctx context.Context, userID string, dayStart, monthStart time.Time) (WindowSpend, error) {
	var s WindowSpend
	err := u.pool.QueryRow(ctx,
		`SELECT COALESCE(SUM(input_tokens + output_tokens), 0)::bigint,
		        COALESCE(SUM(cost_micro_usd), 0)::bigint,
		        COALESCE(SUM(input_tokens + output_tokens) FILTER (WHERE created_at >= $3), 0)::bigint,
		        COALESCE(SUM(cost_micro_usd) FILTER (WHERE created_at >= $3), 0)::bigint
		   FROM usage_events
		  WHERE user_id = $1 AND created_at >= $2`,
		userID, monthStart, dayStart).Scan(&s.MonthTokens, &s.MonthMicros, &s.DayTokens, &s.DayMicros)
	if err != nil {
		return WindowSpend{}, fmt.Errorf("window spend: %w", err)
	}
	return s, nil
}

// WindowSpendAll is WindowSpend for every user with ledger rows in the month.
func (u *Usage) WindowSpendAll(ctx context.Context, dayStart, monthStart time.Time) (map[string]WindowSpend, error) {
	rows, err := u.pool.Query(ctx,
		`SELECT user_id::text,
		        COALESCE(SUM(input_tokens + output_tokens), 0)::bigint,
		        COALESCE(SUM(cost_micro_usd), 0)::bigint,
		        COALESCE(SUM(input_tokens + output_tokens) FILTER (WHERE created_at >= $2), 0)::bigint,
		        COALESCE(SUM(cost_micro_usd) FILTER (WHERE created_at >= $2), 0)::bigint
		   FROM usage_events
		  WHERE created_at >= $1
		  GROUP BY user_id`, monthStart, dayStart)
	if err != nil {
		return nil, fmt.Errorf("window spend all: %w", err)
	}
	defer rows.Close()
	out := map[string]WindowSpend{}
	for rows.Next() {
		var id string
		var s WindowSpend
		if err := rows.Scan(&id, &s.MonthTokens, &s.MonthMicros, &s.DayTokens, &s.DayMicros); err != nil {
			return nil, fmt.Errorf("scan window spend: %w", err)
		}
		out[id] = s
	}
	return out, rows.Err()
}
