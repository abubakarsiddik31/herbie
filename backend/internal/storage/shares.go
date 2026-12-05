package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Shares struct{ pool *pgxpool.Pool }

func NewShares(pool *pgxpool.Pool) *Shares { return &Shares{pool: pool} }

// ShareOptions are the optional gates on a public link. A nil ExpiresAt means
// the link never expires; an empty PasswordHash means no password.
type ShareOptions struct {
	ExpiresAt    *time.Time
	PasswordHash string
}

// ShareState is the owner's view of a link; it never carries the hash.
type ShareState struct {
	Shared            bool       `json:"shared"`
	ExpiresAt         *time.Time `json:"expiresAt,omitempty"`
	PasswordProtected bool       `json:"passwordProtected"`
	Expired           bool       `json:"expired"`
}

// ShareLink is a resolved link, including the password hash for the public
// handler to check.
type ShareLink struct {
	ConversationID string
	UserID         string
	ExpiresAt      *time.Time
	PasswordHash   string
}

func (l ShareLink) Expired(now time.Time) bool {
	return l.ExpiresAt != nil && !l.ExpiresAt.After(now)
}

// Share creates the conversation's public link unless a live one already
// exists; an expired link is replaced. Created reports whether tokenHash is
// the new active link. Unknown or foreign conversations are ErrNotFound.
func (s *Shares) Share(ctx context.Context, convID, userID, tokenHash string, opts ShareOptions) (created bool, err error) {
	var owner string
	err = s.pool.QueryRow(ctx, `SELECT user_id::text FROM conversations WHERE id = $1`, convID).Scan(&owner)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, ErrNotFound
		}
		return false, fmt.Errorf("share lookup: %w", err)
	}
	if owner != userID {
		return false, ErrNotFound
	}
	var pw any
	if opts.PasswordHash != "" {
		pw = opts.PasswordHash
	}
	res, err := s.pool.Exec(ctx,
		`INSERT INTO conversation_shares (conversation_id, token_hash, expires_at, password_hash)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (conversation_id) DO UPDATE
		 SET token_hash = EXCLUDED.token_hash, expires_at = EXCLUDED.expires_at,
		     password_hash = EXCLUDED.password_hash, created_at = now()
		 WHERE conversation_shares.expires_at IS NOT NULL AND conversation_shares.expires_at <= now()`,
		convID, tokenHash, opts.ExpiresAt, pw)
	if err != nil {
		return false, fmt.Errorf("share conversation: %w", err)
	}
	return res.RowsAffected() == 1, nil
}

// Unshare revokes the conversation's public link. Missing links and
// foreign conversations are ErrNotFound.
func (s *Shares) Unshare(ctx context.Context, convID, userID string) error {
	res, err := s.pool.Exec(ctx,
		`DELETE FROM conversation_shares USING conversations
		 WHERE conversation_shares.conversation_id = conversations.id
		 AND conversation_shares.conversation_id = $1 AND conversations.user_id = $2`,
		convID, userID)
	if err != nil {
		return fmt.Errorf("unshare conversation: %w", err)
	}
	if res.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// State reports the active link's gates for the owner; an unshared
// conversation (or a foreign one) is the zero state.
func (s *Shares) State(ctx context.Context, convID, userID string) (ShareState, error) {
	var st ShareState
	var hasPW bool
	err := s.pool.QueryRow(ctx,
		`SELECT s.expires_at, s.password_hash IS NOT NULL FROM conversation_shares s
		 JOIN conversations c ON c.id = s.conversation_id
		 WHERE s.conversation_id = $1 AND c.user_id = $2`, convID, userID).Scan(&st.ExpiresAt, &hasPW)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ShareState{}, nil
		}
		return ShareState{}, fmt.Errorf("share lookup: %w", err)
	}
	st.Shared = true
	st.PasswordProtected = hasPW
	st.Expired = st.ExpiresAt != nil && !st.ExpiresAt.After(time.Now())
	return st, nil
}

// Resolve maps a link token hash to its link. Expiry is the caller's check
// (ShareLink.Expired) so the owner-facing state can still report it.
func (s *Shares) Resolve(ctx context.Context, tokenHash string) (ShareLink, error) {
	var l ShareLink
	var pw *string
	err := s.pool.QueryRow(ctx,
		`SELECT s.conversation_id::text, c.user_id::text, s.expires_at, s.password_hash
		 FROM conversation_shares s JOIN conversations c ON c.id = s.conversation_id
		 WHERE s.token_hash = $1`, tokenHash).Scan(&l.ConversationID, &l.UserID, &l.ExpiresAt, &pw)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ShareLink{}, ErrNotFound
		}
		return ShareLink{}, fmt.Errorf("resolve share: %w", err)
	}
	if pw != nil {
		l.PasswordHash = *pw
	}
	return l, nil
}
