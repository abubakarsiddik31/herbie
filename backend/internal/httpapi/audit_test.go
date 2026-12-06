package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth/authtest"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/telemetry"
)

type lockedAudits struct {
	mu   sync.Mutex
	rows []storage.ToolAuditLog
	err  error
}

func (l *lockedAudits) RecordToolAudit(_ context.Context, e storage.ToolAuditLog) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return l.err
	}
	l.rows = append(l.rows, e)
	return nil
}
func (l *lockedAudits) ListToolAudits(context.Context, string, int) ([]storage.ToolAuditLog, error) {
	return nil, nil
}
func (l *lockedAudits) ListAllToolAudits(context.Context, int) ([]storage.ToolAuditLog, error) {
	return nil, nil
}
func (l *lockedAudits) byRequest(id string) []storage.ToolAuditLog {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []storage.ToolAuditLog
	for _, r := range l.rows {
		if r.RequestID == id {
			out = append(out, r)
		}
	}
	return out
}

type auditFixture struct {
	h          http.Handler
	s          *Server
	audits     *lockedAudits
	acct       *fakeAccount
	metrics    *telemetry.Metrics
	log        *syncBuffer
	adminToken string
	userToken  string
	userID     string
	mail       *fakeMailer
	svc        *auth.Service
	tm         *auth.TokenMaker
}

// freshUserToken mints a role=user token with no session, so cases that
// revoke sessions cannot invalidate later ones.
func (f *auditFixture) freshUserToken() string {
	tok, _, _ := f.tm.IssueWithRole(f.userID, "user", time.Now())
	return tok
}

