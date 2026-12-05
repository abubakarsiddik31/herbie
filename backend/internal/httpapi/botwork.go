package httpapi

import (
	"context"
	"errors"
	"strings"
	"time"

	"net/http"

	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

// BotWorkStore is the bot work list + follow-up surface; *storage.BotWork
// satisfies it (pin below), tests run against in-memory fakes.
type BotWorkStore interface {
	AddItem(ctx context.Context, it storage.BotWorkItem, maxOpen int) (storage.BotWorkItem, error)
	ListItems(ctx context.Context, userID, botID string) ([]storage.BotWorkItem, error)
	GetItem(ctx context.Context, userID, botID, id string) (storage.BotWorkItem, error)
	UpdateItem(ctx context.Context, userID, botID, id string, p storage.BotWorkPatch) (storage.BotWorkItem, error)
	DeleteItem(ctx context.Context, userID, botID, id string) error
	AddFollowup(ctx context.Context, f storage.BotFollowup, maxPending int) (storage.BotFollowup, error)
	ListFollowups(ctx context.Context, userID, botID string) ([]storage.BotFollowup, error)
	CancelFollowup(ctx context.Context, userID, botID, id string) error
	ListDueFollowups(ctx context.Context, now time.Time) ([]storage.BotFollowup, error)
	ClaimFollowup(ctx context.Context, id string) (bool, error)
	SettleFollowup(ctx context.Context, id, status string) error
	ReleaseFollowup(ctx context.Context, id string) error
}

var _ BotWorkStore = (*storage.BotWork)(nil)

// --- model-facing wiring ---------------------------------------------------

// worklistOpsFor builds the work-list tool backend for one bot run: the bot's
// items, resolved by the short ids the prompt shows, and follow-ups bound to
// the run's conversation.
func (s *Server) worklistOpsFor(userID, botID, convID string) *chat.WorklistOps {
	if s.deps.BotWork == nil {
		return nil
	}
	store := s.deps.BotWork
	resolve := func(ctx context.Context, ref string, openOnly bool) (storage.BotWorkItem, error) {
		ref = strings.ToLower(strings.TrimSpace(ref))
		items, err := store.ListItems(ctx, userID, botID)
		if err != nil {
			return storage.BotWorkItem{}, err
		}
		var match []storage.BotWorkItem
		for _, it := range items {
			if openOnly && it.Status != storage.WorkItemOpen {
				continue
			}
			if ref != "" && strings.HasPrefix(strings.ToLower(it.ID), ref) {
				match = append(match, it)
			}
		}
		switch len(match) {
		case 1:
			return match[0], nil
		case 0:
			return storage.BotWorkItem{}, &chat.WorklistRefusal{Reason: "no matching item " + ref + " on your work list"}
		default:
			return storage.BotWorkItem{}, &chat.WorklistRefusal{Reason: "id " + ref + " matches several items; use more characters"}
		}
	}
	toItem := func(it storage.BotWorkItem) chat.WorkItem { return chat.WorkItem{ID: it.ID, Text: it.Text} }
	return &chat.WorklistOps{
		Add: func(ctx context.Context, text string) (chat.WorkItem, error) {
			it, err := store.AddItem(ctx, storage.BotWorkItem{BotID: botID, UserID: userID, Text: text}, chat.MaxOpenWorkItems)
			if errors.Is(err, storage.ErrWorkItemLimit) {
				return chat.WorkItem{}, &chat.WorklistRefusal{Reason: "your work list is full; complete or remove an item first"}
			}
			return toItem(it), err
		},
		Complete: func(ctx context.Context, ref string) (chat.WorkItem, error) {
			it, err := resolve(ctx, ref, true)
			if err != nil {
				return chat.WorkItem{}, err
			}
			done := true
			up, err := store.UpdateItem(ctx, userID, botID, it.ID, storage.BotWorkPatch{Done: &done})
			return toItem(up), err
		},
		Remove: func(ctx context.Context, ref string) (chat.WorkItem, error) {
			it, err := resolve(ctx, ref, false)
			if err != nil {
				return chat.WorkItem{}, err
			}
			return toItem(it), store.DeleteItem(ctx, userID, botID, it.ID)
		},
		SetFollowup: func(ctx context.Context, ref string, at time.Time, note string) (chat.WorkFollowup, error) {
			it, err := resolve(ctx, ref, true)
			if err != nil {
				return chat.WorkFollowup{}, err
			}
			f, err := store.AddFollowup(ctx, storage.BotFollowup{
				BotID: botID, UserID: userID, ConversationID: convID, ItemID: it.ID, Note: note, DueAt: at,
			}, chat.MaxPendingFollowups)
			if errors.Is(err, storage.ErrFollowupLimit) {
				return chat.WorkFollowup{}, &chat.WorklistRefusal{Reason: "too many pending follow-ups; wait for one to fire or cancel it"}
			}
			return chat.WorkFollowup{ID: f.ID, ItemID: f.ItemID, ItemText: f.ItemText, Note: f.Note, DueAt: f.DueAt}, err
		},
	}
}

// worklistBlockFor renders the bot's outstanding work for its system prompt.
// Fail-open: a store error or an empty list adds nothing.
func (s *Server) worklistBlockFor(ctx context.Context, userID, botID string) string {
	if s.deps.BotWork == nil {
		return ""
	}
	rows, err := s.deps.BotWork.ListItems(ctx, userID, botID)
	if err != nil {
		s.deps.Log.Error("load work list", "err", err, "bot_id", botID)
		return ""
	}
	var items []chat.WorkItem
	for _, it := range rows {
		if it.Status == storage.WorkItemOpen {
			items = append(items, chat.WorkItem{ID: it.ID, Text: it.Text})
		}
	}
	fups, err := s.deps.BotWork.ListFollowups(ctx, userID, botID)
	if err != nil {
		s.deps.Log.Error("load follow-ups", "err", err, "bot_id", botID)
	}
	var pending []chat.WorkFollowup
	for _, f := range fups {
		if f.Status == storage.FollowupPending {
			pending = append(pending, chat.WorkFollowup{ID: f.ID, ItemID: f.ItemID, ItemText: f.ItemText, Note: f.Note, DueAt: f.DueAt})
		}
	}
	return chat.WorklistBlock(time.Now(), items, pending)
}

// --- API -------------------------------------------------------------------

type workItemDTO struct {
	ID          string  `json:"id"`
	BotID       string  `json:"botId"`
	Text        string  `json:"text"`
	Status      string  `json:"status"`
	CreatedAt   string  `json:"createdAt"`
	UpdatedAt   string  `json:"updatedAt"`
	CompletedAt *string `json:"completedAt"`
}

func toWorkItemDTO(it storage.BotWorkItem) workItemDTO {
	return workItemDTO{
		ID: it.ID, BotID: it.BotID, Text: it.Text, Status: it.Status,
		CreatedAt: it.CreatedAt.UTC().Format(timeRFC3339), UpdatedAt: it.UpdatedAt.UTC().Format(timeRFC3339),
		CompletedAt: formatTimePtr(it.CompletedAt),
	}
}

type followupDTO struct {
	ID             string  `json:"id"`
	BotID          string  `json:"botId"`
	ConversationID string  `json:"conversationId"`
	ItemID         string  `json:"itemId"`
	ItemText       string  `json:"itemText"`
	Note           string  `json:"note"`
	DueAt          string  `json:"dueAt"`
	Status         string  `json:"status"`
	CreatedAt      string  `json:"createdAt"`
	FiredAt        *string `json:"firedAt"`
}

func toFollowupDTO(f storage.BotFollowup) followupDTO {
	return followupDTO{
		ID: f.ID, BotID: f.BotID, ConversationID: f.ConversationID, ItemID: f.ItemID, ItemText: f.ItemText,
		Note: f.Note, DueAt: f.DueAt.UTC().Format(timeRFC3339), Status: f.Status,
		CreatedAt: f.CreatedAt.UTC().Format(timeRFC3339), FiredAt: formatTimePtr(f.FiredAt),
	}
}

func (s *Server) workAvailable(w http.ResponseWriter) bool {
	if s.deps.BotWork == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "work list not configured")
		return false
	}
	return true
}

