package storage

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDocumentsCRUD(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	users := NewUsers(pool)
	user, err := users.Create(ctx, "docs-crud@test.dev", "hash")
	if err != nil {
		user, err = users.ByEmail(ctx, "docs-crud@test.dev") // keep the test re-runnable
	}
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	other, err := users.Create(ctx, "docs-crud-other@test.dev", "hash")
	if err != nil {
		other, err = users.ByEmail(ctx, "docs-crud-other@test.dev")
	}
	if err != nil {
		t.Fatalf("seed other user: %v", err)
	}

	repo := NewDocuments(pool)
	d, err := repo.Create(ctx, Document{
		UserID: user.ID, ObjectKey: user.ID + "/d1/a.txt", Filename: "a.txt",
		Mime: "text/plain", SizeBytes: 12,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if d.Status != "pending" || d.ChunkCount != 0 || d.Attempts != 0 {
		t.Fatalf("defaults not applied: %+v", d)
	}

	got, err := repo.Get(ctx, d.ID, user.ID)
	if err != nil || got.Filename != "a.txt" {
		t.Fatalf("get: %v %+v", err, got)
	}

	if err := setDocStatus(ctx, pool, d.ID, "ready", "", 7); err != nil {
		t.Fatalf("set status: %v", err)
	}
	got, _ = repo.Get(ctx, d.ID, user.ID)
	if got.Status != "ready" || got.ChunkCount != 7 || got.Error != "" {
		t.Fatalf("ready row: %+v", got)
	}

	if err := setDocStatus(ctx, pool, d.ID, "failed", "boom", 0); err != nil {
		t.Fatalf("set failed: %v", err)
	}
	got, _ = repo.Get(ctx, d.ID, user.ID)
	if got.Status != "failed" || got.Error != "boom" {
		t.Fatalf("failed row: %+v", got)
	}

	list, err := repo.List(ctx, user.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", err, list)
	}

	if cross, _ := repo.List(ctx, other.ID); len(cross) != 0 {
		t.Fatalf("cross-user leak: %v", cross)
	}
	if _, err := repo.Get(ctx, d.ID, other.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user get = %v, want ErrNotFound", err)
	}

	if err := repo.Delete(ctx, d.ID, user.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := repo.Get(ctx, d.ID, user.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("post-delete get = %v, want ErrNotFound", err)
	}
	if err := repo.Delete(ctx, d.ID, user.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("double delete = %v, want ErrNotFound", err)
	}
}

func TestReadyIDsByProjectScopesAndFiltersStatus(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	users := NewUsers(pool)
	user, err := users.Create(ctx, "docs-ids@test.dev", "hash")
	if err != nil {
		user, err = users.ByEmail(ctx, "docs-ids@test.dev")
	}
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	projects := NewProjects(pool)
	p1, err := projects.Create(ctx, Project{UserID: user.ID, Name: "P1"})
	if err != nil {
		t.Fatalf("create p1: %v", err)
	}
	p2, err := projects.Create(ctx, Project{UserID: user.ID, Name: "P2"})
	if err != nil {
		t.Fatalf("create p2: %v", err)
	}

	repo := NewDocuments(pool)
	n := 0
	mk := func(projectID *string, status string) Document {
		n++
		d, err := repo.Create(ctx, Document{
			UserID: user.ID, ObjectKey: fmt.Sprintf("%s/%d.txt", user.ID, n),
			Filename: fmt.Sprintf("f-%d.txt", n), Mime: "text/plain", SizeBytes: 1,
			ProjectID: projectID,
		})
		if err != nil {
			t.Fatalf("create doc %d: %v", n, err)
		}
		if status != "pending" {
			if err := setDocStatus(ctx, pool, d.ID, status, "", 1); err != nil {
				t.Fatalf("set status %d: %v", n, err)
			}
		}
		return d
	}
	ready := mk(&p1.ID, "ready")
	mk(&p1.ID, "processing")
	mk(&p1.ID, "pending")
	mk(&p1.ID, "failed")
	mk(&p2.ID, "ready")
	mk(nil, "ready")

	ids, err := repo.ReadyIDsByProject(ctx, p1.ID, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != ready.ID {
		t.Fatalf("p1 ready ids = %v, want [%s]", ids, ready.ID)
	}
	if other, err := repo.ReadyIDsByProject(ctx, p2.ID, user.ID); err != nil || len(other) != 1 {
		t.Fatalf("p2 ready ids = %v err=%v", other, err)
	}
	other, err := users.Create(ctx, "docs-ids-other@test.dev", "hash")
	if err != nil {
		other, err = users.ByEmail(ctx, "docs-ids-other@test.dev")
	}
	if err != nil {
		t.Fatalf("seed other user: %v", err)
	}
	p3, err := projects.Create(ctx, Project{UserID: other.ID, Name: "P3"})
	if err != nil {
		t.Fatalf("create p3: %v", err)
	}
	otherDoc, err := repo.Create(ctx, Document{
		UserID: other.ID, ObjectKey: other.ID + "/x.txt", Filename: "x.txt",
		Mime: "text/plain", SizeBytes: 1, ProjectID: &p3.ID,
	})
	if err != nil {
		t.Fatalf("create other doc: %v", err)
	}
	if err := setDocStatus(ctx, pool, otherDoc.ID, "ready", "", 1); err != nil {
		t.Fatalf("ready other doc: %v", err)
	}
	if got, err := repo.ReadyIDsByProject(ctx, p3.ID, other.ID); err != nil || len(got) != 1 || got[0] != otherDoc.ID {
		t.Fatalf("other user's ids = %v err=%v", got, err)
	}
	if cross, err := repo.ReadyIDsByProject(ctx, p1.ID, other.ID); err != nil || len(cross) != 0 {
		t.Fatalf("cross-user ids = %v err=%v", cross, err)
	}
}

func setDocStatus(ctx context.Context, pool *pgxpool.Pool, id, status, errMsg string, chunks int) error {
	_, err := pool.Exec(ctx,
		`UPDATE documents SET status = $2, error = NULLIF($3, ''), chunk_count = $4 WHERE id = $1`,
		id, status, errMsg, chunks)
	return err
}

func TestConversationAttachmentsScopeDedupeAndQuota(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	users := NewUsers(pool)
	user, err := users.Create(ctx, "att-scope@test.dev", "hash")
	if err != nil {
		user, err = users.ByEmail(ctx, "att-scope@test.dev")
	}
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	convs := NewConversations(pool)
	conv, err := convs.Create(ctx, user.ID, "att", ConversationPatch{})
	if err != nil {
		t.Fatalf("conversation: %v", err)
	}
	repo := NewDocuments(pool)
	mk := func(name, hash string, size int64, cid *string) Document {
		return Document{UserID: user.ID, ObjectKey: user.ID + "/" + name, Filename: name, Mime: "text/plain", SizeBytes: size, ContentHash: hash, ConversationID: cid}
	}
	q := DocQuota{AttachMaxCount: 2, AttachMaxBytes: 100}

	a, err := repo.CreateChecked(ctx, mk("a.txt", "h-"+conv.ID+"-a", 60, &conv.ID), q)
	if err != nil {
		t.Fatalf("attach a: %v", err)
	}
	// Same bytes as a library document is a different scope, not a duplicate.
	if _, err := repo.CreateChecked(ctx, mk("a-lib.txt", "h-"+conv.ID+"-a", 5, nil), q); err != nil {
		t.Fatalf("library copy: %v", err)
	}
	var dup *DuplicateDocumentError
	if _, err := repo.CreateChecked(ctx, mk("a2.txt", "h-"+conv.ID+"-a", 5, &conv.ID), q); !errors.As(err, &dup) {
		t.Fatalf("want duplicate, got %v", err)
	}
	var qe *QuotaExceededError
	if _, err := repo.CreateChecked(ctx, mk("b.txt", "h-"+conv.ID+"-b", 50, &conv.ID), q); !errors.As(err, &qe) || !qe.Attachments {
		t.Fatalf("want attachment bytes quota, got %v", err)
	}
	if _, err := repo.CreateChecked(ctx, mk("c.txt", "h-"+conv.ID+"-c", 10, &conv.ID), q); err != nil {
		t.Fatalf("attach c: %v", err)
	}
	if _, err := repo.CreateChecked(ctx, mk("d.txt", "h-"+conv.ID+"-d", 1, &conv.ID), q); !errors.As(err, &qe) || !qe.Attachments {
		t.Fatalf("want attachment count quota, got %v", err)
	}

	lib, _ := repo.ListLibrary(ctx, user.ID)
	for _, d := range lib {
		if d.ConversationID != nil {
			t.Fatalf("library listing leaked an attachment: %+v", d)
		}
	}
	if err := setDocStatus(ctx, pool, a.ID, "ready", "", 1); err != nil {
		t.Fatal(err)
	}
	ids, err := repo.ReadyIDsByConversation(ctx, conv.ID, user.ID)
	if err != nil || len(ids) != 1 || ids[0] != a.ID {
		t.Fatalf("ready ids: %v %v", ids, err)
	}
	libIDs, _ := repo.ReadyIDsLibrary(ctx, user.ID)
	for _, id := range libIDs {
		if id == a.ID {
			t.Fatal("attachment in library scope")
		}
	}
	// Deleting the conversation cascades to its attachments.
	if err := convs.Delete(ctx, conv.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Get(ctx, a.ID, user.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("attachment should be gone, got %v", err)
	}
}
