package httpapi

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
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

// --- fakes ---

type fakeDocs struct {
	rows        []storage.Document
	seq         int
	status      []string
	deleted     []string
	convProject map[string]string // conversation id -> project id (test seam)
	quota       storage.DocQuota  // ignored: the handler's configured quota is passed in
}

func (f *fakeDocs) CreateChecked(ctx context.Context, d storage.Document, q storage.DocQuota) (storage.Document, error) {
	var count, attCount int
	var bytes, attBytes int64
	for _, r := range f.rows {
		if r.UserID != d.UserID {
			continue
		}
		count++
		bytes += r.SizeBytes
		sameScope := ((r.ProjectID == nil && d.ProjectID == nil) || (r.ProjectID != nil && d.ProjectID != nil && *r.ProjectID == *d.ProjectID)) &&
			((r.ConversationID == nil && d.ConversationID == nil) || (r.ConversationID != nil && d.ConversationID != nil && *r.ConversationID == *d.ConversationID))
		if r.ConversationID != nil {
			attCount++
			attBytes += r.SizeBytes
		}
		if sameScope && d.ContentHash != "" && r.ContentHash == d.ContentHash {
			return storage.Document{}, &storage.DuplicateDocumentError{Existing: r}
		}
	}
	if (q.MaxCount > 0 && count+1 > q.MaxCount) || (q.MaxBytes > 0 && bytes+d.SizeBytes > q.MaxBytes) {
		return storage.Document{}, &storage.QuotaExceededError{Usage: storage.DocUsage{Count: count, Bytes: bytes}, Quota: q}
	}
	if d.ConversationID != nil && ((q.AttachMaxCount > 0 && attCount+1 > q.AttachMaxCount) || (q.AttachMaxBytes > 0 && attBytes+d.SizeBytes > q.AttachMaxBytes)) {
		return storage.Document{}, &storage.QuotaExceededError{
			Usage: storage.DocUsage{Count: attCount, Bytes: attBytes}, Quota: storage.DocQuota{MaxCount: q.AttachMaxCount, MaxBytes: q.AttachMaxBytes}, Attachments: true}
	}
	return f.Create(ctx, d)
}

func (f *fakeDocs) ListByConversation(_ context.Context, convID, userID string) ([]storage.Document, error) {
	var out []storage.Document
	for _, d := range f.rows {
		if d.UserID == userID && d.ConversationID != nil && *d.ConversationID == convID {
			out = append(out, d)
		}
	}
	return out, nil
}

func (f *fakeDocs) ReadyIDsByConversation(_ context.Context, convID, userID string) ([]string, error) {
	var out []string
	for _, d := range f.rows {
		if d.UserID == userID && d.ConversationID != nil && *d.ConversationID == convID && d.Status == "ready" {
			out = append(out, d.ID)
		}
	}
	return out, nil
}

func (f *fakeDocs) ReleaseHold(_ context.Context, id string) error {
	for i := range f.rows {
		if f.rows[i].ID == id && f.rows[i].Status == storage.DocPending {
			f.rows[i].NextAttemptAt = time.Now()
		}
	}
	return nil
}

func (f *fakeDocs) Retry(_ context.Context, id, userID string) (storage.Document, error) {
	for i := range f.rows {
		if f.rows[i].ID == id && f.rows[i].UserID == userID {
			if f.rows[i].Status != storage.DocFailed {
				return storage.Document{}, storage.ErrNotRetryable
			}
			f.rows[i].Status, f.rows[i].Error, f.rows[i].Attempts = storage.DocPending, "", 0
			return f.rows[i], nil
		}
	}
	return storage.Document{}, storage.ErrNotFound
}

func (f *fakeDocs) ListLibrary(_ context.Context, userID string) ([]storage.Document, error) {
	var out []storage.Document
	for _, d := range f.rows {
		if d.UserID == userID && d.ProjectID == nil && d.ConversationID == nil {
			out = append(out, d)
		}
	}
	return out, nil
}

func (f *fakeDocs) ReadyIDsLibrary(_ context.Context, userID string) ([]string, error) {
	var out []string
	for _, d := range f.rows {
		if d.UserID == userID && d.ProjectID == nil && d.ConversationID == nil && d.Status == "ready" {
			out = append(out, d.ID)
		}
	}
	return out, nil
}

