package httpapi

import (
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
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/rag"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/testmodel"
)

type attachEnv struct {
	h     http.Handler
	token string
	docs  *fakeDocs
	objs  *fakeObjects
	vecs  *fakeVectors
	convs *fakeConvos
	msgs  *fakeMsgs
	// index simulates ingestion: document id → text.
	index map[string]string
	// searched records the document scope each retrieval ran under.
	searched [][]string
	m        *testmodel.Scripted
}

func newAttachEnv(t *testing.T, tweak func(*config.Config), depTweaks ...func(*ServerDeps)) *attachEnv {
	t.Helper()
	tm, err := auth.NewTokenMaker(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{}
	cfg.RAG.EmbeddingModel = "gemini-embedding-001"
	if tweak != nil {
		tweak(&cfg)
	}
	e := &attachEnv{docs: &fakeDocs{}, objs: &fakeObjects{}, vecs: &fakeVectors{}, msgs: newFakeMsgs(), index: map[string]string{}, m: testmodel.New()}
	e.convs = newFakeConvos(e.msgs)
	ragSearch := func(_ context.Context, _, query string, _ int, docIDs []string) ([]rag.Scored, rag.UsageReport, error) {
		e.searched = append(e.searched, docIDs)
		var out []rag.Scored
		for _, id := range docIDs {
			if txt, ok := e.index[id]; ok && strings.Contains(strings.ToLower(txt), strings.ToLower(query)) {
				out = append(out, rag.Scored{Chunk: rag.Chunk{DocumentID: id, DocTitle: id, Content: txt}, Score: 0.9})
			}
		}
		return out, rag.UsageReport{}, nil
	}
	deps := ServerDeps{
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:      authtest.NewService(testSecret),
		Tokens:    tm,
		Profiles:  newFakeProfiles(),
		Cfg:       cfg,
		Convos:    e.convs,
		Msgs:      e.msgs,
		Usage:     newFakeUsage(),
		Tools:     newFakeToolStore(),
		Pending:   &fakePending{},
		Agent:     newTestAgent(t, e.m),
		ModelKeys: chat.ProviderKeys{Gemini: "test"},
		RagSearch: ragSearch,
		RAG:       &fakeRag{},
		Docs:      e.docs,
		Vectors:   e.vecs,
		Objects:   e.objs,
	}
	for _, dt := range depTweaks {
		dt(&deps)
	}
	e.h = NewServer(deps)
	e.token, _, err = tm.Issue("u-1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *attachEnv) attach(t *testing.T, convID, filename, content, scope string) *httptest.ResponseRecorder {
	t.Helper()
	var buf strings.Builder
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", filename)
	_, _ = fw.Write([]byte(content))
	if scope != "" {
		_ = mw.WriteField("scope", scope)
	}
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, "/api/conversations/"+convID+"/attachments", strings.NewReader(buf.String()))
	req.Header.Set("Authorization", "Bearer "+e.token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

// ingestAll stands in for the ingest worker: every pending row is "indexed"
// from its stored original and marked ready.
func (e *attachEnv) ingestAll() {
	for i := range e.docs.rows {
		r := &e.docs.rows[i]
		if r.Status != storage.DocPending {
			continue
		}
		e.index[r.ID] = string(e.objs.stored[r.ObjectKey])
		r.Status, r.ChunkCount = storage.DocReady, 1
	}
}

func decodeDoc(t *testing.T, rec *httptest.ResponseRecorder) documentJSON {
	t.Helper()
	var d documentJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
		t.Fatalf("decode: %v: %s", err, rec.Body.String())
	}
	return d
}

// The acceptance path: attach a file, let it ingest, and have a later turn
// retrieve it. A second conversation must not see it.
func TestAttachmentIngestedAndRetrievableInLaterTurn(t *testing.T) {
	e := newAttachEnv(t, nil)
	conv := e.convs.mustCreate("u-1", "")
	other := e.convs.mustCreate("u-1", "")

	rec := e.attach(t, conv.ID, "plan.md", "the launch codename is Bluebird", "")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("attach: %d %s", rec.Code, rec.Body.String())
	}
	got := decodeDoc(t, rec)
	if got.ConversationID != conv.ID || got.Status != "pending" || got.ProjectID != "" {
		t.Fatalf("attachment: %+v", got)
	}
	if !strings.Contains(e.docs.rows[0].ObjectKey, "/conversations/"+conv.ID+"/") {
		t.Fatalf("object key: %q", e.docs.rows[0].ObjectKey)
	}
	e.ingestAll()

	// A later turn: the model searches and finds the attachment content.
	e.m.Respond(toolCallResponse("c1", "search_documents", json.RawMessage(`{"query":"bluebird"}`))).
		Respond(model.Response{Message: model.Message{Role: model.RoleAssistant, Content: "It is Bluebird [1]."}, Usage: model.Usage{InputTokens: 5, OutputTokens: 5}})
	body := postMessage(t, e.h, e.token, conv.ID, "what is the codename?").Body.String()
	for _, want := range []string{"event: sources", "the launch codename is Bluebird", "It is Bluebird [1]."} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in SSE:\n%s", want, body)
		}
	}
	if len(e.searched) != 1 || len(e.searched[0]) != 1 || e.searched[0][0] != got.ID {
		t.Fatalf("search scope: %v", e.searched)
	}

	// Another conversation's search never includes it.
	e.m.Respond(toolCallResponse("c2", "search_documents", json.RawMessage(`{"query":"bluebird"}`))).
		Respond(model.Response{Message: model.Message{Role: model.RoleAssistant, Content: "Nothing found."}, Usage: model.Usage{InputTokens: 5, OutputTokens: 5}})
	e.searched = nil
	body = postMessage(t, e.h, e.token, other.ID, "what is the codename?").Body.String()
	if strings.Contains(body, "Bluebird") && strings.Contains(body, "event: sources") {
		t.Fatalf("attachment leaked into another conversation:\n%s", body)
	}
	for _, ids := range e.searched {
		for _, id := range ids {
			if id == got.ID {
				t.Fatalf("other conversation searched the attachment: %v", e.searched)
			}
		}
	}
}

