package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem/model"
)

type botMemEnv struct {
	srv  *Server
	bots *fakeBots
	mems *fakeBotMemories
	a, b storage.Bot
}

func newBotMemEnv(t *testing.T, capBytes int) *botMemEnv {
	t.Helper()
	bots := newFakeBots()
	mems := newFakeBotMemories()
	srv := newBotTestServer(bots, newFakeConvos(newFakeMsgs()), mems, 20)
	srv.deps.Cfg = config.Config{MaxBotsPerUser: 20, BotMemoryMaxBytes: capBytes}
	a, err := bots.Create(context.Background(), storage.Bot{UserID: "u-1", Name: "Scout"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := bots.Create(context.Background(), storage.Bot{UserID: "u-1", Name: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	return &botMemEnv{srv: srv, bots: bots, mems: mems, a: a, b: b}
}

func (e *botMemEnv) do(h http.HandlerFunc, method, botID, memID string, body any) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := authedJSONReq(method, "/api/bots/x/memories", body, "u-1")
	req.SetPathValue("id", botID)
	if memID != "" {
		req.SetPathValue("memoryId", memID)
	}
	h(rec, req)
	return rec
}

func TestBotMemoryAPICreateEditListDownload(t *testing.T) {
	e := newBotMemEnv(t, 100)

	rec := e.do(e.srv.handleCreateBotMemory, http.MethodPost, e.a.ID, "", map[string]string{"content": "  Prefers   bullet lists "})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	var created botMemoryDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.Content != "Prefers bullet lists" || created.Bytes != len("Prefers bullet lists") {
		t.Fatalf("created: %+v", created)
	}

	// Edit rewrites in place.
	rec = e.do(e.srv.handleUpdateBotMemory, http.MethodPatch, e.a.ID, created.ID, map[string]string{"content": "Prefers numbered lists"})
	if rec.Code != http.StatusOK {
		t.Fatalf("edit: %d %s", rec.Code, rec.Body.String())
	}

	rec = e.do(e.srv.handleListBotMemories, http.MethodGet, e.a.ID, "", nil)
	var list botMemoryListDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	if len(list.Memories) != 1 || list.Memories[0].Content != "Prefers numbered lists" || list.CapBytes != 100 || list.UsedBytes != len("Prefers numbered lists") {
		t.Fatalf("list: %+v", list)
	}

	// Validation: empty, too long, over the cap (409, nothing evicted).
	if rec = e.do(e.srv.handleCreateBotMemory, http.MethodPost, e.a.ID, "", map[string]string{"content": "   "}); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty: %d", rec.Code)
	}
	if rec = e.do(e.srv.handleCreateBotMemory, http.MethodPost, e.a.ID, "", map[string]string{"content": strings.Repeat("x", 101)}); rec.Code != http.StatusBadRequest {
		t.Fatalf("too long for cap: %d", rec.Code)
	}
	if rec = e.do(e.srv.handleCreateBotMemory, http.MethodPost, e.a.ID, "", map[string]string{"content": strings.Repeat("y", 90)}); rec.Code != http.StatusConflict {
		t.Fatalf("over cap: want 409, got %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := e.mems.List(context.Background(), "u-1", e.a.ID); len(got) != 1 {
		t.Fatalf("a refused hand edit must not evict: %+v", got)
	}

	// Download: MEMORY.md attachment.
	rec = e.do(e.srv.handleDownloadBotMemory, http.MethodGet, e.a.ID, "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Disposition"), `attachment; filename="MEMORY.md"`) {
		t.Fatalf("download: %d %v", rec.Code, rec.Header())
	}
	if body := rec.Body.String(); !strings.HasPrefix(body, "# Scout memory\n\n") || !strings.Contains(body, "- Prefers numbered lists\n") {
		t.Fatalf("download body: %q", body)
	}
}

func TestBotMemoryAPIScopeBoundaries(t *testing.T) {
	e := newBotMemEnv(t, 0)
	other, _ := e.mems.Add(context.Background(), storage.BotMemory{BotID: e.b.ID, UserID: "u-1", Content: "other bot's note"})

	// Bot A's endpoints cannot edit or delete bot B's note by id.
	if rec := e.do(e.srv.handleUpdateBotMemory, http.MethodPatch, e.a.ID, other.ID, map[string]string{"content": "hijack"}); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-bot edit: want 404, got %d", rec.Code)
	}
	if rec := e.do(e.srv.handleDeleteBotMemory, http.MethodDelete, e.a.ID, other.ID, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-bot delete: want 404, got %d", rec.Code)
	}
	// Another user's bot id is a 404 on every endpoint.
	for name, h := range map[string]http.HandlerFunc{
		"list": e.srv.handleListBotMemories, "download": e.srv.handleDownloadBotMemory,
		"create": e.srv.handleCreateBotMemory,
	} {
		rec := httptest.NewRecorder()
		req := authedJSONReq(http.MethodPost, "/x", map[string]string{"content": "x"}, "u-2")
		req.SetPathValue("id", e.a.ID)
		h(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s as another user: want 404, got %d", name, rec.Code)
		}
	}
	if got, _ := e.mems.List(context.Background(), "u-1", e.b.ID); len(got) != 1 || got[0].Content != "other bot's note" {
		t.Fatalf("bot B notes changed: %+v", got)
	}
}

func TestBotMemoryOpsRememberReplaceEvictForget(t *testing.T) {
	e := newBotMemEnv(t, 60)
	ops := e.srv.botMemoryOpsFor("u-1")
	ctx := context.Background()

	r1, err := ops.Remember(ctx, e.a.ID, "likes tea", "")
	if err != nil || r1.Replaced {
		t.Fatalf("remember: %+v %v", r1, err)
	}
	// Rewrite by short id instead of duplicating.
	r2, err := ops.Remember(ctx, e.a.ID, "likes coffee", "["+r1.Note.ShortID()+"]")
	if err != nil || !r2.Replaced || r2.Note.ID != r1.Note.ID {
		t.Fatalf("replace: %+v %v", r2, err)
	}
	// An unknown id is a model-retryable rejection.
	var rej *chat.BotMemoryRejected
	if _, err := ops.Remember(ctx, e.a.ID, "x", "nope"); !errors.As(err, &rej) {
		t.Fatalf("unknown id: %v", err)
	}
	// An over-long note is retryable too.
	if _, err := ops.Remember(ctx, e.a.ID, strings.Repeat("z", 200), ""); !errors.As(err, &rej) {
		t.Fatalf("too long: %v", err)
	}

	// Overflowing the 60-byte cap evicts the oldest, never the new note.
	for i, f := range []string{"fact one is here ok", "fact two is here ok", "fact three is here ok"} {
		res, err := ops.Remember(ctx, e.a.ID, f, "")
		if err != nil {
			t.Fatalf("fill %d: %v", i, err)
		}
		if res.UsedBytes > 60 {
			t.Fatalf("cap exceeded: %+v", res)
		}
	}
	all, _ := e.mems.List(ctx, "u-1", e.a.ID)
	if storage.BotMemoryBytes(all) > 60 {
		t.Fatalf("over cap: %+v", all)
	}
	if all[0].Content != "fact three is here ok" {
		t.Fatalf("newest must survive: %+v", all)
	}
	for _, m := range all {
		if m.Content == "likes coffee" {
			t.Fatalf("oldest note should have been evicted: %+v", all)
		}
	}

	// Forget by id; unknown ids are retryable.
	note, err := ops.Forget(ctx, e.a.ID, chat.ShortNoteID(all[0].ID))
	if err != nil || note.Content != all[0].Content {
		t.Fatalf("forget: %+v %v", note, err)
	}
	if _, err := ops.Forget(ctx, e.a.ID, chat.ShortNoteID(all[0].ID)); !errors.As(err, &rej) {
		t.Fatalf("second forget: %v", err)
	}
}

// TestBotMemoryToolsScopedToRunBot drives the registered tools the way a run
// does: the bot id comes from deps, so bot B's tools can neither read, rewrite
// nor forget bot A's notes, and no bot run ever writes the shared memory.
func TestBotMemoryToolsScopedToRunBot(t *testing.T) {
	e := newBotMemEnv(t, 0)
	shared := newFakeMemories()
	e.srv.deps.Memories = shared
	ctx := context.Background()

	aNote, _ := e.mems.Add(ctx, storage.BotMemory{BotID: e.a.ID, UserID: "u-1", Content: "A private"})

	depsB := e.srv.buildDeps("u-1", "c-1", "", nil, nil, &e.b)
	if depsB.BotID != e.b.ID || depsB.BotMemory == nil {
		t.Fatalf("bot deps not wired: %+v", depsB)
	}
	call := func(deps chat.Deps, name, args string) (string, error) {
		tools, err := e.srv.userTools(ctx, "u-1", false, &storage.Bot{ID: deps.BotID})
		if err != nil {
			t.Fatal(err)
		}
		for _, tl := range tools {
			if tl.Name == name {
				out, err := tl.Exec(ctx, deps, json.RawMessage(args))
				return out.Text, err
			}
		}
		t.Fatalf("tool %q not registered for a bot run", name)
		return "", nil
	}

	out, err := call(depsB, "remember", `{"fact":"B fact"}`)
	if err != nil || !strings.Contains(out, "Saved to your memory") {
		t.Fatalf("remember: %q %v", out, err)
	}
	var retry *model.ModelRetry
	if _, err := call(depsB, "remember", `{"fact":"hijack","replaces":"`+chat.ShortNoteID(aNote.ID)+`"}`); !errors.As(err, &retry) {
		t.Fatalf("cross-bot replace: %v", err)
	}
	if _, err := call(depsB, "forget", `{"id":"`+chat.ShortNoteID(aNote.ID)+`"}`); !errors.As(err, &retry) {
		t.Fatalf("cross-bot forget: %v", err)
	}
	if got, _ := e.mems.List(ctx, "u-1", e.a.ID); len(got) != 1 || got[0].Content != "A private" {
		t.Fatalf("bot A notes touched: %+v", got)
	}
	if mems, _ := shared.List(ctx, "u-1"); len(mems) != 0 {
		t.Fatalf("a bot run wrote the shared memory: %+v", mems)
	}

	// Plain conversations keep writing the shared memory and get no forget tool.
	plain, err := e.srv.userTools(ctx, "u-1", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tl := range plain {
		names[tl.Name] = true
	}
	if !names["remember"] || names["forget"] {
		t.Fatalf("plain conversation tools: remember=%v forget=%v", names["remember"], names["forget"])
	}
	depsPlain := e.srv.buildDeps("u-1", "c-2", "", nil, nil, nil)
	if depsPlain.BotMemory != nil || depsPlain.SaveMemory == nil {
		t.Fatalf("plain deps must use the shared memory: %+v", depsPlain)
	}
}

func TestBotRunInjectsOwnAndSharedMemoryBounded(t *testing.T) {
	e := newBotMemEnv(t, 300)
	ctx := context.Background()
	shared := newFakeMemories()
	_, _, _ = shared.Create(ctx, "u-1", storage.NewMemory{Content: "User is called Sam"})
	e.srv.deps.Memories = shared

	_, _ = e.mems.Add(ctx, storage.BotMemory{BotID: e.a.ID, UserID: "u-1", Content: "A likes charts"})
	_, _ = e.mems.Add(ctx, storage.BotMemory{BotID: e.b.ID, UserID: "u-1", Content: "B SECRET"})
	for i := 0; i < 30; i++ { // far more than the 300-byte cap allows
		_, _ = e.mems.Add(ctx, storage.BotMemory{BotID: e.a.ID, UserID: "u-1", Content: "filler note number " + strings.Repeat("x", 30)})
	}

	botID := e.a.ID
	spec := e.srv.runSpecFor(ctx, storage.Conversation{ID: "c", UserID: "u-1", BotID: &botID})
	p := spec.SystemPrompt

	if !strings.Contains(p, "[Shared memory") || !strings.Contains(p, "User is called Sam") {
		t.Fatalf("shared memory missing or unlabeled:\n%s", p)
	}
	if !strings.Contains(p, `<bot_memory scope="private" cap_bytes="300">`) || !strings.Contains(p, "</bot_memory>") {
		t.Fatalf("bot memory block missing:\n%s", p)
	}
	if strings.Contains(p, "B SECRET") {
		t.Fatalf("another bot's notes leaked into the prompt:\n%s", p)
	}
	block := p[strings.Index(p, "<bot_memory"):strings.Index(p, "</bot_memory>")]
	if n := strings.Count(block, "- ["); n < 1 || n > 8 {
		t.Fatalf("block must be bounded by the 300-byte cap, got %d notes:\n%s", n, block)
	}
	if strings.Index(p, "[Shared memory") > strings.Index(p, "<bot_memory") {
		t.Fatal("shared memory block should lead the bot's own notes")
	}

	// A plain conversation still gets the "[User memory]" label and no bot block.
	plain := e.srv.runSpecFor(ctx, storage.Conversation{ID: "c2", UserID: "u-1", Model: "m"})
	if !strings.Contains(plain.SystemPrompt, "[User memory]") || strings.Contains(plain.SystemPrompt, "bot_memory") {
		t.Fatalf("plain prompt: %s", plain.SystemPrompt)
	}
}
