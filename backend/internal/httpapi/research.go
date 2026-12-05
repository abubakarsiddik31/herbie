package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/rag"
	"github.com/abubakarsiddik31/golem-chatbot/internal/research"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/vault"
	"github.com/abubakarsiddik31/golem-chatbot/internal/workflow"
	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/tool"
	"github.com/abubakarsiddik31/golem/webfetch"
)

// ResearchStore is the research-run queue surface; *storage.ResearchRuns
// satisfies it, tests run against an in-memory fake.
type ResearchStore interface {
	Create(ctx context.Context, run storage.ResearchRun) (storage.ResearchRun, error)
	Get(ctx context.Context, userID, id string) (storage.ResearchRun, error)
	List(ctx context.Context, userID string, limit int) ([]storage.ResearchRun, error)
	CountActive(ctx context.Context, userID string) (int, error)
	ClaimNext(ctx context.Context) (*storage.ResearchRun, error)
	UpdateProgress(ctx context.Context, id string, p storage.ResearchProgress) error
	Finish(ctx context.Context, id string, o storage.ResearchOutcome) (bool, error)
	CancelQueued(ctx context.Context, userID, id string) (bool, error)
	RecoverRunning(ctx context.Context) error
	MarkDelivered(ctx context.Context, id string) (bool, error)
	Delete(ctx context.Context, userID, id string) error
}

var _ ResearchStore = (*storage.ResearchRuns)(nil)

const (
	maxResearchQuestionChars = 2000
	researchListDefault      = 30
	researchListMax          = 100
	researchPollFallback     = 2 * time.Second
	researchDeliverWait      = 30 * time.Second
	researchReportToolChars  = 12000
)

// researchRunner drains the research queue in-process: one goroutine per
// running run, a slot channel bounding concurrency, and a cancel registry for
// user cancellation. Its lifecycle mirrors botRunner (claim loop, wake
// channel, crash recovery on boot).
type researchRunner struct {
	s           *Server
	concurrency int
	wake        chan struct{}
	mu          sync.Mutex
	cancels     map[string]context.CancelFunc
	// live tracks executing runs so shutdown and tests can wait for their
	// settlement (including report delivery) to finish.
	live sync.WaitGroup
}

func (s *Server) researchAvailable() (bool, string) {
	switch {
	case !s.deps.Cfg.ResearchEnabled:
		return false, "Deep research is disabled on this server."
	case s.deps.Research == nil:
		return false, "Deep research is not configured on this server."
	case s.deps.WebSearch == nil:
		return false, "Web search is disabled: set WEB_SEARCH_PROVIDER (and a Tavily/Brave key for best results) to enable deep research."
	}
	return true, ""
}

// StartResearchRunner boots crash recovery and the claim loop. Idempotent; a
// no-op while research is unavailable.
func (s *Server) StartResearchRunner(parent context.Context) {
	if s.research.Load() != nil {
		return
	}
	if ok, _ := s.researchAvailable(); !ok {
		return
	}
	r := &researchRunner{
		s: s, concurrency: s.deps.Cfg.ResearchConcurrency,
		wake: make(chan struct{}, 1), cancels: map[string]context.CancelFunc{},
	}
	if r.concurrency <= 0 {
		r.concurrency = 1
	}
	s.research.Store(r)
	if err := s.deps.Research.RecoverRunning(parent); err != nil {
		s.deps.Log.Error("research run recover", "err", err)
	}
	r.wake <- struct{}{}
	go r.loop(parent)
}

