package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Workflow struct {
	ID                  string          `json:"id"`
	UserID              string          `json:"userId"`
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
	ToolRequireApproval bool            `json:"toolRequireApproval"`
	IsActive            bool            `json:"isActive"`
	CreatedAt           time.Time       `json:"createdAt"`
	UpdatedAt           time.Time       `json:"updatedAt"`

	// ScheduleCron/ScheduleTimezone drive the "schedule" trigger;
	// LastScheduledAt is the scheduler's compare-and-swap cursor.
	ScheduleCron     string     `json:"scheduleCron"`
	ScheduleTimezone string     `json:"scheduleTimezone"`
	LastScheduledAt  *time.Time `json:"lastScheduledAt"`
	// Version is the current graph version (see WorkflowVersion).
	Version int `json:"version"`
	// TemplateID is the built-in template this workflow was created from
	// ("" for hand-built workflows). Provenance only; never patched.
	TemplateID string `json:"templateId"`
}

// WorkflowVersion is an immutable snapshot of a workflow graph.
type WorkflowVersion struct {
	WorkflowID string          `json:"workflowId"`
	Version    int             `json:"version"`
	Name       string          `json:"name"`
	Nodes      json.RawMessage `json:"nodes"`
	Edges      json.RawMessage `json:"edges"`
	Note       string          `json:"note"`
	CreatedAt  time.Time       `json:"createdAt"`
}

type WorkflowPatch struct {
	Name                *string
	Description         *string
	TriggerType         *string
	WebhookSlug         *string
	WebhookSecret       *string
	Nodes               *json.RawMessage
	Edges               *json.RawMessage
	ExposeAsTool        *bool
	ToolName            *string
	ToolDescription     *string
	ToolRequireApproval *bool
	IsActive            *bool
	ScheduleCron        *string
	ScheduleTimezone    *string
	// VersionNote labels the snapshot recorded when the graph changes.
	VersionNote string
}

type WorkflowRun struct {
	ID            string          `json:"id"`
	WorkflowID    string          `json:"workflowId"`
	UserID        string          `json:"userId"`
	Status        string          `json:"status"`        // pending, running, success, failed
	TriggerSource string          `json:"triggerSource"` // manual, webhook, schedule, chat
	InputData     json.RawMessage `json:"inputData"`
	OutputData    json.RawMessage `json:"outputData"`
	NodeResults   json.RawMessage `json:"nodeResults"`
	Error         *string         `json:"error"`
	DurationMs    int64           `json:"durationMs"`
	CreatedAt     time.Time       `json:"createdAt"`
	FinishedAt    *time.Time      `json:"finishedAt"`
	// WorkflowVersion is the graph version the run executed (0 = unknown).
	WorkflowVersion int `json:"workflowVersion"`
	// ReplayOf is the run this one re-executed, when it is a replay.
	ReplayOf *string `json:"replayOf"`
}

type WorkflowCredential struct {
	ID        string          `json:"id"`
	UserID    string          `json:"userId"`
	Name      string          `json:"name"`
	Type      string          `json:"type"` // bearer_token, api_key, basic_auth, custom_header, oauth2
	Provider  string          `json:"provider"`
	Scopes    []string        `json:"scopes"`
	ExpiresAt *time.Time      `json:"expiresAt,omitempty"`
	Data      json.RawMessage `json:"data"`
	CreatedAt time.Time       `json:"createdAt"`
	UpdatedAt time.Time       `json:"updatedAt"`
}

type Workflows struct {
	pool        *pgxpool.Pool
	maxVersions int
}

func NewWorkflows(pool *pgxpool.Pool) *Workflows {
	return &Workflows{pool: pool}
}

// WithMaxVersions sets how many graph snapshots are retained per workflow.
func (s *Workflows) WithMaxVersions(n int) *Workflows {
	s.maxVersions = n
	return s
}

const workflowColumns = `id, user_id::text, name, description, trigger_type, webhook_slug, webhook_secret,
	nodes, edges, expose_as_tool, tool_name, tool_description, tool_require_approval, is_active, created_at, updated_at,
	schedule_cron, schedule_timezone, last_scheduled_at, version, template_id`

