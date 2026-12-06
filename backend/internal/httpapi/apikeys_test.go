package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth/authtest"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

// fakeAPIKeys mirrors the storage contract: atomic-ish cap under one mutex,
// soft revoke, conditional touch counting.
type fakeAPIKeys struct {
	mu         sync.Mutex
	rows       map[string]storage.APIKey
	touchCount int
}

func newFakeAPIKeys() *fakeAPIKeys {
	return &fakeAPIKeys{rows: map[string]storage.APIKey{}}
}

var _ APIKeyStore = (*fakeAPIKeys)(nil)

func (f *fakeAPIKeys) Create(_ context.Context, key storage.APIKey, maxActive int) (storage.APIKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	if maxActive > 0 {
		active := 0
		for _, k := range f.rows {
			if k.UserID == key.UserID && k.Active(now) {
				active++
			}
		}
		if active >= maxActive {
			return storage.APIKey{}, storage.ErrConflict
		}
	}
	for _, k := range f.rows {
		if k.KeyHash == key.KeyHash {
			return storage.APIKey{}, storage.ErrDuplicate
		}
	}
	if key.ID == "" {
		key.ID = uuid.NewString()
	}
	key.CreatedAt = now
	key.Scopes = append([]string(nil), key.Scopes...)
	f.rows[key.ID] = key
	return key, nil
}

func (f *fakeAPIKeys) GetByHash(_ context.Context, hash string) (storage.APIKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range f.rows {
		if k.KeyHash == hash {
			return k, nil
		}
	}
	return storage.APIKey{}, storage.ErrNotFound
}

