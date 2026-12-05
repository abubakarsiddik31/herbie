package storage

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestBotWorkIntegration(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	users := NewUsers(pool)
	u, err := users.Create(ctx, "botwork@test.dev", "hash")
	if err != nil {
		u, err = users.ByEmail(ctx, "botwork@test.dev")
	}
	if err != nil {
		t.Fatalf("user: %v", err)
	}
	bots := NewBots(pool)
	bot, err := bots.Create(ctx, Bot{UserID: u.ID, Name: "WorkBot"})
	if err != nil {
		t.Fatalf("bot: %v", err)
	}
	t.Cleanup(func() { _ = bots.Delete(ctx, u.ID, bot.ID) })
	convs := NewConversations(pool)
	conv, err := convs.Create(ctx, u.ID, "chat", ConversationPatch{BotID: &bot.ID})
	if err != nil {
		t.Fatalf("conversation: %v", err)
	}
	w := NewBotWork(pool)

	a, err := w.AddItem(ctx, BotWorkItem{BotID: bot.ID, UserID: u.ID, Text: "Send the contract"}, 2)
	if err != nil || a.Status != WorkItemOpen {
		t.Fatalf("add = %+v, %v", a, err)
	}
	b, _ := w.AddItem(ctx, BotWorkItem{BotID: bot.ID, UserID: u.ID, Text: "Book venue"}, 2)
	if _, err := w.AddItem(ctx, BotWorkItem{BotID: bot.ID, UserID: u.ID, Text: "overflow"}, 2); !errors.Is(err, ErrWorkItemLimit) {
		t.Fatalf("cap = %v", err)
	}

	fu, err := w.AddFollowup(ctx, BotFollowup{BotID: bot.ID, UserID: u.ID, ConversationID: conv.ID, ItemID: a.ID, Note: "n", DueAt: time.Now().Add(-time.Minute)}, 1)
	if err != nil || fu.ItemText != "Send the contract" || fu.Status != FollowupPending {
		t.Fatalf("follow-up = %+v, %v", fu, err)
	}
	if _, err := w.AddFollowup(ctx, BotFollowup{BotID: bot.ID, UserID: u.ID, ConversationID: conv.ID, ItemID: b.ID, DueAt: time.Now().Add(time.Hour)}, 1); !errors.Is(err, ErrFollowupLimit) {
		t.Fatalf("follow-up cap = %v", err)
	}
	due, err := w.ListDueFollowups(ctx, time.Now())
	if err != nil || len(due) != 1 || due[0].ID != fu.ID {
		t.Fatalf("due = %+v, %v", due, err)
	}
	if ok, err := w.ClaimFollowup(ctx, fu.ID); err != nil || !ok {
		t.Fatalf("claim = %v, %v", ok, err)
	}
	if ok, _ := w.ClaimFollowup(ctx, fu.ID); ok {
		t.Fatal("a follow-up must be claimable only once")
	}
	if err := w.ReleaseFollowup(ctx, fu.ID); err != nil {
		t.Fatal(err)
	}

	// Completing the item cancels its pending follow-up and sorts it last.
	done := true
	if _, err := w.UpdateItem(ctx, u.ID, bot.ID, a.ID, BotWorkPatch{Done: &done}); err != nil {
		t.Fatal(err)
	}
	fups, _ := w.ListFollowups(ctx, u.ID, bot.ID)
	if len(fups) != 1 || fups[0].Status != FollowupCancelled {
		t.Fatalf("follow-ups after complete = %+v", fups)
	}
	items, _ := w.ListItems(ctx, u.ID, bot.ID)
	if len(items) != 2 || items[0].ID != b.ID || items[1].Status != WorkItemDone || items[1].CompletedAt == nil {
		t.Fatalf("items = %+v", items)
	}
	// Another user's id is invisible.
	if _, err := w.GetItem(ctx, "00000000-0000-0000-0000-000000000000", bot.ID, a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign get = %v", err)
	}
	if err := w.CancelFollowup(ctx, u.ID, bot.ID, fu.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancel settled follow-up = %v", err)
	}
	// Deleting the item cascades to its follow-ups.
	if err := w.DeleteItem(ctx, u.ID, bot.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if fups, _ := w.ListFollowups(ctx, u.ID, bot.ID); len(fups) != 0 {
		t.Fatalf("follow-ups survived item delete: %+v", fups)
	}
}
