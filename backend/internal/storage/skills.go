package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Skill is one piece of written know-how: when to use it (Description) and
// the markdown Steps a bot follows. Source records who wrote it.
type Skill struct {
	ID          string
	UserID      string
	Name        string
	Description string
	Steps       string
	Source      string // "user" or "bot"
	Enabled     bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Skill sources.
const (
	SkillSourceUser = "user"
	SkillSourceBot  = "bot"
)

// ErrSkillLimit reports that the per-user skill limit is reached.
var ErrSkillLimit = errors.New("skill limit reached")

// Skills is the Postgres-backed skills library.
type Skills struct{ pool *pgxpool.Pool }

func NewSkills(pool *pgxpool.Pool) *Skills { return &Skills{pool: pool} }

const skillColumns = `id::text, user_id::text, name, description, steps, source, enabled, created_at, updated_at`

func scanSkill(row pgx.Row) (Skill, error) {
	var s Skill
	err := row.Scan(&s.ID, &s.UserID, &s.Name, &s.Description, &s.Steps, &s.Source, &s.Enabled, &s.CreatedAt, &s.UpdatedAt)
	return s, err
}

// Create inserts a skill under a per-user advisory lock so the limit cannot be
// exceeded by concurrent requests. A name already used by the user (case
// insensitive) surfaces as ErrDuplicate; a full library as ErrSkillLimit.
func (s *Skills) Create(ctx context.Context, sk Skill, limit int) (Skill, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Skill{}, fmt.Errorf("begin skill: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1)::bigint)`, "skills:"+sk.UserID); err != nil {
		return Skill{}, fmt.Errorf("lock skills: %w", err)
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM skills WHERE user_id = $1`, sk.UserID).Scan(&n); err != nil {
		return Skill{}, fmt.Errorf("count skills: %w", err)
	}
	if limit > 0 && n >= limit {
		return Skill{}, ErrSkillLimit
	}
	source := sk.Source
	if source == "" {
		source = SkillSourceUser
	}
	out, err := scanSkill(tx.QueryRow(ctx,
		`INSERT INTO skills (user_id, name, description, steps, source, enabled)
		 VALUES ($1, $2, $3, $4, $5, $6)
		 RETURNING `+skillColumns,
		sk.UserID, SanitizeText(sk.Name), SanitizeText(sk.Description), SanitizeText(sk.Steps), source, sk.Enabled))
	if err != nil {
		if isDuplicate(err) {
			return Skill{}, ErrDuplicate
		}
		return Skill{}, fmt.Errorf("create skill: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Skill{}, fmt.Errorf("commit skill: %w", err)
	}
	return out, nil
}

// List returns the user's skills, most recently updated first.
func (s *Skills) List(ctx context.Context, userID string) ([]Skill, error) {
	return s.query(ctx, `SELECT `+skillColumns+` FROM skills WHERE user_id = $1 ORDER BY updated_at DESC, name`, userID)
}

// ListEnabled returns only the skills a run may use.
func (s *Skills) ListEnabled(ctx context.Context, userID string) ([]Skill, error) {
	return s.query(ctx, `SELECT `+skillColumns+` FROM skills WHERE user_id = $1 AND enabled ORDER BY updated_at DESC, name`, userID)
}

func (s *Skills) query(ctx context.Context, sql string, args ...any) ([]Skill, error) {
	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("list skills: %w", err)
	}
	defer rows.Close()
	var out []Skill
	for rows.Next() {
		sk, err := scanSkill(rows)
		if err != nil {
			return nil, fmt.Errorf("scan skill: %w", err)
		}
		out = append(out, sk)
	}
	return out, rows.Err()
}

// Get loads one skill; foreign or unknown IDs surface as ErrNotFound.
func (s *Skills) Get(ctx context.Context, id, userID string) (Skill, error) {
	sk, err := scanSkill(s.pool.QueryRow(ctx,
		`SELECT `+skillColumns+` FROM skills WHERE id = $1 AND user_id = $2`, id, userID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Skill{}, ErrNotFound
		}
		return Skill{}, fmt.Errorf("get skill: %w", err)
	}
	return sk, nil
}

// SkillPatch carries the optional fields of an update; nil = unchanged.
type SkillPatch struct {
	Name        *string
	Description *string
	Steps       *string
	Enabled     *bool
}

// Update applies the non-nil fields. Unknown or foreign IDs surface as
// ErrNotFound; a name collision as ErrDuplicate.
func (s *Skills) Update(ctx context.Context, id, userID string, p SkillPatch) (Skill, error) {
	sk, err := scanSkill(s.pool.QueryRow(ctx,
		`UPDATE skills SET
		   name = COALESCE($3, name),
		   description = COALESCE($4, description),
		   steps = COALESCE($5, steps),
		   enabled = COALESCE($6, enabled),
		   updated_at = now()
		 WHERE id = $1 AND user_id = $2
		 RETURNING `+skillColumns,
		id, userID, sanitizePtr(p.Name), sanitizePtr(p.Description), sanitizePtr(p.Steps), p.Enabled))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Skill{}, ErrNotFound
		}
		if isDuplicate(err) {
			return Skill{}, ErrDuplicate
		}
		return Skill{}, fmt.Errorf("update skill: %w", err)
	}
	return sk, nil
}

// Delete removes a skill; unknown or foreign IDs surface as ErrNotFound.
func (s *Skills) Delete(ctx context.Context, id, userID string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM skills WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil {
		return fmt.Errorf("delete skill: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Count returns how many skills the user has.
func (s *Skills) Count(ctx context.Context, userID string) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM skills WHERE user_id = $1`, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count skills: %w", err)
	}
	return n, nil
}
