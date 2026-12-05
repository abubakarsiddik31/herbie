package storage

import (
	"context"
	"errors"
	"testing"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
)

func TestResearchRunsLifecycle(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	user, err := NewUsers(pool).Create(ctx, "research-runs@test.dev", "hash")
	if errors.Is(err, auth.ErrEmailTaken) {
		user, err = NewUsers(pool).ByEmail(ctx, "research-runs@test.dev")
	}
	if err != nil {
		t.Fatalf("user setup: %v", err)
	}
	store := NewResearchRuns(pool)
	for {
		stale, err := store.ClaimNext(ctx)
		if err != nil {
			t.Fatalf("drain queue: %v", err)
		}
		if stale == nil {
			break
		}
		if _, err := store.Finish(ctx, stale.ID, ResearchOutcome{Status: "cancelled", Sources: []byte("[]"), Claims: []byte("[]")}); err != nil {
			t.Fatalf("drain finish: %v", err)
		}
	}

	run, err := store.Create(ctx, ResearchRun{UserID: user.ID, Question: "What is X?", Model: "m"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if run.ID == "" || run.Status != "queued" || string(run.Events) != "[]" || run.ConversationID != "" || run.BotID != "" {
		t.Fatalf("defaults: %+v", run)
	}
	if n, err := store.CountActive(ctx, user.ID); err != nil || n < 1 {
		t.Fatalf("count active: %d %v", n, err)
	}

	claimed, err := store.ClaimNext(ctx)
	if err != nil || claimed == nil || claimed.ID != run.ID || claimed.Status != "running" {
		t.Fatalf("claim: %v %+v", err, claimed)
	}
	if again, err := store.ClaimNext(ctx); err != nil || again != nil {
		t.Fatalf("empty claim: %v %+v", err, again)
	}

	prog := ResearchProgress{Stage: "search", Plan: []byte(`{"items":[{"id":"plan","status":"completed"}]}`),
		Events: []byte(`[{"stage":"plan","message":"ok"}]`), Sources: []byte(`[{"index":1}]`), Claims: []byte("[]")}
	if err := store.UpdateProgress(ctx, run.ID, prog); err != nil {
		t.Fatalf("progress: %v", err)
	}
	got, err := store.Get(ctx, user.ID, run.ID)
	if err != nil || got.Stage != "search" || got.StartedAt == nil {
		t.Fatalf("get: %v %+v", err, got)
	}

	if err := store.RecoverRunning(ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	got, _ = store.Get(ctx, user.ID, run.ID)
	if got.Status != "queued" || got.StartedAt != nil {
		t.Fatalf("after recover: %+v", got)
	}
	if _, err := store.ClaimNext(ctx); err != nil {
		t.Fatalf("reclaim: %v", err)
	}

	ok, err := store.Finish(ctx, run.ID, ResearchOutcome{Status: "succeeded", Report: "# R [1]", Sources: []byte(`[{"index":1}]`),
		Claims: []byte("[]"), InputTokens: 10, OutputTokens: 5, Requests: 3, CostMicroUsd: 42})
	if err != nil || !ok {
		t.Fatalf("finish: %v %v", ok, err)
	}
	if ok, _ := store.Finish(ctx, run.ID, ResearchOutcome{Status: "failed", Sources: []byte("[]"), Claims: []byte("[]")}); ok {
		t.Fatal("a terminal run must not be overwritten")
	}
	got, _ = store.Get(ctx, user.ID, run.ID)
	if got.Status != "succeeded" || got.Report != "# R [1]" || got.CostMicroUsd != 42 || got.FinishedAt == nil {
		t.Fatalf("after finish: %+v", got)
	}
	if err := store.UpdateProgress(ctx, run.ID, prog); err != nil {
		t.Fatalf("late progress: %v", err)
	}
	if got, _ = store.Get(ctx, user.ID, run.ID); got.Stage == "search" && got.Status != "succeeded" {
		t.Fatalf("late progress must not touch a finished run: %+v", got)
	}

	if first, err := store.MarkDelivered(ctx, run.ID); err != nil || !first {
		t.Fatalf("deliver: %v %v", first, err)
	}
	if again, _ := store.MarkDelivered(ctx, run.ID); again {
		t.Fatal("delivery must be idempotent")
	}

	queued, err := store.Create(ctx, ResearchRun{UserID: user.ID, Question: "cancel me"})
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.CancelQueued(ctx, user.ID, queued.ID); err != nil || !ok {
		t.Fatalf("cancel queued: %v %v", ok, err)
	}
	if ok, _ := store.CancelQueued(ctx, user.ID, queued.ID); ok {
		t.Fatal("second cancel is a no-op")
	}
	if _, err := store.Get(ctx, "00000000-0000-0000-0000-000000000000", run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user's run must be invisible: %v", err)
	}

	list, err := store.List(ctx, user.ID, 10)
	if err != nil || len(list) < 2 || list[0].CreatedAt.Before(list[1].CreatedAt) {
		t.Fatalf("list newest first: %v %+v", err, list)
	}
	if err := store.Delete(ctx, user.ID, run.ID); err != nil {
		t.Fatalf("delete finished: %v", err)
	}
	if err := store.Delete(ctx, user.ID, run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
}
