package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth/authtest"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/connectors"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/vault"
)

type fakeConnectorItems struct {
	mu   sync.Mutex
	rows map[string]storage.ConnectorItem
}

func (f *fakeConnectorItems) key(u, p, e string) string { return u + "|" + p + "|" + e }

func (f *fakeConnectorItems) Get(_ context.Context, u, p, e string) (storage.ConnectorItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	it, ok := f.rows[f.key(u, p, e)]
	if !ok {
		return storage.ConnectorItem{}, storage.ErrNotFound
	}
	return it, nil
}

func (f *fakeConnectorItems) Upsert(_ context.Context, it storage.ConnectorItem) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rows == nil {
		f.rows = map[string]storage.ConnectorItem{}
	}
	f.rows[f.key(it.UserID, it.Provider, it.ExternalID)] = it
	return nil
}

type fakeConnectorDigests struct {
	mu   sync.Mutex
	rows map[string]storage.ConnectorDigest
}

func (f *fakeConnectorDigests) Get(_ context.Context, userID string) (storage.ConnectorDigest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.rows[userID]
	if !ok {
		return storage.ConnectorDigest{}, storage.ErrNotFound
	}
	return d, nil
}

func (f *fakeConnectorDigests) ByBot(_ context.Context, botID string) (storage.ConnectorDigest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, d := range f.rows {
		if d.BotID == botID {
			return d, nil
		}
	}
	return storage.ConnectorDigest{}, storage.ErrNotFound
}

func (f *fakeConnectorDigests) Upsert(_ context.Context, d storage.ConnectorDigest) (storage.ConnectorDigest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rows == nil {
		f.rows = map[string]storage.ConnectorDigest{}
	}
	f.rows[d.UserID] = d
	return d, nil
}

func (f *fakeConnectorDigests) Delete(_ context.Context, userID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.rows, userID)
	return nil
}

type fakeSlackLinks struct {
	mu   sync.Mutex
	rows map[string]storage.SlackLink
}

func (f *fakeSlackLinks) ByUser(_ context.Context, userID string) (storage.SlackLink, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.rows[userID]
	if !ok {
		return storage.SlackLink{}, storage.ErrNotFound
	}
	return l, nil
}

func (f *fakeSlackLinks) ByIdentity(_ context.Context, team, user string) (storage.SlackLink, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, l := range f.rows {
		if l.TeamID == team && l.SlackUserID == user {
			return l, nil
		}
	}
	return storage.SlackLink{}, storage.ErrNotFound
}

func (f *fakeSlackLinks) Upsert(_ context.Context, l storage.SlackLink) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rows == nil {
		f.rows = map[string]storage.SlackLink{}
	}
	if old, ok := f.rows[l.UserID]; ok && l.BotID == "" {
		l.BotID = old.BotID
	}
	f.rows[l.UserID] = l
	return nil
}

func (f *fakeSlackLinks) SetBot(_ context.Context, userID, botID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	l := f.rows[userID]
	l.BotID = botID
	f.rows[userID] = l
	return nil
}

func (f *fakeSlackLinks) Delete(_ context.Context, userID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.rows, userID)
	return nil
}

type fakeConnectorThreads struct {
	mu   sync.Mutex
	rows []storage.ConnectorThread
}

func (f *fakeConnectorThreads) Find(_ context.Context, team, channel, ts string) (storage.ConnectorThread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.rows {
		if t.TeamID == team && t.ChannelID == channel && t.ThreadTS == ts {
			return t, nil
		}
	}
	return storage.ConnectorThread{}, storage.ErrNotFound
}

func (f *fakeConnectorThreads) ByConversation(_ context.Context, convID string) (storage.ConnectorThread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.rows {
		if t.ConversationID == convID {
			return t, nil
		}
	}
	return storage.ConnectorThread{}, storage.ErrNotFound
}

func (f *fakeConnectorThreads) Create(_ context.Context, t storage.ConnectorThread) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows = append(f.rows, t)
	return nil
}

type providerFile struct {
	connectors.DriveFile
	body string
}

type slackPost struct {
	Channel  string `json:"channel"`
	Text     string `json:"text"`
	ThreadTS string `json:"thread_ts"`
}

type connEnv struct {
	t       *testing.T
	h       http.Handler
	s       *Server
	token   string
	wf      *fakeWorkflowStore
	mcp     *fakeMCPServerStore
	audits  *fakeAuditStore
	docs    *fakeDocs
	objs    *fakeObjects
	vecs    *fakeVectors
	items   *fakeConnectorItems
	digests *fakeConnectorDigests
	links   *fakeSlackLinks
	threads *fakeConnectorThreads
	bots    *fakeBots
	routs   *fakeBotRoutines
	runs    *fakeBotRuns
	convs   *fakeConvos
	msgs    *fakeMsgs
	prov    *httptest.Server

	mu       sync.Mutex
	files    map[string]*providerFile
	mails    map[string]string
	posts    []slackPost
	postCh   chan slackPost
	mailFail bool
}

const slackSecret = "slack-signing-secret"

