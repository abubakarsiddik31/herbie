package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// AudioClip is a recorded voice message. The bytes live in the object store
// at ObjectKey. MessageID is nil until the message carrying the clip is sent.
type AudioClip struct {
	ID             string
	UserID         string
	ConversationID *string
	MessageID      *string
	ObjectKey      string
	Mime           string
	SizeBytes      int64
	DurationMs     int
	Transcript     string
	CreatedAt      time.Time
}

type AudioClips struct{ pool *pgxpool.Pool }

func NewAudioClips(pool *pgxpool.Pool) *AudioClips { return &AudioClips{pool: pool} }

const audioColumns = `id::text, user_id::text, conversation_id::text, message_id::text, object_key, mime, size_bytes, duration_ms, transcript, created_at`

func scanAudio(row pgx.Row) (AudioClip, error) {
	var c AudioClip
	err := row.Scan(&c.ID, &c.UserID, &c.ConversationID, &c.MessageID, &c.ObjectKey, &c.Mime, &c.SizeBytes, &c.DurationMs, &c.Transcript, &c.CreatedAt)
	return c, err
}

// Create stores a clip row. The caller picks the ID so the object key can
// embed it before the bytes are written.
func (s *AudioClips) Create(ctx context.Context, c AudioClip) (AudioClip, error) {
	c.Transcript = SanitizeText(c.Transcript)
	out, err := scanAudio(s.pool.QueryRow(ctx, `INSERT INTO audio_clips
		(id, user_id, object_key, mime, size_bytes, duration_ms, transcript)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7)
		RETURNING `+audioColumns, c.ID, c.UserID, c.ObjectKey, c.Mime, c.SizeBytes, c.DurationMs, c.Transcript))
	if err != nil {
		return AudioClip{}, fmt.Errorf("create audio clip: %w", err)
	}
	return out, nil
}

// Get returns one of the user's clips.
func (s *AudioClips) Get(ctx context.Context, id, userID string) (AudioClip, error) {
	c, err := scanAudio(s.pool.QueryRow(ctx, `SELECT `+audioColumns+` FROM audio_clips
		WHERE id = $1::uuid AND user_id = $2::uuid`, id, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return AudioClip{}, ErrNotFound
	}
	if err != nil {
		return AudioClip{}, fmt.Errorf("get audio clip: %w", err)
	}
	return c, nil
}

// Unattached returns the user's clips with the given ids that are not yet
// part of a message, in the order requested. Any id that is missing, foreign
// or already attached makes the call return ErrNotFound.
func (s *AudioClips) Unattached(ctx context.Context, userID string, ids []string) ([]AudioClip, error) {
	out := make([]AudioClip, 0, len(ids))
	for _, id := range ids {
		c, err := s.Get(ctx, id, userID)
		if err != nil {
			return nil, err
		}
		if c.MessageID != nil {
			return nil, ErrNotFound
		}
		out = append(out, c)
	}
	return out, nil
}

// Attach binds clips to the message that carries them.
func (s *AudioClips) Attach(ctx context.Context, userID, conversationID, messageID string, ids []string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE audio_clips SET message_id = $3::uuid, conversation_id = $4::uuid
		WHERE user_id = $1::uuid AND id = ANY($2::uuid[]) AND message_id IS NULL`,
		userID, ids, messageID, conversationID)
	if err != nil {
		return fmt.Errorf("attach audio clips: %w", err)
	}
	if int(tag.RowsAffected()) != len(ids) {
		return ErrNotFound
	}
	return nil
}

// ByMessages returns the clips attached to the given messages, keyed by
// message id, oldest first.
func (s *AudioClips) ByMessages(ctx context.Context, userID string, messageIDs []string) (map[string][]AudioClip, error) {
	out := map[string][]AudioClip{}
	if len(messageIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+audioColumns+` FROM audio_clips
		WHERE user_id = $1::uuid AND message_id = ANY($2::uuid[])
		ORDER BY created_at, id`, userID, messageIDs)
	if err != nil {
		return nil, fmt.Errorf("audio clips by messages: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		c, err := scanAudio(rows)
		if err != nil {
			return nil, fmt.Errorf("scan audio clip: %w", err)
		}
		out[*c.MessageID] = append(out[*c.MessageID], c)
	}
	return out, rows.Err()
}

// Delete removes one unattached clip of the user and returns it so the
// caller can drop its object.
func (s *AudioClips) Delete(ctx context.Context, id, userID string) (AudioClip, error) {
	c, err := scanAudio(s.pool.QueryRow(ctx, `DELETE FROM audio_clips
		WHERE id = $1::uuid AND user_id = $2::uuid AND message_id IS NULL RETURNING `+audioColumns, id, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return AudioClip{}, ErrNotFound
	}
	if err != nil {
		return AudioClip{}, fmt.Errorf("delete audio clip: %w", err)
	}
	return c, nil
}

// ObjectKeys lists the object keys of the user's clips in a conversation
// (conversationID) or project (projectID); with both empty it lists all of
// the user's clips. Callers purge the objects before the owning row is
// deleted and cascades the clip rows away.
func (s *AudioClips) ObjectKeys(ctx context.Context, userID, conversationID, projectID string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT object_key FROM audio_clips
		WHERE user_id = $1::uuid
		  AND ($2 = '' OR conversation_id::text = $2)
		  AND ($3 = '' OR conversation_id IN (SELECT id FROM conversations WHERE project_id::text = $3))`,
		userID, conversationID, projectID)
	if err != nil {
		return nil, fmt.Errorf("audio object keys: %w", err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// ExpireUnattached deletes clips that never made it into a message and are
// older than the cutoff, returning their object keys.
func (s *AudioClips) ExpireUnattached(ctx context.Context, before time.Time) ([]string, error) {
	rows, err := s.pool.Query(ctx, `DELETE FROM audio_clips
		WHERE message_id IS NULL AND created_at < $1 RETURNING object_key`, before)
	if err != nil {
		return nil, fmt.Errorf("expire audio clips: %w", err)
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}
