package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth/authtest"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/vault"
)

type fakeProviderSettings struct {
	mu   sync.Mutex
	rows map[string]storage.ProviderSetting
}

func (f *fakeProviderSettings) List(context.Context) ([]storage.ProviderSetting, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []storage.ProviderSetting
	for _, r := range f.rows {
		out = append(out, r)
	}
	return out, nil
}

func (f *fakeProviderSettings) row(p string) storage.ProviderSetting {
	r, ok := f.rows[p]
	if !ok {
		r = storage.ProviderSetting{Provider: p, Enabled: true}
	}
	r.UpdatedAt = time.Now()
	return r
}

func (f *fakeProviderSettings) SetEnabled(_ context.Context, p string, enabled bool, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.row(p)
	r.Enabled = enabled
	f.rows[p] = r
	return nil
}

func (f *fakeProviderSettings) SetKey(_ context.Context, p string, enc []byte, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.row(p)
	r.Encrypted = enc
	f.rows[p] = r
	return nil
}

func (f *fakeProviderSettings) ClearKey(_ context.Context, p string, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.rows[p]
	if !ok || len(r.Encrypted) == 0 {
		return storage.ErrNotFound
	}
	r.Encrypted = nil
	f.rows[p] = r
	return nil
}

type fakeAppSettings struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (f *fakeAppSettings) Get(_ context.Context, k string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.m[k]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return v, nil
}

func (f *fakeAppSettings) Set(_ context.Context, k string, v []byte, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.m[k] = v
	return nil
}

type cpEnv struct {
	srv      *Server
	h        http.Handler
	admin    string
	user     string
	settings *fakeProviderSettings
	app      *fakeAppSettings
	audits   *fakeAuditStore
	registry *chat.ModelRegistry
}

func newCPEnv(t *testing.T, envKeys chat.ProviderKeys, budgetCfg config.BudgetConfig) *cpEnv {
	t.Helper()
	secret := "0123456789abcdef0123456789abcdef"
	tm, err := auth.NewTokenMaker(secret)
	if err != nil {
		t.Fatal(err)
	}
	fu := authtest.NewFakeUsers()
	svc, err := auth.NewService(fu, authtest.NewFakeRefreshStore(), authtest.NewFakeOAuthStore(fu), secret)
	if err != nil {
		t.Fatal(err)
	}
	e := &cpEnv{
		settings: &fakeProviderSettings{rows: map[string]storage.ProviderSetting{}},
		app:      &fakeAppSettings{m: map[string][]byte{}},
		audits:   &fakeAuditStore{},
	}
	e.registry = chat.NewModelRegistry(envKeys)
	agent, err := chat.New(e.registry, golem.UsageLimit{Requests: 5, TotalTokens: 1000}, chat.ToolEnv{})
	if err != nil {
		t.Fatal(err)
	}
	e.srv, e.h = newServer(ServerDeps{
		Cfg:    config.Config{FrontendOrigin: "http://localhost:5173", Budget: budgetCfg},
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:   svc,
		Tokens: tm,
		Users: &fakeAdminUsersStore{users: []auth.UserRecord{
			{ID: "admin-1", Role: "admin"}, {ID: "u-1", Role: "user"},
		}},
		Audits: e.audits, Vault: vault.New("cp-test-master"),
		ModelKeys: envKeys, Agent: agent,
		ProviderSettings: e.settings, AppSettings: e.app, Usage: newFakeUsage(),
	})
	e.admin, _, _ = tm.IssueWithRole("admin-1", "admin", time.Now())
	e.user, _, _ = tm.IssueWithRole("u-1", "user", time.Now())
	return e
}

func (e *cpEnv) call(token, method, path string, body any) (int, string) {
	rec := doJSON(e.h, method, path, token, body)
	return rec.Code, rec.Body.String()
}

func TestAdminControlPlaneRequiresAdmin(t *testing.T) {
	e := newCPEnv(t, chat.ProviderKeys{}, config.BudgetConfig{})
	for _, ep := range []struct{ method, path string }{
		{"GET", "/api/admin/providers"},
		{"PUT", "/api/admin/providers/openai"},
		{"DELETE", "/api/admin/providers/openai/key"},
		{"GET", "/api/admin/quotas"},
		{"PUT", "/api/admin/quotas"},
		{"GET", "/api/admin/users/u-1/usage"},
	} {
		if code, _ := e.call("", ep.method, ep.path, map[string]any{}); code != http.StatusUnauthorized {
			t.Errorf("%s %s anonymous = %d", ep.method, ep.path, code)
		}
		if code, _ := e.call(e.user, ep.method, ep.path, map[string]any{}); code != http.StatusForbidden {
			t.Errorf("%s %s as user = %d", ep.method, ep.path, code)
		}
	}
}

