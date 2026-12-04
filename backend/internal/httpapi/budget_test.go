package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth/authtest"
	"github.com/abubakarsiddik31/golem-chatbot/internal/budget"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/cost"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem/embedding"
	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/testmodel"
)

type fakeBudgets struct {
	mu      sync.Mutex
	rows    map[string]storage.UserBudget
	getErr  error
	getHits int
}

func newFakeBudgets() *fakeBudgets { return &fakeBudgets{rows: map[string]storage.UserBudget{}} }

var _ BudgetStore = (*fakeBudgets)(nil)

func (f *fakeBudgets) Get(_ context.Context, userID string) (storage.UserBudget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.getHits++
	if f.getErr != nil {
		return storage.UserBudget{}, f.getErr
	}
	row, ok := f.rows[userID]
	if !ok {
		return storage.UserBudget{UserID: userID}, nil
	}
	return row, nil
}

func (f *fakeBudgets) ListAll(context.Context) (map[string]storage.UserBudget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]storage.UserBudget{}
	for k, v := range f.rows {
		out[k] = v
	}
	return out, nil
}

func (f *fakeBudgets) SetLimits(_ context.Context, userID string, l storage.BudgetLimits, by string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	row := f.rows[userID]
	row.UserID, row.Limits, row.UpdatedBy = userID, l, &by
	f.rows[userID] = row
	return nil
}

func (f *fakeBudgets) Suspend(_ context.Context, userID, reason, by string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	row := f.rows[userID]
	now := time.Now()
	row.UserID, row.SuspendedAt, row.SuspendedReason, row.UpdatedBy = userID, &now, reason, &by
	f.rows[userID] = row
	return nil
}

func (f *fakeBudgets) Unsuspend(_ context.Context, userID, by string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	row := f.rows[userID]
	row.SuspendedAt, row.SuspendedReason = nil, ""
	f.rows[userID] = row
	return nil
}

func (f *fakeBudgets) set(userID string, row storage.UserBudget) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row.UserID = userID
	f.rows[userID] = row
}

// fakeSpend sums the fake ledger plus a seeded base, treating every recorded
// event as inside both windows.
type fakeSpend struct {
	mu    sync.Mutex
	usage *fakeUsage
	base  storage.WindowSpend
	calls int
	err   error
}

var _ SpendStore = (*fakeSpend)(nil)

func (f *fakeSpend) WindowSpend(context.Context, string, time.Time, time.Time) (storage.WindowSpend, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return storage.WindowSpend{}, f.err
	}
	s := f.base
	for _, e := range f.usage.events {
		tok, micros := int64(e.InputTokens+e.OutputTokens), e.CostMicros
		s.DayTokens += tok
		s.MonthTokens += tok
		s.DayMicros += micros
		s.MonthMicros += micros
	}
	return s, nil
}

func (f *fakeSpend) WindowSpendAll(ctx context.Context, ds, ms time.Time) (map[string]storage.WindowSpend, error) {
	s, err := f.WindowSpend(ctx, "", ds, ms)
	return map[string]storage.WindowSpend{"u-1": s}, err
}

type budgetEnv struct {
	t       *testing.T
	srv     *Server
	h       http.Handler
	token   string
	convs   *fakeConvos
	msgs    *fakeMsgs
	usage   *fakeUsage
	pending *fakePending
	tools   *fakeToolStore
	budgets *fakeBudgets
	spend   *fakeSpend
	model   model.StreamingModel
}

type envOpt func(*ServerDeps)

