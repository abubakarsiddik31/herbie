package httpapi

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/abubakarsiddik31/golem"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/cost"
	"github.com/abubakarsiddik31/golem-chatbot/internal/mcp"
	"github.com/abubakarsiddik31/golem-chatbot/internal/rag"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/telemetry"
	"github.com/abubakarsiddik31/golem-chatbot/internal/websearch"
	"github.com/abubakarsiddik31/golem-chatbot/internal/workflow"
	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/tool"
)

// The handler depends on store interfaces, not concrete *storage.* types,
// so its tests run offline with in-memory fakes; *storage.Conversations,
// *storage.Messages, and *storage.Usage satisfy them implicitly.
// ConvoStore is the full union the chat and CRUD routes need; the
// var _ ConvoStore = (*storage.Conversations)(nil) below pins the
// production wiring at compile time.
type ConvoStore interface {
	Create(ctx context.Context, userID, title string, patch storage.ConversationPatch) (storage.Conversation, error)
	List(ctx context.Context, userID, q string, pinned, archived bool) ([]storage.Conversation, error)
	ListByProject(ctx context.Context, projectID, userID string) ([]storage.Conversation, error)
	ListByBot(ctx context.Context, botID, userID string) ([]storage.Conversation, error)
	LatestForBot(ctx context.Context, botID, userID string) (storage.Conversation, error)
	LatestIDsByUser(ctx context.Context, userID string) (map[string]string, error)
	ByID(ctx context.Context, id, userID string) (storage.Conversation, error)
	SetHeuristicTitle(ctx context.Context, id, userID, title string) error
	SetAutoTitle(ctx context.Context, id, userID, title string) error
	RenameTitle(ctx context.Context, id, userID, title string) error
	SetPinned(ctx context.Context, id, userID string, pinned bool) error
	SetArchived(ctx context.Context, id, userID string, archived bool) error
	SetActiveLeaf(ctx context.Context, id, userID, leafID string) error
	SetSettings(ctx context.Context, id, userID string, patch storage.ConversationPatch) error
	Summary(ctx context.Context, id, userID string) (storage.ConversationSummary, error)
	SetSummary(ctx context.Context, id, userID, text string, throughID *string) error
	ClearSummary(ctx context.Context, id, userID string) error
	Touch(ctx context.Context, id string) error
	Delete(ctx context.Context, id, userID string) error
	CountMessages(ctx context.Context, id, userID string) (int, error)
}

var _ ConvoStore = (*storage.Conversations)(nil)

type MsgStore interface {
	Add(ctx context.Context, msg storage.Message) (string, error)
	ForConversation(ctx context.Context, convID, userID string) ([]storage.Message, error)
	ByID(ctx context.Context, msgID, userID string) (storage.Message, error)
	PathToLeaf(ctx context.Context, convID, userID, leafID string) ([]storage.Message, error)
	ByClientMessageID(ctx context.Context, convID, userID, clientID string) (storage.Message, error)
	LatestRowID(ctx context.Context, convID, userID string) (string, error)
	DeleteBranch(ctx context.Context, convID, msgID, userID string) error
	CopyPath(ctx context.Context, srcConvID, userID, newConvID string, path []storage.Message) (string, error)
}

type UsageStore interface {
	Add(ctx context.Context, e storage.UsageEvent) error
	Summary(ctx context.Context, userID string, days int) (storage.Summary, error)
	RecordSearch(ctx context.Context, sq storage.SearchQuery) error
}

// PendingStore bridges paused runs (approval-gated tools) to the later
// resume request. ListAll reads rows regardless of status (a resumed
// background bot run reads decisions the approvals endpoint already
// flipped); DeletePendingFor drops a conversation's still-undecided calls
// when a bot run restarts fresh from the queue.
type PendingStore interface {
	Add(ctx context.Context, calls []storage.PendingToolCall) error
	ForConversation(ctx context.Context, convID, userID string) ([]storage.PendingToolCall, error)
	SetStatus(ctx context.Context, userID, callID, status string) error
	ListAll(ctx context.Context, convID, userID string) ([]storage.PendingToolCall, error)
	DeletePendingFor(ctx context.Context, convID, userID string) error
}

var _ PendingStore = (*storage.PendingCalls)(nil)

// ShareStore bridges public conversation links to storage.
type ShareStore interface {
	Share(ctx context.Context, convID, userID, tokenHash string, opts storage.ShareOptions) (bool, error)
	Unshare(ctx context.Context, convID, userID string) error
	State(ctx context.Context, convID, userID string) (storage.ShareState, error)
	Resolve(ctx context.Context, tokenHash string) (storage.ShareLink, error)
}

var _ ShareStore = (*storage.Shares)(nil)

// ProfileStore bridges user-level preferences (global instructions) to
// the profile endpoints and the run builder.
type ProfileStore interface {
	Instructions(ctx context.Context, userID string) (string, error)
	SetInstructions(ctx context.Context, userID, instructions string) error
	GenerationDefaults(ctx context.Context, userID string) (storage.GenerationDefaults, error)
	SetGenerationDefaults(ctx context.Context, userID string, d storage.GenerationDefaults) error
}

var _ ProfileStore = (*storage.Users)(nil)

const maxPromptChars = 1_000_000

// beginRun claims the conversation's run slot. ok is false when another run
// (streamed send/edit/regenerate/approvals or a background bot cycle) already
// holds it; the returned release must be called exactly once on success.
// Single-instance deployment assumption: this in-process registry is the
// only cross-request guard the server needs.
func (s *Server) beginRun(convID string) (release func(), ok bool) {
	if _, loaded := s.runs.LoadOrStore(convID, struct{}{}); loaded {
		return nil, false
	}
	return func() { s.runs.Delete(convID) }, true
}

// runActive reports whether a run currently owns the conversation.
func (s *Server) runActive(convID string) bool {
	_, ok := s.runs.Load(convID)
	return ok
}

// blockedByActiveRun writes the conflict response and reports true when the
// conversation already has an in-flight run.
func (s *Server) blockedByActiveRun(w http.ResponseWriter, convID string) bool {
	if s.runActive(convID) {
		writeError(w, http.StatusConflict, "run_active", "a run is already active on this conversation")
		return true
	}
	return false
}

// blockedByBotConversation writes the conflict response and reports true when
// the conversation is bot-scoped: branch mutations belong to the human chat
// surface, while the runner always appends to the active leaf.
func blockedByBotConversation(w http.ResponseWriter, conv storage.Conversation) bool {
	if conv.BotID != nil {
		writeError(w, http.StatusConflict, "bot_conversation", "branching is not available for bot conversations")
		return true
	}
	return false
}

// resolveActiveLeaf returns the visible leaf, recovering a NULL pointer from
// the newest stored row and persisting it. Recovery never invents a second
// root: a conversation with rows always resumes its latest chain; only a
// truly empty conversation returns "".
func (s *Server) resolveActiveLeaf(ctx context.Context, conv storage.Conversation, rows []storage.Message) (string, error) {
	if conv.ActiveLeafID != nil && *conv.ActiveLeafID != "" {
		return *conv.ActiveLeafID, nil
	}
	if len(rows) == 0 {
		return "", nil
	}
	leaf := latestRowID(rows)
	if leaf == "" {
		return "", nil
	}
	if err := s.deps.Convos.SetActiveLeaf(ctx, conv.ID, conv.UserID, leaf); err != nil {
		return "", err
	}
	return leaf, nil
}

// latestRowID mirrors the storage ordering (created_at, id) for an in-memory
// row set.
func latestRowID(rows []storage.Message) string {
	var best storage.Message
	for _, m := range rows {
		if best.ID == "" || m.CreatedAt.After(best.CreatedAt) ||
			(m.CreatedAt.Equal(best.CreatedAt) && m.ID > best.ID) {
			best = m
		}
	}
	return best.ID
}

// pathToLeaf loads the root→leaf chain for a run. Empty leaf = empty path.
func (s *Server) pathToLeaf(ctx context.Context, convID, userID, leafID string) ([]storage.Message, error) {
	if leafID == "" {
		return nil, nil
	}
	return s.deps.Msgs.PathToLeaf(ctx, convID, userID, leafID)
}

// rowOnPath reports the index of rowID in path, or -1.
func rowOnPath(path []storage.Message, rowID string) int {
	for i, m := range path {
		if m.ID == rowID {
			return i
		}
	}
	return -1
}

