package storage

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestWorkflowsCRUDPersistence(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	userID := testUser(t, ctx, "workflow-crud@test.dev")
	if _, err := pool.Exec(ctx, `DELETE FROM workflows WHERE user_id = $1`, userID); err != nil {
		t.Fatalf("cleanup: %v", err)
	}

	workflows := NewWorkflows(pool)

	// Create workflow
	wf, err := workflows.Create(ctx, Workflow{
		UserID:          userID,
		Name:            "GitHub Sync Flow",
		Description:     "Sync issues to Slack",
		TriggerType:     "webhook",
		WebhookSecret:   "sec_123",
		Nodes:           json.RawMessage(`[{"id":"1","type":"trigger_webhook"},{"id":"2","type":"http_request"}]`),
		Edges:           json.RawMessage(`[{"id":"e1-2","source":"1","target":"2"}]`),
		ExposeAsTool:    true,
		ToolName:        "github_slack_sync",
		ToolDescription: "Syncs github issues to slack",
		IsActive:        true,
	})
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	if wf.ID == "" || wf.Name != "GitHub Sync Flow" {
		t.Fatalf("unexpected workflow: %+v", wf)
	}

	// Get workflow
	got, err := workflows.Get(ctx, wf.ID, userID)
	if err != nil {
		t.Fatalf("get workflow: %v", err)
	}
	if got.ID != wf.ID || got.TriggerType != "webhook" || !got.ExposeAsTool {
		t.Fatalf("mismatch workflow: %+v", got)
	}

	// List workflows
	list, err := workflows.List(ctx, userID)
	if err != nil {
		t.Fatalf("list workflows: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("expected 1 workflow, got %d", len(list))
	}

	// List active tools
	tools, err := workflows.ListActiveTools(ctx, userID)
	if err != nil {
		t.Fatalf("list active tools: %v", err)
	}
	if len(tools) != 1 || tools[0].ToolName != "github_slack_sync" {
		t.Fatalf("expected 1 active tool, got %+v", tools)
	}

	// Update workflow
	newName := "GitHub Sync Flow Updated"
	newActive := false
	updated, err := workflows.Update(ctx, wf.ID, userID, WorkflowPatch{
		Name:     &newName,
		IsActive: &newActive,
	})
	if err != nil {
		t.Fatalf("update workflow: %v", err)
	}
	if updated.Name != newName || updated.IsActive != false {
		t.Fatalf("unexpected updated workflow: %+v", updated)
	}

	// Create run
	run, err := workflows.CreateRun(ctx, WorkflowRun{
		WorkflowID:    wf.ID,
		UserID:        userID,
		Status:        "running",
		TriggerSource: "webhook",
		InputData:     json.RawMessage(`{"event":"push"}`),
	})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	if run.ID == "" || run.Status != "running" {
		t.Fatalf("unexpected run: %+v", run)
	}

	// Update run
	run.Status = "success"
	run.OutputData = json.RawMessage(`{"sent":true}`)
	run.NodeResults = json.RawMessage(`{"1":{"status":"success"}}`)
	run.DurationMs = 150
	now := time.Now()
	run.FinishedAt = &now
	if err := workflows.UpdateRun(ctx, run); err != nil {
		t.Fatalf("update run: %v", err)
	}

	gotRun, err := workflows.GetRun(ctx, run.ID, userID)
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	if gotRun.Status != "success" || gotRun.DurationMs != 150 {
		t.Fatalf("unexpected got run: %+v", gotRun)
	}

	runs, err := workflows.ListRuns(ctx, wf.ID, userID, 10)
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("expected 1 run, got %d", len(runs))
	}

	// Credentials CRUD
	cred, err := workflows.CreateCredential(ctx, WorkflowCredential{
		UserID: userID,
		Name:   "slack_webhook_url",
		Type:   "bearer_token",
		Data:   json.RawMessage(`{"token":"xoxb-1234"}`),
	})
	if err != nil {
		t.Fatalf("create cred: %v", err)
	}
	if cred.ID == "" || cred.Name != "slack_webhook_url" {
		t.Fatalf("unexpected cred: %+v", cred)
	}

	creds, err := workflows.ListCredentials(ctx, userID)
	if err != nil {
		t.Fatalf("list creds: %v", err)
	}
	if len(creds) != 1 {
		t.Fatalf("expected 1 cred, got %d", len(creds))
	}

	// Delete workflow (cascades to runs)
	if err := workflows.Delete(ctx, wf.ID, userID); err != nil {
		t.Fatalf("delete workflow: %v", err)
	}
	if _, err := workflows.Get(ctx, wf.ID, userID); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	// Delete credential
	if err := workflows.DeleteCredential(ctx, cred.ID, userID); err != nil {
		t.Fatalf("delete cred: %v", err)
	}
	if _, err := workflows.GetCredential(ctx, cred.ID, userID); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestWorkflowVersionsRollbackAndPrune(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	userID := testUser(t, ctx, "workflow-versions@test.dev")
	if _, err := pool.Exec(ctx, `DELETE FROM workflows WHERE user_id = $1`, userID); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	store := NewWorkflows(pool).WithMaxVersions(3)

	wf, err := store.Create(ctx, Workflow{UserID: userID, Name: "v", Nodes: json.RawMessage(`[{"id":"a"}]`)})
	if err != nil || wf.Version != 1 {
		t.Fatalf("create: %v %+v", err, wf)
	}
	// Same graph, different key order/whitespace: no new version.
	same := json.RawMessage(`[ {"id":"a"} ]`)
	if wf, err = store.Update(ctx, wf.ID, userID, WorkflowPatch{Nodes: &same}); err != nil || wf.Version != 1 {
		t.Fatalf("identical save bumped version: %v %d", err, wf.Version)
	}
	for _, g := range []string{`[{"id":"b"}]`, `[{"id":"c"}]`, `[{"id":"d"}]`} {
		raw := json.RawMessage(g)
		if wf, err = store.Update(ctx, wf.ID, userID, WorkflowPatch{Nodes: &raw}); err != nil {
			t.Fatalf("update: %v", err)
		}
	}
	if wf.Version != 4 {
		t.Fatalf("version = %d, want 4", wf.Version)
	}
	vs, err := store.ListVersions(ctx, wf.ID, userID)
	if err != nil || len(vs) != 3 || vs[0].Version != 4 || vs[2].Version != 2 {
		t.Fatalf("retention cap 3 should keep v4..v2, got %+v (%v)", vs, err)
	}
	if _, err := store.GetVersion(ctx, wf.ID, userID, 1); err != ErrNotFound {
		t.Fatalf("pruned v1 should be gone: %v", err)
	}

	rolled, err := store.Rollback(ctx, wf.ID, userID, 2)
	if err != nil || rolled.Version != 5 || string(rolled.Nodes) != `[{"id": "b"}]` {
		t.Fatalf("rollback: %v %+v", err, rolled)
	}
	if _, err := store.GetVersion(ctx, wf.ID, "00000000-0000-0000-0000-000000000000", 5); err != ErrNotFound {
		t.Fatalf("other user must not read versions: %v", err)
	}
}

func TestWorkflowScheduleClaimIsExclusive(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	userID := testUser(t, ctx, "workflow-sched@test.dev")
	if _, err := pool.Exec(ctx, `DELETE FROM workflows WHERE user_id = $1`, userID); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	store := NewWorkflows(pool)
	wf, err := store.Create(ctx, Workflow{UserID: userID, Name: "s", TriggerType: "schedule", ScheduleCron: "* * * * *", IsActive: true})
	if err != nil || wf.LastScheduledAt == nil {
		t.Fatalf("create: %v %+v", err, wf)
	}
	list, err := store.ListScheduled(ctx)
	if err != nil || len(list) == 0 {
		t.Fatalf("list scheduled: %v %d", err, len(list))
	}
	now := time.Now()
	first, _ := store.ClaimScheduled(ctx, wf.ID, wf.LastScheduledAt, now)
	second, _ := store.ClaimScheduled(ctx, wf.ID, wf.LastScheduledAt, now.Add(time.Second))
	if !first || second {
		t.Fatalf("claim first=%v second=%v, want true/false", first, second)
	}
	// GetByID is owner-unscoped and returns the full graph for the claimed
	// workflow (the scheduler loads the graph after the claim).
	full, err := store.GetByID(ctx, wf.ID)
	if err != nil || full.ID != wf.ID {
		t.Fatalf("get by id: %v %+v", err, full)
	}
}
