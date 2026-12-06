package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth/authtest"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem/tool"
	"github.com/google/uuid"
)

type fakeWorkflowStore struct {
	mu          sync.Mutex
	workflows   map[string]storage.Workflow
	runs        map[string]storage.WorkflowRun
	credentials map[string]storage.WorkflowCredential
	versions    map[string][]storage.WorkflowVersion
}

func newFakeWorkflowStore() *fakeWorkflowStore {
	return &fakeWorkflowStore{
		workflows:   make(map[string]storage.Workflow),
		runs:        make(map[string]storage.WorkflowRun),
		credentials: make(map[string]storage.WorkflowCredential),
		versions:    make(map[string][]storage.WorkflowVersion),
	}
}

func (f *fakeWorkflowStore) Create(_ context.Context, w storage.Workflow) (storage.Workflow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if w.TemplateID != "" {
		for _, existing := range f.workflows {
			if existing.UserID == w.UserID && existing.TemplateID == w.TemplateID {
				return storage.Workflow{}, storage.ErrDuplicate
			}
		}
	}
	if w.ID == "" {
		w.ID = uuid.NewString()
	}
	w.CreatedAt = time.Now()
	w.UpdatedAt = time.Now()
	w.Version = 1
	f.workflows[w.ID] = w
	f.snapshot(w, "initial")
	return w, nil
}

func (f *fakeWorkflowStore) snapshot(w storage.Workflow, note string) {
	f.versions[w.ID] = append(f.versions[w.ID], storage.WorkflowVersion{
		WorkflowID: w.ID, Version: w.Version, Name: w.Name, Nodes: w.Nodes, Edges: w.Edges, Note: note, CreatedAt: time.Now(),
	})
}

func (f *fakeWorkflowStore) ListVersions(_ context.Context, id, userID string) ([]storage.WorkflowVersion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if w, ok := f.workflows[id]; !ok || w.UserID != userID {
		return nil, nil
	}
	vs := f.versions[id]
	out := make([]storage.WorkflowVersion, len(vs))
	for i, v := range vs {
		out[len(vs)-1-i] = v
	}
	return out, nil
}

func (f *fakeWorkflowStore) GetVersion(_ context.Context, id, userID string, version int) (storage.WorkflowVersion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if w, ok := f.workflows[id]; !ok || w.UserID != userID {
		return storage.WorkflowVersion{}, storage.ErrNotFound
	}
	for _, v := range f.versions[id] {
		if v.Version == version {
			return v, nil
		}
	}
	return storage.WorkflowVersion{}, storage.ErrNotFound
}

func (f *fakeWorkflowStore) Rollback(ctx context.Context, id, userID string, version int) (storage.Workflow, error) {
	v, err := f.GetVersion(ctx, id, userID, version)
	if err != nil {
		return storage.Workflow{}, err
	}
	return f.Update(ctx, id, userID, storage.WorkflowPatch{Nodes: &v.Nodes, Edges: &v.Edges, VersionNote: fmt.Sprintf("rollback to v%d", version)})
}

func (f *fakeWorkflowStore) ListScheduled(context.Context) ([]storage.ScheduledWorkflow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []storage.ScheduledWorkflow
	for _, w := range f.workflows {
		if w.IsActive && w.TriggerType == "schedule" && strings.TrimSpace(w.ScheduleCron) != "" {
			out = append(out, storage.ScheduledWorkflow{
				ID: w.ID, ScheduleCron: w.ScheduleCron, ScheduleTimezone: w.ScheduleTimezone,
				LastScheduledAt: w.LastScheduledAt, CreatedAt: w.CreatedAt,
			})
		}
	}
	return out, nil
}

func (f *fakeWorkflowStore) GetByID(_ context.Context, id string) (storage.Workflow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w, ok := f.workflows[id]
	if !ok {
		return storage.Workflow{}, storage.ErrNotFound
	}
	return w, nil
}

func (f *fakeWorkflowStore) ClaimScheduled(_ context.Context, id string, prev *time.Time, now time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w, ok := f.workflows[id]
	if !ok {
		return false, nil
	}
	if (w.LastScheduledAt == nil) != (prev == nil) || (prev != nil && !w.LastScheduledAt.Equal(*prev)) {
		return false, nil
	}
	w.LastScheduledAt = &now
	f.workflows[id] = w
	return true, nil
}

