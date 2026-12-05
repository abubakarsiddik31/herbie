package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/workflow"
)

const (
	// scheduledRunTimeout bounds one cron-fired execution.
	scheduledRunTimeout = 5 * time.Minute
	// maxConcurrentScheduledRuns bounds simultaneous cron-fired executions.
	maxConcurrentScheduledRuns = 4
)

// validatePatchedSchedule checks the schedule a PATCH would leave in effect:
// when the resulting trigger is "schedule" the cron/timezone must parse. It
// only reads the stored workflow when a schedule-relevant field is patched.
func (s *Server) validatePatchedSchedule(ctx context.Context, id, userID string, trigger, cron, tz *string) error {
	if trigger == nil && cron == nil && tz == nil {
		return nil
	}
	cur, err := s.deps.Workflows.Get(ctx, id, userID)
	if err != nil {
		return err
	}
	effTrigger, effCron, effTZ := cur.TriggerType, cur.ScheduleCron, cur.ScheduleTimezone
	if trigger != nil {
		effTrigger = *trigger
	}
	if cron != nil {
		effCron = *cron
	}
	if tz != nil {
		effTZ = *tz
	}
	if effTrigger != "schedule" && (cron == nil || *cron == "") {
		return nil
	}
	_, _, perr := workflow.ParseSchedule(effCron, effTZ)
	return perr
}

// workflowEnv builds the execution environment shared by every non-streaming
// run entry point (replay, cron).
func (s *Server) workflowEnv(userID string) *workflow.ExecutionEnvironment {
	return &workflow.ExecutionEnvironment{
		HTTPClient:        workflow.NewSafeHTTPClient(s.deps.Cfg.ToolAllowPrivateHosts, 30*time.Second),
		AllowPrivateHosts: s.deps.Cfg.ToolAllowPrivateHosts,
		UserID:            userID,
		ModelResolver:     s.meteredResolver(userID, true),
	}
}

// runStoredWorkflow executes the given graph to completion, persisting a run
// record (and an audit row) tagged with its source, graph version and
// replay lineage. It returns the finished run.
func (s *Server) runStoredWorkflow(ctx context.Context, wf storage.Workflow, nodesRaw, edgesRaw json.RawMessage,
	version int, input any, source string, replayOf *string) (storage.WorkflowRun, error) {
	nodes, edges, err := workflow.ParseWorkflowGraph(nodesRaw, edgesRaw)
	if err != nil {
		return storage.WorkflowRun{}, fmt.Errorf("parse graph: %w", err)
	}
	inputBytes, _ := json.Marshal(input)
	rec, err := s.deps.Workflows.CreateRun(ctx, storage.WorkflowRun{
		WorkflowID:      wf.ID,
		UserID:          wf.UserID,
		Status:          "running",
		TriggerSource:   source,
		InputData:       inputBytes,
		WorkflowVersion: version,
		ReplayOf:        replayOf,
	})
	if err != nil {
		return storage.WorkflowRun{}, fmt.Errorf("record run start: %w", err)
	}

	res, _ := workflow.NewEngine(nil).Execute(ctx, nodes, edges, workflow.RunOptions{
		WorkflowID:    wf.ID,
		RunID:         rec.ID,
		UserID:        wf.UserID,
		TriggerSource: source,
		InputData:     input,
		Credentials:   s.resolveWorkflowCredentials(ctx, wf.UserID),
		Env:           s.workflowEnv(wf.UserID),
	})

	outBytes, _ := json.Marshal(res.Output)
	nodeResBytes, _ := json.Marshal(res.NodeResults)
	var errStr *string
	if res.Error != "" {
		errStr = &res.Error
	}
	final := rec
	final.Status = res.Status
	final.OutputData = outBytes
	final.NodeResults = nodeResBytes
	final.Error = errStr
	final.DurationMs = res.DurationMs
	// Persist with a context that survives a cancelled caller so a run that
	// was cut short is still recorded as failed.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_ = s.deps.Workflows.UpdateRun(pctx, final)

	if s.deps.Audits != nil {
		_ = s.deps.Audits.RecordToolAudit(pctx, storage.ToolAuditLog{
			UserID:       wf.UserID,
			CallerType:   "workflow",
			CallerID:     wf.ID,
			ToolName:     wf.Name,
			Action:       "run",
			InputSummary: fmt.Sprintf("[%s] %v", source, input),
			Status:       res.Status,
			Error:        errStr,
			DurationMs:   res.DurationMs,
			CreatedAt:    time.Now(),
		})
	}
	return final, nil
}