// handleRunStatus reports whether a run currently holds this conversation's
// slot, so a reconnecting client can refetch once it is safe.
func (s *Server) handleRunStatus(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	convID := r.PathValue("id")
	if _, err := s.deps.Convos.ByID(r.Context(), convID, userID); err != nil {
		writeError(w, http.StatusNotFound, "not_found", "conversation not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"active": s.runActive(convID)})
}

func (s *Server) handleSendMessage(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	convID := r.PathValue("id")
	var req struct {
		Content         string       `json:"content"`
		Images          []imageInput `json:"images"`
		AudioIDs        []string     `json:"audioIds"`
		ReplyToID       string       `json:"replyToId"`
		ClientMessageID string       `json:"clientMessageId"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid request body")
		return
	}
	req.Content = storage.SanitizeText(req.Content)
	if strings.TrimSpace(req.Content) == "" && len(req.Images) == 0 && len(req.AudioIDs) == 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "content, images or audio is required")
		return
	}
	if len(req.AudioIDs) > maxAudioPerMessage {
		writeError(w, http.StatusBadRequest, "validation_error", fmt.Sprintf("at most %d voice messages per message", maxAudioPerMessage))
		return
	}
	if runes := []rune(req.Content); len(runes) > maxPromptChars {
		req.Content = string(runes[:maxPromptChars]) + "\n\n[input auto-compacted: truncated at 1,000,000 characters]"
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

	ctx := r.Context()
	conv, err := s.deps.Convos.ByID(ctx, convID, userID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "conversation not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not load conversation")
		return
	}
	spec := s.runSpecFor(ctx, conv)

	// Voice messages: the clips must be this user's and still unsent. Their
	// transcripts join the text so the model, search and exports see the words.
	var clips []storage.AudioClip
	if len(req.AudioIDs) > 0 {
		if s.deps.Audio == nil {
			writeError(w, http.StatusBadRequest, "validation_error", "voice messages are not available")
			return
		}
		ids := make([]string, 0, len(req.AudioIDs))
		for _, id := range req.AudioIDs {
			if validUUID(id) == "" {
				writeError(w, http.StatusBadRequest, "validation_error", "invalid audio id")
				return
			}
			ids = append(ids, id)
		}
		clips, err = s.deps.Audio.Unattached(ctx, userID, ids)
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusBadRequest, "validation_error", "a voice message was not found or was already sent")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not load voice messages")
			return
		}
	}

	// Retried sends carry the same client id: return the existing prompt
	// instead of creating a duplicate turn. Checked before quote resolution
	// so a deleted quote target does not mask the duplicate.
	if req.ClientMessageID != "" {
		if _, derr := s.deps.Msgs.ByClientMessageID(ctx, convID, userID, req.ClientMessageID); derr == nil {
			if s.runActive(convID) {
				writeError(w, http.StatusConflict, "run_active", "a run is in progress")
				return
			}
			writeError(w, http.StatusConflict, "duplicate_send", "this message was already sent")
			return
		} else if !errors.Is(derr, storage.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "internal", "could not check message")
			return
		}
	}

	// The quote snapshot comes from the stored target, never the client.
	quoteText := ""
	if req.ReplyToID != "" {
		target, terr := s.deps.Msgs.ByID(ctx, req.ReplyToID, userID)
		if terr != nil || target.ConversationID != convID {
			writeError(w, http.StatusNotFound, "not_found", "quoted message not found")
			return
		}
		quoteText = snapshotQuote(target.Content)
		if quoteText == "" {
			writeError(w, http.StatusBadRequest, "bad_request", "cannot quote an empty message")
			return
		}
	}
	// Raw content stays in messages.content; only the model-facing copy
	// carries the quote block.
	userText := req.Content
	if len(clips) > 0 {
		req.Content = composeAudioContent(userText, clips, false)
	}
	modelContent := composeUserContent(composeAudioContentIf(userText, clips), quoteText)

	// A paused conversation must be resolved before new turns.
	if s.blockedByPendingApproval(w, ctx, convID, userID) {
		return
	}
	// Hold the run slot from before the prompt row is written so a
	// concurrent mutation cannot race the new branch.
	release, ok := s.beginRun(convID)
	if !ok {
		s.blockedByActiveRun(w, convID)
		return
	}
	defer release()
	releaseBudget, ok := s.admitRun(w, ctx, userID, &spec)
	if !ok {
		return
	}
	defer releaseBudget()

	// Auto-title from the first user message.
	if n, err := s.deps.Convos.CountMessages(ctx, convID, userID); err == nil && n == 0 {
		titleText := userText
		if strings.TrimSpace(userText) == "" && len(clips) > 0 {
			titleText = clips[0].Transcript
		}
		_ = s.deps.Convos.SetHeuristicTitle(ctx, convID, userID, deriveConversationTitle(titleText))
	}

	// History is the path to the current leaf; the new prompt becomes its
	// child and the new active leaf. Image parts ride in the payload, so
	// history replay resends them.
	rows, err := s.deps.Msgs.ForConversation(ctx, convID, userID)
	if err != nil {
		s.deps.Log.Error("could not load history", "err", err, "conv_id", convID)
		writeError(w, http.StatusInternalServerError, "internal", "could not load history")
		return
	}
	leaf, err := s.resolveActiveLeaf(ctx, conv, rows)
	if err != nil {
		s.deps.Log.Error("could not resolve active leaf", "err", err, "conv_id", convID)
		writeError(w, http.StatusInternalServerError, "internal", "could not load history")
		return
	}
	path, err := s.pathToLeaf(ctx, convID, userID, leaf)
	if err != nil {
		s.deps.Log.Error("could not load path", "err", err, "conv_id", convID)
		writeError(w, http.StatusInternalServerError, "internal", "could not load history")
		return
	}
	s.unarchiveForTurn(ctx, conv)
	promptID, err := s.deps.Msgs.Add(ctx, storage.Message{
		ConversationID: convID, UserID: userID, Role: string(model.RoleUser),
		ParentID: leaf, ReplyToID: req.ReplyToID, QuoteText: quoteText,
		ClientMessageID: req.ClientMessageID,
		Content:         req.Content,
		Data:            mustJSON(model.Message{Role: model.RoleUser, Content: modelContent, Parts: parts}),
	})
	if err != nil {
		if errors.Is(err, storage.ErrDuplicate) {
			writeError(w, http.StatusConflict, "duplicate_send", "this message was already sent")
			return
		}
		s.deps.Log.Error("could not store message", "err", err, "conv_id", convID)
		writeError(w, http.StatusInternalServerError, "internal", "could not store message")
		return
	}
	if len(clips) > 0 {
		ids := make([]string, len(clips))
		for i, c := range clips {
			ids[i] = c.ID
		}
		if err := s.deps.Audio.Attach(ctx, userID, convID, promptID, ids); err != nil {
			s.deps.Log.Error("could not attach voice messages", "err", err, "conv_id", convID)
		}
	}
	if err := s.deps.Convos.SetActiveLeaf(ctx, convID, userID, promptID); err != nil {
		s.deps.Log.Error("could not set active leaf", "err", err, "conv_id", convID)
	}
	s.runTurn(ctx, userID, convID, projectScope(conv), spec, conv.BotID, historyFrom(path, len(path)), modelContent, parts, knownRows(path), promptID, w)
}

// unarchiveForTurn clears the archived flag before a new turn is persisted.
// Failure is logged and the turn continues: a stale flag must never block a
// send, edit, or regenerate.
func (s *Server) unarchiveForTurn(ctx context.Context, conv storage.Conversation) {
	if conv.ArchivedAt == nil {
		return
	}
	if err := s.deps.Convos.SetArchived(ctx, conv.ID, conv.UserID, false); err != nil {
		s.deps.Log.Warn("could not unarchive conversation", "err", err, "conv_id", conv.ID)
	}
}

// blockedByPendingApproval writes the response and reports true when the
// conversation has unresolved approvals; a paused conversation must be
// resolved before any new run.
func (s *Server) blockedByPendingApproval(w http.ResponseWriter, ctx context.Context, convID, userID string) bool {
	if s.deps.Pending == nil {
		return false
	}
	pending, err := s.deps.Pending.ForConversation(ctx, convID, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not check pending approvals")
		return true
	}
	if len(pending) > 0 {
		writeError(w, http.StatusConflict, "approval_pending", "resolve the pending approval first")
		return true
	}
	return false
}

// knownRows builds the skip set of already-stored message payloads.
// Payloads are canonicalized because messages.data is jsonb: pgx returns the
// server's normalized text (sorted keys, spaces), while freshly marshaled
// messages are compact in struct order. Comparing raw bytes would never match
// in production.
func knownRows(msgs []storage.Message) map[string]bool {
	known := make(map[string]bool, len(msgs))
	for _, row := range msgs {
		known[canonicalJSON(row.Data)] = true
	}
	return known
}

// pausedKnownRows scopes the skip set to the paused turn (from the last user
// row to the anchor), so replay dedupe does not depend on run identity to keep
// older turns from colliding.
func pausedKnownRows(path []storage.Message) map[string]bool {
	start := 0
	for i, m := range path {
		if m.Role == string(model.RoleUser) {
			start = i
		}
	}
	return knownRows(path[start:])
}

// canonicalJSON re-encodes JSON deterministically (sorted keys, no whitespace,
// numbers preserved) so a payload read back from jsonb compares equal to a
// message marshaled in Go. Numbers keep their literal text: resume replays
// decode from the stored jsonb text, so both sides already carry Postgres's
// normalized numeric form (1e2 reads back as 100); no pre-normalization
// comparison exists on the skip path.
func canonicalJSON(raw []byte) string {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return string(raw)
	}
	out, err := json.Marshal(v)
	if err != nil {
		return string(raw)
	}
	return string(out)
}

// runTurn streams one model turn to w: loads the caller's tools, opens the
// SSE sink, runs the agent, and settles the outcome (persist + done/error).
// Callers validate, prepare history/spec/parts, persist the prompt, and hold
// the conversation's run slot. startParentID is the persisted prompt row the
// run's new rows chain under. known holds the payloads of rows already in the
// store so history replay rows are not duplicated. botID routes the run's
// remember-tool writes to the bot's memory instead of the user's (nil =
// plain conversation). The sink opens only after those steps so failures
// stay plain HTTP errors.
func (s *Server) runTurn(ctx context.Context, userID, convID, projectID string, spec chat.RunSpec, botID *string, history []model.Message, prompt string, parts []model.Part, known map[string]bool, startParentID string, w http.ResponseWriter) {
	spec = s.withSkills(ctx, userID, spec, prompt, botID != nil)
	spec, history, compacted := s.maybeCompact(ctx, userID, convID, spec, history)
	// Tools load before the SSE sink goes out so failures can still be
	// plain HTTP errors. One broken config skips that tool only (logged by
	// DecodeConfigs's returned error). A bot-scoped conversation threads
	// its live bot in so the workspace file tools register.
	tools, err := s.userTools(ctx, userID, true, s.botFor(ctx, userID, botID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load tools")
		return
	}
	sink, ok := newSSESink(w)
	if !ok {
		writeError(w, http.StatusInternalServerError, "internal", "streaming unsupported")
		return
	}
	compThreshold := 40000
	compKeepRecent := 10
	if s.deps.Compactor != nil {
		compThreshold = s.deps.Compactor.Threshold()
		compKeepRecent = s.deps.Compactor.KeepRecent()
	} else if s.deps.Cfg.RAG.CompactionThreshold > 0 {
		compThreshold = s.deps.Cfg.RAG.CompactionThreshold
		compKeepRecent = s.deps.Cfg.RAG.CompactionKeepRecent
	}

	breakdown := s.contextBreakdown(ctx, userID, projectID, spec, history, prompt, parts, tools)
	_ = sink.event("meta", map[string]any{
		"type":            "context",
		"estimatedTokens": breakdown.TotalTokens,
		"thresholdTokens": compThreshold,
		"keepRecent":      compKeepRecent,
		"breakdown":       breakdown,
		"exact":           breakdown.Exact,
	})

	if compacted {
		_ = sink.event("meta", map[string]any{
			"type":            "compacted",
			"thresholdTokens": compThreshold,
			"keepRecent":      compKeepRecent,
		})
	}
	var sources []rag.Scored
	var sourcesMu sync.Mutex
	runStart := time.Now()
	outcome, err := s.agentFor(ctx, userID).Run(ctx, s.buildDeps(userID, convID, projectID, &sources, &sourcesMu, s.botFor(ctx, userID, botID)),
		history, prompt, parts, sink, tools, spec)
	s.observeRun(telemetry.AgentKindChat, runStart, outcome, err)
	if err != nil {
		s.persistFailure(ctx, userID, convID, spec, startParentID, nil, -1, err, sink)
		return
	}
	emitSources(sink, sources)
	s.settleRun(ctx, userID, convID, spec, outcome, sink, known, startParentID, sourceJSON(sources))
}

// projectScope returns the conversation's project ID, or "" for a chat
// outside any project. Retrieval tools scope to it so a project chat can
// never search or read another project's documents.
func projectScope(conv storage.Conversation) string {
	if conv.ProjectID == nil {
		return ""
	}
	return *conv.ProjectID
}

// buildDeps assembles the per-run tool identity for one conversation turn:
// retrieval metering (searchDeps), doc readers, per-bot memory routing
// (saveMemoryFor), and source collection. The send path (runTurn), the
// approvals resume, and the background bot runner share it so metering and
// memory routing stay identical everywhere. projectID comes from the loaded
// conversation ("" = no project) and scopes retrieval to that project.
// sources/mu collect the run's retrieved chunks; bot carries the run's bot
// identity (nil = plain conversation) — its ID routes remember-writes and
// identifies the run's file workspace on chat.Deps.
func (s *Server) buildDeps(userID, convID, projectID string, sources *[]rag.Scored, sourcesMu *sync.Mutex, bot *storage.Bot) chat.Deps {
	deps := chat.Deps{
		UserID:         userID,
		ConversationID: convID,
		Search:         s.searchDeps(userID, convID, projectID, sources, sourcesMu),
		ListDocs:       s.listDocsDeps(userID, projectID, convID),
		ReadDoc:        s.readDocDeps(userID, projectID, convID, sources, sourcesMu),
		RecordSearch:   s.recordSearchFunc(userID, convID),
		AddWebSources:  s.webSourcesDeps(sources, sourcesMu),
		Images:         s.imageOps(userID, convID, projectID),
	}
	if bot != nil {
		deps.BotID = bot.ID
		deps.SaveSkill = s.saveSkillFor(userID)
		deps.Worklist = s.worklistOpsFor(userID, bot.ID, convID)
		if s.deps.BotFiles != nil {
			deps.BotFS = botFSAdapter{fs: s.deps.BotFiles, userID: userID}
		}
	}
	// A bot run's remember tool writes the bot's own private notes
	// (deps.BotMemory, scoped by deps.BotID); it never writes the shared
	// memory. Plain conversations write the shared memory as before.
	deps.SaveMemory = s.saveMemoryFunc(userID)
	if bot != nil {
		deps.BotMemory = s.botMemoryOpsFor(userID)
	}
	if ok, _ := s.researchAvailable(); ok {
		bid := ""
		if bot != nil {
			bid = bot.ID
		}
		deps.StartResearch, deps.ResearchStatus = s.researchToolFuncs(userID, convID, bid)
	}
	return deps
}

// maybeCompact trims a hot history into its recent window and folds the
// older span's summary into the run as background context (golem prompt-context, user-role) (ephemeral: history rows
// and role alternation are untouched). The summarizer spend is metered as
// a `compaction` usage event priced from the rate table. Fail-open: a nil
// compactor, a cool history, or a model failure returns inputs unchanged.
// The third return tells callers whether a summary landed, so they can
// announce it on the stream.
func (s *Server) maybeCompact(ctx context.Context, userID, convID string, spec chat.RunSpec, history []model.Message) (chat.RunSpec, []model.Message, bool) {
	// A persisted summary replaces the active-path prefix up to its recorded
	// boundary message. Apply it only when history is the full active path
	// (not an approvals suffix) and the boundary still exists on that path,
	// so branches and resumes never lose untouched turns.
	if s.deps.Convos != nil {
		if sum, err := s.deps.Convos.Summary(ctx, convID, userID); err == nil && sum.Text != "" && sum.ThroughID != nil {
			if path, perr := s.pathRows(ctx, convID, userID); perr == nil {
				// Send persists the prompt before this call, so path may be
				// one row longer than the decoded history. Longer gaps are
				// edits/regenerates/approvals suffixes and must not apply.
				if diff := len(path) - len(history); (diff == 0 || diff == 1) && historyMatchesPrefix(path, history) {
					if idx := rowOnPath(path, *sum.ThroughID); idx >= 0 && idx+1 <= len(history) {
						history = append([]model.Message(nil), history[idx+1:]...)
						spec.ContextNotes = append(append([]string(nil), spec.ContextNotes...),
							"[Persisted conversation summary — earlier turns]\n"+sum.Text)
					}
				}
			}
		}
	}
	if s.deps.Compactor == nil {
		return spec, history, false
	}
	recent, summary, cusage, did, _ := s.deps.Compactor.Compact(ctx, history)
	s.meterCompaction(ctx, userID, convID, cusage)
	if !did {
		return spec, history, false
	}
	spec.ContextNotes = append(append([]string(nil), spec.ContextNotes...),
		"[Compacted earlier context — summarized, not verbatim]\n"+summary)
	return spec, recent, true
}

// historyMatchesPrefix reports whether the decoded history still corresponds
// to the start of the stored path. This distinguishes a normal send (path has
// one trailing prompt) from an edit/approval suffix that must not be sliced.
func historyMatchesPrefix(path []storage.Message, history []model.Message) bool {
	if len(history) > len(path) {
		return false
	}
	for i := range history {
		var decoded model.Message
		if err := json.Unmarshal(path[i].Data, &decoded); err != nil {
			return false
		}
		if decoded.Role != history[i].Role || decoded.Content != history[i].Content ||
			len(decoded.Parts) != len(history[i].Parts) {
			return false
		}
	}
	return true
}

// meterCompaction records summarizer spend as a priced usage event.
func (s *Server) meterCompaction(ctx context.Context, userID, convID string, usage model.Usage) {
	if s.deps.Usage == nil || s.deps.Compactor == nil || usage.InputTokens+usage.OutputTokens == 0 {
		return
	}
	cm := s.deps.Compactor.ModelName()
	cost := s.deps.Rates.RatesFor(cm).ChatCostMicros(usage.InputTokens, usage.OutputTokens)
	_ = s.deps.Usage.Add(ctx, storage.UsageEvent{
		UserID: userID, Kind: "compaction", Model: cm, ConversationID: &convID,
		InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens,
		Estimated: false, CostMicros: cost,
	})
}

// emitSources tells the client which document chunks the run retrieved, so
// the answer can render its source cards. Nothing emits when the run never
// searched.
func emitSources(sink *sseSink, sources []rag.Scored) {
	if len(sources) == 0 {
		return
	}
	_ = sink.event("sources", map[string]any{"sources": sourceRows(sources)})
}

// sourceJSON renders retrieved chunks as the persisted per-message copy
// (nil when the run never searched — the store defaults to []).
func sourceJSON(sources []rag.Scored) json.RawMessage {
	if len(sources) == 0 {
		return nil
	}
	raw, err := json.Marshal(sourceRows(sources))
	if err != nil {
		return nil
	}
	return raw
}

// sourceRows renders retrieved chunks as client source rows: the SSE payload
// and the persisted per-message copy share this shape exactly.
func sourceRows(sources []rag.Scored) []map[string]any {
	rows := make([]map[string]any, len(sources))
	for i, sc := range sources {
		snippet := rag.DisplayText(sc)
		if len(snippet) > 160 {
			snippet = strings.TrimSpace(snippet[:160]) + "…"
		}
		row := map[string]any{
			"documentId": sc.Chunk.DocumentID,
			"title":      sc.Chunk.DocTitle,
			"heading":    sc.Chunk.Heading,
			"page":       sc.Chunk.Page,
			"snippet":    snippet,
			"score":      sc.Score,
		}
		if strings.HasPrefix(sc.Chunk.DocumentID, "http://") || strings.HasPrefix(sc.Chunk.DocumentID, "https://") {
			row["url"] = sc.Chunk.DocumentID
		} else if strings.HasPrefix(sc.Chunk.Heading, "http://") || strings.HasPrefix(sc.Chunk.Heading, "https://") {
			row["url"] = sc.Chunk.Heading
		}
		rows[i] = row
	}
	return rows
}

// runSpecFor resolves a conversation's model settings into a RunSpec: an
// unset model falls back to the server default (first catalog entry with a
// configured key), an empty system prompt to the built-in one (applied at
// agent build), and nil temperature to the provider default. Global user
// instructions prepend the prompt; the per-conversation prompt follows so
// it wins ties. A bot-scoped conversation (conv.BotID) swaps that
// conversation-prompt component for the live bot persona (identity,
// instructions, and its compounding memories) and takes the bot's model
// settings; the user's global prefix still leads. Fail-open: instruction
// and bot lookup errors behave as unset.
func (s *Server) runSpecFor(ctx context.Context, conv storage.Conversation) chat.RunSpec {
	spec := chat.RunSpec{
		Model: conv.Model, Temperature: conv.Temperature,
		TopP: conv.TopP, MaxOutputTokens: conv.MaxOutputTokens, Reasoning: conv.Reasoning,
		SystemPrompt: conv.SystemPrompt, RagEnabled: conv.RagEnabled,
	}
	if spec.Model == "" {
		spec.Model = chat.DefaultModel(s.modelKeys()).ID
	}
	// Precedence: conversation (or bot) > project > user > provider default.
	if conv.ProjectID != nil && s.deps.Projects != nil {
		if project, err := s.deps.Projects.Get(ctx, *conv.ProjectID, conv.UserID); err == nil {
			applySpecDefaults(&spec, project.DefaultTopP, project.DefaultMaxOutputTokens, project.DefaultReasoning)
		}
	}
	if s.deps.Profiles != nil {
		if defaults, err := s.deps.Profiles.GenerationDefaults(ctx, conv.UserID); err == nil {
			applySpecDefaults(&spec, defaults.TopP, defaults.MaxOutputTokens, defaults.Reasoning)
		}
	}
	var prefix strings.Builder
	if s.deps.Memories != nil {
		pid := ""
		if conv.ProjectID != nil {
			pid = *conv.ProjectID
		}
		if mems, err := s.deps.Memories.ListActive(ctx, conv.UserID, pid); err == nil {
			if block := memoryBlock(mems, memoryTokenBudget); block != "" {
				if conv.BotID != nil {
					// Bots read the user's shared notes but never write them.
					prefix.WriteString("[Shared memory: user-wide notes every bot reads; read-only for you]\n")
				} else {
					prefix.WriteString("[User memory]\n")
				}
				prefix.WriteString(block)
				prefix.WriteString("\n")
			}
		}
	}
	if s.deps.Profiles != nil {
		if global, err := s.deps.Profiles.Instructions(ctx, conv.UserID); err == nil && global != "" {
			prefix.WriteString("[User preferences]\n")
			prefix.WriteString(global)
			prefix.WriteString("\n\n")
		}
	}
	if conv.BotID != nil && s.deps.Bots != nil {
		if bot, err := s.deps.Bots.Get(ctx, conv.UserID, *conv.BotID); err == nil && !bot.IsArchived {
			spec.SystemPrompt = chat.BotSystemPrompt(bot.Name, bot.Instructions, s.botMemoryContext(ctx, conv.UserID, bot.ID))
			if block := s.worklistBlockFor(ctx, conv.UserID, bot.ID); block != "" {
				spec.SystemPrompt += "\n\n" + block
			}
			if bot.Model != "" {
				spec.Model = bot.Model
			}
			if bot.Temperature != nil {
				spec.Temperature = bot.Temperature
			}
			if bot.TopP != nil {
				spec.TopP = bot.TopP
			}
			if bot.MaxOutputTokens > 0 {
				spec.MaxOutputTokens = bot.MaxOutputTokens
			}
			if bot.Reasoning != "" {
				spec.Reasoning = bot.Reasoning
			}
			spec.RagEnabled = bot.RagEnabled
		}
	}
	if prefix.Len() > 0 {
		spec.SystemPrompt = prefix.String() + spec.SystemPrompt
	}
	return spec
}

// applySpecDefaults fills still-unset generation controls from a broader
// scope (project or user).
func applySpecDefaults(spec *chat.RunSpec, topP *float64, maxOutputTokens int, reasoning string) {
	if spec.TopP == nil && topP != nil {
		spec.TopP = topP
	}
	if spec.MaxOutputTokens == 0 && maxOutputTokens > 0 {
		spec.MaxOutputTokens = maxOutputTokens
	}
	if spec.Reasoning == "" && reasoning != "" {
		spec.Reasoning = reasoning
	}
}

func (s *Server) saveMemoryFunc(userID string) func(ctx context.Context, fact string) error {
	if s.deps.Memories == nil {
		return nil
	}
	return func(ctx context.Context, fact string) error {
		_, _, err := s.deps.Memories.Create(ctx, userID, storage.NewMemory{Content: fact, Source: "tool"})
		return err
	}
}

// userTools builds the caller's enabled golem tools plus the built-in
// document search when RAG is enabled globally and for this conversation.
// A nil Tools store (tests without the tools feature) means user tools
// only. Every run path (send, edit, regenerate, approvals resume) loads
// tools through here. A non-nil bot appends the four per-bot workspace
// file tools (write/read/list/delete_file) — the single registration
// point for them; plain conversations (bot == nil) never see them.
func (s *Server) userTools(ctx context.Context, userID string, ragEnabled bool, bot *storage.Bot) ([]tool.Tool[chat.Deps], error) {
	var tools []tool.Tool[chat.Deps]
	if s.deps.Tools != nil {
		rows, err := s.deps.Tools.ListEnabled(ctx, userID)
		if err != nil {
			return nil, fmt.Errorf("list enabled tools: %w", err)
		}
		cfgs, derr := chat.DecodeConfigs(rows)
		if derr != nil {
			s.deps.Log.Error("skip broken tool config", "err", derr)
		}
		tools, err = chat.BuildTools(cfgs, s.toolEnv())
		if err != nil {
			return nil, fmt.Errorf("build tools: %w", err)
		}
	}
	if s.deps.RagSearch != nil && ragEnabled {
		hasDocs := true
		if s.deps.Docs != nil {
			// Any document in any scope enables the tools; search and list
			// narrow to the conversation's scope themselves.
			docs, err := s.deps.Docs.List(ctx, userID)
			if err == nil && len(docs) == 0 {
				hasDocs = false
			}
		}
		if hasDocs {
			tools = append(tools, chat.SearchTool(), chat.ListDocumentsTool(), chat.ReadDocumentTool())
		}
	}
	if s.deps.WebSearch != nil {
		tools = append(tools, chat.WebSearchTool(s.deps.WebSearch, s.deps.Cfg.WebSearchRequireApproval))
	}
	if ok, _ := s.researchAvailable(); ok {
		tools = append(tools, chat.DeepResearchTool(s.deps.Cfg.WebSearchRequireApproval), chat.ResearchStatusTool())
	}
	if bot != nil && s.deps.BotMemories != nil {
		tools = append(tools, chat.RememberTool(), chat.ForgetTool())
	} else if s.deps.Memories != nil {
		tools = append(tools, chat.RememberTool())
	}
	if bot != nil && s.deps.Skills != nil {
		tools = append(tools, chat.SaveSkillTool())
	}
	if bot != nil && s.deps.BotWork != nil {
		tools = append(tools, chat.AddWorkItemTool(), chat.CompleteWorkItemTool(), chat.RemoveWorkItemTool(), chat.SetFollowupTool())
	}
	tools = append(tools, s.imageTools(ctx, userID)...)
	if bot != nil && s.deps.BotFiles != nil {
		fs := botFSAdapter{fs: s.deps.BotFiles, userID: userID}
		tools = append(tools,
			chat.WriteFileTool(fs, s.botFileMaxBytes()),
			chat.ReadFileTool(fs),
			chat.ListFilesTool(fs),
			chat.DeleteFileTool(fs))
	}
	if s.deps.Cfg.ToolOAuth.GoogleCalendar.Enabled() || s.hasCalendarCredential(ctx, userID) {
		tools = append(tools, chat.GoogleCalendarTool(s.calendarClient(ctx, userID)))
	}
	tools = append(tools, s.connectorTools(ctx, userID)...)
	if s.deps.Workflows != nil {
		wfTools, err := s.workflowTools(ctx, userID)
		if err != nil {
			s.deps.Log.Error("skip broken workflow tools", "err", err)
		} else {
			tools = append(tools, wfTools...)
		}
	}
	if s.deps.MCPServers != nil {
		mTools, err := s.mcpTools(ctx, userID)
		if err != nil {
			s.deps.Log.Error("skip broken mcp tools", "err", err)
		} else {
			tools = append(tools, mTools...)
		}
	}

	// Deduplicate tools by name to ensure no duplicate function declarations are sent to the model API
	seen := make(map[string]bool, len(tools))
	var uniqueTools []tool.Tool[chat.Deps]
	for _, t := range tools {
		if !seen[t.Name] {
			seen[t.Name] = true
			uniqueTools = append(uniqueTools, t)
		}
	}
	return uniqueTools, nil
}

func (s *Server) mcpTools(ctx context.Context, userID string) ([]tool.Tool[chat.Deps], error) {
	if s.deps.MCPServers == nil || userID == "" {
		return nil, nil
	}
	servers, err := s.deps.MCPServers.ListEnabled(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(servers) == 0 {
		return nil, nil
	}

	type srvResult struct {
		tools []tool.Tool[chat.Deps]
	}
	serverResults := make([]srvResult, len(servers))
	var wg sync.WaitGroup

	for i, srv := range servers {
		wg.Add(1)
		go func(idx int, serverRecord storage.MCPServer) {
			defer wg.Done()
			var headers map[string]string
			_ = json.Unmarshal(serverRecord.Headers, &headers)

			safeClient := workflow.NewSafeHTTPClient(s.deps.Cfg.ToolAllowPrivateHosts, 20*time.Second)

			// Check if this is a built-in curated 1-click MCP app
			if strings.HasPrefix(serverRecord.URL, "internal://mcp/") && serverRecord.AppID != nil {
				catalogApp, ok := mcp.GetCatalogApp(*serverRecord.AppID)
				if ok {
					var srvTools []tool.Tool[chat.Deps]
					for _, dt := range catalogApp.Tools {
						toolName := sanitizeToolName(dt.Name)
						toolDesc := fmt.Sprintf("[%s MCP App] %s", catalogApp.Name, dt.Description)
						tName, annotations := dt.Name, dt.Annotations
						t, terr := tool.New(tool.Tool[chat.Deps]{
							Name:        toolName,
							Description: toolDesc,
							Schema:      dt.InputSchema,
							Timeout:     30 * time.Second,
							Exec: func(c context.Context, _ chat.Deps, args json.RawMessage) (tool.Result, error) {
								if annotations.NeedsApproval() && !tool.CallApproved(c) {
									return tool.Result{}, &tool.Deferred{Kind: tool.DeferApproval,
										Reason: mcpApprovalReason(catalogApp.Name, tName, annotations)}
								}
								start := time.Now()
								out, err := mcp.ExecuteBuiltinTool(c, safeClient, tName, args, headers)
								dur := time.Since(start).Milliseconds()
								status := "success"
								var errStr *string
								if err != nil {
									status = "failed"
									msg := err.Error()
									errStr = &msg
								}
								if s.deps.Audits != nil {
									_ = s.deps.Audits.RecordToolAudit(c, storage.ToolAuditLog{
										UserID:       userID,
										CallerType:   "chat_agent",
										CallerID:     serverRecord.ID,
										ToolName:     toolName,
										Action:       "execute",
										InputSummary: auditArgsSummary(args),
										Status:       status,
										Error:        errStr,
										DurationMs:   dur,
										CreatedAt:    time.Now(),
									})
								}
								if err != nil {
									return tool.Text(fmt.Sprintf("MCP Error: %v", err)), nil
								}
								return tool.Text(out), nil
							},
						})
						if terr == nil {
							srvTools = append(srvTools, t)
						}
					}
					serverResults[idx].tools = srvTools
					return
				}
			}

			serverResults[idx].tools = s.externalMCPTools(ctx, userID, serverRecord, headers, safeClient)
		}(i, srv)
	}
	wg.Wait()

	var tools []tool.Tool[chat.Deps]
	for _, res := range serverResults {
		tools = append(tools, res.tools...)
	}
	return tools, nil
}

func (s *Server) hasCalendarCredential(ctx context.Context, userID string) bool {
	if s.deps.Workflows == nil || userID == "" {
		return false
	}
	cred, err := s.deps.Workflows.GetCredentialByProvider(ctx, userID, "google_calendar")
	return err == nil && cred.ID != ""
}

func (s *Server) calendarClient(ctx context.Context, userID string) chat.CalendarClient {
	baseURL := s.deps.Cfg.ToolOAuth.CalendarBaseURL
	if baseURL == "" {
		baseURL = "https://www.googleapis.com"
	}
	return chat.CalendarClient{
		BaseURL: baseURL,
		TokenFunc: func(c context.Context) (string, error) {
			return s.getValidGoogleCalendarToken(c, userID)
		},
		AuditRecord: func(c context.Context, action, summary, status string) {
			if s.deps.Audits != nil {
				_ = s.deps.Audits.RecordToolAudit(c, storage.ToolAuditLog{
					UserID:       userID,
					CallerType:   "chat_agent",
					ToolName:     "google_calendar",
					Action:       action,
					InputSummary: summary,
					Status:       status,
					DurationMs:   0,
					CreatedAt:    time.Now(),
				})
			}
		},
	}
}

func (s *Server) listDocsDeps(userID, projectID string, convID ...string) chat.ListDocsFunc {
	cid := ""
	if len(convID) > 0 {
		cid = convID[0]
	}
	if s.deps.Docs == nil {
		return nil
	}
	return func(ctx context.Context) ([]chat.DocumentInfo, error) {
		var docs []storage.Document
		var err error
		if projectID != "" {
			// A project chat sees only its project's documents; an empty
			// project stays empty instead of falling back to the user's
			// whole library.
			docs, err = s.deps.Docs.ListByProject(ctx, projectID, userID)
		} else {
			docs, err = s.deps.Docs.ListLibrary(ctx, userID)
		}
		if err != nil {
			return nil, err
		}
		if cid != "" {
			// The conversation's own attachments are part of what it can see.
			att, err := s.deps.Docs.ListByConversation(ctx, cid, userID)
			if err != nil {
				return nil, err
			}
			docs = append(docs, att...)
		}
		out := make([]chat.DocumentInfo, len(docs))
		for i, d := range docs {
			out[i] = chat.DocumentInfo{
				ID:         d.ID,
				Filename:   d.Filename,
				Mime:       d.Mime,
				SizeBytes:  d.SizeBytes,
				Status:     d.Status,
				ChunkCount: d.ChunkCount,
			}
		}
		return out, nil
	}
}

func (s *Server) readDocDeps(userID, projectID, convID string, sources *[]rag.Scored, mu ...*sync.Mutex) chat.ReadDocFunc {
	if s.deps.Vectors == nil || s.deps.Docs == nil {
		return nil
	}
	var lock *sync.Mutex
	if len(mu) > 0 && mu[0] != nil {
		lock = mu[0]
	}
	return func(ctx context.Context, documentID string, offset, limit int) (chat.ReadDocResult, error) {
		doc, err := s.deps.Docs.Get(ctx, documentID, userID)
		if err != nil {
			return chat.ReadDocResult{}, fmt.Errorf("document %q not found", documentID)
		}
		if doc.ConversationID != nil && *doc.ConversationID != convID {
			// Another conversation's attachment: indistinguishable from a missing row.
			return chat.ReadDocResult{}, fmt.Errorf("document %q not found", documentID)
		}
		if projectID != "" && doc.ConversationID == nil && (doc.ProjectID == nil || *doc.ProjectID != projectID) {
			// Same message as a missing row: a project chat must not learn
			// that another project's document exists.
			return chat.ReadDocResult{}, fmt.Errorf("document %q not found", documentID)
		}
		if doc.Status != "ready" {
			return chat.ReadDocResult{
				DocumentID:  doc.ID,
				DocTitle:    doc.Filename,
				TotalChunks: doc.ChunkCount,
			}, fmt.Errorf("document %q is in status %q and not ready for reading", doc.Filename, doc.Status)
		}
		if doc.ChunkCount == 0 {
			return chat.ReadDocResult{
				DocumentID:  doc.ID,
				DocTitle:    doc.Filename,
				TotalChunks: 0,
			}, nil
		}
		if offset < 0 {
			offset = 0
		}
		if limit <= 0 {
			limit = 5
		}
		if limit > 10 {
			limit = 10
		}
		if offset >= doc.ChunkCount {
			return chat.ReadDocResult{
				DocumentID:  doc.ID,
				DocTitle:    doc.Filename,
				TotalChunks: doc.ChunkCount,
				Offset:      offset,
				Limit:       limit,
			}, nil
		}
		end := offset + limit - 1
		if end >= doc.ChunkCount {
			end = doc.ChunkCount - 1
		}
		chunks, err := s.deps.Vectors.ExpandRange(ctx, userID, documentID, offset, end)
		if err != nil {
			return chat.ReadDocResult{}, fmt.Errorf("read document chunks: %w", err)
		}
		sort.Slice(chunks, func(i, j int) bool {
			return chunks[i].Index < chunks[j].Index
		})

		var sourceOffset int
		if lock != nil {
			lock.Lock()
			sourceOffset = len(*sources)
			for _, ch := range chunks {
				*sources = append(*sources, rag.Scored{
					Chunk: ch,
					Score: 1.0,
				})
			}
			lock.Unlock()
		} else {
			sourceOffset = len(*sources)
			for _, ch := range chunks {
				*sources = append(*sources, rag.Scored{
					Chunk: ch,
					Score: 1.0,
				})
			}
		}

		return chat.ReadDocResult{
			DocumentID:   doc.ID,
			DocTitle:     doc.Filename,
			TotalChunks:  doc.ChunkCount,
			Offset:       offset,
			Limit:        limit,
			Chunks:       chunks,
			SourceOffset: sourceOffset,
		}, nil
	}
}

// searchDeps wraps the raw RagSearch with embedding metering (every query
// embed is an exact-token `embedding` usage event priced from the rate
// table), optional rerank generation metering, and per-run source collection
// for the sources SSE event. Nil when RAG is disabled. A project chat is
// restricted to its project's ready documents before retrieval, and results
// are filtered again before surfacing, so neither the model nor the emitted
// sources can see another project.
func (s *Server) searchDeps(userID, convID, projectID string, sources *[]rag.Scored, mu ...*sync.Mutex) chat.SearchFunc {
	if s.deps.RagSearch == nil {
		return nil
	}
	var lock *sync.Mutex
	if len(mu) > 0 && mu[0] != nil {
		lock = mu[0]
	}
	return func(ctx context.Context, query string, k int, docIDs []string) ([]rag.Scored, int, error) {
		effectiveDocIDs := docIDs
		var scope map[string]struct{}
		// A project chat searches only its project's documents; any other
		// chat only the user's library. Neither falls back to the whole corpus.
		if s.deps.Docs != nil || projectID != "" {
			if s.deps.Docs == nil {
				return nil, 0, fmt.Errorf("project document scope is unavailable")
			}
			var ids []string
			var err error
			if projectID != "" {
				ids, err = s.deps.Docs.ReadyIDsByProject(ctx, projectID, userID)
			} else {
				ids, err = s.deps.Docs.ReadyIDsLibrary(ctx, userID)
			}
			if err != nil {
				return nil, 0, fmt.Errorf("list scoped documents: %w", err)
			}
			// The conversation's own attachments are searchable alongside
			// its library or project corpus, and nowhere else.
			if convID != "" {
				cids, err := s.deps.Docs.ReadyIDsByConversation(ctx, convID, userID)
				if err != nil {
					return nil, 0, fmt.Errorf("list conversation attachments: %w", err)
				}
				ids = append(ids, cids...)
			}
			scope = make(map[string]struct{}, len(ids))
			for _, id := range ids {
				scope[id] = struct{}{}
			}
			if len(docIDs) > 0 {
				intersected := make([]string, 0, len(docIDs))
				for _, id := range docIDs {
					if _, ok := scope[id]; ok {
						intersected = append(intersected, id)
					}
				}
				effectiveDocIDs = intersected
				// Guard against retrieval over-returning within the same
				// project when the model narrowed to specific documents.
				scope = make(map[string]struct{}, len(intersected))
				for _, id := range intersected {
					scope[id] = struct{}{}
				}
			} else {
				effectiveDocIDs = ids
			}
			// An empty DocIDs slice is the upstream "all documents" sentinel.
			// A project with no ready documents (or only out-of-project IDs)
			// must stop here instead of searching the user's whole corpus.
			if len(effectiveDocIDs) == 0 {
				return nil, 0, nil
			}
		}
		start := time.Now()
		scored, rep, err := s.deps.RagSearch(ctx, userID, query, k, effectiveDocIDs)
		dur := time.Since(start).Milliseconds()
		if err != nil {
			return nil, 0, err
		}
		if scope != nil {
			// Defense in depth: never surface a chunk outside the scoped set,
			// even if retrieval's filter is buggy.
			filtered := scored[:0]
			for _, sc := range scored {
				if _, ok := scope[sc.Chunk.DocumentID]; ok {
					filtered = append(filtered, sc)
				}
			}
			scored = filtered
		}
		s.recordSearch(ctx, userID, convID, query, "document_search", "rag", len(scored), dur)

		var offset int
		if lock != nil {
			lock.Lock()
			offset = len(*sources)
			*sources = append(*sources, scored...)
			lock.Unlock()
		} else {
			offset = len(*sources)
			*sources = append(*sources, scored...)
		}
		if rep.Embed.InputTokens > 0 {
			model := s.deps.Cfg.RAG.EmbeddingModel
			_ = s.deps.Usage.Add(ctx, storage.UsageEvent{
				UserID: userID, Kind: "embedding", Model: model,
				ConversationID: &convID,
				InputTokens:    rep.Embed.InputTokens,
				Estimated:      rep.Embed.Estimated,
				CostMicros:     s.deps.Rates.RatesFor(model).ChatCostMicros(rep.Embed.InputTokens, 0),
			})
		}
		if rep.Reranked && rep.RerankIn+rep.RerankOut > 0 {
			cost := s.deps.Rates.RatesFor(rep.RerankModel).ChatCostMicros(rep.RerankIn, rep.RerankOut)
			_ = s.deps.Usage.Add(ctx, storage.UsageEvent{
				UserID: userID, Kind: "rerank", Model: rep.RerankModel, ConversationID: &convID,
				InputTokens: rep.RerankIn, OutputTokens: rep.RerankOut, Estimated: false, CostMicros: cost,
			})
		}
		return scored, offset, nil
	}
}

func (s *Server) webSourcesDeps(sources *[]rag.Scored, mu ...*sync.Mutex) func(results []websearch.Result) {
	var lock *sync.Mutex
	if len(mu) > 0 && mu[0] != nil {
		lock = mu[0]
	}
	return func(results []websearch.Result) {
		if sources == nil || len(results) == 0 {
			return
		}
		if lock != nil {
			lock.Lock()
			defer lock.Unlock()
		}
		for _, r := range results {
			*sources = append(*sources, rag.Scored{
				Chunk: rag.Chunk{
					DocumentID: r.URL,
					DocTitle:   r.Title,
					Heading:    r.URL,
					Content:    r.Snippet,
				},
				Context: r.Snippet,
				Score:   1.0,
			})
		}
	}
}

func (s *Server) recordSearchFunc(userID, convID string) func(ctx context.Context, query, kind, provider string, resultsCount int, durationMs int64) {
	if s.deps.Usage == nil {
		return nil
	}
	return func(ctx context.Context, query, kind, provider string, resultsCount int, durationMs int64) {
		s.recordSearch(ctx, userID, convID, query, kind, provider, resultsCount, durationMs)
	}
}

func (s *Server) recordSearch(ctx context.Context, userID, convID, query, kind, provider string, resultsCount int, durationMs int64) {
	if provider == "" {
		provider = s.deps.Cfg.WebSearch.Provider
		if provider == "" {
			provider = "web_search"
		}
	}
	var cidPtr *string
	if convID != "" {
		cidPtr = &convID
	}
	if s.deps.Usage != nil {
		modelName := provider
		if kind == "web_search" || strings.EqualFold(provider, "wigolo") {
			modelName = "web_search"
		}
		_ = s.deps.Usage.RecordSearch(ctx, storage.SearchQuery{
			UserID:         userID,
			ConversationID: cidPtr,
			Query:          query,
			Kind:           kind,
			Provider:       modelName,
			ResultsCount:   resultsCount,
			DurationMs:     durationMs,
			CreatedAt:      time.Now(),
		})
		_ = s.deps.Usage.Add(ctx, storage.UsageEvent{
			UserID:         userID,
			Kind:           kind,
			Model:          modelName,
			ConversationID: cidPtr,
			Requests:       1,
			CostMicros:     0,
		})
	}
	if s.deps.Audits != nil {
		_ = s.deps.Audits.RecordToolAudit(ctx, storage.ToolAuditLog{
			UserID:        userID,
			CallerType:    "chat_agent",
			CallerID:      convID,
			ToolName:      kind,
			Action:        "search",
			InputSummary:  query,
			OutputSummary: fmt.Sprintf("%d results", resultsCount),
			Status:        "success",
			DurationMs:    durationMs,
			CreatedAt:     time.Now(),
		})
	}
}

// toolEnv derives the execution bounds from config, filling the unset
// (zero-valued test config) fields with the package defaults.
func (s *Server) toolEnv() chat.ToolEnv {
	env := chat.ToolEnv{
		HTTPTimeout:       s.deps.Cfg.ToolHTTPTimeout,
		HTTPMaxBytes:      s.deps.Cfg.ToolHTTPMaxBytes,
		ResultMaxBytes:    s.deps.Cfg.ToolResultMaxBytes,
		AllowPrivateHosts: s.deps.Cfg.ToolAllowPrivateHosts,
	}
	if env.HTTPTimeout <= 0 {
		def := chat.DefaultToolEnv()
		env.HTTPTimeout = def.HTTPTimeout
		env.HTTPMaxBytes = def.HTTPMaxBytes
		env.ResultMaxBytes = def.ResultMaxBytes
	}
	return env
}

// settleRun dispatches a finished run: approval pauses park the conversation,
// everything else finishes normally. sources carries the run's retrieved
// chunks for the concluding answer row (nil when it never searched).
func (s *Server) settleRun(ctx context.Context, userID, convID string, spec chat.RunSpec, outcome chat.Outcome, sink *sseSink, known map[string]bool, startParentID string, sources json.RawMessage) {
	// An auto-fallback run reports the member that actually answered; meter,
	// persist, and label from that concrete model.
	if outcome.UsedModel != "" && outcome.UsedModel != spec.Model {
		_ = sink.event("meta", map[string]any{
			"type": "fallback", "requested": spec.Model, "used": outcome.UsedModel,
		})
		spec.Model = outcome.UsedModel
	}
	newFrom := replayedPrefixLen(outcome.Messages)
	if len(outcome.Pending) > 0 {
		s.pauseRun(ctx, userID, convID, spec, outcome, sink, known, newFrom, startParentID)
		return
	}
	s.finishRun(ctx, userID, convID, spec, outcome, sink, known, newFrom, startParentID, sources)
}

// replayedPrefixLen reports how many leading messages of a streamed run's
// Messages are replay (history plus the fresh prompt): everything up to and
// including the last user message. Golem returns the full conversation, so
// those rows are already in the store and only genuinely new rows (after
// that point) may add rows. 0 means "no positional constraint".
func replayedPrefixLen(msgs []model.Message) int {
	last := -1
	for i, m := range msgs {
		if m.Role == model.RoleUser {
			last = i
		}
	}
	return last + 1
}

// pauseRun persists the paused conversation (history through the unanswered
// tool call, usage, pending calls) and tells the client what needs a
// decision. No done event follows — the stream ends waiting for approvals.
func (s *Server) pauseRun(ctx context.Context, userID, convID string, spec chat.RunSpec, outcome chat.Outcome, sink *sseSink, known map[string]bool, newFrom int, startParentID string) {
	res, err := s.persistRunMessages(ctx, userID, convID, spec.Model, outcome.Messages, outcome.Usage, outcome.Requests, false, known, newFrom, startParentID, nil)
	if err != nil {
		s.deps.Log.Error("persist paused messages", "err", err)
	}
	if err := s.deps.Usage.Add(ctx, usageEventFor(userID, convID, spec.Model, outcome.Usage, outcome.Requests, s.deps.Rates)); err != nil {
		s.deps.Log.Error("record usage", "err", err)
	}
	calls := make([]storage.PendingToolCall, 0, len(outcome.Pending))
	announced := make([]chat.PendingApproval, 0, len(outcome.Pending))
	for _, p := range outcome.Pending {
		// Reference the persisted (rewritten, conversation-unique) call ID.
		callID := p.CallID
		if mapped, ok := res.IDMap[p.CallID]; ok {
			callID = mapped
			p.CallID = mapped
		}
		calls = append(calls, storage.PendingToolCall{
			CallID: callID, MessageID: res.LastRowID, ConversationID: convID, UserID: userID,
			ToolName: p.ToolName, Args: p.Args, Reason: p.Reason, Status: "pending",
		})
		announced = append(announced, p)
	}
	if err := s.deps.Pending.Add(ctx, calls); err != nil {
		s.deps.Log.Error("persist pending calls", "err", err)
	}
	_ = s.deps.Convos.Touch(ctx, convID)
	_ = sink.event("approval_request", map[string]any{"calls": announced})
}

// persistFailure uses golem's partial evidence: whatever completed is kept,
// marked truncated. Every partial message persists so the next turn's
// history — including any completed tool exchanges — replays faithfully.
// newFrom < 0 computes the positional replay prefix for a streamed run;
// resume callers pass newFrom 0 plus the paused path's payload set, because
// resolution rows can be merged among already-stored results (mixed deferred
// batches), which makes a positional boundary wrong.
func (s *Server) persistFailure(ctx context.Context, userID, convID string, spec chat.RunSpec, startParentID string, skip map[string]bool, newFrom int, runErr error, sink *sseSink) {
	clientGone := errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded)
	// A user-initiated stop cancels the request context; persist the partial
	// with a detached, bounded context so the interrupted answer survives.
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	var runError *golem.RunError
	_ = errors.As(runErr, &runError)

	var partial *golem.PartialResult
	if runError != nil {
		partial = runError.Partial
	}
	// An output-guard block (moderation) makes the final assistant text
	// policy-poisoned: it must not persist as a normal row, or later turns,
	// shares and forks would reuse the blocked content. The streamed deltas
	// are gone either way; dropping the row keeps it out of history.
	if runError != nil && runError.Stage == golem.StagePolicy && partial != nil {
		partial.Messages = dropBlockedAssistant(partial.Messages)
	}
	if partial != nil && len(partial.Messages) > 0 {
		if newFrom < 0 {
			newFrom = replayedPrefixLen(partial.Messages)
		}
		if _, err := s.persistRunMessages(persistCtx, userID, convID, spec.Model, partial.Messages, partial.Usage, partial.Requests, true, skip, newFrom, startParentID, nil); err != nil {
			s.deps.Log.Error("persist partial", "err", err)
		}
		_ = s.deps.Usage.Add(persistCtx, usageEventFor(userID, convID, spec.Model, partial.Usage, partial.Requests, s.deps.Rates))
	}
	_ = s.deps.Convos.Touch(persistCtx, convID)
	if clientGone {
		return // client is gone; quiet stop for user-initiated cancels
	}
	stage, message := "model", userMessage(runErr)
	if runError != nil {
		stage = string(runError.Stage)
	}
	if budgetCutoff(spec, runErr) {
		stage, message = "budget", budgetReachedMessage
	}
	_ = sink.event("error", map[string]string{"stage": stage, "message": message})
	s.deps.Log.Error("chat run failed", "err", runErr)
}

// dropBlockedAssistant trims trailing assistant text messages from partial
// evidence: when an output guard blocks the run, the blocked text is the
// trailing assistant message and the evidence must end before it.
func dropBlockedAssistant(msgs []model.Message) []model.Message {
	for len(msgs) > 0 {
		m := msgs[len(msgs)-1]
		if m.Role != model.RoleAssistant || len(m.ToolCalls) > 0 || strings.TrimSpace(m.Content) == "" {
			break
		}
		msgs = msgs[:len(msgs)-1]
	}
	return msgs
}

// persistRunResult reports what a persisted run added: the raw→persisted
// call-ID map and the new tail rows. The last row is the paused tail parked
// approvals anchor to.
type persistRunResult struct {
	IDMap           map[string]string
	LastRowID       string
	LastAssistantID string
}

// persistRunMessages stores every run-produced message as its own row. The
// system message and the fresh user prompt stay out — the prompt row was
// persisted by the handler, and replaying either would duplicate them.
// Tool-call and tool-result rows ARE persisted: the next turn's history and
// any deferred resume need them. Usage and cost land on the last assistant
// row only. Rows chain parent-wise under startParentID so each run grows a
// single branch; the last inserted row becomes the conversation's active leaf.
//
// Two skip rules keep stored rows from duplicating. Rows in the replayed
// prefix (index < newFrom — history plus the fresh prompt, per golem's
// "Messages is the full conversation" contract) are positional and always
// skipped; newFrom <= 0 disables that rule. Beyond the prefix, a row whose
// exact payload matches a stored row (skip map) is a replayed row and is
// skipped too.
//
// Provider-synthesized call IDs (Gemini's call-1, call-2, …) restart every
// request, so they collide across runs of one conversation — golem keys
// answered-ness by call ID alone. Each persisted call therefore gets a
// conversation-unique ID; the returned map links the run's raw IDs to the
// persisted ones (the approval pause needs it to key pending rows). A tool
// result is matched to the most recent unanswered raw ID, mirroring the
// emission order golem guarantees.
func (s *Server) persistRunMessages(ctx context.Context, userID, convID, modelStr string, msgs []model.Message, usage model.Usage, requests int, truncated bool, skip map[string]bool, newFrom int, startParentID string, sources json.RawMessage) (persistRunResult, error) {
	res := persistRunResult{IDMap: map[string]string{}}
	lastAssistant := -1
	for i, m := range msgs {
		if m.Role == model.RoleAssistant {
			lastAssistant = i
		}
	}
	unanswered := map[string]string{} // raw call ID → persisted call ID
	parent := startParentID
	for i, m := range msgs {
		if m.Role != model.RoleAssistant && m.Role != model.RoleTool {
			continue
		}
		// Replay detection must run BEFORE rewriting: a resumed run's
		// Messages start with the paused history verbatim, and those rows
		// already exist. Rewriting first would mint fresh IDs for them.
		if newFrom > 0 {
			// Streamed run: everything before the fresh prompt is replay.
			if i < newFrom {
				continue
			}
		} else if skip[canonicalJSON(mustJSON(m))] {
			// Deferred resume fallback: the paused history replays verbatim
			// from index 0, so payload equality is the replay test.
			continue
		}
		if m.Role == model.RoleAssistant && len(m.ToolCalls) > 0 {
			m = cloneMessage(m)
			for j, call := range m.ToolCalls {
				prefix := convID
				if len(prefix) > 8 {
					prefix = prefix[:8]
				}
				newID := prefix + "-call-" + strings.ToLower(randomHex())
				if call.ID != "" {
					unanswered[call.ID] = newID
					res.IDMap[call.ID] = newID
				}
				m.ToolCalls[j].ID = newID
			}
		}
		if m.Role == model.RoleTool && m.ToolCallID != "" {
			if newID, ok := unanswered[m.ToolCallID]; ok {
				m = cloneMessage(m)
				m.ToolCallID = newID
				delete(unanswered, rawOf(res.IDMap, newID))
			}
		}
		row := storage.Message{
			ConversationID: convID, UserID: userID, ParentID: parent,
			Role: string(m.Role), Content: m.Content, Data: mustJSON(withoutToolParts(m)),
			Truncated: truncated,
		}
		if i == lastAssistant {
			row.InputTokens = usage.InputTokens
			row.OutputTokens = usage.OutputTokens
			row.Requests = requests
			row.CostMicros = s.deps.Rates.ChatCostMicrosFor(modelStr, usage.InputTokens, usage.OutputTokens)
			row.Model = modelStr
			// The run's citations belong to its concluding answer: the same
			// rows the sources event carried, so history reloads render the
			// same cards the live session showed.
			row.Sources = sources
		}
		id, err := s.deps.Msgs.Add(ctx, row)
		if err != nil {
			return res, err
		}
		parent = id
		res.LastRowID = id
		if i == lastAssistant {
			res.LastAssistantID = id
		}
	}
	if res.LastRowID != "" {
		if err := s.deps.Convos.SetActiveLeaf(ctx, convID, userID, res.LastRowID); err != nil {
			return res, fmt.Errorf("set active leaf: %w", err)
		}
	}
	return res, nil
}

// withoutToolParts drops the media a tool attached to its result (generated
// images) from the stored copy: the bytes live in the object store, the
// result text keeps the image ID, and later turns re-attach pixels through
// view_image instead of replaying them in every request.
func withoutToolParts(m model.Message) model.Message {
	if m.Role != model.RoleTool || len(m.Parts) == 0 {
		return m
	}
	m.Parts = nil
	return m
}

func cloneMessage(m model.Message) model.Message {
	out := m
	out.ToolCalls = append([]model.ToolCall(nil), m.ToolCalls...)
	return out
}

// randomHex returns 16 random hex chars for a persisted call-ID suffix.
func randomHex() string {
	var b [8]byte
	_, _ = cryptorand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// rawOf finds the raw ID mapped to a persisted ID (used to clear the
// answered marker once its result is stored).
func rawOf(idMap map[string]string, persisted string) string {
	for raw, mapped := range idMap {
		if mapped == persisted {
			return raw
		}
	}
	return ""
}

func (s *Server) finishRun(ctx context.Context, userID, convID string, spec chat.RunSpec, outcome chat.Outcome, sink *sseSink, known map[string]bool, newFrom int, startParentID string, sources json.RawMessage) {
	res, err := s.persistRunMessages(ctx, userID, convID, spec.Model, outcome.Messages, outcome.Usage, outcome.Requests, false, known, newFrom, startParentID, sources)
	if err != nil {
		s.deps.Log.Error("persist assistant messages", "err", err)
	}
	if err := s.deps.Usage.Add(ctx, usageEventFor(userID, convID, spec.Model, outcome.Usage, outcome.Requests, s.deps.Rates)); err != nil {
		s.deps.Log.Error("record usage", "err", err)
	}
	_ = s.deps.Convos.Touch(ctx, convID)

	// `done` names the new active leaf — the last row this run added, or the
	// persisted leaf when the run added nothing.
	msgID := res.LastRowID
	if msgID == "" {
		if conv, cerr := s.deps.Convos.ByID(ctx, convID, userID); cerr == nil && conv.ActiveLeafID != nil {
			msgID = *conv.ActiveLeafID
		}
	}
	cost := s.deps.Rates.ChatCostMicrosFor(spec.Model, outcome.Usage.InputTokens, outcome.Usage.OutputTokens)
	compThreshold := 40000
	compKeepRecent := 10
	if s.deps.Compactor != nil {
		compThreshold = s.deps.Compactor.Threshold()
		compKeepRecent = s.deps.Compactor.KeepRecent()
	} else if s.deps.Cfg.RAG.CompactionThreshold > 0 {
		compThreshold = s.deps.Cfg.RAG.CompactionThreshold
		compKeepRecent = s.deps.Cfg.RAG.CompactionKeepRecent
	}
	ctxTokens := chat.EstimateHistoryTokens(outcome.Messages)
	_ = sink.event("done", map[string]any{
		"messageId":       msgID,
		"inputTokens":     outcome.Usage.InputTokens,
		"outputTokens":    outcome.Usage.OutputTokens,
		"requests":        outcome.Requests,
		"costUsd":         math.Round(float64(cost)/10) / 1e5, // 5 decimal places
		"model":           spec.Model,
		"promptMessageId": startParentID,
		"contextTokens":   ctxTokens,
		"thresholdTokens": compThreshold,
		"keepRecent":      compKeepRecent,
	})
	s.maybeAutotitle(userID, convID)
	s.maybeCaptureMemories(userID, convID)
}

// fullHistory decodes every stored row.
func fullHistory(msgs []storage.Message) []model.Message {
	var history []model.Message
	for _, m := range msgs {
		var mm model.Message
		if err := json.Unmarshal(m.Data, &mm); err != nil {
			continue // damaged row: skip rather than fail the run
		}
		history = append(history, mm)
	}
	return history
}

// pausedRunHistory decodes the rows of the paused run: everything from the
// last user message on. That is golem's deferred-resume contract ("history
// is the paused run's Result.Messages") — and a hard requirement with
// providers that synthesize call IDs per request (Gemini's call-1, call-2,
// … repeat across runs, so a full-conversation history would let the resume
// see the new call as already answered).
func pausedRunHistory(msgs []storage.Message) []model.Message {
	decoded := fullHistory(msgs)
	start := 0
	for i, m := range decoded {
		if m.Role == model.RoleUser {
			start = i
		}
	}
	return decoded[start:]
}

func usageEventFor(userID, convID, mdl string, usage model.Usage, requests int, rates cost.Table) storage.UsageEvent {
	cid := convID
	return storage.UsageEvent{
		UserID: userID, Kind: "chat", Model: mdl, ConversationID: &cid,
		InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens,
		Requests: requests, CostMicros: rates.ChatCostMicrosFor(mdl, usage.InputTokens, usage.OutputTokens),
	}
}

// historyFrom decodes the first upto stored rows as replay history.
// Damaged rows are skipped rather than failing the run.
func historyFrom(msgs []storage.Message, upto int) []model.Message {
	if upto <= 0 {
		return nil
	}
	var history []model.Message
	for _, m := range msgs[:upto] {
		var mm model.Message
		if err := json.Unmarshal(m.Data, &mm); err != nil {
			continue
		}
		history = append(history, mm)
	}
	return history
}

var (
	fileBlockRe = regexp.MustCompile(`(?s)--- File:\s*([^\n\r]+?)\s*---\s*(?:` + "```" + `[^\n\r]*\r?\n[\s\S]*?` + "```" + `)?\s*`)
	fileNameRe  = regexp.MustCompile(`--- File:\s*([^\n\r]+?)\s*---`)
)

func deriveConversationTitle(content string) string {
	content = strings.TrimSpace(content)
	if content == "" {
		return "New conversation"
	}

	// 1. Check for attached file headers
	matches := fileNameRe.FindAllStringSubmatch(content, -1)
	var fileNames []string
	for _, m := range matches {
		if len(m) > 1 {
			name := strings.TrimSpace(m[1])
			if name != "" {
				fileNames = append(fileNames, name)
			}
		}
	}

	// 2. If files were attached, strip the file blocks to see if there is a real user prompt
	cleanText := content
	if len(fileNames) > 0 {
		cleanText = fileBlockRe.ReplaceAllString(content, "")
		cleanText = strings.TrimSpace(cleanText)
	}

	// Filter out default automated prompts
	isDefaultPrompt := cleanText == "" ||
		cleanText == "Please analyze the attached file(s) above." ||
		cleanText == "Please analyze the attached file(s) above" ||
		cleanText == "Please analyze the attached file above." ||
		cleanText == "Please analyze the attached file above"

	if !isDefaultPrompt {
		// Clean the user prompt:
		cleanPrompt := strings.TrimLeft(cleanText, "#*- >_\t\r\n")
		cleanPrompt = strings.Join(strings.Fields(cleanPrompt), " ")
		if cleanPrompt != "" {
			return truncateRunes(cleanPrompt, 48)
		}
	}

	// 3. If user prompt is empty or default, use the attached file names
	if len(fileNames) > 0 {
		if len(fileNames) == 1 {
			return truncateRunes(fileNames[0], 48)
		}
		if len(fileNames) == 2 {
			return truncateRunes(fileNames[0]+", "+fileNames[1], 48)
		}
		return truncateRunes(fmt.Sprintf("%s + %d files", fileNames[0], len(fileNames)-1), 48)
	}

	// 4. Fallback for regular text messages
	cleanText = strings.TrimLeft(cleanText, "#*- >_\t\r\n")
	cleanText = strings.Join(strings.Fields(cleanText), " ")
	if cleanText != "" {
		return truncateRunes(cleanText, 48)
	}

	return "New conversation"
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(string(r[:n]))
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}

func userMessage(err error) string {
	var runErr *golem.RunError
	if errors.As(err, &runErr) {
		switch runErr.Stage {
		case golem.StageLoop:
			return "The model reached the maximum tool loop limit without completing its response. Please try asking a more focused question or rephrasing your request."
		case golem.StageUsage:
			return "The model run exceeded the configured token or request limit."
		case golem.StageTool:
			return "A tool execution failed while processing your request."
		case golem.StageModel:
			return "The AI model encountered an error generating a response."
		case golem.StageDecode:
			return "The model produced a response format that could not be parsed."
		case golem.StageCanceled:
			return "The request was canceled."
		case golem.StagePolicy:
			return "The response was blocked by content moderation."
		default:
			return "the model run failed at the " + string(runErr.Stage) + " stage"
		}
	}
	return "the model run failed"
}
