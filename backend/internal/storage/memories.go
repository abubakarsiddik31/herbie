package storage

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Memory scopes and review states. Bot-scoped memory lives in bot_memories.
const (
	MemoryScopeGlobal  = "global"
	MemoryScopeProject = "project"

	MemoryActive   = "active"
	MemoryProposed = "proposed"
)

type Memory struct {
	ID        string    `json:"id"`
	UserID    string    `json:"userId"`
	Content   string    `json:"content"`
	Pinned    bool      `json:"pinned"`
	Scope     string    `json:"scope"`
	ProjectID *string   `json:"projectId"`
	Status    string    `json:"status"`
	Source    string    `json:"source"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// NewMemory is the input for Create. Zero Scope/Status/Source default to
// global/active/user.
type NewMemory struct {
	Content   string
	Pinned    bool
	Scope     string
	ProjectID *string
	Status    string
	Source    string
}

// MemoryPatch updates a memory; nil fields are left unchanged. Scope and
// ProjectID change together: Scope "project" needs ProjectID, "global" clears it.
type MemoryPatch struct {
	Content   *string
	Pinned    *bool
	Status    *string
	Scope     *string
	ProjectID *string
}

// MemoryKey normalizes content for dedupe: trimmed, whitespace-collapsed, lower-case.
func MemoryKey(content string) string {
	return strings.ToLower(strings.Join(strings.Fields(content), " "))
}

type Memories struct{ pool *pgxpool.Pool }

func NewMemories(pool *pgxpool.Pool) *Memories { return &Memories{pool: pool} }

const memoryCols = `id::text, user_id::text, content, pinned, scope, project_id::text, status, source, created_at, updated_at`

func scanMemory(row interface{ Scan(...any) error }) (Memory, error) {
	var m Memory
	err := row.Scan(&m.ID, &m.UserID, &m.Content, &m.Pinned, &m.Scope, &m.ProjectID, &m.Status, &m.Source, &m.CreatedAt, &m.UpdatedAt)
	return m, err
}

func (m *Memories) query(ctx context.Context, sql string, args ...any) ([]Memory, error) {
	rows, err := m.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("list memories: %w", err)
	}
	defer rows.Close()
	var res []Memory
	for rows.Next() {
		mem, err := scanMemory(rows)
		if err != nil {
			return nil, fmt.Errorf("scan memory: %w", err)
		}
		res = append(res, mem)
	}
	return res, rows.Err()
}

// List returns every memory (active and proposed) for the user, pinned first
// then newest first.
func (m *Memories) List(ctx context.Context, userID string) ([]Memory, error) {
	return m.query(ctx, `SELECT `+memoryCols+` FROM user_memories
		WHERE user_id = $1 ORDER BY pinned DESC, created_at DESC`, userID)
}

// ListActive returns the active memories visible to a run: global ones plus
// those scoped to projectID ("" = no project), pinned first then newest first.
// The project filter compares a typed parameter against the uuid column so
// idx_user_memories_project stays usable (M7).
func (m *Memories) ListActive(ctx context.Context, userID, projectID string) ([]Memory, error) {
	return m.query(ctx, `SELECT `+memoryCols+` FROM user_memories
		WHERE user_id = $1 AND status = 'active'
		  AND (project_id IS NULL OR project_id = $2::uuid)
		ORDER BY pinned DESC, created_at DESC`, userID, uuidParam(projectID))
}

// Create stores a memory, merging into an existing one with the same
// normalized content in the same scope: the existing row is returned
// (created=false), promoted to active/pinned when the new request asks for it.
// A project-scope memory without a project id breaks the table's CHECK
// invariant and returns ErrInvalid so callers answer 4xx, not 500 (M12).
func (m *Memories) Create(ctx context.Context, userID string, in NewMemory) (Memory, bool, error) {
	if in.Scope == "" {
		in.Scope = MemoryScopeGlobal
	}
	if in.Status == "" {
		in.Status = MemoryActive
	}
	if in.Source == "" {
		in.Source = "user"
	}
	if in.Scope == MemoryScopeGlobal {
		in.ProjectID = nil
	}
	if in.Scope == MemoryScopeProject && (in.ProjectID == nil || *in.ProjectID == "") {
		return Memory{}, false, ErrInvalid
	}
	key := MemoryKey(in.Content)
	mem, err := scanMemory(m.pool.QueryRow(ctx,
		`INSERT INTO user_memories (user_id, content, pinned, scope, project_id, status, source, content_key)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		 ON CONFLICT (user_id, COALESCE(project_id, '00000000-0000-0000-0000-000000000000'::uuid), content_key) DO NOTHING
		 RETURNING `+memoryCols,
		userID, in.Content, in.Pinned, in.Scope, in.ProjectID, in.Status, in.Source, key))
	if err == nil {
		return mem, true, nil
	}
	if isCheckViolation(err) {
		return Memory{}, false, ErrInvalid
	}
	if err != pgxErrNoRows {
		return Memory{}, false, fmt.Errorf("create memory: %w", err)
	}
	// Conflict: merge into the existing row. An explicit (active) save accepts
	// a proposal; a pin request sticks; updated_at records the re-affirmation.
	mem, err = scanMemory(m.pool.QueryRow(ctx,
		`UPDATE user_memories SET
		   status = CASE WHEN $4 = 'active' THEN 'active' ELSE status END,
		   pinned = pinned OR $5, updated_at = now()
		 WHERE user_id = $1 AND content_key = $2
		   AND COALESCE(project_id, '00000000-0000-0000-0000-000000000000'::uuid) = COALESCE($3::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
		 RETURNING `+memoryCols,
		userID, key, in.ProjectID, in.Status, in.Pinned))
	if err != nil {
		return Memory{}, false, fmt.Errorf("merge memory: %w", err)
	}
	return mem, false, nil
}

// Update applies a patch to a memory owned by the user. Editing into a
// duplicate of another memory returns ErrDuplicate; a project scope without
// a project id returns ErrInvalid so callers answer 4xx, not 500 (M12).
func (m *Memories) Update(ctx context.Context, userID, memoryID string, p MemoryPatch) (Memory, error) {
	if p.Scope != nil && *p.Scope == MemoryScopeProject && (p.ProjectID == nil || *p.ProjectID == "") {
		return Memory{}, ErrInvalid
	}
	var key *string
	if p.Content != nil {
		k := MemoryKey(*p.Content)
		key = &k
	}
	mem, err := scanMemory(m.pool.QueryRow(ctx,
		`UPDATE user_memories SET
		   content = COALESCE($3, content),
		   content_key = COALESCE($4, content_key),
		   pinned = COALESCE($5, pinned),
		   status = COALESCE($6, status),
		   scope = COALESCE($7, scope),
		   project_id = CASE WHEN $7::text IS NULL THEN project_id WHEN $7 = 'project' THEN $8::uuid ELSE NULL END,
		   updated_at = now()
		 WHERE id = $1 AND user_id = $2
		 RETURNING `+memoryCols,
		memoryID, userID, p.Content, key, p.Pinned, p.Status, p.Scope, p.ProjectID))
	switch {
	case err == nil:
		return mem, nil
	case err == pgxErrNoRows:
		return Memory{}, ErrNotFound
	case isDuplicate(err):
		return Memory{}, ErrDuplicate
	case isCheckViolation(err):
		return Memory{}, ErrInvalid
	}
	return Memory{}, fmt.Errorf("update memory: %w", err)
}

// Delete removes a specific memory if owned by the user.
func (m *Memories) Delete(ctx context.Context, userID, memoryID string) error {
	res, err := m.pool.Exec(ctx,
		`DELETE FROM user_memories WHERE id = $1 AND user_id = $2`, memoryID, userID)
	if err != nil {
		return fmt.Errorf("delete memory: %w", err)
	}
	if res.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteAll clears all memories for the user.
func (m *Memories) DeleteAll(ctx context.Context, userID string) error {
	_, err := m.pool.Exec(ctx, `DELETE FROM user_memories WHERE user_id = $1`, userID)
	if err != nil {
		return fmt.Errorf("clear memories: %w", err)
	}
	return nil
}
