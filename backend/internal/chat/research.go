package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/tool"
)

const (
	// DeepResearchToolName starts a background deep-research run.
	DeepResearchToolName = "deep_research"
	// ResearchStatusToolName reads a run's progress or finished report.
	ResearchStatusToolName = "research_status"
)

// StartResearchFunc enqueues a research run for the calling user and returns
// its ID. The error text is model-visible (budget, cap, availability).
type StartResearchFunc func(ctx context.Context, question string) (runID string, err error)

// ResearchStatusFunc renders a run's current state (progress, or the report
// once finished) as model-visible text.
type ResearchStatusFunc func(ctx context.Context, runID string) (string, error)

var deepResearchSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "question": {"type": "string", "description": "The research question, self-contained, with any scope or constraints the user stated."}
  },
  "required": ["question"]
}`)

var researchStatusSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "run_id": {"type": "string", "description": "The run ID returned by deep_research."}
  },
  "required": ["run_id"]
}`)

// DeepResearchTool starts the plan -> search -> read -> verify -> report
// pipeline in the background and returns at once; the cited report is posted
// to the conversation when it finishes. With requireApproval the user confirms
// before any outbound searching starts, like web_search.
func DeepResearchTool(requireApproval bool) tool.Tool[Deps] {
	return tool.Tool[Deps]{
		Name: DeepResearchToolName,
		Description: "Start an in-depth, multi-source research run in the background: it plans sub-queries, searches the web in parallel, reads the top sources, cross-checks claims and writes a cited report. " +
			"Use for questions that need thorough, verified, sourced answers (not quick lookups — use web_search for those). Returns immediately with a run ID; do not wait for it.",
		Schema:  deepResearchSchema,
		Timeout: 15 * time.Second,
		Exec: func(ctx context.Context, deps Deps, args json.RawMessage) (tool.Result, error) {
			var a struct {
				Question string `json:"question"`
			}
			if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.Question) == "" {
				return tool.Result{}, &model.ModelRetry{Err: fmt.Errorf(`provide a non-empty "question"`)}
			}
			question := strings.TrimSpace(a.Question)
			if requireApproval && !tool.CallApproved(ctx) {
				return tool.Result{}, &tool.Deferred{Kind: tool.DeferApproval, Reason: fmt.Sprintf("Deep research on %q", ellipsis(question, 120))}
			}
			if deps.StartResearch == nil {
				return tool.Text("Deep research is currently unavailable."), nil
			}
			id, err := deps.StartResearch(ctx, question)
			if err != nil {
				return tool.Text("Could not start deep research: " + err.Error()), nil
			}
			return tool.Text(fmt.Sprintf("Deep research started (run %s). It runs in the background; progress is at /research/%s and the cited report will be posted in this conversation when it finishes. "+
				"Tell the user it is running and stop here; use research_status only if the user asks about it.", id, id)), nil
		},
	}
}

// ResearchStatusTool reports a run's progress or, once finished, its report.
func ResearchStatusTool() tool.Tool[Deps] {
	return tool.Tool[Deps]{
		Name:        ResearchStatusToolName,
		Description: "Check a deep_research run: returns its stage and progress, or the finished cited report.",
		Schema:      researchStatusSchema,
		Timeout:     10 * time.Second,
		Exec: func(ctx context.Context, deps Deps, args json.RawMessage) (tool.Result, error) {
			var a struct {
				RunID string `json:"run_id"`
			}
			if err := json.Unmarshal(args, &a); err != nil || strings.TrimSpace(a.RunID) == "" {
				return tool.Result{}, &model.ModelRetry{Err: fmt.Errorf(`provide the "run_id"`)}
			}
			if deps.ResearchStatus == nil {
				return tool.Text("Deep research is currently unavailable."), nil
			}
			text, err := deps.ResearchStatus(ctx, strings.TrimSpace(a.RunID))
			if err != nil {
				return tool.Text("Could not read the research run: " + err.Error()), nil
			}
			return tool.Text(text), nil
		},
	}
}

func ellipsis(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
