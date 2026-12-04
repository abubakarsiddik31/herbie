// Package vaultrotate re-encrypts every vault envelope in the database under
// the ring's primary key, atomically.
package vaultrotate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/abubakarsiddik31/golem-chatbot/internal/vault"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PlaintextBucket is the Report key counting rows that are not envelopes.
const PlaintextBucket = "(plaintext)"

// Options controls a rotation run.
type Options struct {
	// Apply writes the re-encrypted rows. The zero value is a dry run that
	// performs every decrypt/encrypt/verify step and then rolls back.
	Apply bool
	// IncludePlaintext also encrypts rows that hold legacy plaintext.
	IncludePlaintext bool

	beforeUpdate func(table, id string) error
}

// Report counts rows per key id before the run and as they are (Applied) or
// would be (dry run) afterwards.
type Report struct {
	Applied          bool
	Before           map[string]int
	After            map[string]int
	Rotated          int
	SkippedPlaintext int
}

type row struct {
	table string
	id    string
	data  []byte
}

type update struct {
	row
	newData []byte
}

type target struct {
	name   string
	query  string
	update func(ctx context.Context, tx pgx.Tx, id string, data []byte) (int64, error)
}

var targets = []target{
	{
		name:  "user_provider_keys",
		query: `SELECT user_id::text || '/' || provider, encrypted_key FROM user_provider_keys ORDER BY user_id, provider FOR UPDATE`,
		update: func(ctx context.Context, tx pgx.Tx, id string, data []byte) (int64, error) {
			userID, provider, _ := strings.Cut(id, "/")
			tag, err := tx.Exec(ctx,
				`UPDATE user_provider_keys SET encrypted_key = $3 WHERE user_id = $1::uuid AND provider = $2`,
				userID, provider, data)
			return tag.RowsAffected(), err
		},
	},
	{
		name:  "workflow_credentials",
		query: `SELECT id::text, data FROM workflow_credentials ORDER BY id FOR UPDATE`,
		update: func(ctx context.Context, tx pgx.Tx, id string, data []byte) (int64, error) {
			tag, err := tx.Exec(ctx, `UPDATE workflow_credentials SET data = $2 WHERE id = $1::uuid`, id, data)
			return tag.RowsAffected(), err
		},
	},
}

// Run re-encrypts, in one transaction, every row of user_provider_keys and
// workflow_credentials that is not already under ring's primary key. Any
// failure rolls everything back. updated_at is left untouched. The returned
// Report is populated as far as the run got, even on error.
func Run(ctx context.Context, pool *pgxpool.Pool, ring *vault.Ring, opts Options) (Report, error) {
	rep := newReport()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return rep, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
		return rep, fmt.Errorf("set lock timeout: %w", err)
	}
	if _, err := tx.Exec(ctx, `LOCK TABLE user_provider_keys, workflow_credentials IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return rep, fmt.Errorf("lock tables: %w", err)
	}

	all := make([][]row, len(targets))
	for i, t := range targets {
		rows, err := fetch(ctx, tx, t)
		if err != nil {
			return rep, err
		}
		all[i] = rows
		for _, r := range rows {
			rep.Before[bucket(r.data)]++
		}
	}

	var updates [][]update
	for _, rows := range all {
		ups, err := plan(ring, rows, opts, &rep)
		if err != nil {
			return rep, err
		}
		updates = append(updates, ups)
	}

	if !opts.Apply {
		return rep, nil
	}

	for i, ups := range updates {
		t := targets[i]
		for _, u := range ups {
			if opts.beforeUpdate != nil {
				if err := opts.beforeUpdate(u.table, u.id); err != nil {
					return rep, fmt.Errorf("%s row %s: %w", u.table, u.id, err)
				}
			}
			n, err := t.update(ctx, tx, u.id, u.newData)
			if err != nil {
				return rep, fmt.Errorf("%s row %s: update: %w", u.table, u.id, err)
			}
			if n != 1 {
				return rep, fmt.Errorf("%s row %s: update affected %d rows, want 1", u.table, u.id, n)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return rep, fmt.Errorf("commit: %w", err)
	}
	rep.Applied = true
	return rep, nil
}

func newReport() Report {
	return Report{Before: map[string]int{}, After: map[string]int{}}
}

func fetch(ctx context.Context, tx pgx.Tx, t target) ([]row, error) {
	rs, err := tx.Query(ctx, t.query)
	if err != nil {
		return nil, fmt.Errorf("%s: select: %w", t.name, err)
	}
	defer rs.Close()
	var out []row
	for rs.Next() {
		r := row{table: t.name}
		if err := rs.Scan(&r.id, &r.data); err != nil {
			return nil, fmt.Errorf("%s: scan: %w", t.name, err)
		}
		out = append(out, r)
	}
	if err := rs.Err(); err != nil {
		return nil, fmt.Errorf("%s: select: %w", t.name, err)
	}
	return out, nil
}

func bucket(data []byte) string {
	if id, ok := vault.KeyID(json.RawMessage(data)); ok {
		return id
	}
	return PlaintextBucket
}

// plan decides what each row needs and prepares, then verifies, its
// replacement. It performs no I/O so a failure leaves nothing half-written.
func plan(ring *vault.Ring, rows []row, opts Options, rep *Report) ([]update, error) {
	var ups []update
	for _, r := range rows {
		raw := json.RawMessage(r.data)
		_, isEnvelope := vault.KeyID(raw)

		switch {
		case !isEnvelope && !opts.IncludePlaintext:
			rep.SkippedPlaintext++
			rep.After[PlaintextBucket]++
			continue
		case isEnvelope && !ring.NeedsRotation(raw):
			if _, err := ring.DecryptStrict(raw); err != nil {
				return nil, fmt.Errorf("%s row %s: decrypt: %w", r.table, r.id, err)
			}
			rep.After[ring.PrimaryID()]++
			continue
		}

		var plain []byte
		if isEnvelope {
			p, err := ring.DecryptStrict(raw)
			if err != nil {
				return nil, fmt.Errorf("%s row %s: decrypt: %w", r.table, r.id, err)
			}
			plain = p
		} else {
			plain = r.data
		}

		enc, err := ring.Encrypt(plain)
		if err != nil {
			return nil, fmt.Errorf("%s row %s: encrypt: %w", r.table, r.id, err)
		}
		check, err := ring.DecryptStrict(enc)
		if err != nil {
			return nil, fmt.Errorf("%s row %s: verify decrypt: %w", r.table, r.id, err)
		}
		if !bytes.Equal(check, plain) {
			return nil, fmt.Errorf("%s row %s: %w", r.table, r.id, ErrVerifyMismatch)
		}

		ups = append(ups, update{row: r, newData: enc})
		rep.Rotated++
		rep.After[ring.PrimaryID()]++
	}
	return ups, nil
}

// ErrVerifyMismatch means a re-encrypted value did not decrypt back to the
// original plaintext; the run is aborted without writing.
var ErrVerifyMismatch = errors.New("re-encrypted value does not round-trip")