func (s *Server) wakeResearchRunner() {
	r := s.research.Load()
	if r == nil {
		return
	}
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// CancelResearchRun cancels a live run's context; the run's goroutine settles
// the row as cancelled. It reports whether a live run was found.
func (s *Server) CancelResearchRun(runID string) bool {
	r := s.research.Load()
	if r == nil {
		return false
	}
	r.mu.Lock()
	c, ok := r.cancels[runID]
	delete(r.cancels, runID)
	r.mu.Unlock()
	if ok {
		c()
	}
	return ok
}

func (r *researchRunner) loop(ctx context.Context) {
	slots := make(chan struct{}, r.concurrency)
	tick := time.NewTicker(researchPollFallback)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.wake:
		case <-tick.C:
		}
	claim:
		for {
			select {
			case slots <- struct{}{}:
			default:
				break claim
			}
			run, err := r.s.deps.Research.ClaimNext(ctx)
			if err != nil {
				<-slots
				if ctx.Err() == nil {
					r.s.deps.Log.Error("research run claim", "err", err)
				}
				break claim
			}
			if run == nil {
				<-slots
				break claim
			}
			r.live.Add(1)
			go func(run *storage.ResearchRun) {
				defer func() { <-slots }()
				defer r.live.Done()
				r.execute(ctx, run)
			}(run)
		}
	}
}

// researchMeter tracks one run's own usage against its per-run caps. It sits
// above the user-budget metering, so the tighter of the two always wins.
type researchMeter struct {
	mu        sync.Mutex
	in, out   int
	reqs      int
	micros    int64
	maxTokens int64
	maxMicros int64
	modelName string
	s         *Server
}

func (m *researchMeter) exceeded() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.maxTokens > 0 && int64(m.in+m.out) >= m.maxTokens {
		return true
	}
	return m.maxMicros > 0 && m.micros >= m.maxMicros
}

func (m *researchMeter) add(u model.Usage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.in += u.InputTokens
	m.out += u.OutputTokens
	m.reqs++
	m.micros += m.s.deps.Rates.ChatCostMicrosFor(m.modelName, u.InputTokens, u.OutputTokens)
}

func (m *researchMeter) totals() (in, out, reqs int, micros int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.in, m.out, m.reqs, m.micros
}

// cappedModel refuses a call once the run's cap is reached and otherwise
// forwards to the metered model (which enforces and records the user budget).
type cappedModel struct {
	inner model.Model
	meter *researchMeter
}

func (c cappedModel) Generate(ctx context.Context, req model.Request) (model.Response, error) {
	if c.meter.exceeded() {
		return model.Response{}, research.ErrBudget
	}
	resp, err := c.inner.Generate(ctx, req)
	if err == nil {
		c.meter.add(resp.Usage)
	}
	return resp, err
}

// researchFetcher reads pages through golem's web_fetch tool over the
// SSRF-safe client the workflows and tools already use, so research adds no
// new egress path.
type researchFetcher struct {
	tool         tool.Tool[chat.Deps]
	allowPrivate bool
}

func (s *Server) newResearchFetcher() (*researchFetcher, error) {
	allow := s.deps.Cfg.ToolAllowPrivateHosts
	t, err := webfetch.New[chat.Deps](webfetch.Config{
		HTTPClient:           workflow.NewSafeHTTPClient(allow, 20*time.Second),
		AllowPrivateNetworks: allow,
		MaxBytes:             1 << 20,
		UserAgent:            "HerbieResearch/1.0",
	})
	if err != nil {
		return nil, err
	}
	return &researchFetcher{tool: t, allowPrivate: allow}, nil
}

func (f *researchFetcher) Fetch(ctx context.Context, rawURL string) (string, error) {
	if _, err := workflow.ValidatePublicURL(ctx, rawURL, f.allowPrivate); err != nil {
		return "", err
	}
	args, _ := json.Marshal(map[string]string{"url": rawURL})
	res, err := f.tool.Exec(ctx, chat.Deps{}, args)
	if err != nil {
		return "", err
	}
	return res.Text, nil
}

func (s *Server) researchRedactor() func(string) string {
	var known []string
	if k := s.deps.Cfg.WebSearch.APIKey; k != "" {
		known = append(known, k)
	}
	return func(text string) string { return vault.RedactSecrets(text, known) }
}

