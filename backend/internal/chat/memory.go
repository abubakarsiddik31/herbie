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

// RememberToolName is the identifier for the long-term memory tool.
const RememberToolName = "remember"

var rememberSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "fact": {
      "type": "string",
      "description": "One short fact, preference, or detail to remember about the user across conversations."
    },
    "replaces": {
      "type": "string",
      "description": "Bots only: the id (shown in square brackets in your memory) of an existing note this fact updates. Rewrites that note instead of adding a duplicate."
    }
  },
  "required": ["fact"]
}`)

// RememberTool allows the assistant to save facts or preferences into
// long-term memory. In a conversation with a bot (Deps.BotMemory set) the
// fact goes to that bot's own private notes, one fact per note, rewriting
// instead of duplicating; elsewhere it goes to the user's shared memory.
func RememberTool() tool.Tool[Deps] {
	return tool.Tool[Deps]{
		Name:        RememberToolName,
		Description: "Save one fact, preference, or detail to long-term memory. Use when the user explicitly asks you to remember something or shares an enduring detail. If you are a bot this writes to your own private notes (one fact per note, size-capped; the oldest notes are dropped to make room). When a fact you already hold changes, pass replaces with that note's id instead of adding another.",
		Schema:      rememberSchema,
		Timeout:     10 * time.Second,
		MaxRetries:  tool.RetryLimit(1),
		Exec: func(ctx context.Context, deps Deps, args json.RawMessage) (tool.Result, error) {
			var a struct {
				Fact     string `json:"fact"`
				Replaces string `json:"replaces"`
			}
			if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.Fact) == "" {
				return tool.Result{}, &model.ModelRetry{Err: fmt.Errorf(`provide a non-empty "fact" string`)}
			}
			fact := strings.TrimSpace(a.Fact)
			if deps.BotMemory != nil && deps.BotID != "" {
				return rememberForBot(ctx, deps, fact, a.Replaces)
			}
			if deps.SaveMemory == nil {
				return tool.Text("Memory storage is not available."), nil
			}
			if err := deps.SaveMemory(ctx, fact); err != nil {
				return tool.Result{}, fmt.Errorf("save memory: %w", err)
			}
			return tool.Text("Saved to long-term memory: " + fact), nil
		},
	}
}

// rememberForBot writes the fact to the run's own bot notes. The bot id comes
// from Deps, never from the model, so another bot's notes are unreachable.
func rememberForBot(ctx context.Context, deps Deps, fact, replaces string) (tool.Result, error) {
	res, err := deps.BotMemory.Remember(ctx, deps.BotID, fact, replaces)
	if err != nil {
		var rej *BotMemoryRejected
		if errors.As(err, &rej) {
			return tool.Result{}, &model.ModelRetry{Err: rej}
		}
		return tool.Result{}, fmt.Errorf("save memory: %w", err)
	}
	verb := "Saved to your memory"
	if res.Replaced {
		verb = "Updated your memory"
	}
	out := fmt.Sprintf("%s [%s]: %s", verb, res.Note.ShortID(), res.Note.Content)
	if len(res.Evicted) > 0 {
		out += fmt.Sprintf("\nMemory was full (%d/%d bytes), so %d oldest note(s) were dropped: %s",
			res.UsedBytes, res.CapBytes, len(res.Evicted), strings.Join(res.Evicted, " | "))
	}
	return tool.Text(out), nil
}
