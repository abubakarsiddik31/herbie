package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth/authtest"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/mcp/mcptest"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/workflow"
	"github.com/abubakarsiddik31/golem/tool"
)

type mcpHarness struct {
	srv   *Server
	h     http.Handler
	token string
	store *fakeMCPServerStore
}

func newMCPHarness(t *testing.T, allowPrivate bool) *mcpHarness {
	t.Helper()
	secret := "0123456789abcdef0123456789abcdef"
	tm, err := auth.NewTokenMaker(secret)
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := tm.Issue("test-user-id", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	store := newFakeMCPServerStore()
	srv, h := NewServerWithRunner(ServerDeps{
		Cfg:        config.Config{JWTSecret: secret, FrontendOrigin: "http://localhost:5173", ToolAllowPrivateHosts: allowPrivate},
		Log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:       authtest.NewService(secret),
		Tokens:     tm,
		MCPServers: store,
	})
	return &mcpHarness{srv: srv, h: h, token: tok, store: store}
}

func (m *mcpHarness) do(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader([]byte(body)))
	req.Header.Set("Authorization", "Bearer "+m.token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	m.h.ServeHTTP(rec, req)
	return rec
}

func (m *mcpHarness) add(t *testing.T, name, url string, headers map[string]string) storage.MCPServer {
	t.Helper()
	hb, _ := json.Marshal(headers)
	rec, err := m.store.Create(context.Background(), storage.MCPServer{
		UserID: "test-user-id", Name: name, URL: url, Transport: "http", Enabled: true, Headers: hb})
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestMCPDiscoverResourcesPrompts(t *testing.T) {
	fake := mcptest.New(t)
	m := newMCPHarness(t, true)
	rec := m.add(t, "notes", fake.URL, nil)

	r := m.do(t, http.MethodGet, "/api/mcp/servers/"+rec.ID+"/discover", "")
	if r.Code != http.StatusOK {
		t.Fatalf("discover = %d %s", r.Code, r.Body)
	}
	var d struct {
		Discovery struct {
			Tools     []struct{ Name string } `json:"tools"`
			Resources []struct{ URI string }  `json:"resources"`
			Prompts   []struct{ Name string } `json:"prompts"`
		} `json:"discovery"`
	}
	_ = json.Unmarshal(r.Body.Bytes(), &d)
	if len(d.Discovery.Tools) != 6 || len(d.Discovery.Resources) != 1 || len(d.Discovery.Prompts) != 1 {
		t.Fatalf("discovery = %s", r.Body)
	}

	r = m.do(t, http.MethodPost, "/api/mcp/servers/"+rec.ID+"/resources/read", `{"uri":"note://a"}`)
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "hello from note a") {
		t.Fatalf("resource read = %d %s", r.Code, r.Body)
	}
	r = m.do(t, http.MethodPost, "/api/mcp/servers/"+rec.ID+"/resources/read", `{}`)
	if r.Code != http.StatusBadRequest {
		t.Fatalf("empty uri = %d", r.Code)
	}
	r = m.do(t, http.MethodPost, "/api/mcp/servers/"+rec.ID+"/prompts/get", `{"name":"summarize","arguments":{"note":"A"}}`)
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "Please summarize A") {
		t.Fatalf("prompt get = %d %s", r.Code, r.Body)
	}

	// The test-connection endpoint reports annotations and capabilities too.
	r = m.do(t, http.MethodPost, "/api/mcp/servers/test", `{"url":"`+fake.URL+`"}`)
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"readOnlyHint":true`) || !strings.Contains(r.Body.String(), "note://a") {
		t.Fatalf("test endpoint = %d %s", r.Code, r.Body)
	}
}

func TestMCPDiscoverIsScopedToOwner(t *testing.T) {
	m := newMCPHarness(t, true)
	hb, _ := json.Marshal(map[string]string{})
	other, _ := m.store.Create(context.Background(), storage.MCPServer{UserID: "someone-else", Name: "x", URL: "http://example.com", Transport: "http", Enabled: true, Headers: hb})
	if r := m.do(t, http.MethodGet, "/api/mcp/servers/"+other.ID+"/discover", ""); r.Code != http.StatusNotFound {
		t.Fatalf("foreign server = %d, want 404", r.Code)
	}
}

func TestMCPDiscoverAuthRequired(t *testing.T) {
	fake := mcptest.New(t)
	fake.Token = "good"
	m := newMCPHarness(t, true)
	rec := m.add(t, "secured", fake.URL, map[string]string{"Authorization": "Bearer stale"})

	r := m.do(t, http.MethodGet, "/api/mcp/servers/"+rec.ID+"/discover", "")
	if r.Code != http.StatusBadGateway || !strings.Contains(r.Body.String(), `"auth_required"`) ||
		!strings.Contains(r.Body.String(), "mcp:read mcp:write") {
		t.Fatalf("auth challenge = %d %s", r.Code, r.Body)
	}

	// The user rotates the token; the next discover succeeds.
	rec.Headers, _ = json.Marshal(map[string]string{"Authorization": "Bearer good"})
	_, _ = m.store.Update(context.Background(), rec)
	if r := m.do(t, http.MethodGet, "/api/mcp/servers/"+rec.ID+"/discover", ""); r.Code != http.StatusOK {
		t.Fatalf("after re-auth = %d %s", r.Code, r.Body)
	}
}

// SSRF protections must hold for every new route and for the client's dialer.
func TestMCPSSRFProtectionsIntact(t *testing.T) {
	fake := mcptest.New(t) // listens on 127.0.0.1
	m := newMCPHarness(t, false)

	// Create/test endpoints refuse loopback, metadata and non-http URLs.
	for _, u := range []string{fake.URL, "http://169.254.169.254/latest", "http://localhost:3000/mcp", "file:///etc/passwd", "ftp://example.com"} {
		if r := m.do(t, http.MethodPost, "/api/mcp/servers", `{"name":"n","url":"`+u+`"}`); r.Code != http.StatusBadRequest {
			t.Errorf("create %s = %d, want 400", u, r.Code)
		}
		if r := m.do(t, http.MethodPost, "/api/mcp/servers/test", `{"url":"`+u+`"}`); r.Code != http.StatusBadRequest {
			t.Errorf("test %s = %d, want 400", u, r.Code)
		}
	}

	// A record that predates the policy (stored with a private URL) is
	// re-validated when the new discovery routes use it.
	rec := m.add(t, "legacy-private", fake.URL, nil)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/discover", ""},
		{http.MethodPost, "/resources/read", `{"uri":"note://a"}`},
		{http.MethodPost, "/prompts/get", `{"name":"summarize"}`},
	} {
		r := m.do(t, c.method, "/api/mcp/servers/"+rec.ID+c.path, c.body)
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "invalid_url") {
			t.Errorf("%s = %d %s, want 400 invalid_url", c.path, r.Code, r.Body)
		}
	}
	if n := len(fake.Requests()); n != 0 {
		t.Fatalf("fake server saw %d requests, want none", n)
	}

	// Built-in catalog entries are not dialled at all.
	b := m.add(t, "builtin", "internal://mcp/github", nil)
	if r := m.do(t, http.MethodGet, "/api/mcp/servers/"+b.ID+"/discover", ""); r.Code != http.StatusBadRequest {
		t.Fatalf("builtin discover = %d", r.Code)
	}

	// Defence in depth: even if URL validation were bypassed (DNS rebind),
	// the SSRF-safe client refuses to dial a private address.
	safe := workflow.NewSafeHTTPClient(false, 3*time.Second)
	tools := m.srv.externalMCPTools(context.Background(), "test-user-id", rec, nil, safe)
	if len(tools) != 0 || len(fake.Requests()) != 0 {
		t.Fatalf("safe client reached a private host: tools=%d requests=%d", len(tools), len(fake.Requests()))
	}
}

func mcpToolByName(t *testing.T, tools []tool.Tool[chat.Deps], suffix string) tool.Tool[chat.Deps] {
	t.Helper()
	for _, tl := range tools {
		if strings.HasSuffix(tl.Name, suffix) {
			return tl
		}
	}
	t.Fatalf("tool %q not found", suffix)
	return tool.Tool[chat.Deps]{}
}

func TestMCPChatToolsApprovalProgressElicitationAuth(t *testing.T) {
	fake := mcptest.New(t)
	fake.Modern = true
	m := newMCPHarness(t, true)
	rec := m.add(t, "notes", fake.URL, nil)
	safe := workflow.NewSafeHTTPClient(true, 10*time.Second)
	tools := m.srv.externalMCPTools(context.Background(), "test-user-id", rec, nil, safe)
	if len(tools) != 6 {
		t.Fatalf("got %d tools", len(tools))
	}
	exec := func(ctx context.Context, name string) (tool.Result, error) {
		return mcpToolByName(t, tools, name).Exec(ctx, chat.Deps{}, json.RawMessage(`{}`))
	}

	// Destructive tool defers with annotation info; nothing reaches the server.
	_, err := exec(context.Background(), "delete_note")
	def, ok := err.(*tool.Deferred)
	if !ok || def.Kind != tool.DeferApproval || !strings.Contains(def.Reason, "destructive") || !strings.Contains(def.Reason, "delete_note") {
		t.Fatalf("delete_note err = %#v", err)
	}
	if fake.Count("tools/call") != 0 {
		t.Fatal("destructive tool executed before approval")
	}
	// Once approved it runs.
	if res, err := exec(tool.WithApprovedCall(context.Background()), "delete_note"); err != nil || res.Text != "ran delete_note" {
		t.Fatalf("approved delete_note = %+v, %v", res, err)
	}
	// Read-only, non-destructive-write and unannotated tools are not gated.
	for _, n := range []string{"read_note", "append_note", "plain"} {
		if res, err := exec(context.Background(), n); err != nil || res.Text != "ran "+n {
			t.Fatalf("%s = %+v, %v", n, res, err)
		}
	}

	// Progress notifications reach the run's progress callback.
	var got []chat.ToolProgress
	ctx := chat.WithToolProgress(context.Background(), func(p chat.ToolProgress) { got = append(got, p) })
	if res, err := exec(ctx, "slow"); err != nil || res.Text != "done" {
		t.Fatalf("slow = %+v, %v", res, err)
	}
	if len(got) != 2 || got[0].Message != "fetching" || got[1].Total != 3 || !strings.HasSuffix(got[0].Tool, "slow") {
		t.Fatalf("progress = %+v", got)
	}

	// Elicitation in a chat run is declined and the model is told so.
	res, err := exec(context.Background(), "ask")
	if err != nil || !strings.Contains(res.Text, "elicitation decline") || !strings.Contains(res.Text, "Which note?") {
		t.Fatalf("ask = %+v, %v", res, err)
	}

	// Token expiry mid-session: the model gets actionable guidance.
	fake.SetToken("rotated")
	res, err = exec(context.Background(), "read_note")
	if err != nil || !strings.Contains(res.Text, "rejected the credentials") || !strings.Contains(res.Text, "mcp:read mcp:write") {
		t.Fatalf("expired token = %+v, %v", res, err)
	}
}
