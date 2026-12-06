package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth/authtest"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/workflowtemplates"
)

type workflowTemplateEnv struct {
	h      http.Handler
	store  *fakeWorkflowStore
	tokenA string
	tokenB string
}

func newWorkflowTemplateEnv(t *testing.T) *workflowTemplateEnv {
	t.Helper()
	secret := "0123456789abcdef0123456789abcdef"
	tm, err := auth.NewTokenMaker(secret)
	if err != nil {
		t.Fatal(err)
	}
	fakeUsers := authtest.NewFakeUsers()
	svc, err := auth.NewService(fakeUsers, authtest.NewFakeRefreshStore(), authtest.NewFakeOAuthStore(fakeUsers), secret)
	if err != nil {
		t.Fatal(err)
	}
	e := &workflowTemplateEnv{store: newFakeWorkflowStore()}
	_, e.h = newServer(ServerDeps{
		Cfg:       config.Config{FrontendOrigin: "http://localhost:5173"},
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:      svc,
		Tokens:    tm,
		Workflows: e.store,
		ModelKeys: chat.ProviderKeys{Gemini: "test"},
	})
	e.tokenA, _, _ = tm.IssueWithRole("u-1", "user", time.Now())
	e.tokenB, _, _ = tm.IssueWithRole("u-2", "user", time.Now())
	return e
}

type listWorkflowTemplatesResp struct {
	Templates []workflowTemplateDTO `json:"templates"`
	Count     int                   `json:"count"`
}

type instantiateWorkflowResp struct {
	Created  bool        `json:"created"`
	Workflow workflowDTO `json:"workflow"`
}

func decodeInstantiateWorkflow(t *testing.T, rec *httptest.ResponseRecorder) instantiateWorkflowResp {
	t.Helper()
	var out instantiateWorkflowResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return out
}

func TestWorkflowTemplatesRequireAuth(t *testing.T) {
	e := newWorkflowTemplateEnv(t)
	for _, ep := range []struct{ method, path string }{
		{http.MethodGet, "/api/workflow-templates"},
		{http.MethodPost, "/api/workflow-templates/weather-agent-tool/instantiate"},
	} {
		if rec := doJSON(e.h, ep.method, ep.path, "", map[string]any{}); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s unauthenticated = %d", ep.method, ep.path, rec.Code)
		}
	}
	if len(e.store.workflows) != 0 {
		t.Fatalf("a refused call created state: %d workflows", len(e.store.workflows))
	}
}

func TestListWorkflowTemplates(t *testing.T) {
	e := newWorkflowTemplateEnv(t)
	rec := doJSON(e.h, http.MethodGet, "/api/workflow-templates", e.tokenA, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	var out listWorkflowTemplatesResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Count != len(workflowtemplates.All()) || out.Count < 6 || len(out.Templates) != out.Count {
		t.Fatalf("count %d / %d templates", out.Count, len(workflowtemplates.All()))
	}
	byID := map[string]workflowTemplateDTO{}
	for _, tpl := range out.Templates {
		byID[tpl.ID] = tpl
		if tpl.Workflow != nil {
			t.Fatalf("%s: fresh user must have no workflow", tpl.ID)
		}
		if len(tpl.Nodes) == 0 {
			t.Fatalf("%s: missing nodes", tpl.ID)
		}
	}
	// github-issue-triage references slack/discord credentials and a model.
	needs := byID["github-issue-triage"].Needs
	found := map[string]workflowTemplateNeedDTO{}
	for _, n := range needs {
		found[n.Label] = n
	}
	slack, ok := found["Slack credential"]
	if !ok || slack.Available || slack.Needs == "" {
		t.Fatalf("slack need = %+v (all: %+v)", slack, needs)
	}

	// Once the credential exists, the need flips to available.
	if _, err := e.store.CreateCredential(context.Background(), storage.WorkflowCredential{
		UserID: "u-1", Name: "slack", Type: "api_key",
	}); err != nil {
		t.Fatal(err)
	}
	rec = doJSON(e.h, http.MethodGet, "/api/workflow-templates", e.tokenA, nil)
	var out2 listWorkflowTemplatesResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out2); err != nil {
		t.Fatal(err)
	}
	for _, tpl := range out2.Templates {
		if tpl.ID != "github-issue-triage" {
			continue
		}
		for _, n := range tpl.Needs {
			if n.Label == "Slack credential" && !n.Available {
				t.Fatalf("slack need should be available after adding the credential: %+v", n)
			}
		}
	}
}

