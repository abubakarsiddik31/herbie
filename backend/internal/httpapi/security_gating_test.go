package httpapi

// Regression tests for the security-gating fixes:
//   - S-03: scheduled (cron) workflows skip suspended/over-budget owners and
//     record why instead of running.
//   - S-04: library and project uploads refuse suspended (403) and
//     over-budget (429) accounts; the ingest worker defers their documents
//     (covered in internal/ingest).
//   - S-05: webhook slugs/secrets are server-generated, the secret is
//     required (header only), and the public endpoint is rate limited
//     per slug and per IP.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth/authtest"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/rag"
	"github.com/abubakarsiddik31/golem-chatbot/internal/ratelimit"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

// newBudgetedSchedulerServer returns a concrete *Server wired with the fake
// budget stores so scheduler gating (suspension/budget) can be exercised.
func newBudgetedSchedulerServer(store *fakeWorkflowStore, budgets *fakeBudgets, spend *fakeSpend, def config.BudgetConfig) *Server {
	srv := newWorkflowServerForScheduler(store)
	srv.deps.Budgets = budgets
	srv.deps.Spend = spend
	srv.deps.Cfg.Budget = def
	return srv
}

// newDueScheduledWorkflow seeds an active cron workflow for userID that is
// due right now.
func newDueScheduledWorkflow(t *testing.T, store *fakeWorkflowStore, userID string) storage.Workflow {
	t.Helper()
	nodes, edges := graph("tick")
	nb, _ := json.Marshal(nodes)
	eb, _ := json.Marshal(edges)
	past := time.Now().Add(-time.Hour)
	wf, err := store.Create(t.Context(), storage.Workflow{
		UserID: userID, Name: "cron", TriggerType: "schedule", ScheduleCron: "* * * * *",
		ScheduleTimezone: "UTC", IsActive: true, Nodes: nb, Edges: eb,
	})
	if err != nil {
		t.Fatal(err)
	}
	wf.LastScheduledAt = &past
	store.workflows[wf.ID] = wf
	return wf
}

// S-03: a suspended owner's due cron workflow must not run; the occurrence
// is consumed and the refusal is recorded as a skipped run with the reason.
func TestFireDueWorkflowsSkipsSuspendedOwner(t *testing.T) {
	store := newFakeWorkflowStore()
	budgets := newFakeBudgets()
	spend := &fakeSpend{usage: newFakeUsage()}
	srv := newBudgetedSchedulerServer(store, budgets, spend, config.BudgetConfig{})
	suspendedAt := time.Now()
	budgets.set("owner-1", storage.UserBudget{SuspendedAt: &suspendedAt, SuspendedReason: "abuse"})
	wf := newDueScheduledWorkflow(t, store, "owner-1")

	sem := make(chan struct{}, 2)
	srv.fireDueWorkflows(t.Context(), time.Now(), sem)

	runs, _ := store.ListRuns(t.Context(), wf.ID, "owner-1", 10)
	if len(runs) != 1 {
		t.Fatalf("want exactly the skipped run, got %d", len(runs))
	}
	run := runs[0]
	if run.Status != "skipped" || run.TriggerSource != "schedule" {
		t.Fatalf("run = %+v, want skipped/schedule", run)
	}
	if run.Error == nil || !strings.Contains(*run.Error, "suspended") {
		t.Fatalf("skipped run must record the reason, got %+v", run.Error)
	}
	if run.FinishedAt == nil {
		t.Fatal("skipped run must be finished")
	}

	// The claim consumed the occurrence: a second tick must not re-fire.
	srv.fireDueWorkflows(t.Context(), time.Now(), sem)
	time.Sleep(20 * time.Millisecond)
	if runs, _ = store.ListRuns(t.Context(), wf.ID, "owner-1", 10); len(runs) != 1 {
		t.Fatalf("suspended owner's cron re-fired: %d runs", len(runs))
	}
}