func (s *Server) researchLimits() research.Limits {
	c := s.deps.Cfg
	return research.Limits{MaxSources: c.ResearchMaxSources, MaxSubQueries: c.ResearchMaxSubQueries}
}

func marshalOr(v any, def string) []byte {
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return []byte(def)
	}
	return b
}

func progressRecord(p research.Progress) storage.ResearchProgress {
	return storage.ResearchProgress{
		Stage: p.Stage, Plan: marshalOr(p.Plan, `{"items":[]}`), Events: marshalOr(p.Events, "[]"),
		Sources: marshalOr(p.Sources, "[]"), Claims: marshalOr(p.Claims, "[]"),
	}
}

// execute runs one claimed research run to a terminal status. A parent
// cancellation (shutdown) settles nothing: the row stays running and the next
// boot requeues it for a fresh start.
func (r *researchRunner) execute(parent context.Context, run *storage.ResearchRun) {
	s := r.s
	settle := context.WithoutCancel(parent)
	runCtx, cancel := context.WithCancel(parent)
	defer cancel()
	r.mu.Lock()
	r.cancels[run.ID] = cancel
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.cancels, run.ID)
		r.mu.Unlock()
	}()

	meter := &researchMeter{
		maxTokens: s.deps.Cfg.ResearchMaxTokens, maxMicros: s.deps.Cfg.ResearchMaxMicroUSD,
		modelName: run.Model, s: s,
	}
	finish := func(o storage.ResearchOutcome) {
		o.InputTokens, o.OutputTokens, o.Requests, o.CostMicroUsd = meter.totals()
		if o.Sources == nil {
			o.Sources = []byte("[]")
		}
		if o.Claims == nil {
			o.Claims = []byte("[]")
		}
		won, err := s.deps.Research.Finish(settle, run.ID, o)
		if err != nil {
			s.deps.Log.Error("finish research run", "err", err, "run_id", run.ID)
			return
		}
		if won && o.Status != "cancelled" {
			s.deliverResearch(settle, run, o)
		}
	}

	// Admission up front so an exhausted or suspended user fails the run
	// before any search egress; each model call then re-admits and reserves
	// its own headroom through the metered model.
	spec := chat.RunSpec{Model: run.Model}
	release, denial := s.admit(runCtx, run.UserID, &spec)
	if denial != nil {
		finish(storage.ResearchOutcome{Status: "failed", Error: botDenialMessage(denial)})
		return
	}
	release()

	fetcher, err := s.newResearchFetcher()
	if err != nil {
		finish(storage.ResearchOutcome{Status: "failed", Error: "could not set up page reader: " + err.Error()})
		return
	}
	resolve := s.meteredResolverKind(run.UserID, true, "research")
	m, err := resolve(run.Model)
	if err != nil {
		finish(storage.ResearchOutcome{Status: "failed", Error: "model unavailable: " + err.Error()})
		return
	}

	var lastMu sync.Mutex
	var last research.Progress
	pipeline := &research.Pipeline{
		Model:  cappedModel{inner: m, meter: meter},
		Search: s.deps.WebSearch,
		Fetch:  fetcher,
		Limits: s.researchLimits(),
		Redact: s.researchRedactor(),
		OnSearch: func(ctx context.Context, query string, results int, took time.Duration) {
			s.recordSearch(ctx, run.UserID, run.ConversationID, query, "web_search", "", results, took.Milliseconds())
		},
	}
	res, err := pipeline.Run(runCtx, run.Question, func(p research.Progress) {
		lastMu.Lock()
		last = p
		lastMu.Unlock()
		ctx, c := context.WithTimeout(settle, 5*time.Second)
		defer c()
		_ = s.deps.Research.UpdateProgress(ctx, run.ID, progressRecord(p))
	})

	lastMu.Lock()
	partial := progressRecord(last)
	lastMu.Unlock()
	if err != nil {
		if parent.Err() != nil {
			return
		}
		status, msg := "failed", researchFailureMessage(err)
		if runCtx.Err() != nil {
			status, msg = "cancelled", ""
		}
		finish(storage.ResearchOutcome{Status: status, Error: msg, Sources: partial.Sources, Claims: partial.Claims})
		return
	}
	clean := s.researchRedactor()
	finish(storage.ResearchOutcome{
		Status: "succeeded", Report: clean(res.Report),
		Sources: marshalOr(res.Sources, "[]"), Claims: marshalOr(res.Claims, "[]"),
	})
}