func newConnEnv(t *testing.T) *connEnv {
	t.Helper()
	e := &connEnv{
		t: t, wf: newFakeWorkflowStore(), mcp: newFakeMCPServerStore(), audits: &fakeAuditStore{},
		docs: &fakeDocs{}, objs: &fakeObjects{}, vecs: &fakeVectors{},
		items: &fakeConnectorItems{}, digests: &fakeConnectorDigests{}, links: &fakeSlackLinks{}, threads: &fakeConnectorThreads{},
		bots: newFakeBots(), routs: newFakeBotRoutines(), runs: newFakeBotRuns(), msgs: newFakeMsgs(),
		files: map[string]*providerFile{}, mails: map[string]string{}, postCh: make(chan slackPost, 16),
	}
	e.convs = newFakeConvos(e.msgs)
	e.prov = httptest.NewServer(http.HandlerFunc(e.provider))
	t.Cleanup(e.prov.Close)

	tm, err := auth.NewTokenMaker(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		JWTSecret: testSecret, FrontendOrigin: "http://localhost:5173",
		ToolOAuth: config.ToolOAuthConfig{
			GoogleCalendar: config.OAuthProviderConfig{ClientID: "gid", Secret: "gsecret"},
			Slack:          config.OAuthProviderConfig{ClientID: "sid", Secret: "ssecret"},
			RedirectBase:   "http://localhost:8090", CalendarBaseURL: e.prov.URL,
			DriveBaseURL: e.prov.URL, GmailBaseURL: e.prov.URL, SlackAPIBaseURL: e.prov.URL + "/slack",
			SlackSigningSecret: slackSecret, ConnectorMaxImport: 3,
		},
	}
	cfg.RAG.MaxUploadBytes = 1 << 10
	e.s, e.h = newServer(ServerDeps{
		Cfg: cfg, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Auth: authtest.NewService(testSecret), Tokens: tm,
		Profiles: newFakeProfiles(), Workflows: e.wf, MCPServers: e.mcp, Audits: e.audits, Vault: vault.New(testSecret),
		Docs: e.docs, Objects: e.objs, Vectors: e.vecs, RAG: &fakeRag{},
		ConnectorItems: e.items, ConnectorDigests: e.digests, SlackLinks: e.links, ConnectorThreads: e.threads,
		Bots: e.bots, BotRoutines: e.routs, BotRuns: e.runs, Convos: e.convs, Msgs: e.msgs, Pending: &fakePending{},
	})
	e.token, _, err = tm.Issue("u-1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *connEnv) provider(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p := r.URL.Path
	switch {
	case strings.HasPrefix(p, "/slack/"):
		if p == "/slack/chat.postMessage" {
			var post slackPost
			_ = json.NewDecoder(r.Body).Decode(&post)
			e.posts = append(e.posts, post)
			e.postCh <- post
		}
		if p == "/slack/oauth.v2.access" {
			_, _ = w.Write([]byte(`{"ok":true,"access_token":"xoxb-new","scope":"chat:write","bot_user_id":"UBOT","team":{"id":"T1"},"authed_user":{"id":"U1"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"channels":[{"id":"C1","name":"general","is_member":true}]}`))
	case p == "/token":
		_, _ = w.Write([]byte(`{"access_token":"fresh","expires_in":3600,"scope":"https://www.googleapis.com/auth/drive.readonly"}`))
	case p == "/drive/v3/files":
		var list []connectors.DriveFile
		for _, f := range e.files {
			list = append(list, f.DriveFile)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"files": list})
	case strings.HasPrefix(p, "/drive/v3/files/"):
		rest := strings.TrimPrefix(p, "/drive/v3/files/")
		id := strings.TrimSuffix(rest, "/export")
		f, ok := e.files[id]
		if !ok {
			w.WriteHeader(404)
			return
		}
		if strings.HasSuffix(rest, "/export") || r.URL.Query().Get("alt") == "media" {
			_, _ = w.Write([]byte(f.body))
			return
		}
		_ = json.NewEncoder(w).Encode(f.DriveFile)
	case p == "/gmail/v1/users/me/messages":
		if e.mailFail {
			w.WriteHeader(401)
			return
		}
		var ids []map[string]string
		for id := range e.mails {
			ids = append(ids, map[string]string{"id": id})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"messages": ids})
	case strings.HasPrefix(p, "/gmail/v1/users/me/messages/"):
		id := strings.TrimPrefix(p, "/gmail/v1/users/me/messages/")
		subject, ok := e.mails[id]
		if !ok {
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "snippet": "snip", "payload": map[string]any{
			"headers":  []map[string]string{{"name": "Subject", "value": subject}, {"name": "From", "value": "a@x.io"}},
			"mimeType": "text/plain", "body": map[string]string{"data": "aGVsbG8"},
		}})
	default:
		w.WriteHeader(404)
	}
}

