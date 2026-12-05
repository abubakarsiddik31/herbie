package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

// botMemoryCap is the byte cap on one bot's private notes.
func (s *Server) botMemoryCap() int {
	if n := s.deps.Cfg.BotMemoryMaxBytes; n > 0 {
		return n
	}
	return storage.DefaultBotMemoryCapBytes
}

func toBotNotes(rows []storage.BotMemory) []chat.BotNote {
	notes := make([]chat.BotNote, len(rows))
	for i, m := range rows {
		notes[i] = chat.BotNote{ID: m.ID, Content: m.Content, UpdatedAt: m.UpdatedAt}
	}
	return notes
}

// botMemoryContext is the memory a bot run's system prompt carries: the
// bot's own notes (nil when the feature is off), size-bounded by the cap.
func (s *Server) botMemoryContext(ctx context.Context, userID, botID string) *chat.BotMemoryContext {
	if s.deps.BotMemories == nil {
		return nil
	}
	mc := &chat.BotMemoryContext{CapBytes: s.botMemoryCap()}
	if rows, err := s.deps.BotMemories.List(ctx, userID, botID); err == nil {
		mc.Notes = toBotNotes(rows)
	}
	return mc
}

// botMemoryOps adapts the store to the remember/forget tools for one user.
// Every call is scoped by the bot id the run carries; ids the model passes
// are resolved only among that bot's own notes.
type botMemoryOps struct {
	store    BotMemoryStore
	userID   string
	capBytes int
}

func (o botMemoryOps) Remember(ctx context.Context, botID, fact, replaces string) (chat.BotRememberResult, error) {
	replaceID := ""
	if strings.TrimSpace(replaces) != "" {
		rows, err := o.store.List(ctx, o.userID, botID)
		if err != nil {
			return chat.BotRememberResult{}, err
		}
		n, err := chat.ResolveBotNote(toBotNotes(rows), replaces)
		if err != nil {
			return chat.BotRememberResult{}, err
		}
		replaceID = n.ID
	}
	res, err := o.store.Save(ctx, storage.BotMemory{BotID: botID, UserID: o.userID, Content: fact},
		storage.BotMemorySaveOpts{ReplaceID: replaceID, CapBytes: o.capBytes, Evict: true})
	if err != nil {
		return chat.BotRememberResult{}, rejectBotMemory(err)
	}
	out := chat.BotRememberResult{
		Note:     chat.BotNote{ID: res.Memory.ID, Content: res.Memory.Content, UpdatedAt: res.Memory.UpdatedAt},
		Replaced: res.Replaced, CapBytes: o.capBytes,
	}
	for _, e := range res.Evicted {
		out.Evicted = append(out.Evicted, e.Content)
	}
	if rows, err := o.store.List(ctx, o.userID, botID); err == nil {
		out.UsedBytes = storage.BotMemoryBytes(rows)
	}
	return out, nil
}

func (o botMemoryOps) Forget(ctx context.Context, botID, ref string) (chat.BotNote, error) {
	rows, err := o.store.List(ctx, o.userID, botID)
	if err != nil {
		return chat.BotNote{}, err
	}
	n, err := chat.ResolveBotNote(toBotNotes(rows), ref)
	if err != nil {
		return chat.BotNote{}, err
	}
	if err := o.store.Delete(ctx, o.userID, botID, n.ID); err != nil {
		return chat.BotNote{}, rejectBotMemory(err)
	}
	return n, nil
}

// rejectBotMemory turns user-fixable storage errors into ones the model can
// retry; anything else stays an internal failure.
func rejectBotMemory(err error) error {
	switch {
	case errors.Is(err, storage.ErrBotMemoryEmpty), errors.Is(err, storage.ErrBotMemoryNoteTooLong):
		return &chat.BotMemoryRejected{Reason: err.Error() + "; keep each note to one short fact"}
	case errors.Is(err, storage.ErrNotFound):
		return &chat.BotMemoryRejected{Reason: "that note no longer exists"}
	}
	return err
}

// botMemoryOpsFor returns the tool backend for a bot run, nil when bot
// memory storage is off.
func (s *Server) botMemoryOpsFor(userID string) chat.BotMemoryOps {
	if s.deps.BotMemories == nil {
		return nil
	}
	return botMemoryOps{store: s.deps.BotMemories, userID: userID, capBytes: s.botMemoryCap()}
}