func TestAttachmentInProjectChatBecomesProjectDocument(t *testing.T) {
	e := newAttachEnv(t, nil)
	pid := "p-1"
	conv, _ := e.convs.Create(context.Background(), "u-1", "", storage.ConversationPatch{ProjectID: &pid})
	rec := e.attach(t, conv.ID, "spec.txt", "project scoped", "")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("attach: %d %s", rec.Code, rec.Body.String())
	}
	got := decodeDoc(t, rec)
	if got.ProjectID != pid || got.ConversationID != "" {
		t.Fatalf("want project-scoped, got %+v", got)
	}
	if rec := e.attach(t, conv.ID, "x.txt", "x", "library"); rec.Code != http.StatusBadRequest {
		t.Fatalf("library scope in project chat: %d", rec.Code)
	}
	// Explicit conversation scope keeps it out of the project.
	rec = e.attach(t, conv.ID, "private.txt", "private", "conversation")
	if g := decodeDoc(t, rec); g.ProjectID != "" || g.ConversationID != conv.ID {
		t.Fatalf("conversation scope: %+v", g)
	}
}

func TestAttachmentLibraryScopeAndListing(t *testing.T) {
	e := newAttachEnv(t, nil)
	conv := e.convs.mustCreate("u-1", "")
	lib := decodeDoc(t, e.attach(t, conv.ID, "shared.txt", "to the library", "library"))
	if lib.ConversationID != "" || lib.ProjectID != "" {
		t.Fatalf("library doc: %+v", lib)
	}
	att := decodeDoc(t, e.attach(t, conv.ID, "mine.txt", "only here", ""))

	// The library listing hides conversation attachments.
	req, _ := http.NewRequest(http.MethodGet, "/api/documents", nil)
	req.Header.Set("Authorization", "Bearer "+e.token)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), lib.ID) || strings.Contains(rec.Body.String(), att.ID) {
		t.Fatalf("library listing: %s", rec.Body.String())
	}
	req, _ = http.NewRequest(http.MethodGet, "/api/conversations/"+conv.ID+"/attachments", nil)
	req.Header.Set("Authorization", "Bearer "+e.token)
	rec = httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), att.ID) || strings.Contains(rec.Body.String(), lib.ID) {
		t.Fatalf("attachment listing: %s", rec.Body.String())
	}
}

