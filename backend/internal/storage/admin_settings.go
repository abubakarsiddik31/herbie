package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ProviderSetting is one provider's admin override. Encrypted is nil when no
// server key is stored (the environment key, if any, applies).
type ProviderSetting struct {
	Provider  string
	Enabled   bool
	Encrypted []byte
	UpdatedAt time.Time
}

type ProviderSettings struct{ pool *pgxpool.Pool }

func NewProviderSettings(pool *pgxpool.Pool) *ProviderSettings { return &ProviderSettings{pool: pool} }

func (s *ProviderSettings) List(ctx context.Context) ([]ProviderSetting, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT provider, enabled, encrypted_key, updated_at FROM provider_settings ORDER BY provider`)
	if err != nil {
		return nil, fmt.Errorf("list provider settings: %w", err)
	}
	defer rows.Close()
	var out []ProviderSetting
	for rows.Next() {
		var p ProviderSetting
		if err := rows.Scan(&p.Provider, &p.Enabled, &p.Encrypted, &p.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan provider setting: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetEnabled flips the provider switch, creating the row when needed.
func (s *ProviderSettings) SetEnabled(ctx context.Context, provider string, enabled bool, actorID string) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO provider_settings (provider, enabled, updated_by)
		 VALUES ($1, $2, NULLIF($3, '')::uuid)
		 ON CONFLICT (provider)
		 DO UPDATE SET enabled = EXCLUDED.enabled, updated_by = EXCLUDED.updated_by, updated_at = now()`,
		provider, enabled, actorID)
	if err != nil {
		return fmt.Errorf("set provider enabled: %w", err)
	}
	return nil
}

// SetKey stores the vault-encrypted server key, creating the row when needed.
func (s *ProviderSettings) SetKey(ctx context.Context, provider string, encrypted []byte, actorID string) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO provider_settings (provider, encrypted_key, updated_by)
		 VALUES ($1, $2, NULLIF($3, '')::uuid)
		 ON CONFLICT (provider)
		 DO UPDATE SET encrypted_key = EXCLUDED.encrypted_key, updated_by = EXCLUDED.updated_by, updated_at = now()`,
		provider, encrypted, actorID)
	if err != nil {
		return fmt.Errorf("set provider key: %w", err)
	}
	return nil
}

// ClearKey removes the stored key; ErrNotFound when none was stored.
func (s *ProviderSettings) ClearKey(ctx context.Context, provider, actorID string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE provider_settings SET encrypted_key = NULL, updated_by = NULLIF($2, '')::uuid, updated_at = now()
		 WHERE provider = $1 AND encrypted_key IS NOT NULL`, provider, actorID)
	if err != nil {
		return fmt.Errorf("clear provider key: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

type AppSettings struct{ pool *pgxpool.Pool }

func NewAppSettings(pool *pgxpool.Pool) *AppSettings { return &AppSettings{pool: pool} }

// Get returns the stored JSON document, or ErrNotFound.
func (s *AppSettings) Get(ctx context.Context, key string) ([]byte, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, key).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get app setting: %w", err)
	}
	return raw, nil
}

func (s *AppSettings) Set(ctx context.Context, key string, value []byte, actorID string) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO app_settings (key, value, updated_by)
		 VALUES ($1, $2, NULLIF($3, '')::uuid)
		 ON CONFLICT (key)
		 DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = now()`,
		key, value, actorID)
	if err != nil {
		return fmt.Errorf("set app setting: %w", err)
	}
	return nil
}