func (f *fakeWorkflowStore) ListWebhooksMissingSecret(context.Context) ([]storage.Workflow, error) {
	var out []storage.Workflow
	for _, w := range f.workflows {
		if w.TriggerType == "webhook" && w.WebhookSecret == "" {
			out = append(out, w)
		}
	}
	return out, nil
}

func (f *fakeWorkflowStore) Get(_ context.Context, id, userID string) (storage.Workflow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w, ok := f.workflows[id]
	if !ok || w.UserID != userID {
		return storage.Workflow{}, storage.ErrNotFound
	}
	return w, nil
}

func (f *fakeWorkflowStore) GetByTemplate(_ context.Context, userID, templateID string) (storage.Workflow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if templateID == "" {
		return storage.Workflow{}, storage.ErrNotFound
	}
	for _, w := range f.workflows {
		if w.UserID == userID && w.TemplateID == templateID {
			return w, nil
		}
	}
	return storage.Workflow{}, storage.ErrNotFound
}

func (f *fakeWorkflowStore) GetByWebhookSlug(_ context.Context, slug string) (storage.Workflow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, w := range f.workflows {
		if w.WebhookSlug != nil && *w.WebhookSlug == slug && w.IsActive {
			return w, nil
		}
	}
	return storage.Workflow{}, storage.ErrNotFound
}

func (f *fakeWorkflowStore) List(_ context.Context, userID string) ([]storage.Workflow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []storage.Workflow
	for _, w := range f.workflows {
		if w.UserID == userID {
			out = append(out, w)
		}
	}
	return out, nil
}

func (f *fakeWorkflowStore) ListActiveTools(_ context.Context, userID string) ([]storage.Workflow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []storage.Workflow
	for _, w := range f.workflows {
		if w.UserID == userID && w.IsActive && w.ExposeAsTool {
			out = append(out, w)
		}
	}
	return out, nil
}

func (f *fakeWorkflowStore) Update(_ context.Context, id, userID string, patch storage.WorkflowPatch) (storage.Workflow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w, ok := f.workflows[id]
	if !ok || w.UserID != userID {
		return storage.Workflow{}, storage.ErrNotFound
	}
	if patch.Name != nil {
		w.Name = *patch.Name
	}
	if patch.Description != nil {
		w.Description = *patch.Description
	}
	if patch.IsActive != nil {
		w.IsActive = *patch.IsActive
	}
	changed := false
	if patch.Nodes != nil && string(w.Nodes) != string(*patch.Nodes) {
		w.Nodes, changed = *patch.Nodes, true
	}
	if patch.Edges != nil && string(w.Edges) != string(*patch.Edges) {
		w.Edges, changed = *patch.Edges, true
	}
	if patch.TriggerType != nil {
		w.TriggerType = *patch.TriggerType
	}
	if patch.ScheduleCron != nil {
		w.ScheduleCron = *patch.ScheduleCron
	}
	if patch.ScheduleTimezone != nil {
		w.ScheduleTimezone = *patch.ScheduleTimezone
	}
	if patch.WebhookSlug != nil {
		// Mirror the store's NULLIF(''): clearing writes NULL.
		if strings.TrimSpace(*patch.WebhookSlug) == "" {
			w.WebhookSlug = nil
		} else {
			w.WebhookSlug = patch.WebhookSlug
		}
	}
	if patch.WebhookSecret != nil {
		w.WebhookSecret = *patch.WebhookSecret
	}
	if changed {
		w.Version++
		f.snapshot(w, patch.VersionNote)
	}
	w.UpdatedAt = time.Now()
	f.workflows[id] = w
	return w, nil
}

func (f *fakeWorkflowStore) Delete(_ context.Context, id, userID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	w, ok := f.workflows[id]
	if !ok || w.UserID != userID {
		return storage.ErrNotFound
	}
	delete(f.workflows, id)
	return nil
}

func (f *fakeWorkflowStore) CreateRun(_ context.Context, r storage.WorkflowRun) (storage.WorkflowRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.ID == "" {
		r.ID = uuid.NewString()
	}
	r.CreatedAt = time.Now()
	f.runs[r.ID] = r
	return r, nil
}

func (f *fakeWorkflowStore) GetRun(_ context.Context, id, userID string) (storage.WorkflowRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.runs[id]
	if !ok || r.UserID != userID {
		return storage.WorkflowRun{}, storage.ErrNotFound
	}
	return r, nil
}

