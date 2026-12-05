package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem/model"
)

func memJSON(t *testing.T, rec *httptest.ResponseRecorder) storage.Memory {
	t.Helper()
	var m storage.Memory
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return m
}

func TestMemoryEditPinAndDedupe(t *testing.T) {
	msgs := newFakeMsgs()
	h, token := newHandlerServer(t, newTestAgent(t, scriptedPongModel()), newFakeConvos(msgs), msgs, newFakeUsage())
	post := func(body map[string]any) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, reqJSONAuthed(http.MethodPost, "/api/memories", token, body))
		return rec
	}

	rec := post(map[string]any{"content": "Likes tea"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d", rec.Code)
	}
	created := memJSON(t, rec)
	if created.Scope != "global" || created.Status != "active" || created.Pinned {
		t.Fatalf("defaults: %+v", created)
	}

	// Same fact (case/whitespace-insensitive) merges, pin sticks.
	rec = post(map[string]any{"content": "  likes   TEA ", "pinned": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("dup: %d", rec.Code)
	}
	if m := memJSON(t, rec); m.ID != created.ID || !m.Pinned {
		t.Fatalf("expected merge into %s pinned: %+v", created.ID, m)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqJSONAuthed(http.MethodPatch, "/api/memories/"+created.ID, token,
		map[string]any{"content": "Likes green tea", "pinned": false}))
	if rec.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body.String())
	}
	if m := memJSON(t, rec); m.Content != "Likes green tea" || m.Pinned {
		t.Fatalf("patched: %+v", m)
	}

	for _, tc := range []struct {
		name string
		id   string
		body map[string]any
		want int
	}{
		{"missing", "nope", map[string]any{"pinned": true}, http.StatusNotFound},
		{"empty content", created.ID, map[string]any{"content": " "}, http.StatusBadRequest},
		{"bad status", created.ID, map[string]any{"status": "proposed"}, http.StatusBadRequest},
		{"project scope needs project", created.ID, map[string]any{"scope": "project"}, http.StatusBadRequest},
		{"unknown project", created.ID, map[string]any{"scope": "project", "projectId": "p-x"}, http.StatusBadRequest},
	} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, reqJSONAuthed(http.MethodPatch, "/api/memories/"+tc.id, token, tc.body))
		if rec.Code != tc.want {
			t.Errorf("%s: got %d want %d (%s)", tc.name, rec.Code, tc.want, rec.Body.String())
		}
	}
}

