package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/cost"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/websearch"
	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/testmodel"
)

type fakeResearch struct {
	mu     sync.Mutex
	nextID int
	rows   []*storage.ResearchRun
}

var _ ResearchStore = (*fakeResearch)(nil)

func (f *fakeResearch) Create(_ context.Context, run storage.ResearchRun) (storage.ResearchRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	run.ID = fmt.Sprintf("r-%d", f.nextID)
	run.Status = "queued"
	run.CreatedAt = time.Now()
	run.Events, run.Sources, run.Claims, run.Plan = []byte("[]"), []byte("[]"), []byte("[]"), []byte(`{"items":[]}`)
	f.rows = append(f.rows, &run)
	return run, nil
}

func (f *fakeResearch) find(id string) *storage.ResearchRun {
	for _, r := range f.rows {
		if r.ID == id {
			return r
		}
	}
	return nil
}

func (f *fakeResearch) Get(_ context.Context, userID, id string) (storage.ResearchRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r := f.find(id); r != nil && r.UserID == userID {
		return *r, nil
	}
	return storage.ResearchRun{}, storage.ErrNotFound
}

func (f *fakeResearch) List(_ context.Context, userID string, limit int) ([]storage.ResearchRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []storage.ResearchRun
	for i := len(f.rows) - 1; i >= 0 && len(out) < limit; i-- {
		if f.rows[i].UserID == userID {
			out = append(out, *f.rows[i])
		}
	}
	return out, nil
}

func (f *fakeResearch) CountActive(_ context.Context, userID string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.rows {
		if r.UserID == userID && (r.Status == "queued" || r.Status == "running") {
			n++
		}
	}
	return n, nil
}

func (f *fakeResearch) ClaimNext(context.Context) (*storage.ResearchRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.rows {
		if r.Status == "queued" {
			r.Status = "running"
			cp := *r
			return &cp, nil
		}
	}
	return nil, nil
}

func (f *fakeResearch) UpdateProgress(_ context.Context, id string, p storage.ResearchProgress) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r := f.find(id); r != nil && r.Status == "running" {
		r.Stage, r.Plan, r.Events, r.Sources, r.Claims = p.Stage, p.Plan, p.Events, p.Sources, p.Claims
	}
	return nil
}

func (f *fakeResearch) Finish(_ context.Context, id string, o storage.ResearchOutcome) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.find(id)
	if r == nil || (r.Status != "queued" && r.Status != "running") {
		return false, nil
	}
	r.Status, r.Report, r.Error, r.Sources, r.Claims = o.Status, o.Report, o.Error, o.Sources, o.Claims
	r.InputTokens, r.OutputTokens, r.Requests, r.CostMicroUsd = o.InputTokens, o.OutputTokens, o.Requests, o.CostMicroUsd
	now := time.Now()
	r.FinishedAt = &now
	return true, nil
}

func (f *fakeResearch) CancelQueued(_ context.Context, userID, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r := f.find(id); r != nil && r.UserID == userID && r.Status == "queued" {
		r.Status = "cancelled"
		return true, nil
	}
	return false, nil
}

func (f *fakeResearch) RecoverRunning(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.rows {
		if r.Status == "running" {
			r.Status = "queued"
		}
	}
	return nil
}

func (f *fakeResearch) MarkDelivered(_ context.Context, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.find(id)
	if r == nil || r.DeliveredAt != nil {
		return false, nil
	}
	now := time.Now()
	r.DeliveredAt = &now
	return true, nil
}

func (f *fakeResearch) Delete(_ context.Context, userID, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, r := range f.rows {
		if r.ID == id && r.UserID == userID && r.Status != "queued" && r.Status != "running" {
			f.rows = append(f.rows[:i], f.rows[i+1:]...)
			return nil
		}
	}
	return storage.ErrNotFound
}

func (f *fakeResearch) status(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.find(id).Status
}

type lockedUsage struct {
	mu sync.Mutex
	fakeUsage
}

func (l *lockedUsage) Add(ctx context.Context, e storage.UsageEvent) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.fakeUsage.Add(ctx, e)
}