func newAuditFixture(t *testing.T) *auditFixture {
	t.Helper()
	users := authtest.NewFakeUsers()
	refresh := authtest.NewFakeRefreshStore()
	tokens := authtest.NewFakeAuthTokens(users)
	tokens.BindRefresh(refresh)
	svc := authtest.NewServiceWithStores(testSecret, users, refresh, tokens)
	tm, err := auth.NewTokenMaker(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	f := &auditFixture{
		audits:  &lockedAudits{},
		acct:    &fakeAccount{exportJSON: []byte(`{}`)},
		metrics: telemetry.NewMetrics(),
		log:     &syncBuffer{},
		mail:    &fakeMailer{},
		svc:     svc,
		tm:      tm,
	}
	f.s, f.h = newServer(ServerDeps{
		Cfg: config.Config{
			FrontendOrigin:      "http://localhost:5173",
			AppURL:              "http://localhost:5173",
			AuthRateLimitWindow: time.Minute,
			PublicAPIEnabled:    true,
		},
		Log:      slog.New(slog.NewJSONHandler(f.log, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Auth:     svc,
		Tokens:   tm,
		APIKeys:  newFakeAPIKeys(),
		Profiles: newFakeProfiles(),
		Mailer:   f.mail,
		Users:    &fakeAdminUsersStore{users: []auth.UserRecord{{ID: "admin-1", Role: "admin"}, {ID: "user-2", Role: "user"}}},
		Account:  f.acct,
		Audits:   f.audits,
		Metrics:  f.metrics,
	})
	rec := doJSON(f.h, http.MethodPost, "/api/auth/register", "", map[string]string{"email": "audit@test.dev", "password": "longenough1"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("register: %d %s", rec.Code, rec.Body.String())
	}
	f.userID = "user-9"
	f.userToken = f.freshUserToken()
	f.adminToken, _, _ = tm.IssueWithRole("admin-1", "admin", time.Now())
	return f
}

func (f *auditFixture) call(method, path, token, requestID string, body any) *httptest.ResponseRecorder {
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rdr)
	req.Header.Set("X-Request-ID", requestID)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	return rec
}

var secretBody = map[string]any{
	"name":         "n",
	"password":     "hunter2-secret",
	"clientSecret": "cs-secret-value",
	"apiKey":       "sk-secret-key",
	"token":        "tok-secret-value",
	"email":        "victim@example.com",
	"headers":      map[string]string{"Authorization": "Bearer sk-secret-key"},
	"role":         "user",
}

var secretValues = []string{"hunter2-secret", "cs-secret-value", "sk-secret-key", "tok-secret-value", "victim@example.com"}

type auditCase struct {
	name, method, path string
	as                 string // "user" | "admin"
	body               any
	caller, tool, act  string
	summary            string // exact when non-empty
}

var privilegedCases = []auditCase{
	{"admin list users", "GET", "/api/admin/users", "admin", nil, "admin", "users", "list", ""},
	{"admin update role", "PATCH", "/api/admin/users/user-2/role", "admin", map[string]string{"role": "admin"}, "admin", "rbac", "update_role", "target=user-2, new_role=admin"},
	{"admin set budget", "PUT", "/api/admin/users/user-2/budget", "admin", map[string]any{}, "admin", "budget", "update_budget", "target=user-2"},
	{"admin suspend", "POST", "/api/admin/users/user-2/suspend", "admin", map[string]any{}, "admin", "budget", "suspend", "target=user-2"},
	{"admin unsuspend", "POST", "/api/admin/users/user-2/unsuspend", "admin", nil, "admin", "budget", "unsuspend", "target=user-2"},
	{"admin user usage", "GET", "/api/admin/users/user-2/usage", "admin", nil, "admin", "usage", "view", "target=user-2"},
	{"admin list providers", "GET", "/api/admin/providers", "admin", nil, "admin", "providers", "list", ""},
	{"admin update provider", "PUT", "/api/admin/providers/openai", "admin", secretBody, "admin", "providers", "update", ""},
	{"admin clear provider key", "DELETE", "/api/admin/providers/openai/key", "admin", nil, "admin", "providers", "clear_key", "provider=openai"},
	{"admin view quotas", "GET", "/api/admin/quotas", "admin", nil, "admin", "quotas", "view", ""},
	{"admin update quotas", "PUT", "/api/admin/quotas", "admin", secretBody, "admin", "quotas", "update", ""},
	{"admin list audits", "GET", "/api/admin/audits", "admin", nil, "admin", "audits", "list", ""},
	{"admin stats", "GET", "/api/admin/stats", "admin", nil, "admin", "stats", "view", ""},
	{"admin list models", "GET", "/api/admin/models", "admin", nil, "admin", "models", "list", ""},
	{"admin create model", "POST", "/api/admin/models", "admin", secretBody, "admin", "models", "create", ""},
	{"admin update model", "PATCH", "/api/admin/models/m-1", "admin", secretBody, "admin", "models", "update", ""},
	{"admin delete model", "DELETE", "/api/admin/models/m-1", "admin", nil, "admin", "models", "delete", "id=m-1"},
	{"account delete", "POST", "/api/account/delete", "user", map[string]string{"password": "hunter2-secret", "confirm": "DELETE"}, "account", "account", "delete", ""},
	{"account export", "GET", "/api/account/export", "user", nil, "account", "account", "export", ""},
	{"sessions revoke all", "DELETE", "/api/account/sessions", "user", nil, "security", "sessions", "revoke_all", ""},
	{"sessions revoke one", "DELETE", "/api/account/sessions/sess-1", "user", nil, "security", "sessions", "revoke", "id=sess-1"},
	{"share create", "POST", "/api/conversations/c-1/shares", "user", nil, "share", "conversation_share", "create", "id=c-1"},
	{"share revoke", "DELETE", "/api/conversations/c-1/shares", "user", nil, "share", "conversation_share", "revoke", "id=c-1"},
	{"tool oauth config", "POST", "/api/tool-oauth/github/config", "user", secretBody, "vault", "tool_oauth_config", "configure", ""},
	{"workflow credential create", "POST", "/api/workflow-credentials", "user", secretBody, "vault", "workflow_credential", "create", ""},
	{"workflow credential delete", "DELETE", "/api/workflow-credentials/cred-1", "user", nil, "vault", "workflow_credential", "delete", "id=cred-1"},
	{"mcp create", "POST", "/api/mcp/servers", "user", secretBody, "vault", "mcp_server", "create", ""},
	{"mcp update", "PUT", "/api/mcp/servers/srv-1", "user", secretBody, "vault", "mcp_server", "update", ""},
	{"mcp toggle", "POST", "/api/mcp/servers/srv-1/toggle", "user", secretBody, "vault", "mcp_server", "toggle", "id=srv-1"},
	{"mcp unlink app", "POST", "/api/mcp/servers/srv-1/unlink-app", "user", nil, "vault", "mcp_server", "unlink_app", "id=srv-1"},
	{"mcp delete", "DELETE", "/api/mcp/servers/srv-1", "user", nil, "vault", "mcp_server", "delete", "id=srv-1"},
	{"mcp test", "POST", "/api/mcp/servers/test", "user", secretBody, "vault", "mcp_server", "test", ""},
	{"mcp discover", "GET", "/api/mcp/servers/srv-1/discover", "user", nil, "vault", "mcp_server", "discover", "id=srv-1"},
	{"mcp resource read", "POST", "/api/mcp/servers/srv-1/resources/read", "user", nil, "vault", "mcp_server", "resource_read", "id=srv-1"},
	{"mcp prompt get", "POST", "/api/mcp/servers/srv-1/prompts/get", "user", nil, "vault", "mcp_server", "prompt_get", "id=srv-1"},
	{"user tool create", "POST", "/api/tools", "user", secretBody, "vault", "user_tool", "create", ""},
	{"user tool update", "PATCH", "/api/tools/tool-1", "user", secretBody, "vault", "user_tool", "update", ""},
	{"user tool delete", "DELETE", "/api/tools/tool-1", "user", nil, "vault", "user_tool", "delete", "id=tool-1"},
	{"api key create", "POST", "/api/api-keys", "user", secretBody, "security", "api_key", "create", ""},
	{"api key revoke", "DELETE", "/api/api-keys/00000000-0000-0000-0000-000000000001", "user", nil, "security", "api_key", "revoke", "id=00000000-0000-0000-0000-000000000001"},
}

func TestPrivilegedRoutesAudited(t *testing.T) {
	f := newAuditFixture(t)
	for i, c := range privilegedCases {
		t.Run(c.name, func(t *testing.T) {
			token := f.freshUserToken()
			wantActor := f.userID
			if c.as == "admin" {
				token, wantActor = f.adminToken, "admin-1"
			}
			reqID := fmt.Sprintf("audit-case-%03d-0001", i)
			f.call(c.method, c.path, token, reqID, c.body)

			rows := f.audits.byRequest(reqID)
			if len(rows) != 1 {
				t.Fatalf("rows = %d, want exactly 1: %+v", len(rows), rows)
			}
			r := rows[0]
			if r.CallerType != c.caller || r.ToolName != c.tool || r.Action != c.act {
				t.Fatalf("row = %s/%s/%s, want %s/%s/%s", r.CallerType, r.ToolName, r.Action, c.caller, c.tool, c.act)
			}
			if r.RequestID != reqID || r.CallerID != wantActor {
				t.Fatalf("request id %q caller %q", r.RequestID, r.CallerID)
			}
			if r.Status != "success" && r.Status != "failed" {
				t.Fatalf("status = %q", r.Status)
			}
			if c.summary != "" && r.InputSummary != c.summary {
				t.Fatalf("summary = %q, want %q", r.InputSummary, c.summary)
			}
			for _, secret := range secretValues {
				if strings.Contains(r.InputSummary, secret) || strings.Contains(r.OutputSummary, secret) {
					t.Fatalf("secret %q reached the audit row: %+v", secret, r)
				}
			}
		})
	}
}

func TestPrivilegedSummaryCarriesFieldNamesNotValues(t *testing.T) {
	f := newAuditFixture(t)
	f.call("POST", "/api/workflow-credentials", f.userToken, "fields-req-0001", secretBody)
	rows := f.audits.byRequest("fields-req-0001")
	if len(rows) != 1 {
		t.Fatalf("rows = %d", len(rows))
	}
	for _, want := range []string{"fields=", "apiKey", "clientSecret", "password"} {
		if !strings.Contains(rows[0].InputSummary, want) {
			t.Fatalf("summary %q lacks %q", rows[0].InputSummary, want)
		}
	}
}

func TestSafeTokenRejectsFreeText(t *testing.T) {
	cases := map[string]string{
		"abc-123":                "abc-123",
		"":                       "-",
		"a b":                    "?",
		"id\nforged line":        "?",
		"<script>":               "?",
		strings.Repeat("a", 200): "?",
	}
	for in, want := range cases {
		if got := safeToken(in); got != want {
			t.Fatalf("safeToken(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAdminForbiddenAudited(t *testing.T) {
	f := newAuditFixture(t)
	for i, c := range privilegedCases {
		if c.as != "admin" {
			continue
		}
		reqID := "denied-case-" + string(rune('a'+i)) + "-0001"
		rec := f.call(c.method, c.path, f.userToken, reqID, c.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s: status %d, want 403", c.name, rec.Code)
		}
		rows := f.audits.byRequest(reqID)
		if len(rows) != 1 {
			t.Fatalf("%s: rows = %d", c.name, len(rows))
		}
		r := rows[0]
		if r.Status != "denied" || r.UserID != f.userID || r.CallerType != "admin" || r.Error == nil || *r.Error != "forbidden" {
			t.Fatalf("%s: denied row = %+v", c.name, r)
		}
	}
	rec := f.call("GET", "/api/admin/users", "", "anon-req-0001", nil)
	if rec.Code != http.StatusUnauthorized || len(f.audits.byRequest("anon-req-0001")) != 0 {
		t.Fatalf("unauthenticated admin request: %d, rows %d", rec.Code, len(f.audits.byRequest("anon-req-0001")))
	}
}

func TestAccountDeleteAuditedAfterUserGone(t *testing.T) {
	f := newAuditFixture(t)
	rec := f.call("POST", "/api/account/delete", f.userToken, "delete-ok-0001", map[string]string{"password": "longenough1", "confirm": "DELETE"})
	if rec.Code != http.StatusNoContent && rec.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body.String())
	}
	rows := f.audits.byRequest("delete-ok-0001")
	if len(rows) != 1 {
		t.Fatalf("rows = %d", len(rows))
	}
	r := rows[0]
	if r.Status != "success" || r.UserID != "" || r.CallerID != f.userID || r.CallerType != "account" || r.Action != "delete" {
		t.Fatalf("success row must outlive the user (no user_id, actor in caller_id): %+v", r)
	}

	f.acct.deleteErr = auth.ErrInvalidPassword
	rec = f.call("POST", "/api/account/delete", f.userToken, "delete-bad-0001", map[string]string{"password": "wrong-password", "confirm": "DELETE"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bad password delete = %d", rec.Code)
	}
	rows = f.audits.byRequest("delete-bad-0001")
	if len(rows) != 1 || rows[0].Status != "failed" || rows[0].UserID != f.userID || rows[0].Error == nil || *rows[0].Error != "invalid_password" {
		t.Fatalf("failed delete row = %+v", rows)
	}
	if strings.Contains(rows[0].InputSummary, "wrong-password") {
		t.Fatalf("password in audit: %q", rows[0].InputSummary)
	}
}

func TestPasswordResetAuditedOnlyOnSuccess(t *testing.T) {
	f := newAuditFixture(t)
	f.call("POST", "/api/auth/forgot-password", "", "forgot-req-0001", map[string]string{"email": "audit@test.dev"})
	token := tokenFromMail(f.mail.last().Body)
	if token == "" {
		t.Fatal("no reset token mailed")
	}

	rec := f.call("POST", "/api/auth/reset-password", "", "reset-bad-0001", map[string]string{"token": "bad", "password": "longenough2"})
	if rec.Code != http.StatusBadRequest || len(f.audits.byRequest("reset-bad-0001")) != 0 {
		t.Fatalf("failed reset audited: %d rows=%d", rec.Code, len(f.audits.byRequest("reset-bad-0001")))
	}
	rec = f.call("POST", "/api/auth/reset-password", "", "reset-ok-0001", map[string]string{"token": token, "password": "longenough2"})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("reset = %d %s", rec.Code, rec.Body.String())
	}
	rows := f.audits.byRequest("reset-ok-0001")
	if len(rows) != 1 || rows[0].CallerType != "security" || rows[0].ToolName != "password" || rows[0].Action != "reset" || rows[0].Status != "success" {
		t.Fatalf("reset row = %+v", rows)
	}
	if strings.Contains(rows[0].InputSummary, token) || strings.Contains(rows[0].InputSummary, "longenough2") {
		t.Fatalf("reset secret in audit: %q", rows[0].InputSummary)
	}
}

func TestAdminRoleUpdateStillWorksThroughAuditWrapper(t *testing.T) {
	f := newAuditFixture(t)
	rec := f.call("PATCH", "/api/admin/users/user-2/role", f.adminToken, "role-req-0001", map[string]string{"role": "admin"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"role":"admin"`) {
		t.Fatalf("role update = %d %s", rec.Code, rec.Body.String())
	}
	rows := f.audits.byRequest("role-req-0001")
	if len(rows) != 1 || rows[0].Status != "success" || rows[0].InputSummary != "target=user-2, new_role=admin" || rows[0].ToolName != "rbac" {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestAuditFailureCounted(t *testing.T) {
	f := newAuditFixture(t)
	f.audits.err = errors.New("db down")
	rec := f.call("GET", "/api/admin/stats", f.adminToken, "fail-req-0001", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("audit failure broke the request: %d", rec.Code)
	}
	if got := series(t, f.metrics, "herbie_audit_write_failures_total")[""]; got != 1 {
		t.Fatalf("failures counted = %v", got)
	}
	line := f.log.find("audit write failed")
	if line == nil || line["level"] != "ERROR" || line["request_id"] != "fail-req-0001" || line["tool"] != "stats" {
		t.Fatalf("log = %v", line)
	}
}

func TestPrivilegedRegistryMatchesGolden(t *testing.T) {
	f := newAuditFixture(t)
	got := map[string]string{}
	for pattern, spec := range f.s.auditSpecs {
		got[pattern] = spec.CallerType + "/" + spec.Tool + "/" + spec.Action
	}
	if len(got) != len(privilegedCases)+1 {
		t.Fatalf("registry has %d privileged routes, golden has %d (+ reset-password): %v", len(got), len(privilegedCases), got)
	}
	if got["POST /api/auth/reset-password"] != "security/password/reset" {
		t.Fatalf("reset-password = %q", got["POST /api/auth/reset-password"])
	}
	var missing []string
	for _, c := range privilegedCases {
		sig := c.caller + "/" + c.tool + "/" + c.act
		matched := false
		for pattern, gotSig := range got {
			method, p, _ := strings.Cut(pattern, " ")
			if method == c.method && patternMatches(p, c.path) && gotSig == sig {
				matched = true
			}
		}
		if !matched {
			missing = append(missing, c.method+" "+c.path)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("golden routes not registered through privileged with the expected signature: %v", missing)
	}
}

func patternMatches(pattern, path string) bool {
	ps, as := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(ps) != len(as) {
		return false
	}
	for i := range ps {
		if strings.HasPrefix(ps[i], "{") {
			continue
		}
		if ps[i] != as[i] {
			return false
		}
	}
	return true
}

// A route under /api/admin/ registered straight on a mux skips the audit
// wrapper; fail the build instead of letting it ship unaudited.
func TestAdminRoutesCannotBeRegisteredWithoutAudit(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc") {
				return true
			}
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && strings.Contains(lit.Value, "/api/admin/") {
				t.Errorf("%s: /api/admin route registered without s.privileged: %s", fset.Position(call.Pos()), lit.Value)
			}
			return true
		})
	}
}

func TestAdminRegistrationCheckCatchesBypass(t *testing.T) {
	src := `package x
func f(m interface{ HandleFunc(string, any) }) { m.HandleFunc("GET /api/admin/oops", nil) }`
	file, err := parser.ParseFile(token.NewFileSet(), "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	ast.Inspect(file, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "HandleFunc" {
				if lit, ok := call.Args[0].(*ast.BasicLit); ok && strings.Contains(lit.Value, "/api/admin/") {
					found = true
				}
			}
		}
		return true
	})
	if !found {
		t.Fatal("detector missed a direct admin registration")
	}
}

// S-08: tool-call arguments must reach the audit trail as argument key
// names, never as their raw values: user text and passed-on tokens used to
// be persisted forever.
func TestAuditArgsSummaryCarriesKeysNotValues(t *testing.T) {
	cases := []struct {
		name string
		args string
		want string
	}{
		{"object keys", `{"query":"the user secret text","token":"sk-live-123"}`, "args=query,token"},
		{"empty object", `{}`, "args={}"},
		{"empty args", ``, ""},
		{"not an object", `[1,2,3]`, "args=<unparsed>"},
		{"trailing junk", `{"city":"paris"}x`, "args=city"},
	}
	for _, tc := range cases {
		if got := auditArgsSummary([]byte(tc.args)); got != tc.want {
			t.Fatalf("%s: auditArgsSummary = %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := auditArgsSummary([]byte(`{"query":"the user secret text"}`)); strings.Contains(got, "secret") {
		t.Fatalf("summary %q carries a value", got)
	}
}

// L-03: the audit's body parsing must agree with decodeJSON's Decoder, so a
// body with trailing junk that the handler APPLIES still yields field names.
func TestAuditFieldNamesMatchHandlerParsing(t *testing.T) {
	got := jsonFieldNames([]byte(`{"role":"admin"}x`))
	if len(got) != 1 || got[0] != "role" {
		t.Fatalf("fields = %v, want [role]", got)
	}
	if got := jsonFieldNames([]byte(`not json`)); got != nil {
		t.Fatalf("non-object body = %v, want nil", got)
	}
}
