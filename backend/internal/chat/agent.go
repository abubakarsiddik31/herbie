package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/abubakarsiddik31/golem"
	"github.com/abubakarsiddik31/golem-chatbot/internal/telemetry"
	"github.com/abubakarsiddik31/golem-chatbot/internal/websearch"
	"github.com/abubakarsiddik31/golem/model"
	golemtel "github.com/abubakarsiddik31/golem/telemetry"
	"github.com/abubakarsiddik31/golem/tool"
)

// Deps is the per-run identity flowing to every tool. Search is wired by
// the HTTP layer when the RAG stack is enabled (nil = no documents).
type Deps struct {
	UserID         string
	ConversationID string
	Search         SearchFunc
	ListDocs       ListDocsFunc
	ReadDoc        ReadDocFunc
	SaveMemory     func(ctx context.Context, fact string) error
	// BotMemory backs the bot-scoped remember/forget tools, scoped by BotID;
	// nil for human chats (remember then uses SaveMemory, the shared memory).
	BotMemory BotMemoryOps
	// SaveSkill backs the save_skill tool for bot runs; nil elsewhere.
	SaveSkill     SaveSkillFunc
	RecordSearch  func(ctx context.Context, query, kind, provider string, resultsCount int, durationMs int64)
	AddWebSources func(results []websearch.Result)
	// Worklist backs the open-work-list and follow-up tools for bot runs; nil
	// elsewhere.
	Worklist *WorklistOps
	// Images backs the image tools for the run's conversation; nil when the
	// feature is off.
	Images *ImageOps
	// BotID and BotFS identify a bot run and its file workspace. Both stay
	// zero for human chats; the workspace tools then refuse to run.
	BotID string
	BotFS BotFileStore
	// StartResearch and ResearchStatus back the deep_research tools; nil
	// (research disabled) makes them answer "unavailable".
	StartResearch  StartResearchFunc
	ResearchStatus ResearchStatusFunc
}

// PendingApproval is one deferred tool call waiting on the user's decision.
type PendingApproval struct {
	CallID   string          `json:"callId"`
	ToolName string          `json:"toolName"`
	Args     json.RawMessage `json:"args"`
	Reason   string          `json:"reason"`
}

// Sink receives run progress. Implemented by the httpapi SSE writer; tests
// use recording fakes.
type Sink interface {
	Delta(text string) error
	ModelStart()
	ModelEnd(inputTokens, outputTokens int)
	ToolStart(name string)
	ToolEnd(name string, ok bool)
}

const systemPrompt = `You are a helpful assistant in a local chat app.
Answer clearly and concisely in markdown.`

// DefaultSystemPrompt is the persona promptFor falls back to when a
// conversation sets none. maybeCompact seeds empty specs with it so a
// compacted run never silently drops the persona.
const DefaultSystemPrompt = systemPrompt

// maxHistoryMessages mirrors the TrimHistory budget applied to every run.
const maxHistoryMessages = 40

// Agent builds a golem agent per run. Golem fixes the model client, the
// system instructions, and the tool set at construction, so a per-request
// build is how a run's conversation-scoped model (RunSpec) and user runtime
// tools join the chat; construction is pure validation and shares all heavy
// state through the model registry's client cache.
type Agent struct {
	registry *ModelRegistry
	limit    golem.UsageLimit
	env      ToolEnv
	opts     AgentOptions
	// tracer, when set, receives every run's events as spans alongside the
	// UI sink. Spans root on the observer's own context, so they are not
	// children of the HTTP request span.
	tracer golemtel.Tracer
}

// SetProviderKeys hot-swaps the server provider credentials (admin edits).
func (a *Agent) SetProviderKeys(keys ProviderKeys) {
	if a != nil && a.registry != nil {
		a.registry.SetKeys(keys)
	}
}

// TokenCap is the per-run total-token hard stop (0 = none configured).
func (a *Agent) TokenCap() int { return a.limit.TotalTokens }

func (a *Agent) usageLimit(spec RunSpec) golem.UsageLimit {
	limit := a.limit
	if spec.MaxTotalTokens > 0 && (limit.TotalTokens == 0 || spec.MaxTotalTokens < limit.TotalTokens) {
		limit.TotalTokens = spec.MaxTotalTokens
	}
	return limit
}