func (f *fakeWorkflowStore) ListRuns(_ context.Context, workflowID, userID string, _ int) ([]storage.WorkflowRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []storage.WorkflowRun
	for _, r := range f.runs {
		if r.WorkflowID == workflowID && r.UserID == userID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeWorkflowStore) UpdateRun(ctx context.Context, r storage.WorkflowRun) error {
	if err := ctx.Err(); err != nil { // like pgx: a dead context writes nothing
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	existing, ok := f.runs[r.ID]
	if !ok || existing.UserID != r.UserID {
		return storage.ErrNotFound
	}
	existing.Status = r.Status
	existing.OutputData = r.OutputData
	existing.NodeResults = r.NodeResults
	existing.Error = r.Error
	existing.DurationMs = r.DurationMs
	existing.FinishedAt = r.FinishedAt
	f.runs[r.ID] = existing
	return nil
}

func (f *fakeWorkflowStore) FailStaleRuns(_ context.Context, cutoff time.Time) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int64
	for id, r := range f.runs {
		if r.Status == "running" && r.CreatedAt.Before(cutoff) {
			r.Status = "failed"
			msg := "interrupted: the run did not finish"
			r.Error = &msg
			f.runs[id] = r
			n++
		}
	}
	return n, nil
}

func (f *fakeWorkflowStore) CreateCredential(_ context.Context, c storage.WorkflowCredential) (storage.WorkflowCredential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c.ID == "" {
		c.ID = uuid.NewString()
	}
	c.CreatedAt = time.Now()
	c.UpdatedAt = time.Now()
	f.credentials[c.ID] = c
	return c, nil
}

func (f *fakeWorkflowStore) GetCredential(_ context.Context, id, userID string) (storage.WorkflowCredential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.credentials[id]
	if !ok || c.UserID != userID {
		return storage.WorkflowCredential{}, storage.ErrNotFound
	}
	return c, nil
}

func (f *fakeWorkflowStore) GetCredentialByProvider(_ context.Context, userID, provider string) (storage.WorkflowCredential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.credentials {
		if c.UserID == userID && c.Provider == provider {
			return c, nil
		}
	}
	return storage.WorkflowCredential{}, storage.ErrNotFound
}

func (f *fakeWorkflowStore) ListCredentials(_ context.Context, userID string) ([]storage.WorkflowCredential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []storage.WorkflowCredential
	for _, c := range f.credentials {
		if c.UserID == userID {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *fakeWorkflowStore) UpdateCredential(_ context.Context, c storage.WorkflowCredential) (storage.WorkflowCredential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	existing, ok := f.credentials[c.ID]
	if !ok || existing.UserID != c.UserID {
		return storage.WorkflowCredential{}, storage.ErrNotFound
	}
	existing.Name = c.Name
	existing.Type = c.Type
	existing.Provider = c.Provider
	existing.Scopes = c.Scopes
	existing.ExpiresAt = c.ExpiresAt
	existing.Data = c.Data
	existing.UpdatedAt = time.Now()
	f.credentials[c.ID] = existing
	return existing, nil
}

func (f *fakeWorkflowStore) DeleteCredential(_ context.Context, id, userID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.credentials[id]
	if !ok || c.UserID != userID {
		return storage.ErrNotFound
	}
	delete(f.credentials, id)
	return nil
}

func newWorkflowTestServer(t *testing.T, wfStore *fakeWorkflowStore) (http.Handler, string) {
	t.Helper()
	secret := "0123456789abcdef0123456789abcdef"
	svc := authtest.NewService(secret)
	tm, err := auth.NewTokenMaker(secret)
	if err != nil {
		t.Fatal(err)
	}

	tok, _, err := tm.Issue("test-user-id", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := NewServer(ServerDeps{
		Cfg:       config.Config{FrontendOrigin: "http://localhost:5173"},
		Log:       log,
		Auth:      svc,
		Tokens:    tm,
		Workflows: wfStore,
	})
	return handler, tok
}

func TestWorkflowHTTPFlow(t *testing.T) {
	store := newFakeWorkflowStore()
	handler, token := newWorkflowTestServer(t, store)

	// 1. Create Workflow
	createBody := map[string]any{
		"name":        "Test Flow",
		"description": "A sample automation",
		"triggerType": "manual",
		"nodes": []any{
			map[string]any{"id": "n1", "type": "manual", "name": "Start"},
			map[string]any{"id": "n2", "type": "code_transform", "name": "SetData", "data": map[string]any{
				"fields": map[string]any{"msg": "Hello {{ $json.user }}"},
			}},
		},
		"edges": []any{
			map[string]any{"id": "e1", "source": "n1", "target": "n2"},
		},
		"isActive": true,
	}
	b, _ := json.Marshal(createBody)
	req := httptest.NewRequest(http.MethodPost, "/api/workflows", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("create workflow failed: %d %s", rec.Code, rec.Body.String())
	}

	var created workflowDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.ID == "" || created.Name != "Test Flow" {
		t.Fatalf("unexpected created workflow: %+v", created)
	}

	// 2. List Workflows
	req = httptest.NewRequest(http.MethodGet, "/api/workflows", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list workflows failed: %d", rec.Code)
	}
	var listResp struct {
		Workflows []workflowDTO `json:"workflows"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
	if len(listResp.Workflows) != 1 {
		t.Fatalf("expected 1 workflow, got %d", len(listResp.Workflows))
	}

	// 3. Run Workflow
	runReqBody := map[string]any{
		"input": map[string]any{"user": "Bob"},
	}
	rb, _ := json.Marshal(runReqBody)
	req = httptest.NewRequest(http.MethodPost, "/api/workflows/"+created.ID+"/run", bytes.NewReader(rb))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("run workflow failed: %d %s", rec.Code, rec.Body.String())
	}

	var runResp struct {
		Run workflowRunDTO `json:"run"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &runResp)
	if runResp.Run.Status != "success" {
		t.Fatalf("expected run status success, got %s", runResp.Run.Status)
	}

	// 4. Create & List Credentials
	credReq := map[string]any{
		"name": "my_api_key",
		"type": "api_key",
		"data": map[string]string{"key": "super_secret_value"},
	}
	cb, _ := json.Marshal(credReq)
	req = httptest.NewRequest(http.MethodPost, "/api/workflow-credentials", bytes.NewReader(cb))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create cred failed: %d %s", rec.Code, rec.Body.String())
	}

	// Verify sensitive data is masked
	var credRes credentialDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &credRes)
	if credRes.Data["key"] != headerMask {
		t.Errorf("expected masked key, got %v", credRes.Data["key"])
	}

	// 5. Delete Workflow
	req = httptest.NewRequest(http.MethodDelete, "/api/workflows/"+created.ID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete workflow failed: %d", rec.Code)
	}
}

func TestPublicWebhookTrigger(t *testing.T) {
	store := newFakeWorkflowStore()
	slug := "test-webhook"
	secret := "hook-secret"
	wf := storage.Workflow{
		ID:            "wf-1",
		UserID:        "user-1",
		Name:          "Webhook Flow",
		TriggerType:   "webhook",
		WebhookSlug:   &slug,
		WebhookSecret: secret,
		IsActive:      true,
		Nodes: json.RawMessage(`[
			{"id":"w1","type":"webhook"},
			{"id":"r1","type":"webhook_response","data":{"statusCode":201,"body":{"received":"{{ $json.body.message }}"}}}
		]`),
		Edges: json.RawMessage(`[{"id":"e1","source":"w1","target":"r1"}]`),
	}
	_, _ = store.Create(context.Background(), wf)

	handler, _ := newWorkflowTestServer(t, store)

	// Call webhook without secret -> 401
	body := `{"message": "alert!"}`
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/"+slug, strings.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without secret, got %d", rec.Code)
	}

	// Call webhook with secret -> 201 custom response
	req = httptest.NewRequest(http.MethodPost, "/api/webhooks/"+slug, strings.NewReader(body))
	req.Header.Set("X-Webhook-Secret", secret)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d %s", rec.Code, rec.Body.String())
	}
	var res map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res["received"] != "alert!" {
		t.Errorf("expected received alert!, got %v", res["received"])
	}
}