func (f *fakeDocs) Create(_ context.Context, d storage.Document) (storage.Document, error) {
	f.seq++
	d.CreatedAt = time.Now()
	f.rows = append(f.rows, d)
	return d, nil
}

func (f *fakeDocs) Get(_ context.Context, id, userID string) (storage.Document, error) {
	for _, d := range f.rows {
		if d.ID == id && d.UserID == userID {
			return d, nil
		}
	}
	return storage.Document{}, storage.ErrNotFound
}

func (f *fakeDocs) List(_ context.Context, userID string) ([]storage.Document, error) {
	var out []storage.Document
	for _, d := range f.rows {
		if d.UserID == userID {
			out = append(out, d)
		}
	}
	return out, nil
}

func (f *fakeDocs) ListByProject(_ context.Context, projectID, userID string) ([]storage.Document, error) {
	var out []storage.Document
	for _, d := range f.rows {
		if d.UserID == userID && d.ProjectID != nil && *d.ProjectID == projectID {
			out = append(out, d)
		}
	}
	return out, nil
}

// ListConversationAttachmentsByProject mirrors the join through
// conversations via the convProject test map.
func (f *fakeDocs) ListConversationAttachmentsByProject(_ context.Context, projectID, userID string) ([]storage.Document, error) {
	var out []storage.Document
	for _, d := range f.rows {
		if d.UserID == userID && d.ConversationID != nil && f.convProject[*d.ConversationID] == projectID {
			out = append(out, d)
		}
	}
	return out, nil
}

func (f *fakeDocs) ReadyIDsByProject(_ context.Context, projectID, userID string) ([]string, error) {
	var out []string
	for _, d := range f.rows {
		if d.UserID == userID && d.ProjectID != nil && *d.ProjectID == projectID && d.Status == "ready" {
			out = append(out, d.ID)
		}
	}
	return out, nil
}

func (f *fakeDocs) SetStatus(_ context.Context, id, _ string, status, errMsg string, chunkCount int) error {
	for i := range f.rows {
		if f.rows[i].ID == id {
			f.rows[i].Status, f.rows[i].Error, f.rows[i].ChunkCount = status, errMsg, chunkCount
			f.status = append(f.status, status)
			return nil
		}
	}
	return storage.ErrNotFound
}

func (f *fakeDocs) Delete(_ context.Context, id, userID string) error {
	for i := range f.rows {
		if f.rows[i].ID == id && f.rows[i].UserID == userID {
			f.deleted = append(f.deleted, id)
			f.rows = append(f.rows[:i], f.rows[i+1:]...)
			return nil
		}
	}
	return storage.ErrNotFound
}

type fakeRag struct {
	chunks int
	usage  rag.EmbedUsage
	err    error
	calls  int
}

func (f *fakeRag) Ingest(_ context.Context, _, _, _, _ string, _ []byte, _ string) (int, rag.EmbedUsage, error) {
	f.calls++
	return f.chunks, f.usage, f.err
}

func (f *fakeRag) IngestWithKey(_ context.Context, _, _, _, _, _ string, _ []byte, _ string) (int, rag.EmbedUsage, error) {
	f.calls++
	return f.chunks, f.usage, f.err
}

type fakeVectors struct{ deleted []string }

func (f *fakeVectors) UpsertChunks(_ context.Context, _, _, _ string, _ []rag.Chunk, _ [][]float32) error {
	return nil
}
func (f *fakeVectors) DeleteDocument(_ context.Context, documentID string) error {
	f.deleted = append(f.deleted, documentID)
	return nil
}
func (f *fakeVectors) HybridSearch(_ context.Context, _, _ string, _ []float32, _ float64, _ int, _ []string) ([]rag.Scored, error) {
	return nil, nil
}
func (f *fakeVectors) ExpandRange(_ context.Context, _, _ string, _, _ int) ([]rag.Chunk, error) {
	return nil, nil
}

type fakeObjects struct {
	deleted []string
	stored  map[string][]byte
	onPut   func(key string) // test hook: runs mid-Put, before the bytes land
}

type nopReadSeekCloser struct {
	*bytes.Reader
}

func (nopReadSeekCloser) Close() error { return nil }

