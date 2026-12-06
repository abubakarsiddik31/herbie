package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/workflow"
	"github.com/abubakarsiddik31/golem/tool"
	"github.com/google/uuid"
)

const (
	// Per-IP and per-slug fixed-window caps for public workflow webhooks,
	// mirroring the routine-webhook limits. The IP bucket is charged before
	// the slug lookup (it bounds slug enumeration); the slug bucket only
	// after the secret verified, so a stranger cannot burn a legitimate
	// sender's quota with bad secrets.
	wfWebhookIPMax   = 120
	wfWebhookSlugMax = 30
	wfWebhookWindow  = time.Minute
)

// newWebhookSlug returns a fresh 128-bit URL-safe slug. Slugs are global and
// the only routing key of a public webhook, so they are generated
// server-side and unguessable rather than chosen by the user.
func newWebhookSlug() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// provisionWebhookTrigger generates the slug and secret a webhook trigger
// needs. Both are server-generated: the slug is global (user-chosen slugs
// are guessable and enumerable), and the secret is the only authentication
// for the public endpoint.
func provisionWebhookTrigger() (slug, secret string, err error) {
	if slug, err = newWebhookSlug(); err != nil {
		return "", "", err
	}
	if secret, err = newWebhookSecret(); err != nil {
		return "", "", err
	}
	return slug, secret, nil
}

type WorkflowStore interface {
	Create(ctx context.Context, w storage.Workflow) (storage.Workflow, error)
	Get(ctx context.Context, id, userID string) (storage.Workflow, error)
	GetByTemplate(ctx context.Context, userID, templateID string) (storage.Workflow, error)
	GetByWebhookSlug(ctx context.Context, slug string) (storage.Workflow, error)
	List(ctx context.Context, userID string) ([]storage.Workflow, error)
	ListActiveTools(ctx context.Context, userID string) ([]storage.Workflow, error)
	Update(ctx context.Context, id, userID string, patch storage.WorkflowPatch) (storage.Workflow, error)
	Delete(ctx context.Context, id, userID string) error

	CreateRun(ctx context.Context, r storage.WorkflowRun) (storage.WorkflowRun, error)
	GetRun(ctx context.Context, id, userID string) (storage.WorkflowRun, error)
	ListRuns(ctx context.Context, workflowID, userID string, limit int) ([]storage.WorkflowRun, error)
	UpdateRun(ctx context.Context, r storage.WorkflowRun) error
	FailStaleRuns(ctx context.Context, cutoff time.Time) (int64, error)

	ListVersions(ctx context.Context, workflowID, userID string) ([]storage.WorkflowVersion, error)
	GetVersion(ctx context.Context, workflowID, userID string, version int) (storage.WorkflowVersion, error)
	Rollback(ctx context.Context, workflowID, userID string, version int) (storage.Workflow, error)
	ListScheduled(ctx context.Context) ([]storage.ScheduledWorkflow, error)
	ClaimScheduled(ctx context.Context, id string, prev *time.Time, now time.Time) (bool, error)
	// GetByID is owner-unscoped and returns the full graph; the scheduler
	// loads it only after a successful claim.
	GetByID(ctx context.Context, id string) (storage.Workflow, error)
	// ListWebhooksMissingSecret returns webhook-triggered workflows with an
	// empty secret, so the server can backfill generated ones.
	ListWebhooksMissingSecret(ctx context.Context) ([]storage.Workflow, error)

	CreateCredential(ctx context.Context, c storage.WorkflowCredential) (storage.WorkflowCredential, error)
	GetCredential(ctx context.Context, id, userID string) (storage.WorkflowCredential, error)
	GetCredentialByProvider(ctx context.Context, userID, provider string) (storage.WorkflowCredential, error)
	ListCredentials(ctx context.Context, userID string) ([]storage.WorkflowCredential, error)
	UpdateCredential(ctx context.Context, c storage.WorkflowCredential) (storage.WorkflowCredential, error)
	DeleteCredential(ctx context.Context, id, userID string) error
}

var _ WorkflowStore = (*storage.Workflows)(nil)

type workflowDTO struct {
	ID                  string          `json:"id"`
	Name                string          `json:"name"`
	Description         string          `json:"description"`
	TriggerType         string          `json:"triggerType"`
	WebhookSlug         *string         `json:"webhookSlug"`
	WebhookSecret       string          `json:"webhookSecret,omitempty"`
	Nodes               json.RawMessage `json:"nodes"`
	Edges               json.RawMessage `json:"edges"`
	ExposeAsTool        bool            `json:"exposeAsTool"`
	ToolName            string          `json:"toolName"`
	ToolDescription     string          `json:"toolDescription"`
	ToolRequireApproval bool            `json:"toolRequireApproval"`
	IsActive            bool            `json:"isActive"`
	CreatedAt           string          `json:"createdAt"`
	UpdatedAt           string          `json:"updatedAt"`
	ScheduleCron        string          `json:"scheduleCron"`
	ScheduleTimezone    string          `json:"scheduleTimezone"`
	NextRunAt           *string         `json:"nextRunAt"`
	Version             int             `json:"version"`
	TemplateID          string          `json:"templateId"`
}