func scanWorkflow(row pgx.Row) (Workflow, error) {
	var w Workflow
	err := row.Scan(
		&w.ID, &w.UserID, &w.Name, &w.Description, &w.TriggerType, &w.WebhookSlug, &w.WebhookSecret,
		&w.Nodes, &w.Edges, &w.ExposeAsTool, &w.ToolName, &w.ToolDescription, &w.ToolRequireApproval, &w.IsActive,
		&w.CreatedAt, &w.UpdatedAt,
		&w.ScheduleCron, &w.ScheduleTimezone, &w.LastScheduledAt, &w.Version, &w.TemplateID,
	)
	return w, err
}

func (s *Workflows) Create(ctx context.Context, w Workflow) (Workflow, error) {
	if w.ID == "" {
		w.ID = uuid.NewString()
	}
	if len(w.Nodes) == 0 {
		w.Nodes = json.RawMessage("[]")
	}
	if len(w.Edges) == 0 {
		w.Edges = json.RawMessage("[]")
	}
	if w.TriggerType == "" {
		w.TriggerType = "manual"
	}
	if w.WebhookSlug != nil && strings.TrimSpace(*w.WebhookSlug) == "" {
		w.WebhookSlug = nil
	}
	if w.ScheduleTimezone == "" {
		w.ScheduleTimezone = "UTC"
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Workflow{}, fmt.Errorf("create workflow: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	row := tx.QueryRow(ctx,
		`INSERT INTO workflows (id, user_id, name, description, trigger_type, webhook_slug, webhook_secret,
		 nodes, edges, expose_as_tool, tool_name, tool_description, tool_require_approval, is_active,
		 schedule_cron, schedule_timezone, last_scheduled_at, template_id)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, now(), $17)
		 RETURNING `+workflowColumns,
		w.ID, w.UserID, w.Name, w.Description, w.TriggerType, w.WebhookSlug, w.WebhookSecret,
		w.Nodes, w.Edges, w.ExposeAsTool, w.ToolName, w.ToolDescription, w.ToolRequireApproval, w.IsActive,
		w.ScheduleCron, w.ScheduleTimezone, w.TemplateID,
	)
	out, err := scanWorkflow(row)
	if err != nil {
		if isDuplicate(err) {
			return Workflow{}, ErrDuplicate
		}
		return Workflow{}, fmt.Errorf("create workflow: %w", err)
	}
	if err := s.snapshotVersion(ctx, tx, out, "initial"); err != nil {
		return Workflow{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Workflow{}, fmt.Errorf("create workflow: %w", err)
	}
	return out, nil
}

func (s *Workflows) Get(ctx context.Context, id, userID string) (Workflow, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+workflowColumns+` FROM workflows WHERE id = $1 AND user_id = $2`,
		id, userID,
	)
	out, err := scanWorkflow(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Workflow{}, ErrNotFound
	}
	if err != nil {
		return Workflow{}, fmt.Errorf("get workflow: %w", err)
	}
	return out, nil
}

// GetByTemplate returns the user's workflow created from the given template
// (ErrNotFound when there is none). The unique partial index on
// (user_id, template_id) guarantees at most one.
func (s *Workflows) GetByTemplate(ctx context.Context, userID, templateID string) (Workflow, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+workflowColumns+` FROM workflows WHERE user_id = $1 AND template_id = $2 AND template_id <> ''`,
		userID, templateID,
	)
	out, err := scanWorkflow(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Workflow{}, ErrNotFound
	}
	if err != nil {
		return Workflow{}, fmt.Errorf("get workflow by template: %w", err)
	}
	return out, nil
}

func (s *Workflows) GetByWebhookSlug(ctx context.Context, slug string) (Workflow, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+workflowColumns+` FROM workflows WHERE webhook_slug = $1 AND is_active = true`,
		slug,
	)
	out, err := scanWorkflow(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Workflow{}, ErrNotFound
	}
	if err != nil {
		return Workflow{}, fmt.Errorf("get workflow by webhook: %w", err)
	}
	return out, nil
}

