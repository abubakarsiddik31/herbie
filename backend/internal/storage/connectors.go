package storage

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ConnectorItem records one external item (a Drive file, a Gmail message)
// imported into the document corpus, so a later import can tell an unchanged
// item from an edited one.
type ConnectorItem struct {
	UserID     string
	Provider   string
	ExternalID string
	DocumentID string
	Version    string
	Title      string
	SyncedAt   time.Time
}

type ConnectorItems struct{ pool *pgxpool.Pool }

func NewConnectorItems(pool *pgxpool.Pool) *ConnectorItems { return &ConnectorItems{pool: pool} }

func (c *ConnectorItems) Get(ctx context.Context, userID, provider, externalID string) (ConnectorItem, error) {
	var it ConnectorItem
	err := c.pool.QueryRow(ctx, `
		SELECT user_id::text, provider, external_id, COALESCE(document_id::text, ''), version, title, synced_at
		FROM connector_items WHERE user_id=$1 AND provider=$2 AND external_id=$3`,
		userID, provider, externalID).
		Scan(&it.UserID, &it.Provider, &it.ExternalID, &it.DocumentID, &it.Version, &it.Title, &it.SyncedAt)
	if errors.Is(err, pgxErrNoRows) {
		return ConnectorItem{}, ErrNotFound
	}
	return it, err
}

func (c *ConnectorItems) Upsert(ctx context.Context, it ConnectorItem) error {
	var doc any
	if it.DocumentID != "" {
		doc = it.DocumentID
	}
	_, err := c.pool.Exec(ctx, `
		INSERT INTO connector_items (user_id, provider, external_id, document_id, version, title)
		VALUES ($1,$2,$3,$4,$5,$6)
		ON CONFLICT (user_id, provider, external_id)
		DO UPDATE SET document_id=EXCLUDED.document_id, version=EXCLUDED.version, title=EXCLUDED.title, synced_at=now()`,
		it.UserID, it.Provider, it.ExternalID, doc, it.Version, SanitizeText(it.Title))
	return err
}