func (l *lockedUsage) RecordSearch(ctx context.Context, sq storage.SearchQuery) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.fakeUsage.RecordSearch(ctx, sq)
}

func (l *lockedUsage) kinds() map[string]int {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string]int{}
	for _, e := range l.events {
		out[e.Kind]++
	}
	return out
}

type fakeSearcher struct {
	byQuery map[string][]websearch.Result
	calls   atomic.Int32
}

func (f *fakeSearcher) Search(_ context.Context, q string) ([]websearch.Result, error) {
	f.calls.Add(1)
	return f.byQuery[q], nil
}

type researchEnv struct {
	srv   *Server
	runs  *fakeResearch
	convs *fakeConvos
	msgs  *fakeMsgs
	usage *lockedUsage
	pages *httptest.Server
	hits  *atomic.Int32
}

// researchModel answers by stage so the scripted order does not matter.
func researchModel(plan, verify, report string, usage model.Usage) model.StreamingModel {
	return testmodel.StreamFunc(func(_ context.Context, req model.Request, _ func(model.Delta) error) (model.Response, error) {
		system := req.Messages[0].Content
		out := report
		switch {
		case strings.HasPrefix(system, "You plan web research"):
			out = plan
		case strings.HasPrefix(system, "You fact-check"):
			out = verify
		}
		return model.Response{Message: model.Message{Role: model.RoleAssistant, Content: out}, Usage: usage}, nil
	})
}

func newResearchEnv(t *testing.T, m model.StreamingModel, mutate func(*config.Config)) *researchEnv {
	t.Helper()
	hits := &atomic.Int32{}
	pages := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<html><body><p>The Mars rover landed in Jezero crater in February 2021.</p><p>token sk-abcdefghijklmnopqrstuvwxyz1234</p></body></html>")
	}))
	t.Cleanup(pages.Close)

	cfg := config.Config{
		ResearchEnabled: true, ResearchConcurrency: 1, ResearchMaxActivePerUser: 2,
		ResearchMaxSources: 5, ResearchMaxSubQueries: 3, ToolAllowPrivateHosts: true,
		WebSearch: websearch.Config{Provider: "tavily"},
	}
	if mutate != nil {
		mutate(&cfg)
	}
	msgs := newFakeMsgs()
	convs := newFakeConvos(msgs)
	usage := &lockedUsage{}
	runs := &fakeResearch{}
	s := &Server{deps: ServerDeps{
		Cfg: cfg, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Profiles: newFakeProfiles(), Convos: convs, Msgs: msgs, Usage: usage, Research: runs,
		Rates:     cost.Table{Default: cost.Rates{ChatInputPerM: 0.3, ChatOutputPerM: 2.5}},
		ModelKeys: chat.ProviderKeys{Gemini: "test"},
		WebSearch: &fakeSearcher{byQuery: map[string][]websearch.Result{
			"mars rover landing": {
				{Title: "NASA", URL: pages.URL + "/nasa", Snippet: "Perseverance landed."},
				{Title: "ESA", URL: pages.URL + "/esa?x=1", Snippet: "Jezero crater."},
			},
		}},
	}}
	s.workflowModels = func(string) (model.StreamingModel, error) { return m, nil }
	return &researchEnv{srv: s, runs: runs, convs: convs, msgs: msgs, usage: usage, pages: pages, hits: hits}
}

const (
	happyPlan   = `{"queries":["mars rover landing"]}`
	happyVerify = `{"claims":[{"claim":"The rover landed in Jezero crater in February 2021","evidence":[
		{"source":1,"quote":"The Mars rover landed in Jezero crater in February 2021."},
		{"source":2,"quote":"The Mars rover landed in Jezero crater in February 2021."}]}]}`
	happyReport = "# Mars\n\nThe rover landed in Jezero crater in February 2021 [1][2]."
)

func (e *researchEnv) post(t *testing.T, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	e.srv.handleStartResearch(rec, authedJSONReq(http.MethodPost, "/api/research", body, "u-1"))
	return rec
}

func (e *researchEnv) get(t *testing.T, id string) researchRunDTO {
	t.Helper()
	req := authedJSONReq(http.MethodGet, "/api/research/"+id, nil, "u-1")
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	e.srv.handleGetResearch(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("get %s: %d %s", id, rec.Code, rec.Body.String())
	}
	var dto researchRunDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
		t.Fatal(err)
	}
	return dto
}

