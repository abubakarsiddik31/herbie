package storage

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// BotRoutine is a recurring schedule attached to an always-on bot: a cron
// expression, the timezone it is evaluated in, and the prompt fired on each
// tick. LastRunAt is the scheduler's high-water mark against double-firing.
type BotRoutine struct {
	ID        string
	BotID     string
	UserID    string
	Name      string
	Schedule  string
	Timezone  string
	Prompt    string
	Enabled   bool
	LastRunAt *time.Time
	CreatedAt time.Time
	UpdatedAt time.Time
	// TriggerType is "cron" (fires on Schedule) or "webhook" (fires when the
	// secret inbound URL is POSTed to; Schedule is empty). WebhookSecret is
	// the per-routine secret half of that URL — empty for cron routines.
	TriggerType   string
	WebhookSecret string
}

const (
	TriggerCron    = "cron"
	TriggerWebhook = "webhook"
)

// BotRoutinePatch carries optional routine changes. Pointer fields left nil
// are left unchanged (BotPatch semantics).
type BotRoutinePatch struct {
	Name     *string
	Schedule *string
	Timezone *string
	Prompt   *string
	Enabled  *bool
	// TriggerType switches the trigger; WebhookSecret (re)sets the inbound
	// secret. The caller supplies the secret — the store never invents one.
	TriggerType   *string
	WebhookSecret *string
}

type BotRoutines struct{ pool *pgxpool.Pool }

func NewBotRoutines(pool *pgxpool.Pool) *BotRoutines { return &BotRoutines{pool: pool} }

// last_run_at is nullable and scans straight into the *time.Time field, so —
// unlike bot_runs' error column — no COALESCE is needed here.
const botRoutineColumns = `id, bot_id, user_id, name, schedule, timezone, prompt, enabled, last_run_at, created_at, updated_at, trigger_type, webhook_secret`

func scanBotRoutine(row interface{ Scan(...any) error }, routine *BotRoutine) error {
	return row.Scan(&routine.ID, &routine.BotID, &routine.UserID, &routine.Name, &routine.Schedule,
		&routine.Timezone, &routine.Prompt, &routine.Enabled, &routine.LastRunAt, &routine.CreatedAt, &routine.UpdatedAt,
		&routine.TriggerType, &routine.WebhookSecret)
}

func (r *BotRoutines) Create(ctx context.Context, routine BotRoutine) (BotRoutine, error) {
	// Zero-valued optional fields fall back to the schema defaults, the same
	// way Bots.Create applies its defaults in Go. A plain bool cannot express
	// "unspecified", so routines start enabled; callers disable via Update.
	if routine.Timezone == "" {
		routine.Timezone = "UTC"
	}
	routine.Enabled = true
	if routine.TriggerType == "" {
		routine.TriggerType = TriggerCron
	}
	row := r.pool.QueryRow(ctx, `
		INSERT INTO bot_routines (bot_id, user_id, name, schedule, timezone, prompt, enabled, trigger_type, webhook_secret)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		RETURNING `+botRoutineColumns,
		routine.BotID, routine.UserID, routine.Name, routine.Schedule, routine.Timezone, routine.Prompt, routine.Enabled,
		routine.TriggerType, routine.WebhookSecret)
	if err := scanBotRoutine(row, &routine); err != nil {
		return BotRoutine{}, err
	}
	return routine, nil
}

// GetByID loads a routine without an owner filter. It exists for the public
// inbound-webhook endpoint, which authenticates by the routine's secret
// rather than a session; every other caller must use the owner-scoped Get.
func (r *BotRoutines) GetByID(ctx context.Context, id string) (BotRoutine, error) {
	var routine BotRoutine
	if err := scanBotRoutine(r.pool.QueryRow(ctx,
		`SELECT `+botRoutineColumns+` FROM bot_routines WHERE id=$1`, id), &routine); err != nil {
		if errors.Is(err, pgxErrNoRows) {
			return BotRoutine{}, ErrNotFound
		}
		return BotRoutine{}, err
	}
	return routine, nil
}

func (r *BotRoutines) Get(ctx context.Context, userID, id string) (BotRoutine, error) {
	var routine BotRoutine
	if err := scanBotRoutine(r.pool.QueryRow(ctx,
		`SELECT `+botRoutineColumns+` FROM bot_routines WHERE id=$1 AND user_id=$2`, id, userID), &routine); err != nil {
		if errors.Is(err, pgxErrNoRows) {
			return BotRoutine{}, ErrNotFound
		}
		return BotRoutine{}, err
	}
	return routine, nil
}