// S-03: an owner whose budget is exhausted must not run cron workflows.
func TestFireDueWorkflowsSkipsOverBudgetOwner(t *testing.T) {
	store := newFakeWorkflowStore()
	budgets := newFakeBudgets()
	spend := &fakeSpend{usage: newFakeUsage(), base: storage.WindowSpend{DayTokens: 200}}
	srv := newBudgetedSchedulerServer(store, budgets, spend, config.BudgetConfig{DailyTokens: 100})
	wf := newDueScheduledWorkflow(t, store, "owner-2")

	sem := make(chan struct{}, 2)
	srv.fireDueWorkflows(t.Context(), time.Now(), sem)

	runs, _ := store.ListRuns(t.Context(), wf.ID, "owner-2", 10)
	if len(runs) != 1 || runs[0].Status != "skipped" {
		t.Fatalf("runs = %+v, want one skipped run", runs)
	}
	if runs[0].Error == nil || (!strings.Contains(*runs[0].Error, "budget") && !strings.Contains(*runs[0].Error, "usage budget reached")) {
		t.Fatalf("skipped run must record the budget reason, got %+v", runs[0].Error)
	}
}

// S-03: an active owner still runs; the gate must not over-block.
func TestFireDueWorkflowsStillRunsActiveOwners(t *testing.T) {
	store := newFakeWorkflowStore()
	budgets := newFakeBudgets()
	spend := &fakeSpend{usage: newFakeUsage()}
	srv := newBudgetedSchedulerServer(store, budgets, spend, config.BudgetConfig{DailyTokens: 100})
	wf := newDueScheduledWorkflow(t, store, "owner-3")

	sem := make(chan struct{}, 2)
	srv.fireDueWorkflows(t.Context(), time.Now(), sem)

	deadline := time.After(3 * time.Second)
	for {
		runs, _ := store.ListRuns(t.Context(), wf.ID, "owner-3", 10)
		if len(runs) == 1 && runs[0].Status == "success" {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("expected one successful scheduled run, got %+v", runs)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// --- S-04: upload gating ------------------------------------------------

func newDocsBudgetServer(t *testing.T, budgets *fakeBudgets, spend *fakeSpend, def config.BudgetConfig, projects bool) (http.Handler, string, *fakeDocs, *fakeProjects) {
	t.Helper()
	tm, err := auth.NewTokenMaker(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{}
	cfg.RAG.MaxUploadBytes = 20 << 20
	cfg.RAG.EmbeddingModel = "gemini-embedding-001"
	cfg.Budget = def
	docs := &fakeDocs{}
	pr := newFakeProjects()
	h := NewServer(ServerDeps{
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:     authtest.NewService(testSecret),
		Tokens:   tm,
		Profiles: newFakeProfiles(),
		Cfg:      cfg,
		Usage:    newFakeUsage(),
		RagSearch: func(_ context.Context, _, _ string, _ int, _ []string) ([]rag.Scored, rag.UsageReport, error) {
			return nil, rag.UsageReport{}, nil
		},
		RAG:      &fakeRag{},
		Docs:     docs,
		Vectors:  &fakeVectors{},
		Objects:  &fakeObjects{},
		Projects: pr,
		Budgets:  budgets,
		Spend:    spend,
	})
	token, _, err := tm.Issue("u-1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return h, token, docs, pr
}

func uploadTo(t *testing.T, h http.Handler, token, path, filename, content string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", filename)
	_, _ = fw.Write([]byte(content))
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, path, bytes.NewReader(buf.Bytes()))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// S-04: a suspended account cannot upload library documents (403) and an
// over-budget one is refused with 429; neither stores a row.
func TestUploadDocumentBudgetGated(t *testing.T) {
	suspendedAt := time.Now()
	cases := []struct {
		name    string
		budgets func(*fakeBudgets)
		spend   *fakeSpend
		status  int
		code    string
	}{
		{
			name: "suspended",
			budgets: func(b *fakeBudgets) {
				b.set("u-1", storage.UserBudget{SuspendedAt: &suspendedAt, SuspendedReason: "abuse"})
			},
			spend:  &fakeSpend{usage: newFakeUsage()},
			status: http.StatusForbidden,
			code:   "account_suspended",
		},
		{
			name:    "over budget",
			budgets: func(*fakeBudgets) {},
			spend:   &fakeSpend{usage: newFakeUsage(), base: storage.WindowSpend{DayTokens: 200}},
			status:  http.StatusTooManyRequests,
			code:    "budget_exceeded",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			budgets := newFakeBudgets()
			tc.budgets(budgets)
			h, token, docs, _ := newDocsBudgetServer(t, budgets, tc.spend, config.BudgetConfig{DailyTokens: 100}, false)
			rec := uploadTo(t, h, token, "/api/documents", "scan.pdf", "%PDF-1.4 fake")
			if rec.Code != tc.status {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.code) {
				t.Fatalf("body = %s, want %s", rec.Body.String(), tc.code)
			}
			if len(docs.rows) != 0 {
				t.Fatalf("refused upload must not store a row, got %d", len(docs.rows))
			}
		})
	}
}

// S-04: project uploads carry the same gate.
func TestUploadProjectFileBudgetGated(t *testing.T) {
	budgets := newFakeBudgets()
	suspendedAt := time.Now()
	budgets.set("u-1", storage.UserBudget{SuspendedAt: &suspendedAt})
	h, token, docs, pr := newDocsBudgetServer(t, budgets, &fakeSpend{usage: newFakeUsage()}, config.BudgetConfig{}, true)
	created, err := pr.Create(t.Context(), storage.Project{UserID: "u-1", Name: "P"})
	if err != nil {
		t.Fatal(err)
	}
	rec := uploadTo(t, h, token, "/api/projects/"+created.ID+"/files", "scan.pdf", "%PDF-1.4 fake")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "account_suspended") {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if len(docs.rows) != 0 {
		t.Fatalf("refused upload must not store a row, got %d", len(docs.rows))
	}
}

// An unsuspended, under-budget owner still uploads (the gate must not
// over-block).
func TestUploadDocumentAllowedForActiveOwner(t *testing.T) {
	h, token, docs, _ := newDocsBudgetServer(t, newFakeBudgets(), &fakeSpend{usage: newFakeUsage()}, config.BudgetConfig{DailyTokens: 100}, false)
	rec := uploadTo(t, h, token, "/api/documents", "notes.md", "hello world")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if len(docs.rows) != 1 {
		t.Fatalf("rows = %d", len(docs.rows))
	}
}

// --- S-05: server-generated slugs/secrets -------------------------------

// Creating a webhook workflow must ignore client-supplied slug/secret and
// generate both server-side.
func TestCreateWorkflowWebhookGeneratesSlugAndSecret(t *testing.T) {
	store := newFakeWorkflowStore()
	h, tok := newWorkflowTestServer(t, store)
	rec := wfDo(t, h, tok, "POST", "/api/workflows", map[string]any{
		"name": "hooked", "triggerType": "webhook",
		"webhookSlug": "daily-report", "webhookSecret": "hunter2",
		"nodes": []any{map[string]any{"id": "n1", "type": "manual", "name": "Start"}},
		"edges": []any{},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	var wf workflowDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &wf)
	if wf.WebhookSlug == nil || *wf.WebhookSlug == "daily-report" {
		t.Fatalf("slug must be server-generated, got %+v", wf.WebhookSlug)
	}
	if len(*wf.WebhookSlug) < 20 {
		t.Fatalf("slug too guessable: %q", *wf.WebhookSlug)
	}
	if wf.WebhookSecret == "" || wf.WebhookSecret == "hunter2" || len(wf.WebhookSecret) < 40 {
		t.Fatalf("secret must be server-generated and strong, got %q", wf.WebhookSecret)
	}

	// Non-webhook workflows get neither.
	rec = wfDo(t, h, tok, "POST", "/api/workflows", map[string]any{
		"name": "plain", "triggerType": "manual", "webhookSlug": "sneaky",
		"nodes": []any{map[string]any{"id": "n1", "type": "manual", "name": "Start"}},
		"edges": []any{},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create manual: %d %s", rec.Code, rec.Body.String())
	}
	var manual workflowDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &manual)
	if manual.WebhookSlug != nil || manual.WebhookSecret != "" {
		t.Fatalf("manual workflow must not gain webhook credentials: %+v", manual)
	}
}

// Patching never accepts client slugs/secrets; moving the trigger to webhook
// provisions both, moving away clears them.
func TestPatchWorkflowWebhookProvisioning(t *testing.T) {
	store := newFakeWorkflowStore()
	h, tok := newWorkflowTestServer(t, store)
	rec := wfDo(t, h, tok, "POST", "/api/workflows", map[string]any{
		"name": "hooked", "triggerType": "webhook", "isActive": true,
		"nodes": []any{map[string]any{"id": "n1", "type": "manual", "name": "Start"}},
		"edges": []any{},
	})
	var wf workflowDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &wf)
	slug1, secret1 := *wf.WebhookSlug, wf.WebhookSecret

	// Client values are ignored.
	rec = wfDo(t, h, tok, "PATCH", "/api/workflows/"+wf.ID, map[string]any{
		"webhookSlug": "evil", "webhookSecret": "weak",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body.String())
	}
	var patched workflowDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &patched)
	if *patched.WebhookSlug != slug1 || patched.WebhookSecret != secret1 {
		t.Fatalf("patch must not change slug/secret: %+v", patched)
	}

	// Leaving webhook clears the credentials so no stale slug stays callable.
	rec = wfDo(t, h, tok, "PATCH", "/api/workflows/"+wf.ID, map[string]any{"triggerType": "manual"})
	var cleared workflowDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &cleared)
	if cleared.WebhookSlug != nil || cleared.WebhookSecret != "" {
		t.Fatalf("non-webhook trigger must clear slug/secret: %+v", cleared)
	}

	// Re-enabling webhook provisions fresh credentials.
	rec = wfDo(t, h, tok, "PATCH", "/api/workflows/"+wf.ID, map[string]any{"triggerType": "webhook"})
	var reenabled workflowDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &reenabled)
	if reenabled.WebhookSlug == nil || *reenabled.WebhookSlug == slug1 || reenabled.WebhookSecret == "" || reenabled.WebhookSecret == secret1 {
		t.Fatalf("re-enabled webhook must generate fresh slug/secret: %+v", reenabled)
	}
}

// The public endpoint requires the secret via header only: a secretless
// webhook never runs, and ?secret= is no longer accepted.
func TestPublicWebhookRequiresSecret(t *testing.T) {
	store := newFakeWorkflowStore()
	slug := "legacy-hook"
	nodes, edges := graph("hello")
	nb, _ := json.Marshal(nodes)
	eb, _ := json.Marshal(edges)
	_, _ = store.Create(context.Background(), storage.Workflow{
		ID: "wf-hook", UserID: "owner", Name: "Hook", TriggerType: "webhook",
		WebhookSlug: &slug, IsActive: true, Nodes: nb, Edges: eb,
	})
	srv, h := newServer(ServerDeps{
		Cfg:       config.Config{FrontendOrigin: "http://localhost:5173"},
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:      authtest.NewService(testSecret),
		Tokens:    mustTokenMaker(t),
		Workflows: store,
	})
	_ = srv

	call := func(header, query string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/webhooks/"+slug+query, strings.NewReader(`{}`))
		if header != "" {
			req.Header.Set("X-Webhook-Secret", header)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Secretless webhook: never runs, whatever the caller sends.
	for _, tc := range []struct{ name, header, query string }{
		{"nothing", "", ""},
		{"query only", "", "?secret="},
		{"header guess", "x", ""},
	} {
		if rec := call(tc.header, tc.query); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status = %d, want 401", tc.name, rec.Code)
		}
	}
	if len(store.runs) != 0 {
		t.Fatalf("refused webhooks must not create runs, got %d", len(store.runs))
	}

	// With a secret configured, only the header form authenticates.
	wf := store.workflows["wf-hook"]
	wf.WebhookSecret = "s3cret-value"
	store.workflows["wf-hook"] = wf
	if rec := call("", "?secret=s3cret-value"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("query-param secret must be rejected, got %d", rec.Code)
	}
	if rec := call("wrong", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong secret must be rejected, got %d", rec.Code)
	}
	if rec := call("s3cret-value", ""); rec.Code != http.StatusOK {
		t.Fatalf("header secret must work, got %d %s", rec.Code, rec.Body.String())
	}
	// Bearer form still works for callers that prefer it.
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/"+slug, strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer s3cret-value")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bearer secret must work, got %d", rec.Code)
	}
}

