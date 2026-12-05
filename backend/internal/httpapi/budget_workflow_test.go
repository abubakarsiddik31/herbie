package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/budget"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/workflow"
	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/testmodel"
)

func llmWorkflowGraph(t *testing.T, llmNodes int) ([]workflow.Node, []workflow.Edge) {
	t.Helper()
	nodes := `[{"id":"n0","type":"manual"}`
	edges := ``
	prev := "n0"
	for i := 1; i <= llmNodes; i++ {
		id := "n" + string(rune('0'+i))
		nodes += `,{"id":"` + id + `","type":"llm_prompt","data":{"model":"gemini-3.5-flash","prompt":"hi"}}`
		if edges != "" {
			edges += ","
		}
		edges += `{"id":"e` + id + `","source":"` + prev + `","target":"` + id + `"}`
		prev = id
	}
	n, e, err := workflow.ParseWorkflowGraph(json.RawMessage(nodes+`]`), json.RawMessage(`[`+edges+`]`))
	if err != nil {
		t.Fatal(err)
	}
	return n, e
}

func runWorkflow(t *testing.T, s *Server, reserve bool, llmNodes int) *workflow.RunResult {
	t.Helper()
	nodes, edges := llmWorkflowGraph(t, llmNodes)
	res, err := workflow.NewEngine(nil).Execute(context.Background(), nodes, edges, workflow.RunOptions{
		UserID: "u-1", TriggerSource: "manual", InputData: map[string]any{},
		Env: &workflow.ExecutionEnvironment{UserID: "u-1", ModelResolver: s.meteredResolver("u-1", reserve)},
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	return res
}

func workflowBudgetServer(t *testing.T, m model.StreamingModel, def config.BudgetConfig) (*Server, *fakeUsage, *fakeSpend) {
	t.Helper()
	e := newBudgetEnv(t, m, def)
	e.srv.workflowModels = func(string) (model.StreamingModel, error) { return m, nil }
	return e.srv, e.usage, e.spend
}

func TestWorkflowLLMNodeIsMeteredToTheLedger(t *testing.T) {
	m := testmodel.New().Respond(okResponse(30, 12))
	s, usage, _ := workflowBudgetServer(t, m, config.BudgetConfig{})
	res := runWorkflow(t, s, true, 1)
	if res.Status == "failed" {
		t.Fatalf("workflow failed: %s", res.Error)
	}
	ev := eventsFor(usage.events, "workflow")
	if len(ev) != 1 || ev[0].Model != "gemini-3.5-flash" || ev[0].InputTokens != 30 || ev[0].OutputTokens != 12 || ev[0].Requests != 1 || ev[0].UserID != "u-1" {
		t.Fatalf("workflow usage = %+v", usage.events)
	}
	// 30*0.3 + 12*2.5 = 39 micro-USD.
	if ev[0].CostMicros != 39 {
		t.Fatalf("cost = %d, want 39", ev[0].CostMicros)
	}
}

func TestWorkflowLLMNodeBlockedOverBudget(t *testing.T) {
	m := testmodel.New().Respond(okResponse(1, 1))
	s, usage, spend := workflowBudgetServer(t, m, config.BudgetConfig{DailyTokens: 100})
	spend.base = storage.WindowSpend{DayTokens: 100}

	res := runWorkflow(t, s, true, 1)
	if res.Status != "failed" || !strings.Contains(res.Error, "usage budget reached") {
		t.Fatalf("status=%s error=%q", res.Status, res.Error)
	}
	if len(m.Requests()) != 0 || len(eventsFor(usage.events, "workflow")) != 0 {
		t.Fatal("blocked node must neither call the model nor write usage")
	}
}

func TestWorkflowSecondNodeStopsWhenFirstSpendsTheBudget(t *testing.T) {
	m := testmodel.New().Respond(okResponse(8, 4)).Respond(okResponse(1, 1))
	s, usage, _ := workflowBudgetServer(t, m, config.BudgetConfig{DailyTokens: 12})

	res := runWorkflow(t, s, true, 2)
	if res.Status != "failed" || !strings.Contains(res.Error, "usage budget reached") {
		t.Fatalf("status=%s error=%q", res.Status, res.Error)
	}
	if len(m.Requests()) != 1 || len(eventsFor(usage.events, "workflow")) != 1 {
		t.Fatalf("first node should run and be metered, second refused: calls=%d events=%+v", len(m.Requests()), usage.events)
	}
	if got := s.bud.reservations().Held("u-1"); got != (budget.Held{}) {
		t.Fatalf("held = %+v", got)
	}
}

func TestWorkflowSuspendedOwnerCannotCallModels(t *testing.T) {
	m := testmodel.New().Respond(okResponse(1, 1))
	e := newBudgetEnv(t, m, config.BudgetConfig{})
	e.srv.workflowModels = func(string) (model.StreamingModel, error) { return m, nil }
	now := time.Now()
	e.budgets.set("u-1", storage.UserBudget{SuspendedAt: &now})
	res := runWorkflow(t, e.srv, true, 1)
	if res.Status != "failed" || !strings.Contains(res.Error, "suspended") || len(m.Requests()) != 0 {
		t.Fatalf("status=%s error=%q calls=%d", res.Status, res.Error, len(m.Requests()))
	}
}

func TestChatInvokedWorkflowIsNotStarvedByTheCallingRunsReservation(t *testing.T) {
	m := testmodel.New().Respond(okResponse(5, 5))
	s, usage, _ := workflowBudgetServer(t, m, config.BudgetConfig{DailyTokens: 1_000})

	// The calling chat run holds all of the user's headroom.
	spec := chat.RunSpec{Model: "gemini-3.5-flash"}
	release, denial := s.admit(context.Background(), "u-1", &spec)
	if denial != nil {
		t.Fatalf("parent admit denied: %+v", denial)
	}
	defer release()
	if h := s.bud.reservations().Held("u-1"); h.Tokens != 1_000 {
		t.Fatalf("parent should hold everything, held %+v", h)
	}

	if res := runWorkflow(t, s, false, 1); res.Status == "failed" {
		t.Fatalf("nested workflow call must not wait on the parent's own hold: %s", res.Error)
	}
	if len(eventsFor(usage.events, "workflow")) != 1 {
		t.Fatalf("nested spend must still be metered: %+v", usage.events)
	}

	// A top-level run, by contrast, sees the parent's hold.
	m2 := testmodel.New().Respond(okResponse(1, 1))
	s.workflowModels = func(string) (model.StreamingModel, error) { return m2, nil }
	if res := runWorkflow(t, s, true, 1); res.Status != "failed" {
		t.Fatalf("top-level workflow should be refused while the headroom is held: %+v", res)
	}
}

func TestWorkflowRunHandlerRefusesOverBudgetBeforeRecordingARun(t *testing.T) {
	store := newFakeWorkflowStore()
	wf, _ := store.Create(context.Background(), storage.Workflow{
		UserID: "u-1", Name: "flow", TriggerType: "manual", IsActive: true,
		Nodes: json.RawMessage(`[{"id":"n0","type":"manual"}]`), Edges: json.RawMessage(`[]`),
	})
	e := newBudgetEnv(t, testmodel.New(), overDaily, func(d *ServerDeps) { d.Workflows = store })
	e.spend.base = storage.WindowSpend{DayTokens: 100}

	rec := e.do(http.MethodPost, "/api/workflows/"+wf.ID+"/run", map[string]any{})
	assertBudgetExceeded(t, rec)
	if runs, _ := store.ListRuns(context.Background(), wf.ID, "u-1", 10); len(runs) != 0 {
		t.Fatalf("refused trigger recorded %d runs", len(runs))
	}

	e.spend.base = storage.WindowSpend{}
	if rec := e.do(http.MethodPost, "/api/workflows/"+wf.ID+"/run", map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("under budget the run proceeds: %d %s", rec.Code, rec.Body.String())
	}
}

func TestWebhookGatedOnOwnerAfterSecretCheck(t *testing.T) {
	store := newFakeWorkflowStore()
	slug, secret := "gated-hook", "s3cret"
	_, _ = store.Create(context.Background(), storage.Workflow{
		ID: "wf-1", UserID: "u-1", Name: "hook", TriggerType: "webhook", WebhookSlug: &slug, WebhookSecret: secret, IsActive: true,
		Nodes: json.RawMessage(`[{"id":"w1","type":"webhook"}]`), Edges: json.RawMessage(`[]`),
	})
	e := newBudgetEnv(t, testmodel.New(), overDaily, func(d *ServerDeps) { d.Workflows = store })
	e.spend.base = storage.WindowSpend{DayTokens: 100}

	call := func(withSecret bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/webhooks/"+slug, strings.NewReader(`{}`))
		if withSecret {
			req.Header.Set("X-Webhook-Secret", secret)
		}
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		return rec
	}
	if rec := call(false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no secret must stay 401 and leak nothing about the owner: %d %s", rec.Code, rec.Body.String())
	}
	rec := call(true)
	if rec.Code != http.StatusTooManyRequests || decodeErr(t, rec).Code != "budget_exceeded" {
		t.Fatalf("over budget webhook: %d %s", rec.Code, rec.Body.String())
	}

	e.spend.base = storage.WindowSpend{}
	now := time.Now()
	e.budgets.set("u-1", storage.UserBudget{SuspendedAt: &now})
	e.invalidate()
	rec = call(true)
	if rec.Code != http.StatusForbidden || decodeErr(t, rec).Code != "account_suspended" {
		t.Fatalf("suspended webhook: %d %s", rec.Code, rec.Body.String())
	}

	e.budgets.set("u-1", storage.UserBudget{})
	e.invalidate()
	if rec := call(true); rec.Code != http.StatusOK {
		t.Fatalf("active owner: %d %s", rec.Code, rec.Body.String())
	}
}