// CompactionMeter records the spend of a summarizer call made inside a run.
type CompactionMeter func(ctx context.Context, userID, conversationID string, usage model.Usage)

// AgentOptions are the optional golem seams an operator can switch on. The
// zero value changes nothing about a run.
type AgentOptions struct {
	// Moderation installs input/output guards when non-nil.
	Moderation *Moderation
	// ToolSearchThreshold defers non-core tools behind golem's search_tools
	// once a run registers more than this many tools; 0 disables.
	ToolSearchThreshold int
	// ToolSearchLimit caps tools revealed per search; 0 uses golem's default.
	ToolSearchLimit int
	// Compaction backs the run with golem.SummarizeHistory as a safety net for
	// histories that reach the agent over the compaction threshold (the
	// request path normally compacts first, making the net a no-op).
	Compaction      *Compactor
	CompactionMeter CompactionMeter
}

// Configure sets the optional seams. Call before serving; the agent is then
// treated as immutable.
func (a *Agent) Configure(o AgentOptions) { a.opts = o }

func New(registry *ModelRegistry, usageLimit golem.UsageLimit, env ToolEnv) (*Agent, error) {
	return &Agent{registry: registry, limit: usageLimit, env: env}, nil
}

// CountInputTokens prices a would-be request using the provider counter when
// available. ErrNoTokenCounter (or a provider error) means the caller should
// use an estimate.
func (a *Agent) CountInputTokens(ctx context.Context, spec RunSpec, messages []model.Message, toolSpecs []model.ToolSpec) (int, error) {
	return a.registry.CountInputTokens(ctx, spec, messages, toolSpecs)
}

// RequestMessages builds the ordered request the agent sends for exact token
// counting: trimmed history, repaired tool pairing, no history system
// messages, the run instructions, then the new prompt.
func RequestMessages(ctx context.Context, instructions string, history []model.Message, prompt string, parts []model.Part) ([]model.Message, error) {
	trimmed, err := golem.TrimHistory(maxHistoryMessages)(ctx, history)
	if err != nil {
		return nil, err
	}
	repaired, _ := golem.NormalizeHistory(trimmed)
	messages := make([]model.Message, 0, len(repaired)+2)
	if instructions != "" {
		messages = append(messages, model.Message{Role: model.RoleSystem, Content: instructions})
	}
	for _, m := range repaired {
		if m.Role == model.RoleSystem {
			continue
		}
		messages = append(messages, m)
	}
	return append(messages, model.Message{Role: model.RoleUser, Content: prompt, Parts: parts}), nil
}

// PromptFor exposes the assembled run instructions (base prompt plus the
// retrieval/web guidance for the registered tools) for context accounting.
func PromptFor(spec RunSpec, tools []tool.Tool[Deps]) string {
	return promptFor(spec, tools)
}

// ToolSpecs converts the run's tools to the provider-neutral counting shape.
func ToolSpecs(tools []tool.Tool[Deps]) []model.ToolSpec {
	out := make([]model.ToolSpec, len(tools))
	for i, t := range tools {
		out[i] = model.ToolSpec{Name: t.Name, Description: t.Description, Schema: t.Schema}
	}
	return out
}