// ConnectorDigest is a user's scheduled briefing: the bot and routine that run
// it, which connectors it reads, how far back it looks and an optional Slack
// channel the finished digest is posted to.
type ConnectorDigest struct {
	UserID       string
	BotID        string
	RoutineID    string
	Sources      []string
	WindowHours  int
	SlackChannel string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type ConnectorDigests struct{ pool *pgxpool.Pool }

func NewConnectorDigests(pool *pgxpool.Pool) *ConnectorDigests { return &ConnectorDigests{pool: pool} }

const digestColumns = `user_id::text, bot_id::text, COALESCE(routine_id::text, ''), sources, window_hours, slack_channel, created_at, updated_at`

func (c *ConnectorDigests) scan(row interface{ Scan(...any) error }) (ConnectorDigest, error) {
	var d ConnectorDigest
	err := row.Scan(&d.UserID, &d.BotID, &d.RoutineID, &d.Sources, &d.WindowHours, &d.SlackChannel, &d.CreatedAt, &d.UpdatedAt)
	if errors.Is(err, pgxErrNoRows) {
		return ConnectorDigest{}, ErrNotFound
	}
	return d, err
}

func (c *ConnectorDigests) Get(ctx context.Context, userID string) (ConnectorDigest, error) {
	return c.scan(c.pool.QueryRow(ctx, `SELECT `+digestColumns+` FROM connector_digests WHERE user_id=$1`, userID))
}

func (c *ConnectorDigests) ByBot(ctx context.Context, botID string) (ConnectorDigest, error) {
	return c.scan(c.pool.QueryRow(ctx, `SELECT `+digestColumns+` FROM connector_digests WHERE bot_id=$1`, botID))
}

func (c *ConnectorDigests) Upsert(ctx context.Context, d ConnectorDigest) (ConnectorDigest, error) {
	var routine any
	if d.RoutineID != "" {
		routine = d.RoutineID
	}
	if d.Sources == nil {
		d.Sources = []string{}
	}
	return c.scan(c.pool.QueryRow(ctx, `
		INSERT INTO connector_digests (user_id, bot_id, routine_id, sources, window_hours, slack_channel)
		VALUES ($1,$2,$3,$4,$5,$6)
		ON CONFLICT (user_id) DO UPDATE SET bot_id=EXCLUDED.bot_id, routine_id=EXCLUDED.routine_id,
			sources=EXCLUDED.sources, window_hours=EXCLUDED.window_hours, slack_channel=EXCLUDED.slack_channel, updated_at=now()
		RETURNING `+digestColumns,
		d.UserID, d.BotID, routine, d.Sources, d.WindowHours, d.SlackChannel))
}

func (c *ConnectorDigests) Delete(ctx context.Context, userID string) error {
	_, err := c.pool.Exec(ctx, `DELETE FROM connector_digests WHERE user_id=$1`, userID)
	return err
}

// SlackLink ties one Herbie account to the Slack identity allowed to drive it
// from Slack: only that member's messages become runs.
type SlackLink struct {
	UserID      string
	TeamID      string
	SlackUserID string
	BotUserID   string
	BotID       string
	CreatedAt   time.Time
}

type SlackLinks struct{ pool *pgxpool.Pool }

func NewSlackLinks(pool *pgxpool.Pool) *SlackLinks { return &SlackLinks{pool: pool} }

const slackLinkColumns = `user_id::text, team_id, slack_user_id, bot_user_id, COALESCE(bot_id::text, ''), created_at`

func (s *SlackLinks) scan(row interface{ Scan(...any) error }) (SlackLink, error) {
	var l SlackLink
	err := row.Scan(&l.UserID, &l.TeamID, &l.SlackUserID, &l.BotUserID, &l.BotID, &l.CreatedAt)
	if errors.Is(err, pgxErrNoRows) {
		return SlackLink{}, ErrNotFound
	}
	return l, err
}

func (s *SlackLinks) ByUser(ctx context.Context, userID string) (SlackLink, error) {
	return s.scan(s.pool.QueryRow(ctx, `SELECT `+slackLinkColumns+` FROM slack_links WHERE user_id=$1`, userID))
}

func (s *SlackLinks) ByIdentity(ctx context.Context, teamID, slackUserID string) (SlackLink, error) {
	return s.scan(s.pool.QueryRow(ctx, `SELECT `+slackLinkColumns+` FROM slack_links WHERE team_id=$1 AND slack_user_id=$2`, teamID, slackUserID))
}

// Upsert links the account, replacing any earlier link of the same user and
// freeing the identity if another account held it.
func (s *SlackLinks) Upsert(ctx context.Context, l SlackLink) error {
	var bot any
	if l.BotID != "" {
		bot = l.BotID
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM slack_links WHERE team_id=$1 AND slack_user_id=$2 AND user_id<>$3`, l.TeamID, l.SlackUserID, l.UserID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO slack_links (user_id, team_id, slack_user_id, bot_user_id, bot_id)
		VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (user_id) DO UPDATE SET team_id=EXCLUDED.team_id, slack_user_id=EXCLUDED.slack_user_id,
			bot_user_id=EXCLUDED.bot_user_id, bot_id=COALESCE(EXCLUDED.bot_id, slack_links.bot_id)`,
		l.UserID, l.TeamID, l.SlackUserID, l.BotUserID, bot); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *SlackLinks) SetBot(ctx context.Context, userID, botID string) error {
	_, err := s.pool.Exec(ctx, `UPDATE slack_links SET bot_id=$2 WHERE user_id=$1`, userID, botID)
	return err
}

func (s *SlackLinks) Delete(ctx context.Context, userID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM slack_links WHERE user_id=$1`, userID)
	return err
}

// ConnectorThread maps a Slack thread (or DM) onto the conversation that
// carries it, and back, so a finished run can be answered in place.
type ConnectorThread struct {
	ConversationID string
	UserID         string
	TeamID         string
	ChannelID      string
	ThreadTS       string
}

type ConnectorThreads struct{ pool *pgxpool.Pool }

func NewConnectorThreads(pool *pgxpool.Pool) *ConnectorThreads { return &ConnectorThreads{pool: pool} }

func (c *ConnectorThreads) scan(row interface{ Scan(...any) error }) (ConnectorThread, error) {
	var t ConnectorThread
	err := row.Scan(&t.ConversationID, &t.UserID, &t.TeamID, &t.ChannelID, &t.ThreadTS)
	if errors.Is(err, pgxErrNoRows) {
		return ConnectorThread{}, ErrNotFound
	}
	return t, err
}

const threadColumns = `conversation_id::text, user_id::text, team_id, channel_id, thread_ts`

func (c *ConnectorThreads) Find(ctx context.Context, teamID, channelID, threadTS string) (ConnectorThread, error) {
	return c.scan(c.pool.QueryRow(ctx, `SELECT `+threadColumns+` FROM connector_threads WHERE team_id=$1 AND channel_id=$2 AND thread_ts=$3`,
		teamID, channelID, threadTS))
}

func (c *ConnectorThreads) ByConversation(ctx context.Context, conversationID string) (ConnectorThread, error) {
	return c.scan(c.pool.QueryRow(ctx, `SELECT `+threadColumns+` FROM connector_threads WHERE conversation_id=$1`, conversationID))
}

func (c *ConnectorThreads) Create(ctx context.Context, t ConnectorThread) error {
	_, err := c.pool.Exec(ctx, `
		INSERT INTO connector_threads (conversation_id, user_id, team_id, channel_id, thread_ts)
		VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (conversation_id) DO NOTHING`,
		t.ConversationID, t.UserID, t.TeamID, t.ChannelID, t.ThreadTS)
	return err
}
