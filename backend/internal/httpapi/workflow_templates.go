package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/workflow"
	"github.com/abubakarsiddik31/golem-chatbot/internal/workflowtemplates"
)

// Workflow template gallery: a built-in catalog (internal/workflowtemplates)
// plus an instantiate endpoint that turns a template into a real workflow,
// created inactive for review. The catalog lives in code; the only state is
// workflows.template_id, which makes instantiation idempotent per user +
// template (mirroring bot templates).

type workflowTemplateNeedDTO struct {
	Label     string `json:"label"`
	Available bool   `json:"available"`
	Needs     string `json:"needs,omitempty"` // what to set up when unavailable
}

type workflowTemplateWorkflowRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type workflowTemplateDTO struct {
	ID              string                       `json:"id"`
	Title           string                       `json:"title"`
	Category        string                       `json:"category"`
	Tagline         string                       `json:"tagline"`
	Description     string                       `json:"description"`
	Icon            string                       `json:"icon"`
	Badge           string                       `json:"badge"`
	TriggerType     string                       `json:"triggerType"`
	ExposeAsTool    bool                         `json:"exposeAsTool"`
	ToolName        string                       `json:"toolName,omitempty"`
	ToolDescription string                       `json:"toolDescription,omitempty"`
	Nodes           []workflow.Node              `json:"nodes"`
	Edges           []workflow.Edge              `json:"edges"`
	Needs           []workflowTemplateNeedDTO    `json:"needs"`
	Workflow        *workflowTemplateWorkflowRef `json:"workflow"` // the user's existing workflow from this template, or null
}

var credentialRefRe = regexp.MustCompile(`\$credentials\.([A-Za-z0-9_]+)\.`)

// templateNeeds derives what a template relies on — named credentials its
// nodes reference and the models its llm_prompt nodes ask for — with
// per-user readiness, so the gallery can flag what to set up first.
func (s *Server) templateNeeds(ctx context.Context, userID string, tpl workflowtemplates.Template) []workflowTemplateNeedDTO {
	creds := map[string]bool{}
	models := map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case string:
			for _, m := range credentialRefRe.FindAllStringSubmatch(t, -1) {
				creds[m[1]] = true
			}
		case map[string]any:
			for _, val := range t {
				walk(val)
			}
		case []any:
			for _, val := range t {
				walk(val)
			}
		}
	}
	for _, n := range tpl.Nodes {
		walk(n.Data)
		if n.Type == "llm_prompt" {
			if model, ok := n.Data["model"].(string); ok && strings.TrimSpace(model) != "" {
				models[model] = true
			}
		}
	}
	have := s.resolveWorkflowCredentials(ctx, userID)

	needs := []workflowTemplateNeedDTO{}
	credNames := make([]string, 0, len(creds))
	for name := range creds {
		credNames = append(credNames, name)
	}
	sort.Strings(credNames)
	for _, name := range credNames {
		label := name
		if len(label) > 0 {
			label = strings.ToUpper(label[:1]) + label[1:]
		}
		d := workflowTemplateNeedDTO{Label: label + " credential", Available: have[name] != nil}
		if !d.Available {
			d.Needs = "Add a \"" + name + "\" credential in workflow settings"
		}
		needs = append(needs, d)
	}
	modelNames := make([]string, 0, len(models))
	for model := range models {
		modelNames = append(modelNames, model)
	}
	sort.Strings(modelNames)
	for _, model := range modelNames {
		d := workflowTemplateNeedDTO{Label: "Model " + model, Available: s.validateModelID(model) == nil}
		if !d.Available {
			d.Needs = "Configure a provider for " + model
		}
		needs = append(needs, d)
	}
	return needs
}

func (s *Server) toWorkflowTemplateDTO(ctx context.Context, userID string, tpl workflowtemplates.Template, existing *storage.Workflow) workflowTemplateDTO {
	out := workflowTemplateDTO{
		ID: tpl.ID, Title: tpl.Title, Category: tpl.Category, Tagline: tpl.Tagline,
		Description: tpl.Description, Icon: tpl.Icon, Badge: tpl.Badge,
		TriggerType: tpl.TriggerType, ExposeAsTool: tpl.ExposeAsTool,
		ToolName: tpl.ToolName, ToolDescription: tpl.ToolDescription,
		Nodes: tpl.Nodes, Edges: tpl.Edges,
		Needs: s.templateNeeds(ctx, userID, tpl),
	}
	if existing != nil {
		out.Workflow = &workflowTemplateWorkflowRef{ID: existing.ID, Name: existing.Name}
	}
	return out
}

