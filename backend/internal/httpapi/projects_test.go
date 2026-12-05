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
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

type fakeProjects struct {
	rows map[string]storage.Project
}

func newFakeProjects() *fakeProjects {
	return &fakeProjects{rows: map[string]storage.Project{}}
}

func (f *fakeProjects) Create(_ context.Context, p storage.Project) (storage.Project, error) {
	p.ID = "p-" + p.Name
	p.CreatedAt = time.Now()
	p.UpdatedAt = time.Now()
	f.rows[p.ID] = p
	return p, nil
}

func (f *fakeProjects) Get(_ context.Context, id, userID string) (storage.Project, error) {
	p, ok := f.rows[id]
	if !ok || p.UserID != userID {
		return storage.Project{}, storage.ErrNotFound
	}
	return p, nil
}

func (f *fakeProjects) List(_ context.Context, userID string) ([]storage.Project, error) {
	var out []storage.Project
	for _, p := range f.rows {
		if p.UserID == userID {
			out = append(out, p)
		}
	}
	return out, nil
}

func (f *fakeProjects) Update(_ context.Context, id, userID string, patch storage.ProjectPatch) (storage.Project, error) {
	p, ok := f.rows[id]
	if !ok || p.UserID != userID {
		return storage.Project{}, storage.ErrNotFound
	}
	if patch.Name != nil {
		p.Name = *patch.Name
	}
	if patch.Description != nil {
		p.Description = *patch.Description
	}
	if patch.Instructions != nil {
		p.Instructions = *patch.Instructions
	}
	if patch.ClearTopP {
		p.DefaultTopP = nil
	} else if patch.TopP != nil {
		p.DefaultTopP = patch.TopP
	}
	if patch.MaxOutputTokens != nil {
		p.DefaultMaxOutputTokens = *patch.MaxOutputTokens
	}
	if patch.Reasoning != nil {
		p.DefaultReasoning = *patch.Reasoning
	}
	p.UpdatedAt = time.Now()
	f.rows[id] = p
	return p, nil
}

func (f *fakeProjects) Delete(_ context.Context, id, userID string) error {
	p, ok := f.rows[id]
	if !ok || p.UserID != userID {
		return storage.ErrNotFound
	}
	delete(f.rows, id)
	return nil
}

func authedJSONReq(method, path string, body any, userID string) *http.Request {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req.WithContext(withUser(req.Context(), userID))
}