func TestAdminProviderKeyStoredEncryptedAndNeverReturned(t *testing.T) {
	const secret = "sk-admin-secret-1234567890"
	e := newCPEnv(t, chat.ProviderKeys{}, config.BudgetConfig{})

	code, body := e.call(e.admin, "GET", "/api/admin/providers", nil)
	if code != 200 || strings.Contains(body, `"available":true`) {
		t.Fatalf("initial list = %d %s", code, body)
	}
	if chat.HasProvider(e.srv.modelKeys(), "openai") {
		t.Fatal("openai should start unconfigured")
	}

	code, body = e.call(e.admin, "PUT", "/api/admin/providers/openai", map[string]any{"apiKey": secret})
	if code != 200 || strings.Contains(body, secret) {
		t.Fatalf("set key = %d %s", code, body)
	}
	var view adminProviderDTO
	_ = json.Unmarshal([]byte(body), &view)
	if view.KeySource != "admin" || !view.Available || !view.Enabled {
		t.Fatalf("view = %+v", view)
	}
	if e.srv.modelKeys().OpenAI != secret {
		t.Fatal("effective key not applied at runtime")
	}
	stored := e.settings.rows["openai"].Encrypted
	if len(stored) == 0 || strings.Contains(string(stored), secret) {
		t.Fatalf("key not encrypted at rest: %s", stored)
	}
	if _, body = e.call(e.admin, "GET", "/api/admin/providers", nil); strings.Contains(body, secret) {
		t.Fatalf("secret leaked in list: %s", body)
	}
	if _, body = e.call(e.user, "GET", "/api/models", nil); strings.Contains(body, secret) {
		t.Fatalf("secret leaked in models: %s", body)
	}

	code, body = e.call(e.admin, "PUT", "/api/admin/providers/openai", map[string]any{"enabled": false})
	if code != 200 {
		t.Fatalf("disable = %d %s", code, body)
	}
	if e.srv.modelKeys().OpenAI != "" {
		t.Fatal("disabled provider must lose its key at runtime")
	}
	_ = json.Unmarshal([]byte(body), &view)
	if view.Enabled || view.Available || view.KeySource != "admin" {
		t.Fatalf("disabled view = %+v", view)
	}

	e.call(e.admin, "PUT", "/api/admin/providers/openai", map[string]any{"enabled": true})
	code, body = e.call(e.admin, "DELETE", "/api/admin/providers/openai/key", nil)
	if code != 200 {
		t.Fatalf("clear = %d %s", code, body)
	}
	if e.srv.modelKeys().OpenAI != "" {
		t.Fatal("cleared key must fall back to env (empty)")
	}
	if code, _ = e.call(e.admin, "DELETE", "/api/admin/providers/openai/key", nil); code != http.StatusNotFound {
		t.Fatalf("second clear = %d", code)
	}
}

func TestAdminProviderEnvFallbackAndDisable(t *testing.T) {
	e := newCPEnv(t, chat.ProviderKeys{Gemini: "env-gemini"}, config.BudgetConfig{})
	_, body := e.call(e.admin, "GET", "/api/admin/providers", nil)
	var out struct {
		Providers []adminProviderDTO `json:"providers"`
	}
	_ = json.Unmarshal([]byte(body), &out)
	got := map[string]adminProviderDTO{}
	for _, p := range out.Providers {
		got[p.Provider] = p
	}
	if got["gemini"].KeySource != "env" || !got["gemini"].Available || got["openai"].KeySource != "none" {
		t.Fatalf("providers = %+v", got)
	}
	if strings.Contains(body, "env-gemini") {
		t.Fatal("env key leaked")
	}
	e.call(e.admin, "PUT", "/api/admin/providers/gemini", map[string]any{"enabled": false})
	if e.srv.modelKeys().Gemini != "" || len(chat.Available(e.srv.modelKeys())) != 0 {
		t.Fatal("disabling must hide the provider's models")
	}
	if _, err := e.registry.Resolve(chat.RunSpec{Model: "gemini-3.5-flash"}); err == nil {
		t.Fatal("registry must stop resolving a disabled provider")
	}
}

