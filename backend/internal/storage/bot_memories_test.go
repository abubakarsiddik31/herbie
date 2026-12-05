package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func note(id, content string, age int) BotMemory {
	t := time.Unix(1_700_000_000, 0).Add(-time.Duration(age) * time.Minute)
	return BotMemory{ID: id, Content: content, CreatedAt: t, UpdatedAt: t}
}

func ids(ms []BotMemory) string {
	var out []string
	for _, m := range ms {
		out = append(out, m.ID)
	}
	return strings.Join(out, ",")
}

func TestPlanBotMemoryInsertAndDedupe(t *testing.T) {
	existing := []BotMemory{note("a", "Likes tea", 5)}

	plan, err := PlanBotMemorySave(existing, "  prefers   metric\n units ", BotMemorySaveOpts{})
	if err != nil || !plan.IsInsert() || plan.Content != "prefers metric units" {
		t.Fatalf("insert: %+v %v", plan, err)
	}

	// Same fact (case/whitespace-insensitive) refreshes the note, no duplicate.
	plan, err = PlanBotMemorySave(existing, "LIKES   tea", BotMemorySaveOpts{})
	if err != nil || plan.IsInsert() || plan.TargetID != "a" || len(plan.DeleteIDs) != 0 {
		t.Fatalf("dedupe: %+v %v", plan, err)
	}
}