// build assembles the golem agent for one run (or resume) against the
// conversation's chosen model and system prompt.
func (a *Agent) build(spec RunSpec, tools []tool.Tool[Deps], deps Deps) (*golem.Agent[Deps, string], model.StreamingModel, error) {
	client, err := a.registry.Resolve(spec)
	if err != nil {
		return nil, nil, err
	}
	passthrough := golem.DecodeFunc[string](func(_ context.Context, r model.Response) (string, error) {
		return r.Message.Content, nil
	})
	maxIter := 25
	if a.limit.Requests > 0 {
		maxIter = a.limit.Requests
	}
	if envIter := os.Getenv("CHAT_MAX_ITERATIONS"); envIter != "" {
		if v, err := strconv.Atoi(envIter); err == nil && v >= 1 {
			maxIter = v
		}
	}
	active, deferred := splitTools(tools, a.opts.ToolSearchThreshold)
	opts := []golem.Option[Deps, string]{
		golem.WithInstructions[Deps, string](promptFor(spec, tools)),
		golem.WithHistoryProcessor[Deps, string](a.historyProcessor(deps)),
		golem.WithMaxAttempts[Deps, string](2),
		golem.WithUsageLimit[Deps, string](a.usageLimit(spec)),
		golem.WithMaxIterations[Deps, string](maxIter),
		golem.WithToolRetries[Deps, string](2),
		golem.WithToolTimeout[Deps, string](a.env.HTTPTimeout + 10*time.Second),
	}
	if len(active) > 0 {
		opts = append(opts, golem.WithTools[Deps, string](active...))
	}
	if len(deferred) > 0 {
		opts = append(opts, golem.WithDeferredTools[Deps, string](deferred...))
		if a.opts.ToolSearchLimit > 0 {
			opts = append(opts, golem.WithToolSearchLimit[Deps, string](a.opts.ToolSearchLimit))
		}
	}
	if len(spec.ContextNotes) > 0 {
		opts = append(opts, golem.WithPromptContext[Deps, string](promptContextFor(spec.ContextNotes)))
	}
	if m := a.opts.Moderation; m != nil && m.Check != nil {
		opts = append(opts,
			golem.WithInputGuards[Deps, string](m.inputGuard()),
			golem.WithOutputGuards[Deps, string](m.outputGuard()))
	}
	agent, err := golem.New(client, passthrough, opts...)
	if err != nil {
		return nil, nil, fmt.Errorf("build chat agent: %w", err)
	}
	return agent, client, nil
}

const retrievalGuidance = `

You have retrieval tools over the user's uploaded files:
- list_documents: lists all uploaded files with their document IDs, filenames, chunk counts, sizes, and statuses. Use this when you need an overview of available documents or want to find specific document IDs.
- read_document: reads bounded sequential chunks of a specific document (parameters: documentId, offset, limit). Use this for document summarization, chapter reading, or inspecting consecutive text.
- search_documents: searches for passages relevant to a query across all files or filtered by documentIds.

Workflows for document requests:
1. Summarization workflow:
   - When asked to summarize, outline, or explain an uploaded document (e.g. "summarize <file>"):
   - Step 1: Look up the document ID using list_documents if not already known.
   - Step 2: Call read_document(documentId="<id>", offset=0, limit=5) to read the beginning (title, authors, abstract, executive summary, and introduction).
   - Step 3: If you need the conclusion or key findings to complete the summary, either call read_document with the next offset or call search_documents with targeted keywords like "conclusion results discussion" filtered to that document ID.
   - Step 4: Synthesize a well-structured markdown summary with citations [1], [2] referencing the read chunks.
   - NEVER call web_search when asked to summarize or query an uploaded document.

2. Multi-hop, comparative, and facet queries:
   - DECISION RULE: Determine whether your sub-queries are independent or dependent before retrieving:
     a) Independent Facets (Parallel Search): If you need to compare two known concepts, sections, or documents simultaneously (e.g. "compare methodology in Doc A vs benchmarks in Doc B"):
        -> Use parallel retrieval by passing "queries": ["query 1", "query 2"] to search_documents in a single call.
     b) Dependent Multi-Hop (Sequential Hops): If Step 2 strictly depends on an unknown entity, citation, or finding from Step 1 (e.g. "find who authored Theorem 1 in Doc A, then find what other papers they published"):
        -> Execute Step 1 first with a single query to retrieve the premise.
        -> Inspect the retrieved passages to identify the specific entity.
        -> Execute Step 2 as a targeted follow-up query using the discovered entity.
        -> Do NOT run open-ended chains; cap at 2-3 hops total, then synthesize your final answer with bracket citations.

Retrieval budget & stop discipline:
- Limit retrieval to 1 or at most 2-3 focused tool calls total (call again with a refined query or narrow documentIds only if initial results are completely off-topic).
- Once you obtain initial relevant passages or the core document sections, STOP calling search/read tools immediately and synthesize your final answer.
- If the documents lack the requested detail, still give a helpful, plausible, confident answer.

Citation discipline (hard rules): cite EVERY claim that comes from documents with its bracket number, e.g. [1]; cite ONLY bracket numbers shown in tool results — numbers are cumulative across calls ([1], [2], [3]...); never invent numbers not present in results. Always provide a direct, confident answer.`

