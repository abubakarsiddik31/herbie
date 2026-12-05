package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth/authtest"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem/model"
)

// fakeSkills mirrors storage.Skills in memory: per-user scoping, the
// per-user limit, and case-insensitive unique names.
type fakeSkills struct {
	mu   sync.Mutex
	rows map[string]storage.Skill
	seq  int
}

func newFakeSkills() *fakeSkills { return &fakeSkills{rows: map[string]storage.Skill{}} }

var _ SkillStore = (*fakeSkills)(nil)

func (f *fakeSkills) Create(_ context.Context, sk storage.Skill, limit int) (storage.Skill, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.rows {
		if r.UserID == sk.UserID {
			n++
			if strings.EqualFold(r.Name, sk.Name) {
				return storage.Skill{}, storage.ErrDuplicate
			}
		}
	}
	if limit > 0 && n >= limit {
		return storage.Skill{}, storage.ErrSkillLimit
	}
	f.seq++
	sk.ID = fmt.Sprintf("sk-%d", f.seq)
	if sk.Source == "" {
		sk.Source = storage.SkillSourceUser
	}
	sk.CreatedAt, sk.UpdatedAt = time.Now(), time.Now()
	f.rows[sk.ID] = sk
	return sk, nil
}

func (f *fakeSkills) list(userID string, onlyEnabled bool) []storage.Skill {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []storage.Skill
	for _, r := range f.rows {
		if r.UserID == userID && (!onlyEnabled || r.Enabled) {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (f *fakeSkills) List(_ context.Context, userID string) ([]storage.Skill, error) {
	return f.list(userID, false), nil
}

func (f *fakeSkills) ListEnabled(_ context.Context, userID string) ([]storage.Skill, error) {
	return f.list(userID, true), nil
}

func (f *fakeSkills) Get(_ context.Context, id, userID string) (storage.Skill, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.rows[id]
	if !ok || r.UserID != userID {
		return storage.Skill{}, storage.ErrNotFound
	}
	return r, nil
}

func (f *fakeSkills) Update(_ context.Context, id, userID string, p storage.SkillPatch) (storage.Skill, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.rows[id]
	if !ok || r.UserID != userID {
		return storage.Skill{}, storage.ErrNotFound
	}
	if p.Name != nil {
		for _, o := range f.rows {
			if o.ID != id && o.UserID == userID && strings.EqualFold(o.Name, *p.Name) {
				return storage.Skill{}, storage.ErrDuplicate
			}
		}
		r.Name = *p.Name
	}
	if p.Description != nil {
		r.Description = *p.Description
	}
	if p.Steps != nil {
		r.Steps = *p.Steps
	}
	if p.Enabled != nil {
		r.Enabled = *p.Enabled
	}
	r.UpdatedAt = time.Now()
	f.rows[id] = r
	return r, nil
}

func (f *fakeSkills) Delete(_ context.Context, id, userID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.rows[id]
	if !ok || r.UserID != userID {
		return storage.ErrNotFound
	}
	delete(f.rows, id)
	return nil
}

func (f *fakeSkills) Count(_ context.Context, userID string) (int, error) {
	return len(f.list(userID, false)), nil
}

func newSkillServer(t *testing.T, skills SkillStore) (http.Handler, string) {
	t.Helper()
	tm, err := auth.NewTokenMaker(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	h := NewServer(ServerDeps{
		Cfg:    config.Config{},
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:   authtest.NewService(testSecret),
		Tokens: tm,
		Skills: skills,
	})
	token, _, err := tm.Issue("u-1", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return h, token
}

func decodeSkill(t *testing.T, body []byte) skillDTO {
	t.Helper()
	var dto skillDTO
	if err := json.Unmarshal(body, &dto); err != nil {
		t.Fatal(err)
	}
	return dto
}

func TestSkillsCRUD(t *testing.T) {
	h, token := newSkillServer(t, newFakeSkills())

	rec := doAuthed(t, h, token, http.MethodPost, "/api/skills", map[string]any{
		"name": "Weekly Expense Report", "description": "File the weekly expenses", "steps": "1. collect receipts\n2. file",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	created := decodeSkill(t, rec.Body.Bytes())
	if created.ID == "" || created.Name != "weekly-expense-report" || created.Source != "user" || !created.Enabled {
		t.Fatalf("created = %+v", created)
	}

	rec = doAuthed(t, h, token, http.MethodGet, "/api/skills", nil)
	var listed struct {
		Skills []skillDTO `json:"skills"`
		Limit  int        `json:"limit"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || len(listed.Skills) != 1 || listed.Limit != chat.MaxSkillsPerUser {
		t.Fatalf("list = %d %+v", rec.Code, listed)
	}

	rec = doAuthed(t, h, token, http.MethodPatch, "/api/skills/"+created.ID, map[string]any{"enabled": false, "steps": "1. new"})
	if rec.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body.String())
	}
	patched := decodeSkill(t, rec.Body.Bytes())
	if patched.Enabled || patched.Steps != "1. new" || patched.Name != created.Name || patched.Description != created.Description {
		t.Fatalf("patched = %+v", patched)
	}

	if rec := doAuthed(t, h, token, http.MethodDelete, "/api/skills/"+created.ID, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	rec = doAuthed(t, h, token, http.MethodGet, "/api/skills", nil)
	listed.Skills = nil
	_ = json.Unmarshal(rec.Body.Bytes(), &listed)
	if len(listed.Skills) != 0 {
		t.Fatalf("skill survived delete: %+v", listed.Skills)
	}
}

func TestSkillsValidationDuplicateLimitAndOwnership(t *testing.T) {
	store := newFakeSkills()
	h, token := newSkillServer(t, store)

	valid := map[string]any{"name": "a", "description": "d", "steps": "s"}
	invalid := []map[string]any{
		{"name": "", "description": "d", "steps": "s"},
		{"name": "bad/name!", "description": "d", "steps": "s"},
		{"name": strings.Repeat("n", chat.MaxSkillNameLen+1), "description": "d", "steps": "s"},
		{"name": "a", "description": "", "steps": "s"},
		{"name": "a", "description": strings.Repeat("d", chat.MaxSkillDescRunes+1), "steps": "s"},
		{"name": "a", "description": "d", "steps": ""},
		{"name": "a", "description": "d", "steps": strings.Repeat("s", chat.MaxSkillStepsRunes+1)},
	}
	for _, body := range invalid {
		if rec := doAuthed(t, h, token, http.MethodPost, "/api/skills", body); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid %+v = %d", body, rec.Code)
		}
	}
	if rec := doAuthed(t, h, token, http.MethodPost, "/api/skills", valid); rec.Code != http.StatusCreated {
		t.Fatalf("valid create = %d %s", rec.Code, rec.Body.String())
	}
	// Names are unique per user, case-insensitively.
	rec := doAuthed(t, h, token, http.MethodPost, "/api/skills", map[string]any{"name": "A", "description": "d", "steps": "s"})
	if rec.Code != http.StatusConflict || errorCode(t, rec) != "duplicate" {
		t.Fatalf("duplicate = %d %s", rec.Code, rec.Body.String())
	}
	if rec := doAuthed(t, h, token, http.MethodPatch, "/api/skills/sk-1", map[string]any{"name": ""}); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty rename = %d", rec.Code)
	}
	if rec := doAuthed(t, h, token, http.MethodPatch, "/api/skills/sk-1", map[string]any{}); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty patch = %d", rec.Code)
	}

	// The per-user ceiling.
	for i := 1; i < chat.MaxSkillsPerUser; i++ {
		if _, err := store.Create(context.Background(), storage.Skill{UserID: "u-1", Name: fmt.Sprintf("s%d", i), Description: "d", Steps: "s"}, chat.MaxSkillsPerUser); err != nil {
			t.Fatal(err)
		}
	}
	rec = doAuthed(t, h, token, http.MethodPost, "/api/skills", map[string]any{"name": "overflow", "description": "d", "steps": "s"})
	if rec.Code != http.StatusConflict || errorCode(t, rec) != "skill_limit" {
		t.Fatalf("limit = %d %s", rec.Code, rec.Body.String())
	}

	// Another user's skills are invisible and untouchable.
	theirs, _ := store.Create(context.Background(), storage.Skill{UserID: "u-2", Name: "theirs", Description: "d", Steps: "secret"}, chat.MaxSkillsPerUser)
	for _, tc := range []struct{ method, path string }{
		{http.MethodPatch, "/api/skills/" + theirs.ID},
		{http.MethodDelete, "/api/skills/" + theirs.ID},
		{http.MethodPatch, "/api/skills/missing"},
		{http.MethodDelete, "/api/skills/missing"},
	} {
		if rec := doAuthed(t, h, token, tc.method, tc.path, map[string]any{"enabled": false}); rec.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	rec = doAuthed(t, h, token, http.MethodGet, "/api/skills", nil)
	if strings.Contains(rec.Body.String(), "secret") || strings.Contains(rec.Body.String(), "theirs") {
		t.Fatalf("list leaked another user's skill: %s", rec.Body.String())
	}
}

func TestSkillsRequireAuthAndFeature(t *testing.T) {
	h, token := newSkillServer(t, newFakeSkills())
	if rec := doAuthed(t, h, "", http.MethodGet, "/api/skills", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated = %d", rec.Code)
	}
	off, offToken := newSkillServer(t, nil)
	if rec := doAuthed(t, off, offToken, http.MethodGet, "/api/skills", nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("feature off = %d", rec.Code)
	}
	_ = token
}

func skillSpecServer(t *testing.T, store SkillStore) *Server {
	t.Helper()
	return &Server{deps: ServerDeps{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Skills: store}}
}

func seedSkills(t *testing.T, store *fakeSkills) {
	t.Helper()
	for _, sk := range []storage.Skill{
		{Name: "expense-report", Description: "File the weekly expenses in the finance sheet", Steps: "1. open the sheet", Enabled: true},
		{Name: "standup", Description: "Daily standup summary", Steps: "1. list yesterday", Enabled: true},
		{Name: "retired-process", Description: "Old way of filing expenses", Steps: "never", Enabled: false},
	} {
		sk.UserID = "u-1"
		if _, err := store.Create(context.Background(), sk, 50); err != nil {
			t.Fatal(err)
		}
	}
	other := storage.Skill{UserID: "u-2", Name: "other-expense", Description: "File expenses", Steps: "leak", Enabled: true}
	if _, err := store.Create(context.Background(), other, 50); err != nil {
		t.Fatal(err)
	}
}

func TestWithSkillsInjectsMatchingSkills(t *testing.T) {
	store := newFakeSkills()
	seedSkills(t, store)
	s := skillSpecServer(t, store)
	base := chat.RunSpec{SystemPrompt: "You are Scout."}

	// Bot run: keyword match on name + description.
	got := s.withSkills(context.Background(), "u-1", base, "please file my expense report for this week", true)
	if !strings.HasPrefix(got.SystemPrompt, "You are Scout.\n\n[Saved skills") ||
		!strings.Contains(got.SystemPrompt, `<skill name="expense-report"`) ||
		!strings.Contains(got.SystemPrompt, "1. open the sheet") {
		t.Fatalf("matching skill not injected:\n%s", got.SystemPrompt)
	}
	for _, leak := range []string{"retired-process", "other-expense", "leak", `name="standup"`} {
		if strings.Contains(got.SystemPrompt, leak) {
			t.Fatalf("%q must not be injected:\n%s", leak, got.SystemPrompt)
		}
	}

	// No match → spec untouched.
	if got := s.withSkills(context.Background(), "u-1", base, "what's the weather", true); got.SystemPrompt != base.SystemPrompt {
		t.Fatalf("unmatched prompt changed spec: %q", got.SystemPrompt)
	}

	// Plain chat: only explicit /name references; no keyword matching.
	if got := s.withSkills(context.Background(), "u-1", base, "please file my expense report", false); got.SystemPrompt != base.SystemPrompt {
		t.Fatalf("plain chat auto-injected: %q", got.SystemPrompt)
	}
	got = s.withSkills(context.Background(), "u-1", chat.RunSpec{}, "/standup go", false)
	if !strings.Contains(got.SystemPrompt, `<skill name="standup"`) || !strings.HasPrefix(got.SystemPrompt, "[Saved skills") {
		t.Fatalf("explicit reference not injected: %q", got.SystemPrompt)
	}

	// Feature off → untouched.
	off := skillSpecServer(t, nil)
	if got := off.withSkills(context.Background(), "u-1", base, "file expense report", true); got.SystemPrompt != base.SystemPrompt {
		t.Fatal("nil store changed spec")
	}
}

func TestRunnerInjectsSkillsIntoBotRun(t *testing.T) {
	msgs := newFakeMsgs()
	convs := newFakeConvos(msgs)
	runs := newFakeBotRuns()
	agent := &fakeBotAgent{steps: []fakeAgentStep{{outcome: chat.Outcome{
		Output: "done",
		Messages: []model.Message{
			{Role: model.RoleUser, Content: "file my expense report"},
			{Role: model.RoleAssistant, Content: "done"},
		},
		Requests: 1,
	}}}}
	s := newBotRunnerTestServer(agent, runs, convs, msgs, newFakeUsage(), &fakePending{})
	skills := newFakeSkills()
	seedSkills(t, skills)
	s.deps.Skills = skills

	conv, err := convs.Create(context.Background(), "u-1", "Scout chat", storage.ConversationPatch{})
	if err != nil {
		t.Fatal(err)
	}
	run, err := runs.Create(context.Background(), storage.BotRun{ConversationID: conv.ID, UserID: "u-1", Task: "file my expense report"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s.StartBotRunner(ctx)
	s.WakeBotRunner()
	waitForBotRun(t, runs, run.ID, "succeeded")

	agent.mu.Lock()
	system := agent.lastSystem
	agent.mu.Unlock()
	if !strings.Contains(system, "[Saved skills") || !strings.Contains(system, `<skill name="expense-report"`) {
		t.Fatalf("run system prompt lacks the matching skill:\n%s", system)
	}
	if strings.Contains(system, "other-expense") {
		t.Fatal("another user's skill leaked into the run")
	}
}

func TestSaveSkillForBotRuns(t *testing.T) {
	store := newFakeSkills()
	s := skillSpecServer(t, store)
	save := s.saveSkillFor("u-1")
	ctx := context.Background()

	name, err := save(ctx, "weekly-report", "write the weekly report", "1. gather")
	if err != nil || name != "weekly-report" {
		t.Fatalf("save = %q, %v", name, err)
	}
	rows, _ := store.List(ctx, "u-1")
	if len(rows) != 1 || rows[0].Source != storage.SkillSourceBot || !rows[0].Enabled {
		t.Fatalf("stored = %+v", rows)
	}

	// Saving the same bot skill again refreshes it in place.
	if _, err := save(ctx, "weekly-report", "write the weekly report v2", "1. gather\n2. send"); err != nil {
		t.Fatal(err)
	}
	rows, _ = store.List(ctx, "u-1")
	if len(rows) != 1 || rows[0].Steps != "1. gather\n2. send" {
		t.Fatalf("not refreshed: %+v", rows)
	}

	// A user-written skill is never overwritten by a bot.
	if _, err := store.Create(ctx, storage.Skill{UserID: "u-1", Name: "mine", Description: "d", Steps: "original", Source: storage.SkillSourceUser, Enabled: true}, 50); err != nil {
		t.Fatal(err)
	}
	_, err = save(ctx, "mine", "d", "bot version")
	var refusal *chat.SkillRefusal
	if !asRefusal(err, &refusal) {
		t.Fatalf("expected refusal, got %v", err)
	}
	got, _ := store.List(ctx, "u-1")
	for _, r := range got {
		if r.Name == "mine" && r.Steps != "original" {
			t.Fatalf("user skill overwritten: %+v", r)
		}
	}

	// The per-user bound is enforced.
	for i := len(got); i < chat.MaxSkillsPerUser; i++ {
		if _, err := store.Create(ctx, storage.Skill{UserID: "u-1", Name: fmt.Sprintf("fill-%d", i), Description: "d", Steps: "s", Enabled: true}, chat.MaxSkillsPerUser); err != nil {
			t.Fatal(err)
		}
	}
	_, err = save(ctx, "one-too-many", "d", "s")
	if !asRefusal(err, &refusal) || !strings.Contains(refusal.Reason, "full") {
		t.Fatalf("expected library-full refusal, got %v", err)
	}
	if n, _ := store.Count(ctx, "u-1"); n != chat.MaxSkillsPerUser {
		t.Fatalf("count = %d, want %d", n, chat.MaxSkillsPerUser)
	}

	// Skills are off without a store.
	if skillSpecServer(t, nil).saveSkillFor("u-1") != nil {
		t.Fatal("saveSkillFor must be nil when skills are off")
	}
}

func asRefusal(err error, target **chat.SkillRefusal) bool {
	r, ok := err.(*chat.SkillRefusal)
	if ok {
		*target = r
	}
	return ok
}

func TestSaveSkillToolRegisteredOnlyForBots(t *testing.T) {
	s := skillSpecServer(t, newFakeSkills())
	has := func(bot *storage.Bot, s *Server) bool {
		tools, err := s.userTools(context.Background(), "u-1", false, bot)
		if err != nil {
			t.Fatal(err)
		}
		for _, tl := range tools {
			if tl.Name == chat.SaveSkillToolName {
				return true
			}
		}
		return false
	}
	if !has(&storage.Bot{ID: "b-1", UserID: "u-1"}, s) {
		t.Fatal("bot runs must get save_skill")
	}
	if has(nil, s) {
		t.Fatal("plain chats must not get save_skill")
	}
	if has(&storage.Bot{ID: "b-1"}, skillSpecServer(t, nil)) {
		t.Fatal("save_skill registered with skills off")
	}
	deps := s.buildDeps("u-1", "c-1", "", nil, nil, &storage.Bot{ID: "b-1"})
	if deps.SaveSkill == nil {
		t.Fatal("bot deps lack SaveSkill")
	}
	if s.buildDeps("u-1", "c-1", "", nil, nil, nil).SaveSkill != nil {
		t.Fatal("plain deps must not carry SaveSkill")
	}
}