func TestAdminProviderValidation(t *testing.T) {
	e := newCPEnv(t, chat.ProviderKeys{}, config.BudgetConfig{})
	for _, tc := range []struct {
		path string
		body map[string]any
		want int
	}{
		{"/api/admin/providers/bogus", map[string]any{"enabled": true}, 400},
		{"/api/admin/providers/openai", map[string]any{}, 400},
		{"/api/admin/providers/openai", map[string]any{"apiKey": "   "}, 400},
		{"/api/admin/providers/openai", map[string]any{"apiKey": strings.Repeat("k", 600)}, 400},
	} {
		if code, _ := e.call(e.admin, "PUT", tc.path, tc.body); code != tc.want {
			t.Errorf("%s %v = %d, want %d", tc.path, tc.body, code, tc.want)
		}
	}
	if code, _ := e.call(e.admin, "DELETE", "/api/admin/providers/bogus/key", nil); code != 400 {
		t.Errorf("bogus clear = %d", code)
	}
}

func TestAdminProviderChangesAudited(t *testing.T) {
	const secret = "sk-audit-secret-xyz"
	e := newCPEnv(t, chat.ProviderKeys{}, config.BudgetConfig{})
	e.call(e.admin, "PUT", "/api/admin/providers/openai", map[string]any{"apiKey": secret})
	for _, row := range e.audits.audits {
		if strings.Contains(row.InputSummary, secret) || strings.Contains(row.OutputSummary, secret) {
			t.Fatalf("secret reached audit: %+v", row)
		}
	}
	found := false
	for _, row := range e.audits.audits {
		if row.ToolName == "providers" && row.Action == "update" && strings.Contains(row.InputSummary, "provider=openai") && strings.Contains(row.InputSummary, "apiKey") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no provider update audit row: %+v", e.audits.audits)
	}
}

func TestAdminQuotasDefaultsOverrideEnvAndUserOverrideWins(t *testing.T) {
	e := newCPEnv(t, chat.ProviderKeys{}, config.BudgetConfig{DailyTokens: 1000, MonthlyTokens: 5000})
	code, body := e.call(e.admin, "GET", "/api/admin/quotas", nil)
	var q adminQuotasDTO
	_ = json.Unmarshal([]byte(body), &q)
	if code != 200 || q.Effective.DailyTokens != 1000 || q.Defaults.DailyTokens != nil {
		t.Fatalf("initial = %d %s", code, body)
	}

	code, body = e.call(e.admin, "PUT", "/api/admin/quotas", map[string]any{"dailyTokens": 250, "monthlyTokens": 0, "dailyUsd": 1.5})
	_ = json.Unmarshal([]byte(body), &q)
	if code != 200 || q.Effective.DailyTokens != 250 || q.Effective.MonthlyTokens != 0 || q.Effective.DailyUsd != 1.5 ||
		q.Environment.DailyTokens != 1000 || q.Environment.MonthlyTokens != 5000 {
		t.Fatalf("after put = %d %s", code, body)
	}
	if got := e.srv.defaultLimits(); got.DailyTokens != 250 || got.MonthlyMicroUSD != 0 || got.DailyMicroUSD != 1_500_000 {
		t.Fatalf("runtime defaults = %+v", got)
	}

	if code, _ = e.call(e.admin, "PUT", "/api/admin/quotas", map[string]any{"dailyTokens": -1}); code != 400 {
		t.Fatalf("negative = %d", code)
	}
	if code, _ = e.call(e.admin, "PUT", "/api/admin/quotas", map[string]any{}); code != 200 {
		t.Fatalf("clear = %d", code)
	}
	if got := e.srv.defaultLimits(); got.DailyTokens != 1000 || got.MonthlyTokens != 5000 {
		t.Fatalf("cleared defaults must fall back to env: %+v", got)
	}
}

func TestAdminQuotasLoadedAtBoot(t *testing.T) {
	app := &fakeAppSettings{m: map[string][]byte{budgetDefaultsKey: []byte(`{"dailyTokens":77}`)}}
	s, _ := newServer(ServerDeps{Cfg: config.Config{}, AppSettings: app})
	if got := s.defaultLimits(); got.DailyTokens != 77 {
		t.Fatalf("boot defaults = %+v", got)
	}
}

func TestAdminUserUsage(t *testing.T) {
	e := newCPEnv(t, chat.ProviderKeys{}, config.BudgetConfig{})
	code, body := e.call(e.admin, "GET", "/api/admin/users/u-1/usage?days=7", nil)
	if code != 200 || !strings.Contains(body, `"totals"`) {
		t.Fatalf("usage = %d %s", code, body)
	}
}