func researchFailureMessage(err error) string {
	switch {
	case errors.Is(err, research.ErrNoResults):
		return "No web search results came back. Check the search provider configuration (WEB_SEARCH_PROVIDER and its API key) or rephrase the question."
	case errors.Is(err, research.ErrNoEvidence):
		return "No claim could be verified against the sources that were found. Try a more specific question."
	case errors.Is(err, research.ErrBudget):
		return "budget_exceeded: the run reached its token/cost cap before finishing."
	}
	msg := err.Error()
	if isBudgetStopMessage(msg) {
		return "budget_exceeded: " + msg
	}
	return ellipsize(vault.RedactSecrets(msg, nil), 400)
}

// deliverResearch posts the finished report (or a failure note) into the
// conversation that started the run, once. It waits briefly for the
// conversation's run slot so it never interleaves with a live chat turn.
func (s *Server) deliverResearch(ctx context.Context, run *storage.ResearchRun, o storage.ResearchOutcome) {
	if run.ConversationID == "" || s.deps.Convos == nil || s.deps.Msgs == nil {
		return
	}
	if first, err := s.deps.Research.MarkDelivered(ctx, run.ID); err != nil || !first {
		return
	}
	var release func()
	deadline := time.Now().Add(researchDeliverWait)
	for {
		var ok bool
		if release, ok = s.beginRun(run.ConversationID); ok {
			break
		}
		if time.Now().After(deadline) {
			s.deps.Log.Error("research delivery: conversation busy", "run_id", run.ID)
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	defer release()

	content := o.Report
	var sources []rag.Scored
	if o.Status == "succeeded" {
		var cited []research.Source
		_ = json.Unmarshal(o.Sources, &cited)
		for _, src := range cited {
			sources = append(sources, rag.Scored{
				Chunk:   rag.Chunk{DocumentID: src.URL, DocTitle: src.Title, Heading: src.URL, Content: src.Snippet},
				Context: src.Snippet, Score: 1.0,
			})
		}
	} else {
		content = "Deep research could not finish: " + o.Error
	}
	if err := s.appendRow(ctx, run.UserID, run.ConversationID, model.RoleAssistant, content, sources, run.Model); err != nil {
		s.deps.Log.Error("research delivery", "err", err, "run_id", run.ID)
	}
}

// appendRow adds one row to the conversation's active branch and advances
// the leaf. The caller holds the conversation's run slot.
func (s *Server) appendRow(ctx context.Context, userID, convID string, role model.Role, content string, sources []rag.Scored, modelName string) error {
	conv, err := s.deps.Convos.ByID(ctx, convID, userID)
	if err != nil {
		return err
	}
	rows, err := s.deps.Msgs.ForConversation(ctx, convID, userID)
	if err != nil {
		return err
	}
	leaf, err := s.resolveActiveLeaf(ctx, conv, rows)
	if err != nil {
		return err
	}
	if len(rows) == 0 && role == model.RoleUser {
		_ = s.deps.Convos.SetHeuristicTitle(ctx, convID, userID, deriveConversationTitle(content))
	}
	id, err := s.deps.Msgs.Add(ctx, storage.Message{
		ConversationID: convID, UserID: userID, ParentID: leaf,
		Role: string(role), Content: content,
		Data:    mustJSON(model.Message{Role: role, Content: content}),
		Sources: sourceJSON(sources), Model: modelName,
	})
	if err != nil {
		return err
	}
	if err := s.deps.Convos.SetActiveLeaf(ctx, convID, userID, id); err != nil {
		return err
	}
	return s.deps.Convos.Touch(ctx, convID)
}

// startResearch validates and enqueues a run. Errors are user-presentable.
type researchStartError struct {
	status  int
	code    string
	message string
	denial  *budgetDenial
}

func (e *researchStartError) Error() string { return e.message }

func (s *Server) startResearch(ctx context.Context, userID, question, convID, botID, modelName string, echo bool) (storage.ResearchRun, *researchStartError) {
	if ok, reason := s.researchAvailable(); !ok {
		return storage.ResearchRun{}, &researchStartError{status: http.StatusServiceUnavailable, code: "research_unavailable", message: reason}
	}
	question = strings.TrimSpace(question)
	if question == "" {
		return storage.ResearchRun{}, &researchStartError{status: http.StatusBadRequest, code: "invalid_question", message: "question is required"}
	}
	if utf8.RuneCountInString(question) > maxResearchQuestionChars {
		return storage.ResearchRun{}, &researchStartError{status: http.StatusBadRequest, code: "invalid_question", message: fmt.Sprintf("question must be at most %d characters", maxResearchQuestionChars)}
	}
	if denial := s.budgetDenialFor(ctx, userID); denial != nil {
		return storage.ResearchRun{}, &researchStartError{status: denial.status, code: denial.code, message: denial.message, denial: denial}
	}
	if botID != "" {
		if bot := s.botFor(ctx, userID, &botID); bot != nil {
			if denial := s.botBudgetDenialFor(ctx, *bot); denial != nil {
				return storage.ResearchRun{}, &researchStartError{status: denial.status, code: denial.code, message: denial.message, denial: denial}
			}
		}
	}
	if limit := s.deps.Cfg.ResearchMaxActivePerUser; limit > 0 {
		n, err := s.deps.Research.CountActive(ctx, userID)
		if err != nil {
			return storage.ResearchRun{}, &researchStartError{status: http.StatusInternalServerError, code: "internal", message: "could not check active research runs"}
		}
		if n >= limit {
			return storage.ResearchRun{}, &researchStartError{status: http.StatusTooManyRequests, code: "too_many_research_runs",
				message: fmt.Sprintf("you already have %d research runs in progress; wait for one to finish or cancel it", n)}
		}
	}
	if convID != "" {
		conv, err := s.deps.Convos.ByID(ctx, convID, userID)
		if err != nil {
			return storage.ResearchRun{}, &researchStartError{status: http.StatusNotFound, code: "not_found", message: "conversation not found"}
		}
		if modelName == "" {
			modelName = conv.Model
		}
	}
	if modelName == "" {
		modelName = chat.DefaultModel(s.modelKeys()).ID
	}
	if modelName == "" {
		return storage.ResearchRun{}, &researchStartError{status: http.StatusServiceUnavailable, code: "no_model", message: "no model provider is configured"}
	}
	// A run started from the composer has no turn behind it: take the
	// conversation's run slot and record the question as the user row, so the
	// delivered report always follows a prompt.
	if echo && convID != "" {
		release, ok := s.beginRun(convID)
		if !ok {
			return storage.ResearchRun{}, &researchStartError{status: http.StatusConflict, code: "run_active", message: "a run is already active on this conversation"}
		}
		defer release()
	}
	run, err := s.deps.Research.Create(ctx, storage.ResearchRun{
		UserID: userID, ConversationID: convID, BotID: botID, Question: question, Model: modelName,
	})
	if err != nil {
		return storage.ResearchRun{}, &researchStartError{status: http.StatusInternalServerError, code: "internal", message: "could not start research"}
	}
	if echo && convID != "" {
		if err := s.appendRow(ctx, userID, convID, model.RoleUser, "Deep research: "+question, nil, ""); err != nil {
			s.deps.Log.Error("research echo", "err", err, "run_id", run.ID)
		}
	}
	s.wakeResearchRunner()
	return run, nil
}

// researchToolFuncs binds the chat tools' seams to one user/conversation/bot.
func (s *Server) researchToolFuncs(userID, convID, botID string) (chat.StartResearchFunc, chat.ResearchStatusFunc) {
	start := func(ctx context.Context, question string) (string, error) {
		run, serr := s.startResearch(ctx, userID, question, convID, botID, "", false)
		if serr != nil {
			return "", serr
		}
		return run.ID, nil
	}
	status := func(ctx context.Context, id string) (string, error) {
		run, err := s.deps.Research.Get(ctx, userID, id)
		if err != nil {
			return "", errors.New("research run not found")
		}
		return describeResearchRun(run), nil
	}
	return start, status
}

func describeResearchRun(run storage.ResearchRun) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Research run %s: %s", run.ID, run.Status)
	if run.Stage != "" && (run.Status == "running" || run.Status == "queued") {
		fmt.Fprintf(&sb, " (stage: %s)", run.Stage)
	}
	sb.WriteString("\n")
	switch run.Status {
	case "succeeded":
		report := run.Report
		if utf8.RuneCountInString(report) > researchReportToolChars {
			report = string([]rune(report)[:researchReportToolChars]) + "\n\n[report truncated]"
		}
		sb.WriteString("\n" + report + "\n\nSources:\n")
		var sources []research.Source
		_ = json.Unmarshal(run.Sources, &sources)
		for _, src := range sources {
			fmt.Fprintf(&sb, "[%d] %s — %s\n", src.Index, src.Title, src.URL)
		}
	case "failed":
		sb.WriteString("Error: " + run.Error + "\n")
	}
	return sb.String()
}

type researchRunDTO struct {
	ID             string          `json:"id"`
	Question       string          `json:"question"`
	Model          string          `json:"model"`
	Status         string          `json:"status"`
	Stage          string          `json:"stage"`
	ConversationID string          `json:"conversationId"`
	BotID          string          `json:"botId"`
	Plan           json.RawMessage `json:"plan"`
	Events         json.RawMessage `json:"events"`
	Sources        json.RawMessage `json:"sources"`
	Claims         json.RawMessage `json:"claims"`
	Report         string          `json:"report"`
	Error          string          `json:"error"`
	InputTokens    int             `json:"inputTokens"`
	OutputTokens   int             `json:"outputTokens"`
	Requests       int             `json:"requests"`
	CostUSD        float64         `json:"costUsd"`
	CreatedAt      string          `json:"createdAt"`
	StartedAt      *string         `json:"startedAt"`
	FinishedAt     *string         `json:"finishedAt"`
}

func rawOr(b []byte, def string) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage(def)
	}
	return json.RawMessage(b)
}