func TestWorkflowToolApprovalGating(t *testing.T) {
	store := newFakeWorkflowStore()
	userID := "user-approvals"
	wf := storage.Workflow{
		ID:                  "wf-tool-approval",
		UserID:              userID,
		Name:                "Deploy App",
		TriggerType:         "manual",
		IsActive:            true,
		ExposeAsTool:        true,
		ToolName:            "deploy_prod",
		ToolDescription:     "Deploys to production",
		ToolRequireApproval: true,
		Nodes: json.RawMessage(`[
			{"id":"n1","type":"manual"},
			{"id":"n2","type":"code_transform","data":{"fields":{"status":"deployed"}}}
		]`),
		Edges: json.RawMessage(`[{"id":"e1","source":"n1","target":"n2"}]`),
	}
	_, _ = store.Create(context.Background(), wf)

	server := &Server{
		deps: ServerDeps{
			Workflows: store,
			Audits:    &fakeAuditStore{},
		},
	}

	tools, err := server.workflowTools(context.Background(), userID)
	if err != nil {
		t.Fatalf("workflowTools error: %v", err)
	}
	if len(tools) != 1 {
		t.Fatalf("expected 1 tool, got %d", len(tools))
	}

	// 1. Calling without approval must return Deferred approval
	ctx := context.Background()
	_, execErr := tools[0].Exec(ctx, chat.Deps{}, json.RawMessage(`{"input":"v1.0"}`))
	if execErr == nil {
		t.Fatal("expected Deferred approval error, got nil")
	}
	def, ok := execErr.(*tool.Deferred)
	if !ok || def.Kind != tool.DeferApproval {
		t.Fatalf("expected DeferApproval, got %T: %v", execErr, execErr)
	}

	// 2. Calling with approval set must succeed
	approvedCtx := tool.WithApprovedCall(ctx)
	res, approvedErr := tools[0].Exec(approvedCtx, chat.Deps{}, json.RawMessage(`{"input":"v1.0"}`))
	if approvedErr != nil {
		t.Fatalf("expected success with approval, got: %v", approvedErr)
	}
	if !strings.Contains(res.Text, "deployed") {
		t.Fatalf("expected deployed in output after approved run, got: %s", res.Text)
	}
}

