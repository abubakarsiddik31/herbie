package storage

import (
	"context"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/reqid"
)

func TestAuditsCRUD(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	userID := testUser(t, ctx, "audit-test@test.dev")

	audits := NewAudits(pool)

	err := audits.RecordToolAudit(ctx, ToolAuditLog{
		UserID:        userID,
		CallerType:    "chat_agent",
		CallerID:      "conv-123",
		ToolName:      "web_search",
		Action:        "execute",
		InputSummary:  `{"query":"latest golang release"}`,
		OutputSummary: `Found Go 1.23 release notes`,
		Status:        "success",
		DurationMs:    150,
		CreatedAt:     time.Now(),
	})
	if err != nil {
		t.Fatalf("record tool audit: %v", err)
	}

	err = audits.RecordToolAudit(ctx, ToolAuditLog{
		UserID:        userID,
		CallerType:    "workflow",
		CallerID:      "wf-456",
		ToolName:      "github_sync",
		Action:        "execute",
		InputSummary:  `{"repo":"my-org/my-repo"}`,
		OutputSummary: ``,
		Status:        "failed",
		DurationMs:    300,
		CreatedAt:     time.Now().Add(1 * time.Second),
	})
	if err != nil {
		t.Fatalf("record second tool audit: %v", err)
	}

	list, err := audits.ListToolAudits(ctx, userID, 10)
	if err != nil {
		t.Fatalf("list tool audits: %v", err)
	}
	if len(list) < 2 {
		t.Fatalf("expected at least 2 audit logs, got %d", len(list))
	}

	if list[0].ToolName != "github_sync" || list[0].Status != "failed" {
		t.Errorf("expected newest audit first, got: %+v", list[0])
	}
	if list[1].ToolName != "web_search" || list[1].Status != "success" {
		t.Errorf("expected second audit next, got: %+v", list[1])
	}
}

func TestAuditRequestIDRoundTrip(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	userID := testUser(t, ctx, "audit-reqid@test.dev")
	audits := NewAudits(pool)

	if err := audits.RecordToolAudit(ctx, ToolAuditLog{
		UserID: userID, CallerType: "admin", CallerID: userID, ToolName: "rbac",
		Action: "update_role", Status: "success", RequestID: "explicit-req-1",
	}); err != nil {
		t.Fatalf("record explicit: %v", err)
	}
	if err := audits.RecordToolAudit(reqid.With(ctx, "ctx-req-0002"), ToolAuditLog{
		UserID: userID, CallerType: "admin", CallerID: userID, ToolName: "rbac",
		Action: "list_users", Status: "success", CreatedAt: time.Now().Add(time.Second),
	}); err != nil {
		t.Fatalf("record from ctx: %v", err)
	}

	list, err := audits.ListToolAudits(ctx, userID, 10)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	got := map[string]string{}
	for _, l := range list {
		got[l.Action] = l.RequestID
	}
	if got["update_role"] != "explicit-req-1" {
		t.Fatalf("explicit request id = %q", got["update_role"])
	}
	if got["list_users"] != "ctx-req-0002" {
		t.Fatalf("request id from context = %q", got["list_users"])
	}
}

func TestAuditSurvivesUserDelete(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	userID := testUser(t, ctx, "audit-gone@test.dev")
	audits := NewAudits(pool)

	if err := audits.RecordToolAudit(ctx, ToolAuditLog{
		UserID: userID, CallerType: "account", CallerID: userID, ToolName: "account",
		Action: "delete", Status: "success", RequestID: "gone-req-0001",
	}); err != nil {
		t.Fatalf("record: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID); err != nil {
		t.Fatalf("delete user: %v", err)
	}

	all, err := audits.ListAllToolAudits(ctx, 100)
	if err != nil {
		t.Fatalf("list after delete: %v", err)
	}
	var found *ToolAuditLog
	for i := range all {
		if all[i].RequestID == "gone-req-0001" {
			found = &all[i]
		}
	}
	if found == nil {
		t.Fatal("audit row was removed with the user")
	}
	if found.UserID != "" || found.CallerID != userID {
		t.Fatalf("surviving row user=%q caller=%q, want empty user and caller %q", found.UserID, found.CallerID, userID)
	}

	if err := audits.RecordToolAudit(ctx, ToolAuditLog{
		CallerType: "security", CallerID: userID, ToolName: "account", Action: "delete", Status: "failed",
	}); err != nil {
		t.Fatalf("record actor-less row: %v", err)
	}
}