func toWorkflowDTO(w storage.Workflow) workflowDTO {
	var next *string
	if w.IsActive && w.TriggerType == "schedule" && w.ScheduleCron != "" {
		last := w.CreatedAt
		if w.LastScheduledAt != nil {
			last = *w.LastScheduledAt
		}
		if n := workflow.NextFire(w.ScheduleCron, w.ScheduleTimezone, last); !n.IsZero() {
			str := n.UTC().Format(timeRFC3339)
			next = &str
		}
	}
	return workflowDTO{
		ScheduleCron:        w.ScheduleCron,
		ScheduleTimezone:    w.ScheduleTimezone,
		NextRunAt:           next,
		Version:             w.Version,
		TemplateID:          w.TemplateID,
		ID:                  w.ID,
		Name:                w.Name,
		Description:         w.Description,
		TriggerType:         w.TriggerType,
		WebhookSlug:         w.WebhookSlug,
		WebhookSecret:       w.WebhookSecret,
		Nodes:               w.Nodes,
		Edges:               w.Edges,
		ExposeAsTool:        w.ExposeAsTool,
		ToolName:            w.ToolName,
		ToolDescription:     w.ToolDescription,
		ToolRequireApproval: w.ToolRequireApproval,
		IsActive:            w.IsActive,
		CreatedAt:           w.CreatedAt.UTC().Format(timeRFC3339),
		UpdatedAt:           w.UpdatedAt.UTC().Format(timeRFC3339),
	}
}

type workflowRunDTO struct {
	ID            string          `json:"id"`
	WorkflowID    string          `json:"workflowId"`
	Status        string          `json:"status"`
	TriggerSource string          `json:"triggerSource"`
	InputData     json.RawMessage `json:"inputData"`
	OutputData    json.RawMessage `json:"outputData"`
	NodeResults   json.RawMessage `json:"nodeResults"`
	Error         *string         `json:"error"`
	DurationMs    int64           `json:"durationMs"`
	CreatedAt     string          `json:"createdAt"`
	FinishedAt    *string         `json:"finishedAt"`
	// WorkflowVersion is the graph version the run executed; ReplayOf is the
	// run it re-executed (replays only).
	WorkflowVersion int     `json:"workflowVersion"`
	ReplayOf        *string `json:"replayOf"`
}

func toWorkflowRunDTO(r storage.WorkflowRun) workflowRunDTO {
	var finishedStr *string
	if r.FinishedAt != nil {
		s := r.FinishedAt.UTC().Format(timeRFC3339)
		finishedStr = &s
	}
	return workflowRunDTO{
		ID:            r.ID,
		WorkflowID:    r.WorkflowID,
		Status:        r.Status,
		TriggerSource: r.TriggerSource,
		InputData:     r.InputData,
		OutputData:    r.OutputData,
		NodeResults:   r.NodeResults,
		Error:         r.Error,
		DurationMs:    r.DurationMs,
		CreatedAt:     r.CreatedAt.UTC().Format(timeRFC3339),
		FinishedAt:    finishedStr,

		WorkflowVersion: r.WorkflowVersion,
		ReplayOf:        r.ReplayOf,
	}
}

type credentialDTO struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Type      string            `json:"type"`
	Provider  string            `json:"provider,omitempty"`
	Scopes    []string          `json:"scopes,omitempty"`
	ExpiresAt *string           `json:"expiresAt,omitempty"`
	Data      map[string]string `json:"data"` // masked
	CreatedAt string            `json:"createdAt"`
	UpdatedAt string            `json:"updatedAt"`
}

func (s *Server) toCredentialDTO(c storage.WorkflowCredential) credentialDTO {
	raw := c.Data
	if s.deps.Vault != nil {
		if dec, err := s.deps.Vault.Decrypt(c.Data); err == nil {
			raw = dec
		}
	}
	data := map[string]string{}
	_ = json.Unmarshal(raw, &data)
	masked := make(map[string]string, len(data))
	for k := range data {
		masked[k] = headerMask
	}
	var expStr *string
	if c.ExpiresAt != nil {
		formatted := c.ExpiresAt.UTC().Format(timeRFC3339)
		expStr = &formatted
	}
	return credentialDTO{
		ID:        c.ID,
		Name:      c.Name,
		Type:      c.Type,
		Provider:  c.Provider,
		Scopes:    c.Scopes,
		ExpiresAt: expStr,
		Data:      masked,
		CreatedAt: c.CreatedAt.UTC().Format(timeRFC3339),
		UpdatedAt: c.UpdatedAt.UTC().Format(timeRFC3339),
	}
}

