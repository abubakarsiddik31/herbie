package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem/model"
)

// fakeBotWork mirrors storage.BotWork semantics in memory: the open-item cap,
// follow-ups cancelled when their item completes, cascade on item delete, and
// the pending -> fired/skipped/cancelled transitions.
type fakeBotWork struct {
	mu     sync.Mutex
	seq    int
	items  []*storage.BotWorkItem
	fups   []*storage.BotFollowup
	settle map[string]string
}

func newFakeBotWork() *fakeBotWork { return &fakeBotWork{settle: map[string]string{}} }

var _ BotWorkStore = (*fakeBotWork)(nil)

func (f *fakeBotWork) nextID(prefix string) string {
	f.seq++
	return fmt.Sprintf("%s%07d-0000-4000-8000-000000000000", prefix, f.seq)
}

func (f *fakeBotWork) AddItem(_ context.Context, it storage.BotWorkItem, maxOpen int) (storage.BotWorkItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	open := 0
	for _, x := range f.items {
		if x.BotID == it.BotID && x.Status == storage.WorkItemOpen {
			open++
		}
	}
	if maxOpen > 0 && open >= maxOpen {
		return storage.BotWorkItem{}, storage.ErrWorkItemLimit
	}
	it.ID, it.Status = f.nextID("w"), storage.WorkItemOpen
	it.CreatedAt = time.Now().UTC().Add(time.Duration(f.seq) * time.Millisecond)
	it.UpdatedAt = it.CreatedAt
	f.items = append(f.items, &it)
	return it, nil
}