func TestMemoryExportImportRoundTrip(t *testing.T) {
	msgs := newFakeMsgs()
	h, token := newHandlerServer(t, newTestAgent(t, scriptedPongModel()), newFakeConvos(msgs), msgs, newFakeUsage())
	for _, c := range []string{"Fact A", "Fact B"} {
		h.ServeHTTP(httptest.NewRecorder(), reqJSONAuthed(http.MethodPost, "/api/memories", token,
			map[string]any{"content": c, "pinned": c == "Fact A"}))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/memories/export", token))
	if rec.Code != http.StatusOK {
		t.Fatalf("export: %d", rec.Code)
	}
	var exp struct {
		Version  int                `json:"version"`
		Memories []memoryExportItem `json:"memories"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &exp); err != nil || exp.Version != 1 || len(exp.Memories) != 2 {
		t.Fatalf("export body: %s", rec.Body.String())
	}

	// Import the export plus one new, one blank and one foreign-project entry.
	items := append([]map[string]any{}, map[string]any{"content": "fact a"}, map[string]any{"content": "Fact C"},
		map[string]any{"content": "  "}, map[string]any{"content": "X", "scope": "project", "projectId": "foreign"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqJSONAuthed(http.MethodPost, "/api/memories/import", token, map[string]any{"memories": items}))
	if rec.Code != http.StatusOK {
		t.Fatalf("import: %d %s", rec.Code, rec.Body.String())
	}
	var res map[string]int
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res["created"] != 1 || res["merged"] != 1 || res["skipped"] != 2 {
		t.Fatalf("import result: %v", res)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqJSONAuthed(http.MethodPost, "/api/memories/import", token, map[string]any{"memories": []any{}}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty import: %d", rec.Code)
	}
}

func TestMemoryInjectionScopeIsolationAndPinnedFirst(t *testing.T) {
	ctx := context.Background()
	mems := newFakeMemories()
	pA, pB := "proj-a", "proj-b"
	add := func(in storage.NewMemory) { _, _, _ = mems.Create(ctx, "u-1", in) }
	add(storage.NewMemory{Content: "global recent"})
	add(storage.NewMemory{Content: "global pinned", Pinned: true})
	add(storage.NewMemory{Content: "only in A", Scope: "project", ProjectID: &pA})
	add(storage.NewMemory{Content: "only in B", Scope: "project", ProjectID: &pB})
	add(storage.NewMemory{Content: "unreviewed proposal", Status: storage.MemoryProposed})
	_, _, _ = mems.Create(ctx, "u-2", storage.NewMemory{Content: "other user's"})

	s := &Server{deps: ServerDeps{Memories: mems}}
	spec := s.runSpecFor(ctx, storage.Conversation{UserID: "u-1", Model: "m", ProjectID: &pA})
	p := spec.SystemPrompt
	for _, want := range []string{"global recent", "global pinned", "only in A"} {
		if !strings.Contains(p, want) {
			t.Errorf("missing %q in %q", want, p)
		}
	}
	for _, bad := range []string{"only in B", "unreviewed proposal", "other user's"} {
		if strings.Contains(p, bad) {
			t.Errorf("leaked %q in %q", bad, p)
		}
	}
	if strings.Index(p, "global pinned") > strings.Index(p, "global recent") {
		t.Errorf("pinned must come first: %q", p)
	}

	// No-project conversations see no project memories.
	spec = s.runSpecFor(ctx, storage.Conversation{UserID: "u-1", Model: "m"})
	if strings.Contains(spec.SystemPrompt, "only in A") {
		t.Errorf("project memory leaked into project-less run")
	}
}

func TestMemoryBlockRespectsBudget(t *testing.T) {
	var mems []storage.Memory
	for i := 0; i < 50; i++ {
		mems = append(mems, storage.Memory{Content: fmt.Sprintf("fact number %02d %s", i, strings.Repeat("x", 80))})
	}
	full := memoryBlock(mems, 1<<30)
	small := memoryBlock(mems, 100)
	if len(small) == 0 || len(small) >= len(full) {
		t.Fatalf("budget not applied: small=%d full=%d", len(small), len(full))
	}
	if !strings.HasPrefix(small, "- fact number 00") {
		t.Fatalf("earliest (pinned-first) memories must win: %q", small)
	}
	if memoryBlock(mems, 1) != "" {
		t.Fatal("nothing fits -> empty block")
	}
}

type fakeMemoryExtractor struct {
	facts []string
	err   error
	known []string
	user  string
}

func (f *fakeMemoryExtractor) ModelName() string { return "capture-model" }
func (f *fakeMemoryExtractor) Extract(_ context.Context, user, _ string, known []string) ([]string, model.Usage, error) {
	f.user, f.known = user, known
	return f.facts, model.Usage{InputTokens: 10, OutputTokens: 2}, f.err
}

func TestCaptureMemoriesProposesForReview(t *testing.T) {
	ctx := context.Background()
	msgs := newFakeMsgs()
	convs := newFakeConvos(msgs)
	usage := newFakeUsage()
	mems := newFakeMemories()
	_, _, _ = mems.Create(ctx, "u-1", storage.NewMemory{Content: "Lives in Oslo"})
	ex := &fakeMemoryExtractor{facts: []string{"Prefers metric units", "lives in oslo"}}
	s := &Server{deps: ServerDeps{
		Cfg: config.Config{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Convos: convs, Msgs: msgs, Usage: usage, Memories: mems, MemoryCapture: ex,
	}}

	conv := convs.mustCreate("u-1", "hello")
	uid, _ := msgs.Add(ctx, storage.Message{ConversationID: conv.ID, UserID: "u-1", Role: "user", Content: "I use metric units"})
	aid, _ := msgs.Add(ctx, storage.Message{ConversationID: conv.ID, UserID: "u-1", Role: "assistant", Content: "Noted", ParentID: uid})
	_ = convs.SetActiveLeaf(ctx, conv.ID, "u-1", aid)

	s.captureMemories("u-1", conv.ID)

	if ex.user != "I use metric units" || len(ex.known) != 1 {
		t.Fatalf("extractor input: user=%q known=%v", ex.user, ex.known)
	}
	list, _ := mems.List(ctx, "u-1")
	if len(list) != 2 {
		t.Fatalf("expected the existing memory + 1 proposal (dup merged): %+v", list)
	}
	var proposal storage.Memory
	for _, m := range list {
		if m.Content == "Prefers metric units" {
			proposal = m
		}
	}
	if proposal.Status != storage.MemoryProposed || proposal.Source != "auto" {
		t.Fatalf("proposal: %+v", proposal)
	}
	if ev := eventsFor(usage.events, "memory_capture"); len(ev) != 1 || ev[0].Model != "capture-model" {
		t.Fatalf("usage: %+v", ev)
	}
	// Proposals stay out of the prompt until accepted.
	if spec := s.runSpecFor(ctx, storage.Conversation{UserID: "u-1", Model: "m"}); strings.Contains(spec.SystemPrompt, "metric") {
		t.Fatal("unreviewed proposal injected")
	}

	// Bot conversations are skipped.
	botID := "b-1"
	bc, _ := convs.Create(ctx, "u-1", "bot", storage.ConversationPatch{BotID: &botID})
	ex.facts = []string{"bot fact"}
	s.captureMemories("u-1", bc.ID)
	if list, _ := mems.List(ctx, "u-1"); len(list) != 2 {
		t.Fatalf("bot conversation captured: %+v", list)
	}
}

func TestCaptureMemoriesExtractorErrorIsFailOpen(t *testing.T) {
	ctx := context.Background()
	msgs := newFakeMsgs()
	convs := newFakeConvos(msgs)
	mems := newFakeMemories()
	s := &Server{deps: ServerDeps{
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Convos: convs, Msgs: msgs, Usage: newFakeUsage(), Memories: mems,
		MemoryCapture: &fakeMemoryExtractor{err: fmt.Errorf("boom")},
	}}
	conv := convs.mustCreate("u-1", "hello")
	uid, _ := msgs.Add(ctx, storage.Message{ConversationID: conv.ID, UserID: "u-1", Role: "user", Content: "hi"})
	_ = convs.SetActiveLeaf(ctx, conv.ID, "u-1", uid)
	s.captureMemories("u-1", conv.ID)
	if list, _ := mems.List(ctx, "u-1"); len(list) != 0 {
		t.Fatalf("unexpected memories: %+v", list)
	}
}