func (s *Server) resolveWorkflowCredentials(ctx context.Context, userID string) map[string]map[string]any {
	if s.deps.Workflows == nil {
		return nil
	}
	credList, err := s.deps.Workflows.ListCredentials(ctx, userID)
	if err != nil {
		return nil
	}
	res := make(map[string]map[string]any, len(credList))
	for _, c := range credList {
		res[c.Name] = s.decryptCredentialData(c.Data)
	}
	return res
}

// Handler implementations

func (s *Server) handleListWorkflows(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeJSON(w, http.StatusOK, map[string]any{"workflows": []workflowDTO{}})
		return
	}
	userID, _ := userIDFrom(r.Context())
	list, err := s.deps.Workflows.List(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not list workflows")
		return
	}
	dtos := make([]workflowDTO, len(list))
	for i, item := range list {
		dtos[i] = toWorkflowDTO(item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"workflows": dtos})
}

func (s *Server) handleCreateWorkflow(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "workflows not configured")
		return
	}
	userID, _ := userIDFrom(r.Context())
	var req struct {
		Name                string          `json:"name"`
		Description         string          `json:"description"`
		TriggerType         string          `json:"triggerType"`
		WebhookSlug         *string         `json:"webhookSlug"`
		WebhookSecret       string          `json:"webhookSecret"`
		Nodes               json.RawMessage `json:"nodes"`
		Edges               json.RawMessage `json:"edges"`
		ExposeAsTool        bool            `json:"exposeAsTool"`
		ToolName            string          `json:"toolName"`
		ToolDescription     string          `json:"toolDescription"`
		ToolRequireApproval *bool           `json:"toolRequireApproval"`
		IsActive            bool            `json:"isActive"`
		ScheduleCron        string          `json:"scheduleCron"`
		ScheduleTimezone    string          `json:"scheduleTimezone"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "malformed request body")
		return
	}
	if req.TriggerType == "schedule" || req.ScheduleCron != "" {
		if _, _, err := workflow.ParseSchedule(req.ScheduleCron, req.ScheduleTimezone); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_schedule", err.Error())
			return
		}
	}
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "invalid_argument", "workflow name is required")
		return
	}

	// Webhook slugs and secrets are always server-generated; client-supplied
	// values are ignored (they are guessable and would weaken the endpoint).
	var webhookSlug *string
	var webhookSecret string
	if req.TriggerType == "webhook" {
		slug, secret, err := provisionWebhookTrigger()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not generate webhook credentials")
			return
		}
		webhookSlug, webhookSecret = &slug, secret
	}

	requireApproval := true
	if req.ToolRequireApproval != nil {
		requireApproval = *req.ToolRequireApproval
	}

	created, err := s.deps.Workflows.Create(r.Context(), storage.Workflow{
		UserID:              userID,
		Name:                req.Name,
		Description:         req.Description,
		TriggerType:         req.TriggerType,
		WebhookSlug:         webhookSlug,
		WebhookSecret:       webhookSecret,
		Nodes:               req.Nodes,
		Edges:               req.Edges,
		ExposeAsTool:        req.ExposeAsTool,
		ToolName:            req.ToolName,
		ToolDescription:     req.ToolDescription,
		ToolRequireApproval: requireApproval,
		IsActive:            req.IsActive,
		ScheduleCron:        strings.TrimSpace(req.ScheduleCron),
		ScheduleTimezone:    req.ScheduleTimezone,
	})
	if err != nil {
		if errors.Is(err, storage.ErrDuplicate) {
			writeError(w, http.StatusConflict, "duplicate_webhook_slug", "webhook slug already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not create workflow")
		return
	}
	writeJSON(w, http.StatusCreated, toWorkflowDTO(created))
}

func (s *Server) handleGetWorkflow(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeError(w, http.StatusNotFound, "not_found", "workflow not found")
		return
	}
	userID, _ := userIDFrom(r.Context())
	id := r.PathValue("id")
	wf, err := s.deps.Workflows.Get(r.Context(), id, userID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "workflow not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not get workflow")
		return
	}
	writeJSON(w, http.StatusOK, toWorkflowDTO(wf))
}

func (s *Server) handlePatchWorkflow(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeError(w, http.StatusNotFound, "not_found", "workflow not found")
		return
	}
	userID, _ := userIDFrom(r.Context())
	id := r.PathValue("id")

	var req struct {
		Name                *string          `json:"name"`
		Description         *string          `json:"description"`
		TriggerType         *string          `json:"triggerType"`
		WebhookSlug         *string          `json:"webhookSlug"`
		WebhookSecret       *string          `json:"webhookSecret"`
		Nodes               *json.RawMessage `json:"nodes"`
		Edges               *json.RawMessage `json:"edges"`
		ExposeAsTool        *bool            `json:"exposeAsTool"`
		ToolName            *string          `json:"toolName"`
		ToolDescription     *string          `json:"toolDescription"`
		ToolRequireApproval *bool            `json:"toolRequireApproval"`
		IsActive            *bool            `json:"isActive"`
		ScheduleCron        *string          `json:"scheduleCron"`
		ScheduleTimezone    *string          `json:"scheduleTimezone"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "malformed request body")
		return
	}
	if req.ScheduleCron != nil {
		trimmed := strings.TrimSpace(*req.ScheduleCron)
		req.ScheduleCron = &trimmed
	}
	if err := s.validatePatchedSchedule(r.Context(), id, userID, req.TriggerType, req.ScheduleCron, req.ScheduleTimezone); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "workflow not found")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_schedule", err.Error())
		return
	}

	// Webhook slugs and secrets are server-generated: client-supplied values
	// never change them. Moving the trigger to webhook provisions both;
	// moving away from it clears them so no stale slug stays triggerable.
	patch := storage.WorkflowPatch{
		Name:                req.Name,
		Description:         req.Description,
		TriggerType:         req.TriggerType,
		Nodes:               req.Nodes,
		Edges:               req.Edges,
		ExposeAsTool:        req.ExposeAsTool,
		ToolName:            req.ToolName,
		ToolDescription:     req.ToolDescription,
		ToolRequireApproval: req.ToolRequireApproval,
		IsActive:            req.IsActive,
		ScheduleCron:        req.ScheduleCron,
		ScheduleTimezone:    req.ScheduleTimezone,
	}
	if req.TriggerType != nil || req.WebhookSlug != nil || req.WebhookSecret != nil {
		cur, err := s.deps.Workflows.Get(r.Context(), id, userID)
		if err != nil {
			if errors.Is(err, storage.ErrNotFound) {
				writeError(w, http.StatusNotFound, "not_found", "workflow not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "internal", "could not get workflow")
			return
		}
		effTrigger := cur.TriggerType
		if req.TriggerType != nil {
			effTrigger = *req.TriggerType
		}
		switch {
		case effTrigger == "webhook" && (cur.WebhookSlug == nil || strings.TrimSpace(*cur.WebhookSlug) == ""):
			slug, secret, err := provisionWebhookTrigger()
			if err != nil {
				writeError(w, http.StatusInternalServerError, "internal", "could not generate webhook credentials")
				return
			}
			patch.WebhookSlug, patch.WebhookSecret = &slug, &secret
		case effTrigger != "webhook" && cur.WebhookSlug != nil:
			empty := ""
			patch.WebhookSlug, patch.WebhookSecret = &empty, &empty
		}
	}

	updated, err := s.deps.Workflows.Update(r.Context(), id, userID, patch)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "workflow not found")
			return
		}
		if errors.Is(err, storage.ErrDuplicate) {
			writeError(w, http.StatusConflict, "duplicate_webhook_slug", "webhook slug already in use")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not update workflow")
		return
	}
	writeJSON(w, http.StatusOK, toWorkflowDTO(updated))
}