func toResearchRunDTO(run storage.ResearchRun, detail bool) researchRunDTO {
	d := researchRunDTO{
		ID: run.ID, Question: run.Question, Model: run.Model, Status: run.Status, Stage: run.Stage,
		ConversationID: run.ConversationID, BotID: run.BotID, Error: run.Error,
		Plan: rawOr(run.Plan, `{"items":[]}`), Events: json.RawMessage("[]"), Sources: json.RawMessage("[]"), Claims: json.RawMessage("[]"),
		InputTokens: run.InputTokens, OutputTokens: run.OutputTokens, Requests: run.Requests,
		CostUSD:   float64(run.CostMicroUsd) / 1e6,
		CreatedAt: run.CreatedAt.UTC().Format(timeRFC3339),
		StartedAt: formatTimePtr(run.StartedAt), FinishedAt: formatTimePtr(run.FinishedAt),
	}
	if detail {
		d.Events = rawOr(run.Events, "[]")
		d.Sources = rawOr(run.Sources, "[]")
		d.Claims = rawOr(run.Claims, "[]")
		d.Report = run.Report
	}
	return d
}

func writeStartError(w http.ResponseWriter, e *researchStartError) {
	if e.denial != nil {
		writeBudgetDenial(w, e.denial)
		return
	}
	writeError(w, e.status, e.code, e.message)
}

