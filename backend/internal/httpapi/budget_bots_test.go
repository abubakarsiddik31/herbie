package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem"
	"github.com/abubakarsiddik31/golem-chatbot/internal/budget"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem/model"
)

type botBudgetEnv struct {
	s       *Server
	runs    *fakeBotRuns
	msgs    *fakeMsgs
	convs   *fakeConvos
	usage   *fakeUsage
	pending *fakePending
	agent   *fakeBotAgent
	budgets *fakeBudgets
	spend   *fakeSpend
	conv    storage.Conversation
}

func newBotBudgetEnv(t *testing.T, def config.BudgetConfig, steps ...fakeAgentStep) *botBudgetEnv {
	t.Helper()
	e := &botBudgetEnv{
		runs: newFakeBotRuns(), msgs: newFakeMsgs(), usage: newFakeUsage(),
		pending: &fakePending{}, budgets: newFakeBudgets(),
		agent: &fakeBotAgent{steps: steps},
	}
	e.convs = newFakeConvos(e.msgs)
	e.s = newBotRunnerTestServer(e.agent, e.runs, e.convs, e.msgs, e.usage, e.pending)
	e.spend = &fakeSpend{usage: e.usage}
	e.s.deps.Budgets = e.budgets
	e.s.deps.Spend = e.spend
	e.s.deps.Cfg.Budget = def
	conv, err := e.convs.Create(context.Background(), "u-1", "Scout chat", storage.ConversationPatch{})
	if err != nil {
		t.Fatal(err)
	}
	e.conv = conv
	return e
}

func (e *botBudgetEnv) enqueue(t *testing.T, task string) storage.BotRun {
	t.Helper()
	run, err := e.runs.Create(context.Background(), storage.BotRun{ConversationID: e.conv.ID, UserID: "u-1", Task: task})
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func (e *botBudgetEnv) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e.s.StartBotRunner(ctx)
	e.s.WakeBotRunner()
}

func (e *botBudgetEnv) held() budget.Held { return e.s.bud.reservations().Held("u-1") }

func answerStep(in, out int) fakeAgentStep {
	return fakeAgentStep{outcome: chat.Outcome{
		Output: "done",
		Messages: []model.Message{
			{Role: model.RoleUser, Content: "task"},
			{Role: model.RoleAssistant, Content: "done"},
		},
		Usage: model.Usage{InputTokens: in, OutputTokens: out}, Requests: 1,
	}}
}

func pauseStep() fakeAgentStep {
	return fakeAgentStep{outcome: chat.Outcome{
		Messages: []model.Message{
			{Role: model.RoleUser, Content: "task"},
			{Role: model.RoleAssistant, ToolCalls: []model.ToolCall{{ID: "call-1", Name: "get_weather", Args: json.RawMessage(`{}`)}}},
		},
		Usage: model.Usage{InputTokens: 5, OutputTokens: 5}, Requests: 1,
		Pending: []chat.PendingApproval{{CallID: "call-1", ToolName: "get_weather", Args: json.RawMessage(`{}`), Reason: "approval required"}},
	}}
}

func TestBotRunOverBudgetFailsWithoutPromptOrModelCall(t *testing.T) {
	e := newBotBudgetEnv(t, config.BudgetConfig{DailyTokens: 100}, answerStep(1, 1))
	e.spend.base = storage.WindowSpend{DayTokens: 100}
	run := e.enqueue(t, "check the inbox")
	e.start(t)

	failed := waitForBotRun(t, e.runs, run.ID, "failed")
	if failed.Error != "budget_exceeded" {
		t.Fatalf("error = %q, want budget_exceeded", failed.Error)
	}
	if e.msgs.count() != 0 {
		t.Fatalf("blocked run wrote %d rows", e.msgs.count())
	}
	if runCalls, _, _, _, _ := e.agent.snapshot(); runCalls != 0 {
		t.Fatalf("agent ran %d times for a blocked run", runCalls)
	}
	if e.held() != (budget.Held{}) {
		t.Fatalf("held = %+v", e.held())
	}
}

func TestBotRunSuspendedUserFailsWithAccountSuspended(t *testing.T) {
	e := newBotBudgetEnv(t, config.BudgetConfig{}, answerStep(1, 1))
	now := time.Now()
	e.budgets.set("u-1", storage.UserBudget{SuspendedAt: &now})
	run := e.enqueue(t, "check")
	e.start(t)

	failed := waitForBotRun(t, e.runs, run.ID, "failed")
	if failed.Error != "account_suspended" || e.msgs.count() != 0 {
		t.Fatalf("run = %+v rows=%d", failed, e.msgs.count())
	}
}

func TestBotRunUnderBudgetSucceedsAndReleases(t *testing.T) {
	e := newBotBudgetEnv(t, config.BudgetConfig{DailyTokens: 10_000}, answerStep(10, 5))
	run := e.enqueue(t, "check")
	e.start(t)
	waitForBotRun(t, e.runs, run.ID, "succeeded")
	if e.held() != (budget.Held{}) {
		t.Fatalf("held after success = %+v", e.held())
	}
}