func (s *Workflows) List(ctx context.Context, userID string) ([]Workflow, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+workflowColumns+` FROM workflows WHERE user_id = $1 ORDER BY updated_at DESC`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list workflows: %w", err)
	}
	defer rows.Close()

	var out []Workflow
	for rows.Next() {
		w, err := scanWorkflow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan workflow: %w", err)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Workflows) ListActiveTools(ctx context.Context, userID string) ([]Workflow, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+workflowColumns+` FROM workflows
		 WHERE user_id = $1 AND is_active = true AND expose_as_tool = true
		 ORDER BY name`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list active tools: %w", err)
	}
	defer rows.Close()

	var out []Workflow
	for rows.Next() {
		w, err := scanWorkflow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan active tool: %w", err)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Workflows) Update(ctx context.Context, id, userID string, patch WorkflowPatch) (Workflow, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Workflow{}, fmt.Errorf("update workflow: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the row so concurrent saves get distinct, gap-free versions.
	var (
		curNodes, curEdges         json.RawMessage
		curCron, curTZ, curTrigger string
		curActive                  bool
	)
	err = tx.QueryRow(ctx,
		`SELECT nodes, edges, schedule_cron, schedule_timezone, trigger_type, is_active
		 FROM workflows WHERE id = $1 AND user_id = $2 FOR UPDATE`, id, userID,
	).Scan(&curNodes, &curEdges, &curCron, &curTZ, &curTrigger, &curActive)
	if errors.Is(err, pgx.ErrNoRows) {
		return Workflow{}, ErrNotFound
	}
	if err != nil {
		return Workflow{}, fmt.Errorf("update workflow: %w", err)
	}
	graphChanged := (patch.Nodes != nil && !graphJSONEqual(curNodes, *patch.Nodes)) ||
		(patch.Edges != nil && !graphJSONEqual(curEdges, *patch.Edges))

	sets := []string{"updated_at = now()"}
	args := []any{id, userID}
	if graphChanged {
		sets = append(sets, "version = version + 1")
	}
	if patch.ScheduleCron != nil {
		args = append(args, *patch.ScheduleCron)
		sets = append(sets, fmt.Sprintf("schedule_cron = $%d", len(args)))
	}
	if patch.ScheduleTimezone != nil {
		args = append(args, *patch.ScheduleTimezone)
		sets = append(sets, fmt.Sprintf("schedule_timezone = $%d", len(args)))
	}
	// Re-arming a schedule (new cron/tz, trigger or activation change)
	// restarts its clock so the old cursor cannot trigger a catch-up fire.
	if (patch.ScheduleCron != nil && *patch.ScheduleCron != curCron) ||
		(patch.ScheduleTimezone != nil && *patch.ScheduleTimezone != curTZ) ||
		(patch.TriggerType != nil && *patch.TriggerType != curTrigger) ||
		(patch.IsActive != nil && *patch.IsActive != curActive) {
		sets = append(sets, "last_scheduled_at = now()")
	}

	if patch.Name != nil {
		args = append(args, *patch.Name)
		sets = append(sets, fmt.Sprintf("name = $%d", len(args)))
	}
	if patch.Description != nil {
		args = append(args, *patch.Description)
		sets = append(sets, fmt.Sprintf("description = $%d", len(args)))
	}
	if patch.TriggerType != nil {
		args = append(args, *patch.TriggerType)
		sets = append(sets, fmt.Sprintf("trigger_type = $%d", len(args)))
	}
	if patch.WebhookSlug != nil {
		if strings.TrimSpace(*patch.WebhookSlug) == "" {
			patch.WebhookSlug = nil
		}
		args = append(args, patch.WebhookSlug)
		sets = append(sets, fmt.Sprintf("webhook_slug = $%d", len(args)))
	}
	if patch.WebhookSecret != nil {
		args = append(args, *patch.WebhookSecret)
		sets = append(sets, fmt.Sprintf("webhook_secret = $%d", len(args)))
	}
	if patch.Nodes != nil {
		args = append(args, *patch.Nodes)
		sets = append(sets, fmt.Sprintf("nodes = $%d", len(args)))
	}
	if patch.Edges != nil {
		args = append(args, *patch.Edges)
		sets = append(sets, fmt.Sprintf("edges = $%d", len(args)))
	}
	if patch.ExposeAsTool != nil {
		args = append(args, *patch.ExposeAsTool)
		sets = append(sets, fmt.Sprintf("expose_as_tool = $%d", len(args)))
	}
	if patch.ToolName != nil {
		args = append(args, *patch.ToolName)
		sets = append(sets, fmt.Sprintf("tool_name = $%d", len(args)))
	}
	if patch.ToolDescription != nil {
		args = append(args, *patch.ToolDescription)
		sets = append(sets, fmt.Sprintf("tool_description = $%d", len(args)))
	}
	if patch.ToolRequireApproval != nil {
		args = append(args, *patch.ToolRequireApproval)
		sets = append(sets, fmt.Sprintf("tool_require_approval = $%d", len(args)))
	}
	if patch.IsActive != nil {
		args = append(args, *patch.IsActive)
		sets = append(sets, fmt.Sprintf("is_active = $%d", len(args)))
	}

	query := fmt.Sprintf(
		`UPDATE workflows SET %s WHERE id = $1 AND user_id = $2 RETURNING `+workflowColumns,
		strings.Join(sets, ", "),
	)
	row := tx.QueryRow(ctx, query, args...)
	out, err := scanWorkflow(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Workflow{}, ErrNotFound
	}
	if err != nil {
		if isDuplicate(err) {
			return Workflow{}, ErrDuplicate
		}
		return Workflow{}, fmt.Errorf("update workflow: %w", err)
	}
	if graphChanged {
		if err := s.snapshotVersion(ctx, tx, out, patch.VersionNote); err != nil {
			return Workflow{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Workflow{}, fmt.Errorf("update workflow: %w", err)
	}
	return out, nil
}

func (s *Workflows) Delete(ctx context.Context, id, userID string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM workflows WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil {
		return fmt.Errorf("delete workflow: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// WorkflowRuns store methods

const workflowRunColumns = `id, workflow_id::text, user_id::text, status, trigger_source,
	input_data, output_data, node_results, error, duration_ms, created_at, finished_at,
	workflow_version, replay_of::text`

func scanWorkflowRun(row pgx.Row) (WorkflowRun, error) {
	var r WorkflowRun
	err := row.Scan(
		&r.ID, &r.WorkflowID, &r.UserID, &r.Status, &r.TriggerSource,
		&r.InputData, &r.OutputData, &r.NodeResults, &r.Error, &r.DurationMs,
		&r.CreatedAt, &r.FinishedAt, &r.WorkflowVersion, &r.ReplayOf,
	)
	return r, err
}

func (s *Workflows) CreateRun(ctx context.Context, r WorkflowRun) (WorkflowRun, error) {
	if r.ID == "" {
		r.ID = uuid.NewString()
	}
	if r.Status == "" {
		r.Status = "pending"
	}
	if len(r.InputData) == 0 {
		r.InputData = json.RawMessage("{}")
	}
	if len(r.OutputData) == 0 {
		r.OutputData = json.RawMessage("{}")
	}
	if len(r.NodeResults) == 0 {
		r.NodeResults = json.RawMessage("{}")
	}
	row := s.pool.QueryRow(ctx,
		`INSERT INTO workflow_runs (id, workflow_id, user_id, status, trigger_source, input_data, output_data, node_results, error, duration_ms,
		 workflow_version, replay_of)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		 RETURNING `+workflowRunColumns,
		r.ID, r.WorkflowID, r.UserID, r.Status, r.TriggerSource, r.InputData, r.OutputData, r.NodeResults, r.Error, r.DurationMs,
		r.WorkflowVersion, r.ReplayOf,
	)
	out, err := scanWorkflowRun(row)
	if err != nil {
		return WorkflowRun{}, fmt.Errorf("create workflow run: %w", err)
	}
	return out, nil
}

func (s *Workflows) GetRun(ctx context.Context, id, userID string) (WorkflowRun, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+workflowRunColumns+` FROM workflow_runs WHERE id = $1 AND user_id = $2`,
		id, userID,
	)
	out, err := scanWorkflowRun(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkflowRun{}, ErrNotFound
	}
	if err != nil {
		return WorkflowRun{}, fmt.Errorf("get workflow run: %w", err)
	}
	return out, nil
}

func (s *Workflows) ListRuns(ctx context.Context, workflowID, userID string, limit int) ([]WorkflowRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx,
		`SELECT `+workflowRunColumns+` FROM workflow_runs
		 WHERE workflow_id = $1 AND user_id = $2
		 ORDER BY created_at DESC LIMIT $3`,
		workflowID, userID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list workflow runs: %w", err)
	}
	defer rows.Close()

	var out []WorkflowRun
	for rows.Next() {
		r, err := scanWorkflowRun(rows)
		if err != nil {
			return nil, fmt.Errorf("scan workflow run: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Workflows) UpdateRun(ctx context.Context, r WorkflowRun) error {
	now := time.Now()
	if r.FinishedAt == nil && (r.Status == "success" || r.Status == "failed") {
		r.FinishedAt = &now
	}
	tag, err := s.pool.Exec(ctx,
		`UPDATE workflow_runs
		 SET status = $3, output_data = $4, node_results = $5, error = $6, duration_ms = $7, finished_at = $8
		 WHERE id = $1 AND user_id = $2`,
		r.ID, r.UserID, r.Status, r.OutputData, r.NodeResults, r.Error, r.DurationMs, r.FinishedAt,
	)
	if err != nil {
		return fmt.Errorf("update workflow run: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// FailStaleRuns marks runs still `running` that started before cutoff as
// failed ("interrupted"): their process died or their request was torn down
// before the final state could be written. Returns how many were swept.
func (s *Workflows) FailStaleRuns(ctx context.Context, cutoff time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE workflow_runs
		 SET status = 'failed', error = 'interrupted: the run did not finish', finished_at = now()
		 WHERE status = 'running' AND created_at < $1`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("fail stale workflow runs: %w", err)
	}
	return tag.RowsAffected(), nil
}

