package httpapi

import (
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
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

type fakeShares struct {
	convs  *fakeConvos
	byConv map[string]string
	byHash map[string]storage.ShareLink
}

func newFakeShares(convs *fakeConvos) *fakeShares {
	return &fakeShares{convs: convs, byConv: map[string]string{}, byHash: map[string]storage.ShareLink{}}
}

var _ ShareStore = (*fakeShares)(nil)

func (f *fakeShares) owner(convID, userID string) bool {
	conv, ok := f.convs.convs[convID]
	return ok && conv.UserID == userID
}

func (f *fakeShares) Share(_ context.Context, convID, userID, hash string, opts storage.ShareOptions) (bool, error) {
	if !f.owner(convID, userID) {
		return false, storage.ErrNotFound
	}
	if existing, ok := f.byConv[convID]; ok {
		if !f.byHash[existing].Expired(time.Now()) {
			return false, nil
		}
		delete(f.byHash, existing)
	}
	f.byConv[convID] = hash
	f.byHash[hash] = storage.ShareLink{ConversationID: convID, UserID: userID, ExpiresAt: opts.ExpiresAt, PasswordHash: opts.PasswordHash}
	return true, nil
}

func (f *fakeShares) Unshare(_ context.Context, convID, userID string) error {
	if !f.owner(convID, userID) {
		return storage.ErrNotFound
	}
	hash, ok := f.byConv[convID]
	if !ok {
		return storage.ErrNotFound
	}
	delete(f.byConv, convID)
	delete(f.byHash, hash)
	return nil
}

func (f *fakeShares) State(_ context.Context, convID, userID string) (storage.ShareState, error) {
	hash, ok := f.byConv[convID]
	if !ok || !f.owner(convID, userID) {
		return storage.ShareState{}, nil
	}
	l := f.byHash[hash]
	return storage.ShareState{Shared: true, ExpiresAt: l.ExpiresAt, PasswordProtected: l.PasswordHash != "", Expired: l.Expired(time.Now())}, nil
}

func (f *fakeShares) Resolve(_ context.Context, hash string) (storage.ShareLink, error) {
	l, ok := f.byHash[hash]
	if !ok {
		return storage.ShareLink{}, storage.ErrNotFound
	}
	return l, nil
}

func newShareTestServer(t *testing.T) (http.Handler, string, *fakeConvos, *fakeMsgs) {
	t.Helper()
	h, token, convs, msgs, _ := newShareTestServerShares(t)
	return h, token, convs, msgs
}

func newShareTestServerShares(t *testing.T) (http.Handler, string, *fakeConvos, *fakeMsgs, *fakeShares) {
	t.Helper()
	tm, err := auth.NewTokenMaker(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	msgs := newFakeMsgs()
	convs := newFakeConvos(msgs)
	shares := newFakeShares(convs)
	h := NewServer(ServerDeps{
		Cfg:      config.Config{},
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:     authtest.NewService(testSecret),
		Tokens:   tm,
		Profiles: newFakeProfiles(),
		Convos:   convs,
		Msgs:     msgs,
		Feedback: newFakeFeedback(msgs),
		Shares:   shares,
	})
	token, _, err := tm.Issue("u-1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return h, token, convs, msgs, shares
}

func authedReq(method, path, token string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	return req
}

func TestShareUnsharePublicLoop(t *testing.T) {
	h, token, convs, msgs := newShareTestServer(t)
	conv := convs.mustCreate("u-1", "Shared thread")
	_, _ = msgs.Add(context.Background(), storage.Message{ConversationID: conv.ID, UserID: "u-1", Role: "user", Content: "hi"})
	_, _ = msgs.Add(context.Background(), storage.Message{ConversationID: conv.ID, UserID: "u-1", Role: "assistant", Content: "hello", InputTokens: 3, OutputTokens: 5, CostMicros: 100, Model: "m"})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/conversations/"+conv.ID+"/shares", token))
	if rec.Code != http.StatusCreated {
		t.Fatalf("share: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.Token == "" {
		t.Fatal("share must return the raw token once")
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/shared/"+created.Token, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("public thread: %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"title":"Shared thread"`) || !strings.Contains(body, `"content":"hello"`) {
		t.Fatalf("public thread body: %s", body)
	}
	for _, leaked := range []string{"usage", "costUsd", "systemPrompt", "temperature"} {
		if strings.Contains(body, leaked) {
			t.Fatalf("public thread leaks %q: %s", leaked, body)
		}
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/conversations/"+conv.ID+"/shares", token))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"shared":true`) {
		t.Fatalf("reshare: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/conversations/"+conv.ID+"/shares", token))
	if !strings.Contains(rec.Body.String(), `"shared":true`) {
		t.Fatalf("state: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodDelete, "/api/conversations/"+conv.ID+"/shares", token))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("unshare: %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/shared/"+created.Token, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("revoked link should 404, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/conversations/"+conv.ID+"/shares", token))
	if !strings.Contains(rec.Body.String(), `"shared":false`) {
		t.Fatalf("state after revoke: %s", rec.Body.String())
	}
}

func TestShareRejects(t *testing.T) {
	h, token, _, _ := newShareTestServer(t)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/conversations/c-nope/shares", token))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown conversation: %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/shared/bogus", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("bogus token: %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/conversations/c-nope/shares", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("authed route without token: %d", rec.Code)
	}
}

func shareWith(t *testing.T, h http.Handler, token, convID, body string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/conversations/"+convID+"/shares", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("share: %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out.Token
}

func publicGet(h http.Handler, method, path, password string, authToken string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if password != "" {
		req.Header.Set("X-Share-Password", password)
	}
	if authToken != "" {
		req.Header.Set("Authorization", "Bearer "+authToken)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func seedSharedThread(convs *fakeConvos, msgs *fakeMsgs) storage.Conversation {
	conv := convs.mustCreate("u-1", "Secret plans")
	u, _ := msgs.Add(context.Background(), storage.Message{ConversationID: conv.ID, UserID: "u-1", Role: "user", Content: "hi"})
	a, _ := msgs.Add(context.Background(), storage.Message{ConversationID: conv.ID, UserID: "u-1", ParentID: u, Role: "assistant", Content: "hello", Data: []byte(`{"tool":"private"}`)})
	_ = convs.SetActiveLeaf(context.Background(), conv.ID, "u-1", a)
	return conv
}

func TestSharePasswordGate(t *testing.T) {
	h, token, convs, msgs := newShareTestServer(t)
	conv := seedSharedThread(convs, msgs)
	link := shareWith(t, h, token, conv.ID, `{"password":"hunter22"}`)

	rec := publicGet(h, http.MethodGet, "/api/shared/"+link, "", "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "password_required") {
		t.Fatalf("no password: %d %s", rec.Code, rec.Body.String())
	}
	rec = publicGet(h, http.MethodGet, "/api/shared/"+link, "wrong-pass", "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "invalid_password") {
		t.Fatalf("wrong password: %d %s", rec.Code, rec.Body.String())
	}
	rec = publicGet(h, http.MethodGet, "/api/shared/"+link, "hunter22", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"content":"hello"`) {
		t.Fatalf("right password: %d %s", rec.Code, rec.Body.String())
	}

	out := httptest.NewRecorder()
	h.ServeHTTP(out, authedReq(http.MethodGet, "/api/conversations/"+conv.ID+"/shares", token))
	if !strings.Contains(out.Body.String(), `"passwordProtected":true`) || strings.Contains(out.Body.String(), "hunter22") || strings.Contains(out.Body.String(), "$2") {
		t.Fatalf("state must flag but never leak the password: %s", out.Body.String())
	}
}

func TestShareExpiry(t *testing.T) {
	h, token, convs, msgs, fs := newShareTestServerShares(t)
	conv := seedSharedThread(convs, msgs)
	link := shareWith(t, h, token, conv.ID, `{"expiresInDays":7}`)
	if rec := publicGet(h, http.MethodGet, "/api/shared/"+link, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("live link: %d", rec.Code)
	}
	// Force expiry on the stored link, then the public route must 404.
	for hash, l := range fs.byHash {
		past := time.Now().Add(-time.Minute)
		l.ExpiresAt = &past
		fs.byHash[hash] = l
	}
	if rec := publicGet(h, http.MethodGet, "/api/shared/"+link, "", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("expired link: %d", rec.Code)
	}
	if rec := publicGet(h, http.MethodPost, "/api/shared/"+link+"/fork", "", token); rec.Code != http.StatusNotFound {
		t.Fatalf("expired fork: %d", rec.Code)
	}
	// An expired link can be replaced.
	_ = shareWith(t, h, token, conv.ID, "")

	for _, body := range []string{`{"expiresInDays":-1}`, `{"expiresInDays":9999}`, `{"password":"abc"}`} {
		req := httptest.NewRequest(http.MethodPost, "/api/conversations/"+conv.ID+"/shares", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d", body, rec.Code)
		}
	}
}

func TestForkShared(t *testing.T) {
	h, token, convs, msgs := newShareTestServer(t)
	conv := seedSharedThread(convs, msgs)
	link := shareWith(t, h, token, conv.ID, `{"password":"hunter22"}`)

	if rec := publicGet(h, http.MethodPost, "/api/shared/"+link+"/fork", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("fork needs login: %d", rec.Code)
	}
	if rec := publicGet(h, http.MethodPost, "/api/shared/"+link+"/fork", "", token); rec.Code != http.StatusForbidden {
		t.Fatalf("fork must honor the password: %d", rec.Code)
	}
	tm, _ := auth.NewTokenMaker(testSecret)
	other, _, _ := tm.Issue("u-2", time.Now())
	rec := publicGet(h, http.MethodPost, "/api/shared/"+link+"/fork", "hunter22", other)
	if rec.Code != http.StatusCreated {
		t.Fatalf("fork: %d %s", rec.Code, rec.Body.String())
	}
	var forked struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &forked)
	if forked.Title != "Fork of Secret plans" {
		t.Fatalf("title: %q", forked.Title)
	}
	got := msgs.forConv(forked.ID, "u-2")
	if len(got) != 2 || got[1].ParentID != got[0].ID || got[1].Content != "hello" {
		t.Fatalf("forked rows: %+v", got)
	}
	if strings.Contains(string(got[1].Data), "private") {
		t.Fatalf("fork leaked owner tool data: %s", got[1].Data)
	}
	if len(msgs.forConv(forked.ID, "u-1")) != 0 {
		t.Fatal("fork rows must belong to the forking user")
	}
}

func TestImportConversations(t *testing.T) {
	h, token, convs, msgs := newShareTestServer(t)
	body := `[{"name":"Haiku","chat_messages":[{"sender":"human","text":"hi"},{"sender":"assistant","text":"hello"}]}]`
	req := httptest.NewRequest(http.MethodPost, "/api/conversations/import", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"imported":1`) {
		t.Fatalf("import: %d %s", rec.Code, rec.Body.String())
	}
	var found storage.Conversation
	for _, c := range convs.convs {
		if c.Title == "Haiku" {
			found = c
		}
	}
	rows := msgs.forConv(found.ID, "u-1")
	if len(rows) != 2 || rows[1].ParentID != rows[0].ID || rows[0].Role != "user" {
		t.Fatalf("imported rows: %+v", rows)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/conversations/import", strings.NewReader(`{"nope":1}`))
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad export: %d", rec.Code)
	}
}
