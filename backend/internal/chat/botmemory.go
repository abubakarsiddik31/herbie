package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/tool"
)

// ForgetToolName deletes one of the bot's own private notes.
const ForgetToolName = "forget"

// DefaultBotMemoryCap mirrors storage.DefaultBotMemoryCapBytes for prompt
// bounding when a caller passes no cap.
const DefaultBotMemoryCap = 4096

// BotNote is one private note in a bot's memory.
type BotNote struct {
	ID        string
	Content   string
	UpdatedAt time.Time
}

// ShortID is the stable handle the model sees for a note ("[a1b2c3d4]") and
// passes back to replace or forget it.
func (n BotNote) ShortID() string { return ShortNoteID(n.ID) }

// ShortNoteID abbreviates a note id to 8 characters.
func ShortNoteID(id string) string {
	id = strings.ReplaceAll(id, "-", "")
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// ResolveBotNote finds the note a short id (or full id) refers to among the
// bot's own notes. Only the bot's notes are ever candidates, so a handle
// from another bot or the shared memory cannot resolve.
func ResolveBotNote(notes []BotNote, ref string) (BotNote, error) {
	ref = strings.ToLower(strings.Trim(strings.TrimSpace(ref), "[]"))
	if ref == "" {
		return BotNote{}, &BotMemoryRejected{Reason: "give the note id shown in square brackets in your memory"}
	}
	var hit []BotNote
	for _, n := range notes {
		if strings.EqualFold(n.ID, ref) || strings.HasPrefix(strings.ReplaceAll(strings.ToLower(n.ID), "-", ""), ref) {
			hit = append(hit, n)
		}
	}
	switch len(hit) {
	case 1:
		return hit[0], nil
	case 0:
		return BotNote{}, &BotMemoryRejected{Reason: fmt.Sprintf("no note of yours has id %q", ref)}
	default:
		return BotNote{}, &BotMemoryRejected{Reason: fmt.Sprintf("id %q matches several notes; use the full 8 characters", ref)}
	}
}

// BotMemoryRejected is a write the model can fix and retry (too long, unknown
// note id); the tool turns it into a ModelRetry.
type BotMemoryRejected struct{ Reason string }

func (e *BotMemoryRejected) Error() string { return e.Reason }

// BotRememberResult reports what a remember call did.
type BotRememberResult struct {
	Note     BotNote
	Replaced bool
	// Evicted holds the content of the oldest notes dropped to stay in the cap.
	Evicted   []string
	UsedBytes int
	CapBytes  int
}

// BotMemoryOps is the bot-scoped note store the remember/forget tools drive.
// Every call is scoped by the run's bot id (Deps.BotID), never by model input,
// so a bot cannot reach another bot's private notes.
type BotMemoryOps interface {
	Remember(ctx context.Context, botID, fact, replaces string) (BotRememberResult, error)
	Forget(ctx context.Context, botID, ref string) (BotNote, error)
}

// BotMemoryContext is what a bot run's system prompt carries about memory.
type BotMemoryContext struct {
	// Notes are the bot's private notes, most recently written first.
	Notes []BotNote
	// CapBytes bounds the rendered block; <= 0 uses DefaultBotMemoryCap.
	CapBytes int
}

// BotMemoryBlock renders the bot's private notes as a delimited,
// size-bounded block: notes are added most-recent-first until the byte cap
// would be exceeded (a smaller older note may still fit). The delimiter is
// defanged inside note text so a note cannot close the block early.
func BotMemoryBlock(mc BotMemoryContext) string {
	capBytes := mc.CapBytes
	if capBytes <= 0 {
		capBytes = DefaultBotMemoryCap
	}
	var b strings.Builder
	fmt.Fprintf(&b, "<bot_memory scope=\"private\" cap_bytes=\"%d\">\n", capBytes)
	b.WriteString("Your private notes (only you read and write these; the user can edit or delete them). ")
	b.WriteString("One fact per note, most recent first. When a fact changes, call remember with replaces=<id> instead of adding a second note; call forget when a note stops being true.\n")
	used, shown := 0, 0
	for _, n := range mc.Notes {
		content := strings.ReplaceAll(n.Content, "</bot_memory", "< /bot_memory")
		if used+len(n.Content) > capBytes {
			continue
		}
		used += len(n.Content)
		shown++
		fmt.Fprintf(&b, "- [%s] %s\n", n.ShortID(), content)
	}
	if shown == 0 {
		b.WriteString("(no notes yet)\n")
	}
	b.WriteString("</bot_memory>")
	return b.String()
}

var forgetSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "id": {
      "type": "string",
      "description": "The id of one of your own notes, shown in square brackets in your memory, e.g. a1b2c3d4."
    }
  },
  "required": ["id"]
}`)

// ForgetTool deletes one of the bot's own private notes. It is only
// registered for bot runs and never touches shared or other bots' memory.
func ForgetTool() tool.Tool[Deps] {
	return tool.Tool[Deps]{
		Name:        ForgetToolName,
		Description: "Delete one of your own private memory notes that is no longer true or useful. Use the id shown in square brackets in your memory.",
		Schema:      forgetSchema,
		Timeout:     10 * time.Second,
		MaxRetries:  tool.RetryLimit(1),
		Exec: func(ctx context.Context, deps Deps, args json.RawMessage) (tool.Result, error) {
			var a struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.ID) == "" {
				return tool.Result{}, &model.ModelRetry{Err: fmt.Errorf(`provide the note "id"`)}
			}
			if deps.BotMemory == nil || deps.BotID == "" {
				return tool.Text("Bot memory is not available."), nil
			}
			note, err := deps.BotMemory.Forget(ctx, deps.BotID, a.ID)
			if err != nil {
				var rej *BotMemoryRejected
				if errors.As(err, &rej) {
					return tool.Result{}, &model.ModelRetry{Err: rej}
				}
				return tool.Result{}, fmt.Errorf("forget note: %w", err)
			}
			return tool.Text("Forgot: " + note.Content), nil
		},
	}
}