// WorkflowCredentials store methods

const workflowCredentialColumns = `id, user_id::text, name, type, provider, scopes, expires_at, data, created_at, updated_at`

func scanWorkflowCredential(row pgx.Row) (WorkflowCredential, error) {
	var c WorkflowCredential
	err := row.Scan(&c.ID, &c.UserID, &c.Name, &c.Type, &c.Provider, &c.Scopes, &c.ExpiresAt, &c.Data, &c.CreatedAt, &c.UpdatedAt)
	return c, err
}

func (s *Workflows) CreateCredential(ctx context.Context, c WorkflowCredential) (WorkflowCredential, error) {
	if c.ID == "" {
		c.ID = uuid.NewString()
	}
	if len(c.Data) == 0 {
		c.Data = json.RawMessage("{}")
	}
	if c.Scopes == nil {
		c.Scopes = []string{}
	}
	row := s.pool.QueryRow(ctx,
		`INSERT INTO workflow_credentials (id, user_id, name, type, provider, scopes, expires_at, data)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		 RETURNING `+workflowCredentialColumns,
		c.ID, c.UserID, c.Name, c.Type, c.Provider, c.Scopes, c.ExpiresAt, c.Data,
	)
	out, err := scanWorkflowCredential(row)
	if err != nil {
		if isDuplicate(err) {
			return WorkflowCredential{}, ErrDuplicate
		}
		return WorkflowCredential{}, fmt.Errorf("create workflow credential: %w", err)
	}
	return out, nil
}