func (s *Server) handleResearchConfig(w http.ResponseWriter, _ *http.Request) {
	ok, reason := s.researchAvailable()
	c := s.deps.Cfg
	writeJSON(w, http.StatusOK, map[string]any{
		"available": ok, "reason": reason, "provider": c.WebSearch.Provider,
		"maxSources": c.ResearchMaxSources, "maxSubQueries": c.ResearchMaxSubQueries,
		"maxTokensPerRun": c.ResearchMaxTokens, "maxUsdPerRun": float64(c.ResearchMaxMicroUSD) / 1e6,
		"maxActivePerUser": c.ResearchMaxActivePerUser,
	})
}

func (s *Server) handleStartResearch(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFrom(r.Context())
	var req struct {
		Question       string `json:"question"`
		ConversationID string `json:"conversationId"`
		Model          string `json:"model"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "invalid JSON body")
		return
	}
	run, serr := s.startResearch(r.Context(), userID, req.Question, strings.TrimSpace(req.ConversationID), "", strings.TrimSpace(req.Model), true)
	if serr != nil {
		writeStartError(w, serr)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"run": toResearchRunDTO(run, true)})
}

func (s *Server) handleListResearch(w http.ResponseWriter, r *http.Request) {
	if s.deps.Research == nil {
		writeJSON(w, http.StatusOK, map[string]any{"runs": []researchRunDTO{}})
		return
	}
	userID, _ := userIDFrom(r.Context())
	limit := researchListDefault
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 {
		limit = min(n, researchListMax)
	}
	runs, err := s.deps.Research.List(r.Context(), userID, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not list research runs")
		return
	}
	dtos := make([]researchRunDTO, len(runs))
	for i, run := range runs {
		dtos[i] = toResearchRunDTO(run, false)
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": dtos})
}

func (s *Server) loadResearchRun(w http.ResponseWriter, r *http.Request) (storage.ResearchRun, bool) {
	if s.deps.Research == nil {
		writeError(w, http.StatusNotFound, "not_found", "research run not found")
		return storage.ResearchRun{}, false
	}
	userID, _ := userIDFrom(r.Context())
	run, err := s.deps.Research.Get(r.Context(), userID, r.PathValue("id"))
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "research run not found")
		return storage.ResearchRun{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load research run")
		return storage.ResearchRun{}, false
	}
	return run, true
}

func (s *Server) handleGetResearch(w http.ResponseWriter, r *http.Request) {
	run, ok := s.loadResearchRun(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, toResearchRunDTO(run, true))
}

func (s *Server) handleCancelResearch(w http.ResponseWriter, r *http.Request) {
	run, ok := s.loadResearchRun(w, r)
	if !ok {
		return
	}
	userID, _ := userIDFrom(r.Context())
	switch run.Status {
	case "queued":
		won, err := s.deps.Research.CancelQueued(r.Context(), userID, run.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not cancel run")
			return
		}
		if !won {
			s.CancelResearchRun(run.ID)
		}
	case "running":
		if !s.CancelResearchRun(run.ID) {
			// No live goroutine owns it (orphaned row): settle it directly.
			if _, err := s.deps.Research.Finish(r.Context(), run.ID, storage.ResearchOutcome{
				Status: "cancelled", Sources: rawOr(run.Sources, "[]"), Claims: rawOr(run.Claims, "[]"),
			}); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", "could not cancel run")
				return
			}
		}
	default:
		writeError(w, http.StatusConflict, "already_finished", "run already finished")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": toResearchRunDTO(run, false)})
}

func (s *Server) handleDeleteResearch(w http.ResponseWriter, r *http.Request) {
	if s.deps.Research == nil {
		writeError(w, http.StatusNotFound, "not_found", "research run not found")
		return
	}
	userID, _ := userIDFrom(r.Context())
	err := s.deps.Research.Delete(r.Context(), userID, r.PathValue("id"))
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "finished research run not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not delete research run")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
