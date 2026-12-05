package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/budget"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/workflow"
)

// ---- fakes ----

type fakeNotifs struct {
	mu   sync.Mutex
	rows []storage.BotNotification
}

var _ BotNotificationStore = (*fakeNotifs)(nil)

func (f *fakeNotifs) Create(_ context.Context, n storage.BotNotification) (storage.BotNotification, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.rows {
		if r.RunID == n.RunID {
			return r, false, nil
		}
	}
	n.ID = fmt.Sprintf("n-%d", len(f.rows)+1)
	n.CreatedAt = time.Now()
	f.rows = append(f.rows, n)
	return n, true, nil
}

func (f *fakeNotifs) List(_ context.Context, userID string, unreadOnly bool, limit int) ([]storage.BotNotification, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []storage.BotNotification
	for i := len(f.rows) - 1; i >= 0 && len(out) < limit; i-- {
		r := f.rows[i]
		if r.UserID == userID && (!unreadOnly || r.ReadAt == nil) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeNotifs) UnreadCount(_ context.Context, userID string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.rows {
		if r.UserID == userID && r.ReadAt == nil {
			n++
		}
	}
	return n, nil
}

func (f *fakeNotifs) MarkRead(_ context.Context, userID string, ids []string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	now := time.Now()
	for i := range f.rows {
		r := &f.rows[i]
		if r.UserID != userID || r.ReadAt != nil {
			continue
		}
		if len(ids) > 0 {
			match := false
			for _, id := range ids {
				match = match || id == r.ID
			}
			if !match {
				continue
			}
		}
		r.ReadAt = &now
		n++
	}
	return n, nil
}

func (f *fakeNotifs) all() []storage.BotNotification {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]storage.BotNotification(nil), f.rows...)
}

type fakeUserLookup struct{ email string }

func (f fakeUserLookup) ByID(context.Context, string) (auth.UserRecord, error) {
	return auth.UserRecord{ID: "u-1", Email: f.email}, nil
}

// ---- pure logic ----

func TestRetryBackoffSchedule(t *testing.T) {
	base, max := 10*time.Second, 50*time.Second
	for attempt, want := range []time.Duration{10 * time.Second, 20 * time.Second, 40 * time.Second, 50 * time.Second, 50 * time.Second} {
		if got := retryBackoff(attempt, base, max); got != want {
			t.Errorf("attempt %d: got %v want %v", attempt, got, want)
		}
	}
	if got := retryBackoff(0, 0, 0); got != defaultRetryBase {
		t.Errorf("default base = %v", got)
	}
	if got := retryBackoff(100, base, max); got != max {
		t.Errorf("huge attempt must cap, got %v", got)
	}
}