func (e *researchEnv) start(t *testing.T) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	e.srv.StartResearchRunner(ctx)
	t.Cleanup(cancel)
	return cancel
}

func (e *researchEnv) waitFor(t *testing.T, id, status string) researchRunDTO {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if e.runs.status(id) == status {
			e.srv.research.Load().live.Wait()
			return e.get(t, id)
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("run %s never reached %q (is %q)", id, status, e.runs.status(id))
	return researchRunDTO{}
}

func (e *researchEnv) runID(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if rec.Code != http.StatusAccepted {
		t.Fatalf("start: %d %s", rec.Code, rec.Body.String())
	}
	var out struct{ Run researchRunDTO }
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out.Run.ID
}

func TestResearchRunEndToEndDeliversCitedReport(t *testing.T) {
	m := researchModel(happyPlan, happyVerify, happyReport, model.Usage{InputTokens: 100, OutputTokens: 40})
	e := newResearchEnv(t, m, nil)
	conv := e.convs.mustCreate("u-1", "")
	e.start(t)

	id := e.runID(t, e.post(t, map[string]any{"question": "When did the Mars rover land?", "conversationId": conv.ID}))
	dto := e.waitFor(t, id, "succeeded")

	if !strings.Contains(dto.Report, "[1][2]") || dto.Stage != "done" {
		t.Fatalf("report/stage: %q %q", dto.Report, dto.Stage)
	}
	var sources []map[string]any
	_ = json.Unmarshal(dto.Sources, &sources)
	if len(sources) != 2 || sources[0]["index"].(float64) != 1 {
		t.Fatalf("sources: %s", dto.Sources)
	}
	var plan struct{ Items []struct{ ID, Status string } }
	_ = json.Unmarshal(dto.Plan, &plan)
	if len(plan.Items) != 5 {
		t.Fatalf("plan: %s", dto.Plan)
	}
	for _, it := range plan.Items {
		if it.Status != "completed" {
			t.Fatalf("plan step %s is %s", it.ID, it.Status)
		}
	}
	if dto.Requests != 3 || dto.InputTokens != 300 || dto.OutputTokens != 120 || dto.CostUSD <= 0 {
		t.Fatalf("usage: %+v", dto)
	}
	if strings.Contains(dto.Report, "sk-abcdef") || strings.Contains(string(dto.Events), "sk-abcdef") {
		t.Fatal("secrets must never be stored")
	}

	if got := e.usage.kinds()["research"]; got != 3 {
		t.Fatalf("each model call is metered as research, got %d events: %v", got, e.usage.kinds())
	}
	e.usage.mu.Lock()
	searches := len(e.usage.searches)
	e.usage.mu.Unlock()
	if searches != 1 {
		t.Fatalf("searches recorded: %d", searches)
	}

	var delivered *storage.Message
	for i := range e.msgs.rows {
		if e.msgs.rows[i].Role == "assistant" && e.msgs.rows[i].ConversationID == conv.ID {
			delivered = &e.msgs.rows[i]
		}
	}
	if delivered == nil || !strings.Contains(delivered.Content, "[1][2]") {
		t.Fatalf("report not delivered to the conversation: %+v", e.msgs.rows)
	}
	var rows []map[string]any
	_ = json.Unmarshal(delivered.Sources, &rows)
	if len(rows) != 2 || rows[0]["url"] == "" {
		t.Fatalf("delivered message must carry numbered sources: %s", delivered.Sources)
	}
	got, _ := e.convs.ByID(context.Background(), conv.ID, "u-1")
	if got.ActiveLeafID == nil || *got.ActiveLeafID != delivered.ID {
		t.Fatalf("active leaf not advanced to the report")
	}
	if delivered.ParentID == "" || !messageRow(e.msgs, conv.ID, "user", "Deep research: When did the Mars rover land?") {
		t.Fatalf("the composer question must be recorded as the user turn the report answers: %+v", e.msgs.rows)
	}
}

func TestResearchComposerStartIsRefusedWhileConversationBusyAndToolStartAddsNoUserRow(t *testing.T) {
	m := researchModel(happyPlan, happyVerify, happyReport, model.Usage{InputTokens: 1})
	e := newResearchEnv(t, m, nil)
	conv := e.convs.mustCreate("u-1", "")
	release, ok := e.srv.beginRun(conv.ID)
	if !ok {
		t.Fatal("setup")
	}
	rec := e.post(t, map[string]any{"question": "q", "conversationId": conv.ID})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "run_active") {
		t.Fatalf("busy conversation: %d %s", rec.Code, rec.Body.String())
	}
	if n, _ := e.runs.CountActive(context.Background(), "u-1"); n != 0 {
		t.Fatalf("a refused start must not enqueue a run, got %d", n)
	}
	release()

	start, _ := e.srv.researchToolFuncs("u-1", conv.ID, "")
	if _, err := start(context.Background(), "from a tool call"); err != nil {
		t.Fatal(err)
	}
	if messageRow(e.msgs, conv.ID, "user", "Deep research:") {
		t.Fatal("a tool-started run already has its user turn; no echo row")
	}
}