func TestPlanBotMemoryReplace(t *testing.T) {
	existing := []BotMemory{note("a", "Meets on Mondays", 5), note("b", "Likes tea", 4)}

	plan, err := PlanBotMemorySave(existing, "Meets on Tuesdays", BotMemorySaveOpts{ReplaceID: "a"})
	if err != nil || plan.IsInsert() || plan.TargetID != "a" || plan.Content != "Meets on Tuesdays" {
		t.Fatalf("replace: %+v %v", plan, err)
	}
	// Rewriting into another note's text merges: the other note is dropped.
	plan, err = PlanBotMemorySave(existing, "likes tea", BotMemorySaveOpts{ReplaceID: "a"})
	if err != nil || plan.TargetID != "a" || strings.Join(plan.DeleteIDs, ",") != "b" {
		t.Fatalf("replace-into-duplicate: %+v %v", plan, err)
	}
	// A foreign / unknown id is not found, never an insert.
	if _, err := PlanBotMemorySave(existing, "x", BotMemorySaveOpts{ReplaceID: "zzz"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown replace id: %v", err)
	}
}

func TestPlanBotMemoryValidation(t *testing.T) {
	if _, err := PlanBotMemorySave(nil, " \n\t ", BotMemorySaveOpts{}); !errors.Is(err, ErrBotMemoryEmpty) {
		t.Fatalf("empty: %v", err)
	}
	if _, err := PlanBotMemorySave(nil, strings.Repeat("x", MaxBotMemoryNoteBytes+1), BotMemorySaveOpts{Evict: true}); !errors.Is(err, ErrBotMemoryNoteTooLong) {
		t.Fatalf("too long: %v", err)
	}
	if _, err := PlanBotMemorySave(nil, strings.Repeat("x", MaxBotMemoryNoteBytes), BotMemorySaveOpts{}); err != nil {
		t.Fatalf("max-size note should fit: %v", err)
	}
	// A note can never exceed a (small) cap, even by evicting everything.
	if _, err := PlanBotMemorySave(nil, strings.Repeat("x", 11), BotMemorySaveOpts{CapBytes: 10, Evict: true}); !errors.Is(err, ErrBotMemoryNoteTooLong) {
		t.Fatalf("note over cap: %v", err)
	}
}

func TestPlanBotMemoryCapEviction(t *testing.T) {
	// 4 notes x 10 bytes, cap 45: a new 10-byte note needs 5 bytes freed,
	// so exactly the oldest note goes.
	existing := []BotMemory{
		note("new", strings.Repeat("n", 10), 1),
		note("mid", strings.Repeat("m", 10), 2),
		note("old", strings.Repeat("o", 10), 3),
		note("oldest", strings.Repeat("z", 10), 4),
	}
	plan, err := PlanBotMemorySave(existing, strings.Repeat("a", 10), BotMemorySaveOpts{CapBytes: 45, Evict: true})
	if err != nil || !plan.IsInsert() || strings.Join(plan.DeleteIDs, ",") != "oldest" || ids(plan.Evicted) != "oldest" {
		t.Fatalf("evict one: %+v %v", plan, err)
	}

	// Needing more room evicts oldest-first, several.
	plan, err = PlanBotMemorySave(existing, strings.Repeat("a", 30), BotMemorySaveOpts{CapBytes: 45, Evict: true})
	if err != nil || strings.Join(plan.DeleteIDs, ",") != "oldest,old,mid" {
		t.Fatalf("evict many oldest-first: %+v %v", plan, err)
	}

	// Without Evict (a user's hand edit) nothing is lost: it errors instead.
	if _, err := PlanBotMemorySave(existing, strings.Repeat("a", 10), BotMemorySaveOpts{CapBytes: 45}); !errors.Is(err, ErrBotMemoryFull) {
		t.Fatalf("no-evict overflow: %v", err)
	}

	// A refresh of an existing note never evicts anything.
	plan, err = PlanBotMemorySave(existing, strings.Repeat("n", 10), BotMemorySaveOpts{CapBytes: 40, Evict: true})
	if err != nil || len(plan.DeleteIDs) != 0 {
		t.Fatalf("refresh within cap: %+v %v", plan, err)
	}

	// Replacing with a longer text frees room from other (oldest) notes but
	// never evicts the note being written.
	plan, err = PlanBotMemorySave(existing, strings.Repeat("N", 30), BotMemorySaveOpts{ReplaceID: "new", CapBytes: 45, Evict: true})
	if err != nil || plan.TargetID != "new" || strings.Join(plan.DeleteIDs, ",") != "oldest,old" {
		t.Fatalf("replace under pressure: %+v %v", plan, err)
	}
}

func TestPlanBotMemoryEvictsLegacyOverflow(t *testing.T) {
	// Notes that predate the cap (already over it) shrink on the next write.
	var existing []BotMemory
	for i := 0; i < 10; i++ {
		existing = append(existing, note(fmt.Sprintf("n%d", i), strings.Repeat("x", 100), i))
	}
	plan, err := PlanBotMemorySave(existing, "fresh", BotMemorySaveOpts{CapBytes: 500, Evict: true})
	if err != nil {
		t.Fatal(err)
	}
	kept := 1005 - 100*len(plan.DeleteIDs)
	if kept > 500 || kept+100 <= 500 {
		t.Fatalf("expected the minimal oldest-first eviction, deleted %v (kept %d)", plan.DeleteIDs, kept)
	}
	if plan.DeleteIDs[0] != "n9" {
		t.Fatalf("oldest must go first: %v", plan.DeleteIDs)
	}
}

func TestBotMemoriesSaveIntegration(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	users := NewUsers(pool)
	u1, err := users.Create(ctx, "botmem-1@test.dev", "hash")
	if err != nil {
		u1, _ = users.ByEmail(ctx, "botmem-1@test.dev")
	}
	u2, err := users.Create(ctx, "botmem-2@test.dev", "hash")
	if err != nil {
		u2, _ = users.ByEmail(ctx, "botmem-2@test.dev")
	}
	bots := NewBots(pool)
	botA, err := bots.Create(ctx, Bot{UserID: u1.ID, Name: "A"})
	if err != nil {
		t.Fatal(err)
	}
	botB, err := bots.Create(ctx, Bot{UserID: u1.ID, Name: "B"})
	if err != nil {
		t.Fatal(err)
	}
	store := NewBotMemories(pool)
	save := func(bot Bot, content string, opts BotMemorySaveOpts) (BotMemorySaveResult, error) {
		return store.Save(ctx, BotMemory{BotID: bot.ID, UserID: u1.ID, Content: content}, opts)
	}

	// Add, then the same fact again refreshes instead of duplicating.
	first, err := save(botA, "Likes tea", BotMemorySaveOpts{})
	if err != nil || first.Replaced {
		t.Fatalf("first: %+v %v", first, err)
	}
	again, err := save(botA, "  likes   TEA ", BotMemorySaveOpts{})
	if err != nil || !again.Replaced || again.Memory.ID != first.Memory.ID {
		t.Fatalf("dedupe: %+v %v", again, err)
	}
	// Rewrite in place.
	rew, err := save(botA, "Likes coffee", BotMemorySaveOpts{ReplaceID: first.Memory.ID})
	if err != nil || !rew.Replaced || rew.Memory.ID != first.Memory.ID || rew.Memory.Content != "Likes coffee" {
		t.Fatalf("rewrite: %+v %v", rew, err)
	}
	if list, _ := store.List(ctx, u1.ID, botA.ID); len(list) != 1 {
		t.Fatalf("rewrite must not add: %+v", list)
	}

	// Another bot's note is out of reach, even by id.
	other, err := save(botB, "B private", BotMemorySaveOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := save(botA, "hijack", BotMemorySaveOpts{ReplaceID: other.Memory.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-bot replace: want ErrNotFound, got %v", err)
	}
	// Another user's bot is not writable at all.
	if _, err := store.Save(ctx, BotMemory{BotID: botA.ID, UserID: u2.ID, Content: "x"}, BotMemorySaveOpts{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign user: want ErrNotFound, got %v", err)
	}

	// Cap + eviction (oldest first) and no-evict overflow.
	for i := 0; i < 5; i++ {
		if _, err := save(botB, fmt.Sprintf("fact %d %s", i, strings.Repeat("x", 20)), BotMemorySaveOpts{CapBytes: 100, Evict: true}); err != nil {
			t.Fatalf("fill %d: %v", i, err)
		}
	}
	list, _ := store.List(ctx, u1.ID, botB.ID)
	if used := BotMemoryBytes(list); used > 100 {
		t.Fatalf("cap exceeded: %d bytes in %+v", used, list)
	}
	if !strings.HasPrefix(list[0].Content, "fact 4") {
		t.Fatalf("newest note must survive: %+v", list)
	}
	for _, m := range list {
		if strings.HasPrefix(m.Content, "fact 0") {
			t.Fatalf("oldest note should have been evicted: %+v", list)
		}
	}
	if _, err := save(botB, "one more "+strings.Repeat("y", 40), BotMemorySaveOpts{CapBytes: 100}); !errors.Is(err, ErrBotMemoryFull) {
		t.Fatalf("no-evict overflow: %v", err)
	}
	if after, _ := store.List(ctx, u1.ID, botB.ID); len(after) != len(list) {
		t.Fatal("a rejected write must not delete anything")
	}
	// Bot A was untouched by bot B's churn.
	if listA, _ := store.List(ctx, u1.ID, botA.ID); len(listA) != 1 || listA[0].Content != "Likes coffee" {
		t.Fatalf("bot A notes changed: %+v", listA)
	}
}
