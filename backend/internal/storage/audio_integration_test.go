package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestAudioClipsLifecycle(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	userID := testUser(t, ctx, "audio-store@test.dev")
	other := testUser(t, ctx, "audio-other@test.dev")
	if _, err := pool.Exec(ctx, `DELETE FROM audio_clips WHERE user_id = $1`, userID); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	conv, err := NewConversations(pool).Create(ctx, userID, "Voice", ConversationPatch{})
	if err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	msgID, err := NewMessages(pool).Add(ctx, Message{ConversationID: conv.ID, UserID: userID, Role: "user", Content: "hi", Data: []byte("{}")})
	if err != nil {
		t.Fatalf("add message: %v", err)
	}
	store := NewAudioClips(pool)
	mk := func(transcript string) AudioClip {
		id := uuid.NewString()
		c, err := store.Create(ctx, AudioClip{
			ID: id, UserID: userID, ObjectKey: userID + "/audio/" + id + ".webm", Mime: "audio/webm",
			SizeBytes: 9, DurationMs: 1500, Transcript: transcript,
		})
		if err != nil {
			t.Fatalf("create: %v", err)
		}
		return c
	}
	a, b := mk("hello there"), mk("second")
	if a.MessageID != nil || a.DurationMs != 1500 || a.Transcript != "hello there" {
		t.Fatalf("round trip: %+v", a)
	}
	if _, err := store.Get(ctx, a.ID, other); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user get: %v", err)
	}
	if got, err := store.Unattached(ctx, userID, []string{a.ID, b.ID}); err != nil || len(got) != 2 || got[0].ID != a.ID {
		t.Fatalf("unattached: %+v %v", got, err)
	}
	if _, err := store.Unattached(ctx, other, []string{a.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign unattached: %v", err)
	}

	if err := store.Attach(ctx, userID, conv.ID, msgID, []string{a.ID}); err != nil {
		t.Fatalf("attach: %v", err)
	}
	if err := store.Attach(ctx, userID, conv.ID, msgID, []string{a.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("attached clips cannot be re-attached: %v", err)
	}
	if _, err := store.Unattached(ctx, userID, []string{a.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("attached clip is not unattached: %v", err)
	}
	by, err := store.ByMessages(ctx, userID, []string{msgID})
	if err != nil || len(by[msgID]) != 1 || by[msgID][0].ID != a.ID {
		t.Fatalf("by messages: %+v %v", by, err)
	}
	if keys, err := store.ObjectKeys(ctx, userID, conv.ID, ""); err != nil || len(keys) != 1 {
		t.Fatalf("conversation keys: %v %v", keys, err)
	}
	if _, err := store.Delete(ctx, a.ID, userID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("attached clip must not be deletable: %v", err)
	}
	if _, err := store.Delete(ctx, b.ID, other); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user delete: %v", err)
	}

	stale := mk("stale")
	if _, err := pool.Exec(ctx, `UPDATE audio_clips SET created_at = now() - interval '2 days' WHERE id = $1`, stale.ID); err != nil {
		t.Fatal(err)
	}
	keys, err := store.ExpireUnattached(ctx, time.Now().Add(-24*time.Hour))
	found := false
	for _, k := range keys {
		found = found || k == stale.ObjectKey
	}
	if err != nil || !found {
		t.Fatalf("expire: %v %v", keys, err)
	}
	if _, err := store.Get(ctx, b.ID, userID); err != nil {
		t.Fatalf("fresh unattached clip must survive: %v", err)
	}
}