func TestResearchUnavailableWithoutSearchProvider(t *testing.T) {
	e := newResearchEnv(t, researchModel("", "", "", model.Usage{}), nil)
	e.srv.deps.WebSearch = nil

	rec := e.post(t, map[string]any{"question": "q"})
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "research_unavailable") {
		t.Fatalf("want 503 research_unavailable, got %d %s", rec.Code, rec.Body.String())
	}
	cfgRec := httptest.NewRecorder()
	e.srv.handleResearchConfig(cfgRec, authedJSONReq(http.MethodGet, "/api/research/config", nil, "u-1"))
	var cfg struct {
		Available bool
		Reason    string
	}
	_ = json.Unmarshal(cfgRec.Body.Bytes(), &cfg)
	if cfg.Available || !strings.Contains(cfg.Reason, "WEB_SEARCH_PROVIDER") {
		t.Fatalf("config must explain how to enable it: %+v", cfg)
	}
	e.srv.StartResearchRunner(context.Background())
	if e.srv.research.Load() != nil {
		t.Fatal("runner must not start while unavailable")
	}
	tools, err := e.srv.userTools(context.Background(), "u-1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools {
		if tl.Name == chat.DeepResearchToolName {
			t.Fatal("deep_research must not be registered while unavailable")
		}
	}
}

func TestResearchToolRegisteredWhenAvailableAndHonoursApprovalSetting(t *testing.T) {
	e := newResearchEnv(t, researchModel("", "", "", model.Usage{}), nil)
	tools, err := e.srv.userTools(context.Background(), "u-1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tl := range tools {
		names[tl.Name] = true
	}
	if !names[chat.DeepResearchToolName] || !names[chat.ResearchStatusToolName] {
		t.Fatalf("research tools missing: %v", names)
	}
	deps := e.srv.buildDeps("u-1", "c-1", "", nil, nil, nil)
	if deps.StartResearch == nil || deps.ResearchStatus == nil {
		t.Fatal("deps must carry the research seams")
	}
}

func TestResearchValidationAndActiveCap(t *testing.T) {
	e := newResearchEnv(t, researchModel("", "", "", model.Usage{}), nil)
	if rec := e.post(t, map[string]any{"question": "  "}); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty question: %d", rec.Code)
	}
	if rec := e.post(t, map[string]any{"question": strings.Repeat("x", maxResearchQuestionChars+1)}); rec.Code != http.StatusBadRequest {
		t.Fatalf("overlong question: %d", rec.Code)
	}
	if rec := e.post(t, map[string]any{"question": "q", "conversationId": "nope"}); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign conversation: %d", rec.Code)
	}
	e.runID(t, e.post(t, map[string]any{"question": "one"}))
	e.runID(t, e.post(t, map[string]any{"question": "two"}))
	rec := e.post(t, map[string]any{"question": "three"})
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "too_many_research_runs") {
		t.Fatalf("cap: %d %s", rec.Code, rec.Body.String())
	}
}

