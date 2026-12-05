package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/abubakarsiddik31/golem"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem/guard"
	"github.com/abubakarsiddik31/golem/model"
)

// S-14: an output-guard block must not persist the blocked assistant text as
// a normal row — later turns, shares and forks would otherwise reuse it. The
// completed tool exchange still persists so history replays faithfully.
func TestPersistFailureDropsBlockedOutput(t *testing.T) {
	msgs := newFakeMsgs()
	convs := newFakeConvos(msgs)
	usage := newFakeUsage()
	srv := &Server{deps: ServerDeps{
		Msgs: msgs, Convos: convs, Usage: usage,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}}
	conv := convs.mustCreate("u-1", "")
	promptID, err := msgs.Add(context.Background(), storage.Message{
		ConversationID: conv.ID, UserID: "u-1", Role: "user", Content: "question",
		Data: mustJSON(model.Message{Role: model.RoleUser, Content: "question"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	blocked := "your SSN is 123-45-6789"
	runErr := &golem.RunError{
		Stage: golem.StagePolicy,
		Err:   &guard.Blocked{Reason: "personal data"},
		Partial: &golem.PartialResult{
			Messages: []model.Message{
				{Role: model.RoleUser, Content: "question"},
				{Role: model.RoleAssistant, Content: "",
					ToolCalls: []model.ToolCall{{ID: "c1", Name: "web_search", Args: []byte(`{"q":"x"}`)}}},
				{Role: model.RoleTool, Content: "results", ToolCallID: "c1"},
				{Role: model.RoleAssistant, Content: blocked},
			},
			Usage: model.Usage{InputTokens: 9, OutputTokens: 4},
		},
	}
	rec := httptest.NewRecorder()
	sink, _ := newSSESink(rec)
	srv.persistFailure(context.Background(), "u-1", conv.ID, chat.RunSpec{Model: "gemini-3.5-flash"}, promptID, nil, -1, runErr, sink)

	for _, row := range msgs.rows {
		if strings.Contains(row.Content, "SSN") {
			t.Fatalf("blocked text persisted as %s row: %q", row.Role, row.Content)
		}
	}
	var toolRows, callRows int
	for _, row := range msgs.rows {
		if row.Role == "tool" {
			toolRows++
		}
		if row.Role == "assistant" && strings.Contains(string(row.Data), "web_search") {
			callRows++
		}
	}
	if toolRows != 1 || callRows != 1 {
		t.Fatalf("tool exchange lost: tool rows %d, call rows %d (%+v)", toolRows, callRows, msgs.rows)
	}
	if got := userMessage(runErr); !strings.Contains(got, "moderation") {
		t.Fatalf("user message for a policy block = %q", got)
	}
}