type botMemoryListDTO struct {
	Memories  []botMemoryDTO `json:"memories"`
	UsedBytes int            `json:"usedBytes"`
	CapBytes  int            `json:"capBytes"`
}

// writeBotMemoryList renders the bot's notes with their size against the cap.
func (s *Server) writeBotMemoryList(w http.ResponseWriter, r *http.Request, userID, botID string) {
	out := botMemoryListDTO{Memories: []botMemoryDTO{}, CapBytes: s.botMemoryCap()}
	if s.deps.BotMemories != nil {
		rows, err := s.deps.BotMemories.List(r.Context(), userID, botID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not list memories")
			return
		}
		out.UsedBytes = storage.BotMemoryBytes(rows)
		for _, m := range rows {
			out.Memories = append(out.Memories, toBotMemoryDTO(m))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// botMemoryWriteError maps a user-initiated write failure to a response.
func botMemoryWriteError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "memory not found")
	case errors.Is(err, storage.ErrBotMemoryEmpty):
		writeError(w, http.StatusBadRequest, "validation_error", "note is empty")
	case errors.Is(err, storage.ErrBotMemoryNoteTooLong):
		writeError(w, http.StatusBadRequest, "validation_error", fmt.Sprintf("note too long (max %d bytes)", storage.MaxBotMemoryNoteBytes))
	case errors.Is(err, storage.ErrBotMemoryFull):
		writeError(w, http.StatusConflict, "memory_full", "this bot's memory is full; delete a note first")
	default:
		writeError(w, http.StatusInternalServerError, "internal", "could not save memory")
	}
}

// saveBotMemoryByUser writes a hand-edited note. Unlike the bot's own
// remember tool it never evicts: the user decides what to delete.
func (s *Server) saveBotMemoryByUser(w http.ResponseWriter, r *http.Request, replaceID string, status int) {
	userID, _ := userIDFrom(r.Context())
	bot, ok := s.botOr404(w, r, userID)
	if !ok {
		return
	}
	if s.deps.BotMemories == nil {
		writeError(w, http.StatusServiceUnavailable, "not_configured", "memories not configured")
		return
	}
	var req struct {
		Content string `json:"content"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	res, err := s.deps.BotMemories.Save(r.Context(),
		storage.BotMemory{BotID: bot.ID, UserID: userID, Content: req.Content},
		storage.BotMemorySaveOpts{ReplaceID: replaceID, CapBytes: s.botMemoryCap()})
	if err != nil {
		botMemoryWriteError(w, err)
		return
	}
	writeJSON(w, status, toBotMemoryDTO(res.Memory))
}

// handleCreateBotMemory adds a note by hand to the bot's private memory.
func (s *Server) handleCreateBotMemory(w http.ResponseWriter, r *http.Request) {
	s.saveBotMemoryByUser(w, r, "", http.StatusCreated)
}

// handleUpdateBotMemory rewrites one of the bot's notes in place.
func (s *Server) handleUpdateBotMemory(w http.ResponseWriter, r *http.Request) {
	s.saveBotMemoryByUser(w, r, r.PathValue("memoryId"), http.StatusOK)
}

// handleDownloadBotMemory serves the bot's notes as one MEMORY.md file.
func (s *Server) handleDownloadBotMemory(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	bot, ok := s.botOr404(w, r, userID)
	if !ok {
		return
	}
	var rows []storage.BotMemory
	if s.deps.BotMemories != nil {
		var err error
		if rows, err = s.deps.BotMemories.List(r.Context(), userID, bot.ID); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not list memories")
			return
		}
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="MEMORY.md"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(renderBotMemoryMarkdown(bot.Name, rows)))
}

// renderBotMemoryMarkdown is the MEMORY.md export: a heading, then one note
// per line, oldest first so the file reads like a log.
func renderBotMemoryMarkdown(botName string, rows []storage.BotMemory) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s memory\n\n", strings.Join(strings.Fields(botName), " "))
	for i := len(rows) - 1; i >= 0; i-- {
		fmt.Fprintf(&b, "- %s\n", rows[i].Content)
	}
	return b.String()
}