func (r *BotRoutines) ListByBot(ctx context.Context, userID, botID string) ([]BotRoutine, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT `+botRoutineColumns+` FROM bot_routines
		WHERE bot_id=$1 AND user_id=$2 ORDER BY created_at DESC`, botID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotRoutine
	for rows.Next() {
		var routine BotRoutine
		if err := scanBotRoutine(rows, &routine); err != nil {
			return nil, err
		}
		out = append(out, routine)
	}
	return out, rows.Err()
}

// ListEnabled returns every enabled routine across ALL users: the routine
// scheduler is per-process and ticks on behalf of everyone, so it must not be
// scoped to one user's rows.
func (r *BotRoutines) ListEnabled(ctx context.Context) ([]BotRoutine, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT `+botRoutineColumns+` FROM bot_routines
		WHERE enabled=true ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotRoutine
	for rows.Next() {
		var routine BotRoutine
		if err := scanBotRoutine(rows, &routine); err != nil {
			return nil, err
		}
		out = append(out, routine)
	}
	return out, rows.Err()
}

func (r *BotRoutines) Update(ctx context.Context, userID, id string, p BotRoutinePatch) (BotRoutine, error) {
	routine, err := r.Get(ctx, userID, id)
	if err != nil {
		return BotRoutine{}, err
	}
	if p.Name != nil {
		routine.Name = *p.Name
	}
	if p.Schedule != nil {
		routine.Schedule = *p.Schedule
	}
	if p.Timezone != nil {
		routine.Timezone = *p.Timezone
	}
	if p.Prompt != nil {
		routine.Prompt = *p.Prompt
	}
	if p.Enabled != nil {
		routine.Enabled = *p.Enabled
	}
	if p.TriggerType != nil {
		routine.TriggerType = *p.TriggerType
	}
	if p.WebhookSecret != nil {
		routine.WebhookSecret = *p.WebhookSecret
	}
	row := r.pool.QueryRow(ctx, `
		UPDATE bot_routines SET name=$3, schedule=$4, timezone=$5, prompt=$6, enabled=$7,
			trigger_type=$8, webhook_secret=$9, updated_at=now()
		WHERE id=$1 AND user_id=$2
		RETURNING `+botRoutineColumns,
		id, userID, routine.Name, routine.Schedule, routine.Timezone, routine.Prompt, routine.Enabled,
		routine.TriggerType, routine.WebhookSecret)
	if err := scanBotRoutine(row, &routine); err != nil {
		if errors.Is(err, pgxErrNoRows) {
			return BotRoutine{}, ErrNotFound
		}
		return BotRoutine{}, err
	}
	return routine, nil
}

func (r *BotRoutines) Delete(ctx context.Context, userID, id string) error {
	tag, err := r.pool.Exec(ctx, `DELETE FROM bot_routines WHERE id=$1 AND user_id=$2`, id, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetLastRun stamps the routine's last tick so the scheduler does not
// double-fire the same occurrence.
func (r *BotRoutines) SetLastRun(ctx context.Context, id string, at time.Time) error {
	tag, err := r.pool.Exec(ctx, `UPDATE bot_routines SET last_run_at=$2 WHERE id=$1`, id, at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ClaimDue atomically claims one routine occurrence: last_run_at advances
// from prev (the value the scheduler judged due) to now only for the caller
// that wins the compare-and-swap, so two server instances tick the same
// routine without double-enqueueing. ok=false means another instance (or
// tick) already took the occurrence; ErrNotFound means the routine itself
// is gone.
func (r *BotRoutines) ClaimDue(ctx context.Context, id string, prev *time.Time, now time.Time) (bool, error) {
	tag, err := r.pool.Exec(ctx,
		`UPDATE bot_routines SET last_run_at=$3
		 WHERE id=$1 AND last_run_at IS NOT DISTINCT FROM $2`,
		id, prev, now)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 1 {
		return true, nil
	}
	// No row advanced: a lost CAS race (still due elsewhere) or a missing
	// routine. The scheduler must tell them apart — a missing row is an
	// error, not a silent skip.
	var exists bool
	if err := r.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM bot_routines WHERE id=$1)`, id).Scan(&exists); err != nil {
		return false, err
	}
	if !exists {
		return false, ErrNotFound
	}
	return false, nil
}