func (e *connEnv) seedCred(provider string, data map[string]string) {
	e.t.Helper()
	raw, _ := json.Marshal(data)
	enc, err := e.s.deps.Vault.Encrypt(raw)
	if err != nil {
		e.t.Fatal(err)
	}
	exp := time.Now().Add(time.Hour)
	if _, err := e.wf.CreateCredential(context.Background(), storage.WorkflowCredential{
		UserID: "u-1", Name: provider, Type: "oauth2", Provider: provider, Data: enc, ExpiresAt: &exp,
	}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *connEnv) do(method, path string, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Authorization", "Bearer "+e.token)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

func (e *connEnv) addFile(id, name, mime, modified, body string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.files[id] = &providerFile{DriveFile: connectors.DriveFile{ID: id, Name: name, MimeType: mime, ModifiedTime: modified}, body: body}
}

type importResp struct {
	Results []importResult `json:"results"`
}

func TestConnectorsStatusAndGracefulDegradation(t *testing.T) {
	e := newConnEnv(t)
	rec := e.do(http.MethodGet, "/api/connectors", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d %s", rec.Code, rec.Body.String())
	}
	resp := decode[struct {
		Connectors []connectorDTO  `json:"connectors"`
		RAG        bool            `json:"ragEnabled"`
		Slack      slackChannelDTO `json:"slack"`
		Digest     digestDTO       `json:"digest"`
	}](t, rec)
	byID := map[string]connectorDTO{}
	for _, c := range resp.Connectors {
		byID[c.ID] = c
	}
	for _, id := range []string{"google_drive", "gmail", "notion", "slack", "obsidian"} {
		if _, ok := byID[id]; !ok {
			t.Fatalf("missing connector %s: %+v", id, resp.Connectors)
		}
	}
	if byID["google_drive"].Connected || !byID["google_drive"].Configured || byID["notion"].Connected {
		t.Fatalf("nothing linked yet: %+v", byID)
	}
	if !resp.RAG || resp.Slack.Linked || !resp.Slack.EventsConfigured || !strings.HasSuffix(resp.Slack.RequestURL, "/api/connectors/slack/events") || resp.Digest.Configured {
		t.Fatalf("slack/digest state: %+v %+v", resp.Slack, resp.Digest)
	}

	e.seedCred("google_drive", map[string]string{"token": "gd"})
	_, _ = e.mcp.Create(context.Background(), storage.MCPServer{UserID: "u-1", Name: "My Obsidian vault", URL: "https://vault.example/mcp", Enabled: true})
	appID := "notion"
	_, _ = e.mcp.Create(context.Background(), storage.MCPServer{UserID: "u-1", Name: "Notion MCP", URL: "internal://mcp/notion", AppID: &appID, Enabled: true, Headers: []byte(`{"token":"secret_x"}`)})
	resp.Connectors = nil
	resp = decode[struct {
		Connectors []connectorDTO  `json:"connectors"`
		RAG        bool            `json:"ragEnabled"`
		Slack      slackChannelDTO `json:"slack"`
		Digest     digestDTO       `json:"digest"`
	}](t, e.do(http.MethodGet, "/api/connectors", nil))
	for _, c := range resp.Connectors {
		byID[c.ID] = c
	}
	if !byID["google_drive"].Connected || !byID["obsidian"].Connected || !byID["notion"].Connected || byID["gmail"].Connected {
		t.Fatalf("linked state: %+v", byID)
	}
}

func TestConnectorsRequireAuth(t *testing.T) {
	e := newConnEnv(t)
	for _, path := range []string{"/api/connectors", "/api/connectors/drive/files", "/api/connectors/digest"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s without a token: %d", path, rec.Code)
		}
	}
}

func TestDriveBrowseErrors(t *testing.T) {
	e := newConnEnv(t)
	if rec := e.do(http.MethodGet, "/api/connectors/drive/files", nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "not_connected") {
		t.Fatalf("not connected: %d %s", rec.Code, rec.Body.String())
	}
	e.seedCred("google_drive", map[string]string{"token": "gd"})
	e.addFile("f1", "Plan", "application/vnd.google-apps.document", "2026-12-01T00:00:00Z", "plan body")
	files := decode[struct {
		Files []driveFileDTO `json:"files"`
	}](t, e.do(http.MethodGet, "/api/connectors/drive/files?q=plan", nil))
	if len(files.Files) != 1 || files.Files[0].Imported {
		t.Fatalf("browse: %+v", files)
	}
}

func TestDriveImportLifecycle(t *testing.T) {
	e := newConnEnv(t)
	e.seedCred("google_drive", map[string]string{"token": "gd"})
	e.addFile("f1", "Plan", "application/vnd.google-apps.document", "2026-12-01T00:00:00Z", "plan body v1")
	e.addFile("f2", "Form", "application/vnd.google-apps.form", "2026-12-01T00:00:00Z", "")
	e.addFile("f3", "run.exe", "application/octet-stream", "2026-12-01T00:00:00Z", "MZ")
	e.addFile("f4", "big.md", "text/markdown", "2026-12-01T00:00:00Z", strings.Repeat("x", 2048))
	imp := func(ids ...string) importResp {
		rec := e.do(http.MethodPost, "/api/connectors/drive/import", map[string]any{"fileIds": ids})
		if rec.Code != http.StatusOK {
			t.Fatalf("import: %d %s", rec.Code, rec.Body.String())
		}
		return decode[importResp](t, rec)
	}

	first := imp("f1", "f2", "f3")
	got := map[string]string{}
	for _, r := range first.Results {
		got[r.ID] = r.Status
	}
	if got["f1"] != "imported" || got["f2"] != "unsupported" || got["f3"] != "unsupported" {
		t.Fatalf("first import: %+v", first.Results)
	}
	if len(e.docs.rows) != 1 || e.docs.rows[0].Filename != "Plan.txt" || e.docs.rows[0].Status != storage.DocPending {
		t.Fatalf("a pending Plan.txt document should be queued for ingestion: %+v", e.docs.rows)
	}
	if got := string(e.objs.stored[e.docs.rows[0].ObjectKey]); got != "plan body v1" {
		t.Fatalf("original not stored: %q", got)
	}
	firstDoc := e.docs.rows[0].ID

	if again := imp("f1"); again.Results[0].Status != "unchanged" || len(e.docs.rows) != 1 {
		t.Fatalf("re-import of an unchanged file must be a no-op: %+v", again.Results)
	}

	e.addFile("f1", "Plan", "application/vnd.google-apps.document", "2026-12-02T00:00:00Z", "plan body v2")
	updated := imp("f1")
	if updated.Results[0].Status != "updated" || len(e.docs.rows) != 1 || e.docs.rows[0].ID == firstDoc {
		t.Fatalf("an edited file replaces the old document: %+v rows=%d", updated.Results, len(e.docs.rows))
	}
	if len(e.vecs.deleted) != 1 || e.vecs.deleted[0] != firstDoc {
		t.Fatalf("old vectors must be removed: %v", e.vecs.deleted)
	}

	e.addFile("f5", "Plan copy", "application/vnd.google-apps.document", "2026-12-03T00:00:00Z", "plan body v2")
	if dup := imp("f5"); dup.Results[0].Status != "duplicate" {
		t.Fatalf("same content is deduplicated: %+v", dup.Results)
	}
	if big := imp("f4"); big.Results[0].Status != "too_large" {
		t.Fatalf("size cap: %+v", big.Results)
	}

	listed := decode[struct {
		Files []driveFileDTO `json:"files"`
	}](t, e.do(http.MethodGet, "/api/connectors/drive/files", nil))
	imported := map[string]bool{}
	for _, f := range listed.Files {
		imported[f.ID] = f.Imported
	}
	if !imported["f1"] || imported["f3"] {
		t.Fatalf("imported flags: %+v", imported)
	}
	found := false
	for _, a := range e.audits.snapshot() {
		if a.ToolName == "google_drive" && a.Action == "import" && a.CallerType == "manual" {
			found = true
		}
		if strings.Contains(a.InputSummary, "plan body") {
			t.Fatalf("audit must not carry file content: %+v", a)
		}
	}
	if !found {
		t.Fatal("imports must be audited")
	}
}

func TestDriveImportValidation(t *testing.T) {
	e := newConnEnv(t)
	for _, tc := range []struct {
		name string
		body any
		want int
	}{
		{"empty", map[string]any{"fileIds": []string{}}, 400},
		{"blank ids", map[string]any{"fileIds": []string{" ", ""}}, 400},
		{"over the cap", map[string]any{"fileIds": []string{"a", "b", "c", "d"}}, 400},
		{"not connected", map[string]any{"fileIds": []string{"a"}}, 409},
	} {
		if rec := e.do(http.MethodPost, "/api/connectors/drive/import", tc.body); rec.Code != tc.want {
			t.Fatalf("%s: %d %s", tc.name, rec.Code, rec.Body.String())
		}
	}
	e.s.deps.RAG = nil
	if rec := e.do(http.MethodPost, "/api/connectors/drive/import", map[string]any{"fileIds": []string{"a"}}); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("rag disabled: %d", rec.Code)
	}
}