func (s *Server) handleDeleteWorkflow(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeError(w, http.StatusNotFound, "not_found", "workflow not found")
		return
	}
	userID, _ := userIDFrom(r.Context())
	id := r.PathValue("id")
	if err := s.deps.Workflows.Delete(r.Context(), id, userID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "workflow not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not delete workflow")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRunWorkflow(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeError(w, http.StatusNotFound, "not_found", "workflows not configured")
		return
	}
	userID, _ := userIDFrom(r.Context())
	id := r.PathValue("id")

	wf, err := s.deps.Workflows.Get(r.Context(), id, userID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "workflow not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not get workflow")
		return
	}

	if denial := s.budgetDenialFor(r.Context(), userID); denial != nil {
		writeBudgetDenial(w, denial)
		return
	}

	var req struct {
		Input  any  `json:"input"`
		Stream bool `json:"stream"`
	}
	_ = decodeJSON(r, &req)
	if req.Input == nil {
		req.Input = map[string]any{"manual": true}
	}

	nodes, edges, err := workflow.ParseWorkflowGraph(wf.Nodes, wf.Edges)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_graph", "could not parse nodes/edges")
		return
	}

	// Fetch user credentials
	credentialsMap := s.resolveWorkflowCredentials(r.Context(), userID)

	// Build execution environment with safe HTTP client
	safeClient := workflow.NewSafeHTTPClient(s.deps.Cfg.ToolAllowPrivateHosts, 30*time.Second)
	env := &workflow.ExecutionEnvironment{
		HTTPClient:        safeClient,
		AllowPrivateHosts: s.deps.Cfg.ToolAllowPrivateHosts,
		UserID:            userID,
		ModelResolver:     s.meteredResolver(userID, true),
	}

	engine := workflow.NewEngine(nil)

	// Create initial run record
	inputBytes, _ := json.Marshal(req.Input)
	runRecord, err := s.deps.Workflows.CreateRun(r.Context(), storage.WorkflowRun{
		WorkflowID:    wf.ID,
		UserID:        userID,
		Status:        "running",
		TriggerSource: "manual",
		InputData:     inputBytes,

		WorkflowVersion: wf.Version,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "failed to record run start")
		return
	}

	runOpts := workflow.RunOptions{
		WorkflowID:    wf.ID,
		RunID:         runRecord.ID,
		UserID:        userID,
		TriggerSource: "manual",
		InputData:     req.Input,
		Credentials:   credentialsMap,
		Env:           env,
	}

	// Check if SSE streaming is requested
	if req.Stream || strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")

		flusher, ok := w.(http.Flusher)
		if !ok {
			writeError(w, http.StatusInternalServerError, "streaming_unsupported", "streaming not supported")
			return
		}

		eventsCh := make(chan workflow.StepEvent, 100)
		runOpts.Events = eventsCh

		go func() {
			defer close(eventsCh)
			res, _ := engine.Execute(r.Context(), nodes, edges, runOpts)
			// Persist final run record
			outBytes, _ := json.Marshal(res.Output)
			nodeResBytes, _ := json.Marshal(res.NodeResults)
			var errStr *string
			if res.Error != "" {
				errStr = &res.Error
			}
			s.persistRunFinal(r.Context(), storage.WorkflowRun{
				ID:          runRecord.ID,
				UserID:      userID,
				Status:      res.Status,
				OutputData:  outBytes,
				NodeResults: nodeResBytes,
				Error:       errStr,
				DurationMs:  res.DurationMs,
			})
		}()

		for ev := range eventsCh {
			b, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "event: step\ndata: %s\n\n", b)
			flusher.Flush()
		}
		return
	}

	// Synchronous execution
	res, err := engine.Execute(r.Context(), nodes, edges, runOpts)
	if err != nil {
		res.Status = "failed"
		res.Error = err.Error()
	}

	outBytes, _ := json.Marshal(res.Output)
	nodeResBytes, _ := json.Marshal(res.NodeResults)
	var errStr *string
	if res.Error != "" {
		errStr = &res.Error
	}
	pctx, pcancel := detachedCtx(r.Context())
	defer pcancel()
	s.persistRunFinal(pctx, storage.WorkflowRun{
		ID:          runRecord.ID,
		UserID:      userID,
		Status:      res.Status,
		OutputData:  outBytes,
		NodeResults: nodeResBytes,
		Error:       errStr,
		DurationMs:  res.DurationMs,
	})

	if s.deps.Audits != nil {
		_ = s.deps.Audits.RecordToolAudit(pctx, storage.ToolAuditLog{
			UserID:       userID,
			CallerType:   "workflow",
			CallerID:     wf.ID,
			ToolName:     wf.Name,
			Action:       "run",
			InputSummary: fmt.Sprintf("%v", req.Input),
			Status:       res.Status,
			Error:        errStr,
			DurationMs:   res.DurationMs,
			CreatedAt:    time.Now(),
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"run": toWorkflowRunDTO(storage.WorkflowRun{
			ID:            runRecord.ID,
			WorkflowID:    wf.ID,
			UserID:        userID,
			Status:        res.Status,
			TriggerSource: "manual",
			InputData:     inputBytes,
			OutputData:    outBytes,
			NodeResults:   nodeResBytes,
			Error:         errStr,
			DurationMs:    res.DurationMs,
			CreatedAt:     runRecord.CreatedAt,

			WorkflowVersion: wf.Version,
		}),
	})
}

