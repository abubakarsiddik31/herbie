package storage

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// BotNotification is one inbox entry: a finished (or failed/budget-stopped)
// bot run the user may want to look at. One per run (unique run_id), which
// makes dispatch idempotent.
type BotNotification struct {
	ID        string
	UserID    string
	BotID     string
	RunID     string
	Kind      string // run_succeeded | run_failed | budget_stopped
	Title     string
	Body      string
	ReadAt    *time.Time
	CreatedAt time.Time
}

type BotNotifications struct{ pool *pgxpool.Pool }

func NewBotNotifications(pool *pgxpool.Pool) *BotNotifications { return &BotNotifications{pool: pool} }

const botNotificationColumns = `id, user_id, bot_id, run_id, kind, title, body, read_at, created_at`

func scanBotNotification(row interface{ Scan(...any) error }, n *BotNotification) error {
	return row.Scan(&n.ID, &n.UserID, &n.BotID, &n.RunID, &n.Kind, &n.Title, &n.Body, &n.ReadAt, &n.CreatedAt)
}

// Create inserts the run's notification. created=false when the run already
// has one (a repeated settle), so callers dispatch email/webhook once.
func (b *BotNotifications) Create(ctx context.Context, n BotNotification) (BotNotification, bool, error) {
	row := b.pool.QueryRow(ctx, `
		INSERT INTO bot_notifications (user_id, bot_id, run_id, kind, title, body)
		VALUES ($1,$2,$3,$4,$5,$6)
		ON CONFLICT (run_id) DO NOTHING
		RETURNING `+botNotificationColumns,
		n.UserID, n.BotID, n.RunID, n.Kind, SanitizeText(n.Title), SanitizeText(n.Body))
	if err := scanBotNotification(row, &n); err != nil {
		if err == pgxErrNoRows {
			return n, false, nil
		}
		return BotNotification{}, false, err
	}
	return n, true, nil
}

// List returns the user's newest notifications, optionally only unread.
func (b *BotNotifications) List(ctx context.Context, userID string, unreadOnly bool, limit int) ([]BotNotification, error) {
	rows, err := b.pool.Query(ctx, `
		SELECT `+botNotificationColumns+` FROM bot_notifications
		WHERE user_id=$1 AND (NOT $2 OR read_at IS NULL)
		ORDER BY created_at DESC LIMIT $3`, userID, unreadOnly, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotNotification
	for rows.Next() {
		var n BotNotification
		if err := scanBotNotification(rows, &n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (b *BotNotifications) UnreadCount(ctx context.Context, userID string) (int, error) {
	var n int
	err := b.pool.QueryRow(ctx, `SELECT count(*) FROM bot_notifications WHERE user_id=$1 AND read_at IS NULL`, userID).Scan(&n)
	return n, err
}

// MarkRead stamps the given notifications read; empty ids marks all of the
// user's unread ones. Returns how many rows changed.
func (b *BotNotifications) MarkRead(ctx context.Context, userID string, ids []string) (int, error) {
	var tag pgconn.CommandTag
	var err error
	if len(ids) == 0 {
		tag, err = b.pool.Exec(ctx, `UPDATE bot_notifications SET read_at=now() WHERE user_id=$1 AND read_at IS NULL`, userID)
	} else {
		tag, err = b.pool.Exec(ctx, `UPDATE bot_notifications SET read_at=now() WHERE user_id=$1 AND read_at IS NULL AND id = ANY($2::uuid[])`, userID, ids)
	}
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}