func (f *fakeObjects) Put(_ context.Context, key, _ string, r io.Reader, _ int64) error {
	if f.onPut != nil {
		f.onPut(key)
	}
	if f.stored == nil {
		f.stored = make(map[string][]byte)
	}
	b, _ := io.ReadAll(r)
	f.stored[key] = b
	return nil
}
func (f *fakeObjects) Delete(_ context.Context, key string) error {
	f.deleted = append(f.deleted, key)
	if f.stored != nil {
		delete(f.stored, key)
	}
	return nil
}
func (f *fakeObjects) List(_ context.Context, prefix string) ([]storage.ObjectInfo, error) {
	var out []storage.ObjectInfo
	for k, v := range f.stored {
		if strings.HasPrefix(k, prefix) {
			out = append(out, storage.ObjectInfo{Key: k, Size: int64(len(v)), LastModified: time.Now().Add(-48 * time.Hour)})
		}
	}
	return out, nil
}
func (f *fakeObjects) Get(_ context.Context, key string) (io.ReadSeekCloser, error) {
	if f.stored != nil {
		if b, ok := f.stored[key]; ok {
			return nopReadSeekCloser{bytes.NewReader(b)}, nil
		}
	}
	return nil, nil
}

// --- harness ---

func newDocsServer(t *testing.T, maxUpload int64) (http.Handler, string, *fakeDocs, *fakeRag, *fakeVectors, *fakeObjects) {
	t.Helper()
	return newDocsServerWith(t, maxUpload, nil)
}