func (f *fakeAPIKeys) ListByUser(_ context.Context, userID string) ([]storage.APIKey, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []storage.APIKey
	for _, k := range f.rows {
		if k.UserID == userID {
			out = append(out, k)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

func (f *fakeAPIKeys) Revoke(_ context.Context, userID, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k, ok := f.rows[id]
	if !ok || k.UserID != userID || k.RevokedAt != nil {
		return false, nil
	}
	now := time.Now()
	k.RevokedAt = &now
	f.rows[id] = k
	return true, nil
}

func (f *fakeAPIKeys) TouchUsed(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.touchCount++
	k, ok := f.rows[id]
	if !ok {
		return nil
	}
	now := time.Now()
	k.LastUsedAt = &now
	f.rows[id] = k
	return nil
}

func (f *fakeAPIKeys) touches() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.touchCount
}

// seed inserts a key directly (for middleware tests).
func (f *fakeAPIKeys) seed(t *testing.T, secret string, mutate func(*storage.APIKey)) storage.APIKey {
	t.Helper()
	k := storage.APIKey{
		UserID: "u-1", Name: "seed", Prefix: "testprefix",
		KeyHash: hashAPIKeySecret(secret),
		Scopes:  []string{ScopeModelsRead},
	}
	if mutate != nil {
		mutate(&k)
	}
	created, err := f.Create(context.Background(), k, 0)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

type apiKeyEnv struct {
	h       http.Handler
	srv     *Server
	store   *fakeAPIKeys
	budgets *fakeBudgets
	tokenA  string
	tokenB  string
	now     time.Time
}

func newAPIKeyEnv(t *testing.T, enabled bool, maxKeys int) *apiKeyEnv {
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
	e := &apiKeyEnv{store: newFakeAPIKeys(), budgets: newFakeBudgets(), now: time.Now()}
	e.srv, e.h = newServer(ServerDeps{
		Cfg: config.Config{
			FrontendOrigin:      "http://localhost:5173",
			PublicAPIEnabled:    enabled,
			MaxAPIKeysPerUser:   maxKeys,
			AuthRateLimitWindow: time.Minute,
			AuthRateLimitMax:    1000,
		},
		Log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:    svc,
		Tokens:  tm,
		APIKeys: e.store,
		Budgets: e.budgets,
		Now:     func() time.Time { return e.now },
	})
	e.tokenA, _, _ = tm.IssueWithRole("u-1", "user", time.Now())
	e.tokenB, _, _ = tm.IssueWithRole("u-2", "user", time.Now())
	return e
}

type createKeyResp struct {
	apiKeyDTO
	Key string `json:"key"`
}

func decodeCreateKey(t *testing.T, rec *httptest.ResponseRecorder) createKeyResp {
	t.Helper()
	var out createKeyResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return out
}

func (e *apiKeyEnv) createViaAPI(t *testing.T, token string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return doJSON(e.h, http.MethodPost, "/api/api-keys", token, body)
}

func TestAPIKeyManagementRequiresJWT(t *testing.T) {
	e := newAPIKeyEnv(t, true, 20)
	for _, ep := range []struct{ method, path string }{
		{http.MethodGet, "/api/api-keys"},
		{http.MethodPost, "/api/api-keys"},
		{http.MethodDelete, "/api/api-keys/" + uuid.NewString()},
	} {
		if rec := doJSON(e.h, ep.method, ep.path, "", map[string]any{}); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s unauthenticated = %d, want 401", ep.method, ep.path, rec.Code)
		}
	}
	if len(e.store.rows) != 0 {
		t.Fatalf("unauthenticated calls created keys: %d", len(e.store.rows))
	}
}

func TestCreateAndListAPIKeys(t *testing.T) {
	e := newAPIKeyEnv(t, true, 20)
	rec := e.createViaAPI(t, e.tokenA, map[string]any{
		"name":   "CI key",
		"scopes": []string{ScopeChatCompletionsCreate, ScopeModelsRead, ScopeModelsRead},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("create must be no-store, got %q", rec.Header().Get("Cache-Control"))
	}
	out := decodeCreateKey(t, rec)
	if !strings.HasPrefix(out.Key, "hbk_"+out.Prefix+"_") {
		t.Fatalf("secret %q does not embed prefix %q", out.Key, out.Prefix)
	}
	if len(out.Scopes) != 2 || out.Scopes[0] != ScopeModelsRead || out.Scopes[1] != ScopeChatCompletionsCreate {
		t.Fatalf("scopes not canonicalized: %v", out.Scopes)
	}
	if out.ID == "" || out.CreatedAt == "" || out.RevokedAt != nil {
		t.Fatalf("create response = %+v", out)
	}
	hash := hashAPIKeySecret(out.Key)
	if strings.Contains(rec.Body.String(), hash) {
		t.Fatal("create response leaked the key hash")
	}

	rec = doJSON(e.h, http.MethodGet, "/api/api-keys", e.tokenA, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, out.Key) || strings.Contains(body, hash) || strings.Contains(body, "keyHash") {
		t.Fatalf("list leaked secret material: %s", body)
	}
	var list struct {
		Enabled bool        `json:"enabled"`
		Keys    []apiKeyDTO `json:"keys"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || !list.Enabled || len(list.Keys) != 1 {
		t.Fatalf("list = %+v err=%v", list, err)
	}
	// Other user sees nothing.
	rec = doJSON(e.h, http.MethodGet, "/api/api-keys", e.tokenB, nil)
	var listB struct {
		Keys []apiKeyDTO `json:"keys"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &listB)
	if len(listB.Keys) != 0 {
		t.Fatalf("other user saw keys: %+v", listB.Keys)
	}
}

func TestCreateAPIKeyValidation(t *testing.T) {
	e := newAPIKeyEnv(t, true, 20)
	cases := []map[string]any{
		{"name": "", "scopes": []string{ScopeModelsRead}},
		{"name": "x", "scopes": []string{}},
		{"name": "x", "scopes": []string{"admin:all"}},
		{"name": "x", "scopes": []string{ScopeModelsRead}, "expiresAt": "not-a-time"},
		{"name": "x", "scopes": []string{ScopeModelsRead}, "expiresAt": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)},
		{"name": strings.Repeat("a", 65), "scopes": []string{ScopeModelsRead}},
	}
	for i, body := range cases {
		if rec := e.createViaAPI(t, e.tokenA, body); rec.Code != http.StatusBadRequest {
			t.Errorf("case %d: got %d %s, want 400", i, rec.Code, rec.Body.String())
		}
	}
	if len(e.store.rows) != 0 {
		t.Fatalf("invalid creates stored keys: %d", len(e.store.rows))
	}
}

func TestAPIKeyFlagOffSemantics(t *testing.T) {
	e := newAPIKeyEnv(t, false, 20)
	seeded := e.store.seed(t, "hbk_x_flagoff", nil)

	rec := doJSON(e.h, http.MethodGet, "/api/api-keys", e.tokenA, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("flag-off list: %d %s", rec.Code, rec.Body.String())
	}
	rec = e.createViaAPI(t, e.tokenA, map[string]any{"name": "x", "scopes": []string{ScopeModelsRead}})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "public_api_disabled") {
		t.Fatalf("flag-off create: %d %s", rec.Code, rec.Body.String())
	}
	// /v1 is 404-enveloped before any auth work.
	rec = doJSON(e.h, http.MethodGet, "/v1/models", "hbk_x_flagoff", nil)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "public_api_disabled") {
		t.Fatalf("flag-off /v1: %d %s", rec.Code, rec.Body.String())
	}
	// Revocation still works while disabled.
	rec = doJSON(e.h, http.MethodDelete, "/api/api-keys/"+seeded.ID, e.tokenA, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("flag-off revoke: %d %s", rec.Code, rec.Body.String())
	}
}