func (f *fakeBotWork) ListItems(_ context.Context, userID, botID string) ([]storage.BotWorkItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []storage.BotWorkItem
	for _, x := range f.items {
		if x.BotID == botID && x.UserID == userID {
			out = append(out, *x)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Status == storage.WorkItemDone) != (out[j].Status == storage.WorkItemDone) {
			return out[i].Status != storage.WorkItemDone
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

func (f *fakeBotWork) find(userID, botID, id string) *storage.BotWorkItem {
	for _, x := range f.items {
		if x.ID == id && x.BotID == botID && x.UserID == userID {
			return x
		}
	}
	return nil
}

func (f *fakeBotWork) GetItem(_ context.Context, userID, botID, id string) (storage.BotWorkItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if x := f.find(userID, botID, id); x != nil {
		return *x, nil
	}
	return storage.BotWorkItem{}, storage.ErrNotFound
}

func (f *fakeBotWork) UpdateItem(_ context.Context, userID, botID, id string, p storage.BotWorkPatch) (storage.BotWorkItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	x := f.find(userID, botID, id)
	if x == nil {
		return storage.BotWorkItem{}, storage.ErrNotFound
	}
	if p.Text != nil {
		x.Text = *p.Text
	}
	if p.Done != nil {
		if *p.Done && x.Status != storage.WorkItemDone {
			now := time.Now()
			x.Status, x.CompletedAt = storage.WorkItemDone, &now
			for _, fu := range f.fups {
				if fu.ItemID == id && fu.Status == storage.FollowupPending {
					fu.Status = storage.FollowupCancelled
				}
			}
		} else if !*p.Done {
			x.Status, x.CompletedAt = storage.WorkItemOpen, nil
		}
	}
	return *x, nil
}

func (f *fakeBotWork) DeleteItem(_ context.Context, userID, botID, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, x := range f.items {
		if x.ID == id && x.BotID == botID && x.UserID == userID {
			f.items = append(f.items[:i], f.items[i+1:]...)
			kept := f.fups[:0]
			for _, fu := range f.fups {
				if fu.ItemID != id {
					kept = append(kept, fu)
				}
			}
			f.fups = kept
			return nil
		}
	}
	return storage.ErrNotFound
}

func (f *fakeBotWork) AddFollowup(_ context.Context, fu storage.BotFollowup, maxPending int) (storage.BotFollowup, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	pending := 0
	for _, x := range f.fups {
		if x.BotID == fu.BotID && x.Status == storage.FollowupPending {
			pending++
		}
	}
	if maxPending > 0 && pending >= maxPending {
		return storage.BotFollowup{}, storage.ErrFollowupLimit
	}
	item := f.find(fu.UserID, fu.BotID, fu.ItemID)
	if item == nil {
		return storage.BotFollowup{}, storage.ErrNotFound
	}
	fu.ID, fu.Status, fu.ItemText, fu.CreatedAt = f.nextID("f"), storage.FollowupPending, item.Text, time.Now().UTC()
	f.fups = append(f.fups, &fu)
	return fu, nil
}

func (f *fakeBotWork) ListFollowups(_ context.Context, userID, botID string) ([]storage.BotFollowup, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var pend, rest []storage.BotFollowup
	for _, x := range f.fups {
		if x.BotID != botID || x.UserID != userID {
			continue
		}
		if x.Status == storage.FollowupPending {
			pend = append(pend, *x)
		} else {
			rest = append(rest, *x)
		}
	}
	return append(pend, rest...), nil
}

func (f *fakeBotWork) CancelFollowup(_ context.Context, userID, botID, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.fups {
		if x.ID == id && x.BotID == botID && x.UserID == userID && x.Status == storage.FollowupPending {
			x.Status = storage.FollowupCancelled
			return nil
		}
	}
	return storage.ErrNotFound
}

func (f *fakeBotWork) ListDueFollowups(_ context.Context, now time.Time) ([]storage.BotFollowup, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []storage.BotFollowup
	for _, x := range f.fups {
		if x.Status == storage.FollowupPending && !x.DueAt.After(now) {
			out = append(out, *x)
		}
	}
	return out, nil
}

func (f *fakeBotWork) ClaimFollowup(_ context.Context, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.fups {
		if x.ID == id && x.Status == storage.FollowupPending {
			x.Status = storage.FollowupFired
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeBotWork) SettleFollowup(_ context.Context, id, status string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.fups {
		if x.ID == id && x.Status == storage.FollowupPending {
			x.Status = status
		}
	}
	return nil
}

func (f *fakeBotWork) ReleaseFollowup(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.fups {
		if x.ID == id && x.Status == storage.FollowupFired {
			x.Status = storage.FollowupPending
		}
	}
	return nil
}

func (f *fakeBotWork) followupStatus(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.fups {
		if x.ID == id {
			return x.Status
		}
	}
	return ""
}

func newWorkTestServer(t *testing.T) (*Server, *fakeBotWork, storage.Bot) {
	t.Helper()
	bots := newFakeBots()
	work := newFakeBotWork()
	srv := &Server{deps: ServerDeps{Cfg: config.Config{}, Bots: bots, BotWork: work, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}}
	bot, err := bots.Create(context.Background(), storage.Bot{UserID: "u-1", Name: "Scout", Instructions: "track things"})
	if err != nil {
		t.Fatal(err)
	}
	return srv, work, bot
}

func workReq(method, path string, body any, userID, botID string, extra ...string) *http.Request {
	r := authedJSONReq(method, path, body, userID)
	r.SetPathValue("id", botID)
	for i := 0; i+1 < len(extra); i += 2 {
		r.SetPathValue(extra[i], extra[i+1])
	}
	return r
}

// --- API -------------------------------------------------------------------

func TestWorklistAPI(t *testing.T) {
	srv, work, bot := newWorkTestServer(t)
	call := func(h http.HandlerFunc, r *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h(rec, r)
		return rec
	}
	base := "/api/bots/" + bot.ID + "/worklist"

	// Validation: empty and over-long text.
	for _, text := range []string{"  ", strings.Repeat("x", chat.MaxWorkItemChars+1)} {
		if rec := call(srv.handleAddWorkItem, workReq(http.MethodPost, base, map[string]any{"text": text}, "u-1", bot.ID)); rec.Code != http.StatusBadRequest {
			t.Fatalf("text %q: want 400, got %d", text, rec.Code)
		}
	}
	rec := call(srv.handleAddWorkItem, workReq(http.MethodPost, base, map[string]any{"text": "  Send the contract "}, "u-1", bot.ID))
	if rec.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", rec.Code, rec.Body.String())
	}
	var created struct{ Item workItemDTO }
	decodeInto(t, rec, &created)
	if created.Item.Text != "Send the contract" || created.Item.Status != "open" || created.Item.ID == "" {
		t.Fatalf("created item = %+v", created.Item)
	}
	itemID := created.Item.ID

	// Another user's bot is a 404, not a leak.
	if rec := call(srv.handleGetWorklist, workReq(http.MethodGet, base, nil, "u-2", bot.ID)); rec.Code != http.StatusNotFound {
		t.Fatalf("other user: want 404, got %d", rec.Code)
	}

	// Complete via PATCH, edit text, reject bad status.
	if rec := call(srv.handleUpdateWorkItem, workReq(http.MethodPatch, base+"/"+itemID, map[string]any{"status": "bogus"}, "u-1", bot.ID, "itemId", itemID)); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad status: %d", rec.Code)
	}
	rec = call(srv.handleUpdateWorkItem, workReq(http.MethodPatch, base+"/"+itemID, map[string]any{"status": "done", "text": "Contract sent"}, "u-1", bot.ID, "itemId", itemID))
	if rec.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body.String())
	}
	var patched struct{ Item workItemDTO }
	decodeInto(t, rec, &patched)
	if patched.Item.Status != "done" || patched.Item.Text != "Contract sent" || patched.Item.CompletedAt == nil {
		t.Fatalf("patched = %+v", patched.Item)
	}
	if rec := call(srv.handleUpdateWorkItem, workReq(http.MethodPatch, base+"/nope", map[string]any{"status": "open"}, "u-1", bot.ID, "itemId", "nope")); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown item: %d", rec.Code)
	}

	// The list carries items and follow-ups.
	it2, _ := work.AddItem(context.Background(), storage.BotWorkItem{BotID: bot.ID, UserID: "u-1", Text: "Call Dana"}, 50)
	fu, _ := work.AddFollowup(context.Background(), storage.BotFollowup{BotID: bot.ID, UserID: "u-1", ConversationID: "c-1", ItemID: it2.ID, DueAt: time.Now().Add(time.Hour)}, 20)
	rec = call(srv.handleGetWorklist, workReq(http.MethodGet, base, nil, "u-1", bot.ID))
	var list struct {
		Items     []workItemDTO
		Followups []followupDTO
	}
	decodeInto(t, rec, &list)
	if len(list.Items) != 2 || list.Items[0].Status != "open" || list.Items[1].Status != "done" {
		t.Fatalf("items = %+v (open first, done last)", list.Items)
	}
	if len(list.Followups) != 1 || list.Followups[0].ItemText != "Call Dana" || list.Followups[0].Status != "pending" {
		t.Fatalf("followups = %+v", list.Followups)
	}

	// Cancel the follow-up; a second cancel 404s.
	fbase := "/api/bots/" + bot.ID + "/followups/" + fu.ID
	if rec := call(srv.handleCancelFollowup, workReq(http.MethodDelete, fbase, nil, "u-1", bot.ID, "followupId", fu.ID)); rec.Code != http.StatusNoContent {
		t.Fatalf("cancel: %d", rec.Code)
	}
	if rec := call(srv.handleCancelFollowup, workReq(http.MethodDelete, fbase, nil, "u-1", bot.ID, "followupId", fu.ID)); rec.Code != http.StatusNotFound {
		t.Fatalf("re-cancel: %d", rec.Code)
	}

	// Delete.
	if rec := call(srv.handleDeleteWorkItem, workReq(http.MethodDelete, base+"/"+itemID, nil, "u-1", bot.ID, "itemId", itemID)); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", rec.Code)
	}
	if rec := call(srv.handleDeleteWorkItem, workReq(http.MethodDelete, base+"/"+itemID, nil, "u-1", bot.ID, "itemId", itemID)); rec.Code != http.StatusNotFound {
		t.Fatalf("re-delete: %d", rec.Code)
	}
}

