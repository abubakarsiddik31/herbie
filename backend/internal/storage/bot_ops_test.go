package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
)

// Needs Postgres (TEST_DATABASE_URL): retry scheduling, per-bot spend, the
// bot ops settings round-trip and the notification inbox.
func TestBotOperations(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	users := NewUsers(pool)
	user, err := users.Create(ctx, "bot-ops@test.dev", "hash")
	if errors.Is(err, auth.ErrEmailTaken) {
		user, err = users.ByEmail(ctx, "bot-ops@test.dev")
	}
	if err != nil {
		t.Fatalf("user setup: %v", err)
	}
	other, err := users.Create(ctx, "bot-ops-other@test.dev", "hash")
	if errors.Is(err, auth.ErrEmailTaken) {
		other, err = users.ByEmail(ctx, "bot-ops-other@test.dev")
	}
	if err != nil {
		t.Fatalf("user setup: %v", err)
	}

	bots := NewBots(pool)
	bot, err := bots.Create(ctx, Bot{UserID: user.ID, Name: "Ops", MaxRetries: 2, BudgetDailyMicroUSD: 5000,
		NotifyOn: "always", NotifyEmail: true, NotifyWebhookURL: "https://example.com/hook"})
	if err != nil {
		t.Fatalf("bot: %v", err)
	}
	got, err := bots.Get(ctx, user.ID, bot.ID)
	if err != nil || got.MaxRetries != 2 || got.BudgetDailyMicroUSD != 5000 || got.NotifyOn != "always" ||
		!got.NotifyEmail || got.NotifyWebhookURL != "https://example.com/hook" {
		t.Fatalf("ops round-trip: %v %+v", err, got)
	}
	monthly, mode := int64(9000), "none"
	got, err = bots.Update(ctx, user.ID, bot.ID, BotPatch{BudgetMonthlyMicroUSD: &monthly, NotifyOn: &mode})
	if err != nil || got.BudgetMonthlyMicroUSD != 9000 || got.NotifyOn != "none" || got.BudgetDailyMicroUSD != 5000 {
		t.Fatalf("ops patch: %v %+v", err, got)
	}
	defaults, err := bots.Create(ctx, Bot{UserID: user.ID, Name: "Defaults"})
	if err != nil || defaults.NotifyOn != "failure" {
		t.Fatalf("notify default: %v %+v", err, defaults)
	}

	conv, err := NewConversations(pool).Create(ctx, user.ID, "ops", ConversationPatch{})
	if err != nil {
		t.Fatalf("conversation: %v", err)
	}
	runs := NewBotRuns(pool)
	run, err := runs.Create(ctx, BotRun{BotID: bot.ID, ConversationID: conv.ID, UserID: user.ID, Task: "t"})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	// Drain anything other tests left queued so the claim below is ours.
	for {
		c, err := runs.ClaimNext(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if c == nil || c.ID == run.ID {
			break
		}
	}

	// A retry holds the run back until retry_at, then releases it.
	if err := runs.SetRetry(ctx, run.ID, 1, time.Now().Add(time.Hour), 10, 5, 1, 700, "boom"); err != nil {
		t.Fatalf("set retry: %v", err)
	}
	if c, err := runs.ClaimNext(ctx); err != nil || (c != nil && c.ID == run.ID) {
		t.Fatalf("a run inside its backoff was claimed: %v %+v", err, c)
	}
	held, _ := runs.Get(ctx, user.ID, run.ID)
	if held.Status != "queued" || held.Attempt != 1 || held.RetryAt == nil || held.Error != "boom" || held.StartedAt != nil {
		t.Fatalf("retry state: %+v", held)
	}
	// Elapse the backoff directly: SetRetry only accepts a live (running) run.
	if _, err := pool.Exec(ctx, `UPDATE bot_runs SET retry_at = now() - interval '1 second' WHERE id = $1`, run.ID); err != nil {
		t.Fatal(err)
	}
	c, err := runs.ClaimNext(ctx)
	if err != nil || c == nil || c.ID != run.ID || c.Attempt != 1 {
		t.Fatalf("elapsed retry not claimable: %v %+v", err, c)
	}

	// Finishing adds to the failed attempt's usage and clears retry_at.
	if err := runs.SetFinished(ctx, run.ID, "succeeded", 20, 10, 2, 300, ""); err != nil {
		t.Fatal(err)
	}
	done, _ := runs.Get(ctx, user.ID, run.ID)
	if done.InputTokens != 30 || done.OutputTokens != 15 || done.Requests != 3 || done.CostMicroUsd != 1000 || done.RetryAt != nil || done.Error != "" {
		t.Fatalf("accumulated usage: %+v", done)
	}
	if n, err := runs.SpendSince(ctx, bot.ID, time.Now().Add(-time.Hour)); err != nil || n != 1000 {
		t.Fatalf("spend since: %v %d", err, n)
	}
	if n, err := runs.SpendSince(ctx, bot.ID, time.Now().Add(time.Hour)); err != nil || n != 0 {
		t.Fatalf("spend in the future: %v %d", err, n)
	}

	// Inbox: one row per run, per-user reads.
	notifs := NewBotNotifications(pool)
	n1, created, err := notifs.Create(ctx, BotNotification{UserID: user.ID, BotID: bot.ID, RunID: run.ID, Kind: "run_failed", Title: "t", Body: "b"})
	if err != nil || !created || n1.ID == "" {
		t.Fatalf("create: %v %v %+v", err, created, n1)
	}
	if _, created, err := notifs.Create(ctx, BotNotification{UserID: user.ID, BotID: bot.ID, RunID: run.ID, Kind: "run_failed"}); err != nil || created {
		t.Fatalf("duplicate run notification: %v created=%v", err, created)
	}
	if cnt, _ := notifs.UnreadCount(ctx, user.ID); cnt < 1 {
		t.Fatalf("unread = %d", cnt)
	}
	if n, err := notifs.MarkRead(ctx, other.ID, []string{n1.ID}); err != nil || n != 0 {
		t.Fatalf("other user marked my notification read: %v %d", err, n)
	}
	if n, err := notifs.MarkRead(ctx, user.ID, []string{n1.ID}); err != nil || n != 1 {
		t.Fatalf("mark read: %v %d", err, n)
	}
	list, err := notifs.List(ctx, user.ID, true, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range list {
		if n.ID == n1.ID {
			t.Fatalf("read notification still listed as unread")
		}
	}
}