func TestRevokeAPIKey(t *testing.T) {
	e := newAPIKeyEnv(t, true, 20)
	rec := e.createViaAPI(t, e.tokenA, map[string]any{"name": "k", "scopes": []string{ScopeModelsRead}})
	out := decodeCreateKey(t, rec)

	// Cross-user and malformed ids are indistinguishable 404s.
	if rec := doJSON(e.h, http.MethodDelete, "/api/api-keys/"+out.ID, e.tokenB, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-user revoke: %d", rec.Code)
	}
	if rec := doJSON(e.h, http.MethodDelete, "/api/api-keys/not-a-uuid", e.tokenA, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("malformed revoke: %d", rec.Code)
	}
	if rec := doJSON(e.h, http.MethodDelete, "/api/api-keys/"+out.ID, e.tokenA, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doJSON(e.h, http.MethodDelete, "/api/api-keys/"+out.ID, e.tokenA, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("repeat revoke: %d, want 404", rec.Code)
	}
	// The revoked key no longer authenticates /v1.
	rec = doJSON(e.h, http.MethodGet, "/v1/models", out.Key, nil)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "invalid_api_key") {
		t.Fatalf("revoked key on /v1: %d %s", rec.Code, rec.Body.String())
	}
}

func TestAPIKeyCapHandler(t *testing.T) {
	e := newAPIKeyEnv(t, true, 1)
	if rec := e.createViaAPI(t, e.tokenA, map[string]any{"name": "one", "scopes": []string{ScopeModelsRead}}); rec.Code != http.StatusCreated {
		t.Fatalf("first create: %d %s", rec.Code, rec.Body.String())
	}
	rec := e.createViaAPI(t, e.tokenA, map[string]any{"name": "two", "scopes": []string{ScopeModelsRead}})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "api_key_limit_reached") {
		t.Fatalf("second create: %d %s", rec.Code, rec.Body.String())
	}
}