// handleGetWorklist returns the bot's work items (open first) and its
// follow-ups (pending first, then recently settled).
func (s *Server) handleGetWorklist(w http.ResponseWriter, r *http.Request) {
	if !s.workAvailable(w) {
		return
	}
	userID, _ := userIDFrom(r.Context())
	bot, ok := s.botOr404(w, r, userID)
	if !ok {
		return
	}
	items, err := s.deps.BotWork.ListItems(r.Context(), userID, bot.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not list work items")
		return
	}
	fups, err := s.deps.BotWork.ListFollowups(r.Context(), userID, bot.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not list follow-ups")
		return
	}
	outItems := make([]workItemDTO, 0, len(items))
	for _, it := range items {
		outItems = append(outItems, toWorkItemDTO(it))
	}
	outFups := make([]followupDTO, 0, len(fups))
	for _, f := range fups {
		outFups = append(outFups, toFollowupDTO(f))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": outItems, "followups": outFups})
}

func (s *Server) handleAddWorkItem(w http.ResponseWriter, r *http.Request) {
	if !s.workAvailable(w) {
		return
	}
	userID, _ := userIDFrom(r.Context())
	bot, ok := s.botOr404(w, r, userID)
	if !ok {
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	text, err := chat.ValidateWorkText(req.Text)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_text", err.Error())
		return
	}
	it, err := s.deps.BotWork.AddItem(r.Context(), storage.BotWorkItem{BotID: bot.ID, UserID: userID, Text: text}, chat.MaxOpenWorkItems)
	if errors.Is(err, storage.ErrWorkItemLimit) {
		writeError(w, http.StatusBadRequest, "worklist_full", "the work list is full; complete or remove an item first")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not add work item")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"item": toWorkItemDTO(it)})
}

func (s *Server) handleUpdateWorkItem(w http.ResponseWriter, r *http.Request) {
	if !s.workAvailable(w) {
		return
	}
	userID, _ := userIDFrom(r.Context())
	bot, ok := s.botOr404(w, r, userID)
	if !ok {
		return
	}
	var req struct {
		Text   *string `json:"text"`
		Status *string `json:"status"`
	}
	if err := decodeJSON(r, &req); err != nil || (req.Text == nil && req.Status == nil) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	var patch storage.BotWorkPatch
	if req.Text != nil {
		text, err := chat.ValidateWorkText(*req.Text)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_text", err.Error())
			return
		}
		patch.Text = &text
	}
	if req.Status != nil {
		switch *req.Status {
		case storage.WorkItemOpen, storage.WorkItemDone:
			done := *req.Status == storage.WorkItemDone
			patch.Done = &done
		default:
			writeError(w, http.StatusBadRequest, "invalid_status", "status must be open or done")
			return
		}
	}
	it, err := s.deps.BotWork.UpdateItem(r.Context(), userID, bot.ID, r.PathValue("itemId"), patch)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "work item not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not update work item")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": toWorkItemDTO(it)})
}