func TestResearchPerRunTokenCapStopsRunAndKeepsPartialEvidence(t *testing.T) {
	m := researchModel(happyPlan, happyVerify, happyReport, model.Usage{InputTokens: 600, OutputTokens: 100})
	e := newResearchEnv(t, m, func(c *config.Config) { c.ResearchMaxTokens = 1000 })
	e.start(t)
	id := e.runID(t, e.post(t, map[string]any{"question": "q"}))
	dto := e.waitFor(t, id, "succeeded")
	if !strings.Contains(dto.Report, "[1]") {
		t.Fatalf("cap hit while reporting must still produce a report: %q", dto.Report)
	}
	if dto.Requests != 2 {
		t.Fatalf("the third call must be refused by the cap, got %d requests", dto.Requests)
	}

	m2 := researchModel(happyPlan, happyVerify, happyReport, model.Usage{InputTokens: 2000})
	e2 := newResearchEnv(t, m2, func(c *config.Config) { c.ResearchMaxTokens = 1000 })
	e2.start(t)
	id2 := e2.runID(t, e2.post(t, map[string]any{"question": "q"}))
	failed := e2.waitFor(t, id2, "failed")
	if !strings.HasPrefix(failed.Error, "budget_exceeded") {
		t.Fatalf("cap hit before verify must fail with budget_exceeded: %q", failed.Error)
	}
}

func TestResearchPerRunUSDCap(t *testing.T) {
	m := researchModel(happyPlan, happyVerify, happyReport, model.Usage{InputTokens: 1_000_000})
	e := newResearchEnv(t, m, func(c *config.Config) { c.ResearchMaxMicroUSD = 200_000 })
	e.start(t)
	id := e.runID(t, e.post(t, map[string]any{"question": "q"}))
	dto := e.waitFor(t, id, "failed")
	if !strings.HasPrefix(dto.Error, "budget_exceeded") || dto.CostUSD < 0.3 {
		t.Fatalf("usd cap: %+v", dto)
	}
}

func TestResearchNoResultsFailsWithGuidanceAndNotifiesConversation(t *testing.T) {
	m := researchModel(`{"queries":["nothing here"]}`, "", "", model.Usage{InputTokens: 5})
	e := newResearchEnv(t, m, nil)
	conv := e.convs.mustCreate("u-1", "")
	e.start(t)
	id := e.runID(t, e.post(t, map[string]any{"question": "q", "conversationId": conv.ID}))
	dto := e.waitFor(t, id, "failed")
	if !strings.Contains(dto.Error, "WEB_SEARCH_PROVIDER") {
		t.Fatalf("no-results message must explain provider setup: %q", dto.Error)
	}
	if !messageRow(e.msgs, conv.ID, "assistant", "could not finish") {
		t.Fatal("failure must be reported in the conversation")
	}
}

func TestResearchSSRFBlockedHostsAreNeverFetched(t *testing.T) {
	m := researchModel(happyPlan, `{"claims":[{"claim":"Perseverance landed","evidence":[{"source":1,"quote":"Perseverance landed."},{"source":2,"quote":"Jezero crater."}]}]}`, "Perseverance landed [1][2].", model.Usage{InputTokens: 1})
	e := newResearchEnv(t, m, func(c *config.Config) { c.ToolAllowPrivateHosts = false })
	e.start(t)
	id := e.runID(t, e.post(t, map[string]any{"question": "q"}))
	dto := e.waitFor(t, id, "failed")
	if !strings.Contains(dto.Error, "No claim could be verified") {
		t.Fatalf("snippet-only single-source claims are weak and dropped: %q", dto.Error)
	}
	if e.hits.Load() != 0 {
		t.Fatalf("private/loopback pages must never be requested, got %d hits", e.hits.Load())
	}
	if !strings.Contains(string(dto.Events), "using its search snippet") {
		t.Fatalf("blocked read must degrade to the snippet: %s", dto.Events)
	}
}