func TestRetriableBotRunError(t *testing.T) {
	plain := errors.New("provider 503")
	limit := &golem.RunError{Stage: golem.StageUsage, Err: &golem.UsageLimitError{Kind: "total token", Limit: 5, Actual: 6}}
	for _, tc := range []struct {
		name string
		spec chat.RunSpec
		err  error
		want bool
	}{
		{"provider error", chat.RunSpec{}, plain, true},
		{"wrapped run error", chat.RunSpec{}, &golem.RunError{Stage: golem.StageModel, Err: plain}, true},
		{"budget cutoff", chat.RunSpec{BudgetLimited: true}, limit, false},
		{"hard stop", chat.RunSpec{}, limit, false},
		{"cancelled", chat.RunSpec{}, context.Canceled, false},
		{"nil", chat.RunSpec{}, nil, false},
	} {
		if got := retriableBotRunError(tc.spec, tc.err); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestJudgeBotBudget(t *testing.T) {
	if v := judgeBotBudget(0, 0, 999, 999); v.limited || v.blocked {
		t.Fatalf("unlimited bot judged %+v", v)
	}
	v := judgeBotBudget(1000, 5000, 400, 400)
	if !v.limited || v.blocked || v.remaining != 600 {
		t.Fatalf("under daily cap: %+v", v)
	}
	v = judgeBotBudget(1000, 5000, 1000, 1000)
	if !v.blocked || v.breach.Window != budget.Daily || v.breach.Metric != budget.USD {
		t.Fatalf("daily cap reached: %+v", v)
	}
	v = judgeBotBudget(1000, 5000, 10, 5000)
	if !v.blocked || v.breach.Window != budget.Monthly {
		t.Fatalf("monthly cap reached: %+v", v)
	}
}

func TestShouldNotifyPolicy(t *testing.T) {
	for _, tc := range []struct {
		on, status string
		want       bool
	}{
		{"failure", "failed", true}, {"failure", "succeeded", false},
		{"always", "succeeded", true}, {"always", "failed", true},
		{"none", "failed", false}, {"none", "succeeded", false},
		{"always", "cancelled", false},
	} {
		if got := shouldNotify(tc.on, tc.status); got != tc.want {
			t.Errorf("%s/%s: got %v", tc.on, tc.status, got)
		}
	}
}

// ---- runner: retries ----

type opsEnv struct {
	s      *Server
	runs   *fakeBotRuns
	agent  *fakeBotAgent
	notifs *fakeNotifs
	bots   *fakeBots
	bot    storage.Bot
	conv   storage.Conversation
}

func newOpsEnv(t *testing.T, bot storage.Bot, steps ...fakeAgentStep) *opsEnv {
	t.Helper()
	e := &opsEnv{runs: newFakeBotRuns(), agent: &fakeBotAgent{steps: steps}, notifs: &fakeNotifs{}, bots: newFakeBots()}
	msgs := newFakeMsgs()
	convs := newFakeConvos(msgs)
	e.s = newBotRunnerTestServer(e.agent, e.runs, convs, msgs, newFakeUsage(), &fakePending{})
	e.s.deps.Bots = e.bots
	e.s.deps.BotNotifications = e.notifs
	e.s.deps.Cfg.BotRetryBase = 10 * time.Millisecond
	e.s.deps.Cfg.BotRetryMax = 40 * time.Millisecond
	bot.UserID = "u-1"
	if bot.Name == "" {
		bot.Name = "Scout"
	}
	var err error
	if e.bot, err = e.bots.Create(context.Background(), bot); err != nil {
		t.Fatal(err)
	}
	// Create forces defaults; re-apply ops fields through the fake's patch path.
	e.bot, _ = e.bots.Update(context.Background(), "u-1", e.bot.ID, storage.BotPatch{
		MaxRetries: &bot.MaxRetries, NotifyOn: strPtrOr(bot.NotifyOn, "failure"),
		BudgetDailyMicroUSD: &bot.BudgetDailyMicroUSD, BudgetMonthlyMicroUSD: &bot.BudgetMonthlyMicroUSD,
		NotifyEmail: &bot.NotifyEmail, NotifyWebhookURL: &bot.NotifyWebhookURL,
	})
	botID := e.bot.ID
	e.conv, err = convs.Create(context.Background(), "u-1", "Scout chat", storage.ConversationPatch{BotID: &botID})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func strPtrOr(v, d string) *string {
	if v == "" {
		v = d
	}
	return &v
}

func (e *opsEnv) enqueue(t *testing.T) storage.BotRun {
	t.Helper()
	run, err := e.runs.Create(context.Background(), storage.BotRun{BotID: e.bot.ID, ConversationID: e.conv.ID, UserID: "u-1", Task: "sweep the inbox"})
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func (e *opsEnv) start(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e.s.StartBotRunner(ctx)
	e.s.WakeBotRunner()
}

var boom = fakeAgentStep{err: &golem.RunError{Stage: golem.StageModel, Err: errors.New("provider 503")}}

func TestBotRunRetriesWithBackoffThenSucceeds(t *testing.T) {
	e := newOpsEnv(t, storage.Bot{MaxRetries: 2}, boom, boom, answerStep(3, 2))
	e.s.deps.Cfg.BotRetryBase = 150 * time.Millisecond
	e.s.deps.Cfg.BotRetryMax = time.Second
	run := e.enqueue(t)
	e.start(t)

	// After the first failure the run sits queued behind its backoff and is
	// NOT picked up again early.
	deadline := time.Now().Add(5 * time.Second)
	var parked storage.BotRun
	for time.Now().Before(deadline) {
		parked, _ = e.runs.Get(context.Background(), "u-1", run.ID)
		if parked.Attempt == 1 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if parked.Attempt != 1 || parked.Status != "queued" || parked.RetryAt == nil || parked.Error == "" {
		t.Fatalf("after first failure: %+v", parked)
	}
	if !parked.RetryAt.After(time.Now()) {
		t.Skip("backoff already elapsed on a slow machine")
	}
	if calls, _, _, _, _ := e.agent.snapshot(); calls != 1 {
		t.Fatalf("run was re-claimed during backoff (%d calls)", calls)
	}

	done := waitForBotRun(t, e.runs, run.ID, "succeeded")
	if done.Attempt != 2 || done.Error != "" {
		t.Fatalf("final run: %+v", done)
	}
	if calls, _, _, _, _ := e.agent.snapshot(); calls != 3 {
		t.Fatalf("agent calls = %d, want 3", calls)
	}
	// Only the final outcome notifies, and a clean success on the default
	// "failure" policy raises nothing.
	if n := e.notifs.all(); len(n) != 0 {
		t.Fatalf("unexpected notifications: %+v", n)
	}
}

func TestBotRunRetriesExhaustedFailsAndAlertsOnce(t *testing.T) {
	e := newOpsEnv(t, storage.Bot{MaxRetries: 1}, boom, boom)
	run := e.enqueue(t)
	e.start(t)

	failed := waitForBotRun(t, e.runs, run.ID, "failed")
	if failed.Attempt != 1 || failed.Error == "" {
		t.Fatalf("failed run: %+v", failed)
	}
	if calls, _, _, _, _ := e.agent.snapshot(); calls != 2 {
		t.Fatalf("agent calls = %d, want 2 (1 try + 1 retry)", calls)
	}
	// The run is marked failed before the alert is raised; wait for it.
	var n []storage.BotNotification
	for dl := time.Now().Add(2 * time.Second); time.Now().Before(dl); time.Sleep(2 * time.Millisecond) {
		if n = e.notifs.all(); len(n) > 0 {
			break
		}
	}
	if len(n) != 1 || n[0].Kind != notifKindFailed || n[0].RunID != run.ID || n[0].UserID != "u-1" {
		t.Fatalf("notifications = %+v", n)
	}
	if n[0].Title != "Scout: run failed" {
		t.Fatalf("title = %q", n[0].Title)
	}
}

func TestBotRunZeroRetriesFailsImmediately(t *testing.T) {
	e := newOpsEnv(t, storage.Bot{MaxRetries: 0}, boom)
	run := e.enqueue(t)
	e.start(t)
	failed := waitForBotRun(t, e.runs, run.ID, "failed")
	if failed.Attempt != 0 {
		t.Fatalf("attempt = %d", failed.Attempt)
	}
}

func TestBotRunBudgetCutoffIsNotRetried(t *testing.T) {
	e := newOpsEnv(t, storage.Bot{MaxRetries: 3, BudgetDailyMicroUSD: 1_000_000}, fakeAgentStep{
		err: &golem.RunError{Stage: golem.StageUsage, Err: &golem.UsageLimitError{Kind: "total token", Limit: 50, Actual: 60}},
	})
	run := e.enqueue(t)
	e.start(t)
	failed := waitForBotRun(t, e.runs, run.ID, "failed")
	if failed.Error != "budget_exceeded" || failed.Attempt != 0 {
		t.Fatalf("run = %+v", failed)
	}
	if calls, _, _, _, _ := e.agent.snapshot(); calls != 1 {
		t.Fatalf("budget cutoff retried (%d calls)", calls)
	}
	if n := e.notifs.all(); len(n) != 1 || n[0].Kind != notifKindFailed && n[0].Kind != notifKindBudgetStop {
		t.Fatalf("notifications = %+v", n)
	}
}

func TestRetriedRunAccumulatesUsage(t *testing.T) {
	partial := fakeAgentStep{err: &golem.RunError{Stage: golem.StageModel, Err: errors.New("503"),
		Partial: &golem.PartialResult{}}}
	e := newOpsEnv(t, storage.Bot{MaxRetries: 1}, partial, answerStep(10, 5))
	run := e.enqueue(t)
	e.start(t)
	done := waitForBotRun(t, e.runs, run.ID, "succeeded")
	if done.InputTokens != 10 || done.OutputTokens != 5 {
		t.Fatalf("usage = %d/%d", done.InputTokens, done.OutputTokens)
	}
}

// ---- runner: per-bot budgets ----

func TestBotBudgetStopsRunBeforeAnyWork(t *testing.T) {
	e := newOpsEnv(t, storage.Bot{BudgetDailyMicroUSD: 5_000}, answerStep(1, 1))
	// A settled run earlier today already consumed the whole daily cap.
	spent, _ := e.runs.Create(context.Background(), storage.BotRun{BotID: e.bot.ID, ConversationID: e.conv.ID, UserID: "u-1"})
	_ = e.runs.SetFinished(context.Background(), spent.ID, "succeeded", 0, 0, 0, 5_000, "")

	run := e.enqueue(t)
	e.start(t)
	failed := waitForBotRun(t, e.runs, run.ID, "failed")
	if failed.Error != botBudgetCode {
		t.Fatalf("error = %q, want %s", failed.Error, botBudgetCode)
	}
	if calls, _, _, _, _ := e.agent.snapshot(); calls != 0 {
		t.Fatalf("agent ran %d times for a budget-blocked bot", calls)
	}
	n := e.notifs.all()
	if len(n) != 1 || n[0].Kind != notifKindBudgetStop {
		t.Fatalf("notifications = %+v", n)
	}
}

func TestBotBudgetTightensRunTokenCeiling(t *testing.T) {
	// Worst-case price in the test table is 2.5 micro-USD/token, so 3_000
	// micro-USD of headroom is a 1_200-token ceiling.
	e := newOpsEnv(t, storage.Bot{BudgetMonthlyMicroUSD: 3_000}, answerStep(1, 1))
	run := e.enqueue(t)
	e.start(t)
	waitForBotRun(t, e.runs, run.ID, "succeeded")
	e.agent.mu.Lock()
	spec := e.agent.lastSpec
	e.agent.mu.Unlock()
	if spec.MaxTotalTokens != 1200 || !spec.BudgetLimited {
		t.Fatalf("spec ceiling = %d limited=%v", spec.MaxTotalTokens, spec.BudgetLimited)
	}
}

func TestBotBudgetWindowRollsOver(t *testing.T) {
	e := newOpsEnv(t, storage.Bot{BudgetDailyMicroUSD: 5_000}, answerStep(1, 1))
	spent, _ := e.runs.Create(context.Background(), storage.BotRun{BotID: e.bot.ID, ConversationID: e.conv.ID, UserID: "u-1"})
	_ = e.runs.SetFinished(context.Background(), spent.ID, "succeeded", 0, 0, 0, 5_000, "")
	// Tomorrow the daily window is empty again.
	e.s.deps.Now = func() time.Time { return time.Now().Add(48 * time.Hour) }
	run := e.enqueue(t)
	e.start(t)
	waitForBotRun(t, e.runs, run.ID, "succeeded")
}

func TestCreateBotTaskRefusedWhenBotBudgetReached(t *testing.T) {
	bots := newFakeBots()
	runs := newFakeBotRuns()
	srv := newBotRunsTestServer(bots, newFakeConvos(newFakeMsgs()), runs, &fakePending{}, nil)
	bot, _ := bots.Create(context.Background(), storage.Bot{UserID: "u-1", Name: "Scout"})
	capMicros := int64(1_000)
	bot, _ = bots.Update(context.Background(), "u-1", bot.ID, storage.BotPatch{BudgetDailyMicroUSD: &capMicros})
	spent, _ := runs.Create(context.Background(), storage.BotRun{BotID: bot.ID, UserID: "u-1"})
	_ = runs.SetFinished(context.Background(), spent.ID, "succeeded", 0, 0, 0, 1_000, "")

	rec := httptest.NewRecorder()
	r := authedJSONReq(http.MethodPost, "/api/bots/"+bot.ID+"/tasks", map[string]any{"task": "go"}, "u-1")
	r.SetPathValue("id", bot.ID)
	srv.handleCreateBotTask(rec, r)
	if rec.Code != http.StatusTooManyRequests || errorCode(t, rec) != botBudgetCode {
		t.Fatalf("got %d %s", rec.Code, rec.Body.String())
	}
}

// ---- notifications ----

func TestSuccessNotifiesOnlyWhenPolicyIsAlways(t *testing.T) {
	e := newOpsEnv(t, storage.Bot{NotifyOn: "always"}, answerStep(1, 1))
	run := e.enqueue(t)
	e.start(t)
	waitForBotRun(t, e.runs, run.ID, "succeeded")
	deadline := time.Now().Add(2 * time.Second)
	for len(e.notifs.all()) == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	n := e.notifs.all()
	if len(n) != 1 || n[0].Kind != notifKindSucceeded {
		t.Fatalf("notifications = %+v", n)
	}
}

func TestNotificationNoneSuppressesEverything(t *testing.T) {
	e := newOpsEnv(t, storage.Bot{NotifyOn: "none", MaxRetries: 0}, boom)
	run := e.enqueue(t)
	e.start(t)
	waitForBotRun(t, e.runs, run.ID, "failed")
	time.Sleep(30 * time.Millisecond)
	if n := e.notifs.all(); len(n) != 0 {
		t.Fatalf("notifications = %+v", n)
	}
}

func TestNotifyRunFinishedIsIdempotentPerRun(t *testing.T) {
	e := newOpsEnv(t, storage.Bot{}, boom)
	mail := &fakeMailer{}
	e.s.deps.Mailer = mail
	run := e.enqueue(t)
	e.s.notifyRunFinished(context.Background(), run, "failed", 0, "boom")
	e.s.notifyRunFinished(context.Background(), run, "failed", 0, "boom")
	if n := e.notifs.all(); len(n) != 1 {
		t.Fatalf("duplicate inbox rows: %+v", n)
	}
}

func TestDeliverExternalEmailAndWebhook(t *testing.T) {
	var mu sync.Mutex
	var got map[string]any
	var ctype string
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		ctype = r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer hook.Close()

	e := newOpsEnv(t, storage.Bot{Name: "Scout\nBcc: x@evil", NotifyEmail: true, NotifyWebhookURL: hook.URL})
	mail := &fakeMailer{}
	e.s.deps.Mailer = mail
	e.s.deps.UserLookup = fakeUserLookup{email: "owner@example.com"}
	e.s.deps.Cfg.AppURL = "https://app.example.com"
	e.s.deps.NotifyHTTP = workflow.NewSafeHTTPClient(true, 2*time.Second)
	e.s.deps.Cfg.ToolAllowPrivateHosts = true // httptest listens on loopback

	run := e.enqueue(t)
	bot, _ := e.bots.Get(context.Background(), "u-1", e.bot.ID)
	n := composeNotification(bot, run, "failed", "provider 503", 0)
	e.s.deliverExternal(context.Background(), bot, run, "failed", n)

	if mail.count() != 1 {
		t.Fatalf("emails = %d", mail.count())
	}
	m := mail.last()
	if m.To != "owner@example.com" || containsCtl(m.Subject) {
		t.Fatalf("mail = %+v", m)
	}
	if want := "https://app.example.com/bots/" + bot.ID; !contains(m.Body, want) {
		t.Fatalf("body lacks link %q: %q", want, m.Body)
	}
	mu.Lock()
	defer mu.Unlock()
	if ctype != "application/json" || got["event"] != notifKindFailed || got["text"] == "" || got["content"] == "" {
		t.Fatalf("webhook payload (%q) = %+v", ctype, got)
	}
	if r, _ := got["run"].(map[string]any); r["id"] != run.ID || r["status"] != "failed" {
		t.Fatalf("webhook run = %+v", got["run"])
	}
}

func TestWebhookBlocksPrivateDestinations(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer srv.Close()
	e := newOpsEnv(t, storage.Bot{NotifyWebhookURL: srv.URL})
	e.s.deps.Cfg.ToolAllowPrivateHosts = false
	bot, _ := e.bots.Get(context.Background(), "u-1", e.bot.ID)
	run := e.enqueue(t)
	err := e.s.postNotificationWebhook(context.Background(), bot, run, "failed", composeNotification(bot, run, "failed", "x", 0))
	if err == nil || hits != 0 {
		t.Fatalf("private webhook must be refused (err=%v hits=%d)", err, hits)
	}
}

func TestWebhookNon2xxIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }))
	defer srv.Close()
	e := newOpsEnv(t, storage.Bot{NotifyWebhookURL: srv.URL})
	e.s.deps.Cfg.ToolAllowPrivateHosts = true
	e.s.deps.NotifyHTTP = workflow.NewSafeHTTPClient(true, 2*time.Second)
	bot, _ := e.bots.Get(context.Background(), "u-1", e.bot.ID)
	run := e.enqueue(t)
	if err := e.s.postNotificationWebhook(context.Background(), bot, run, "failed", composeNotification(bot, run, "failed", "x", 0)); err == nil {
		t.Fatal("500 must surface as an error")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func containsCtl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// ---- inbox + settings endpoints ----

func TestInboxListAndMarkRead(t *testing.T) {
	notifs := &fakeNotifs{}
	s := &Server{deps: ServerDeps{BotNotifications: notifs}}
	ctx := context.Background()
	notifs.Create(ctx, storage.BotNotification{UserID: "u-1", BotID: "b", RunID: "r1", Kind: notifKindFailed, Title: "one"})
	notifs.Create(ctx, storage.BotNotification{UserID: "u-1", BotID: "b", RunID: "r2", Kind: notifKindSucceeded, Title: "two"})
	notifs.Create(ctx, storage.BotNotification{UserID: "u-2", BotID: "b", RunID: "r3", Kind: notifKindFailed, Title: "other user"})

	list := func(path string) (items []notificationDTO, unread int) {
		rec := httptest.NewRecorder()
		s.handleListBotNotifications(rec, authedJSONReq(http.MethodGet, path, nil, "u-1"))
		if rec.Code != 200 {
			t.Fatalf("list %s: %d %s", path, rec.Code, rec.Body.String())
		}
		var out struct {
			Notifications []notificationDTO `json:"notifications"`
			Unread        int               `json:"unread"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Notifications, out.Unread
	}
	items, unread := list("/api/bot-notifications")
	if len(items) != 2 || unread != 2 || items[0].Title != "two" {
		t.Fatalf("items=%+v unread=%d (must be newest-first and user-scoped)", items, unread)
	}

	rec := httptest.NewRecorder()
	s.handleReadBotNotifications(rec, authedJSONReq(http.MethodPost, "/api/bot-notifications/read", map[string]any{"ids": []string{items[0].ID}}, "u-1"))
	if rec.Code != 200 {
		t.Fatalf("read: %d %s", rec.Code, rec.Body.String())
	}
	if _, unread = list("/api/bot-notifications?unread=1"); unread != 1 {
		t.Fatalf("unread after one read = %d", unread)
	}
	// Another user cannot clear mine.
	rec = httptest.NewRecorder()
	s.handleReadBotNotifications(rec, authedJSONReq(http.MethodPost, "/api/bot-notifications/read", map[string]any{}, "u-2"))
	if _, unread = list("/api/bot-notifications?unread=1"); unread != 1 {
		t.Fatalf("cross-user mark-read leaked: unread=%d", unread)
	}
	// Empty ids = mark all.
	rec = httptest.NewRecorder()
	s.handleReadBotNotifications(rec, authedJSONReq(http.MethodPost, "/api/bot-notifications/read", map[string]any{}, "u-1"))
	if _, unread = list("/api/bot-notifications"); unread != 0 {
		t.Fatalf("unread after mark-all = %d", unread)
	}
}

func TestBotOpsSettingsValidation(t *testing.T) {
	bots := newFakeBots()
	srv := newBotRunsTestServer(bots, newFakeConvos(newFakeMsgs()), newFakeBotRuns(), &fakePending{}, nil)
	bot, _ := bots.Create(context.Background(), storage.Bot{UserID: "u-1", Name: "Scout"})

	patch := func(body map[string]any) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := authedJSONReq(http.MethodPatch, "/api/bots/"+bot.ID, body, "u-1")
		r.SetPathValue("id", bot.ID)
		srv.handleUpdateBot(rec, r)
		return rec
	}
	for name, body := range map[string]map[string]any{
		"negative budget":   {"budgetDailyUsd": -1},
		"too many retries":  {"maxRetries": 99},
		"bad notify policy": {"notifyOn": "sometimes"},
		"private webhook":   {"notifyWebhookUrl": "http://127.0.0.1:9/hook"},
		"non-http webhook":  {"notifyWebhookUrl": "file:///etc/passwd"},
	} {
		if rec := patch(body); rec.Code != http.StatusBadRequest || errorCode(t, rec) != "invalid_ops" {
			t.Errorf("%s: got %d %s", name, rec.Code, rec.Body.String())
		}
	}
	rec := patch(map[string]any{"budgetDailyUsd": 1.5, "budgetMonthlyUsd": 20, "maxRetries": 3, "notifyOn": "always", "notifyEmail": true})
	if rec.Code != 200 {
		t.Fatalf("valid patch: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Bot botDTO `json:"bot"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	b := out.Bot
	if b.BudgetDailyUSD != 1.5 || b.BudgetMonthlyUSD != 20 || b.MaxRetries != 3 || b.NotifyOn != "always" || !b.NotifyEmail {
		t.Fatalf("bot = %+v", b)
	}
	// Unset fields stay as they were.
	rec = patch(map[string]any{"name": "Renamed"})
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Bot.MaxRetries != 3 || out.Bot.BudgetDailyUSD != 1.5 {
		t.Fatalf("partial patch clobbered ops: %+v", out.Bot)
	}
}

// A retried run reuses its single prompt row: no duplicate task rows, and
// the history handed to the agent never already contains the task.
func TestBotRunRetryReusesPromptRow(t *testing.T) {
	e := newOpsEnv(t, storage.Bot{MaxRetries: 2}, boom, boom, answerStep(3, 2))
	run := e.enqueue(t)
	e.start(t)
	waitForBotRun(t, e.runs, run.ID, "succeeded")

	msgs := e.s.deps.Msgs.(*fakeMsgs)
	tasks := 0
	for _, m := range msgs.forConv(e.conv.ID, "u-1") {
		if m.Role == "user" && m.Content == "sweep the inbox" {
			tasks++
			if m.ClientMessageID != "run:"+run.ID {
				t.Fatalf("prompt client id = %q", m.ClientMessageID)
			}
		}
	}
	if tasks != 1 {
		t.Fatalf("task rows = %d, want 1", tasks)
	}
	agent := e.agent
	agent.mu.Lock()
	defer agent.mu.Unlock()
	for _, h := range agent.lastHistory {
		if h.Content == "sweep the inbox" {
			t.Fatalf("history already contains the task: %+v", agent.lastHistory)
		}
	}
}