func TestWorklistAPIOpenItemCap(t *testing.T) {
	srv, work, bot := newWorkTestServer(t)
	for i := 0; i < chat.MaxOpenWorkItems; i++ {
		if _, err := work.AddItem(context.Background(), storage.BotWorkItem{BotID: bot.ID, UserID: "u-1", Text: fmt.Sprint("item ", i)}, chat.MaxOpenWorkItems); err != nil {
			t.Fatal(err)
		}
	}
	rec := httptest.NewRecorder()
	srv.handleAddWorkItem(rec, workReq(http.MethodPost, "/x", map[string]any{"text": "one too many"}, "u-1", bot.ID))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "worklist_full") {
		t.Fatalf("cap: %d %s", rec.Code, rec.Body.String())
	}
}

func TestWorklistAPIUnconfigured(t *testing.T) {
	srv := &Server{deps: ServerDeps{Bots: newFakeBots()}}
	rec := httptest.NewRecorder()
	srv.handleGetWorklist(rec, workReq(http.MethodGet, "/x", nil, "u-1", "b-1"))
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("want 501, got %d", rec.Code)
	}
}

// --- tools wired to the store ------------------------------------------------

func TestWorklistOpsResolveShortIDs(t *testing.T) {
	srv, work, bot := newWorkTestServer(t)
	ctx := context.Background()
	ops := srv.worklistOpsFor("u-1", bot.ID, "c-1")

	a, err := ops.Add(ctx, "Send the contract")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := ops.Add(ctx, "Book the venue")
	short := chat.ShortWorkID(a.ID)

	// Follow-up binds to the run's conversation and an open item.
	due := time.Now().Add(48 * time.Hour)
	fu, err := ops.SetFollowup(ctx, short, due, "check the inbox")
	if err != nil || fu.ItemText != "Send the contract" {
		t.Fatalf("set follow-up = %+v, %v", fu, err)
	}
	if got := work.fups[0]; got.ConversationID != "c-1" || got.ItemID != a.ID || got.Note != "check the inbox" {
		t.Fatalf("stored follow-up = %+v", got)
	}

	// Completing resolves the short id, and cancels the pending follow-up.
	if done, err := ops.Complete(ctx, short); err != nil || done.Text != "Send the contract" {
		t.Fatalf("complete = %+v, %v", done, err)
	}
	if st := work.followupStatus(fu.ID); st != storage.FollowupCancelled {
		t.Fatalf("follow-up status after complete = %q, want cancelled", st)
	}
	// A done item is no longer addressable for complete / follow-up.
	var refusal *chat.WorklistRefusal
	if _, err := ops.Complete(ctx, short); !asWorkRefusal(err, &refusal) {
		t.Fatalf("re-complete should be refused, got %v", err)
	}
	if _, err := ops.SetFollowup(ctx, short, due, ""); !asWorkRefusal(err, &refusal) {
		t.Fatalf("follow-up on done item should be refused, got %v", err)
	}
	if _, err := ops.Remove(ctx, "zzzz"); !asWorkRefusal(err, &refusal) {
		t.Fatalf("unknown id should be refused, got %v", err)
	}
	// Ambiguous prefix ("w000000" matches both items).
	if _, err := ops.Remove(ctx, "w000000"); !asWorkRefusal(err, &refusal) || !strings.Contains(err.Error(), "several") {
		t.Fatalf("ambiguous prefix = %v", err)
	}
	// Remove drops the item for good.
	if _, err := ops.Remove(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := work.GetItem(ctx, "u-1", bot.ID, b.ID); err == nil {
		t.Fatal("removed item still present")
	}
}

func TestWorklistOpsLimits(t *testing.T) {
	srv, _, bot := newWorkTestServer(t)
	ctx := context.Background()
	ops := srv.worklistOpsFor("u-1", bot.ID, "c-1")
	var first chat.WorkItem
	for i := 0; i < chat.MaxOpenWorkItems; i++ {
		it, err := ops.Add(ctx, fmt.Sprint("item ", i))
		if err != nil {
			t.Fatalf("add %d: %v", i, err)
		}
		if i == 0 {
			first = it
		}
	}
	var refusal *chat.WorklistRefusal
	if _, err := ops.Add(ctx, "overflow"); !asWorkRefusal(err, &refusal) {
		t.Fatalf("overflow add = %v, want refusal", err)
	}
	for i := 0; i < chat.MaxPendingFollowups; i++ {
		if _, err := ops.SetFollowup(ctx, first.ID, time.Now().Add(time.Hour), ""); err != nil {
			t.Fatalf("follow-up %d: %v", i, err)
		}
	}
	if _, err := ops.SetFollowup(ctx, first.ID, time.Now().Add(time.Hour), ""); !asWorkRefusal(err, &refusal) {
		t.Fatalf("overflow follow-up = %v, want refusal", err)
	}
}

func asWorkRefusal(err error, target **chat.WorklistRefusal) bool {
	r, ok := err.(*chat.WorklistRefusal)
	if ok {
		*target = r
	}
	return ok
}

// --- injection -----------------------------------------------------------------

func TestRunSpecInjectsWorklist(t *testing.T) {
	srv, work, bot := newWorkTestServer(t)
	srv.deps.Convos = newFakeConvos(newFakeMsgs())
	srv.deps.Profiles = newFakeProfiles()
	ctx := context.Background()
	botID := bot.ID
	conv := storage.Conversation{ID: "c-1", UserID: "u-1", BotID: &botID}

	// Empty list: the persona is unchanged.
	if spec := srv.runSpecFor(ctx, conv); strings.Contains(spec.SystemPrompt, "open work list") {
		t.Fatalf("empty list must add nothing: %q", spec.SystemPrompt)
	}

	open, _ := work.AddItem(ctx, storage.BotWorkItem{BotID: bot.ID, UserID: "u-1", Text: "Send the contract"}, 50)
	done, _ := work.AddItem(ctx, storage.BotWorkItem{BotID: bot.ID, UserID: "u-1", Text: "Already finished chore"}, 50)
	if _, err := work.UpdateItem(ctx, "u-1", bot.ID, done.ID, storage.BotWorkPatch{Done: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	if _, err := work.AddFollowup(ctx, storage.BotFollowup{BotID: bot.ID, UserID: "u-1", ConversationID: "c-1", ItemID: open.ID, DueAt: time.Now().Add(24 * time.Hour)}, 20); err != nil {
		t.Fatal(err)
	}
	// Another bot's items never leak in.
	work.AddItem(ctx, storage.BotWorkItem{BotID: "b-other", UserID: "u-1", Text: "Other bot secret"}, 50)

	spec := srv.runSpecFor(ctx, conv)
	p := spec.SystemPrompt
	for _, want := range []string{"[Your open work list]", chat.ShortWorkID(open.ID), "Send the contract", "Follow-ups you scheduled", "Current time (UTC)"} {
		if !strings.Contains(p, want) {
			t.Fatalf("prompt missing %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, "Already finished chore") || strings.Contains(p, "Other bot secret") {
		t.Fatalf("done / foreign items leaked into the prompt:\n%s", p)
	}
	if !strings.Contains(p, "You are Scout") || strings.Index(p, "You are Scout") > strings.Index(p, "[Your open work list]") {
		t.Fatalf("worklist must follow the persona:\n%s", p)
	}
}

func boolPtr(b bool) *bool { return &b }

// --- follow-up scheduling ----------------------------------------------------------

func followupFixture(t *testing.T) (*Server, *fakeBotWork, *fakeBotRuns, storage.Bot, storage.Conversation, *fakeMsgs, *fakeBotAgent) {
	t.Helper()
	msgs := newFakeMsgs()
	convs := newFakeConvos(msgs)
	runs := newFakeBotRuns()
	bots := newFakeBots()
	work := newFakeBotWork()
	agent := &fakeBotAgent{steps: []fakeAgentStep{{
		outcome: chat.Outcome{
			Output: "Still working on the contract; sending it today.",
			Messages: []model.Message{
				{Role: model.RoleUser, Content: "follow-up"},
				{Role: model.RoleAssistant, Content: "Still working on the contract; sending it today."},
			},
			Usage:    model.Usage{InputTokens: 10, OutputTokens: 5},
			Requests: 1,
		},
	}}}
	s := newRoutineTestServer(agent, runs, convs, msgs, newFakeBotRoutines(), bots)
	s.deps.BotWork = work
	ctx := context.Background()
	bot, err := bots.Create(ctx, storage.Bot{UserID: "u-1", Name: "Scout"})
	if err != nil {
		t.Fatal(err)
	}
	conv, err := convs.Create(ctx, "u-1", "Scout chat", storage.ConversationPatch{BotID: &bot.ID})
	if err != nil {
		t.Fatal(err)
	}
	return s, work, runs, bot, conv, msgs, agent
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// A due follow-up on a still-open item queues one short run on the
// follow-up's own conversation; the runner executes it and the bot's reply
// lands in that conversation. The follow-up is consumed (fired) exactly once.
func TestFollowupFiresWhenItemStillOpen(t *testing.T) {
	s, work, runs, bot, conv, msgs, _ := followupFixture(t)
	ctx := context.Background()
	item, _ := work.AddItem(ctx, storage.BotWorkItem{BotID: bot.ID, UserID: "u-1", Text: "Send the contract"}, 50)
	fu, _ := work.AddFollowup(ctx, storage.BotFollowup{
		BotID: bot.ID, UserID: "u-1", ConversationID: conv.ID, ItemID: item.ID, Note: "check inbox",
		DueAt: time.Now().Add(-time.Minute),
	}, 20)
	// Not due yet: must not fire.
	future, _ := work.AddFollowup(ctx, storage.BotFollowup{
		BotID: bot.ID, UserID: "u-1", ConversationID: conv.ID, ItemID: item.ID, DueAt: time.Now().Add(24 * time.Hour),
	}, 20)

	runCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	s.StartBotRunner(runCtx)
	s.WakeBotRunner()

	waitUntil(t, "follow-up run", func() bool { return len(routineRuns(t, runs, bot.ID, "followup")) >= 1 })
	fired := routineRuns(t, runs, bot.ID, "followup")
	if len(fired) != 1 {
		t.Fatalf("follow-up runs = %d, want 1: %+v", len(fired), fired)
	}
	run := fired[0]
	if run.ConversationID != conv.ID {
		t.Fatalf("run conversation = %q, want %q", run.ConversationID, conv.ID)
	}
	for _, want := range []string{"Send the contract", "check inbox", "complete_work_item"} {
		if !strings.Contains(run.Task, want) {
			t.Fatalf("task missing %q: %s", want, run.Task)
		}
	}
	if st := work.followupStatus(fu.ID); st != storage.FollowupFired {
		t.Fatalf("follow-up status = %q, want fired", st)
	}
	if st := work.followupStatus(future.ID); st != storage.FollowupPending {
		t.Fatalf("future follow-up status = %q, want pending", st)
	}
	waitForBotRun(t, runs, run.ID, "succeeded")
	if !messageRow(msgs, conv.ID, string(model.RoleAssistant), "sending it today") {
		t.Fatalf("bot message missing from the conversation: %+v", msgs.rows)
	}
	// Consumed: more ticks must not fire it again.
	time.Sleep(60 * time.Millisecond)
	if n := len(routineRuns(t, runs, bot.ID, "followup")); n != 1 {
		t.Fatalf("follow-up fired %d times, want once", n)
	}
}

// Quiet-if-done: when the item was finished (or removed) by the time the
// follow-up is due, it settles as skipped — no run, no message, no spend.
func TestFollowupQuietWhenItemDone(t *testing.T) {
	s, work, runs, bot, conv, msgs, agent := followupFixture(t)
	ctx := context.Background()
	done, _ := work.AddItem(ctx, storage.BotWorkItem{BotID: bot.ID, UserID: "u-1", Text: "Send the contract"}, 50)
	fu, _ := work.AddFollowup(ctx, storage.BotFollowup{
		BotID: bot.ID, UserID: "u-1", ConversationID: conv.ID, ItemID: done.ID, DueAt: time.Now().Add(-time.Minute),
	}, 20)
	// Race: the item is marked done without the store's follow-up cancel, so
	// the fire-time check is what keeps the bot quiet.
	work.mu.Lock()
	work.find("u-1", bot.ID, done.ID).Status = storage.WorkItemDone
	work.mu.Unlock()

	runCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	s.StartBotRunner(runCtx)
	s.WakeBotRunner()

	waitUntil(t, "follow-up settled", func() bool { return work.followupStatus(fu.ID) != storage.FollowupPending })
	if st := work.followupStatus(fu.ID); st != storage.FollowupSkipped {
		t.Fatalf("follow-up status = %q, want skipped", st)
	}
	time.Sleep(60 * time.Millisecond)
	if n := len(routineRuns(t, runs, bot.ID, "followup")); n != 0 {
		t.Fatalf("done item queued %d runs, want 0", n)
	}
	if messageRow(msgs, conv.ID, string(model.RoleAssistant), "") {
		t.Fatalf("a message was posted for a done item: %+v", msgs.rows)
	}
	agent.mu.Lock()
	calls := agent.runCalls
	agent.mu.Unlock()
	if calls != 0 {
		t.Fatalf("agent ran %d times for a done item", calls)
	}
}

// A cancelled follow-up (by the user) never fires, and a busy conversation
// defers rather than consumes a due one.
func TestFollowupCancelledAndBusyConversation(t *testing.T) {
	s, work, runs, bot, conv, _, _ := followupFixture(t)
	ctx := context.Background()
	item, _ := work.AddItem(ctx, storage.BotWorkItem{BotID: bot.ID, UserID: "u-1", Text: "Send the contract"}, 50)
	cancelled, _ := work.AddFollowup(ctx, storage.BotFollowup{BotID: bot.ID, UserID: "u-1", ConversationID: conv.ID, ItemID: item.ID, DueAt: time.Now().Add(-time.Minute)}, 20)
	if err := work.CancelFollowup(ctx, "u-1", bot.ID, cancelled.ID); err != nil {
		t.Fatal(err)
	}
	busy, _ := work.AddFollowup(ctx, storage.BotFollowup{BotID: bot.ID, UserID: "u-1", ConversationID: conv.ID, ItemID: item.ID, DueAt: time.Now().Add(-time.Minute)}, 20)
	// A live run holds the conversation.
	if _, err := runs.Create(ctx, storage.BotRun{BotID: bot.ID, ConversationID: conv.ID, UserID: "u-1", Status: "running", Task: "busy", TriggerSource: "manual"}); err != nil {
		t.Fatal(err)
	}

	r := &botRunner{s: s}
	r.fireDueFollowups(ctx)
	if st := work.followupStatus(cancelled.ID); st != storage.FollowupCancelled {
		t.Fatalf("cancelled follow-up = %q", st)
	}
	if st := work.followupStatus(busy.ID); st != storage.FollowupPending {
		t.Fatalf("busy conversation must defer the follow-up, got %q", st)
	}
	if n := len(routineRuns(t, runs, bot.ID, "followup")); n != 0 {
		t.Fatalf("queued %d follow-up runs, want 0", n)
	}
}

// Archived bots cancel their follow-ups instead of waking.
func TestFollowupArchivedBotCancels(t *testing.T) {
	s, work, runs, bot, conv, _, _ := followupFixture(t)
	ctx := context.Background()
	item, _ := work.AddItem(ctx, storage.BotWorkItem{BotID: bot.ID, UserID: "u-1", Text: "x"}, 50)
	fu, _ := work.AddFollowup(ctx, storage.BotFollowup{BotID: bot.ID, UserID: "u-1", ConversationID: conv.ID, ItemID: item.ID, DueAt: time.Now().Add(-time.Minute)}, 20)
	archived := true
	if _, err := s.deps.Bots.Update(ctx, "u-1", bot.ID, storage.BotPatch{IsArchived: &archived}); err != nil {
		t.Fatal(err)
	}
	(&botRunner{s: s}).fireDueFollowups(ctx)
	if st := work.followupStatus(fu.ID); st != storage.FollowupCancelled {
		t.Fatalf("status = %q, want cancelled", st)
	}
	if n := len(routineRuns(t, runs, bot.ID, "followup")); n != 0 {
		t.Fatalf("archived bot queued %d runs", n)
	}
}

func decodeInto(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
}

// The four work-list tools are registered for bot runs only, and only when the
// store is wired; plain conversations never see them.
func TestUserToolsRegistersWorklistForBots(t *testing.T) {
	srv, _, bot := newWorkTestServer(t)
	names := func(bot *storage.Bot) map[string]bool {
		tools, err := srv.userTools(context.Background(), "u-1", false, bot)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, tl := range tools {
			got[tl.Name] = true
		}
		return got
	}
	want := []string{chat.AddWorkItemToolName, chat.CompleteWorkItemToolName, chat.RemoveWorkItemToolName, chat.SetFollowupToolName}
	bots := names(&bot)
	plain := names(nil)
	for _, n := range want {
		if !bots[n] {
			t.Fatalf("bot run missing tool %s", n)
		}
		if plain[n] {
			t.Fatalf("plain chat must not get tool %s", n)
		}
	}
	srv.deps.BotWork = nil
	for _, n := range want {
		if names(&bot)[n] {
			t.Fatalf("tool %s registered without a store", n)
		}
	}
	// buildDeps wires the ops with the run's conversation.
	srv.deps.BotWork = newFakeBotWork()
	deps := srv.buildDeps("u-1", "c-7", "", nil, nil, &bot)
	if deps.Worklist == nil || deps.BotID != bot.ID {
		t.Fatalf("bot deps not wired: %+v", deps)
	}
	if plainDeps := srv.buildDeps("u-1", "c-7", "", nil, nil, nil); plainDeps.Worklist != nil {
		t.Fatal("plain chat deps must not carry the worklist")
	}
}