func TestProjectsCRUD(t *testing.T) {
	pr := newFakeProjects()
	srv := &Server{deps: ServerDeps{Projects: pr}}

	// Create
	w := httptest.NewRecorder()
	r := authedJSONReq(http.MethodPost, "/api/projects", map[string]any{
		"name":         "Alpha",
		"description":  "First project",
		"instructions": "Be concise",
	}, "u-1")
	srv.handleCreateProject(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	var created projectDTO
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if created.Name != "Alpha" || created.ID != "p-Alpha" {
		t.Fatalf("unexpected project: %+v", created)
	}

	// List
	w = httptest.NewRecorder()
	r = authedJSONReq(http.MethodGet, "/api/projects", nil, "u-1")
	srv.handleListProjects(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	var listResp struct {
		Projects []projectDTO `json:"projects"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &listResp)
	if len(listResp.Projects) != 1 {
		t.Fatalf("expected 1 project, got %d", len(listResp.Projects))
	}

	// Get
	w = httptest.NewRecorder()
	r = authedJSONReq(http.MethodGet, "/api/projects/"+created.ID, nil, "u-1")
	r.SetPathValue("id", created.ID)
	srv.handleGetProject(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}

	// Patch
	w = httptest.NewRecorder()
	r = authedJSONReq(http.MethodPatch, "/api/projects/"+created.ID, map[string]any{
		"name": "Alpha Updated",
	}, "u-1")
	r.SetPathValue("id", created.ID)
	srv.handlePatchProject(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}

	// Delete
	w = httptest.NewRecorder()
	r = authedJSONReq(http.MethodDelete, "/api/projects/"+created.ID, nil, "u-1")
	r.SetPathValue("id", created.ID)
	srv.handleDeleteProject(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
}

func TestUploadProjectFileAuth(t *testing.T) {
	tm, err := auth.NewTokenMaker(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{}
	cfg.RAG.MaxUploadBytes = 20 << 20
	cfg.RAG.EmbeddingModel = "gemini-embedding-001"
	docs, fr, fv, fo := &fakeDocs{}, &fakeRag{}, &fakeVectors{}, &fakeObjects{}
	pr := newFakeProjects()
	created, _ := pr.Create(context.Background(), storage.Project{
		UserID: "u-1",
		Name:   "Test Project",
	})

	h := NewServer(ServerDeps{
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:     authtest.NewService(testSecret),
		Tokens:   tm,
		Profiles: newFakeProfiles(),
		Cfg:      cfg,
		Usage:    newFakeUsage(),
		RAG:      fr,
		Docs:     docs,
		Vectors:  fv,
		Objects:  fo,
		Projects: pr,
	})

	token, _, err := tm.Issue("u-1", time.Now())
	if err != nil {
		t.Fatal(err)
	}

	// 1. Without auth header -> 401 Unauthorized
	var buf strings.Builder
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "notes.md")
	_, _ = fw.Write([]byte("hello world"))
	_ = mw.Close()

	req, _ := http.NewRequest(http.MethodPost, "/api/projects/"+created.ID+"/files", strings.NewReader(buf.String()))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthorized without auth header, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. With auth header -> 202 Accepted
	buf.Reset()
	mw = multipart.NewWriter(&buf)
	fw, _ = mw.CreateFormFile("file", "notes.md")
	_, _ = fw.Write([]byte("hello world"))
	_ = mw.Close()

	req, _ = http.NewRequest(http.MethodPost, "/api/projects/"+created.ID+"/files", strings.NewReader(buf.String()))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 accepted with auth header, got %d: %s", rec.Code, rec.Body.String())
	}
	var doc documentJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Filename != "notes.md" {
		t.Fatalf("expected notes.md, got %q", doc.Filename)
	}

	// 3. For nonexistent project -> 404 Not Found
	buf.Reset()
	mw = multipart.NewWriter(&buf)
	fw, _ = mw.CreateFormFile("file", "notes.md")
	_, _ = fw.Write([]byte("hello world"))
	_ = mw.Close()

	req, _ = http.NewRequest(http.MethodPost, "/api/projects/nonexistent/files", strings.NewReader(buf.String()))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 not found for nonexistent project, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestListProjectFilesEmptyProjectDoesNotFallBack(t *testing.T) {
	p1 := "p-1"
	docs := &fakeDocs{rows: []storage.Document{
		{ID: "d1", UserID: "u-1", Filename: "global.txt", Status: "ready"},
		{ID: "d2", UserID: "u-1", ProjectID: &p1, Filename: "project.txt", Status: "ready"},
	}}
	srv := &Server{deps: ServerDeps{Docs: docs}}

	list := func(projectID string) []documentJSON {
		r := httptest.NewRequest(http.MethodGet, "/api/projects/"+projectID+"/files", nil)
		r.SetPathValue("id", projectID)
		r = r.WithContext(withUser(r.Context(), "u-1"))
		w := httptest.NewRecorder()
		srv.handleListProjectFiles(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", w.Code, w.Body.String())
		}
		var resp struct {
			Files []documentJSON `json:"files"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return resp.Files
	}

	if got := list(p1); len(got) != 1 || got[0].ID != "d2" {
		t.Fatalf("project files: %+v", got)
	}
	if got := list("p-empty"); len(got) != 0 {
		t.Fatalf("empty project must not fall back to global files: %+v", got)
	}
}

func newProjectPurgeServer(t *testing.T, docs *fakeDocs, fv *fakeVectors, fo *fakeObjects, pr *fakeProjects) *Server {
	t.Helper()
	return &Server{deps: ServerDeps{
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		RAG: &fakeRag{}, Docs: docs, Vectors: fv, Objects: fo, Projects: pr,
	}}
}

// Deleting a project purges its documents AND its conversations'
// attachments (rows the SQL cascade removes), after the project row is gone.
func TestDeleteProjectPurgesAttachmentsAndDocuments(t *testing.T) {
	pr := newFakeProjects()
	p, _ := pr.Create(context.Background(), storage.Project{UserID: "u-1", Name: "P"})
	conv, other := "c-1", "c-other"
	docs := &fakeDocs{
		convProject: map[string]string{conv: p.ID, other: "different-project"},
		rows: []storage.Document{
			{ID: "att", UserID: "u-1", ConversationID: &conv, ObjectKey: "u-1/conversations/c-1/att/a.txt"},
			{ID: "pdoc", UserID: "u-1", ProjectID: &p.ID, ObjectKey: "u-1/projects/" + p.ID + "/pdoc/b.txt"},
			{ID: "keep", UserID: "u-1", ConversationID: &other, ObjectKey: "u-1/conversations/c-other/keep/c.txt"},
		},
	}
	fv, fo := &fakeVectors{}, &fakeObjects{}
	srv := newProjectPurgeServer(t, docs, fv, fo, pr)

	w := httptest.NewRecorder()
	r := authedJSONReq(http.MethodDelete, "/api/projects/"+p.ID, nil, "u-1")
	r.SetPathValue("id", p.ID)
	srv.handleDeleteProject(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("status = %d", w.Code)
	}
	gotVec := map[string]bool{}
	for _, id := range fv.deleted {
		gotVec[id] = true
	}
	if !gotVec["att"] || !gotVec["pdoc"] || gotVec["keep"] {
		t.Fatalf("vectors purged: %v", fv.deleted)
	}
	gotObj := map[string]bool{}
	for _, k := range fo.deleted {
		gotObj[k] = true
	}
	if !gotObj["u-1/conversations/c-1/att/a.txt"] || !gotObj["u-1/projects/"+p.ID+"/pdoc/b.txt"] || gotObj["u-1/conversations/c-other/keep/c.txt"] {
		t.Fatalf("objects purged: %v", fo.deleted)
	}
}

// A project delete that fails must not purge anything: the project keeps
// documents whose data is still intact.
func TestDeleteProjectFailureDoesNotPurge(t *testing.T) {
	pr := newFakeProjects() // project never created: Delete returns ErrNotFound
	proj := "ghost"
	docs := &fakeDocs{rows: []storage.Document{{ID: "pdoc", UserID: "u-1", ProjectID: &proj, ObjectKey: "u-1/projects/ghost/pdoc/b.txt"}}}
	fv, fo := &fakeVectors{}, &fakeObjects{}
	srv := newProjectPurgeServer(t, docs, fv, fo, pr)
	w := httptest.NewRecorder()
	r := authedJSONReq(http.MethodDelete, "/api/projects/ghost", nil, "u-1")
	r.SetPathValue("id", "ghost")
	srv.handleDeleteProject(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d", w.Code)
	}
	if len(fv.deleted) != 0 || len(fo.deleted) != 0 {
		t.Fatalf("purged despite failed delete: %v %v", fv.deleted, fo.deleted)
	}
}