func (s *Server) handleListWorkflowRuns(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeJSON(w, http.StatusOK, map[string]any{"runs": []workflowRunDTO{}})
		return
	}
	userID, _ := userIDFrom(r.Context())
	id := r.PathValue("id")
	limit := 50
	if l := r.URL.Query().Get("limit"); l != "" {
		if n, err := strconv.Atoi(l); err == nil && n > 0 {
			limit = n
		}
	}

	runs, err := s.deps.Workflows.ListRuns(r.Context(), id, userID, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not list workflow runs")
		return
	}

	dtos := make([]workflowRunDTO, len(runs))
	for i, run := range runs {
		dtos[i] = toWorkflowRunDTO(run)
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": dtos})
}

func (s *Server) handleGetWorkflowRun(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeError(w, http.StatusNotFound, "not_found", "run not found")
		return
	}
	userID, _ := userIDFrom(r.Context())
	runID := r.PathValue("runId")
	run, err := s.deps.Workflows.GetRun(r.Context(), runID, userID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "run not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not get run")
		return
	}
	writeJSON(w, http.StatusOK, toWorkflowRunDTO(run))
}

// Workflow credentials handlers

func (s *Server) handleListWorkflowCredentials(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeJSON(w, http.StatusOK, map[string]any{"credentials": []credentialDTO{}})
		return
	}
	userID, _ := userIDFrom(r.Context())
	list, err := s.deps.Workflows.ListCredentials(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not list credentials")
		return
	}
	dtos := make([]credentialDTO, len(list))
	for i, c := range list {
		dtos[i] = s.toCredentialDTO(c)
	}
	writeJSON(w, http.StatusOK, map[string]any{"credentials": dtos})
}

