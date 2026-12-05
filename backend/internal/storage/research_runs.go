package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ResearchRun is one deep-research execution: queued, claimed by the runner,
// then finished with the cited report. Plan/Events/Sources/Claims are the
// jsonb progress journal the UI polls while the run is live.
type ResearchRun struct {
	ID             string
	UserID         string
	ConversationID string // "" when started outside a conversation
	BotID          string // "" unless a bot run started it
	Question       string
	Model          string
	Status         string // queued | running | succeeded | failed | cancelled
	Stage          string
	Plan           []byte
	Events         []byte
	Sources        []byte
	Claims         []byte
	Report         string
	Error          string
	InputTokens    int
	OutputTokens   int
	Requests       int
	CostMicroUsd   int64
	DeliveredAt    *time.Time
	CreatedAt      time.Time
	StartedAt      *time.Time
	FinishedAt     *time.Time
}

// ResearchProgress is one journal write while a run executes.
type ResearchProgress struct {
	Stage   string
	Plan    []byte
	Events  []byte
	Sources []byte
	Claims  []byte
}

// ResearchOutcome is a run's terminal write.
type ResearchOutcome struct {
	Status       string
	Report       string
	Error        string
	Sources      []byte
	Claims       []byte
	InputTokens  int
	OutputTokens int
	Requests     int
	CostMicroUsd int64
}

type ResearchRuns struct{ pool *pgxpool.Pool }

func NewResearchRuns(pool *pgxpool.Pool) *ResearchRuns { return &ResearchRuns{pool: pool} }

const researchColumns = `id, user_id, COALESCE(conversation_id::text, ''), COALESCE(bot_id::text, ''), question, model, status, stage,
	plan, events, sources, claims, report, error, input_tokens, output_tokens, requests, cost_micro_usd,
	delivered_at, created_at, started_at, finished_at`

func scanResearchRun(row interface{ Scan(...any) error }, r *ResearchRun) error {
	return row.Scan(&r.ID, &r.UserID, &r.ConversationID, &r.BotID, &r.Question, &r.Model, &r.Status, &r.Stage,
		&r.Plan, &r.Events, &r.Sources, &r.Claims, &r.Report, &r.Error, &r.InputTokens, &r.OutputTokens, &r.Requests,
		&r.CostMicroUsd, &r.DeliveredAt, &r.CreatedAt, &r.StartedAt, &r.FinishedAt)
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *ResearchRuns) Create(ctx context.Context, run ResearchRun) (ResearchRun, error) {
	row := s.pool.QueryRow(ctx, `
		INSERT INTO research_runs (user_id, conversation_id, bot_id, question, model)
		VALUES ($1,$2,$3,$4,$5)
		RETURNING `+researchColumns,
		run.UserID, nullIfEmpty(run.ConversationID), nullIfEmpty(run.BotID), SanitizeText(run.Question), run.Model)
	var out ResearchRun
	if err := scanResearchRun(row, &out); err != nil {
		return ResearchRun{}, err
	}
	return out, nil
}

func (s *ResearchRuns) Get(ctx context.Context, userID, id string) (ResearchRun, error) {
	var run ResearchRun
	if err := scanResearchRun(s.pool.QueryRow(ctx,
		`SELECT `+researchColumns+` FROM research_runs WHERE id=$1 AND user_id=$2`, id, userID), &run); err != nil {
		if errors.Is(err, pgxErrNoRows) {
			return ResearchRun{}, ErrNotFound
		}
		return ResearchRun{}, err
	}
	return run, nil
}

func (s *ResearchRuns) List(ctx context.Context, userID string, limit int) ([]ResearchRun, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+researchColumns+` FROM research_runs WHERE user_id=$1 ORDER BY created_at DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ResearchRun
	for rows.Next() {
		var run ResearchRun
		if err := scanResearchRun(rows, &run); err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

// CountActive is the user's queued + running runs, the input to the
// per-user concurrency cap.
func (s *ResearchRuns) CountActive(ctx context.Context, userID string) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM research_runs WHERE user_id=$1 AND status IN ('queued','running')`, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count active research runs: %w", err)
	}
	return n, nil
}

// ClaimNext atomically takes the oldest queued run and marks it running;
// FOR UPDATE SKIP LOCKED keeps concurrent runners safe. An empty queue
// returns (nil, nil).
func (s *ResearchRuns) ClaimNext(ctx context.Context) (*ResearchRun, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	run := &ResearchRun{}
	row := tx.QueryRow(ctx, `
		SELECT `+researchColumns+` FROM research_runs WHERE status='queued' ORDER BY created_at
		FOR UPDATE SKIP LOCKED LIMIT 1`)
	if err := scanResearchRun(row, run); err != nil {
		if errors.Is(err, pgxErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE research_runs SET status='running', started_at=now() WHERE id=$1`, run.ID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	run.Status = "running"
	return run, nil
}

// UpdateProgress overwrites the live journal; it only touches a running run so
// a late write cannot resurrect a cancelled one.
func (s *ResearchRuns) UpdateProgress(ctx context.Context, id string, p ResearchProgress) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE research_runs SET stage=$2, plan=$3, events=$4, sources=$5, claims=$6
		WHERE id=$1 AND status='running'`, id, p.Stage, p.Plan, p.Events, p.Sources, p.Claims)
	return err
}

// Finish records the terminal outcome. It reports false when the run already
// reached a terminal state (a cancel won the race), so callers never overwrite
// it.
func (s *ResearchRuns) Finish(ctx context.Context, id string, o ResearchOutcome) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE research_runs SET status=$2, report=$3, error=$4, sources=$5, claims=$6,
			input_tokens=$7, output_tokens=$8, requests=$9, cost_micro_usd=$10, finished_at=now()
		WHERE id=$1 AND status IN ('queued','running')`,
		id, o.Status, SanitizeText(o.Report), o.Error, o.Sources, o.Claims,
		o.InputTokens, o.OutputTokens, o.Requests, o.CostMicroUsd)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// CancelQueued settles a still-queued run as cancelled and reports whether it did;
// running runs are cancelled through the runner so usage settles.
func (s *ResearchRuns) CancelQueued(ctx context.Context, userID, id string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE research_runs SET status='cancelled', finished_at=now()
		WHERE id=$1 AND user_id=$2 AND status='queued'`, id, userID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// RecoverRunning requeues runs stranded in running by a crashed process; they
// restart fresh (the pipeline is idempotent: its journal is rewritten).
func (s *ResearchRuns) RecoverRunning(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `UPDATE research_runs SET status='queued', started_at=NULL WHERE status='running'`)
	return err
}

// MarkDelivered stamps the moment the report was posted to its conversation,
// making delivery idempotent; it reports false when it was already delivered.
func (s *ResearchRuns) MarkDelivered(ctx context.Context, id string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE research_runs SET delivered_at=now() WHERE id=$1 AND delivered_at IS NULL`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (s *ResearchRuns) Delete(ctx context.Context, userID, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM research_runs WHERE id=$1 AND user_id=$2 AND status NOT IN ('queued','running')`, id, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