func TestBotRunMidRunCutoffFailsAsBudgetExceeded(t *testing.T) {
	cut := fakeAgentStep{err: &golem.RunError{Stage: golem.StageUsage, Err: &golem.UsageLimitError{Kind: "total token", Limit: 50, Actual: 60}}}
	e := newBotBudgetEnv(t, config.BudgetConfig{DailyTokens: 50}, cut)
	run := e.enqueue(t, "check")
	e.start(t)
	failed := waitForBotRun(t, e.runs, run.ID, "failed")
	if failed.Error != "budget_exceeded" {
		t.Fatalf("error = %q", failed.Error)
	}
	if e.held() != (budget.Held{}) {
		t.Fatalf("held after cutoff = %+v", e.held())
	}
}

func TestBotRunHardStopIsNotReportedAsBudget(t *testing.T) {
	cut := fakeAgentStep{err: &golem.RunError{Stage: golem.StageUsage, Err: &golem.UsageLimitError{Kind: "total token", Limit: 300000, Actual: 300001}}}
	e := newBotBudgetEnv(t, config.BudgetConfig{}, cut)
	run := e.enqueue(t, "check")
	e.start(t)
	failed := waitForBotRun(t, e.runs, run.ID, "failed")
	if failed.Error == "budget_exceeded" {
		t.Fatalf("hard stop mislabelled: %q", failed.Error)
	}
}

func TestBotRunParkedOnApprovalHoldsNothingAndResumeRechecks(t *testing.T) {
	e := newBotBudgetEnv(t, config.BudgetConfig{DailyTokens: 1_000}, pauseStep(), answerStep(5, 5))
	run := e.enqueue(t, "check the weather")
	e.start(t)

	waitForBotRun(t, e.runs, run.ID, "waiting_approval")
	if e.held() != (budget.Held{}) {
		t.Fatalf("a parked run must hold no budget, held = %+v", e.held())
	}
	parked := e.pending.snapshot()
	if len(parked) != 1 {
		t.Fatalf("parked calls = %d", len(parked))
	}

	// Another surface burns the rest of the day while the run is parked.
	e.spend.base = storage.WindowSpend{DayTokens: 1_000}
	if err := e.pending.SetStatus(context.Background(), "u-1", parked[0].CallID, "approved"); err != nil {
		t.Fatal(err)
	}
	e.s.NotifyBotRunResume(run.ID)

	failed := waitForBotRun(t, e.runs, run.ID, "failed")
	if failed.Error != "budget_exceeded" {
		t.Fatalf("error = %q, want budget_exceeded", failed.Error)
	}
	if _, deferred, _, _, _ := e.agent.snapshot(); deferred != 0 {
		t.Fatalf("resume ran %d times despite an exhausted budget", deferred)
	}
	if e.held() != (budget.Held{}) {
		t.Fatalf("held after refused resume = %+v", e.held())
	}
}

func TestBotRunResumeProceedsWhenBudgetStillHasRoom(t *testing.T) {
	e := newBotBudgetEnv(t, config.BudgetConfig{DailyTokens: 100_000}, pauseStep(), answerStep(5, 5))
	run := e.enqueue(t, "check the weather")
	e.start(t)
	waitForBotRun(t, e.runs, run.ID, "waiting_approval")
	parked := e.pending.snapshot()
	_ = e.pending.SetStatus(context.Background(), "u-1", parked[0].CallID, "approved")
	e.s.NotifyBotRunResume(run.ID)
	waitForBotRun(t, e.runs, run.ID, "succeeded")
	if e.held() != (budget.Held{}) {
		t.Fatalf("held = %+v", e.held())
	}
}