func TestGmailBrowseAndImport(t *testing.T) {
	e := newConnEnv(t)
	if rec := e.do(http.MethodGet, "/api/connectors/gmail/messages", nil); rec.Code != http.StatusConflict {
		t.Fatalf("not connected: %d", rec.Code)
	}
	e.seedCred("gmail", map[string]string{"token": "gm"})
	e.mails["m1"] = `Q4/Budget: "final"?`
	msgs := decode[struct {
		Messages []mailDTO `json:"messages"`
	}](t, e.do(http.MethodGet, "/api/connectors/gmail/messages?q=budget", nil))
	if len(msgs.Messages) != 1 || msgs.Messages[0].Subject != `Q4/Budget: "final"?` || msgs.Messages[0].Imported {
		t.Fatalf("browse: %+v", msgs)
	}
	rec := e.do(http.MethodPost, "/api/connectors/gmail/import", map[string]any{"messageIds": []string{"m1", "m1", "missing"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("import: %d %s", rec.Code, rec.Body.String())
	}
	res := decode[importResp](t, rec).Results
	if len(res) != 2 || res[0].Status != "imported" || res[1].Status != "failed" {
		t.Fatalf("results: %+v", res)
	}
	if len(e.docs.rows) != 1 || e.docs.rows[0].Filename != "Gmail - Q4 Budget final.txt" {
		t.Fatalf("filename must be sanitized: %+v", e.docs.rows)
	}
	if body := string(e.objs.stored[e.docs.rows[0].ObjectKey]); !strings.Contains(body, "Subject: Q4/Budget") || !strings.HasSuffix(strings.TrimSpace(body), "hello") {
		t.Fatalf("stored mail: %q", body)
	}
	e.mailFail = true
	if rec := e.do(http.MethodGet, "/api/connectors/gmail/messages", nil); rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "auth_expired") {
		t.Fatalf("expired: %d %s", rec.Code, rec.Body.String())
	}
}

func TestGoogleDriveAndGmailOAuth(t *testing.T) {
	e := newConnEnv(t)
	for provider, scope := range map[string]string{"google_drive": "drive.readonly", "gmail": "gmail.readonly"} {
		rec := e.do(http.MethodGet, "/api/tool-oauth/"+provider+"/start", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s start: %d %s", provider, rec.Code, rec.Body.String())
		}
		u := decode[struct {
			URL string `json:"url"`
		}](t, rec).URL
		if !strings.Contains(u, "accounts.google.com") || !strings.Contains(u, scope) || !strings.Contains(u, "access_type=offline") || strings.Contains(u, "calendar") {
			t.Fatalf("%s auth url: %s", provider, u)
		}
	}
	rec := e.do(http.MethodGet, "/api/tool-oauth/providers", nil)
	var provs struct {
		Providers []toolProviderDTO `json:"providers"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &provs)
	ids := map[string]bool{}
	for _, p := range provs.Providers {
		ids[p.ID] = p.Configured
	}
	if !ids["google_drive"] || !ids["gmail"] {
		t.Fatalf("providers: %+v", provs.Providers)
	}

	state := "st"
	sealed := sealToolOAuthState([]byte(testSecret), "u-1", "google_drive", state, "/connectors", time.Now().Add(time.Minute))
	req := httptest.NewRequest(http.MethodGet, "/api/tool-oauth/google_drive/callback?code=c&state="+state, nil)
	req.AddCookie(&http.Cookie{Name: toolOAuthCookie, Value: sealed})
	cb := httptest.NewRecorder()
	e.h.ServeHTTP(cb, req)
	if cb.Code != http.StatusFound || !strings.Contains(cb.Header().Get("Location"), "/connectors?connected=google_drive") {
		t.Fatalf("callback: %d %s", cb.Code, cb.Header().Get("Location"))
	}
	if !e.s.hasCredential(context.Background(), "u-1", "google_drive") {
		t.Fatal("drive credential not stored")
	}
}

func TestGoogleTokenRefreshForDrive(t *testing.T) {
	e := newConnEnv(t)
	raw, _ := json.Marshal(map[string]string{"token": "stale", "refresh_token": "r1"})
	enc, _ := e.s.deps.Vault.Encrypt(raw)
	soon := time.Now().Add(time.Minute)
	_, _ = e.wf.CreateCredential(context.Background(), storage.WorkflowCredential{UserID: "u-1", Name: "google_drive", Type: "oauth2", Provider: "google_drive", Data: enc, ExpiresAt: &soon})
	tok, err := e.s.getValidGoogleToken(context.Background(), "u-1", "google_drive")
	if err != nil || tok != "fresh" {
		t.Fatalf("drive tokens refresh like calendar tokens: %q %v", tok, err)
	}
}

func TestSlackOAuthCallbackLinksIdentity(t *testing.T) {
	e := newConnEnv(t)
	state := "st"
	sealed := sealToolOAuthState([]byte(testSecret), "u-1", "slack", state, "/connectors", time.Now().Add(time.Minute))
	req := httptest.NewRequest(http.MethodGet, "/api/tool-oauth/slack/callback?code=c&state="+state, nil)
	req.AddCookie(&http.Cookie{Name: toolOAuthCookie, Value: sealed})
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("callback: %d", rec.Code)
	}
	link, err := e.links.ByUser(context.Background(), "u-1")
	if err != nil || link.TeamID != "T1" || link.SlackUserID != "U1" || link.BotUserID != "UBOT" {
		t.Fatalf("slack identity must be linked to the installing member: %+v %v", link, err)
	}
	if tok := e.s.credentialField(context.Background(), "u-1", "slack", "token"); tok != "xoxb-new" {
		t.Fatalf("token: %q", tok)
	}
	for _, scope := range []string{"chat:write", "app_mentions:read", "im:history"} {
		if !strings.Contains(scopeSlack, scope) {
			t.Fatalf("slack scopes must include %s", scope)
		}
	}

	if rec := e.do(http.MethodPost, "/api/tool-oauth/slack/disconnect", nil); rec.Code != http.StatusOK {
		t.Fatalf("disconnect: %d", rec.Code)
	}
	if _, err := e.links.ByUser(context.Background(), "u-1"); err == nil {
		t.Fatal("disconnecting Slack must drop the assistant link")
	}
}

func TestDigestConfigureAndRun(t *testing.T) {
	e := newConnEnv(t)
	e.seedCred("slack", map[string]string{"token": "xoxb-1"})

	bad := []struct {
		name string
		body map[string]any
	}{
		{"bad cron", map[string]any{"schedule": "every day"}},
		{"bad tz", map[string]any{"schedule": "0 8 * * *", "timezone": "Mars/Phobos"}},
		{"bad window", map[string]any{"schedule": "0 8 * * *", "windowHours": 5000}},
		{"bad channel", map[string]any{"schedule": "0 8 * * *", "slackChannel": "#general"}},
	}
	for _, tc := range bad {
		if rec := e.do(http.MethodPut, "/api/connectors/digest", tc.body); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", tc.name, rec.Code, rec.Body.String())
		}
	}
	if len(e.bots.rows) != 0 || len(e.routs.rows) != 0 {
		t.Fatal("invalid requests must not create anything")
	}

	rec := e.do(http.MethodPut, "/api/connectors/digest", map[string]any{
		"schedule": "30 7 * * 1-5", "timezone": "Europe/Berlin", "sources": []string{"gmail", "drive", "bogus"}, "windowHours": 12, "slackChannel": "C0123456789",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("put: %d %s", rec.Code, rec.Body.String())
	}
	d := decode[struct {
		Digest digestDTO `json:"digest"`
	}](t, rec).Digest
	if !d.Configured || !d.Enabled || d.Schedule != "30 7 * * 1-5" || d.Timezone != "Europe/Berlin" || strings.Join(d.Sources, ",") != "drive,gmail" ||
		d.WindowHours != 12 || d.SlackChannel != "C0123456789" || d.NextRunAt == nil || d.BotID == "" {
		t.Fatalf("digest: %+v", d)
	}
	if len(e.bots.rows) != 1 || len(e.routs.rows) != 1 {
		t.Fatalf("one dedicated bot and one routine: %d %d", len(e.bots.rows), len(e.routs.rows))
	}
	rt := e.routs.rows[0]
	if rt.Schedule != "30 7 * * 1-5" || !strings.Contains(rt.Prompt, "connector_digest") || !strings.Contains(rt.Prompt, "drive,gmail") || !strings.Contains(rt.Prompt, "12") {
		t.Fatalf("routine: %+v", rt)
	}

	rec = e.do(http.MethodPut, "/api/connectors/digest", map[string]any{"enabled": false, "sources": []string{"notion"}, "windowHours": 48})
	d = decode[struct {
		Digest digestDTO `json:"digest"`
	}](t, rec).Digest
	if rec.Code != 200 || d.Enabled || strings.Join(d.Sources, ",") != "notion" || d.Schedule != "30 7 * * 1-5" || len(e.bots.rows) != 1 || len(e.routs.rows) != 1 {
		t.Fatalf("update keeps schedule/bot/routine and changes the rest: %+v bots=%d routines=%d", d, len(e.bots.rows), len(e.routs.rows))
	}
	if !strings.Contains(e.routs.rows[0].Prompt, "notion") || !strings.Contains(e.routs.rows[0].Prompt, "48") || e.routs.rows[0].Enabled {
		t.Fatalf("routine not updated: %+v", e.routs.rows[0])
	}

	run := e.do(http.MethodPost, "/api/connectors/digest/run", nil)
	if run.Code != http.StatusAccepted {
		t.Fatalf("run now: %d %s", run.Code, run.Body.String())
	}
	runs, _ := e.runs.ListByBot(context.Background(), "u-1", d.BotID, 10)
	if len(runs) != 1 || runs[0].TriggerSource != "digest" || runs[0].Status != "queued" || !strings.Contains(runs[0].Task, "notion") {
		t.Fatalf("queued run: %+v", runs)
	}
	if again := e.do(http.MethodPost, "/api/connectors/digest/run", nil); again.Code != http.StatusConflict {
		t.Fatalf("a second run while one is live: %d", again.Code)
	}

	if rec := e.do(http.MethodDelete, "/api/connectors/digest", nil); rec.Code != 200 || len(e.routs.rows) != 0 || len(e.digests.rows) != 0 {
		t.Fatalf("delete: %d routines=%d digests=%d", rec.Code, len(e.routs.rows), len(e.digests.rows))
	}
	if rec := e.do(http.MethodPost, "/api/connectors/digest/run", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("run without a digest: %d", rec.Code)
	}
}

func TestDigestSlackChannelNeedsSlack(t *testing.T) {
	e := newConnEnv(t)
	rec := e.do(http.MethodPut, "/api/connectors/digest", map[string]any{"schedule": "0 8 * * *", "slackChannel": "C0123456789"})
	if rec.Code != http.StatusConflict {
		t.Fatalf("slack not connected: %d %s", rec.Code, rec.Body.String())
	}
}

func slackSigned(t *testing.T, body string, mutate func(ts *string, sig *string)) *http.Request {
	t.Helper()
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	m := hmac.New(sha256.New, []byte(slackSecret))
	m.Write([]byte("v0:" + ts + ":" + body))
	sig := "v0=" + hex.EncodeToString(m.Sum(nil))
	if mutate != nil {
		mutate(&ts, &sig)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/connectors/slack/events", strings.NewReader(body))
	req.Header.Set("X-Slack-Request-Timestamp", ts)
	req.Header.Set("X-Slack-Signature", sig)
	return req
}

func (e *connEnv) slackEvent(body string, mutate func(ts *string, sig *string), headers map[string]string) *httptest.ResponseRecorder {
	req := slackSigned(e.t, body, mutate)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func (e *connEnv) linkSlack() {
	_ = e.links.Upsert(context.Background(), storage.SlackLink{UserID: "u-1", TeamID: "T1", SlackUserID: "U1", BotUserID: "UBOT"})
	e.seedCred("slack", map[string]string{"token": "xoxb-1"})
}

func dm(user, text, ts string) string {
	return fmt.Sprintf(`{"type":"event_callback","team_id":"T1","event_id":"E-%s","event":{"type":"message","channel_type":"im","user":%q,"text":%q,"channel":"D1","ts":%q}}`, ts, user, text, ts)
}

func (e *connEnv) waitPost() slackPost {
	e.t.Helper()
	select {
	case p := <-e.postCh:
		return p
	case <-time.After(3 * time.Second):
		e.t.Fatal("expected a Slack post")
		return slackPost{}
	}
}

func TestSlackEventsAuthentication(t *testing.T) {
	e := newConnEnv(t)
	body := `{"type":"url_verification","challenge":"abc123"}`
	rec := e.slackEvent(body, nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "abc123") {
		t.Fatalf("url verification: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.slackEvent(body, func(_ *string, sig *string) { *sig = "v0=deadbeef" }, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad signature: %d", rec.Code)
	}
	if rec := e.slackEvent(body, func(ts *string, _ *string) { *ts = "1" }, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("stale timestamp: %d", rec.Code)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/connectors/slack/events", strings.NewReader(body))
	unsigned := httptest.NewRecorder()
	e.h.ServeHTTP(unsigned, req)
	if unsigned.Code != http.StatusUnauthorized {
		t.Fatalf("unsigned: %d", unsigned.Code)
	}
	e.s.deps.Cfg.ToolOAuth.SlackSigningSecret = ""
	if rec := e.slackEvent(body, nil, nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured channel: %d", rec.Code)
	}
}

func TestSlackDMQueuesRunOnLinkedMemberOnly(t *testing.T) {
	e := newConnEnv(t)
	e.linkSlack()

	if rec := e.slackEvent(dm("U1", "what's on my plate?", "1.1"), nil, nil); rec.Code != 200 {
		t.Fatalf("dm: %d", rec.Code)
	}
	if len(e.bots.rows) != 1 {
		t.Fatalf("the assistant bot is created on first use: %d", len(e.bots.rows))
	}
	var botID string
	for id := range e.bots.rows {
		botID = id
	}
	runs, _ := e.runs.ListByBot(context.Background(), "u-1", botID, 10)
	if len(runs) != 1 || runs[0].TriggerSource != "slack" || runs[0].Task != "what's on my plate?" || runs[0].Status != "queued" {
		t.Fatalf("run: %+v", runs)
	}
	if len(e.threads.rows) != 1 || e.threads.rows[0].ChannelID != "D1" || e.threads.rows[0].ThreadTS != "" || e.threads.rows[0].ConversationID != runs[0].ConversationID {
		t.Fatalf("thread mapping: %+v", e.threads.rows)
	}

	// Another member of the same workspace must not be able to drive the account.
	e.slackEvent(dm("U2", "read my mail", "1.2"), nil, nil)
	// Bot echoes, edits and empty messages are ignored.
	e.slackEvent(`{"type":"event_callback","team_id":"T1","event":{"type":"message","channel_type":"im","user":"U1","bot_id":"B9","text":"x","channel":"D1","ts":"1.3"}}`, nil, nil)
	e.slackEvent(`{"type":"event_callback","team_id":"T1","event":{"type":"message","subtype":"message_changed","channel_type":"im","user":"U1","text":"x","channel":"D1","ts":"1.4"}}`, nil, nil)
	e.slackEvent(dm("U1", "   ", "1.5"), nil, nil)
	e.slackEvent(`{"type":"event_callback","team_id":"T1","event":{"type":"message","channel_type":"channel","user":"U1","text":"hi","channel":"C1","ts":"1.6"}}`, nil, nil)
	// Slack redelivery of the first event must not queue a second run.
	e.slackEvent(dm("U1", "what's on my plate?", "1.1"), nil, map[string]string{"X-Slack-Retry-Num": "1"})
	if runs, _ = e.runs.ListByBot(context.Background(), "u-1", botID, 10); len(runs) != 1 || len(e.threads.rows) != 1 {
		t.Fatalf("only the linked member's first delivery runs: runs=%d threads=%d", len(runs), len(e.threads.rows))
	}

	// A follow-up while the run is still live is answered, not queued.
	e.slackEvent(dm("U1", "and tomorrow?", "1.7"), nil, nil)
	post := e.waitPost()
	if post.Channel != "D1" || !strings.Contains(post.Text, "still working") {
		t.Fatalf("busy reply: %+v", post)
	}
	if runs, _ = e.runs.ListByBot(context.Background(), "u-1", botID, 10); len(runs) != 1 {
		t.Fatalf("no second run while busy: %d", len(runs))
	}
}

func TestSlackMentionUsesThread(t *testing.T) {
	e := newConnEnv(t)
	e.linkSlack()
	mention := `{"type":"event_callback","team_id":"T1","event":{"type":"app_mention","user":"U1","text":"<@UBOT> summarize #eng","channel":"C1","ts":"9.1"}}`
	if rec := e.slackEvent(mention, nil, nil); rec.Code != 200 {
		t.Fatalf("mention: %d", rec.Code)
	}
	if len(e.threads.rows) != 1 || e.threads.rows[0].ChannelID != "C1" || e.threads.rows[0].ThreadTS != "9.1" {
		t.Fatalf("a top-level mention opens a thread keyed by its ts: %+v", e.threads.rows)
	}
	var run storage.BotRun
	for _, r := range e.runs.rows {
		run = *r
	}
	if run.Task != "summarize #eng" {
		t.Fatalf("the bot mention is stripped: %q", run.Task)
	}
}

func TestSlackRunAnswerIsPostedInThread(t *testing.T) {
	e := newConnEnv(t)
	e.linkSlack()
	e.slackEvent(`{"type":"event_callback","team_id":"T1","event":{"type":"app_mention","user":"U1","text":"<@UBOT> hi","channel":"C1","ts":"9.1"}}`, nil, nil)
	var run storage.BotRun
	for _, r := range e.runs.rows {
		run = *r
	}
	_, _ = e.msgs.Add(context.Background(), storage.Message{ConversationID: run.ConversationID, UserID: "u-1", Role: "assistant", Content: "## Plan\n**Ship** the [doc](https://x.io/d)"})
	e.s.deliverConnectorOutputs(context.Background(), run, "succeeded", "")
	post := e.waitPost()
	if post.Channel != "C1" || post.ThreadTS != "9.1" || post.Text != "*Plan*\n*Ship* the <https://x.io/d|doc>" {
		t.Fatalf("reply: %+v", post)
	}

	e.s.deliverConnectorOutputs(context.Background(), run, "failed", "budget_exceeded")
	if p := e.waitPost(); !strings.Contains(p.Text, "stopped because") {
		t.Fatalf("budget stop explained: %+v", p)
	}
	e.s.deliverConnectorOutputs(context.Background(), run, "failed", "boom: Bearer abcdef0123456789secret")
	if p := e.waitPost(); strings.Contains(p.Text, "abcdef") || !strings.Contains(p.Text, "Open Herbie") {
		t.Fatalf("internal errors are not echoed to Slack: %+v", p)
	}
	e.s.notifyConnectorApproval(context.Background(), run)
	if p := e.waitPost(); !strings.Contains(p.Text, "approval") || p.ThreadTS != "9.1" {
		t.Fatalf("approval notice: %+v", p)
	}
}

func TestDigestPostedToChosenSlackChannel(t *testing.T) {
	e := newConnEnv(t)
	e.seedCred("slack", map[string]string{"token": "xoxb-1"})
	rec := e.do(http.MethodPut, "/api/connectors/digest", map[string]any{"schedule": "0 8 * * *", "slackChannel": "C0123456789"})
	d := decode[struct {
		Digest digestDTO `json:"digest"`
	}](t, rec).Digest
	run := storage.BotRun{ID: "r1", BotID: d.BotID, ConversationID: "conv-d", UserID: "u-1"}
	_, _ = e.msgs.Add(context.Background(), storage.Message{ConversationID: "conv-d", UserID: "u-1", Role: "assistant", Content: "All quiet."})

	e.s.deliverConnectorOutputs(context.Background(), run, "failed", "boom")
	e.s.deliverConnectorOutputs(context.Background(), run, "succeeded", "")
	post := e.waitPost()
	if post.Channel != "C0123456789" || post.ThreadTS != "" || !strings.Contains(post.Text, "Daily digest") || !strings.Contains(post.Text, "All quiet.") {
		t.Fatalf("digest delivery: %+v", post)
	}
	select {
	case extra := <-e.postCh:
		t.Fatalf("a failed digest run must not post: %+v", extra)
	case <-time.After(100 * time.Millisecond):
	}
	logged := false
	for deadline := time.Now().Add(2 * time.Second); !logged && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		for _, a := range e.audits.snapshot() {
			if a.ToolName == "slack" && a.Action == "channel_reply" && a.CallerType == "slack_channel" {
				logged = true
			}
		}
	}
	if !logged {
		t.Fatal("outbound Slack deliveries must be audited")
	}
}

func TestSlackUnlink(t *testing.T) {
	e := newConnEnv(t)
	e.linkSlack()
	state := decode[struct {
		Connected bool            `json:"connected"`
		Channel   slackChannelDTO `json:"channel"`
	}](t, e.do(http.MethodGet, "/api/connectors/slack", nil))
	if !state.Connected || !state.Channel.Linked || state.Channel.TeamID != "T1" {
		t.Fatalf("state: %+v", state)
	}
	if rec := e.do(http.MethodDelete, "/api/connectors/slack", nil); rec.Code != 200 {
		t.Fatalf("unlink: %d", rec.Code)
	}
	if e.slackEvent(dm("U1", "hello", "2.1"), nil, nil); len(e.runs.rows) != 0 {
		t.Fatal("an unlinked identity must not start runs")
	}
	if !e.s.hasCredential(context.Background(), "u-1", "slack") {
		t.Fatal("unlinking the assistant must keep the Slack connection itself")
	}
}

func TestConnectorToolsRegistration(t *testing.T) {
	e := newConnEnv(t)
	names := func() map[string]bool {
		out := map[string]bool{}
		for _, tl := range e.s.connectorTools(context.Background(), "u-1") {
			out[tl.Name] = true
		}
		return out
	}
	got := names()
	if !got["google_drive"] || !got["gmail"] || !got["slack"] || got["connector_digest"] {
		t.Fatalf("configured but unlinked: connect-card tools only, no digest: %v", got)
	}
	e.seedCred("gmail", map[string]string{"token": "gm"})
	if got = names(); !got["connector_digest"] {
		t.Fatalf("digest appears once a source is linked: %v", got)
	}
	e.s.deps.Cfg.ToolOAuth = config.ToolOAuthConfig{}
	if got = names(); got["google_drive"] || got["slack"] || !got["gmail"] {
		t.Fatalf("unconfigured, unlinked connectors register nothing: %v", got)
	}
	if len(e.s.connectorTools(context.Background(), "")) != 0 {
		t.Fatal("no tools without a user")
	}
}

func TestSlackMarkdown(t *testing.T) {
	in := "# Title\n**bold** and [link](https://a.io/x?y=1) plus `code`"
	if got, want := slackMarkdown(in), "*Title*\n*bold* and <https://a.io/x?y=1|link> plus `code`"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}
