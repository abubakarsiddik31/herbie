package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Work item and follow-up statuses.
const (
	WorkItemOpen = "open"
	WorkItemDone = "done"

	FollowupPending   = "pending"
	FollowupFired     = "fired"
	FollowupSkipped   = "skipped"
	FollowupCancelled = "cancelled"
)

// Limits the store enforces under a per-bot lock.
var (
	ErrWorkItemLimit = errors.New("work list is full")
	ErrFollowupLimit = errors.New("too many pending follow-ups")
)

// doneItemsKept bounds the finished items a bot's list remembers; older done
// items are pruned when another one completes.
const doneItemsKept = 50

// BotWorkItem is one entry on a bot's open work list.
type BotWorkItem struct {
	ID          string
	BotID       string
	UserID      string
	Text        string
	Status      string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	CompletedAt *time.Time
}

// BotWorkPatch carries optional item changes; nil fields stay as they are.
type BotWorkPatch struct {
	Text *string
	Done *bool
}

// BotFollowup is a one-shot scheduled check on a work item, bound to the
// conversation it was set in. ItemText is the item's text at read time.
type BotFollowup struct {
	ID             string
	BotID          string
	UserID         string
	ConversationID string
	ItemID         string
	ItemText       string
	Note           string
	DueAt          time.Time
	Status         string
	CreatedAt      time.Time
	FiredAt        *time.Time
}

// BotWork is the Postgres-backed work list and follow-up store.
type BotWork struct{ pool *pgxpool.Pool }

func NewBotWork(pool *pgxpool.Pool) *BotWork { return &BotWork{pool: pool} }

const workItemColumns = `id::text, bot_id::text, user_id::text, text, status, created_at, updated_at, completed_at`

func scanWorkItem(row pgx.Row) (BotWorkItem, error) {
	var it BotWorkItem
	err := row.Scan(&it.ID, &it.BotID, &it.UserID, &it.Text, &it.Status, &it.CreatedAt, &it.UpdatedAt, &it.CompletedAt)
	return it, err
}