func TestInstantiateWorkflowTemplate(t *testing.T) {
	e := newWorkflowTemplateEnv(t)
	rec := doJSON(e.h, http.MethodPost, "/api/workflow-templates/weather-agent-tool/instantiate", e.tokenA, map[string]any{})
	if rec.Code != http.StatusCreated {
		t.Fatalf("instantiate: %d %s", rec.Code, rec.Body.String())
	}
	out := decodeInstantiateWorkflow(t, rec)
	if !out.Created {
		t.Fatalf("first instantiate must create: %+v", out)
	}
	wf := out.Workflow
	if wf.TemplateID != "weather-agent-tool" || wf.IsActive || !wf.ExposeAsTool || wf.ToolName != "get_city_weather" {
		t.Fatalf("workflow = %+v", wf)
	}
	tpl, _ := workflowtemplates.Get("weather-agent-tool")
	var nodes []map[string]any
	if err := json.Unmarshal(wf.Nodes, &nodes); err != nil || len(nodes) != len(tpl.Nodes) {
		t.Fatalf("nodes = %s (err %v), want %d nodes", wf.Nodes, err, len(tpl.Nodes))
	}

	// Idempotent: re-instantiating returns the same inactive workflow.
	rec = doJSON(e.h, http.MethodPost, "/api/workflow-templates/weather-agent-tool/instantiate", e.tokenA, map[string]any{})
	if rec.Code != http.StatusOK {
		t.Fatalf("re-instantiate: %d %s", rec.Code, rec.Body.String())
	}
	again := decodeInstantiateWorkflow(t, rec)
	if again.Created || again.Workflow.ID != wf.ID {
		t.Fatalf("re-instantiate = %+v, want created=false same id", again)
	}

	// A second user gets their own workflow from the same template.
	rec = doJSON(e.h, http.MethodPost, "/api/workflow-templates/weather-agent-tool/instantiate", e.tokenB, map[string]any{})
	if rec.Code != http.StatusCreated {
		t.Fatalf("other user instantiate: %d %s", rec.Code, rec.Body.String())
	}
	other := decodeInstantiateWorkflow(t, rec)
	if other.Workflow.ID == wf.ID {
		t.Fatal("second user must get a distinct workflow")
	}

	// The list now points user A at their workflow.
	rec = doJSON(e.h, http.MethodGet, "/api/workflow-templates", e.tokenA, nil)
	var list listWorkflowTemplatesResp
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	for _, tplDTO := range list.Templates {
		if tplDTO.ID == "weather-agent-tool" {
			if tplDTO.Workflow == nil || tplDTO.Workflow.ID != wf.ID {
				t.Fatalf("list ref = %+v, want workflow %s", tplDTO.Workflow, wf.ID)
			}
		}
	}
}

func TestInstantiateWebhookWorkflowTemplate(t *testing.T) {
	e := newWorkflowTemplateEnv(t)
	rec := doJSON(e.h, http.MethodPost, "/api/workflow-templates/github-issue-triage/instantiate", e.tokenA, map[string]any{"name": "My triage"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("instantiate: %d %s", rec.Code, rec.Body.String())
	}
	wf := decodeInstantiateWorkflow(t, rec).Workflow
	if wf.Name != "My triage" || wf.TriggerType != "webhook" || wf.IsActive {
		t.Fatalf("workflow = %+v", wf)
	}
	if wf.WebhookSlug == nil || *wf.WebhookSlug == "" || wf.WebhookSecret == "" {
		t.Fatalf("webhook credentials must be provisioned fresh: %+v", wf)
	}
	// Template node secrets never carry over.
	var nodes []struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(wf.Nodes, &nodes); err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		if _, ok := n.Data["secret"]; ok {
			t.Fatalf("template secret leaked into workflow node: %+v", n.Data)
		}
	}
}

func TestInstantiateUnknownWorkflowTemplate(t *testing.T) {
	e := newWorkflowTemplateEnv(t)
	rec := doJSON(e.h, http.MethodPost, "/api/workflow-templates/nope/instantiate", e.tokenA, map[string]any{})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown template = %d %s", rec.Code, rec.Body.String())
	}
}
