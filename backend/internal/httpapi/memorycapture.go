package httpapi

import (
	"context"
	"strings"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem/model"
)

const (
	memoryCaptureTimeout = 20 * time.Second
	memoryCaptureRunes   = 3000
	memoryCaptureKnown   = 50
)

// MemoryExtractor is the auto-capture seam; *chat.MemoryExtractor is the
// production wiring and tests inject fakes.
type MemoryExtractor interface {
	ModelName() string
	Extract(ctx context.Context, user, assistant string, known []string) ([]string, model.Usage, error)
}

// maybeCaptureMemories schedules one asynchronous capture attempt after a
// finished run. Proposals are stored with status "proposed" and never reach
// the prompt until the user accepts them. Disabled unless an extractor is wired.
func (s *Server) maybeCaptureMemories(userID, convID string) {
	if s.deps.MemoryCapture == nil || s.deps.Memories == nil {
		return
	}
	go s.captureMemories(userID, convID)
}

func (s *Server) captureMemories(userID, convID string) {
	ctx, cancel := context.WithTimeout(context.Background(), memoryCaptureTimeout)
	defer cancel()

	conv, err := s.deps.Convos.ByID(ctx, convID, userID)
	if err != nil || conv.BotID != nil {
		return // bots keep their own compounding memories
	}
	leaf := ""
	if conv.ActiveLeafID != nil {
		leaf = *conv.ActiveLeafID
	}
	if leaf == "" {
		rows, err := s.deps.Msgs.ForConversation(ctx, convID, userID)
		if err != nil {
			return
		}
		leaf = latestRowID(rows)
	}
	path, err := s.pathToLeaf(ctx, convID, userID, leaf)
	if err != nil {
		return
	}
	var user, assistant string
	for i := len(path) - 1; i >= 0 && (user == "" || assistant == ""); i-- {
		switch path[i].Role {
		case string(model.RoleAssistant):
			if assistant == "" {
				assistant = path[i].Content
			}
		case string(model.RoleUser):
			if user == "" {
				user = path[i].Content
			}
		}
	}
	user, assistant = autoTitleInput(user), capRunes(assistant, memoryCaptureRunes)
	user = capRunes(user, memoryCaptureRunes)
	if user == "" || s.budgetBlocked(ctx, userID) {
		return
	}
	existing, err := s.deps.Memories.List(ctx, userID)
	if err != nil {
		return
	}
	known := make([]string, 0, memoryCaptureKnown)
	for _, m := range existing {
		if len(known) < memoryCaptureKnown {
			known = append(known, m.Content)
		}
	}
	facts, usage, err := s.deps.MemoryCapture.Extract(ctx, user, assistant, known)
	if err != nil {
		s.deps.Log.Warn("memory capture failed", "err", err, "conv_id", convID)
		return
	}
	cid := convID
	_ = s.deps.Usage.Add(ctx, storage.UsageEvent{
		UserID: userID, Kind: "memory_capture", Model: s.deps.MemoryCapture.ModelName(),
		ConversationID: &cid, InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens,
		Requests: 1, CostMicros: s.deps.Rates.ChatCostMicrosFor(s.deps.MemoryCapture.ModelName(), usage.InputTokens, usage.OutputTokens),
	})
	for _, f := range facts {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		// Create dedupes against existing memories (active or proposed): a
		// repeat merges instead of re-proposing, and a rejected (deleted)
		// proposal may legitimately come back.
		if _, _, err := s.deps.Memories.Create(ctx, userID, storage.NewMemory{
			Content: f, Status: storage.MemoryProposed, Source: "auto",
		}); err != nil {
			s.deps.Log.Warn("could not store memory proposal", "err", err)
		}
	}
}

func capRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n]))
	}
	return s
}