// The public endpoint is rate limited per IP (before the lookup, so unknown
// slugs cost the same) and per slug (after verification).
func TestPublicWebhookRateLimited(t *testing.T) {
	store := newFakeWorkflowStore()
	slug := "limited-hook"
	wfSecret := "s3cret-value"
	nodes, edges := graph("hello")
	nb, _ := json.Marshal(nodes)
	eb, _ := json.Marshal(edges)
	_, _ = store.Create(context.Background(), storage.Workflow{
		ID: "wf-limited", UserID: "owner", Name: "Hook", TriggerType: "webhook",
		WebhookSlug: &slug, WebhookSecret: wfSecret, IsActive: true, Nodes: nb, Edges: eb,
	})
	srv, h := newServer(ServerDeps{
		Cfg:       config.Config{FrontendOrigin: "http://localhost:5173"},
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:      authtest.NewService(testSecret),
		Tokens:    mustTokenMaker(t),
		Workflows: store,
	})
	srv.wfWebhookIPLimiter = ratelimit.New(2, time.Minute)
	srv.wfWebhookSlugLimiter = ratelimit.New(1000, time.Minute)

	// Unknown slugs burn the same IP bucket, so enumeration is bounded.
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/webhooks/does-not-exist", strings.NewReader(`{}`))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("unknown slug: status = %d", rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/"+slug, strings.NewReader(`{}`))
	req.Header.Set("X-Webhook-Secret", wfSecret)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("third request must be IP-rate-limited, got %d", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("429 must carry Retry-After")
	}

	// A fresh IP with a tiny slug budget: bad secrets do not consume the
	// slug bucket; valid calls do.
	srv2, h2 := newServer(ServerDeps{
		Cfg:       config.Config{FrontendOrigin: "http://localhost:5173"},
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:      authtest.NewService(testSecret),
		Tokens:    mustTokenMaker(t),
		Workflows: store,
	})
	srv2.wfWebhookIPLimiter = ratelimit.New(1000, time.Minute)
	srv2.wfWebhookSlugLimiter = ratelimit.New(1, time.Minute)
	for i := 0; i < 5; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/webhooks/"+slug, strings.NewReader(`{}`))
		req.Header.Set("X-Webhook-Secret", "nope")
		rec := httptest.NewRecorder()
		h2.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("bad secret: status = %d", rec.Code)
		}
	}
	req = httptest.NewRequest(http.MethodPost, "/api/webhooks/"+slug, strings.NewReader(`{}`))
	req.Header.Set("X-Webhook-Secret", wfSecret)
	rec = httptest.NewRecorder()
	h2.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("first valid call must pass, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/webhooks/"+slug, strings.NewReader(`{}`))
	req.Header.Set("X-Webhook-Secret", wfSecret)
	rec = httptest.NewRecorder()
	h2.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second valid call must be slug-rate-limited, got %d", rec.Code)
	}
}

