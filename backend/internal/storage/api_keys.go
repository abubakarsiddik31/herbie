package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// APIKey is one user's long-lived credential for the public /v1 API. Only
// the SHA-256 hash of the secret is stored (KeyHash, never exported).
type APIKey struct {
	ID             string     `json:"id"`
	UserID         string     `json:"userId"`
	OrganizationID string     `json:"organizationId,omitempty"` // "" = personal key (v1)
	Name           string     `json:"name"`
	Prefix         string     `json:"prefix"`
	KeyHash        string     `json:"-"`
	Scopes         []string   `json:"scopes"`
	CreatedAt      time.Time  `json:"createdAt"`
	LastUsedAt     *time.Time `json:"lastUsedAt"`
	ExpiresAt      *time.Time `json:"expiresAt"`
	RevokedAt      *time.Time `json:"revokedAt"`
}

// Active reports whether the key is usable at `now` (not revoked/expired).
func (k APIKey) Active(now time.Time) bool {
	if k.RevokedAt != nil {
		return false
	}
	if k.ExpiresAt != nil && !k.ExpiresAt.After(now) {
		return false
	}
	return true
}

type APIKeys struct {
	pool *pgxpool.Pool
}

func NewAPIKeys(pool *pgxpool.Pool) *APIKeys {
	return &APIKeys{pool: pool}
}

const apiKeyColumns = `id, user_id::text, COALESCE(organization_id::text, ''), name, prefix, key_hash, scopes, created_at, last_used_at, expires_at, revoked_at`

func scanAPIKey(row pgx.Row) (APIKey, error) {
	var k APIKey
	err := row.Scan(
		&k.ID, &k.UserID, &k.OrganizationID, &k.Name, &k.Prefix, &k.KeyHash, &k.Scopes,
		&k.CreatedAt, &k.LastUsedAt, &k.ExpiresAt, &k.RevokedAt,
	)
	return k, err
}

// Create inserts a key, enforcing the per-user active-key cap atomically:
// an advisory transaction lock serializes creates per user so concurrent
// requests cannot slip past the cap. maxActive <= 0 means no cap here
// (callers pass the effective default).
func (s *APIKeys) Create(ctx context.Context, key APIKey, maxActive int) (APIKey, error) {
	if key.ID == "" {
		key.ID = uuid.NewString()
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return APIKey{}, fmt.Errorf("create api key: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('api_key_cap:' || $1, 0))`, key.UserID); err != nil {
		return APIKey{}, fmt.Errorf("create api key: lock: %w", err)
	}
	if maxActive > 0 {
		var active int
		if err := tx.QueryRow(ctx,
			`SELECT count(*) FROM api_keys
			 WHERE user_id = $1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now())`,
			key.UserID).Scan(&active); err != nil {
			return APIKey{}, fmt.Errorf("create api key: count: %w", err)
		}
		if active >= maxActive {
			return APIKey{}, ErrConflict
		}
	}
	out, err := scanAPIKey(tx.QueryRow(ctx,
		`INSERT INTO api_keys (id, user_id, organization_id, name, prefix, key_hash, scopes, expires_at)
		 VALUES ($1, $2, NULLIF($3, '')::uuid, $4, $5, $6, $7, $8)
		 RETURNING `+apiKeyColumns,
		key.ID, key.UserID, key.OrganizationID, key.Name, key.Prefix, key.KeyHash, key.Scopes, key.ExpiresAt,
	))
	if err != nil {
		if isDuplicate(err) {
			return APIKey{}, ErrDuplicate
		}
		if isCheckViolation(err) {
			return APIKey{}, ErrConflict
		}
		return APIKey{}, fmt.Errorf("create api key: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return APIKey{}, fmt.Errorf("create api key: %w", err)
	}
	return out, nil
}

// GetByHash returns the key with the given secret hash (ErrNotFound when
// there is none). Authentication opens no other lookup path.
func (s *APIKeys) GetByHash(ctx context.Context, keyHash string) (APIKey, error) {
	out, err := scanAPIKey(s.pool.QueryRow(ctx,
		`SELECT `+apiKeyColumns+` FROM api_keys WHERE key_hash = $1`, keyHash))
	if errors.Is(err, pgx.ErrNoRows) {
		return APIKey{}, ErrNotFound
	}
	if err != nil {
		return APIKey{}, fmt.Errorf("get api key by hash: %w", err)
	}
	return out, nil
}

// ListByUser returns all of the user's keys (revoked and expired included),
// newest first.
func (s *APIKeys) ListByUser(ctx context.Context, userID string) ([]APIKey, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+apiKeyColumns+` FROM api_keys WHERE user_id = $1 ORDER BY created_at DESC, id DESC`,
		userID)
	if err != nil {
		return nil, fmt.Errorf("list api keys: %w", err)
	}
	defer rows.Close()
	var out []APIKey
	for rows.Next() {
		k, err := scanAPIKey(rows)
		if err != nil {
			return nil, fmt.Errorf("list api keys: %w", err)
		}
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list api keys: %w", err)
	}
	return out, nil
}

// Revoke soft-revokes one of the user's keys. Reports false when the key
// does not exist, is not theirs, or is already revoked (callers map all
// three to 404 so ownership is never leaked).
func (s *APIKeys) Revoke(ctx context.Context, userID, id string) (bool, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE api_keys SET revoked_at = now()
		 WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL`, id, userID)
	if err != nil {
		return false, fmt.Errorf("revoke api key: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// TouchUsed stamps last_used_at, but only when the stored value is missing
// or at least a minute old, so concurrent replicas cannot stampede writes.
func (s *APIKeys) TouchUsed(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE api_keys SET last_used_at = now()
		 WHERE id = $1 AND revoked_at IS NULL
		   AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute')`, id)
	if err != nil {
		return fmt.Errorf("touch api key: %w", err)
	}
	return nil
}
