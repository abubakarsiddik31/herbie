package storage

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// DefaultBotMemoryCapBytes is the total size one bot's private notes may
	// reach (4 KB, like MEMORY.md in rakazo). Self-hosters raise it with
	// BOT_MEMORY_MAX_KB.
	DefaultBotMemoryCapBytes = 4096
	// MaxBotMemoryNoteBytes bounds one note: a note is one fact, not a document.
	MaxBotMemoryNoteBytes = 512
)

var (
	// ErrBotMemoryEmpty is returned for a blank note.
	ErrBotMemoryEmpty = errors.New("bot memory: note is empty")
	// ErrBotMemoryNoteTooLong is returned for a note over the per-note (or
	// per-bot) byte limit; shorten it, it cannot be made to fit by evicting.
	ErrBotMemoryNoteTooLong = errors.New("bot memory: note too long")
	// ErrBotMemoryFull is returned when a user-initiated write would push the
	// bot's notes over their cap. Users never lose notes silently: they free
	// room by deleting. The bot's own remember tool evicts instead.
	ErrBotMemoryFull = errors.New("bot memory: notes are full")
)

// BotMemory is one private note a bot keeps about the user and the job.
type BotMemory struct {
	ID        string
	BotID     string
	UserID    string
	Content   string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// BotMemorySaveOpts shapes one write.
type BotMemorySaveOpts struct {
	// ReplaceID rewrites that note in place (an edit, or the bot revising a
	// fact that changed) instead of adding another.
	ReplaceID string
	// CapBytes is the cap on the bot's total note bytes; <= 0 uses the default.
	CapBytes int
	// Evict drops the oldest other notes to make room (the bot's remember
	// tool). Without it an overflowing write fails with ErrBotMemoryFull.
	Evict bool
}

// BotMemorySaveResult reports what a write did.
type BotMemorySaveResult struct {
	Memory BotMemory
	// Replaced is true when an existing note was rewritten or an identical
	// note refreshed rather than a new one created.
	Replaced bool
	// Evicted lists notes dropped, oldest first, to stay within the cap.
	Evicted []BotMemory
}

// BotMemoryBytes is the total content size of notes, the unit the cap uses.
func BotMemoryBytes(notes []BotMemory) int {
	n := 0
	for _, m := range notes {
		n += len(m.Content)
	}
	return n
}

// NormalizeBotMemory collapses a note to one trimmed line (one fact per note).
func NormalizeBotMemory(content string) string {
	return strings.Join(strings.Fields(content), " ")
}

// BotMemoryPlan is the pure outcome of PlanBotMemorySave: which row to
// touch/update/insert and which others to delete. The DB store applies it in
// one transaction; test fakes apply it to slices.
type BotMemoryPlan struct {
	TargetID string // existing row rewritten or refreshed; "" = insert a new note
	Content  string // normalized content to write
	// DeleteIDs are rows removed: duplicates of the written note, then
	// evictions (oldest first).
	DeleteIDs []string
	Evicted   []BotMemory
}

// IsInsert reports whether the plan adds a new note.
func (p BotMemoryPlan) IsInsert() bool { return p.TargetID == "" }

// PlanBotMemorySave decides how a note lands among a bot's existing notes:
//   - ReplaceID rewrites that note (404 -> ErrNotFound when not the bot's own);
//   - otherwise an existing note with the same normalized text is refreshed,
//     not duplicated;
//   - otherwise a new note is added.
//
// Then, when total bytes exceed the cap, the oldest other notes (by updated
// time) are evicted if opts.Evict, else ErrBotMemoryFull.
func PlanBotMemorySave(existing []BotMemory, content string, opts BotMemorySaveOpts) (BotMemoryPlan, error) {
	content = NormalizeBotMemory(content)
	if content == "" {
		return BotMemoryPlan{}, ErrBotMemoryEmpty
	}
	capBytes := opts.CapBytes
	if capBytes <= 0 {
		capBytes = DefaultBotMemoryCapBytes
	}
	limit := MaxBotMemoryNoteBytes
	if capBytes < limit {
		limit = capBytes
	}
	if len(content) > limit {
		return BotMemoryPlan{}, fmt.Errorf("%w: %d bytes, limit %d", ErrBotMemoryNoteTooLong, len(content), limit)
	}
	key := MemoryKey(content)

	plan := BotMemoryPlan{Content: content}
	var dupes []string
	var target *BotMemory
	if opts.ReplaceID != "" {
		for i := range existing {
			if existing[i].ID == opts.ReplaceID {
				target = &existing[i]
				break
			}
		}
		if target == nil {
			return BotMemoryPlan{}, ErrNotFound
		}
		for _, m := range existing {
			if m.ID != target.ID && MemoryKey(m.Content) == key {
				dupes = append(dupes, m.ID)
			}
		}
	} else {
		for i := range existing {
			if MemoryKey(existing[i].Content) == key {
				target = &existing[i]
				break
			}
		}
	}

	// Project the notes after the write to size the cap check.
	kept := make([]BotMemory, 0, len(existing)+1)
	dropped := map[string]bool{}
	for _, id := range dupes {
		dropped[id] = true
	}
	keepID := ""
	for _, m := range existing {
		if dropped[m.ID] {
			continue
		}
		if target != nil && m.ID == target.ID {
			m.Content = content
			keepID = m.ID
		}
		kept = append(kept, m)
	}
	if target == nil {
		kept = append(kept, BotMemory{Content: content, CreatedAt: time.Now(), UpdatedAt: time.Now()})
	} else {
		plan.TargetID = target.ID
	}

	plan.DeleteIDs = append(plan.DeleteIDs, dupes...)
	if total := BotMemoryBytes(kept); total > capBytes {
		if !opts.Evict {
			return BotMemoryPlan{}, fmt.Errorf("%w: %d of %d bytes used; delete a note to make room", ErrBotMemoryFull, BotMemoryBytes(existing), capBytes)
		}
		order := make([]BotMemory, 0, len(kept))
		for _, m := range kept {
			if m.ID != "" && m.ID != keepID {
				order = append(order, m)
			}
		}
		sort.SliceStable(order, func(i, j int) bool {
			if !order[i].UpdatedAt.Equal(order[j].UpdatedAt) {
				return order[i].UpdatedAt.Before(order[j].UpdatedAt)
			}
			if !order[i].CreatedAt.Equal(order[j].CreatedAt) {
				return order[i].CreatedAt.Before(order[j].CreatedAt)
			}
			return order[i].ID < order[j].ID
		})
		for _, m := range order {
			if total <= capBytes {
				break
			}
			total -= len(m.Content)
			plan.DeleteIDs = append(plan.DeleteIDs, m.ID)
			plan.Evicted = append(plan.Evicted, m)
		}
	}
	return plan, nil
}

type BotMemories struct{ pool *pgxpool.Pool }

func NewBotMemories(pool *pgxpool.Pool) *BotMemories { return &BotMemories{pool: pool} }

const botMemoryCols = `id::text, bot_id::text, user_id::text, content, created_at, updated_at`

func scanBotMemory(row interface{ Scan(...any) error }) (BotMemory, error) {
	var m BotMemory
	err := row.Scan(&m.ID, &m.BotID, &m.UserID, &m.Content, &m.CreatedAt, &m.UpdatedAt)
	return m, err
}

type botMemoryQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func listBotMemories(ctx context.Context, q botMemoryQuerier, userID, botID string, limit int) ([]BotMemory, error) {
	rows, err := q.Query(ctx, `
		SELECT `+botMemoryCols+`
		FROM bot_memories WHERE bot_id=$1 AND user_id=$2
		ORDER BY updated_at DESC, created_at DESC, id LIMIT $3`, botID, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BotMemory
	for rows.Next() {
		mem, err := scanBotMemory(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, mem)
	}
	return out, rows.Err()
}

// botMemoryScanLimit bounds one bot's notes read per write; the cap keeps the
// real count tiny, this only guards rows predating the cap.
const botMemoryScanLimit = 10000

// Save writes one note under the bot's cap (see PlanBotMemorySave) in a
// single transaction. The bot row is locked so concurrent remember calls
// cannot overshoot the cap together; a bot not owned by userID is ErrNotFound.
func (m *BotMemories) Save(ctx context.Context, mem BotMemory, opts BotMemorySaveOpts) (BotMemorySaveResult, error) {
	tx, err := m.pool.Begin(ctx)
	if err != nil {
		return BotMemorySaveResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var lock string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM bots WHERE id=$1 AND user_id=$2 FOR UPDATE`, mem.BotID, mem.UserID).Scan(&lock); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return BotMemorySaveResult{}, ErrNotFound
		}
		return BotMemorySaveResult{}, err
	}
	existing, err := listBotMemories(ctx, tx, mem.UserID, mem.BotID, botMemoryScanLimit)
	if err != nil {
		return BotMemorySaveResult{}, err
	}
	plan, err := PlanBotMemorySave(existing, mem.Content, opts)
	if err != nil {
		return BotMemorySaveResult{}, err
	}
	if len(plan.DeleteIDs) > 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM bot_memories WHERE bot_id=$1 AND user_id=$2 AND id::text = ANY($3::text[])`,
			mem.BotID, mem.UserID, plan.DeleteIDs); err != nil {
			return BotMemorySaveResult{}, err
		}
	}
	key := MemoryKey(plan.Content)
	var out BotMemory
	if plan.IsInsert() {
		out, err = scanBotMemory(tx.QueryRow(ctx, `
			INSERT INTO bot_memories (bot_id, user_id, content, content_key) VALUES ($1,$2,$3,$4)
			RETURNING `+botMemoryCols, mem.BotID, mem.UserID, plan.Content, key))
	} else {
		out, err = scanBotMemory(tx.QueryRow(ctx, `
			UPDATE bot_memories SET content=$3, content_key=$4, updated_at=now()
			WHERE id=$1 AND bot_id=$2 AND user_id=$5
			RETURNING `+botMemoryCols, plan.TargetID, mem.BotID, plan.Content, key, mem.UserID))
	}
	if err != nil {
		return BotMemorySaveResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return BotMemorySaveResult{}, err
	}
	return BotMemorySaveResult{Memory: out, Replaced: !plan.IsInsert(), Evicted: plan.Evicted}, nil
}

// ListRecent returns the bot's notes, most recently written first.
func (m *BotMemories) ListRecent(ctx context.Context, userID, botID string, limit int) ([]BotMemory, error) {
	return listBotMemories(ctx, m.pool, userID, botID, limit)
}

// List returns all of the bot's notes, most recently written first.
func (m *BotMemories) List(ctx context.Context, userID, botID string) ([]BotMemory, error) {
	return listBotMemories(ctx, m.pool, userID, botID, botMemoryScanLimit)
}

func (m *BotMemories) Delete(ctx context.Context, userID, botID, id string) error {
	tag, err := m.pool.Exec(ctx, `DELETE FROM bot_memories WHERE id=$1 AND bot_id=$2 AND user_id=$3`, id, botID, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
