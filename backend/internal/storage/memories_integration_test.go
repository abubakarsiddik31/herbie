package storage

import (
	"context"
	"errors"
	"testing"
)

func TestMemoriesLifecycleIntegration(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	users := NewUsers(pool)
	u1, err := users.Create(ctx, "mem1@test.dev", "hash")
	if err != nil {
		t.Fatal(err)
	}
	u2, err := users.Create(ctx, "mem2@test.dev", "hash")
	if err != nil {
		t.Fatal(err)
	}
	proj, err := NewProjects(pool).Create(ctx, Project{UserID: u1.ID, Name: "P"})
	if err != nil {
		t.Fatal(err)
	}
	mems := NewMemories(pool)

	a, created, err := mems.Create(ctx, u1.ID, NewMemory{Content: "Likes tea"})
	if err != nil || !created || a.Scope != MemoryScopeGlobal || a.Status != MemoryActive {
		t.Fatalf("create: %+v created=%v err=%v", a, created, err)
	}
	// Dedupe merges, promotes a proposal and keeps the pin.
	p, _, _ := mems.Create(ctx, u1.ID, NewMemory{Content: "Prefers metric", Status: MemoryProposed, Source: "auto"})
	if p.Status != MemoryProposed {
		t.Fatalf("proposal: %+v", p)
	}
	merged, created, err := mems.Create(ctx, u1.ID, NewMemory{Content: "  PREFERS  metric ", Pinned: true})
	if err != nil || created || merged.ID != p.ID || merged.Status != MemoryActive || !merged.Pinned {
		t.Fatalf("merge: %+v created=%v err=%v", merged, created, err)
	}
	// Same text in another scope / user is a distinct memory.
	if _, created, _ := mems.Create(ctx, u1.ID, NewMemory{Content: "Likes tea", Scope: MemoryScopeProject, ProjectID: &proj.ID}); !created {
		t.Fatal("project-scoped duplicate of a global fact must be allowed")
	}
	if _, created, _ := mems.Create(ctx, u2.ID, NewMemory{Content: "Likes tea"}); !created {
		t.Fatal("other user's identical fact must be allowed")
	}

	// Scope isolation + pinned-first + proposals excluded.
	_, _, _ = mems.Create(ctx, u1.ID, NewMemory{Content: "Needs review", Status: MemoryProposed})
	active, err := mems.ListActive(ctx, u1.ID, "")
	if err != nil || len(active) != 2 || !active[0].Pinned {
		t.Fatalf("active (no project): %+v err=%v", active, err)
	}
	active, _ = mems.ListActive(ctx, u1.ID, proj.ID)
	if len(active) != 3 {
		t.Fatalf("active (project): %+v", active)
	}

	// Edit into a duplicate is rejected; plain edit works; other users 404.
	dup := "likes tea"
	if _, err := mems.Update(ctx, u1.ID, merged.ID, MemoryPatch{Content: &dup}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("dup edit: %v", err)
	}
	edited := "Prefers imperial"
	if got, err := mems.Update(ctx, u1.ID, merged.ID, MemoryPatch{Content: &edited}); err != nil || got.Content != edited {
		t.Fatalf("edit: %+v %v", got, err)
	}
	if _, err := mems.Update(ctx, u2.ID, merged.ID, MemoryPatch{Content: &edited}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user edit: %v", err)
	}
	// Deleting a project removes its scoped memories.
	if _, err := pool.Exec(ctx, `DELETE FROM projects WHERE id = $1`, proj.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := mems.List(ctx, u1.ID); len(list) != 3 {
		t.Fatalf("after project delete: %+v", list)
	}
}

// M12: a project-scope memory without a project id breaks the table's CHECK
// constraint; the store maps it to ErrInvalid so callers answer 4xx, not 500.
func TestMemoriesScopeWithoutProjectIsInvalid(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	u1 := testUser(t, ctx, "mem-scope@test.dev")
	mems := NewMemories(pool)

	project := MemoryScopeProject
	if _, _, err := mems.Create(ctx, u1, NewMemory{Content: "scoped", Scope: project}); err != ErrInvalid {
		t.Fatalf("create project scope without project: %v, want ErrInvalid", err)
	}
	if _, err := mems.Update(ctx, u1, "00000000-0000-0000-0000-000000000000", MemoryPatch{Scope: &project}); err != ErrInvalid {
		t.Fatalf("update into project scope without project: %v, want ErrInvalid", err)
	}
}