func TestAttachmentQuotas(t *testing.T) {
	e := newAttachEnv(t, func(c *config.Config) {
		c.RAG.AttachmentMaxBytes = 100
		c.RAG.AttachmentMaxPerUser = 2
		c.RAG.AttachmentMaxBytesPerUser = 30
		c.RAG.MaxDocsPerUser = 4
	})
	conv := e.convs.mustCreate("u-1", "")

	if rec := e.attach(t, conv.ID, "big.txt", strings.Repeat("x", 101), ""); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("per-file cap: %d", rec.Code)
	}
	if rec := e.attach(t, conv.ID, "a.txt", strings.Repeat("a", 20), ""); rec.Code != http.StatusAccepted {
		t.Fatalf("first: %d %s", rec.Code, rec.Body.String())
	}
	// Bytes quota: 20 + 20 > 30.
	rec := e.attach(t, conv.ID, "b.txt", strings.Repeat("b", 20), "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "attachment quota") {
		t.Fatalf("bytes quota: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.attach(t, conv.ID, "c.txt", "c", ""); rec.Code != http.StatusAccepted {
		t.Fatalf("second: %d", rec.Code)
	}
	// Count quota: a third attachment.
	rec = e.attach(t, conv.ID, "d.txt", "d", "")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "attachment quota") {
		t.Fatalf("count quota: %d %s", rec.Code, rec.Body.String())
	}
	// Library-scoped files are outside the attachment quota (but not the overall one).
	if rec := e.attach(t, conv.ID, "lib.txt", "library file", "library"); rec.Code != http.StatusAccepted {
		t.Fatalf("library under attachment quota: %d %s", rec.Code, rec.Body.String())
	}
	// A rejected attachment leaves nothing behind.
	if len(e.docs.rows) != 3 {
		t.Fatalf("rows: %d", len(e.docs.rows))
	}
	// Another user's conversation is not reachable.
	other := e.convs.mustCreate("u-2", "")
	if rec := e.attach(t, other.ID, "z.txt", "z", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign conversation: %d", rec.Code)
	}
}

func TestAttachmentImageRequiresOCR(t *testing.T) {
	e := newAttachEnv(t, nil)
	conv := e.convs.mustCreate("u-1", "")
	if rec := e.attach(t, conv.ID, "scan.png", "\x89PNG", ""); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "ocr_disabled") {
		t.Fatalf("no OCR: %d %s", rec.Code, rec.Body.String())
	}
	e = newAttachEnv(t, func(c *config.Config) { c.RAG.OCRModel = "ocr-model" })
	conv = e.convs.mustCreate("u-1", "")
	rec := e.attach(t, conv.ID, "scan.png", "\x89PNG", "")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("with OCR: %d %s", rec.Code, rec.Body.String())
	}
	if e.docs.rows[0].Mime != "image/png" {
		t.Fatalf("mime: %q", e.docs.rows[0].Mime)
	}
	if rec := e.attach(t, conv.ID, "x.exe", "MZ", ""); rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("unsupported: %d", rec.Code)
	}
}

func TestDeleteConversationPurgesAttachments(t *testing.T) {
	e := newAttachEnv(t, nil)
	conv := e.convs.mustCreate("u-1", "")
	att := decodeDoc(t, e.attach(t, conv.ID, "n.txt", "note", ""))
	req, _ := http.NewRequest(http.MethodDelete, "/api/conversations/"+conv.ID, nil)
	req.Header.Set("Authorization", "Bearer "+e.token)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	if len(e.vecs.deleted) != 1 || e.vecs.deleted[0] != att.ID {
		t.Fatalf("vectors not purged: %v", e.vecs.deleted)
	}
	if len(e.objs.deleted) == 0 {
		t.Fatal("original not deleted")
	}
}