func newDocsServerWith(t *testing.T, maxUpload int64, tweak func(*config.Config)) (http.Handler, string, *fakeDocs, *fakeRag, *fakeVectors, *fakeObjects) {
	t.Helper()
	tm, err := auth.NewTokenMaker(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{}
	cfg.RAG.MaxUploadBytes = maxUpload
	cfg.RAG.EmbeddingModel = "gemini-embedding-001"
	if tweak != nil {
		tweak(&cfg)
	}
	docs, fr, fv, fo := &fakeDocs{}, &fakeRag{}, &fakeVectors{}, &fakeObjects{}
	h := NewServer(ServerDeps{
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:     authtest.NewService(testSecret),
		Tokens:   tm,
		Profiles: newFakeProfiles(),
		Cfg:      cfg,
		Usage:    newFakeUsage(),
		Agent:    nil,
		RagSearch: func(_ context.Context, _, _ string, _ int, _ []string) ([]rag.Scored, rag.UsageReport, error) {
			return nil, rag.UsageReport{}, nil
		},
		RAG:     fr,
		Docs:    docs,
		Vectors: fv,
		Objects: fo,
	})
	token, _, err := tm.Issue("u-1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return h, token, docs, fr, fv, fo
}

func uploadDoc(t *testing.T, h http.Handler, token, filename, content string) *httptest.ResponseRecorder {
	t.Helper()
	var buf strings.Builder
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", filename)
	_, _ = fw.Write([]byte(content))
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, "/api/documents", strings.NewReader(buf.String()))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// --- tests ---

func TestUploadDocumentQueuesPending(t *testing.T) {
	h, token, docs, fr, _, fo := newDocsServer(t, 20<<20)
	rec := uploadDoc(t, h, token, "notes.md", "hello\n\nworld")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var got documentJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "pending" || got.Filename != "notes.md" {
		t.Fatalf("document: %+v", got)
	}
	// Ingestion is the worker's job: the request neither indexes nor blocks.
	if fr.calls != 0 {
		t.Fatalf("upload must not ingest inline, calls: %d", fr.calls)
	}
	if len(docs.rows) != 1 || docs.rows[0].Status != "pending" || docs.rows[0].ContentHash == "" {
		t.Fatalf("rows: %+v", docs.rows)
	}
	key := docs.rows[0].ObjectKey
	if !strings.HasPrefix(key, "u-1/") || !strings.HasSuffix(key, "/notes.md") {
		t.Fatalf("object key: %q", key)
	}
	if string(fo.stored[key]) != "hello\n\nworld" {
		t.Fatalf("original not stored: %q", fo.stored[key])
	}
}

// The pending row must stay unclaimable until the original is stored, and be
// released (claimable now) right after.
func TestUploadHoldsRowUntilOriginalStored(t *testing.T) {
	h, token, docs, _, _, fo := newDocsServer(t, 20<<20)
	var heldDuringPut bool
	fo.onPut = func(string) {
		if len(docs.rows) == 1 && docs.rows[0].NextAttemptAt.After(time.Now().Add(time.Minute)) {
			heldDuringPut = true
		}
	}
	if rec := uploadDoc(t, h, token, "notes.md", "hello"); rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if !heldDuringPut {
		t.Fatal("row was claimable while the original was still being stored")
	}
	if docs.rows[0].NextAttemptAt.After(time.Now().Add(time.Second)) {
		t.Fatalf("row still held after the original was stored: %v", docs.rows[0].NextAttemptAt)
	}
}

func TestUploadDocumentDuplicateRejected(t *testing.T) {
	h, token, docs, _, _, fo := newDocsServer(t, 20<<20)
	if rec := uploadDoc(t, h, token, "a.txt", "same bytes"); rec.Code != http.StatusAccepted {
		t.Fatalf("first: %d", rec.Code)
	}
	rec := uploadDoc(t, h, token, "renamed.txt", "same bytes")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "duplicate_document") || !strings.Contains(rec.Body.String(), `"existing"`) {
		t.Fatalf("body: %s", rec.Body.String())
	}
	if len(docs.rows) != 1 || len(fo.stored) != 1 {
		t.Fatalf("duplicate must not add a row or object: rows=%d objects=%d", len(docs.rows), len(fo.stored))
	}
}

func TestUploadDocumentQuotaRejected(t *testing.T) {
	h, token, docs, _, _, _ := newDocsServerWith(t, 20<<20, func(c *config.Config) { c.RAG.MaxDocsPerUser = 1 })
	if rec := uploadDoc(t, h, token, "a.txt", "one"); rec.Code != http.StatusAccepted {
		t.Fatalf("first: %d", rec.Code)
	}
	rec := uploadDoc(t, h, token, "b.txt", "two")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "quota_exceeded") {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if len(docs.rows) != 1 {
		t.Fatalf("rows: %d", len(docs.rows))
	}
}

func TestUploadDocumentQuotaBytes(t *testing.T) {
	h, token, _, _, _, _ := newDocsServerWith(t, 20<<20, func(c *config.Config) { c.RAG.MaxDocBytesPerUser = 5 })
	if rec := uploadDoc(t, h, token, "a.txt", "1234"); rec.Code != http.StatusAccepted {
		t.Fatalf("first: %d", rec.Code)
	}
	if rec := uploadDoc(t, h, token, "b.txt", "xy"); rec.Code != http.StatusForbidden {
		t.Fatalf("byte quota: %d", rec.Code)
	}
}

func TestRetryDocument(t *testing.T) {
	h, token, docs, _, _, _ := newDocsServer(t, 20<<20)
	_, _ = docs.Create(context.Background(), storage.Document{ID: "d1", UserID: "u-1", Status: "failed", Error: "boom", Attempts: 4})
	_, _ = docs.Create(context.Background(), storage.Document{ID: "d2", UserID: "u-1", Status: "ready"})
	_, _ = docs.Create(context.Background(), storage.Document{ID: "d3", UserID: "other", Status: "failed"})
	post := func(id string) *httptest.ResponseRecorder {
		req, _ := http.NewRequest(http.MethodPost, "/api/documents/"+id+"/retry", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := post("d1"); rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"pending"`) {
		t.Fatalf("retry failed doc: %d %s", rec.Code, rec.Body.String())
	}
	if rec := post("d2"); rec.Code != http.StatusConflict {
		t.Fatalf("retry ready doc: %d", rec.Code)
	}
	if rec := post("d3"); rec.Code != http.StatusNotFound {
		t.Fatalf("retry foreign doc: %d", rec.Code)
	}
}

func TestListDocumentsExcludesProjectFiles(t *testing.T) {
	h, token, docs, _, _, _ := newDocsServer(t, 20<<20)
	pid := "p1"
	_, _ = docs.Create(context.Background(), storage.Document{ID: "d1", UserID: "u-1", Filename: "lib.txt"})
	_, _ = docs.Create(context.Background(), storage.Document{ID: "d2", UserID: "u-1", Filename: "proj.txt", ProjectID: &pid})
	req, _ := http.NewRequest(http.MethodGet, "/api/documents", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "lib.txt") || strings.Contains(rec.Body.String(), "proj.txt") {
		t.Fatalf("library must hide project files: %s", rec.Body.String())
	}
}

func TestUploadDocumentTypeRejected(t *testing.T) {
	h, token, docs, fr, _, _ := newDocsServer(t, 20<<20)
	rec := uploadDoc(t, h, token, "evil.exe", "MZ")
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("status %d", rec.Code)
	}
	if fr.calls != 0 || len(docs.rows) != 0 {
		t.Fatal("rejected upload must not touch storage")
	}
}

func TestUploadDocumentOversize(t *testing.T) {
	h, token, docs, fr, _, _ := newDocsServer(t, 16)
	rec := uploadDoc(t, h, token, "big.txt", strings.Repeat("x", 17))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d", rec.Code)
	}
	if fr.calls != 0 || len(docs.rows) != 0 {
		t.Fatal("oversized upload must not reach the pipeline")
	}
}

func TestUploadDocumentDisabled(t *testing.T) {
	tm, _ := auth.NewTokenMaker(testSecret)
	h := NewServer(ServerDeps{
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:     authtest.NewService(testSecret),
		Tokens:   tm,
		Profiles: newFakeProfiles(),
		Usage:    newFakeUsage(),
	})
	token, _, _ := tm.Issue("u-1", time.Now())
	rec := uploadDoc(t, h, token, "a.txt", "x")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "rag_disabled") {
		t.Fatalf("body: %s", rec.Body.String())
	}
}

func TestListDocuments(t *testing.T) {
	h, token, docs, _, _, _ := newDocsServer(t, 20<<20)
	_, _ = docs.Create(context.Background(), storage.Document{ID: "d1", UserID: "u-1", Filename: "a.txt", CreatedAt: time.Now()})
	req, _ := http.NewRequest(http.MethodGet, "/api/documents", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"documents"`) || !strings.Contains(rec.Body.String(), "a.txt") {
		t.Fatalf("body: %s", rec.Body.String())
	}
}

func TestDeleteDocument(t *testing.T) {
	h, token, docs, _, fv, fo := newDocsServer(t, 20<<20)
	d, _ := docs.Create(context.Background(), storage.Document{ID: "d1", UserID: "u-1", ObjectKey: "u-1/d1/a.txt", Filename: "a.txt"})
	req, _ := http.NewRequest(http.MethodDelete, "/api/documents/"+d.ID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if len(fv.deleted) != 1 || fv.deleted[0] != "d1" {
		t.Fatalf("vector deletes: %v", fv.deleted)
	}
	if len(fo.deleted) != 2 || fo.deleted[0] != "u-1/d1/a.txt" || fo.deleted[1] != "u-1/d1/parsed.md" {
		t.Fatalf("object deletes: %v", fo.deleted)
	}
	if len(docs.deleted) != 1 || docs.deleted[0] != "d1" {
		t.Fatalf("row deletes: %v", docs.deleted)
	}
}

func TestDeleteDocumentCrossUser(t *testing.T) {
	h, token, docs, _, fv, fo := newDocsServer(t, 20<<20)
	_, _ = docs.Create(context.Background(), storage.Document{ID: "d1", UserID: "someone-else", ObjectKey: "x", Filename: "a.txt"})
	req, _ := http.NewRequest(http.MethodDelete, "/api/documents/d1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d", rec.Code)
	}
	if len(fv.deleted) != 0 || len(fo.deleted) != 0 || len(docs.deleted) != 0 {
		t.Fatal("cross-user delete must be a no-op")
	}
}

func TestHandleExtractTextCSV(t *testing.T) {
	h, token, _, _, _, _ := newDocsServer(t, 20<<20)
	rec := uploadDocToPath(t, h, "/api/extract-text", token, "table.csv", "Name,Age\nAlice,30\nBob,25")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var res struct {
		Filename string `json:"filename"`
		Text     string `json:"text"`
		Size     int64  `json:"size"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Filename != "table.csv" {
		t.Fatalf("filename: %s", res.Filename)
	}
	if !strings.Contains(res.Text, "| Name | Age |") || !strings.Contains(res.Text, "| Alice | 30 |") {
		t.Fatalf("extracted text: %s", res.Text)
	}
}

func TestUploadDocumentMultiFormat(t *testing.T) {
	h, token, docs, fr, _, _ := newDocsServer(t, 20<<20)
	rec := uploadDoc(t, h, token, "data.csv", "id,name\n1,alpha")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if fr.calls != 0 || len(docs.rows) != 1 {
		t.Fatalf("calls %d rows %d", fr.calls, len(docs.rows))
	}
}

func uploadDocToPath(t *testing.T, h http.Handler, path, token, filename, content string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	fw, err := w.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(fw, strings.NewReader(content)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	req, _ := http.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestGetDocumentContent(t *testing.T) {
	h, token, docs, fr, _, fo := newDocsServer(t, 20<<20)
	fr.chunks = 2
	uploadRec := uploadDoc(t, h, token, "sample.md", "# Sample Document\n\nThis is parsed markdown.")
	if uploadRec.Code != http.StatusAccepted {
		t.Fatalf("upload status %d: %s", uploadRec.Code, uploadRec.Body.String())
	}
	var uploaded documentJSON
	_ = json.Unmarshal(uploadRec.Body.Bytes(), &uploaded)

	// Save in fakeObjects so Get can read it
	_ = fo.Put(context.Background(), docs.rows[0].ObjectKey, "text/markdown", strings.NewReader("# Sample Document\n\nThis is parsed markdown."), 0)

	// Unauthenticated request should fail with 401
	reqUnauth, _ := http.NewRequest(http.MethodGet, "/api/documents/"+uploaded.ID+"/content", nil)
	recUnauth := httptest.NewRecorder()
	h.ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthorized, got %d", recUnauth.Code)
	}

	// Authenticated request should return content
	req, _ := http.NewRequest(http.MethodGet, "/api/documents/"+uploaded.ID+"/content", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var res struct {
		ID       string `json:"id"`
		Filename string `json:"filename"`
		Status   string `json:"status"`
		Text     string `json:"text"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Filename != "sample.md" || !strings.Contains(res.Text, "This is parsed markdown.") {
		t.Fatalf("unexpected content: %+v", res)
	}
}

func TestGetDocumentPage(t *testing.T) {
	h, token, docs, _, _, fo := newDocsServer(t, 20<<20)
	uploadRec := uploadDoc(t, h, token, "scan.pdf", "%PDF-1.4 stub")
	if uploadRec.Code != http.StatusAccepted {
		t.Fatalf("upload status %d: %s", uploadRec.Code, uploadRec.Body.String())
	}
	var uploaded documentJSON
	_ = json.Unmarshal(uploadRec.Body.Bytes(), &uploaded)
	pages := `[{"page":1,"text":"first page"},{"page":3,"text":"Total due 4200","ocr":true}]`
	_ = fo.Put(context.Background(), rag.PagesObjectKey(docs.rows[0].ObjectKey), "application/json", strings.NewReader(pages), 0)

	get := func(id, page, auth string) *httptest.ResponseRecorder {
		req, _ := http.NewRequest(http.MethodGet, "/api/documents/"+id+"/pages/"+page, nil)
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	if rec := get(uploaded.ID, "3", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated: %d", rec.Code)
	}
	rec := get(uploaded.ID, "3", token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var res struct {
		Page      int    `json:"page"`
		PageCount int    `json:"pageCount"`
		Text      string `json:"text"`
		OCR       bool   `json:"ocr"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res.Page != 3 || res.PageCount != 3 || res.Text != "Total due 4200" || !res.OCR {
		t.Fatalf("unexpected page: %+v", res)
	}
	if rec := get(uploaded.ID, "2", token); rec.Code != http.StatusNotFound {
		t.Fatalf("missing page: %d", rec.Code)
	}
	if rec := get(uploaded.ID, "0", token); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad page: %d", rec.Code)
	}
	if rec := get("no-such-doc", "1", token); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown doc: %d", rec.Code)
	}
}

// S-10: an upload whose whole multipart body exceeds the cap is refused with
// 413 by the MaxBytesReader before the form spills into temp files.
func TestUploadDocumentBodyCapRefusedEarly(t *testing.T) {
	h, token, _, _, _, _ := newDocsServer(t, 1<<20)
	content := strings.Repeat("a", (2<<20)+(128<<10)) // over the 1 MiB doc cap + 1 MiB framing headroom
	rec := uploadDoc(t, h, token, "big.md", content)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d, want 413: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "pending") {
		t.Fatal("oversized upload must not create a document row")
	}
}

// S-10: the extract-text endpoint caps its body at the 10 MiB form limit.
func TestExtractTextBodyCap413(t *testing.T) {
	h, token, _, _, _, _ := newDocsServer(t, 20<<20)
	rec := uploadDocToPath(t, h, "/api/extract-text", token, "big.csv", strings.Repeat("a", (12<<20)))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d, want 413", rec.Code)
	}
}