// Pre-existing secretless webhooks get a server-generated secret backfilled;
// slugs stay untouched so existing URLs keep working.
func TestBackfillWebhookSecrets(t *testing.T) {
	store := newFakeWorkflowStore()
	slug := "legacy-hook"
	keep := "already-secret"
	keepSlug := "keep-hook"
	nodes, edges := graph("hello")
	nb, _ := json.Marshal(nodes)
	eb, _ := json.Marshal(edges)
	_, _ = store.Create(context.Background(), storage.Workflow{
		ID: "wf-legacy", UserID: "owner", Name: "Legacy", TriggerType: "webhook",
		WebhookSlug: &slug, IsActive: true, Nodes: nb, Edges: eb,
	})
	_, _ = store.Create(context.Background(), storage.Workflow{
		ID: "wf-keep", UserID: "owner", Name: "Keep", TriggerType: "webhook",
		WebhookSlug: &keepSlug, WebhookSecret: keep, IsActive: true, Nodes: nb, Edges: eb,
	})
	srv := newWorkflowServerForScheduler(store)

	srv.backfillWebhookSecrets(t.Context())

	legacy := store.workflows["wf-legacy"]
	if legacy.WebhookSecret == "" || len(legacy.WebhookSecret) < 40 {
		t.Fatalf("legacy webhook must gain a strong secret, got %q", legacy.WebhookSecret)
	}
	if store.workflows["wf-keep"].WebhookSecret != keep {
		t.Fatalf("webhook with a secret must be untouched, got %q", store.workflows["wf-keep"].WebhookSecret)
	}

	// The backfilled secret authenticates the public endpoint.
	srv2, h2 := newServer(ServerDeps{
		Cfg:       config.Config{FrontendOrigin: "http://localhost:5173"},
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:      authtest.NewService(testSecret),
		Tokens:    mustTokenMaker(t),
		Workflows: store,
	})
	_ = srv2
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/"+legacyWebhookSlug(store, "wf-legacy"), strings.NewReader(`{}`))
	req.Header.Set("X-Webhook-Secret", legacy.WebhookSecret)
	rec := httptest.NewRecorder()
	h2.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("backfilled secret must work, got %d %s", rec.Code, rec.Body.String())
	}
}