func (s *Server) handleCreateWorkflowCredential(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "workflows not configured")
		return
	}
	userID, _ := userIDFrom(r.Context())
	var req struct {
		Name string            `json:"name"`
		Type string            `json:"type"`
		Data map[string]string `json:"data"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "malformed request body")
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "invalid_argument", "credential name is required")
		return
	}

	dataBytes, _ := json.Marshal(req.Data)
	var storedData json.RawMessage = dataBytes
	if s.deps.Vault != nil {
		if enc, err := s.deps.Vault.Encrypt(dataBytes); err == nil {
			storedData = enc
		}
	}
	created, err := s.deps.Workflows.CreateCredential(r.Context(), storage.WorkflowCredential{
		UserID: userID,
		Name:   req.Name,
		Type:   req.Type,
		Data:   storedData,
	})
	if err != nil {
		if errors.Is(err, storage.ErrDuplicate) {
			writeError(w, http.StatusConflict, "duplicate_credential_name", "credential with this name already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not create credential")
		return
	}
	writeJSON(w, http.StatusCreated, s.toCredentialDTO(created))
}

func (s *Server) handleDeleteWorkflowCredential(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeError(w, http.StatusNotFound, "not_found", "credential not found")
		return
	}
	userID, _ := userIDFrom(r.Context())
	id := r.PathValue("id")
	if err := s.deps.Workflows.DeleteCredential(r.Context(), id, userID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "credential not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "could not delete credential")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleRegenerateWorkflowWebhook rotates a webhook workflow's secret; the
// old secret stops working immediately. The slug (URL) is unchanged.
func (s *Server) handleRegenerateWorkflowWebhook(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "workflows not configured")
		return
	}
	userID, _ := userIDFrom(r.Context())
	wf, err := s.deps.Workflows.Get(r.Context(), r.PathValue("id"), userID)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "workflow not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load workflow")
		return
	}
	if wf.TriggerType != "webhook" {
		writeError(w, http.StatusBadRequest, "not_webhook", "workflow does not use a webhook trigger")
		return
	}
	secret, err := newWebhookSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not generate secret")
		return
	}
	updated, err := s.deps.Workflows.Update(r.Context(), wf.ID, userID, storage.WorkflowPatch{WebhookSecret: &secret})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not rotate secret")
		return
	}
	writeJSON(w, http.StatusOK, toWorkflowDTO(updated))
}

// backfillWebhookSecrets gives webhook workflows predating server-generated
// secrets a generated one, so the public endpoint can require a secret while
// the owner (who sees it in the workflow DTO/settings) can keep the webhook
// working by sending it. Slugs are left untouched so existing URLs keep
// working. Called from the scheduler tick; self-healing and cheap once done.
func (s *Server) backfillWebhookSecrets(ctx context.Context) {
	pending, err := s.deps.Workflows.ListWebhooksMissingSecret(ctx)
	if err != nil {
		s.deps.Log.Error("webhook secret backfill list", "err", err)
		return
	}
	for _, wf := range pending {
		secret, err := newWebhookSecret()
		if err != nil {
			s.deps.Log.Error("webhook secret backfill generate", "err", err)
			return
		}
		if _, err := s.deps.Workflows.Update(ctx, wf.ID, wf.UserID, storage.WorkflowPatch{WebhookSecret: &secret}); err != nil {
			s.deps.Log.Error("webhook secret backfill", "err", err, "workflow_id", wf.ID)
		} else {
			s.deps.Log.Info("webhook secret backfilled", "workflow_id", wf.ID, "user_id", wf.UserID)
		}
	}
}

// Public Webhook trigger endpoint: POST /api/webhooks/{slug} or GET /api/webhooks/{slug}
func (s *Server) handlePublicWebhook(w http.ResponseWriter, r *http.Request) {
	if s.deps.Workflows == nil {
		writeError(w, http.StatusNotFound, "not_found", "webhook not found")
		return
	}

	slug := r.PathValue("slug")
	if slug == "" {
		writeError(w, http.StatusNotFound, "not_found", "webhook slug is required")
		return
	}

	// Per-IP throttling bounds slug enumeration and lookup load; it is
	// charged before the lookup so unknown slugs cost the same as known
	// ones (mirrors the routine-webhook endpoint).
	if ok, retry := s.wfWebhookIPLimiter.Allow("ip|" + s.clientIP(r)); !ok {
		s.rateLimited(w, retry)
		return
	}

	wf, err := s.deps.Workflows.GetByWebhookSlug(r.Context(), slug)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "webhook not found or inactive")
		return
	}

	// The secret is the only authentication and is required: a workflow
	// without one (or a caller without it) never runs. It is accepted only
	// in a header — never in the URL, which leaks into logs and referrers.
	// Missing, unknown-slug and wrong-secret requests are indistinguishable.
	providedSecret := r.Header.Get("X-Webhook-Secret")
	if providedSecret == "" && strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		providedSecret = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	}
	if wf.WebhookSecret == "" || subtle.ConstantTimeCompare([]byte(providedSecret), []byte(wf.WebhookSecret)) != 1 {
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid webhook secret")
		return
	}
	// Per-slug throttling only counts verified senders, so a stranger cannot
	// burn a legitimate sender's quota with bad secrets.
	if ok, retry := s.wfWebhookSlugLimiter.Allow("slug|" + wf.ID); !ok {
		s.rateLimited(w, retry)
		return
	}

	// A suspended owner or an exhausted budget refuses the trigger before any
	// run record exists; this sits after the secret check so unauthenticated
	// callers learn nothing about the owner's account state.
	if denial := s.budgetDenialFor(r.Context(), wf.UserID); denial != nil {
		writeBudgetDenial(w, denial)
		return
	}

	// Capture headers
	reqHeaders := map[string]string{}
	for k := range r.Header {
		reqHeaders[k] = r.Header.Get(k)
	}

	// Capture query params
	queryParams := map[string]any{}
	for k, v := range r.URL.Query() {
		if len(v) == 1 {
			queryParams[k] = v[0]
		} else {
			queryParams[k] = v
		}
	}

	// Capture body
	var bodyParsed any
	rawBody, _ := io.ReadAll(io.LimitReader(r.Body, 5<<20))
	if len(rawBody) > 0 {
		if err := json.Unmarshal(rawBody, &bodyParsed); err != nil {
			bodyParsed = string(rawBody)
		}
	} else {
		bodyParsed = map[string]any{}
	}

	inputPayload := map[string]any{
		"headers": reqHeaders,
		"query":   queryParams,
		"body":    bodyParsed,
		"method":  r.Method,
	}

	nodes, edges, err := workflow.ParseWorkflowGraph(wf.Nodes, wf.Edges)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "invalid_graph", "could not parse workflow graph")
		return
	}

	// Fetch credentials
	credentialsMap := s.resolveWorkflowCredentials(r.Context(), wf.UserID)

	safeClient := workflow.NewSafeHTTPClient(s.deps.Cfg.ToolAllowPrivateHosts, 30*time.Second)
	env := &workflow.ExecutionEnvironment{
		HTTPClient:        safeClient,
		AllowPrivateHosts: s.deps.Cfg.ToolAllowPrivateHosts,
		UserID:            wf.UserID,
		ModelResolver:     s.meteredResolver(wf.UserID, true),
	}

	engine := workflow.NewEngine(nil)

	inputBytes, _ := json.Marshal(inputPayload)
	runRecord, _ := s.deps.Workflows.CreateRun(r.Context(), storage.WorkflowRun{
		WorkflowID:    wf.ID,
		UserID:        wf.UserID,
		Status:        "running",
		TriggerSource: "webhook",
		InputData:     inputBytes,

		WorkflowVersion: wf.Version,
	})

	runID := runRecord.ID
	if runID == "" {
		runID = uuid.NewString()
	}

	res, err := engine.Execute(r.Context(), nodes, edges, workflow.RunOptions{
		WorkflowID:    wf.ID,
		RunID:         runID,
		UserID:        wf.UserID,
		TriggerSource: "webhook",
		InputData:     inputPayload,
		Credentials:   credentialsMap,
		Env:           env,
	})
	if err != nil {
		res.Status = "failed"
		res.Error = err.Error()
	}

	// Persist run
	outBytes, _ := json.Marshal(res.Output)
	nodeResBytes, _ := json.Marshal(res.NodeResults)
	var errStr *string
	if res.Error != "" {
		errStr = &res.Error
	}
	s.persistRunFinal(r.Context(), storage.WorkflowRun{
		ID:          runID,
		UserID:      wf.UserID,
		Status:      res.Status,
		OutputData:  outBytes,
		NodeResults: nodeResBytes,
		Error:       errStr,
		DurationMs:  res.DurationMs,
	})

	// If a custom webhook response was produced
	if res.Response != nil {
		for k, v := range workflow.SafeResponseHeaders(res.Response.Headers) {
			w.Header().Set(k, v)
		}
		status := workflow.SafeResponseStatus(res.Response.StatusCode)
		writeJSON(w, status, res.Response.Body)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         res.Status == "success",
		"runId":      runID,
		"output":     res.Output,
		"durationMs": res.DurationMs,
	})
}

func (s *Server) workflowTools(ctx context.Context, userID string) ([]tool.Tool[chat.Deps], error) {
	if s.deps.Workflows == nil {
		return nil, nil
	}
	activeFlows, err := s.deps.Workflows.ListActiveTools(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list active workflow tools: %w", err)
	}
	var tools []tool.Tool[chat.Deps]
	for _, wf := range activeFlows {
		toolName := wf.ToolName
		if toolName == "" {
			toolName = "workflow_" + strings.ToLower(strings.ReplaceAll(wf.Name, " ", "_"))
		}
		toolName = sanitizeToolName(toolName)
		toolDesc := wf.ToolDescription
		if toolDesc == "" {
			toolDesc = wf.Description
		}
		if toolDesc == "" {
			toolDesc = "Executes the " + wf.Name + " automated workflow."
		}

		flow := wf
		t, terr := tool.New(tool.Tool[chat.Deps]{
			Name:        toolName,
			Description: toolDesc,
			Schema: json.RawMessage(`{
				"type": "object",
				"properties": {
					"input": {"type": "string", "description": "Input parameters or prompt for the workflow"}
				}
			}`),
			Timeout: 60 * time.Second,
			Exec: func(ctx context.Context, _ chat.Deps, args json.RawMessage) (tool.Result, error) {
				if flow.ToolRequireApproval && !tool.CallApproved(ctx) {
					if s.deps.Audits != nil {
						_ = s.deps.Audits.RecordToolAudit(ctx, storage.ToolAuditLog{
							UserID:       flow.UserID,
							CallerType:   "chat_agent",
							CallerID:     flow.ID,
							ToolName:     toolName,
							Action:       "approval_requested",
							InputSummary: auditArgsSummary(args),
							Status:       "approval_pending",
							DurationMs:   0,
						})
					}
					return tool.Result{}, &tool.Deferred{Kind: tool.DeferApproval, Reason: "Workflow execution requires user approval"}
				}

				nodes, edges, perr := workflow.ParseWorkflowGraph(flow.Nodes, flow.Edges)
				if perr != nil {
					return tool.Text("Workflow error: " + perr.Error()), nil
				}
				var parsedArgs any
				_ = json.Unmarshal(args, &parsedArgs)

				credentialsMap := s.resolveWorkflowCredentials(ctx, flow.UserID)

				safeClient := workflow.NewSafeHTTPClient(s.deps.Cfg.ToolAllowPrivateHosts, 30*time.Second)
				env := &workflow.ExecutionEnvironment{
					HTTPClient:        safeClient,
					AllowPrivateHosts: s.deps.Cfg.ToolAllowPrivateHosts,
					UserID:            flow.UserID,
					ModelResolver:     s.meteredResolver(flow.UserID, false),
				}
				engine := workflow.NewEngine(nil)
				runRes, rerr := engine.Execute(ctx, nodes, edges, workflow.RunOptions{
					WorkflowID:    flow.ID,
					UserID:        flow.UserID,
					TriggerSource: "chat",
					InputData:     parsedArgs,
					Credentials:   credentialsMap,
					Env:           env,
				})

				status := "success"
				var errStr *string
				if rerr != nil {
					status = "failed"
					s := rerr.Error()
					errStr = &s
				} else if runRes.Status == "failed" {
					status = "failed"
					errStr = &runRes.Error
				}
				if s.deps.Audits != nil {
					_ = s.deps.Audits.RecordToolAudit(ctx, storage.ToolAuditLog{
						UserID:       flow.UserID,
						CallerType:   "chat_agent",
						CallerID:     flow.ID,
						ToolName:     toolName,
						Action:       "execute",
						InputSummary: auditArgsSummary(args),
						Status:       status,
						Error:        errStr,
						DurationMs:   runRes.DurationMs,
					})
				}

				if rerr != nil {
					return tool.Text("Workflow error: " + rerr.Error()), nil
				}
				if runRes.Status == "failed" {
					return tool.Text("Workflow failed: " + runRes.Error), nil
				}
				b, _ := json.Marshal(runRes.Output)
				return tool.Text(string(b)), nil
			},
		})
		if terr == nil {
			tools = append(tools, t)
		}
	}
	return tools, nil
}

func sanitizeToolName(name string) string {
	var sb strings.Builder
	for _, ch := range name {
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' {
			sb.WriteRune(ch)
		} else {
			sb.WriteRune('_')
		}
	}
	s := strings.Trim(sb.String(), "_")
	if s == "" {
		return "workflow_tool"
	}
	return s
}

// detachedCtx outlives a cancelled caller (a client that hung up mid-run)
// so final run state can still be written.
func detachedCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
}

// persistRunFinal writes a run's terminal state on a context that survives
// the caller's cancellation, so a dropped connection never leaves the row
// `running` forever.
func (s *Server) persistRunFinal(ctx context.Context, run storage.WorkflowRun) {
	pctx, cancel := detachedCtx(ctx)
	defer cancel()
	if err := s.deps.Workflows.UpdateRun(pctx, run); err != nil {
		s.deps.Log.Error("persist workflow run", "err", err, "run_id", run.ID)
	}
}