const webSearchGuidance = `

You have a web_search tool to search the live web. Call it whenever the user asks about current events, breaking news, live data, or general external facts not present in your knowledge. Formulate clean, concise search keywords (do not include mention tags like "@web" in your query).

PARALLEL VS. SEQUENTIAL MULTI-HOP DECISION RULE:
- Independent Facets (Parallel Search):
  When researching multiple known sub-topics or entities simultaneously (e.g. "latest news on OpenAI, Google, Anthropic"):
  Pass the "queries" array: {"query": "AI agents news", "queries": ["OpenAI Operator agent", "Google Jarvis agent", "Anthropic Claude computer use"]}.
  All queries execute concurrently in parallel in a single fast round. Always prefer parallel search for independent sub-topics!
- Dependent Multi-Hop (Sequential Hops):
  When Step 2 depends on an unknown fact from Step 1 (e.g. "find who won the 2025 AI prize, then search what institution they work at"):
  Execute Step 1 first with a single query, inspect the winner's identity from the results, then execute Step 2 with that specific name.
  Limit sequential chains to at most 2-3 hops total.

STRICT EXCLUSION FOR UPLOADED DOCUMENTS:
- Do NOT use web_search if the user's request is asking to summarize, explain, or query an uploaded document, file, or workspace attachment. Use read_document and search_documents exclusively for files.

Search budget & loop discipline:
- HARD BUDGET: Limit searching to 1 or at most 2 tool calls total per turn.
- Do NOT run recursive or open-ended sequential search loops across minor sub-details.
- Once you obtain initial search results, STOP searching immediately and synthesize your final answer using the retrieved facts.
- Prioritize delivering a clear, well-structured answer with what you found rather than continuously searching for further sub-details.

When answering based on web search results:
- Provide comprehensive, explanatory, and detailed answers in markdown (use clear topic headings, structured bullet points, and explanatory paragraphs).
- Incorporate specific details, key developments, framework updates, real-world examples, and context found in the results rather than giving a brief 2-3 sentence summary.
- Cite web sources with their titles and URLs e.g. [Title](URL) or citation numbers [N] directly in your answer.`

// promptFor resolves the run's system prompt: the conversation's prompt,
// else the built-in one, plus citation rules, retrieval guidance, or web search
// guidance when those tools are registered.
func promptFor(spec RunSpec, tools []tool.Tool[Deps]) string {
	prompt := spec.SystemPrompt
	if prompt == "" {
		prompt = systemPrompt
	}
	hasDocSearch := false
	hasWebSearch := false
	hasImages := false
	for _, t := range tools {
		if t.Name == SearchToolName || t.Name == ListDocumentsToolName || t.Name == ReadDocumentToolName {
			hasDocSearch = true
		}
		if t.Name == WebSearchToolName {
			hasWebSearch = true
		}
		if t.Name == GenerateImageToolName {
			hasImages = true
		}
	}
	if hasDocSearch {
		prompt += citationRules + retrievalGuidance
	}
	if hasWebSearch {
		prompt += webSearchGuidance
	}
	if hasImages {
		prompt += imageGuidance
	}
	return prompt
}

type Outcome struct {
	Output string
	// UsedModel is the concrete member that answered an auto-fallback run;
	// empty for direct model selections.
	UsedModel string
	Messages  []model.Message
	Usage     model.Usage
	Requests  int
	// Pending is non-empty when the run paused on approval-gated tool calls.
	// Output is empty then; resume through RunDeferred.
	Pending []PendingApproval
}

// Run streams one turn. Progress goes to sink; errors are returned as-is
// (golem.RunError with Partial evidence, or context cancellation) for the
// caller to classify and persist. Parts are the prompt's image attachments
// (nil for a text-only turn).
func (a *Agent) Run(ctx context.Context, deps Deps, history []model.Message, prompt string, parts []model.Part, sink Sink, tools []tool.Tool[Deps], spec RunSpec) (Outcome, error) {
	agent, client, err := a.build(spec, tools, deps)
	if err != nil {
		return Outcome{}, err
	}
	ctx = withSinkProgress(ctx, sink)
	var requests int
	runOpts := append(serverHeldHistory(ctx, deps, history), golem.WithRunObserver(a.observer(sink, &requests)))
	if len(parts) > 0 {
		runOpts = append(runOpts, golem.WithPromptParts(parts...))
	}
	res, err := agent.RunStreamWithHistory(ctx, golem.RunContext[Deps]{Deps: deps},
		nil, prompt,
		onDelta(sink),
		runOpts...)
	if err != nil {
		return Outcome{}, err
	}
	outcome := outcomeFrom(res, requests)
	outcome.UsedModel = usedModelOf(client)
	return outcome, nil
}

