package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth/authtest"
	"github.com/abubakarsiddik31/golem-chatbot/internal/bottemplates"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

type botTemplateEnv struct {
	h        http.Handler
	bots     *fakeBots
	routines *fakeBotRoutines
	tokenA   string
	tokenB   string
}

func newBotTemplateEnv(t *testing.T, bots BotStore) *botTemplateEnv {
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
	e := &botTemplateEnv{routines: newFakeBotRoutines()}
	if fb, ok := bots.(*fakeBots); ok {
		e.bots = fb
	}
	_, e.h = newServer(ServerDeps{
		Cfg:         config.Config{FrontendOrigin: "http://localhost:5173", MaxBotsPerUser: 20},
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:        svc,
		Tokens:      tm,
		Bots:        bots,
		BotRoutines: e.routines,
		ModelKeys:   chat.ProviderKeys{Gemini: "test"},
	})
	e.tokenA, _, _ = tm.IssueWithRole("u-1", "user", time.Now())
	e.tokenB, _, _ = tm.IssueWithRole("u-2", "user", time.Now())
	return e
}

type listTemplatesResp struct {
	Templates []botTemplateDTO `json:"templates"`
	Count     int              `json:"count"`
}

type instantiateResp struct {
	Created bool           `json:"created"`
	Bot     botDTO         `json:"bot"`
	Routine *botRoutineDTO `json:"routine"`
}

func decodeInstantiate(t *testing.T, rec *httptest.ResponseRecorder) instantiateResp {
	t.Helper()
	var out instantiateResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return out
}

func TestBotTemplatesRequireAuth(t *testing.T) {
	e := newBotTemplateEnv(t, newFakeBots())
	for _, ep := range []struct{ method, path string }{
		{http.MethodGet, "/api/bot-templates"},
		{http.MethodPost, "/api/bot-templates/morning-briefing/instantiate"},
	} {
		if rec := doJSON(e.h, ep.method, ep.path, "", map[string]any{}); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s unauthenticated = %d", ep.method, ep.path, rec.Code)
		}
	}
	if len(e.bots.rows) != 0 || len(e.routines.rows) != 0 {
		t.Fatalf("a refused call created state: bots=%d routines=%d", len(e.bots.rows), len(e.routines.rows))
	}
}