func (s *Server) handleDeleteWorkItem(w http.ResponseWriter, r *http.Request) {
	if !s.workAvailable(w) {
		return
	}
	userID, _ := userIDFrom(r.Context())
	bot, ok := s.botOr404(w, r, userID)
	if !ok {
		return
	}
	err := s.deps.BotWork.DeleteItem(r.Context(), userID, bot.ID, r.PathValue("itemId"))
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "work item not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not delete work item")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCancelFollowup(w http.ResponseWriter, r *http.Request) {
	if !s.workAvailable(w) {
		return
	}
	userID, _ := userIDFrom(r.Context())
	bot, ok := s.botOr404(w, r, userID)
	if !ok {
		return
	}
	err := s.deps.BotWork.CancelFollowup(r.Context(), userID, bot.ID, r.PathValue("followupId"))
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "follow-up not found or already settled")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not cancel follow-up")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- follow-up scheduler ----------------------------------------------------

// fireDueFollowups runs on the routine scheduler's tick. Each due follow-up
// re-checks its item: done or deleted means it settles quietly (no run, no
// message); still open queues one short background run on the follow-up's
// conversation, where the bot confirms and posts only if it is outstanding.
func (r *botRunner) fireDueFollowups(ctx context.Context) {
	s := r.s
	if s.deps.BotWork == nil || s.deps.BotRuns == nil || s.deps.Convos == nil {
		return
	}
	due, err := s.deps.BotWork.ListDueFollowups(ctx, time.Now())
	if err != nil {
		s.deps.Log.Error("follow-up list", "err", err)
		return
	}
	for _, f := range due {
		s.fireFollowup(ctx, f)
	}
}