func newBudgetEnv(t *testing.T, m model.StreamingModel, def config.BudgetConfig, opts ...envOpt) *budgetEnv {
	t.Helper()
	tm, err := auth.NewTokenMaker(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	e := &budgetEnv{t: t, model: m, pending: &fakePending{}, tools: newFakeToolStore(), budgets: newFakeBudgets()}
	e.msgs = newFakeMsgs()
	e.convs = newFakeConvos(e.msgs)
	e.usage = newFakeUsage()
	e.spend = &fakeSpend{usage: e.usage}
	cfg := config.Config{Budget: def}
	cfg.ToolAllowPrivateHosts = true
	deps := ServerDeps{
		Cfg:       cfg,
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:      authtest.NewService(testSecret),
		Tokens:    tm,
		Profiles:  newFakeProfiles(),
		Memories:  newFakeMemories(),
		Convos:    e.convs,
		Msgs:      e.msgs,
		Feedback:  newFakeFeedback(e.msgs),
		Usage:     e.usage,
		Tools:     e.tools,
		Pending:   e.pending,
		Agent:     newTestAgent(t, m),
		Rates:     cost.Table{Default: cost.Rates{ChatInputPerM: 0.3, ChatOutputPerM: 2.5}},
		ModelKeys: chat.ProviderKeys{Gemini: "test"},
		Budgets:   e.budgets,
		Spend:     e.spend,
	}
	for _, o := range opts {
		o(&deps)
	}
	e.srv, e.h = NewServerWithRunner(deps)
	e.token = mintToken(t, tm, "u-1")
	return e
}

func mintToken(t *testing.T, tm *auth.TokenMaker, userID string) string {
	t.Helper()
	tok, _, err := tm.Issue(userID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (e *budgetEnv) do(method, path string, body any) *httptest.ResponseRecorder {
	return doJSON(e.h, method, path, e.token, body)
}

func (e *budgetEnv) post(convID, content string) *httptest.ResponseRecorder {
	return e.do(http.MethodPost, "/api/conversations/"+convID+"/messages", map[string]string{"content": content})
}

func (e *budgetEnv) invalidate() { e.srv.invalidateBudget("u-1") }

func (e *budgetEnv) held() budget.Held { return e.srv.bud.reservations().Held("u-1") }

type errorBody struct {
	Code     string  `json:"code"`
	Message  string  `json:"message"`
	Window   string  `json:"window"`
	Metric   string  `json:"metric"`
	Limit    float64 `json:"limit"`
	Used     float64 `json:"used"`
	ResetsAt string  `json:"resetsAt"`
}

func decodeErr(t *testing.T, rec *httptest.ResponseRecorder) errorBody {
	t.Helper()
	var body struct {
		Error errorBody `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	return body.Error
}

func okResponse(in, out int) model.Response {
	return model.Response{
		Message: model.Message{Role: model.RoleAssistant, Content: "answer"},
		Usage:   model.Usage{InputTokens: in, OutputTokens: out},
	}
}

func (e *budgetEnv) seedTurn(truncated bool) (storage.Conversation, string, string) {
	conv := e.convs.mustCreate("u-1", "")
	uid, _ := e.msgs.Add(context.Background(), storage.Message{
		ConversationID: conv.ID, UserID: "u-1", Role: "user", Content: "question",
		Data: mustJSON(model.Message{Role: model.RoleUser, Content: "question"}),
	})
	aid, _ := e.msgs.Add(context.Background(), storage.Message{
		ConversationID: conv.ID, UserID: "u-1", Role: "assistant", ParentID: uid, Content: "partial", Truncated: truncated,
		Data: mustJSON(model.Message{Role: model.RoleAssistant, Content: "partial"}),
	})
	_ = e.convs.SetActiveLeaf(context.Background(), conv.ID, "u-1", aid)
	return conv, uid, aid
}

func assertBudgetExceeded(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429; body %s", rec.Code, rec.Body.String())
	}
	b := decodeErr(t, rec)
	if b.Code != "budget_exceeded" || b.Window != "daily" || b.Metric != "tokens" || b.Limit != 100 || b.Used < 100 {
		t.Fatalf("error body = %+v", b)
	}
	if _, err := time.Parse(time.RFC3339, b.ResetsAt); err != nil {
		t.Fatalf("resetsAt %q: %v", b.ResetsAt, err)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("missing Retry-After")
	}
}

var overDaily = config.BudgetConfig{DailyTokens: 100, WarnPercent: 80}

func TestSendOverBudgetIs429AndWritesNoRows(t *testing.T) {
	m := testmodel.New()
	e := newBudgetEnv(t, m, overDaily)
	e.spend.base = storage.WindowSpend{DayTokens: 100}
	conv := e.convs.mustCreate("u-1", "")

	rec := e.post(conv.ID, "hello")
	assertBudgetExceeded(t, rec)
	if e.msgs.count() != 0 {
		t.Fatalf("429 left %d orphan rows", e.msgs.count())
	}
	if len(m.Requests()) != 0 {
		t.Fatal("model was called for a blocked run")
	}
	if e.convs.convs[conv.ID].Title != "" && e.convs.convs[conv.ID].Title != "New conversation" {
		t.Fatalf("heuristic title written before the gate: %q", e.convs.convs[conv.ID].Title)
	}
}

func TestEditRegenerateContinueOverBudgetWriteNothing(t *testing.T) {
	m := testmodel.New()
	e := newBudgetEnv(t, m, overDaily)
	conv, uid, _ := e.seedTurn(true)
	before := e.msgs.count()
	e.spend.base = storage.WindowSpend{DayTokens: 100}

	for name, rec := range map[string]*httptest.ResponseRecorder{
		"edit":       e.do(http.MethodPost, "/api/conversations/"+conv.ID+"/messages/"+uid+"/edit", map[string]string{"content": "changed"}),
		"regenerate": e.do(http.MethodPost, "/api/conversations/"+conv.ID+"/regenerate", nil),
		"continue":   e.do(http.MethodPost, "/api/conversations/"+conv.ID+"/continue", nil),
	} {
		t.Run(name, func(t *testing.T) {
			assertBudgetExceeded(t, rec)
			if e.msgs.count() != before {
				t.Fatalf("%s wrote rows: %d -> %d", name, before, e.msgs.count())
			}
		})
	}
	if len(m.Requests()) != 0 {
		t.Fatal("model was called for a blocked run")
	}
}

func TestApprovalsOverBudgetLeavesCallsPending(t *testing.T) {
	gated := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("gated tool must not run for a blocked resume")
	}))
	defer gated.Close()
	m := testmodel.New().
		Respond(toolCallResponse("call-1", "get_weather", json.RawMessage(`{"city":"x"}`))).
		Respond(okResponse(4, 2))
	e := newBudgetEnv(t, m, config.BudgetConfig{})
	_, _ = e.tools.Create(context.Background(), storedWeatherTool(t, "u-1", gated.URL+"/wx/{{city}}", true))
	conv := e.convs.mustCreate("u-1", "")
	rec := e.post(conv.ID, "go")
	callID := announcedCallID(t, rec.Body.String())
	rows := e.msgs.count()

	e.budgets.set("u-1", storage.UserBudget{Limits: storage.BudgetLimits{DailyTokens: i64p(100)}})
	e.invalidate()
	e.spend.base = storage.WindowSpend{DayTokens: 100}
	rec = e.do(http.MethodPost, "/api/conversations/"+conv.ID+"/approvals", map[string]any{
		"decisions": []map[string]any{{"callId": callID, "approved": true}},
	})
	assertBudgetExceeded(t, rec)
	if got := e.pending.snapshot(); len(got) != 1 || got[0].Status != "pending" {
		t.Fatalf("blocked approvals must leave the call pending: %+v", got)
	}
	if e.msgs.count() != rows {
		t.Fatalf("blocked approvals wrote rows: %d -> %d", rows, e.msgs.count())
	}

	e.spend.base = storage.WindowSpend{}
	rec = e.do(http.MethodPost, "/api/conversations/"+conv.ID+"/approvals", map[string]any{
		"decisions": []map[string]any{{"callId": callID, "approved": false}},
	})
	if !strings.Contains(rec.Body.String(), "event: done") {
		t.Fatalf("approvals should resume once headroom returns:\n%s", rec.Body.String())
	}
}

func i64p(v int64) *int64 { return &v }

func TestUnderBudgetRunSucceedsAndReleasesReservation(t *testing.T) {
	m := testmodel.New().Respond(okResponse(5, 5))
	e := newBudgetEnv(t, m, config.BudgetConfig{DailyTokens: 1000})
	conv := e.convs.mustCreate("u-1", "")

	rec := e.post(conv.ID, "hello")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "event: done") {
		t.Fatalf("run: %d %s", rec.Code, rec.Body.String())
	}
	if h := e.held(); h != (budget.Held{}) {
		t.Fatalf("reservation not released: %+v", h)
	}
	if e.srv.bud.reservations().Users() != 0 {
		t.Fatal("reservation entry leaked")
	}
}

func TestUnlimitedRunsSkipTheLedgerQuery(t *testing.T) {
	m := testmodel.New().Respond(okResponse(5, 5))
	e := newBudgetEnv(t, m, config.BudgetConfig{})
	conv := e.convs.mustCreate("u-1", "")
	if rec := e.post(conv.ID, "hello"); rec.Code != http.StatusOK {
		t.Fatalf("run: %d", rec.Code)
	}
	if e.spend.calls != 0 {
		t.Fatalf("unlimited user triggered %d ledger queries", e.spend.calls)
	}
}

func TestNullZeroAndDefaultCapSemantics(t *testing.T) {
	m := testmodel.New().Respond(okResponse(1, 1)).Respond(okResponse(1, 1)).Respond(okResponse(1, 1))
	e := newBudgetEnv(t, m, overDaily)
	e.spend.base = storage.WindowSpend{DayTokens: 100}
	conv := e.convs.mustCreate("u-1", "")

	assertBudgetExceeded(t, e.post(conv.ID, "inherit default"))

	e.budgets.set("u-1", storage.UserBudget{Limits: storage.BudgetLimits{DailyTokens: i64p(0)}})
	e.invalidate()
	if rec := e.post(conv.ID, "explicit unlimited"); rec.Code != http.StatusOK {
		t.Fatalf("0 override must lift the default cap: %d %s", rec.Code, rec.Body.String())
	}

	e.budgets.set("u-1", storage.UserBudget{Limits: storage.BudgetLimits{DailyTokens: i64p(10_000)}})
	e.invalidate()
	if rec := e.post(conv.ID, "higher cap"); rec.Code != http.StatusOK {
		t.Fatalf("raised cap: %d %s", rec.Code, rec.Body.String())
	}

	e.budgets.set("u-1", storage.UserBudget{Limits: storage.BudgetLimits{DailyTokens: i64p(50)}})
	e.invalidate()
	rec := e.post(conv.ID, "lower cap")
	if rec.Code != http.StatusTooManyRequests || decodeErr(t, rec).Limit != 50 {
		t.Fatalf("lowered cap: %d %s", rec.Code, rec.Body.String())
	}
}

func TestUSDCapBlocksAndReportsDollars(t *testing.T) {
	e := newBudgetEnv(t, testmodel.New(), config.BudgetConfig{DailyMicroUSD: 2_000_000})
	e.spend.base = storage.WindowSpend{DayMicros: 2_000_000}
	conv := e.convs.mustCreate("u-1", "")
	rec := e.post(conv.ID, "hello")
	b := decodeErr(t, rec)
	if rec.Code != http.StatusTooManyRequests || b.Metric != "usd" || b.Limit != 2 || b.Used != 2 {
		t.Fatalf("usd breach: %d %+v", rec.Code, b)
	}
}

func TestResetsAtIsNextUTCBoundary(t *testing.T) {
	now := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	e := newBudgetEnv(t, testmodel.New(), config.BudgetConfig{MonthlyTokens: 10}, func(d *ServerDeps) {
		d.Now = func() time.Time { return now }
	})
	e.spend.base = storage.WindowSpend{MonthTokens: 10}
	conv := e.convs.mustCreate("u-1", "")
	rec := e.post(conv.ID, "hello")
	b := decodeErr(t, rec)
	if b.Window != "monthly" || b.ResetsAt != "2027-01-01T00:00:00.000Z" {
		t.Fatalf("breach = %+v", b)
	}
}

func TestMidRunCutoffEmitsBudgetErrorAndPersistsPartial(t *testing.T) {
	// 12 tokens used against a 10-token ceiling: golem trips after the
	// response, the partial answer is kept and the usage is metered.
	m := testmodel.New().Respond(okResponse(8, 4))
	e := newBudgetEnv(t, m, config.BudgetConfig{DailyTokens: 10})
	conv := e.convs.mustCreate("u-1", "")

	rec := e.post(conv.ID, "hello")
	body := rec.Body.String()
	if !strings.Contains(body, "event: error") || !strings.Contains(body, `"stage":"budget"`) || !strings.Contains(body, "usage budget reached") {
		t.Fatalf("expected a budget error event:\n%s", body)
	}
	if strings.Contains(body, "event: done") {
		t.Fatalf("cutoff must not emit done:\n%s", body)
	}
	var partial *storage.Message
	for i := range e.msgs.rows {
		if e.msgs.rows[i].Role == "assistant" {
			partial = &e.msgs.rows[i]
		}
	}
	if partial == nil || !partial.Truncated || partial.Content != "answer" {
		t.Fatalf("partial answer not persisted as truncated: %+v", e.msgs.rows)
	}
	if len(e.usage.events) != 1 || e.usage.events[0].InputTokens != 8 {
		t.Fatalf("partial usage not metered: %+v", e.usage.events)
	}
	if h := e.held(); h != (budget.Held{}) {
		t.Fatalf("reservation leaked after cutoff: %+v", h)
	}
}

func TestHardStopStaysAUsageErrorWhenNoBudgetSetTheBound(t *testing.T) {
	m := testmodel.New().Respond(okResponse(8, 4))
	e := newBudgetEnv(t, m, config.BudgetConfig{}, func(d *ServerDeps) {
		reg := chat.NewModelRegistryWithFactory(chat.ProviderKeys{Gemini: "test"}, func(string, string, *float64) (model.StreamingModel, error) { return m, nil })
		agent, err := chat.New(reg, golem.UsageLimit{TotalTokens: 10}, chat.DefaultToolEnv())
		if err != nil {
			t.Fatal(err)
		}
		d.Agent = agent
	})
	conv := e.convs.mustCreate("u-1", "")
	body := e.post(conv.ID, "hello").Body.String()
	if !strings.Contains(body, `"stage":"usage"`) || strings.Contains(body, `"stage":"budget"`) {
		t.Fatalf("per-run hard stop must keep the usage stage:\n%s", body)
	}
}

func TestCeilingTightensRunLimit(t *testing.T) {
	var seen chat.RunSpec
	e := newBudgetEnv(t, testmodel.New(), config.BudgetConfig{DailyTokens: 5_000})
	e.spend.base = storage.WindowSpend{DayTokens: 1_000}
	spec := chat.RunSpec{Model: "gemini-3.5-flash"}
	release, denial := e.srv.admit(context.Background(), "u-1", &spec)
	if denial != nil {
		t.Fatalf("denied: %+v", denial)
	}
	seen = spec
	if seen.MaxTotalTokens != 4_000 || !seen.BudgetLimited {
		t.Fatalf("spec = %+v, want a 4000-token ceiling", seen)
	}
	if h := e.held(); h.Tokens != 4_000 {
		t.Fatalf("held = %+v", h)
	}
	release()
	if h := e.held(); h != (budget.Held{}) {
		t.Fatalf("held after release = %+v", h)
	}
}

func TestConcurrentRunHoldsHeadroomAgainstSecondRun(t *testing.T) {
	block := make(chan struct{})
	started := make(chan struct{}, 1)
	m := testmodel.StreamFunc(func(ctx context.Context, _ model.Request, onDelta func(model.Delta) error) (model.Response, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-block
		return okResponse(10, 10), nil
	})
	e := newBudgetEnv(t, m, config.BudgetConfig{DailyTokens: 100})
	convA := e.convs.mustCreate("u-1", "")
	convB := e.convs.mustCreate("u-1", "")

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- e.post(convA.ID, "first") }()
	<-started

	rec := e.post(convB.ID, "second")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second run must see the first run's reservation: %d %s", rec.Code, rec.Body.String())
	}
	close(block)
	if first := <-done; first.Code != http.StatusOK || !strings.Contains(first.Body.String(), "event: done") {
		t.Fatalf("first run: %d %s", first.Code, first.Body.String())
	}
	if h := e.held(); h != (budget.Held{}) {
		t.Fatalf("reservation not released: %+v", h)
	}
}

func TestBudgetLookupFailureFailsClosed(t *testing.T) {
	e := newBudgetEnv(t, testmodel.New(), overDaily)
	e.spend.err = errors.New("db down")
	conv := e.convs.mustCreate("u-1", "")
	rec := e.post(conv.ID, "hello")
	if rec.Code != http.StatusInternalServerError || e.msgs.count() != 0 {
		t.Fatalf("spend failure: %d rows=%d", rec.Code, e.msgs.count())
	}
	if h := e.held(); h != (budget.Held{}) {
		t.Fatalf("held after failed admit: %+v", h)
	}

	e2 := newBudgetEnv(t, testmodel.New(), config.BudgetConfig{})
	e2.budgets.getErr = errors.New("db down")
	conv2 := e2.convs.mustCreate("u-1", "")
	if rec := e2.post(conv2.ID, "hello"); rec.Code != http.StatusInternalServerError {
		t.Fatalf("row failure: %d", rec.Code)
	}
}

func TestSuspendedUserCannotRunButCanLeave(t *testing.T) {
	m := testmodel.New()
	e := newBudgetEnv(t, m, config.BudgetConfig{})
	now := time.Now()
	e.budgets.set("u-1", storage.UserBudget{SuspendedAt: &now, SuspendedReason: "abuse"})
	conv := e.convs.mustCreate("u-1", "")

	for name, rec := range map[string]*httptest.ResponseRecorder{
		"send":     e.post(conv.ID, "hello"),
		"compare":  e.do(http.MethodPost, "/api/conversations/"+conv.ID+"/compare", map[string]any{"content": "x", "models": []string{"gemini-3.5-flash", "gemini-3.5-pro"}}),
		"create":   e.do(http.MethodPost, "/api/conversations", map[string]string{"title": "x"}),
		"profile":  e.do(http.MethodPatch, "/api/profile", map[string]string{"instructions": "x"}),
		"mcp":      e.do(http.MethodPost, "/api/mcp", map[string]any{}),
		"workflow": e.do(http.MethodPost, "/api/workflows/w-1/run", nil),
	} {
		t.Run(name, func(t *testing.T) {
			if rec.Code != http.StatusForbidden || decodeErr(t, rec).Code != "account_suspended" {
				t.Fatalf("%d %s", rec.Code, rec.Body.String())
			}
		})
	}
	if e.msgs.count() != 0 || len(m.Requests()) != 0 {
		t.Fatal("suspended user produced rows or model calls")
	}

	for name, rec := range map[string]*httptest.ResponseRecorder{
		"read conversation": e.do(http.MethodGet, "/api/conversations/"+conv.ID, nil),
		"export":            e.do(http.MethodGet, "/api/account/export", nil),
		"delete account":    e.do(http.MethodPost, "/api/account/delete", map[string]string{"password": "x"}),
		"revoke sessions":   e.do(http.MethodDelete, "/api/account/sessions", nil),
		"revoke one":        e.do(http.MethodDelete, "/api/account/sessions/s-1", nil),
	} {
		t.Run(name, func(t *testing.T) {
			if rec.Code == http.StatusForbidden && strings.Contains(rec.Body.String(), "account_suspended") {
				t.Fatalf("suspended user must still be able to: %d %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestSuspendedUserLoginAndRefreshStayPublic(t *testing.T) {
	e := newBudgetEnv(t, testmodel.New(), config.BudgetConfig{})
	now := time.Now()
	e.budgets.set("u-1", storage.UserBudget{SuspendedAt: &now})
	for _, path := range []string{"/api/auth/login", "/api/auth/refresh", "/api/auth/logout"} {
		rec := doJSON(e.h, http.MethodPost, path, "", map[string]string{"email": "a@b.co", "password": "x"})
		if rec.Code == http.StatusForbidden && strings.Contains(rec.Body.String(), "account_suspended") {
			t.Fatalf("%s must not be gated by suspension: %s", path, rec.Body.String())
		}
	}
}

func TestSuspensionCacheTTLAndInvalidation(t *testing.T) {
	clock := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	e := newBudgetEnv(t, testmodel.New().Respond(okResponse(1, 1)), config.BudgetConfig{}, func(d *ServerDeps) {
		d.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	})
	conv := e.convs.mustCreate("u-1", "")
	if rec := e.do(http.MethodGet, "/api/conversations/"+conv.ID, nil); rec.Code != http.StatusOK {
		t.Fatalf("baseline: %d", rec.Code)
	}
	if _, sus := e.srv.suspended(context.Background(), "u-1"); sus {
		t.Fatal("not suspended yet")
	}

	now := clock
	e.budgets.set("u-1", storage.UserBudget{SuspendedAt: &now})
	if _, sus := e.srv.suspended(context.Background(), "u-1"); sus {
		t.Fatal("cached row should still read active inside the TTL")
	}
	hits := e.budgets.getHits
	_, _ = e.srv.suspended(context.Background(), "u-1")
	if e.budgets.getHits != hits {
		t.Fatal("second read inside the TTL must come from cache")
	}

	mu.Lock()
	clock = clock.Add(budgetCacheTTL + time.Second)
	mu.Unlock()
	if _, sus := e.srv.suspended(context.Background(), "u-1"); !sus {
		t.Fatal("suspension must be seen once the TTL expires")
	}

	e.budgets.set("u-1", storage.UserBudget{})
	e.invalidate()
	if _, sus := e.srv.suspended(context.Background(), "u-1"); sus {
		t.Fatal("invalidate must drop the cached suspension")
	}
}

func TestCompareStopsPartwayWhenBudgetRunsOut(t *testing.T) {
	// Model one spends exactly the 12-token cap; model two is then refused
	// and every later model reports the budget was reached.
	m := testmodel.New().Respond(okResponse(8, 4)).Respond(okResponse(1, 1)).Respond(okResponse(1, 1))
	e := newBudgetEnv(t, m, config.BudgetConfig{DailyTokens: 12})
	conv := e.convs.mustCreate("u-1", "")

	rec := e.do(http.MethodPost, "/api/conversations/"+conv.ID+"/compare", map[string]any{
		"content": "compare",
		"models":  []string{"gemini-3.5-flash", "gemini-3.5-pro", "gemini-2.5-flash"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("compare: %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Results []struct {
			Model, Content, Error string
		} `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Results) != 3 || body.Results[0].Content != "answer" || body.Results[0].Error != "" {
		t.Fatalf("first model should complete: %+v", body.Results)
	}
	for _, r := range body.Results[1:] {
		if r.Error != "budget reached" || r.Content != "" {
			t.Fatalf("later models must stop with a budget result: %+v", body.Results)
		}
	}
	if len(m.Requests()) != 1 {
		t.Fatalf("model calls = %d, want 1", len(m.Requests()))
	}
	if h := e.held(); h != (budget.Held{}) {
		t.Fatalf("held after compare: %+v", h)
	}
}

func TestCompareOverBudgetWritesNoPrompt(t *testing.T) {
	e := newBudgetEnv(t, testmodel.New(), overDaily)
	e.spend.base = storage.WindowSpend{DayTokens: 100}
	conv := e.convs.mustCreate("u-1", "")
	rec := e.do(http.MethodPost, "/api/conversations/"+conv.ID+"/compare", map[string]any{
		"content": "compare",
		"models":  []string{"gemini-3.5-flash", "gemini-3.5-pro"},
	})
	assertBudgetExceeded(t, rec)
	if e.msgs.count() != 0 {
		t.Fatalf("compare wrote %d rows before the gate", e.msgs.count())
	}
}

func TestSemanticSearchFallsBackWhenOverBudget(t *testing.T) {
	fake := &fakeSearch{hits: []storage.SearchHit{
		{MessageID: "m-1", ConversationID: "c-1", Title: "One", Role: "assistant", Content: "a", CreatedAt: time.Now()},
	}}
	emb := &countingEmbedder{}
	e := newBudgetEnv(t, testmodel.New(), overDaily, func(d *ServerDeps) {
		d.MessageSearch = fake
		d.SemanticEmbedder = emb
	})
	e.spend.base = storage.WindowSpend{DayTokens: 100}

	rec := e.do(http.MethodGet, "/api/search/messages?q=capital&semantic=1", nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"semantic":true`) {
		t.Fatalf("over-budget search must use full-text order: %d %s", rec.Code, rec.Body.String())
	}
	if emb.calls != 0 {
		t.Fatalf("embedder called %d times for a blocked user", emb.calls)
	}

	e.spend.base = storage.WindowSpend{}
	emb.res = embedding.Result{Vectors: [][]float32{{1, 0}}}
	rec = e.do(http.MethodGet, "/api/search/messages?q=capital&semantic=1", nil)
	if !strings.Contains(rec.Body.String(), `"semantic":true`) || emb.calls == 0 {
		t.Fatalf("under budget the semantic path must run: %s", rec.Body.String())
	}
}

type countingEmbedder struct {
	calls int
	res   embedding.Result
}

func (c *countingEmbedder) EmbedQuery(context.Context, string) (embedding.Result, error) {
	c.calls++
	return c.res, nil
}

func (c *countingEmbedder) EmbedDocuments(context.Context, []string) (embedding.Result, error) {
	c.calls++
	return embedding.Result{Vectors: [][]float32{{1, 0}}}, nil
}

func TestAutotitleSkippedWhenOverBudget(t *testing.T) {
	titles := newFakeTitleGen("Generated")
	e := newBudgetEnv(t, testmodel.New(), overDaily, func(d *ServerDeps) { d.Titles = titles })
	e.spend.base = storage.WindowSpend{DayTokens: 100}
	conv := e.convs.mustCreate("u-1", "hello")
	uid, _ := e.msgs.Add(context.Background(), storage.Message{ConversationID: conv.ID, UserID: "u-1", Role: "user", Content: "hello"})
	_ = e.convs.SetActiveLeaf(context.Background(), conv.ID, "u-1", uid)

	e.srv.autotitle("u-1", conv.ID)
	if titles.callCount() != 0 || e.convs.convs[conv.ID].Title != "hello" {
		t.Fatalf("title generated over budget: calls=%d title=%q", titles.callCount(), e.convs.convs[conv.ID].Title)
	}

	e.spend.base = storage.WindowSpend{}
	e.srv.autotitle("u-1", conv.ID)
	if titles.callCount() != 1 {
		t.Fatalf("title should generate under budget, calls=%d", titles.callCount())
	}
}

func TestCompactNowIsGated(t *testing.T) {
	e := newBudgetEnv(t, testmodel.New(), overDaily, func(d *ServerDeps) { d.Compactor = chat.NewCompactor(testmodel.New(), "gemini-2.5-flash", 10, 1, 100) })
	e.spend.base = storage.WindowSpend{DayTokens: 100}
	conv := e.convs.mustCreate("u-1", "")
	assertBudgetExceeded(t, e.do(http.MethodPost, "/api/conversations/"+conv.ID+"/compact", nil))
}