func (s *Workflows) GetCredential(ctx context.Context, id, userID string) (WorkflowCredential, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+workflowCredentialColumns+` FROM workflow_credentials WHERE id = $1 AND user_id = $2`,
		id, userID,
	)
	out, err := scanWorkflowCredential(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkflowCredential{}, ErrNotFound
	}
	if err != nil {
		return WorkflowCredential{}, fmt.Errorf("get workflow credential: %w", err)
	}
	return out, nil
}

func (s *Workflows) GetCredentialByProvider(ctx context.Context, userID, provider string) (WorkflowCredential, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+workflowCredentialColumns+` FROM workflow_credentials WHERE user_id = $1 AND provider = $2 ORDER BY updated_at DESC LIMIT 1`,
		userID, provider,
	)
	out, err := scanWorkflowCredential(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkflowCredential{}, ErrNotFound
	}
	if err != nil {
		return WorkflowCredential{}, fmt.Errorf("get workflow credential by provider: %w", err)
	}
	return out, nil
}

func (s *Workflows) ListCredentials(ctx context.Context, userID string) ([]WorkflowCredential, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+workflowCredentialColumns+` FROM workflow_credentials WHERE user_id = $1 ORDER BY name`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list workflow credentials: %w", err)
	}
	defer rows.Close()

	var out []WorkflowCredential
	for rows.Next() {
		c, err := scanWorkflowCredential(rows)
		if err != nil {
			return nil, fmt.Errorf("scan workflow credential: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Workflows) UpdateCredential(ctx context.Context, c WorkflowCredential) (WorkflowCredential, error) {
	if c.Scopes == nil {
		c.Scopes = []string{}
	}
	row := s.pool.QueryRow(ctx,
		`UPDATE workflow_credentials
		 SET name = $3, type = $4, provider = $5, scopes = $6, expires_at = $7, data = $8, updated_at = now()
		 WHERE id = $1 AND user_id = $2
		 RETURNING `+workflowCredentialColumns,
		c.ID, c.UserID, c.Name, c.Type, c.Provider, c.Scopes, c.ExpiresAt, c.Data,
	)
	out, err := scanWorkflowCredential(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkflowCredential{}, ErrNotFound
	}
	if err != nil {
		if isDuplicate(err) {
			return WorkflowCredential{}, ErrDuplicate
		}
		return WorkflowCredential{}, fmt.Errorf("update workflow credential: %w", err)
	}
	return out, nil
}

func (s *Workflows) DeleteCredential(ctx context.Context, id, userID string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM workflow_credentials WHERE id = $1 AND user_id = $2`, id, userID)
	if err != nil {
		return fmt.Errorf("delete workflow credential: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// graphJSONEqual compares two JSON documents semantically (key order and
// whitespace do not matter).
func graphJSONEqual(a, b json.RawMessage) bool {
	var av, bv any
	if len(a) == 0 {
		a = json.RawMessage("null")
	}
	if len(b) == 0 {
		b = json.RawMessage("null")
	}
	if json.Unmarshal(a, &av) != nil || json.Unmarshal(b, &bv) != nil {
		return string(a) == string(b)
	}
	return reflect.DeepEqual(av, bv)
}

func (s *Workflows) versionCap() int {
	if s.maxVersions > 0 {
		return s.maxVersions
	}
	return 100
}

// snapshotVersion records w's current graph as version w.Version and prunes
// history beyond the retention cap. It runs inside the caller's transaction.
func (s *Workflows) snapshotVersion(ctx context.Context, tx pgx.Tx, w Workflow, note string) error {
	if _, err := tx.Exec(ctx,
		`INSERT INTO workflow_versions (workflow_id, version, name, nodes, edges, note)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		w.ID, w.Version, w.Name, w.Nodes, w.Edges, note,
	); err != nil {
		return fmt.Errorf("snapshot workflow version: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM workflow_versions WHERE workflow_id = $1 AND version <= $2`,
		w.ID, w.Version-s.versionCap(),
	); err != nil {
		return fmt.Errorf("prune workflow versions: %w", err)
	}
	return nil
}

// ListVersions returns a workflow's version history, newest first. Graph
// bodies are omitted; fetch one with GetVersion.
func (s *Workflows) ListVersions(ctx context.Context, workflowID, userID string) ([]WorkflowVersion, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT v.workflow_id::text, v.version, v.name, v.note, v.created_at
		 FROM workflow_versions v JOIN workflows w ON w.id = v.workflow_id
		 WHERE v.workflow_id = $1 AND w.user_id = $2
		 ORDER BY v.version DESC`,
		workflowID, userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list workflow versions: %w", err)
	}
	defer rows.Close()
	var out []WorkflowVersion
	for rows.Next() {
		var v WorkflowVersion
		if err := rows.Scan(&v.WorkflowID, &v.Version, &v.Name, &v.Note, &v.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan workflow version: %w", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// GetVersion returns one full snapshot, scoped to the owning user.
func (s *Workflows) GetVersion(ctx context.Context, workflowID, userID string, version int) (WorkflowVersion, error) {
	var v WorkflowVersion
	err := s.pool.QueryRow(ctx,
		`SELECT v.workflow_id::text, v.version, v.name, v.nodes, v.edges, v.note, v.created_at
		 FROM workflow_versions v JOIN workflows w ON w.id = v.workflow_id
		 WHERE v.workflow_id = $1 AND w.user_id = $2 AND v.version = $3`,
		workflowID, userID, version,
	).Scan(&v.WorkflowID, &v.Version, &v.Name, &v.Nodes, &v.Edges, &v.Note, &v.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkflowVersion{}, ErrNotFound
	}
	if err != nil {
		return WorkflowVersion{}, fmt.Errorf("get workflow version: %w", err)
	}
	return v, nil
}

// Rollback restores a past version's graph as a NEW version (history is
// append-only, so a rollback can itself be rolled back).
func (s *Workflows) Rollback(ctx context.Context, workflowID, userID string, version int) (Workflow, error) {
	v, err := s.GetVersion(ctx, workflowID, userID, version)
	if err != nil {
		return Workflow{}, err
	}
	return s.Update(ctx, workflowID, userID, WorkflowPatch{
		Nodes:       &v.Nodes,
		Edges:       &v.Edges,
		VersionNote: fmt.Sprintf("rollback to v%d", version),
	})
}

// ScheduledWorkflow is the slim scheduled-workflow row the cron scheduler
// ticks over: identity and schedule fields only, no graph jsonb. The graph
// is loaded with GetByID after a successful claim (M2 — ticking over every
// user's full graph every 30s was unbounded work).
type ScheduledWorkflow struct {
	ID               string
	ScheduleCron     string
	ScheduleTimezone string
	LastScheduledAt  *time.Time
	CreatedAt        time.Time
}

// ListScheduled returns every active workflow with a cron trigger, across
// users (the scheduler is a system actor). Only the scheduler's fields are
// selected; nodes/edges stay in the table until a claim needs them.
func (s *Workflows) ListScheduled(ctx context.Context) ([]ScheduledWorkflow, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, schedule_cron, schedule_timezone, last_scheduled_at, created_at FROM workflows
		 WHERE is_active = true AND trigger_type = 'schedule' AND schedule_cron <> ''`)
	if err != nil {
		return nil, fmt.Errorf("list scheduled workflows: %w", err)
	}
	defer rows.Close()
	var out []ScheduledWorkflow
	for rows.Next() {
		var w ScheduledWorkflow
		if err := rows.Scan(&w.ID, &w.ScheduleCron, &w.ScheduleTimezone, &w.LastScheduledAt, &w.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan scheduled workflow: %w", err)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// GetByID is owner-unscoped and returns the full graph: the scheduler loads
// the workflow only after it has claimed the occurrence.
func (s *Workflows) GetByID(ctx context.Context, id string) (Workflow, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT `+workflowColumns+` FROM workflows WHERE id = $1`,
		id,
	)
	out, err := scanWorkflow(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Workflow{}, ErrNotFound
	}
	if err != nil {
		return Workflow{}, fmt.Errorf("get workflow by id: %w", err)
	}
	return out, nil
}

// ClaimScheduled atomically advances last_scheduled_at from prev to now. It
// returns true only for the one caller that wins, so several server
// instances never double-fire the same occurrence.
func (s *Workflows) ClaimScheduled(ctx context.Context, id string, prev *time.Time, now time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE workflows SET last_scheduled_at = $3
		 WHERE id = $1 AND is_active = true AND last_scheduled_at IS NOT DISTINCT FROM $2`,
		id, prev, now,
	)
	if err != nil {
		return false, fmt.Errorf("claim scheduled workflow: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// ListWebhooksMissingSecret returns webhook-triggered workflows whose secret
// is empty, across users (the backfill is a system actor). The public
// webhook endpoint requires a secret, so these get a generated one.
func (s *Workflows) ListWebhooksMissingSecret(ctx context.Context) ([]Workflow, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+workflowColumns+` FROM workflows
		 WHERE trigger_type = 'webhook' AND (webhook_secret IS NULL OR webhook_secret = '')`)
	if err != nil {
		return nil, fmt.Errorf("list webhooks missing secret: %w", err)
	}
	defer rows.Close()
	var out []Workflow
	for rows.Next() {
		w, err := scanWorkflow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan webhook workflow: %w", err)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}
