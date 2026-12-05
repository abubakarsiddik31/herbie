package storage

import (
	"context"
	"errors"
	"testing"
)

func TestSkillsIntegration(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	users := NewUsers(pool)
	mk := func(email string) string {
		u, err := users.Create(ctx, email, "hash")
		if err != nil {
			u, err = users.ByEmail(ctx, email)
		}
		if err != nil {
			t.Fatalf("user setup: %v", err)
		}
		return u.ID
	}
	uid, other := mk("skills@test.dev"), mk("skills-other@test.dev")
	if _, err := pool.Exec(ctx, `DELETE FROM skills WHERE user_id IN ($1, $2)`, uid, other); err != nil {
		t.Fatalf("clean skills: %v", err)
	}
	store := NewSkills(pool)

	a, err := store.Create(ctx, Skill{UserID: uid, Name: "expense-report", Description: "file expenses", Steps: "1. go", Enabled: true}, 2)
	if err != nil || a.ID == "" || a.Source != SkillSourceUser || !a.Enabled {
		t.Fatalf("create = %+v, %v", a, err)
	}
	if _, err := store.Create(ctx, Skill{UserID: uid, Name: "Expense-Report", Description: "d", Steps: "s"}, 2); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("case-insensitive duplicate = %v", err)
	}
	b, err := store.Create(ctx, Skill{UserID: uid, Name: "standup", Description: "d", Steps: "s", Source: SkillSourceBot, Enabled: false}, 2)
	if err != nil || b.Source != SkillSourceBot || b.Enabled {
		t.Fatalf("bot create = %+v, %v", b, err)
	}
	if _, err := store.Create(ctx, Skill{UserID: uid, Name: "third", Description: "d", Steps: "s"}, 2); !errors.Is(err, ErrSkillLimit) {
		t.Fatalf("limit = %v", err)
	}
	// The same name is free for another user, and the limit is per user.
	if _, err := store.Create(ctx, Skill{UserID: other, Name: "expense-report", Description: "d", Steps: "s", Enabled: true}, 2); err != nil {
		t.Fatalf("other user create: %v", err)
	}

	all, _ := store.List(ctx, uid)
	enabled, _ := store.ListEnabled(ctx, uid)
	if len(all) != 2 || len(enabled) != 1 || enabled[0].ID != a.ID {
		t.Fatalf("list = %d, enabled = %+v", len(all), enabled)
	}
	if n, _ := store.Count(ctx, uid); n != 2 {
		t.Fatalf("count = %d", n)
	}

	steps, off := "1. new", false
	up, err := store.Update(ctx, a.ID, uid, SkillPatch{Steps: &steps, Enabled: &off})
	if err != nil || up.Steps != steps || up.Enabled || up.Name != "expense-report" {
		t.Fatalf("update = %+v, %v", up, err)
	}
	dup := "standup"
	if _, err := store.Update(ctx, a.ID, uid, SkillPatch{Name: &dup}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("rename collision = %v", err)
	}
	if _, err := store.Update(ctx, a.ID, other, SkillPatch{Steps: &steps}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign update = %v", err)
	}
	if _, err := store.Get(ctx, a.ID, other); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign get = %v", err)
	}
	if err := store.Delete(ctx, a.ID, other); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign delete = %v", err)
	}
	if err := store.Delete(ctx, a.ID, uid); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := store.Delete(ctx, a.ID, uid); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete = %v", err)
	}
}