func TestResearchFetcherBlocksPrivateAddressesUnlessAllowed(t *testing.T) {
	e := newResearchEnv(t, researchModel("", "", "", model.Usage{}), func(c *config.Config) { c.ToolAllowPrivateHosts = false })
	f, err := e.srv.newResearchFetcher()
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{e.pages.URL + "/x", "http://169.254.169.254/latest/meta-data", "http://[::1]/", "file:///etc/passwd"} {
		if _, err := f.Fetch(context.Background(), u); err == nil {
			t.Fatalf("%s must be blocked", u)
		}
	}
	if e.hits.Load() != 0 {
		t.Fatalf("blocked fetches reached the server %d times", e.hits.Load())
	}
	e.srv.deps.Cfg.ToolAllowPrivateHosts = true
	f, _ = e.srv.newResearchFetcher()
	text, err := f.Fetch(context.Background(), e.pages.URL+"/x")
	if err != nil || !strings.Contains(text, "Jezero") {
		t.Fatalf("allowed host: %q %v", text, err)
	}
}

func TestResearchCancelRunning(t *testing.T) {
	started := make(chan struct{})
	var once sync.Once
	m := testmodel.StreamFunc(func(ctx context.Context, _ model.Request, _ func(model.Delta) error) (model.Response, error) {
		once.Do(func() { close(started) })
		<-ctx.Done()
		return model.Response{}, ctx.Err()
	})
	e := newResearchEnv(t, m, nil)
	e.start(t)
	id := e.runID(t, e.post(t, map[string]any{"question": "q"}))
	<-started

	req := authedJSONReq(http.MethodPost, "/api/research/"+id+"/cancel", nil, "u-1")
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	e.srv.handleCancelResearch(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body.String())
	}
	e.waitFor(t, id, "cancelled")

	rec = httptest.NewRecorder()
	e.srv.handleCancelResearch(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("cancelling a finished run: %d", rec.Code)
	}
}

func TestResearchCancelQueuedNeverRuns(t *testing.T) {
	e := newResearchEnv(t, researchModel("", "", "", model.Usage{}), nil)
	id := e.runID(t, e.post(t, map[string]any{"question": "q"}))
	req := authedJSONReq(http.MethodPost, "/api/research/"+id+"/cancel", nil, "u-1")
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	e.srv.handleCancelResearch(rec, req)
	if rec.Code != http.StatusOK || e.runs.status(id) != "cancelled" {
		t.Fatalf("cancel queued: %d %s", rec.Code, e.runs.status(id))
	}
	if run, _ := e.runs.ClaimNext(context.Background()); run != nil {
		t.Fatal("a cancelled run must not be claimable")
	}
}