func TestSchedulerSkipsSuspendedOwnerButStillEnqueuesOverBudget(t *testing.T) {
	msgs := newFakeMsgs()
	convs := newFakeConvos(msgs)
	runs := newFakeBotRuns()
	routines := newFakeBotRoutines()
	bots := newFakeBots()
	s := newRoutineTestServer(&fakeBotAgent{}, runs, convs, msgs, routines, bots)
	budgets := newFakeBudgets()
	s.deps.Budgets = budgets

	ctx := context.Background()
	bot, _ := bots.Create(ctx, storage.Bot{UserID: "u-1", Name: "Scout"})
	_, _ = convs.Create(ctx, "u-1", "Scout chat", storage.ConversationPatch{BotID: &bot.ID})
	routine, _ := routines.Create(ctx, storage.BotRoutine{
		BotID: bot.ID, UserID: "u-1", Name: "hourly", Schedule: "0 * * * *", Timezone: "UTC", Prompt: "check",
	})

	now := time.Now()
	budgets.set("u-1", storage.UserBudget{SuspendedAt: &now})
	started := time.Now()
	s.fireRoutine(ctx, routine)
	if got := routineRuns(t, runs, bot.ID, "routine"); len(got) != 0 {
		t.Fatalf("suspended owner's routine enqueued %d runs", len(got))
	}
	if !routines.stampedSince(started) {
		t.Fatal("a skipped occurrence must be consumed, not retried every tick")
	}

	budgets.set("u-1", storage.UserBudget{})
	s.invalidateBudget("u-1")
	// The next tick lists the routine fresh (the suspended tick claimed its
	// occurrence): the active owner's occurrence enqueues.
	fresh, err := routines.GetByID(ctx, routine.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.fireRoutine(ctx, fresh)
	if got := routineRuns(t, runs, bot.ID, "routine"); len(got) != 1 {
		t.Fatalf("active owner's routine enqueued %d runs, want 1", len(got))
	}
}

func TestEnqueueEndpointsRefuseUpFront(t *testing.T) {
	bots := newFakeBots()
	msgs := newFakeMsgs()
	convs := newFakeConvos(msgs)
	runs := newFakeBotRuns()
	srv := newBotRunsTestServer(bots, convs, runs, &fakePending{}, nil)
	usage := newFakeUsage()
	budgets := newFakeBudgets()
	spend := &fakeSpend{usage: usage, base: storage.WindowSpend{DayTokens: 100}}
	srv.deps.Budgets, srv.deps.Spend = budgets, spend
	srv.deps.Cfg.Budget = config.BudgetConfig{DailyTokens: 100}
	bot, _ := bots.Create(context.Background(), storage.Bot{UserID: "u-1", Name: "Scout"})

	post := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := authedJSONReq(http.MethodPost, "/api/bots/"+bot.ID+"/tasks", map[string]any{"task": "check"}, "u-1")
		r.SetPathValue("id", bot.ID)
		srv.handleCreateBotTask(rec, r)
		return rec
	}
	rec := post()
	if rec.Code != http.StatusTooManyRequests || errorCode(t, rec) != "budget_exceeded" {
		t.Fatalf("over budget: %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := runs.ListByBot(context.Background(), "u-1", bot.ID, 10); len(got) != 0 || len(convs.convs) != 0 {
		t.Fatalf("refused enqueue left rows: runs=%d convs=%d", len(got), len(convs.convs))
	}

	spend.base = storage.WindowSpend{}
	now := time.Now()
	budgets.set("u-1", storage.UserBudget{SuspendedAt: &now})
	srv.invalidateBudget("u-1")
	rec = post()
	if rec.Code != http.StatusForbidden || errorCode(t, rec) != "account_suspended" {
		t.Fatalf("suspended: %d %s", rec.Code, rec.Body.String())
	}
}

func TestRunRoutineNowRefusesOverBudget(t *testing.T) {
	msgs := newFakeMsgs()
	convs := newFakeConvos(msgs)
	runs := newFakeBotRuns()
	routines := newFakeBotRoutines()
	bots := newFakeBots()
	s := newRoutineTestServer(&fakeBotAgent{}, runs, convs, msgs, routines, bots)
	s.deps.Budgets = newFakeBudgets()
	s.deps.Spend = &fakeSpend{usage: s.deps.Usage.(*fakeUsage), base: storage.WindowSpend{DayTokens: 100}}
	s.deps.Cfg.Budget = config.BudgetConfig{DailyTokens: 100}

	ctx := context.Background()
	bot, _ := bots.Create(ctx, storage.Bot{UserID: "u-1", Name: "Scout"})
	routine, _ := routines.Create(ctx, storage.BotRoutine{
		BotID: bot.ID, UserID: "u-1", Name: "daily", Schedule: "0 9 * * *", Timezone: "UTC", Prompt: "digest",
	})
	rec := httptest.NewRecorder()
	s.handleRunRoutineNow(rec, routineReq(http.MethodPost, "/api/bots/routines/"+routine.ID+"/run", map[string]any{}, "u-1", routine.ID))
	if rec.Code != http.StatusTooManyRequests || errorCode(t, rec) != "budget_exceeded" {
		t.Fatalf("run now: %d %s", rec.Code, rec.Body.String())
	}
	if got := routineRuns(t, runs, bot.ID, "manual"); len(got) != 0 {
		t.Fatalf("refused run-now enqueued %d runs", len(got))
	}
}

func TestBotDenialMessage(t *testing.T) {
	if got := botDenialMessage(&budgetDenial{status: http.StatusTooManyRequests, code: "budget_exceeded"}); got != "budget_exceeded" {
		t.Fatal(got)
	}
	if got := botDenialMessage(&budgetDenial{status: http.StatusInternalServerError, code: "internal", message: "could not check usage budget"}); got != "could not check usage budget" {
		t.Fatal(got)
	}
}