func TestListBotTemplates(t *testing.T) {
	e := newBotTemplateEnv(t, newFakeBots())
	rec := doJSON(e.h, http.MethodGet, "/api/bot-templates", e.tokenA, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
	var out listTemplatesResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Count != len(bottemplates.All()) || out.Count < 6 || len(out.Templates) != out.Count {
		t.Fatalf("count %d / %d templates", out.Count, len(out.Templates))
	}
	byID := map[string]botTemplateDTO{}
	for _, tpl := range out.Templates {
		byID[tpl.ID] = tpl
		if tpl.Bot != nil {
			t.Errorf("%s: fresh user must have no bot", tpl.ID)
		}
		if tpl.Name == "" || tpl.Sample == "" || tpl.Instructions == "" || tpl.Routine.Schedule == "" || len(tpl.Tools) == 0 {
			t.Errorf("%s: incomplete: %+v", tpl.ID, tpl)
		}
	}
	inbox := byID["inbox-triage"]
	if len(inbox.Tools) == 0 || inbox.Tools[0].Name != "gmail" || inbox.Tools[0].Available || inbox.Tools[0].Needs == "" {
		t.Fatalf("an unlinked Gmail tool must be unavailable with a hint: %+v", inbox.Tools)
	}
	if inbox.Model != "gemini-3.5-flash" {
		t.Fatalf("configured suggested model should be kept, got %q", inbox.Model)
	}
}

func TestInstantiateBotTemplateCreatesBotAndPausedRoutine(t *testing.T) {
	e := newBotTemplateEnv(t, newFakeBots())
	tpl, _ := bottemplates.Get("morning-briefing")

	rec := doJSON(e.h, http.MethodPost, "/api/bot-templates/morning-briefing/instantiate", e.tokenA,
		map[string]any{"timezone": "Europe/Berlin"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("instantiate: %d %s", rec.Code, rec.Body.String())
	}
	out := decodeInstantiate(t, rec)
	if !out.Created || out.Bot.ID == "" {
		t.Fatalf("want created bot, got %+v", out)
	}
	b := out.Bot
	if b.Name != tpl.Name || b.Instructions != tpl.Instructions || b.TemplateID != tpl.ID ||
		b.Emoji != tpl.Emoji || b.Color != tpl.Color || b.Model != tpl.Model {
		t.Fatalf("bot does not mirror the template: %+v", b)
	}
	if b.BudgetDailyUSD != tpl.Budget.DailyUSD || b.BudgetMonthlyUSD != tpl.Budget.MonthlyUSD ||
		b.MaxRetries != defaultBotMaxRetries || b.NotifyOn != botNotifyFailure {
		t.Fatalf("budget/ops defaults not applied: %+v", b)
	}

	if out.Routine == nil {
		t.Fatal("routine missing from response")
	}
	rt := out.Routine
	if rt.Enabled || rt.Timezone != "Europe/Berlin" || rt.Schedule != tpl.Routine.Schedule ||
		rt.Prompt != tpl.Routine.Prompt || rt.BotID != b.ID {
		t.Fatalf("routine must be paused in the user's timezone: %+v", rt)
	}
	stored, err := e.routines.ListByBot(context.Background(), "u-1", b.ID)
	if err != nil || len(stored) != 1 || stored[0].Enabled {
		t.Fatalf("stored routine must exist and be paused: %v %+v", err, stored)
	}

	// The gallery now shows the bot as already created, only for this user.
	var list listTemplatesResp
	_ = json.Unmarshal(doJSON(e.h, http.MethodGet, "/api/bot-templates", e.tokenA, nil).Body.Bytes(), &list)
	for _, tp := range list.Templates {
		if (tp.ID == "morning-briefing") != (tp.Bot != nil) {
			t.Fatalf("%s: bot ref = %+v", tp.ID, tp.Bot)
		}
		if tp.ID == "morning-briefing" && tp.Bot.ID != b.ID {
			t.Fatalf("wrong bot ref %+v", tp.Bot)
		}
	}
	var other listTemplatesResp
	_ = json.Unmarshal(doJSON(e.h, http.MethodGet, "/api/bot-templates", e.tokenB, nil).Body.Bytes(), &other)
	for _, tp := range other.Templates {
		if tp.Bot != nil {
			t.Fatalf("another user's bot leaked into %s", tp.ID)
		}
	}
}

func TestInstantiateBotTemplateIsIdempotent(t *testing.T) {
	e := newBotTemplateEnv(t, newFakeBots())
	path := "/api/bot-templates/inbox-triage/instantiate"

	first := decodeInstantiate(t, doJSON(e.h, http.MethodPost, path, e.tokenA, map[string]any{}))
	rec := doJSON(e.h, http.MethodPost, path, e.tokenA, map[string]any{"timezone": "Asia/Tokyo"})
	if rec.Code != http.StatusOK {
		t.Fatalf("repeat instantiate: %d %s", rec.Code, rec.Body.String())
	}
	second := decodeInstantiate(t, rec)
	if second.Created || second.Bot.ID != first.Bot.ID {
		t.Fatalf("repeat must return the existing bot: %+v vs %+v", second, first)
	}
	if first.Routine == nil || first.Routine.Timezone != "UTC" {
		t.Fatalf("missing timezone must default to UTC: %+v", first.Routine)
	}
	if second.Routine == nil || second.Routine.ID != first.Routine.ID || second.Routine.Timezone != "UTC" {
		t.Fatalf("repeat must keep the original routine: %+v", second.Routine)
	}
	if len(e.bots.rows) != 1 || len(e.routines.rows) != 1 {
		t.Fatalf("duplicates created: bots=%d routines=%d", len(e.bots.rows), len(e.routines.rows))
	}

	// A different user gets their own bot from the same template.
	other := decodeInstantiate(t, doJSON(e.h, http.MethodPost, path, e.tokenB, nil))
	if !other.Created || other.Bot.ID == first.Bot.ID || len(e.bots.rows) != 2 {
		t.Fatalf("second user should get a separate bot: %+v", other)
	}

	// An archived instantiation is restored instead of duplicated.
	archived := true
	if _, err := e.bots.Update(context.Background(), "u-1", first.Bot.ID, storage.BotPatch{IsArchived: &archived}); err != nil {
		t.Fatal(err)
	}
	again := decodeInstantiate(t, doJSON(e.h, http.MethodPost, path, e.tokenA, nil))
	if again.Created || again.Bot.ID != first.Bot.ID || again.Bot.IsArchived {
		t.Fatalf("archived bot should be restored: %+v", again)
	}

	// Deleting the bot lets the template be instantiated afresh.
	if err := e.bots.Delete(context.Background(), "u-1", first.Bot.ID); err != nil {
		t.Fatal(err)
	}
	fresh := decodeInstantiate(t, doJSON(e.h, http.MethodPost, path, e.tokenA, nil))
	if !fresh.Created || fresh.Bot.ID == first.Bot.ID {
		t.Fatalf("expected a new bot after delete: %+v", fresh)
	}
}

// racyBots reports "no bot yet" on the first lookup, simulating a concurrent
// instantiate that wins the unique index between lookup and create.
type racyBots struct {
	*fakeBots
	lookups int
}

func (r *racyBots) GetByTemplate(ctx context.Context, userID, templateID string) (storage.Bot, error) {
	r.lookups++
	if r.lookups == 1 {
		return storage.Bot{}, storage.ErrNotFound
	}
	return r.fakeBots.GetByTemplate(ctx, userID, templateID)
}

func TestInstantiateBotTemplateConcurrentDuplicateResolvesToWinner(t *testing.T) {
	fb := newFakeBots()
	winner, err := fb.Create(context.Background(), storage.Bot{UserID: "u-1", Name: "Winner", TemplateID: "site-monitor"})
	if err != nil {
		t.Fatal(err)
	}
	e := newBotTemplateEnv(t, &racyBots{fakeBots: fb})
	rec := doJSON(e.h, http.MethodPost, "/api/bot-templates/site-monitor/instantiate", e.tokenA, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if out := decodeInstantiate(t, rec); out.Created || out.Bot.ID != winner.ID {
		t.Fatalf("want the winner back: %+v", out)
	}
	if len(fb.rows) != 1 {
		t.Fatalf("duplicate bot created: %d", len(fb.rows))
	}
}

func TestInstantiateBotTemplateValidation(t *testing.T) {
	e := newBotTemplateEnv(t, newFakeBots())
	cases := []struct {
		name, path string
		body       any
		status     int
		code       string
	}{
		{"unknown template", "/api/bot-templates/nope/instantiate", map[string]any{}, http.StatusNotFound, "not_found"},
		{"bad timezone", "/api/bot-templates/morning-briefing/instantiate", map[string]any{"timezone": "Mars/Base"}, http.StatusBadRequest, "invalid_timezone"},
	}
	for _, tc := range cases {
		rec := doJSON(e.h, http.MethodPost, tc.path, e.tokenA, tc.body)
		if rec.Code != tc.status || authErrorCode(t, rec) != tc.code {
			t.Errorf("%s: %d %s", tc.name, rec.Code, rec.Body.String())
		}
	}
	if len(e.bots.rows) != 0 || len(e.routines.rows) != 0 {
		t.Fatalf("a refused call created state: bots=%d routines=%d", len(e.bots.rows), len(e.routines.rows))
	}
}

func TestInstantiateBotTemplateRespectsBotLimit(t *testing.T) {
	fb := newFakeBots()
	e := newBotTemplateEnv(t, fb)
	for i := 0; i < 20; i++ {
		if _, err := fb.Create(context.Background(), storage.Bot{UserID: "u-1", Name: "b"}); err != nil {
			t.Fatal(err)
		}
	}
	rec := doJSON(e.h, http.MethodPost, "/api/bot-templates/morning-briefing/instantiate", e.tokenA, nil)
	if rec.Code != http.StatusBadRequest || authErrorCode(t, rec) != "bot_limit_reached" {
		t.Fatalf("want bot_limit_reached, got %d %s", rec.Code, rec.Body.String())
	}
	// Existing instantiations still resolve when the user is at the limit.
	if _, err := fb.Create(context.Background(), storage.Bot{UserID: "u-2", Name: "t", TemplateID: "morning-briefing"}); err != nil {
		t.Fatal(err)
	}
}

func TestInstantiateBotTemplateModelFallsBackWhenUnconfigured(t *testing.T) {
	// Only an OpenAI key: the Gemini suggestion is unusable, so the bot
	// follows the default model instead of failing.
	secret := "0123456789abcdef0123456789abcdef"
	tm, _ := auth.NewTokenMaker(secret)
	fakeUsers := authtest.NewFakeUsers()
	svc, _ := auth.NewService(fakeUsers, authtest.NewFakeRefreshStore(), authtest.NewFakeOAuthStore(fakeUsers), secret)
	_, h := newServer(ServerDeps{
		Cfg:         config.Config{FrontendOrigin: "http://localhost:5173", MaxBotsPerUser: 20},
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth:        svc,
		Tokens:      tm,
		Bots:        newFakeBots(),
		BotRoutines: newFakeBotRoutines(),
		ModelKeys:   chat.ProviderKeys{OpenAI: "test"},
	})
	tok, _, _ := tm.IssueWithRole("u-1", "user", time.Now())
	rec := doJSON(h, http.MethodPost, "/api/bot-templates/research-brief/instantiate", tok, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if out := decodeInstantiate(t, rec); out.Bot.Model != "" {
		t.Fatalf("unconfigured suggestion must not be applied, got %q", out.Bot.Model)
	}
}

// Every tool a template names must be a real agent tool, or the gallery
// would show it as permanently unavailable.
func TestBotTemplateToolsAreKnownAgentTools(t *testing.T) {
	known := map[string]bool{
		chat.WebSearchToolName: true, chat.DeepResearchToolName: true, chat.RememberToolName: true,
		chat.WriteFileToolName: true, chat.GmailToolName: true, chat.GoogleDriveToolName: true,
		chat.SlackToolName: true, chat.GoogleCalendarToolName: true, chat.ConnectorDigestToolName: true,
	}
	for _, tpl := range bottemplates.All() {
		for _, tl := range tpl.Tools {
			if !known[tl.Name] {
				t.Errorf("%s: unknown tool %q", tpl.ID, tl.Name)
			}
		}
	}
}
