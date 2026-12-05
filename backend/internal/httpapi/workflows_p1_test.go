package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
)

func wfDo(t *testing.T, h http.Handler, token, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func graph(msg string) (any, any) {
	return []any{
			map[string]any{"id": "n1", "type": "manual", "name": "Start"},
			map[string]any{"id": "n2", "type": "code_transform", "name": "Set", "data": map[string]any{
				"fields": map[string]any{"msg": msg},
			}},
		}, []any{
			map[string]any{"id": "e1", "source": "n1", "target": "n2"},
		}
}

func TestWorkflowVersionRollbackAndReplayHTTP(t *testing.T) {
	store := newFakeWorkflowStore()
	h, tok := newWorkflowTestServer(t, store)

	nodes, edges := graph("v1 {{ $json.who }}")
	rec := wfDo(t, h, tok, "POST", "/api/workflows", map[string]any{"name": "wf", "nodes": nodes, "edges": edges})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body.String())
	}
	var wf workflowDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &wf)
	if wf.Version != 1 {
		t.Fatalf("initial version = %d", wf.Version)
	}

	// Run on v1.
	rec = wfDo(t, h, tok, "POST", "/api/workflows/"+wf.ID+"/run", map[string]any{"input": map[string]any{"who": "ann"}})
	var runResp struct{ Run workflowRunDTO }
	_ = json.Unmarshal(rec.Body.Bytes(), &runResp)
	if runResp.Run.Status != "success" || runResp.Run.WorkflowVersion != 1 {
		t.Fatalf("run = %+v (%s)", runResp.Run, rec.Body.String())
	}
	run1 := runResp.Run.ID

	// Edit the graph -> v2. An identical re-save must not create a version.
	n2, e2 := graph("v2 {{ $json.who }}")
	for i := 0; i < 2; i++ {
		rec = wfDo(t, h, tok, "PATCH", "/api/workflows/"+wf.ID, map[string]any{"nodes": n2, "edges": e2})
		if rec.Code != http.StatusOK {
			t.Fatalf("patch: %d %s", rec.Code, rec.Body.String())
		}
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &wf)
	if wf.Version != 2 {
		t.Fatalf("version after edit = %d, want 2", wf.Version)
	}

	rec = wfDo(t, h, tok, "GET", "/api/workflows/"+wf.ID+"/versions", nil)
	var vl struct{ Versions []workflowVersionDTO }
	_ = json.Unmarshal(rec.Body.Bytes(), &vl)
	if len(vl.Versions) != 2 || vl.Versions[0].Version != 2 {
		t.Fatalf("versions = %+v", vl.Versions)
	}

	// Replay with the current graph (v2) vs the run's own version (v1).
	rec = wfDo(t, h, tok, "POST", "/api/workflows/"+wf.ID+"/runs/"+run1+"/replay", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("replay: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &runResp)
	if runResp.Run.TriggerSource != "replay" || runResp.Run.ReplayOf == nil || *runResp.Run.ReplayOf != run1 || runResp.Run.WorkflowVersion != 2 {
		t.Fatalf("replay run = %+v", runResp.Run)
	}
	if !bytes.Contains(runResp.Run.OutputData, []byte("v2 ann")) {
		t.Fatalf("replay should reuse input on the current graph: %s", runResp.Run.OutputData)
	}

	rec = wfDo(t, h, tok, "POST", "/api/workflows/"+wf.ID+"/runs/"+run1+"/replay", map[string]any{"useRunVersion": true})
	_ = json.Unmarshal(rec.Body.Bytes(), &runResp)
	if runResp.Run.WorkflowVersion != 1 || !bytes.Contains(runResp.Run.OutputData, []byte("v1 ann")) {
		t.Fatalf("pinned replay = %+v %s", runResp.Run, runResp.Run.OutputData)
	}

	// Rollback to v1 creates v3 with v1's graph.
	rec = wfDo(t, h, tok, "POST", "/api/workflows/"+wf.ID+"/rollback", map[string]any{"version": 1})
	if rec.Code != http.StatusOK {
		t.Fatalf("rollback: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &wf)
	if wf.Version != 3 || !bytes.Contains(wf.Nodes, []byte("v1 ")) {
		t.Fatalf("after rollback: version=%d nodes=%s", wf.Version, wf.Nodes)
	}
	rec = wfDo(t, h, tok, "GET", "/api/workflows/"+wf.ID+"/versions/3", nil)
	var v3 workflowVersionDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &v3)
	if v3.Note != "rollback to v1" {
		t.Fatalf("v3 note = %q", v3.Note)
	}

	// Errors.
	if rec = wfDo(t, h, tok, "POST", "/api/workflows/"+wf.ID+"/rollback", map[string]any{"version": 99}); rec.Code != http.StatusNotFound {
		t.Fatalf("rollback to missing version: %d", rec.Code)
	}
	if rec = wfDo(t, h, tok, "POST", "/api/workflows/"+wf.ID+"/rollback", map[string]any{}); rec.Code != http.StatusBadRequest {
		t.Fatalf("rollback without version: %d", rec.Code)
	}
	if rec = wfDo(t, h, tok, "POST", "/api/workflows/"+wf.ID+"/runs/nope/replay", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("replay missing run: %d", rec.Code)
	}
}

func TestWorkflowScheduleValidationHTTP(t *testing.T) {
	store := newFakeWorkflowStore()
	h, tok := newWorkflowTestServer(t, store)

	nodes, edges := graph("x")
	bad := wfDo(t, h, tok, "POST", "/api/workflows", map[string]any{
		"name": "s", "triggerType": "schedule", "scheduleCron": "nope", "nodes": nodes, "edges": edges,
	})
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid cron accepted: %d", bad.Code)
	}
	missing := wfDo(t, h, tok, "POST", "/api/workflows", map[string]any{
		"name": "s", "triggerType": "schedule", "nodes": nodes, "edges": edges,
	})
	if missing.Code != http.StatusBadRequest {
		t.Fatalf("schedule without cron accepted: %d", missing.Code)
	}
	ok := wfDo(t, h, tok, "POST", "/api/workflows", map[string]any{
		"name": "s", "triggerType": "schedule", "scheduleCron": "*/5 * * * *", "scheduleTimezone": "Europe/Berlin",
		"isActive": true, "nodes": nodes, "edges": edges,
	})
	if ok.Code != http.StatusCreated {
		t.Fatalf("valid schedule rejected: %d %s", ok.Code, ok.Body.String())
	}
	var wf workflowDTO
	_ = json.Unmarshal(ok.Body.Bytes(), &wf)
	if wf.NextRunAt == nil {
		t.Fatal("active schedule should expose nextRunAt")
	}

	if rec := wfDo(t, h, tok, "PATCH", "/api/workflows/"+wf.ID, map[string]any{"scheduleCron": "99 * * * *"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("patching invalid cron: %d", rec.Code)
	}
	if rec := wfDo(t, h, tok, "PATCH", "/api/workflows/"+wf.ID, map[string]any{"name": "renamed"}); rec.Code != http.StatusOK {
		t.Fatalf("unrelated patch should skip schedule validation: %d", rec.Code)
	}
	if rec := wfDo(t, h, tok, "PATCH", "/api/workflows/"+wf.ID, map[string]any{"scheduleCron": "0 3 * * *"}); rec.Code != http.StatusOK {
		t.Fatalf("valid patch: %d %s", rec.Code, rec.Body.String())
	}
}

func TestDueScheduledWorkflows(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 7, 0, 0, time.UTC)
	longAgo := now.Add(-time.Hour)
	recent := now.Add(-2 * time.Minute)
	mk := func(id, cron string, last *time.Time) storage.ScheduledWorkflow {
		return storage.ScheduledWorkflow{ID: id, ScheduleCron: cron, ScheduleTimezone: "UTC",
			CreatedAt: longAgo, LastScheduledAt: last}
	}
	list := []storage.ScheduledWorkflow{
		mk("due", "*/5 * * * *", &longAgo),
		mk("not-due", "0 * * * *", &recent),
		mk("bad-cron", "garbage", &longAgo),
		mk("empty-cron", "  ", &longAgo),
		mk("never-fired", "*/5 * * * *", nil), // falls back to created_at
	}
	got := map[string]bool{}
	for _, w := range dueScheduledWorkflows(list, now) {
		got[w.ID] = true
	}
	if len(got) != 2 || !got["due"] || !got["never-fired"] {
		t.Fatalf("due = %v", got)
	}
}

func TestFireDueWorkflowsRunsOnceAndClaims(t *testing.T) {
	store := newFakeWorkflowStore()
	srv := newWorkflowServerForScheduler(store)

	nodes, edges := graph("tick")
	nb, _ := json.Marshal(nodes)
	eb, _ := json.Marshal(edges)
	past := time.Now().Add(-time.Hour)
	wf, _ := store.Create(t.Context(), storage.Workflow{
		UserID: "test-user-id", Name: "cron", TriggerType: "schedule", ScheduleCron: "* * * * *",
		ScheduleTimezone: "UTC", IsActive: true, Nodes: nb, Edges: eb,
	})
	wf.LastScheduledAt = &past
	store.workflows[wf.ID] = wf

	sem := make(chan struct{}, 2)
	srv.fireDueWorkflows(t.Context(), time.Now(), sem)
	// Second tick in the same minute: the claim moved the cursor, so no re-fire.
	srv.fireDueWorkflows(t.Context(), time.Now(), sem)

	deadline := time.After(3 * time.Second)
	for {
		runs, _ := store.ListRuns(t.Context(), wf.ID, "test-user-id", 10)
		if len(runs) == 1 && runs[0].Status == "success" {
			if runs[0].TriggerSource != "schedule" || runs[0].WorkflowVersion != 1 {
				t.Fatalf("run = %+v", runs[0])
			}
			break
		}
		select {
		case <-deadline:
			t.Fatalf("expected exactly one successful scheduled run, got %+v", runs)
		case <-time.After(10 * time.Millisecond):
		}
	}
	time.Sleep(50 * time.Millisecond)
	if runs, _ := store.ListRuns(t.Context(), wf.ID, "test-user-id", 10); len(runs) != 1 {
		t.Fatalf("scheduler double-fired: %d runs", len(runs))
	}
}

// M2: a full concurrency slot must not consume the occurrence — the slot is
// acquired before the claim, so a busy scheduler leaves the workflow due for
// the next tick.
func TestFireDueWorkflowsFullSlotSkipsClaim(t *testing.T) {
	store := newFakeWorkflowStore()
	srv := newWorkflowServerForScheduler(store)

	nodes, edges := graph("tick")
	nb, _ := json.Marshal(nodes)
	eb, _ := json.Marshal(edges)
	past := time.Now().Add(-time.Hour)
	wf, _ := store.Create(t.Context(), storage.Workflow{
		UserID: "test-user-id", Name: "cron", TriggerType: "schedule", ScheduleCron: "* * * * *",
		ScheduleTimezone: "UTC", IsActive: true, Nodes: nb, Edges: eb,
	})
	wf.LastScheduledAt = &past
	store.workflows[wf.ID] = wf

	full := make(chan struct{}, 1)
	full <- struct{}{} // the one slot is taken
	srv.fireDueWorkflows(t.Context(), time.Now(), full)

	got := store.workflows[wf.ID]
	if got.LastScheduledAt == nil || !got.LastScheduledAt.Equal(past) {
		t.Fatalf("last_scheduled_at consumed despite a full slot: %v", got.LastScheduledAt)
	}
	if runs, _ := store.ListRuns(t.Context(), wf.ID, "test-user-id", 10); len(runs) != 0 {
		t.Fatalf("runs = %d, want none", len(runs))
	}
}