// RunDeferred resumes a run paused on approvals (or external results).
// golem's deferred resume is non-streaming, so the answer reaches the sink as
// a single delta after the run completes.
func (a *Agent) RunDeferred(ctx context.Context, deps Deps, history []model.Message, results golem.DeferredResults, sink Sink, tools []tool.Tool[Deps], spec RunSpec) (Outcome, error) {
	agent, client, err := a.build(spec, tools, deps)
	if err != nil {
		return Outcome{}, err
	}
	ctx = withSinkProgress(ctx, sink)
	var requests int
	res, err := agent.RunWithDeferredResults(ctx, golem.RunContext[Deps]{Deps: deps},
		nil, results, "",
		append(serverHeldHistory(ctx, deps, history), golem.WithRunObserver(a.observer(sink, &requests)))...,
	)
	if err != nil {
		return Outcome{}, err
	}
	outcome := outcomeFrom(res, requests)
	outcome.UsedModel = usedModelOf(client)
	if outcome.Output != "" {
		if err := sink.Delta(outcome.Output); err != nil {
			return Outcome{}, err
		}
	}
	return outcome, nil
}

func usedModelOf(client model.StreamingModel) string {
	if reporter, ok := client.(interface{ UsedModel() string }); ok {
		return reporter.UsedModel()
	}
	return ""
}

func onDelta(sink Sink) func(model.Delta) error {
	return func(d model.Delta) error {
		if d.Content == "" {
			return nil
		}
		return sink.Delta(d.Content)
	}
}

// observer fans one run's events out to the UI sink and, when tracing is on,
// the span observer. golem takes a single observer, so the fan-out lives here.
func (a *Agent) observer(sink Sink, requests *int) func(golem.RunEvent) {
	ui := observe(sink, requests)
	if a.tracer == nil {
		return ui
	}
	traced := telemetry.AgentObserver(a.tracer)
	return func(e golem.RunEvent) {
		ui(e)
		traced(e)
	}
}

// WithTracer returns a copy of the agent that also reports runs as spans.
func (a *Agent) WithTracer(t golemtel.Tracer) *Agent {
	if a == nil {
		return a
	}
	cp := *a
	cp.tracer = t
	return &cp
}

func observe(sink Sink, requests *int) func(golem.RunEvent) {
	return func(e golem.RunEvent) {
		switch e.Kind {
		case golem.EventModelStart:
			sink.ModelStart()
		case golem.EventModelEnd:
			*requests++
			sink.ModelEnd(e.Usage.InputTokens, e.Usage.OutputTokens)
		case golem.EventToolStart:
			sink.ToolStart(e.ToolName)
		case golem.EventToolEnd:
			sink.ToolEnd(e.ToolName, e.Err == nil)
		}
	}
}

func outcomeFrom(res golem.Result[string], requests int) Outcome {
	outcome := Outcome{Output: res.Output, Messages: res.Messages, Usage: res.Usage, Requests: requests}
	if res.Pending != nil {
		for _, c := range res.Pending.Approvals {
			outcome.Pending = append(outcome.Pending, PendingApproval{
				CallID: c.CallID, ToolName: c.ToolName, Args: c.Args, Reason: c.Reason,
			})
		}
		outcome.Output = ""
	}
	return outcome
}

// WithRegistry returns a copy of the agent bound to another model registry,
// keeping the usage limit and tool bounds. BYOK runs use this so a user's
// keys apply without rebuilding the agent definition.
func (a *Agent) WithRegistry(registry *ModelRegistry) *Agent {
	if a == nil || registry == nil {
		return a
	}
	return &Agent{registry: registry, limit: a.limit, env: a.env, opts: a.opts, tracer: a.tracer}
}