// --- versions ---------------------------------------------------------

type workflowVersionDTO struct {
	Version   int             `json:"version"`
	Name      string          `json:"name"`
	Note      string          `json:"note"`
	Nodes     json.RawMessage `json:"nodes,omitempty"`
	Edges     json.RawMessage `json:"edges,omitempty"`
	CreatedAt string          `json:"createdAt"`
}

func toWorkflowVersionDTO(v storage.WorkflowVersion) workflowVersionDTO {
	return workflowVersionDTO{
		Version: v.Version, Name: v.Name, Note: v.Note, Nodes: v.Nodes, Edges: v.Edges,
		CreatedAt: v.CreatedAt.UTC().Format(timeRFC3339),
	}
}

func (s *Server) handleListWorkflowVersions(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeJSON(w, http.StatusOK, map[string]any{"versions": []workflowVersionDTO{}})
		return
	}
	userID, _ := userIDFrom(r.Context())
	versions, err := s.deps.Workflows.ListVersions(r.Context(), r.PathValue("id"), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not list versions")
		return
	}
	out := make([]workflowVersionDTO, len(versions))
	for i, v := range versions {
		out[i] = toWorkflowVersionDTO(v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": out})
}

func (s *Server) handleGetWorkflowVersion(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeError(w, http.StatusNotFound, "not_found", "version not found")
		return
	}
	userID, _ := userIDFrom(r.Context())
	n, err := strconv.Atoi(r.PathValue("version"))
	if err != nil || n < 1 {
		writeError(w, http.StatusBadRequest, "invalid_argument", "version must be a positive integer")
		return
	}
	v, err := s.deps.Workflows.GetVersion(r.Context(), r.PathValue("id"), userID, n)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "version not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not get version")
		return
	}
	writeJSON(w, http.StatusOK, toWorkflowVersionDTO(v))
}