// newWorkflowServerForScheduler returns the concrete *Server (NewServer only
// exposes an http.Handler) so tests can call scheduler internals directly.
func newWorkflowServerForScheduler(wfStore *fakeWorkflowStore) *Server {
	srv, _ := newServer(ServerDeps{
		Cfg:       config.Config{FrontendOrigin: "http://localhost:5173"},
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Workflows: wfStore,
	})
	return srv
}

// A client that hangs up mid-run must not leave the run `running`: the final
// state is persisted on a context detached from the request.
func TestWorkflowRunPersistsAfterClientDisconnect(t *testing.T) {
	store := newFakeWorkflowStore()
	handler, token := newWorkflowTestServer(t, store)
	createBody, _ := json.Marshal(map[string]any{
		"name": "Flow", "triggerType": "manual", "isActive": true,
		"nodes": []any{map[string]any{"id": "n1", "type": "manual", "name": "Start"}},
		"edges": []any{},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/workflows", bytes.NewReader(createBody))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var created workflowDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &created)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the client is already gone
	rb, _ := json.Marshal(map[string]any{"input": map[string]any{}})
	req = httptest.NewRequest(http.MethodPost, "/api/workflows/"+created.ID+"/run", bytes.NewReader(rb)).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	handler.ServeHTTP(httptest.NewRecorder(), req)

	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(store.runs))
	}
	for _, r := range store.runs {
		if r.Status == "running" {
			t.Fatalf("run left %q after client disconnect", r.Status)
		}
	}
}

func TestSweepStaleWorkflowRuns(t *testing.T) {
	store := newFakeWorkflowStore()
	old, _ := store.CreateRun(context.Background(), storage.WorkflowRun{UserID: "u", WorkflowID: "w", Status: "running"})
	fresh, _ := store.CreateRun(context.Background(), storage.WorkflowRun{UserID: "u", WorkflowID: "w", Status: "running"})
	store.mu.Lock()
	o := store.runs[old.ID]
	o.CreatedAt = time.Now().Add(-2 * time.Hour)
	store.runs[old.ID] = o
	store.mu.Unlock()

	s := newWorkflowServerForScheduler(store)
	s.sweepStaleWorkflowRuns(context.Background())

	if got, _ := store.GetRun(context.Background(), old.ID, "u"); got.Status != "failed" || got.Error == nil {
		t.Fatalf("stale run = %+v", got)
	}
	if got, _ := store.GetRun(context.Background(), fresh.ID, "u"); got.Status != "running" {
		t.Fatalf("fresh run was swept: %+v", got)
	}
}