func legacyWebhookSlug(store *fakeWorkflowStore, id string) string {
	return *store.workflows[id].WebhookSlug
}

// Regenerating a webhook secret rotates it; the old one stops working and
// the slug (URL) is unchanged. Non-webhook workflows refuse.
func TestRegenerateWorkflowWebhookSecret(t *testing.T) {
	store := newFakeWorkflowStore()
	h, tok := newWorkflowTestServer(t, store)
	rec := wfDo(t, h, tok, "POST", "/api/workflows", map[string]any{
		"name": "hooked", "triggerType": "webhook", "isActive": true,
		"nodes": []any{map[string]any{"id": "n1", "type": "manual", "name": "Start"}},
		"edges": []any{},
	})
	var wf workflowDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &wf)
	oldSlug, oldSecret := *wf.WebhookSlug, wf.WebhookSecret

	rec = wfDo(t, h, tok, "POST", "/api/workflows/"+wf.ID+"/webhook/regenerate", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("regenerate: %d %s", rec.Code, rec.Body.String())
	}
	var rotated workflowDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &rotated)
	if *rotated.WebhookSlug != oldSlug {
		t.Fatalf("regenerate must keep the slug: %+v", rotated.WebhookSlug)
	}
	if rotated.WebhookSecret == "" || rotated.WebhookSecret == oldSecret {
		t.Fatalf("regenerate must mint a fresh secret: %+v", rotated.WebhookSecret)
	}

	// Old secret rejected, new one accepted.
	mk := func(secret string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/webhooks/"+oldSlug, strings.NewReader(`{}`))
		req.Header.Set("X-Webhook-Secret", secret)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := mk(oldSecret); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old secret must be rejected, got %d", rec.Code)
	}
	if rec := mk(rotated.WebhookSecret); rec.Code != http.StatusOK {
		t.Fatalf("new secret must work, got %d", rec.Code)
	}

	// Non-webhook workflows refuse.
	rec = wfDo(t, h, tok, "POST", "/api/workflows", map[string]any{
		"name": "manual", "triggerType": "manual",
		"nodes": []any{map[string]any{"id": "n1", "type": "manual", "name": "Start"}},
		"edges": []any{},
	})
	var manual workflowDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &manual)
	if rec = wfDo(t, h, tok, "POST", "/api/workflows/"+manual.ID+"/webhook/regenerate", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("non-webhook regenerate: %d", rec.Code)
	}
}
