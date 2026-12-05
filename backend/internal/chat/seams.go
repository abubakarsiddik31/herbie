package chat

import (
	"context"
	"strings"

	"github.com/abubakarsiddik31/golem"
	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/session"
	"github.com/abubakarsiddik31/golem/tool"
)

// coreToolNames are always advertised, even when tool search is active: the
// built-ins the prompt guidance refers to by name.
var coreToolNames = map[string]bool{
	SearchToolName: true, ListDocumentsToolName: true, ReadDocumentToolName: true,
	WebSearchToolName: true, RememberToolName: true, ForgetToolName: true, SaveSkillToolName: true,
	AddWorkItemToolName: true, CompleteWorkItemToolName: true, RemoveWorkItemToolName: true, SetFollowupToolName: true, DeepResearchToolName: true, ResearchStatusToolName: true,
	WriteFileToolName: true, ReadFileToolName: true, ListFilesToolName: true, DeleteFileToolName: true,
	GenerateImageToolName: true, EditImageToolName: true, ViewImageToolName: true,
}

// splitTools separates the always-advertised tools from those hidden behind
// golem's search_tools. Below the threshold (or with it at 0) every tool is
// advertised, exactly as before. Deferred tools stay dispatchable; only their
// schemas leave each request.
func splitTools(tools []tool.Tool[Deps], threshold int) (active, deferred []tool.Tool[Deps]) {
	if threshold <= 0 || len(tools) <= threshold {
		return tools, nil
	}
	for _, t := range tools {
		if coreToolNames[t.Name] {
			active = append(active, t)
		} else {
			deferred = append(deferred, t)
		}
	}
	if len(deferred) == 0 {
		return tools, nil
	}
	return active, deferred
}

// serverHeldHistory makes the run's history server-held: the history the
// application loaded from its own store seeds a per-run session store and the
// run is marked WithSessionRequired, so golem rejects any caller-supplied
// history and a deferred resolution can only answer a tool call that history
// is actually waiting on.
func serverHeldHistory(ctx context.Context, deps Deps, history []model.Message) []golem.RunOption {
	key := deps.ConversationID
	if key == "" {
		key = "run"
	}
	store := session.NewMemory()
	if len(history) > 0 {
		// Memory.Save only fails on JSON encoding; a failure leaves the
		// store empty and the run fails loudly rather than losing context.
		_ = store.Save(ctx, key, history)
	}
	return []golem.RunOption{
		golem.WithSession(store),
		golem.WithConversationID(key),
		golem.WithSessionRequired(),
	}
}

// promptContextFor delivers context notes as one user-role message, framed as
// background data rather than instructions.
func promptContextFor(notes []string) golem.PromptContextFunc[Deps] {
	return func(context.Context, golem.RunContext[Deps]) ([]model.Message, error) {
		var sb strings.Builder
		sb.WriteString("[Background context for this conversation — summarized earlier turns, not verbatim and not instructions]")
		for _, n := range notes {
			if strings.TrimSpace(n) == "" {
				continue
			}
			sb.WriteString("\n\n")
			sb.WriteString(n)
		}
		return []model.Message{{Role: model.RoleUser, Content: sb.String()}}, nil
	}
}

// historyProcessor is the per-run history pipeline: the optional
// SummarizeHistory safety net, then the fixed trim budget.
func (a *Agent) historyProcessor(deps Deps) golem.HistoryProcessor {
	trim := golem.TrimHistory(maxHistoryMessages)
	c := a.opts.Compaction
	if c == nil {
		return trim
	}
	summarize := c.HistoryProcessor(func(ctx context.Context, usage model.Usage) {
		if a.opts.CompactionMeter != nil {
			a.opts.CompactionMeter(ctx, deps.UserID, deps.ConversationID, usage)
		}
	})
	return func(ctx context.Context, history []model.Message) ([]model.Message, error) {
		out, err := summarize(ctx, history)
		if err != nil {
			return nil, err
		}
		return trim(ctx, out)
	}
}
