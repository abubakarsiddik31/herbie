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

// GeneratedImage is one gallery entry. The bytes live in the object store at
// ObjectKey. ConversationID and ProjectID record where it was made; both are
// nil for an image generated straight from the gallery outside any chat.
type GeneratedImage struct {
	ID             string
	UserID         string
	ConversationID *string
	ProjectID      *string
	SourceImageID  *string
	ObjectKey      string
	MediaType      string
	SizeBytes      int64
	Prompt         string
	RevisedPrompt  string
	Provider       string
	Model          string
	CreatedAt      time.Time
}

// ImageFilter narrows a gallery listing. Before is the ID of the last image
// of the previous page (keyset pagination, newest first).
type ImageFilter struct {
	ConversationID string
	ProjectID      string
	Before         string
	Limit          int
}

// uuidParam renders an optional ID for a `$1::uuid` parameter: NULL when
// unset, the string when set. Comparing a typed parameter against the uuid
// column keeps the indexes usable; casting the column to ::text does not
// (M7). Callers must hand over valid UUIDs or "".
func uuidParam(v string) any {
	if v == "" {
		return nil
	}
	return v
}

const (
	defaultImageLimit = 60
	maxImageLimit     = 200
)

type Images struct{ pool *pgxpool.Pool }

func NewImages(pool *pgxpool.Pool) *Images { return &Images{pool: pool} }

const imageColumns = `id::text, user_id::text, conversation_id::text, project_id::text, source_image_id::text,
	object_key, media_type, size_bytes, prompt, revised_prompt, provider, model, created_at`

func scanImage(row pgx.Row) (GeneratedImage, error) {
	var g GeneratedImage
	err := row.Scan(&g.ID, &g.UserID, &g.ConversationID, &g.ProjectID, &g.SourceImageID,
		&g.ObjectKey, &g.MediaType, &g.SizeBytes, &g.Prompt, &g.RevisedPrompt, &g.Provider, &g.Model, &g.CreatedAt)
	return g, err
}

// Create stores a gallery row. The caller picks the ID so the object key can
// embed it before the bytes are written.
func (s *Images) Create(ctx context.Context, g GeneratedImage) (GeneratedImage, error) {
	row := s.pool.QueryRow(ctx, `INSERT INTO generated_images
		(id, user_id, conversation_id, project_id, source_image_id, object_key, media_type, size_bytes, prompt, revised_prompt, provider, model)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6, $7, $8, $9, $10, $11, $12)
		RETURNING `+imageColumns,
		g.ID, g.UserID, g.ConversationID, g.ProjectID, g.SourceImageID,
		g.ObjectKey, g.MediaType, g.SizeBytes, g.Prompt, g.RevisedPrompt, g.Provider, g.Model)
	out, err := scanImage(row)
	if err != nil {
		return GeneratedImage{}, fmt.Errorf("create generated image: %w", err)
	}
	return out, nil
}

// Get returns one of the user's images.
func (s *Images) Get(ctx context.Context, id, userID string) (GeneratedImage, error) {
	g, err := scanImage(s.pool.QueryRow(ctx, `SELECT `+imageColumns+` FROM generated_images
		WHERE id = $1::uuid AND user_id = $2::uuid`, id, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return GeneratedImage{}, ErrNotFound
	}
	if err != nil {
		return GeneratedImage{}, fmt.Errorf("get generated image: %w", err)
	}
	return g, nil
}

// List returns the user's images, newest first.
func (s *Images) List(ctx context.Context, userID string, f ImageFilter) ([]GeneratedImage, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = defaultImageLimit
	}
	if limit > maxImageLimit {
		limit = maxImageLimit
	}
	rows, err := s.pool.Query(ctx, `SELECT `+imageColumns+` FROM generated_images
		WHERE user_id = $1::uuid
		  AND ($2::uuid IS NULL OR conversation_id = $2::uuid)
		  AND ($3::uuid IS NULL OR project_id = $3::uuid)
		  AND ($4::uuid IS NULL OR (created_at, id) < (SELECT created_at, id FROM generated_images WHERE id = $4::uuid AND user_id = $1::uuid))
		ORDER BY created_at DESC, id DESC
		LIMIT $5`, userID, uuidParam(f.ConversationID), uuidParam(f.ProjectID), uuidParam(f.Before), limit)
	if err != nil {
		return nil, fmt.Errorf("list generated images: %w", err)
	}
	defer rows.Close()
	var out []GeneratedImage
	for rows.Next() {
		g, err := scanImage(rows)
		if err != nil {
			return nil, fmt.Errorf("scan generated image: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// Delete removes one of the user's images and returns the removed row so the
// caller can drop its object.
func (s *Images) Delete(ctx context.Context, id, userID string) (GeneratedImage, error) {
	g, err := scanImage(s.pool.QueryRow(ctx, `DELETE FROM generated_images
		WHERE id = $1::uuid AND user_id = $2::uuid RETURNING `+imageColumns, id, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return GeneratedImage{}, ErrNotFound
	}
	if err != nil {
		return GeneratedImage{}, fmt.Errorf("delete generated image: %w", err)
	}
	return g, nil
}

// ObjectKeys lists the object keys of the user's images in a conversation
// (conversationID) or project (projectID); with both empty it lists all of the
// user's images. Callers purge the objects before the owning row is deleted
// and cascades the gallery rows away.
func (s *Images) ObjectKeys(ctx context.Context, userID, conversationID, projectID string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT object_key FROM generated_images
		WHERE user_id = $1::uuid
		  AND ($2::uuid IS NULL OR conversation_id = $2::uuid)
		  AND ($3::uuid IS NULL OR project_id = $3::uuid)`, userID, uuidParam(conversationID), uuidParam(projectID))
	if err != nil {
		return nil, fmt.Errorf("list image keys: %w", err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, fmt.Errorf("scan image key: %w", err)
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// ExistingIDs returns which of the given image ids have a gallery row; the
// orphan sweeper uses it to find stored image objects with no row.
func (s *Images) ExistingIDs(ctx context.Context, ids []string) (map[string]struct{}, error) {
	valid := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, err := uuid.Parse(id); err == nil {
			valid = append(valid, id)
		}
	}
	out := make(map[string]struct{}, len(valid))
	for start := 0; start < len(valid); start += 1000 {
		end := min(start+1000, len(valid))
		rows, err := s.pool.Query(ctx, `SELECT id::text FROM generated_images WHERE id = ANY($1::uuid[])`, valid[start:end])
		if err != nil {
			return nil, fmt.Errorf("existing image ids: %w", err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, fmt.Errorf("existing image ids: %w", err)
			}
			out[id] = struct{}{}
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("existing image ids: %w", err)
		}
		rows.Close()
	}
	return out, nil
}