func TestResearchRunsAreScopedToTheirOwner(t *testing.T) {
	e := newResearchEnv(t, researchModel("", "", "", model.Usage{}), nil)
	id := e.runID(t, e.post(t, map[string]any{"question": "q"}))

	req := authedJSONReq(http.MethodGet, "/api/research/"+id, nil, "u-2")
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	e.srv.handleGetResearch(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("other user must get 404, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	e.srv.handleListResearch(rec, authedJSONReq(http.MethodGet, "/api/research", nil, "u-2"))
	var list struct{ Runs []researchRunDTO }
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list.Runs) != 0 {
		t.Fatalf("list leaked another user's runs: %+v", list)
	}
}

func TestResearchListOmitsHeavyFieldsAndDeleteRequiresFinished(t *testing.T) {
	m := researchModel(happyPlan, happyVerify, happyReport, model.Usage{InputTokens: 1})
	e := newResearchEnv(t, m, nil)
	e.start(t)
	id := e.runID(t, e.post(t, map[string]any{"question": "q"}))
	e.waitFor(t, id, "succeeded")

	rec := httptest.NewRecorder()
	e.srv.handleListResearch(rec, authedJSONReq(http.MethodGet, "/api/research", nil, "u-1"))
	var list struct{ Runs []researchRunDTO }
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list.Runs) != 1 || list.Runs[0].Report != "" || string(list.Runs[0].Sources) != "[]" {
		t.Fatalf("list must be light: %+v", list.Runs)
	}

	req := authedJSONReq(http.MethodDelete, "/api/research/"+id, nil, "u-1")
	req.SetPathValue("id", id)
	rec = httptest.NewRecorder()
	e.srv.handleDeleteResearch(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	e.srv.handleDeleteResearch(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("second delete: %d", rec.Code)
	}
}

func TestResearchRecoversStrandedRunOnBoot(t *testing.T) {
	m := researchModel(happyPlan, happyVerify, happyReport, model.Usage{InputTokens: 1})
	e := newResearchEnv(t, m, nil)
	run, _ := e.runs.Create(context.Background(), storage.ResearchRun{UserID: "u-1", Question: "q", Model: "gemini-3.5-flash"})
	_, _ = e.runs.ClaimNext(context.Background())
	if e.runs.status(run.ID) != "running" {
		t.Fatal("setup: run should be stranded running")
	}
	e.start(t)
	e.waitFor(t, run.ID, "succeeded")
}

func TestResearchToolFuncsStartAndDescribe(t *testing.T) {
	m := researchModel(happyPlan, happyVerify, happyReport, model.Usage{InputTokens: 1})
	e := newResearchEnv(t, m, nil)
	conv := e.convs.mustCreate("u-1", "")
	start, status := e.srv.researchToolFuncs("u-1", conv.ID, "")
	id, err := start(context.Background(), "How?")
	if err != nil || id == "" {
		t.Fatalf("start: %q %v", id, err)
	}
	text, err := status(context.Background(), id)
	if err != nil || !strings.Contains(text, "queued") {
		t.Fatalf("status while queued: %q %v", text, err)
	}
	e.start(t)
	e.waitFor(t, id, "succeeded")
	text, _ = status(context.Background(), id)
	if !strings.Contains(text, "[1][2]") || !strings.Contains(text, "Sources:") || !strings.Contains(text, "/nasa") {
		t.Fatalf("status when done must carry the report and sources: %q", text)
	}
	if _, err := status(context.Background(), "missing"); err == nil {
		t.Fatal("unknown run must error")
	}
	otherStart, otherStatus := e.srv.researchToolFuncs("u-2", "", "")
	_ = otherStart
	if _, err := otherStatus(context.Background(), id); err == nil {
		t.Fatal("another user's run must not be readable through the tool")
	}
}

func TestDeliverResearchIsIdempotent(t *testing.T) {
	e := newResearchEnv(t, researchModel("", "", "", model.Usage{}), nil)
	conv := e.convs.mustCreate("u-1", "")
	run, _ := e.runs.Create(context.Background(), storage.ResearchRun{UserID: "u-1", ConversationID: conv.ID, Question: "q"})
	o := storage.ResearchOutcome{Status: "succeeded", Report: "R [1]", Sources: []byte(`[{"index":1,"title":"T","url":"https://a.example","snippet":"s"}]`)}
	e.srv.deliverResearch(context.Background(), &run, o)
	e.srv.deliverResearch(context.Background(), &run, o)
	n := 0
	for _, m := range e.msgs.rows {
		if m.Content == "R [1]" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("report posted %d times", n)
	}
}

func TestResearchExhaustedUserBudgetFailsBeforeAnySearch(t *testing.T) {
	rs := newResearchEnv(t, researchModel(happyPlan, happyVerify, happyReport, model.Usage{InputTokens: 1}), func(c *config.Config) {
		c.Budget = config.BudgetConfig{DailyTokens: 10}
	})
	rs.srv.deps.Budgets = newFakeBudgets()
	rs.srv.deps.Spend = &fakeSpend{usage: &fakeUsage{}, base: storage.WindowSpend{DayTokens: 50}}
	searcher := rs.srv.deps.WebSearch.(*fakeSearcher)

	rec := rs.post(t, map[string]any{"question": "q"})
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "budget") {
		t.Fatalf("start must be refused with the budget denial: %d %s", rec.Code, rec.Body.String())
	}

	run, _ := rs.runs.Create(context.Background(), storage.ResearchRun{UserID: "u-1", Question: "q", Model: "gemini-3.5-flash"})
	rs.start(t)
	dto := rs.waitFor(t, run.ID, "failed")
	if dto.Error == "" || searcher.calls.Load() != 0 {
		t.Fatalf("a run queued before the cap was hit must fail before searching: err=%q searches=%d", dto.Error, searcher.calls.Load())
	}
}