// AddItem appends an open item unless the bot already has maxOpen open ones.
func (w *BotWork) AddItem(ctx context.Context, it BotWorkItem, maxOpen int) (BotWorkItem, error) {
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		return BotWorkItem{}, fmt.Errorf("begin work item: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1)::bigint)`, "botwork:"+it.BotID); err != nil {
		return BotWorkItem{}, fmt.Errorf("lock work list: %w", err)
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM bot_worklist_items WHERE bot_id=$1 AND status='open'`, it.BotID).Scan(&n); err != nil {
		return BotWorkItem{}, fmt.Errorf("count work items: %w", err)
	}
	if maxOpen > 0 && n >= maxOpen {
		return BotWorkItem{}, ErrWorkItemLimit
	}
	out, err := scanWorkItem(tx.QueryRow(ctx,
		`INSERT INTO bot_worklist_items (bot_id, user_id, text) VALUES ($1,$2,$3) RETURNING `+workItemColumns,
		it.BotID, it.UserID, SanitizeText(it.Text)))
	if err != nil {
		return BotWorkItem{}, fmt.Errorf("add work item: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return BotWorkItem{}, fmt.Errorf("commit work item: %w", err)
	}
	return out, nil
}

// ListItems returns the bot's open items oldest first, then its done items
// most recently finished first.
func (w *BotWork) ListItems(ctx context.Context, userID, botID string) ([]BotWorkItem, error) {
	rows, err := w.pool.Query(ctx, `SELECT `+workItemColumns+` FROM bot_worklist_items
		WHERE bot_id=$1 AND user_id=$2
		ORDER BY (status='done'), CASE WHEN status='open' THEN created_at END ASC, completed_at DESC NULLS LAST`, botID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotWorkItem
	for rows.Next() {
		it, err := scanWorkItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (w *BotWork) GetItem(ctx context.Context, userID, botID, id string) (BotWorkItem, error) {
	it, err := scanWorkItem(w.pool.QueryRow(ctx,
		`SELECT `+workItemColumns+` FROM bot_worklist_items WHERE id=$1 AND bot_id=$2 AND user_id=$3`, id, botID, userID))
	if errors.Is(err, pgxErrNoRows) {
		return BotWorkItem{}, ErrNotFound
	}
	return it, err
}

// UpdateItem edits an item's text and/or status. Finishing an item cancels
// its pending follow-ups and prunes the oldest done items beyond the cap.
func (w *BotWork) UpdateItem(ctx context.Context, userID, botID, id string, p BotWorkPatch) (BotWorkItem, error) {
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		return BotWorkItem{}, fmt.Errorf("begin work update: %w", err)
	}
	defer tx.Rollback(ctx)
	cur, err := scanWorkItem(tx.QueryRow(ctx,
		`SELECT `+workItemColumns+` FROM bot_worklist_items WHERE id=$1 AND bot_id=$2 AND user_id=$3 FOR UPDATE`, id, botID, userID))
	if errors.Is(err, pgxErrNoRows) {
		return BotWorkItem{}, ErrNotFound
	}
	if err != nil {
		return BotWorkItem{}, err
	}
	text := cur.Text
	if p.Text != nil {
		text = SanitizeText(*p.Text)
	}
	status, completed := cur.Status, cur.CompletedAt
	if p.Done != nil {
		switch {
		case *p.Done && status != WorkItemDone:
			now := time.Now()
			status, completed = WorkItemDone, &now
		case !*p.Done && status != WorkItemOpen:
			status, completed = WorkItemOpen, nil
		}
	}
	out, err := scanWorkItem(tx.QueryRow(ctx, `UPDATE bot_worklist_items SET text=$2, status=$3, completed_at=$4, updated_at=now()
		WHERE id=$1 RETURNING `+workItemColumns, id, text, status, completed))
	if err != nil {
		return BotWorkItem{}, fmt.Errorf("update work item: %w", err)
	}
	if out.Status == WorkItemDone && cur.Status != WorkItemDone {
		if _, err := tx.Exec(ctx, `UPDATE bot_followups SET status='cancelled' WHERE item_id=$1 AND status='pending'`, id); err != nil {
			return BotWorkItem{}, fmt.Errorf("cancel follow-ups: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM bot_worklist_items WHERE bot_id=$1 AND status='done' AND id NOT IN (
			SELECT id FROM bot_worklist_items WHERE bot_id=$1 AND status='done' ORDER BY completed_at DESC LIMIT $2)`,
			botID, doneItemsKept); err != nil {
			return BotWorkItem{}, fmt.Errorf("prune done items: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return BotWorkItem{}, fmt.Errorf("commit work update: %w", err)
	}
	return out, nil
}

// DeleteItem removes an item and, by cascade, its follow-ups.
func (w *BotWork) DeleteItem(ctx context.Context, userID, botID, id string) error {
	tag, err := w.pool.Exec(ctx, `DELETE FROM bot_worklist_items WHERE id=$1 AND bot_id=$2 AND user_id=$3`, id, botID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

const followupColumns = `f.id::text, f.bot_id::text, f.user_id::text, f.conversation_id::text, f.item_id::text, i.text,
	f.note, f.due_at, f.status, f.created_at, f.fired_at`

const followupFrom = ` FROM bot_followups f JOIN bot_worklist_items i ON i.id = f.item_id`

func scanFollowup(row pgx.Row) (BotFollowup, error) {
	var f BotFollowup
	err := row.Scan(&f.ID, &f.BotID, &f.UserID, &f.ConversationID, &f.ItemID, &f.ItemText,
		&f.Note, &f.DueAt, &f.Status, &f.CreatedAt, &f.FiredAt)
	return f, err
}

func (w *BotWork) queryFollowups(ctx context.Context, sql string, args ...any) ([]BotFollowup, error) {
	rows, err := w.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotFollowup
	for rows.Next() {
		f, err := scanFollowup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// AddFollowup schedules a check unless the bot already has maxPending pending.
func (w *BotWork) AddFollowup(ctx context.Context, f BotFollowup, maxPending int) (BotFollowup, error) {
	tx, err := w.pool.Begin(ctx)
	if err != nil {
		return BotFollowup{}, fmt.Errorf("begin follow-up: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1)::bigint)`, "botfollowup:"+f.BotID); err != nil {
		return BotFollowup{}, fmt.Errorf("lock follow-ups: %w", err)
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM bot_followups WHERE bot_id=$1 AND status='pending'`, f.BotID).Scan(&n); err != nil {
		return BotFollowup{}, fmt.Errorf("count follow-ups: %w", err)
	}
	if maxPending > 0 && n >= maxPending {
		return BotFollowup{}, ErrFollowupLimit
	}
	var id string
	err = tx.QueryRow(ctx, `INSERT INTO bot_followups (bot_id, user_id, conversation_id, item_id, note, due_at)
		VALUES ($1,$2,$3,$4,$5,$6) RETURNING id::text`,
		f.BotID, f.UserID, f.ConversationID, f.ItemID, SanitizeText(f.Note), f.DueAt).Scan(&id)
	if err != nil {
		return BotFollowup{}, fmt.Errorf("add follow-up: %w", err)
	}
	out, err := scanFollowup(tx.QueryRow(ctx, `SELECT `+followupColumns+followupFrom+` WHERE f.id=$1`, id))
	if err != nil {
		return BotFollowup{}, fmt.Errorf("load follow-up: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return BotFollowup{}, fmt.Errorf("commit follow-up: %w", err)
	}
	return out, nil
}

// ListFollowups returns the bot's pending follow-ups soonest first, then the
// 20 most recently settled ones.
func (w *BotWork) ListFollowups(ctx context.Context, userID, botID string) ([]BotFollowup, error) {
	return w.queryFollowups(ctx, `(SELECT `+followupColumns+followupFrom+`
		WHERE f.bot_id=$1 AND f.user_id=$2 AND f.status='pending' ORDER BY f.due_at ASC)
		UNION ALL
		(SELECT `+followupColumns+followupFrom+`
		WHERE f.bot_id=$1 AND f.user_id=$2 AND f.status<>'pending' ORDER BY f.due_at DESC LIMIT 20)`, botID, userID)
}

// CancelFollowup cancels a pending follow-up; ErrNotFound when it is unknown
// or already settled.
func (w *BotWork) CancelFollowup(ctx context.Context, userID, botID, id string) error {
	tag, err := w.pool.Exec(ctx, `UPDATE bot_followups SET status='cancelled'
		WHERE id=$1 AND bot_id=$2 AND user_id=$3 AND status='pending'`, id, botID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListDueFollowups returns pending follow-ups due at or before now across all
// users: the scheduler ticks on behalf of everyone.
func (w *BotWork) ListDueFollowups(ctx context.Context, now time.Time) ([]BotFollowup, error) {
	return w.queryFollowups(ctx, `SELECT `+followupColumns+followupFrom+`
		WHERE f.status='pending' AND f.due_at <= $1 ORDER BY f.due_at ASC LIMIT 100`, now)
}

// ClaimFollowup flips pending to fired exactly once; false means another
// tick (or process) got it, or it was cancelled meanwhile.
func (w *BotWork) ClaimFollowup(ctx context.Context, id string) (bool, error) {
	tag, err := w.pool.Exec(ctx, `UPDATE bot_followups SET status='fired', fired_at=now() WHERE id=$1 AND status='pending'`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// SettleFollowup resolves a still-pending follow-up as skipped or cancelled.
func (w *BotWork) SettleFollowup(ctx context.Context, id, status string) error {
	_, err := w.pool.Exec(ctx, `UPDATE bot_followups SET status=$2, fired_at=now() WHERE id=$1 AND status='pending'`, id, status)
	return err
}

// ReleaseFollowup puts a claimed follow-up back to pending after the run it
// should have enqueued failed, so the next tick retries.
func (w *BotWork) ReleaseFollowup(ctx context.Context, id string) error {
	_, err := w.pool.Exec(ctx, `UPDATE bot_followups SET status='pending', fired_at=NULL WHERE id=$1 AND status='fired'`, id)
	return err
}