// handleListWorkflowTemplates lists the catalog with per-user readiness and
// the workflow the user already made from each template.
func (s *Server) handleListWorkflowTemplates(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID, _ := userIDFrom(ctx)
	if s.deps.Workflows == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "workflows are not configured")
		return
	}
	byTemplate := map[string]storage.Workflow{}
	rows, err := s.deps.Workflows.List(ctx, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not list workflows")
		return
	}
	for _, wf := range rows {
		if wf.TemplateID != "" {
			byTemplate[wf.TemplateID] = wf
		}
	}
	all := workflowtemplates.All()
	out := make([]workflowTemplateDTO, 0, len(all))
	for _, tpl := range all {
		var existing *storage.Workflow
		if wf, ok := byTemplate[tpl.ID]; ok {
			existing = &wf
		}
		out = append(out, s.toWorkflowTemplateDTO(ctx, userID, tpl, existing))
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": out, "count": len(out)})
}

// handleInstantiateWorkflowTemplate creates the workflow from a template,
// inactive, with a fresh webhook slug/secret when the template triggers on
// webhooks. Idempotent: when the user already has a workflow from this
// template it is returned as-is (200, created=false). A concurrent duplicate
// create loses to the unique index and resolves to the winner.
func (s *Server) handleInstantiateWorkflowTemplate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID, _ := userIDFrom(ctx)
	if s.deps.Workflows == nil {
		writeError(w, http.StatusNotImplemented, "not_implemented", "workflows are not configured")
		return
	}
	tpl, ok := workflowtemplates.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "template not found")
		return
	}
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Timezone    string `json:"timezone"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
			return
		}
	}
	if tz := strings.TrimSpace(req.Timezone); tz != "" {
		if _, err := time.LoadLocation(tz); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_timezone", "unknown timezone "+tz)
			return
		}
	}

	if existing, found, err := s.existingTemplateWorkflow(ctx, userID, tpl.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not load workflow")
		return
	} else if found {
		writeJSON(w, http.StatusOK, map[string]any{"created": false, "workflow": toWorkflowDTO(existing)})
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = tpl.Title
	}
	description := strings.TrimSpace(req.Description)
	if description == "" {
		description = tpl.Description
	}

	nodes := tpl.Nodes
	for i := range nodes {
		if nodes[i].Data == nil {
			continue
		}
		delete(nodes[i].Data, "secret")
		delete(nodes[i].Data, "webhookSecret")
	}
	nodesJSON, err := json.Marshal(nodes)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not encode template nodes")
		return
	}
	edgesJSON, err := json.Marshal(tpl.Edges)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "could not encode template edges")
		return
	}

	var webhookSlug *string
	var webhookSecret string
	if tpl.TriggerType == "webhook" {
		slug, secret, err := provisionWebhookTrigger()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", "could not generate webhook credentials")
			return
		}
		webhookSlug, webhookSecret = &slug, secret
	}

	created, err := s.deps.Workflows.Create(ctx, storage.Workflow{
		UserID:              userID,
		Name:                name,
		Description:         description,
		TriggerType:         tpl.TriggerType,
		WebhookSlug:         webhookSlug,
		WebhookSecret:       webhookSecret,
		Nodes:               nodesJSON,
		Edges:               edgesJSON,
		ExposeAsTool:        tpl.ExposeAsTool,
		ToolName:            tpl.ToolName,
		ToolDescription:     tpl.ToolDescription,
		ToolRequireApproval: true,
		IsActive:            false, // templates are created for review, never live
		TemplateID:          tpl.ID,
	})
	if errors.Is(err, storage.ErrDuplicate) {
		if existing, found, gerr := s.existingTemplateWorkflow(ctx, userID, tpl.ID); gerr == nil && found {
			writeJSON(w, http.StatusOK, map[string]any{"created": false, "workflow": toWorkflowDTO(existing)})
			return
		}
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "failed to create workflow")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"created": true, "workflow": toWorkflowDTO(created)})
}

func (s *Server) existingTemplateWorkflow(ctx context.Context, userID, templateID string) (storage.Workflow, bool, error) {
	wf, err := s.deps.Workflows.GetByTemplate(ctx, userID, templateID)
	if errors.Is(err, storage.ErrNotFound) {
		return storage.Workflow{}, false, nil
	}
	if err != nil {
		return storage.Workflow{}, false, err
	}
	return wf, true, nil
}
