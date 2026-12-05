package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/abubakarsiddik31/golem"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/rag"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/telemetry"
	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/tool"
)

const (
	minCompareModels = 2
	maxCompareModels = 4
)

type compareResult struct {
	Model        string  `json:"model"`
	MessageID    string  `json:"messageId,omitempty"`
	Content      string  `json:"content,omitempty"`
	InputTokens  int     `json:"inputTokens"`
	OutputTokens int     `json:"outputTokens"`
	CostUSD      float64 `json:"costUsd"`
	Error        string  `json:"error,omitempty"`
}

type compareResponse struct {
	PromptMessageID string          `json:"promptMessageId"`
	Results         []compareResult `json:"results"`
}

// discardSink ignores streamed progress: compare runs to completion and
// returns the final answers as JSON.
type discardSink struct{}

func (discardSink) Delta(string) error   { return nil }
func (discardSink) ModelStart()          {}
func (discardSink) ModelEnd(int, int)    {}
func (discardSink) ToolStart(string)     {}
func (discardSink) ToolEnd(string, bool) {}

// handleCompare runs one prompt against 2–4 models, persisting one assistant
// sibling per model under a single user row. The client picks a winner by
// activating that message through the existing branch endpoint.
func (s *Server) handleCompare(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	convID := r.PathValue("id")
	ctx := r.Context()
	var req struct {
		Content         string       `json:"content"`
		Images          []imageInput `json:"images"`
		ClientMessageID string       `json:"clientMessageId"`
		Models          []string     `json:"models"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	req.Content = storage.SanitizeText(req.Content)
	if strings.TrimSpace(req.Content) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "content is required")
		return
	}
	if runes := []rune(req.Content); len(runes) > maxPromptChars {
		req.Content = string(runes[:maxPromptChars]) + "\n\n[input auto-compacted: truncated at 1,000,000 characters]"
	}
	if len(req.Models) < minCompareModels || len(req.Models) > maxCompareModels {
		writeError(w, http.StatusBadRequest, "bad_request", "choose 2–4 models to compare")
		return
	}
	available := map[string]bool{}
	for _, spec := range chat.Available(s.providerKeysFor(ctx, userID)) {
		available[spec.ID] = true
	}
	seen := map[string]bool{}
	for _, id := range req.Models {
		if id == chat.AutoModelID {
			writeError(w, http.StatusBadRequest, "bad_request", "the auto alias cannot be compared")
			return
		}
		if _, ok := chat.FindModel(id); !ok {
			writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("model %q cannot be compared", id))
			return
		}
		if len(available) > 0 && !available[id] {
			writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("model %q has no configured provider key", id))
			return
		}
		if seen[id] {
			writeError(w, http.StatusBadRequest, "bad_request", "models must be distinct")
			return
		}
		seen[id] = true
	}
	parts, err := decodeImages(req.Images)
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	req.ClientMessageID = strings.TrimSpace(storage.SanitizeText(req.ClientMessageID))
	if strings.ContainsRune(req.ClientMessageID, 0) || len([]rune(req.ClientMessageID)) > 100 {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid clientMessageId")
		return
	}

	conv, err := s.deps.Convos.ByID(ctx, convID, userID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "conversation not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not load conversation")
		return
	}
	if blockedByBotConversation(w, conv) {
		return
	}
	if s.blockedByPendingApproval(w, ctx, convID, userID) {
		return
	}
	if req.ClientMessageID != "" {
		if _, derr := s.deps.Msgs.ByClientMessageID(ctx, convID, userID, req.ClientMessageID); derr == nil {
			writeError(w, http.StatusConflict, "duplicate_send", "this message was already sent")
			return
		} else if !errors.Is(derr, storage.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "internal", "could not check message")
			return
		}
	}
	release, ok := s.beginRun(convID)
	if !ok {
		s.blockedByActiveRun(w, convID)
		return
	}
	defer release()

	spec := s.runSpecFor(ctx, conv)
	// Admission is per model, but the first model is gated before the prompt
	// row exists so a refused compare leaves no orphan prompt behind.
	firstSpec := spec
	firstSpec.Model = req.Models[0]
	firstRelease, ok := s.admitRun(w, ctx, userID, &firstSpec)
	if !ok {
		return
	}
	defer func() { firstRelease() }()
	if n, err := s.deps.Convos.CountMessages(ctx, convID, userID); err == nil && n == 0 {
		_ = s.deps.Convos.SetHeuristicTitle(ctx, convID, userID, deriveConversationTitle(req.Content))
	}
	rows, err := s.deps.Msgs.ForConversation(ctx, convID, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load history")
		return
	}
	leaf, err := s.resolveActiveLeaf(ctx, conv, rows)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load history")
		return
	}
	path, err := s.pathToLeaf(ctx, convID, userID, leaf)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load history")
		return
	}
	history := historyFrom(path, len(path))
	spec, history, _ = s.maybeCompact(ctx, userID, convID, spec, history)
	// Compare uses only read-only retrieval tools: side-effecting user tools,
	// workflows, MCP, memory writes, and calendar actions must not run 2–4×.
	var tools []tool.Tool[chat.Deps]
	if s.deps.RagSearch != nil && spec.RagEnabled {
		hasDocs := true
		if s.deps.Docs != nil {
			if docs, derr := s.deps.Docs.List(ctx, userID); derr == nil && len(docs) == 0 {
				hasDocs = false
			}
		}
		if hasDocs {
			tools = append(tools, chat.SearchTool(), chat.ListDocumentsTool(), chat.ReadDocumentTool())
		}
	}
	s.unarchiveForTurn(ctx, conv)
	promptID, err := s.deps.Msgs.Add(ctx, storage.Message{
		ConversationID: convID, UserID: userID, Role: string(model.RoleUser),
		ClientMessageID: req.ClientMessageID,
		Content:         req.Content,
		Data:            mustJSON(model.Message{Role: model.RoleUser, Content: req.Content, Parts: parts}),
		ParentID:        leaf,
	})
	if err != nil {
		if errors.Is(err, storage.ErrDuplicate) {
			writeError(w, http.StatusConflict, "duplicate_send", "this message was already sent")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not store message")
		return
	}
	if err := s.deps.Convos.SetActiveLeaf(ctx, convID, userID, promptID); err != nil {
		s.deps.Log.Error("compare set active leaf", "err", err)
	}
	known := knownRows(path)
	out := compareResponse{PromptMessageID: promptID}
	successes := 0
	for i, modelID := range req.Models {
		runSpec := spec
		runSpec.Model = modelID
		release := firstRelease
		if i == 0 {
			runSpec = firstSpec
		} else {
			var denial *budgetDenial
			if release, denial = s.admit(ctx, userID, &runSpec); denial != nil {
				reason := denial.message
				if denial.status == http.StatusTooManyRequests {
					reason = "budget reached"
				}
				for _, rest := range req.Models[i:] {
					out.Results = append(out.Results, compareResult{Model: rest, Error: reason})
				}
				break
			}
		}
		result, cancelled := s.compareModel(ctx, userID, convID, projectScope(conv), runSpec, history, tools, req.Content, parts, known, promptID, release)
		if cancelled {
			writeError(w, http.StatusRequestTimeout, "cancelled", "compare cancelled")
			return
		}
		if result.Error == "" {
			successes++
		}
		out.Results = append(out.Results, result)
	}
	// Leave the prompt as the active leaf; the client explicitly picks a
	// winner through /activate. Otherwise closing the dialog would silently
	// select whichever model ran last.
	if err := s.deps.Convos.SetActiveLeaf(ctx, convID, userID, promptID); err != nil {
		s.deps.Log.Error("compare restore leaf", "err", err)
	}
	_ = s.deps.Convos.Touch(ctx, convID)
	if successes == 0 {
		writeError(w, http.StatusBadGateway, "comparison_failed", "every model failed")
		return
	}
	s.maybeAutotitle(userID, convID)
	writeJSON(w, http.StatusOK, out)
}

// compareModel runs one model of a comparison. release is called once the
// run's usage has reached the ledger (or the run failed), freeing the
// budget reservation taken for it.
func (s *Server) compareModel(ctx context.Context, userID, convID, projectID string, spec chat.RunSpec, history []model.Message, tools []tool.Tool[chat.Deps], content string, parts []model.Part, known map[string]bool, promptID string, release func()) (compareResult, bool) {
	defer release()
	var sources []rag.Scored
	var sourcesMu sync.Mutex
	deps := s.buildDeps(userID, convID, projectID, &sources, &sourcesMu, nil)
	runStart := time.Now()
	outcome, runErr := s.agentFor(ctx, userID).Run(ctx, deps, history, content, parts, discardSink{}, tools, spec)
	s.observeRun(telemetry.AgentKindChat, runStart, outcome, runErr)
	if runErr != nil {
		s.recordPartialUsage(ctx, userID, convID, spec.Model, runErr)
		if ctx.Err() != nil {
			return compareResult{}, true
		}
		msg := userMessage(runErr)
		if budgetCutoff(spec, runErr) {
			msg = budgetReachedMessage
		}
		return compareResult{Model: spec.Model, Error: msg}, false
	}
	if len(outcome.Pending) > 0 {
		s.recordUsage(ctx, userID, convID, spec.Model, outcome)
		return compareResult{Model: spec.Model, Error: "this model needs tool approval; retry it in a normal chat"}, false
	}
	res, perr := s.persistRunMessages(ctx, userID, convID, spec.Model, outcome.Messages, outcome.Usage, outcome.Requests, false, known, replayedPrefixLen(outcome.Messages), promptID, sourceJSON(sources))
	s.recordUsage(ctx, userID, convID, spec.Model, outcome)
	if perr != nil {
		return compareResult{Model: spec.Model, Error: "could not save the answer"}, false
	}
	cost := s.deps.Rates.ChatCostMicrosFor(spec.Model, outcome.Usage.InputTokens, outcome.Usage.OutputTokens)
	return compareResult{
		Model: spec.Model, MessageID: res.LastAssistantID, Content: outcome.Output,
		InputTokens: outcome.Usage.InputTokens, OutputTokens: outcome.Usage.OutputTokens,
		CostUSD: float64(cost) / 1_000_000,
	}, false
}

func (s *Server) recordUsage(ctx context.Context, userID, convID, modelID string, outcome chat.Outcome) {
	if err := s.deps.Usage.Add(ctx, usageEventFor(userID, convID, modelID, outcome.Usage, outcome.Requests, s.deps.Rates)); err != nil {
		s.deps.Log.Error("record usage", "err", err)
	}
}

// recordPartialUsage meters the tokens a failed run consumed before it
// stopped, from golem's partial evidence, so failures still count.
func (s *Server) recordPartialUsage(ctx context.Context, userID, convID, modelID string, runErr error) {
	var runError *golem.RunError
	if !errors.As(runErr, &runError) || runError.Partial == nil {
		return
	}
	p := runError.Partial
	if p.Usage.InputTokens == 0 && p.Usage.OutputTokens == 0 {
		return
	}
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if err := s.deps.Usage.Add(persistCtx, usageEventFor(userID, convID, modelID, p.Usage, p.Requests, s.deps.Rates)); err != nil {
		s.deps.Log.Error("record partial usage", "err", err)
	}
}
