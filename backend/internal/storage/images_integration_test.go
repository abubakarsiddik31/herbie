package storage

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestGeneratedImagesPersistence(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	userID := testUser(t, ctx, "images-store@test.dev")
	other := testUser(t, ctx, "images-other@test.dev")
	if _, err := pool.Exec(ctx, `DELETE FROM generated_images WHERE user_id = $1`, userID); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	conv, err := NewConversations(pool).Create(ctx, userID, "Art", ConversationPatch{})
	if err != nil {
		t.Fatalf("create conversation: %v", err)
	}
	store := NewImages(pool)

	mk := func(prompt string, convID *string, source *string) GeneratedImage {
		id := uuid.NewString()
		g, err := store.Create(ctx, GeneratedImage{
			ID: id, UserID: userID, ConversationID: convID, SourceImageID: source,
			ObjectKey: userID + "/images/" + id + ".png", MediaType: "image/png", SizeBytes: 12,
			Prompt: prompt, Provider: "openai", Model: "gpt-image-1",
		})
		if err != nil {
			t.Fatalf("create %q: %v", prompt, err)
		}
		return g
	}
	first := mk("first", &conv.ID, nil)
	second := mk("second", nil, &first.ID)
	third := mk("third", &conv.ID, nil)
	if first.CreatedAt.IsZero() || second.SourceImageID == nil || *second.SourceImageID != first.ID {
		t.Fatalf("create round trip: %+v %+v", first, second)
	}

	all, err := store.List(ctx, userID, ImageFilter{})
	if err != nil || len(all) != 3 || all[0].ID != third.ID {
		t.Fatalf("list newest first: %+v %v", all, err)
	}
	page, err := store.List(ctx, userID, ImageFilter{Before: all[0].ID, Limit: 1})
	if err != nil || len(page) != 1 || page[0].ID != all[1].ID {
		t.Fatalf("keyset page: %+v %v", page, err)
	}
	inConv, err := store.List(ctx, userID, ImageFilter{ConversationID: conv.ID})
	if err != nil || len(inConv) != 2 {
		t.Fatalf("conversation filter: %+v %v", inConv, err)
	}
	if got, err := store.List(ctx, other, ImageFilter{}); err != nil || len(got) != 0 {
		t.Fatalf("another user must see nothing: %+v %v", got, err)
	}

	if _, err := store.Get(ctx, first.ID, other); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user get: %v", err)
	}
	keys, err := store.ObjectKeys(ctx, userID, conv.ID, "")
	if err != nil || len(keys) != 2 {
		t.Fatalf("conversation keys: %v %v", keys, err)
	}

	// The project filter (and ObjectKeys by project) compares typed uuid
	// parameters, not a column-side ::text cast (M7).
	proj, err := NewProjects(pool).Create(ctx, Project{UserID: userID, Name: "Art board"})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE generated_images SET project_id=$2 WHERE id=$1`, third.ID, proj.ID); err != nil {
		t.Fatalf("scope image: %v", err)
	}
	inProj, err := store.List(ctx, userID, ImageFilter{ProjectID: proj.ID})
	if err != nil || len(inProj) != 1 || inProj[0].ID != third.ID {
		t.Fatalf("project filter: %+v %v", inProj, err)
	}
	projKeys, err := store.ObjectKeys(ctx, userID, "", proj.ID)
	if err != nil || len(projKeys) != 1 {
		t.Fatalf("project keys: %v %v", projKeys, err)
	}

	if _, err := store.Delete(ctx, first.ID, other); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user delete: %v", err)
	}
	deleted, err := store.Delete(ctx, first.ID, userID)
	if err != nil || deleted.ObjectKey != first.ObjectKey {
		t.Fatalf("delete: %+v %v", deleted, err)
	}
	if got, err := store.Get(ctx, second.ID, userID); err != nil || got.SourceImageID != nil {
		t.Fatalf("deleting the source must null the edit's link: %+v %v", got, err)
	}

	if err := NewConversations(pool).Delete(ctx, conv.ID, userID); err != nil {
		t.Fatalf("delete conversation: %v", err)
	}
	left, err := store.List(ctx, userID, ImageFilter{})
	if err != nil || len(left) != 1 || left[0].ID != second.ID {
		t.Fatalf("deleting the conversation must drop its images: %+v %v", left, err)
	}
}