// handleRollbackWorkflow restores a past graph as a new version.
func (s *Server) handleRollbackWorkflow(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeError(w, http.StatusNotFound, "not_found", "workflow not found")
		return
	}
	userID, _ := userIDFrom(r.Context())
	var req struct {
		Version int `json:"version"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Version < 1 {
		writeError(w, http.StatusBadRequest, "invalid_argument", "version must be a positive integer")
		return
	}
	wf, err := s.deps.Workflows.Rollback(r.Context(), r.PathValue("id"), userID, req.Version)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "workflow or version not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not roll back workflow")
		return
	}
	writeJSON(w, http.StatusOK, toWorkflowDTO(wf))
}

// --- replay -----------------------------------------------------------

// handleReplayWorkflowRun re-executes a past run with its original input.
// By default it uses the workflow's current graph; with
// {"useRunVersion": true} it runs the graph version the original run used.
func (s *Server) handleReplayWorkflowRun(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeError(w, http.StatusNotFound, "not_found", "workflow not found")
		return
	}
	userID, _ := userIDFrom(r.Context())
	var req struct {
		UseRunVersion bool `json:"useRunVersion"`
	}
	_ = decodeJSON(r, &req)

	wf, err := s.deps.Workflows.Get(r.Context(), r.PathValue("id"), userID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "workflow not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not get workflow")
		return
	}
	orig, err := s.deps.Workflows.GetRun(r.Context(), r.PathValue("runId"), userID)
	if err != nil || orig.WorkflowID != wf.ID {
		writeError(w, http.StatusNotFound, "not_found", "run not found")
		return
	}

	nodesRaw, edgesRaw, version := wf.Nodes, wf.Edges, wf.Version
	if req.UseRunVersion {
		if orig.WorkflowVersion < 1 {
			writeError(w, http.StatusConflict, "version_unknown", "the original run did not record a graph version")
			return
		}
		v, verr := s.deps.Workflows.GetVersion(r.Context(), wf.ID, userID, orig.WorkflowVersion)
		if verr != nil {
			if errors.Is(verr, storage.ErrNotFound) {
				writeError(w, http.StatusGone, "version_pruned", "the original run's graph version is no longer retained")
				return
			}
			writeError(w, http.StatusInternalServerError, "internal", "could not load run version")
			return
		}
		nodesRaw, edgesRaw, version = v.Nodes, v.Edges, v.Version
	}

	var input any
	if len(orig.InputData) > 0 {
		_ = json.Unmarshal(orig.InputData, &input)
	}
	if input == nil {
		input = map[string]any{}
	}
	origID := orig.ID
	run, err := s.runStoredWorkflow(r.Context(), wf, nodesRaw, edgesRaw, version, input, "replay", &origID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not replay run")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": toWorkflowRunDTO(run)})
}

// --- cron scheduler ---------------------------------------------------

// dueScheduledWorkflows picks the workflows whose next occurrence (after the
// last fire, or creation) has passed. The store query already filters to
// active schedule triggers; unparseable schedules are skipped.
func dueScheduledWorkflows(list []storage.ScheduledWorkflow, now time.Time) []storage.ScheduledWorkflow {
	var due []storage.ScheduledWorkflow
	for _, wf := range list {
		if strings.TrimSpace(wf.ScheduleCron) == "" {
			continue
		}
		last := wf.CreatedAt
		if wf.LastScheduledAt != nil {
			last = *wf.LastScheduledAt
		}
		if workflow.IsDue(wf.ScheduleCron, wf.ScheduleTimezone, last, now) {
			due = append(due, wf)
		}
	}
	return due
}

// StartWorkflowScheduler fires active "schedule" workflows on their cron.
// It stops with parent. Missed occurrences (server down) collapse into one
// catch-up fire. No-op without a workflow store.
func (s *Server) StartWorkflowScheduler(parent context.Context) {
	if s.deps.Workflows == nil {
		return
	}
	tick := s.deps.Cfg.WorkflowSchedulerTickInterval
	if tick <= 0 {
		tick = 30 * time.Second
	}
	sem := make(chan struct{}, maxConcurrentScheduledRuns)
	go func() {
		t := time.NewTicker(tick)
		defer t.Stop()
		s.sweepStaleWorkflowRuns(parent)
		lastSweep := time.Now()
		for {
			s.backfillWebhookSecrets(parent)
			select {
			case <-parent.Done():
				return
			case <-t.C:
			}
			if time.Since(lastSweep) >= staleRunSweepEvery {
				s.sweepStaleWorkflowRuns(parent)
				lastSweep = time.Now()
			}
			s.fireDueWorkflows(parent, time.Now(), sem)
		}
	}()
}

const (
	// staleRunAfter is how long a run may sit `running` before it is
	// presumed dead (process crash, torn-down request).
	staleRunAfter      = 30 * time.Minute
	staleRunSweepEvery = 10 * time.Minute
)

// sweepStaleWorkflowRuns fails runs stuck `running` past staleRunAfter. It
// runs at startup and periodically.
func (s *Server) sweepStaleWorkflowRuns(ctx context.Context) {
	n, err := s.deps.Workflows.FailStaleRuns(ctx, time.Now().Add(-staleRunAfter))
	if err != nil {
		s.deps.Log.Error("workflow stale run sweep", "err", err)
		return
	}
	if n > 0 {
		s.deps.Log.Warn("failed stale workflow runs", "count", n)
	}
}

// recordSkippedScheduledRun persists a "skipped" run row for a scheduled
// occurrence that was refused before execution (suspended owner or exhausted
// budget), so the run history shows why nothing happened. The occurrence is
// already consumed by the claim, so the refusal is recorded, not retried.
func (s *Server) recordSkippedScheduledRun(ctx context.Context, wf storage.Workflow, now time.Time, reason string) {
	s.deps.Log.Warn("workflow scheduled run skipped", "workflow_id", wf.ID, "user_id", wf.UserID, "reason", reason)
	input := map[string]any{
		"scheduledAt": now.UTC().Format(timeRFC3339),
		"schedule":    wf.ScheduleCron,
		"timezone":    wf.ScheduleTimezone,
	}
	inputBytes, _ := json.Marshal(input)
	finished := now
	if _, err := s.deps.Workflows.CreateRun(ctx, storage.WorkflowRun{
		WorkflowID:      wf.ID,
		UserID:          wf.UserID,
		Status:          "skipped",
		TriggerSource:   "schedule",
		InputData:       inputBytes,
		WorkflowVersion: wf.Version,
		Error:           &reason,
		FinishedAt:      &finished,
	}); err != nil {
		s.deps.Log.Error("workflow skipped run record", "err", err, "workflow_id", wf.ID)
	}
}

// fireDueWorkflows claims and launches every due scheduled workflow. The
// concurrency slot is taken before the claim: a full semaphore or shutdown
// leaves the occurrence for the next tick instead of consuming it, and the
// ticker goroutine never waits behind a running workflow. The claim is a
// compare-and-swap on last_scheduled_at, so only one server instance runs
// each occurrence; the graph loads only after a successful claim. Like
// fireRoutine, a claimed occurrence is consumed either way: a suspended
// owner or an exhausted budget skips the run instead of executing it.
func (s *Server) fireDueWorkflows(ctx context.Context, now time.Time, sem chan struct{}) {
	list, err := s.deps.Workflows.ListScheduled(ctx)
	if err != nil {
		s.deps.Log.Error("workflow schedule list", "err", err)
		return
	}
	for _, wf := range dueScheduledWorkflows(list, now) {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return
		default:
			return // all slots busy: the rest stays due for the next tick
		}
		ok, err := s.deps.Workflows.ClaimScheduled(ctx, wf.ID, wf.LastScheduledAt, now)
		if err != nil {
			<-sem
			s.deps.Log.Error("workflow schedule claim", "err", err, "workflow_id", wf.ID)
			continue
		}
		if !ok {
			<-sem
			continue // another instance fired this occurrence
		}
		loaded, err := s.deps.Workflows.GetByID(ctx, wf.ID)
		if err != nil {
			<-sem
			s.deps.Log.Error("workflow scheduled load", "err", err, "workflow_id", wf.ID)
			continue
		}
		// A claimed occurrence is consumed either way: a suspended owner or
		// an exhausted budget records a skipped run instead of executing.
		if _, suspended := s.suspended(ctx, loaded.UserID); suspended {
			s.recordSkippedScheduledRun(ctx, loaded, now, "account suspended")
			<-sem
			continue
		}
		if denial := s.budgetDenialFor(ctx, loaded.UserID); denial != nil {
			s.recordSkippedScheduledRun(ctx, loaded, now, denial.message)
			<-sem
			continue
		}
		go func(loaded storage.Workflow) {
			defer func() { <-sem }()
			rctx, cancel := context.WithTimeout(ctx, scheduledRunTimeout)
			defer cancel()
			input := map[string]any{
				"scheduledAt": now.UTC().Format(timeRFC3339),
				"schedule":    loaded.ScheduleCron,
				"timezone":    loaded.ScheduleTimezone,
			}
			if _, err := s.runStoredWorkflow(rctx, loaded, loaded.Nodes, loaded.Edges, loaded.Version, input, "schedule", nil); err != nil {
				s.deps.Log.Error("workflow scheduled run", "err", err, "workflow_id", loaded.ID)
			}
		}(loaded)
	}
}