func TestCrossSurfaceAuthRejected(t *testing.T) {
	e := newAPIKeyEnv(t, true, 20)
	key := e.store.seed(t, "hbk_x_cross", nil)

	// JWT to /v1: not an API key.
	rec := doJSON(e.h, http.MethodGet, "/v1/models", e.tokenA, nil)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "invalid_api_key") {
		t.Fatalf("JWT on /v1: %d %s", rec.Code, rec.Body.String())
	}
	// API key to the JWT surface: not a JWT.
	rec = doJSON(e.h, http.MethodGet, "/api/me", "hbk_x_cross", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("API key on /api/me: %d %s", rec.Code, rec.Body.String())
	}
	// Valid key reaches the /v1 placeholder (authenticated 404, OpenAI shape).
	rec = doJSON(e.h, http.MethodGet, "/v1/models", "hbk_x_cross", nil)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"code":"not_found"`) {
		t.Fatalf("valid key on placeholder: %d %s", rec.Code, rec.Body.String())
	}
	_ = key
}

func TestSuspendedUserCanRevokeButNotCreate(t *testing.T) {
	e := newAPIKeyEnv(t, true, 20)
	key := e.store.seed(t, "hbk_x_suspended", nil)
	now := time.Now()
	e.budgets.rows["u-1"] = storage.UserBudget{UserID: "u-1", SuspendedAt: &now}

	rec := e.createViaAPI(t, e.tokenA, map[string]any{"name": "x", "scopes": []string{ScopeModelsRead}})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("suspended create: %d %s, want 403", rec.Code, rec.Body.String())
	}
	rec = doJSON(e.h, http.MethodDelete, "/api/api-keys/"+key.ID, e.tokenA, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("suspended revoke: %d %s, want 204", rec.Code, rec.Body.String())
	}
}

func TestRequireAPIKeyMiddleware(t *testing.T) {
	e := newAPIKeyEnv(t, true, 20)
	okStub := func(captured *apiKeyIdentity) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id, ok := apiKeyFrom(r.Context())
			if !ok {
				t.Error("identity missing from context")
			}
			*captured = id
			// The JWT identity helpers must stay empty for API-key requests.
			if _, leaked := userIDFrom(r.Context()); leaked {
				t.Error("API-key request leaked into JWT identity")
			}
			w.WriteHeader(http.StatusOK)
		})
	}
	do := func(h http.Handler, secret string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.Header.Set("Authorization", "Bearer "+secret)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	e.store.seed(t, "hbk_x_scope", nil)
	var identity apiKeyIdentity
	rec := do(e.srv.requireAPIKey([]string{ScopeModelsRead}, okStub(&identity)), "hbk_x_scope")
	if rec.Code != http.StatusOK || identity.UserID != "u-1" || !identity.hasScope(ScopeModelsRead) {
		t.Fatalf("scoped pass: %d identity=%+v", rec.Code, identity)
	}
	rec = do(e.srv.requireAPIKey([]string{ScopeChatCompletionsCreate}, okStub(&identity)), "hbk_x_scope")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "insufficient_scope") {
		t.Fatalf("missing scope: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(e.srv.requireAPIKey(nil, okStub(&identity)), "hbk_x_scope")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("zero required scopes must deny: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(e.srv.requireAPIKey([]string{ScopeModelsRead}, okStub(&identity)), "hbk_x_unknown")
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "invalid_api_key") {
		t.Fatalf("unknown key: %d %s", rec.Code, rec.Body.String())
	}
}

func TestRequireAPIKeyExpiredSuspendedTouch(t *testing.T) {
	e := newAPIKeyEnv(t, true, 20)
	past := e.now.Add(-time.Hour)
	e.store.seed(t, "hbk_x_expired", func(k *storage.APIKey) { k.ExpiresAt = &past })
	stub := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	do := func(secret string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		req.Header.Set("Authorization", "Bearer "+secret)
		rec := httptest.NewRecorder()
		e.srv.requireAPIKey([]string{ScopeModelsRead}, stub).ServeHTTP(rec, req)
		return rec
	}
	if rec := do("hbk_x_expired"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired key: %d %s", rec.Code, rec.Body.String())
	}

	e.store.seed(t, "hbk_x_touch", nil)
	if rec := do("hbk_x_touch"); rec.Code != http.StatusOK {
		t.Fatalf("touch first: %d %s", rec.Code, rec.Body.String())
	}
	if got := e.store.touches(); got != 1 {
		t.Fatalf("touches after first = %d, want 1", got)
	}
	if rec := do("hbk_x_touch"); rec.Code != http.StatusOK {
		t.Fatalf("touch second: %d", rec.Code)
	}
	if got := e.store.touches(); got != 1 {
		t.Fatalf("touches within a minute = %d, want still 1", got)
	}

	now := time.Now()
	e.budgets.rows["u-1"] = storage.UserBudget{UserID: "u-1", SuspendedAt: &now}
	// Suspension is cached by budgetRow; use a fresh user key instead.
	e.store.seed(t, "hbk_x_sus2", func(k *storage.APIKey) { k.UserID = "u-2" })
	e.budgets.rows["u-2"] = storage.UserBudget{UserID: "u-2", SuspendedAt: &now}
	if rec := do("hbk_x_sus2"); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "account_suspended") {
		t.Fatalf("suspended key: %d %s", rec.Code, rec.Body.String())
	}
}

func TestValidateModelIDForProviderKeys(t *testing.T) {
	geminiOnly := chat.ProviderKeys{Gemini: "x"}
	if err := validateModelIDForProviderKeys("gemini-2.5-flash", geminiOnly); err != nil {
		t.Fatalf("gemini model with gemini key: %v", err)
	}
	if err := validateModelIDForProviderKeys("claude-sonnet-4-5", geminiOnly); err == nil {
		t.Fatal("anthropic model without anthropic key must fail")
	}
	if err := validateModelIDForProviderKeys("auto", geminiOnly); err != nil {
		t.Fatalf("auto with a configured provider: %v", err)
	}
	if err := validateModelIDForProviderKeys("auto", chat.ProviderKeys{}); err == nil {
		t.Fatal("auto without any provider must fail")
	}
	if err := validateModelIDForProviderKeys("nope-model", geminiOnly); err == nil {
		t.Fatal("unknown model must fail")
	}
}
