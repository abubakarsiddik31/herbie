package httpapi

import (
	"errors"
	"io"
	"net/http"

	"github.com/abubakarsiddik31/golem-chatbot/internal/chatimport"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem/model"
)

const (
	maxImportBytes         = 64 << 20
	maxImportConversations = 500
)

type importTurn struct{ Role, Content string }

// createImported stores a linear text-only conversation for userID, one
// message chained to the previous, and points the active leaf at the tail.
func (s *Server) createImported(r *http.Request, userID, title string, turns []importTurn) (storage.Conversation, error) {
	ctx := r.Context()
	if rs := []rune(title); len(rs) > 200 {
		title = string(rs[:200])
	}
	manual := "manual"
	conv, err := s.deps.Convos.Create(ctx, userID, title, storage.ConversationPatch{TitleSource: &manual})
	if err != nil {
		return storage.Conversation{}, err
	}
	parent := ""
	for _, t := range turns {
		parent, err = s.deps.Msgs.Add(ctx, storage.Message{
			ConversationID: conv.ID, UserID: userID, ParentID: parent, Role: t.Role, Content: t.Content,
			Data: mustJSON(model.Message{Role: model.Role(t.Role), Content: t.Content}),
		})
		if err != nil {
			_ = s.deps.Convos.Delete(ctx, conv.ID, userID)
			return storage.Conversation{}, err
		}
	}
	if err := s.deps.Convos.SetActiveLeaf(ctx, conv.ID, userID, parent); err != nil {
		_ = s.deps.Convos.Delete(ctx, conv.ID, userID)
		return storage.Conversation{}, err
	}
	if c, err := s.deps.Convos.ByID(ctx, conv.ID, userID); err == nil {
		conv = c
	}
	return conv, nil
}

// handleImportConversations imports the raw conversations.json of a ChatGPT
// or Claude export as the request body.
func (s *Server) handleImportConversations(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxImportBytes))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, "too_large", "export file is too large")
		return
	}
	convs, err := chatimport.Parse(data)
	if errors.Is(err, chatimport.ErrUnrecognized) {
		writeError(w, http.StatusBadRequest, "bad_request", "not a ChatGPT or Claude conversations export")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "could not read the export file")
		return
	}
	if len(convs) > maxImportConversations {
		writeError(w, http.StatusBadRequest, "bad_request", "export has too many conversations; split it and import in parts")
		return
	}
	imported := 0
	for _, c := range convs {
		turns := make([]importTurn, len(c.Turns))
		for i, t := range c.Turns {
			turns[i] = importTurn{Role: t.Role, Content: t.Content}
		}
		title := c.Title
		if title == "" {
			title = "Imported conversation"
		}
		if _, err := s.createImported(r, userID, title, turns); err != nil {
			s.deps.Log.Error("import conversation failed", "err", err)
			writeError(w, http.StatusInternalServerError, "internal", "import stopped early")
			return
		}
		imported++
	}
	writeJSON(w, http.StatusOK, map[string]int{"imported": imported})
}