func (s *Server) fireFollowup(ctx context.Context, f storage.BotFollowup) {
	store := s.deps.BotWork
	settle := func(status string) {
		if err := store.SettleFollowup(ctx, f.ID, status); err != nil {
			s.deps.Log.Error("follow-up settle", "err", err, "followup_id", f.ID)
		}
	}
	if _, suspended := s.suspended(ctx, f.UserID); suspended {
		settle(storage.FollowupSkipped)
		return
	}
	// The quiet-if-done check: the item decides whether the bot speaks.
	item, err := store.GetItem(ctx, f.UserID, f.BotID, f.ItemID)
	if errors.Is(err, storage.ErrNotFound) || (err == nil && item.Status != storage.WorkItemOpen) {
		settle(storage.FollowupSkipped)
		return
	}
	if err != nil {
		s.deps.Log.Error("follow-up item", "err", err, "followup_id", f.ID)
		return
	}
	bot, err := s.deps.Bots.Get(ctx, f.UserID, f.BotID)
	if errors.Is(err, storage.ErrNotFound) || (err == nil && bot.IsArchived) {
		settle(storage.FollowupCancelled)
		return
	}
	if err != nil {
		s.deps.Log.Error("follow-up bot", "err", err, "followup_id", f.ID)
		return
	}
	if _, err := s.deps.Convos.ByID(ctx, f.ConversationID, f.UserID); errors.Is(err, storage.ErrNotFound) {
		settle(storage.FollowupCancelled)
		return
	} else if err != nil {
		s.deps.Log.Error("follow-up conversation", "err", err, "followup_id", f.ID)
		return
	}
	// A busy or approval-parked conversation defers the follow-up to a later
	// tick instead of consuming it.
	if s.deps.Pending != nil {
		pending, perr := s.deps.Pending.ForConversation(ctx, f.ConversationID, f.UserID)
		if perr != nil || len(pending) > 0 {
			return
		}
	}
	if active, aerr := s.deps.BotRuns.HasActiveForConversation(ctx, f.UserID, f.ConversationID); aerr != nil || active {
		return
	}
	claimed, err := store.ClaimFollowup(ctx, f.ID)
	if err != nil || !claimed {
		return
	}
	if _, err := s.deps.BotRuns.Create(ctx, storage.BotRun{
		BotID: f.BotID, ConversationID: f.ConversationID, UserID: f.UserID,
		Status: "queued", Task: chat.FollowupTask(f.ItemID, item.Text, f.Note), TriggerSource: "followup",
	}); err != nil {
		s.deps.Log.Error("follow-up enqueue", "err", err, "followup_id", f.ID)
		if rerr := store.ReleaseFollowup(ctx, f.ID); rerr != nil {
			s.deps.Log.Error("follow-up release", "err", rerr, "followup_id", f.ID)
		}
		return
	}
	s.WakeBotRunner()
}
