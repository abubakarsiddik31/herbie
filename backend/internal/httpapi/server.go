package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth/oauth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/cost"
	"github.com/abubakarsiddik31/golem-chatbot/internal/health"
	"github.com/abubakarsiddik31/golem-chatbot/internal/mailer"
	"github.com/abubakarsiddik31/golem-chatbot/internal/rag"
	"github.com/abubakarsiddik31/golem-chatbot/internal/ratelimit"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/telemetry"
	"github.com/abubakarsiddik31/golem-chatbot/internal/vault"
	"github.com/abubakarsiddik31/golem-chatbot/internal/voice"
	"github.com/abubakarsiddik31/golem-chatbot/internal/websearch"
	"github.com/abubakarsiddik31/golem/model"
)

// ServerDeps carries the wired collaborators. Stores are narrow interfaces
// (chat.go) so handler tests run offline; *storage.* types satisfy them.
type ServerDeps struct {
	Cfg    config.Config
	Log    *slog.Logger
	Auth   *auth.Service
	Tokens *auth.TokenMaker
	// Mailer delivers verification and password-reset links. Nil drops them.
	Mailer mailer.Mailer
	// OAuth lists the configured social-login providers in display
	// order. Empty = password auth only; the login UI hides the
	// provider buttons.
	OAuth  []*oauth.Provider
	Vault  *vault.Vault
	Audits storage.AuditStore
	// APIKeys backs the public-API key management endpoints and /v1 auth;
	// nil = /v1 answers 503 and management answers 501.
	APIKeys  APIKeyStore
	Shares   ShareStore
	Profiles ProfileStore
	Users    UserAdminStore
	Memories MemoryStore
	Convos   ConvoStore
	Prompts  PromptStore
	// Skills is the skills library; nil = skills are off (API answers 503, no
	// injection, no save_skill tool).
	Skills           SkillStore
	Msgs             MsgStore
	Feedback         FeedbackStore
	MessageSearch    MessageSearchStore
	UserProviderKeys ProviderKeyStore
	ModelCatalog     ModelCatalogStore
	Titles           TitleGenerator
	MemoryCapture    MemoryExtractor
	Usage            UsageStore
	// Budgets and Spend enforce per-user caps and suspension; nil Budgets
	// leaves runs unrestricted (offline unit servers).
	Budgets BudgetStore
	Spend   SpendStore
	// Now overrides the clock the budget windows use (tests).
	Now         func() time.Time
	Tools       ToolStore
	Pending     PendingStore
	Bots        BotStore
	BotMemories BotMemoryStore
	BotFiles    BotFileStore
	BotRuns     BotRunStore
	BotRoutines BotRoutineStore
	// BotWork is the bots' open work list and follow-ups; nil = off (API
	// answers 501, no injection, no work-list tools, no follow-up firing).
	BotWork BotWorkStore
	// Research is the deep-research run queue; nil = feature off (API reports
	// unavailable, the chat tool is not registered).
	Research ResearchStore
	// BotNotifications is the run inbox; UserLookup resolves the owner's
	// email for notification mail; NotifyHTTP overrides the webhook client
	// (tests). All optional: nil disables that channel.
	BotNotifications BotNotificationStore
	UserLookup       UserLookup
	NotifyHTTP       *http.Client
	Agent            *chat.Agent
	Rates            cost.Table
	// ModelKeys are the environment provider keys, the bootstrap fallback
	// beneath admin-managed ProviderSettings.
	ModelKeys        chat.ProviderKeys
	ProviderSettings ProviderSettingsStore
	AppSettings      AppSettingsStore
	// RagSearch retrieves document chunks and returns the query
	// embedding's exact usage for metering. Nil = RAG disabled: no
	// search tool is registered and the documents API answers 503.
	RagSearch RagSearchFunc
	// WebSearch provides public web retrieval. Nil = web search disabled:
	// the web_search tool is not registered.
	WebSearch websearch.Searcher
	// STT and TTS are the speech providers. Nil = that half of voice is
	// unavailable: /api/voice/config reports it and the endpoints answer 503.
	STT voice.Transcriber
	TTS voice.Synthesizer
	// Compactor summarizes hot histories into the run instructions.
	// Nil = compaction disabled: history passes through verbatim.
	Compactor *chat.Compactor
	// The retrieval stack's collaborators for the documents API. All nil
	// when RAG is disabled.
	RAG  RagRunner
	Docs DocStore
	// IngestWake nudges the ingestion worker after an upload or retry. Optional.
	IngestWake func()
	Projects   ProjectStore
	Workflows  WorkflowStore
	MCPServers MCPServerStore
	Vectors    rag.VectorStore
	Objects    storage.ObjectStore
	// Images is the generated-image gallery. Nil = image generation is off
	// (the tools are not registered and the gallery API answers empty/503).
	// It also needs Objects to hold the bytes.
	Images ImageStore
	// ConnectorItems, ConnectorDigests, SlackLinks and ConnectorThreads back
	// the connectors feature; nil disables imports, digests and the Slack
	// assistant channel respectively (the connector tools still work).
	ConnectorItems   ConnectorItemStore
	ConnectorDigests ConnectorDigestStore
	SlackLinks       SlackLinkStore
	ConnectorThreads ConnectorThreadStore
	// ImageHTTP overrides the image providers' HTTP client (tests).
	ImageHTTP *http.Client
	// Audio keeps recorded voice messages. Nil = voice messages are off; it
	// needs Objects for the bytes and STT for the transcript.
	Audio AudioStore
	// Account handles data export and account deletion. Nil = feature off.
	Account AccountStore
	// Ready serves /readyz. Nil reports ready with no checks.
	Ready *health.Checker
	// Metrics records operational metrics; nil disables them. /metrics is
	// served only when Cfg.MetricsEnabled is also set.
	Metrics *telemetry.Metrics
	// Tracing records HTTP server spans; nil or disabled records nothing.
	Tracing *telemetry.Tracing
	// SemanticEmbedder reranks message-search hits by embedding similarity.
	// Nil = semantic search is reported unavailable and FTS is used.
	SemanticEmbedder MessageEmbedder
}

// PromptStore bridges the saved-prompt library to storage.
type PromptStore interface {
	Create(ctx context.Context, userID, title, body string, limit int) (storage.SavedPrompt, error)
	List(ctx context.Context, userID string) ([]storage.SavedPrompt, error)
	Update(ctx context.Context, id, userID string, title, body *string) (storage.SavedPrompt, error)
	Delete(ctx context.Context, id, userID string) error
}

var _ PromptStore = (*storage.SavedPrompts)(nil)

type MCPServerStore interface {
	Create(ctx context.Context, item storage.MCPServer) (storage.MCPServer, error)
	List(ctx context.Context, userID string) ([]storage.MCPServer, error)
	ListEnabled(ctx context.Context, userID string) ([]storage.MCPServer, error)
	ByID(ctx context.Context, id, userID string) (storage.MCPServer, error)
	ByApp(ctx context.Context, appID, userID string) (storage.MCPServer, error)
	UnlinkApp(ctx context.Context, appID, userID string) error
	Update(ctx context.Context, item storage.MCPServer) (storage.MCPServer, error)
	Delete(ctx context.Context, id, userID string) error
}

// RagSearchFunc is rag.Service.Search narrowed to what the chat path
// needs (the score rows plus the query-embedding and rerank usage).
// docIDs empty = all user documents; otherwise restricted to those IDs.
type RagSearchFunc func(ctx context.Context, userID, query string, k int, docIDs []string) ([]rag.Scored, rag.UsageReport, error)

type Server struct {
	deps    ServerDeps
	metrics *telemetry.Metrics
	mux     *http.ServeMux
	// auditSpecs records every route registered through privileged, so tests
	// can pin the audited surface.
	auditSpecs map[string]auditSpec
	// runner drains the bot run queue once StartBotRunner boots it; nil
	// until then, so the cancel/wake/resume plumbing is a no-op. It is an
	// atomic pointer because StartBotRunner writes it once at boot while
	// HTTP handlers (task enqueue, cancel, approvals) read it from request
	// goroutines — set-once, never cleared.
	runner atomic.Pointer[botRunner]
	// research is the deep-research queue worker (set once by
	// StartResearchRunner).
	research atomic.Pointer[researchRunner]
	// botAgent is the Agent narrowed to the run surface the background
	// runner calls; defaulted to deps.Agent and swapped by runner tests.
	botAgent botAgentAPI
	// runs is the in-process per-conversation run registry: at most one run
	// (send, approvals resume, or bot execute) per conversation at a time.
	// Single-instance deployment assumption — the process is the only writer
	// to these conversations.
	runs sync.Map // conversation ID -> struct{}
	// authLimiter throttles unauthenticated credential endpoints (per
	// process; nil in unit servers that build Server directly).
	authLimiter *ratelimit.Limiter
	// apiAuthIPLimiter bounds unauthenticated API-key guessing per IP.
	apiAuthIPLimiter *ratelimit.Limiter
	// webhookLimiter throttles the public routine-webhook endpoint: one
	// bucket per client IP and one per verified routine token.
	webhookIPLimiter    *ratelimit.Limiter
	webhookTokenLimiter *ratelimit.Limiter
	// wfWebhookIPLimiter/wfWebhookSlugLimiter throttle the public workflow
	// webhook endpoint: one bucket per client IP (charged before the slug
	// lookup) and one per verified workflow.
	wfWebhookIPLimiter   *ratelimit.Limiter
	wfWebhookSlugLimiter *ratelimit.Limiter
	trustedProxies       []netip.Prefix
	// bud holds the in-process budget reservations and suspension cache;
	// like runs, it assumes a single server instance.
	bud budgetRuntime
	// workflowModels overrides how workflow LLM nodes resolve a model
	// (tests); nil resolves through the chat model registry.
	workflowModels func(modelName string) (model.StreamingModel, error)
	// cp holds the admin-managed runtime overrides (provider keys, default
	// quotas) layered over the environment config.
	cp controlPlane
}

// NewServer builds the root handler, CORS outermost. Auth endpoints are
// public on the main mux; everything mounted on the authed submux sits
// behind the bearer-token middleware. Later tasks add routes to authed.
func NewServer(deps ServerDeps) http.Handler {
	_, h := newServer(deps)
	return h
}

// NewServerWithRunner is NewServer for callers that also drive the
// background bot runner and need the *Server (StartBotRunner).
func NewServerWithRunner(deps ServerDeps) (*Server, http.Handler) {
	return newServer(deps)
}

func newServer(deps ServerDeps) (*Server, http.Handler) {
	s := &Server{deps: deps, metrics: deps.Metrics, mux: http.NewServeMux(), botAgent: deps.Agent}
	s.reloadControlPlane(context.Background())
	if deps.Audits != nil {
		s.deps.Audits = auditRecorder{AuditStore: deps.Audits, log: deps.Log, metrics: s.metrics}
	}
	if s.metrics != nil && deps.Usage != nil {
		s.deps.Usage = meteredUsage{UsageStore: deps.Usage, metrics: s.metrics}
	}
	s.authLimiter = ratelimit.New(deps.Cfg.AuthRateLimitMax, deps.Cfg.AuthRateLimitWindow)
	s.apiAuthIPLimiter = ratelimit.New(apiKeyAuthIPMax, apiKeyAuthWindow)
	s.webhookIPLimiter = ratelimit.New(routineWebhookIPMax, routineWebhookWindow)
	s.webhookTokenLimiter = ratelimit.New(routineWebhookTokenMax, routineWebhookWindow)
	s.wfWebhookIPLimiter = ratelimit.New(wfWebhookIPMax, wfWebhookWindow)
	s.wfWebhookSlugLimiter = ratelimit.New(wfWebhookSlugMax, wfWebhookWindow)
	for _, raw := range deps.Cfg.TrustedProxies {
		prefix, err := netip.ParsePrefix(raw)
		if err != nil {
			deps.Log.Warn("ignoring invalid TRUSTED_PROXIES entry", "value", raw, "err", err)
			continue
		}
		s.trustedProxies = append(s.trustedProxies, prefix)
	}
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	s.mux.HandleFunc("GET /readyz", s.handleReadyz)
	s.mountMetrics()

	// Public (unauthenticated) auth endpoints.
	s.mux.HandleFunc("POST /api/auth/register", s.handleRegister)
	s.mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/auth/refresh", s.handleRefresh)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	s.mux.HandleFunc("POST /api/auth/forgot-password", s.handleForgotPassword)
	s.privileged(s.mux, "POST /api/auth/reset-password", auditSpec{CallerType: "security", Tool: "password", Action: "reset", SuccessOnly: true}, http.HandlerFunc(s.handleResetPassword))
	s.mux.HandleFunc("POST /api/auth/verify-email", s.handleVerifyEmail)
	s.mux.HandleFunc("POST /api/auth/verify-email/resend", s.handleResendVerification)
	s.mux.HandleFunc("GET /api/auth/providers", s.handleOAuthProviders)
	s.mux.HandleFunc("GET /api/auth/oauth/{provider}", s.handleOAuthStart)
	s.mux.HandleFunc("GET /api/auth/oauth/{provider}/callback", s.handleOAuthCallback)
	s.mux.HandleFunc("POST /api/auth/oauth/consume", s.handleOAuthConsume)
	s.mux.HandleFunc("GET /api/shared/{token}", s.handleGetShared)
	s.mux.HandleFunc("POST /api/webhooks/{slug}", s.handlePublicWebhook)
	s.mux.HandleFunc("GET /api/webhooks/{slug}", s.handlePublicWebhook)
	s.mux.HandleFunc("GET /api/tool-oauth/{provider}/callback", s.handleToolOAuthCallback)
	s.mux.HandleFunc("POST /api/connectors/slack/events", s.handleSlackEvents)
	s.mux.HandleFunc("POST /api/routine-webhooks/{token}", s.handleRoutineWebhook)

	// Authenticated API: more specific patterns above win over this
	// catch-all, so /api/auth/* stays public while the rest of /api/
	// requires a valid bearer token.
	authed := http.NewServeMux()
	authed.HandleFunc("GET /api/me", s.handleMe)
	authed.HandleFunc("GET /api/account/sessions", s.handleListSessions)
	s.privileged(authed, "DELETE /api/account/sessions", auditSpec{CallerType: "security", Tool: "sessions", Action: "revoke_all"}, http.HandlerFunc(s.handleRevokeAllSessions))
	s.privileged(authed, "DELETE /api/account/sessions/{id}", auditSpec{CallerType: "security", Tool: "sessions", Action: "revoke", PathValues: []string{"id"}}, http.HandlerFunc(s.handleRevokeSession))
	s.privileged(authed, "GET /api/account/export", auditSpec{CallerType: "account", Tool: "account", Action: "export"}, http.HandlerFunc(s.handleExportAccount))
	s.privileged(authed, "POST /api/account/delete", auditSpec{CallerType: "account", Tool: "account", Action: "delete", ActorRemoved: true}, http.HandlerFunc(s.handleDeleteAccount))
	authed.HandleFunc("GET /api/api-keys", s.handleListAPIKeys)
	s.privileged(authed, "POST /api/api-keys", auditSpec{CallerType: "security", Tool: "api_key", Action: "create", BodyFields: true, ResultID: true}, http.HandlerFunc(s.handleCreateAPIKey))
	s.privileged(authed, "DELETE /api/api-keys/{id}", auditSpec{CallerType: "security", Tool: "api_key", Action: "revoke", PathValues: []string{"id"}}, http.HandlerFunc(s.handleRevokeAPIKey))
	authed.HandleFunc("GET /api/profile", s.handleGetProfile)
	authed.HandleFunc("PATCH /api/profile", s.handlePatchProfile)
	authed.HandleFunc("GET /api/memories", s.handleListMemories)
	authed.HandleFunc("POST /api/memories", s.handleCreateMemory)
	authed.HandleFunc("PATCH /api/memories/{id}", s.handleUpdateMemory)
	authed.HandleFunc("GET /api/memories/export", s.handleExportMemories)
	authed.HandleFunc("POST /api/memories/import", s.handleImportMemories)
	authed.HandleFunc("DELETE /api/memories/{id}", s.handleDeleteMemory)
	authed.HandleFunc("DELETE /api/memories", s.handleClearMemories)
	authed.HandleFunc("GET /api/models", s.handleListModels)
	authed.HandleFunc("GET /api/provider-keys", s.handleListProviderKeys)
	authed.HandleFunc("PUT /api/provider-keys/{provider}", s.handleSetProviderKey)
	authed.HandleFunc("DELETE /api/provider-keys/{provider}", s.handleDeleteProviderKey)
	authed.HandleFunc("POST /api/provider-keys/{provider}/test", s.handleTestProviderKey)
	authed.HandleFunc("GET /api/search/messages", s.handleSearchMessages)
	authed.HandleFunc("GET /api/conversations", s.handleListConversations)
	authed.HandleFunc("POST /api/conversations", s.handleCreateConversation)
	authed.HandleFunc("POST /api/conversations/import", s.handleImportConversations)
	authed.HandleFunc("POST /api/shared/{token}/fork", s.handleForkShared)
	authed.HandleFunc("GET /api/conversations/{id}", s.handleGetConversation)
	authed.HandleFunc("PATCH /api/conversations/{id}", s.handlePatchConversation)
	authed.HandleFunc("DELETE /api/conversations/{id}", s.handleDeleteConversation)
	authed.HandleFunc("POST /api/conversations/{id}/attachments", s.handleUploadAttachment)
	authed.HandleFunc("GET /api/conversations/{id}/attachments", s.handleListAttachments)
	authed.HandleFunc("PUT /api/conversations/{id}/pin", s.handlePinConversation)
	authed.HandleFunc("PUT /api/conversations/{id}/archive", s.handleArchiveConversation)
	authed.HandleFunc("GET /api/conversations/{id}/shares", s.handleShareState)
	s.privileged(authed, "POST /api/conversations/{id}/shares", auditSpec{CallerType: "share", Tool: "conversation_share", Action: "create", PathValues: []string{"id"}}, http.HandlerFunc(s.handleShareConversation))
	s.privileged(authed, "DELETE /api/conversations/{id}/shares", auditSpec{CallerType: "share", Tool: "conversation_share", Action: "revoke", PathValues: []string{"id"}}, http.HandlerFunc(s.handleUnshareConversation))
	authed.HandleFunc("POST /api/conversations/{id}/messages", s.handleSendMessage)
	authed.HandleFunc("GET /api/conversations/{id}/run", s.handleRunStatus)
	authed.HandleFunc("POST /api/conversations/{id}/continue", s.handleContinue)
	authed.HandleFunc("POST /api/conversations/{id}/compare", s.handleCompare)
	authed.HandleFunc("POST /api/conversations/{id}/messages/{messageId}/edit", s.handleEditMessage)
	authed.HandleFunc("POST /api/conversations/{id}/messages/{messageId}/activate", s.handleActivateMessage)
	authed.HandleFunc("DELETE /api/conversations/{id}/messages/{messageId}", s.handleDeleteMessage)
	authed.HandleFunc("PUT /api/conversations/{id}/messages/{messageId}/feedback", s.handleSetFeedback)
	authed.HandleFunc("DELETE /api/conversations/{id}/messages/{messageId}/feedback", s.handleClearFeedback)
	authed.HandleFunc("POST /api/conversations/{id}/fork", s.handleForkConversation)
	authed.HandleFunc("POST /api/conversations/{id}/regenerate", s.handleRegenerate)
	authed.HandleFunc("POST /api/conversations/{id}/approvals", s.handleApprovals)
	authed.HandleFunc("GET /api/conversations/{id}/summary", s.handleGetSummary)
	authed.HandleFunc("PUT /api/conversations/{id}/summary", s.handlePutSummary)
	authed.HandleFunc("DELETE /api/conversations/{id}/summary", s.handleClearSummary)
	authed.HandleFunc("POST /api/conversations/{id}/compact", s.handleCompactNow)
	authed.HandleFunc("GET /api/prompts", s.handleListSavedPrompts)
	authed.HandleFunc("POST /api/prompts", s.handleCreateSavedPrompt)
	authed.HandleFunc("PATCH /api/prompts/{id}", s.handlePatchSavedPrompt)
	authed.HandleFunc("DELETE /api/prompts/{id}", s.handleDeleteSavedPrompt)
	authed.HandleFunc("GET /api/skills", s.handleListSkills)
	authed.HandleFunc("POST /api/skills", s.handleCreateSkill)
	authed.HandleFunc("PATCH /api/skills/{id}", s.handlePatchSkill)
	authed.HandleFunc("DELETE /api/skills/{id}", s.handleDeleteSkill)
	authed.HandleFunc("GET /api/tools", s.handleListTools)
	s.privileged(authed, "POST /api/tools", auditSpec{CallerType: "vault", Tool: "user_tool", Action: "create", BodyFields: true, ResultID: true}, http.HandlerFunc(s.handleCreateTool))
	s.privileged(authed, "PATCH /api/tools/{id}", auditSpec{CallerType: "vault", Tool: "user_tool", Action: "update", PathValues: []string{"id"}, BodyFields: true}, http.HandlerFunc(s.handlePatchTool))
	s.privileged(authed, "DELETE /api/tools/{id}", auditSpec{CallerType: "vault", Tool: "user_tool", Action: "delete", PathValues: []string{"id"}}, http.HandlerFunc(s.handleDeleteTool))
	authed.HandleFunc("GET /api/voice/config", s.handleVoiceConfig)
	authed.HandleFunc("POST /api/voice/transcribe", s.handleVoiceTranscribe)
	authed.HandleFunc("POST /api/voice/speech", s.handleVoiceSpeech)
	authed.HandleFunc("POST /api/audio", s.handleUploadAudio)
	authed.HandleFunc("GET /api/audio/{id}/content", s.handleAudioContent)
	authed.HandleFunc("DELETE /api/audio/{id}", s.handleDeleteAudio)
	authed.HandleFunc("GET /api/images/config", s.handleImageConfig)
	authed.HandleFunc("GET /api/images", s.handleListImages)
	authed.HandleFunc("POST /api/images/generate", s.handleGenerateImage)
	authed.HandleFunc("GET /api/images/{id}/content", s.handleImageContent)
	authed.HandleFunc("DELETE /api/images/{id}", s.handleDeleteImage)
	authed.HandleFunc("GET /api/usage/summary", s.handleUsageSummary)
	authed.HandleFunc("GET /api/usage/budget", s.handleUsageBudget)
	authed.HandleFunc("POST /api/documents", s.handleUploadDocument)
	authed.HandleFunc("GET /api/documents", s.handleListDocuments)
	authed.HandleFunc("POST /api/documents/{id}/retry", s.handleRetryDocument)
	authed.HandleFunc("GET /api/documents/{id}/content", s.handleGetDocumentContent)
	authed.HandleFunc("GET /api/documents/{id}/pages/{page}", s.handleGetDocumentPage)
	authed.HandleFunc("DELETE /api/documents/{id}", s.handleDeleteDocument)
	authed.HandleFunc("POST /api/extract-text", s.handleExtractText)
	authed.HandleFunc("GET /api/projects", s.handleListProjects)
	authed.HandleFunc("POST /api/projects", s.handleCreateProject)
	authed.HandleFunc("GET /api/projects/{id}", s.handleGetProject)
	authed.HandleFunc("PATCH /api/projects/{id}", s.handlePatchProject)
	authed.HandleFunc("DELETE /api/projects/{id}", s.handleDeleteProject)
	authed.HandleFunc("POST /api/projects/{id}/files", s.handleUploadProjectFile)
	authed.HandleFunc("GET /api/projects/{id}/files", s.handleListProjectFiles)
	authed.HandleFunc("POST /api/projects/{id}/conversations", s.handleCreateProjectConversation)
	authed.HandleFunc("GET /api/projects/{id}/conversations", s.handleListProjectConversations)
	authed.HandleFunc("GET /api/workflows", s.handleListWorkflows)
	authed.HandleFunc("POST /api/workflows", s.handleCreateWorkflow)
	authed.HandleFunc("GET /api/workflows/{id}", s.handleGetWorkflow)
	authed.HandleFunc("PATCH /api/workflows/{id}", s.handlePatchWorkflow)
	authed.HandleFunc("DELETE /api/workflows/{id}", s.handleDeleteWorkflow)
	authed.HandleFunc("POST /api/workflows/{id}/run", s.handleRunWorkflow)
	authed.HandleFunc("GET /api/workflows/{id}/runs", s.handleListWorkflowRuns)
	authed.HandleFunc("GET /api/workflows/{id}/runs/{runId}", s.handleGetWorkflowRun)
	authed.HandleFunc("POST /api/workflows/{id}/runs/{runId}/replay", s.handleReplayWorkflowRun)
	authed.HandleFunc("GET /api/workflows/{id}/versions", s.handleListWorkflowVersions)
	authed.HandleFunc("GET /api/workflows/{id}/versions/{version}", s.handleGetWorkflowVersion)
	authed.HandleFunc("POST /api/workflows/{id}/rollback", s.handleRollbackWorkflow)
	authed.HandleFunc("POST /api/workflows/{id}/webhook/regenerate", s.handleRegenerateWorkflowWebhook)
	authed.HandleFunc("GET /api/workflow-credentials", s.handleListWorkflowCredentials)
	s.privileged(authed, "POST /api/workflow-credentials", auditSpec{CallerType: "vault", Tool: "workflow_credential", Action: "create", BodyFields: true, ResultID: true}, http.HandlerFunc(s.handleCreateWorkflowCredential))
	s.privileged(authed, "DELETE /api/workflow-credentials/{id}", auditSpec{CallerType: "vault", Tool: "workflow_credential", Action: "delete", PathValues: []string{"id"}}, http.HandlerFunc(s.handleDeleteWorkflowCredential))
	authed.HandleFunc("GET /api/tool-oauth/providers", s.handleToolOAuthProviders)
	authed.HandleFunc("GET /api/tool-oauth/{provider}/start", s.handleToolOAuthStart)
	s.privileged(authed, "POST /api/tool-oauth/{provider}/config", auditSpec{CallerType: "vault", Tool: "tool_oauth_config", Action: "configure", PathValues: []string{"provider"}, BodyFields: true}, http.HandlerFunc(s.handleConfigureToolOAuth))
	authed.HandleFunc("POST /api/tool-oauth/{provider}/disconnect", s.handleToolOAuthDisconnect)
	authed.HandleFunc("GET /api/tool-audit-logs", s.handleListToolAuditLogs)
	authed.HandleFunc("GET /api/connectors", s.handleListConnectors)
	authed.HandleFunc("GET /api/connectors/drive/files", s.handleDriveFiles)
	authed.HandleFunc("POST /api/connectors/drive/import", s.handleDriveImport)
	authed.HandleFunc("GET /api/connectors/gmail/messages", s.handleGmailMessages)
	authed.HandleFunc("POST /api/connectors/gmail/import", s.handleGmailImport)
	authed.HandleFunc("GET /api/connectors/slack", s.handleSlackState)
	authed.HandleFunc("DELETE /api/connectors/slack", s.handleSlackUnlink)
	authed.HandleFunc("GET /api/connectors/digest", s.handleGetDigest)
	authed.HandleFunc("PUT /api/connectors/digest", s.handlePutDigest)
	authed.HandleFunc("DELETE /api/connectors/digest", s.handleDeleteDigest)
	authed.HandleFunc("POST /api/connectors/digest/run", s.handleRunDigest)
	authed.HandleFunc("GET /api/bot-templates", s.handleListBotTemplates)
	authed.HandleFunc("POST /api/bot-templates/{id}/instantiate", s.handleInstantiateBotTemplate)
	authed.HandleFunc("GET /api/workflow-templates", s.handleListWorkflowTemplates)
	authed.HandleFunc("POST /api/workflow-templates/{id}/instantiate", s.handleInstantiateWorkflowTemplate)
	authed.HandleFunc("GET /api/bots", s.handleListBots)
	authed.HandleFunc("POST /api/bots", s.handleCreateBot)
	authed.HandleFunc("GET /api/bots/{id}", s.handleGetBot)
	authed.HandleFunc("PATCH /api/bots/{id}", s.handleUpdateBot)
	authed.HandleFunc("DELETE /api/bots/{id}", s.handleDeleteBot)
	authed.HandleFunc("POST /api/bots/{id}/conversations", s.handleCreateBotConversation)
	authed.HandleFunc("GET /api/bots/{id}/files", s.handleListBotFiles)
	authed.HandleFunc("GET /api/bots/{id}/memories", s.handleListBotMemories)
	authed.HandleFunc("POST /api/bots/{id}/memories", s.handleCreateBotMemory)
	authed.HandleFunc("GET /api/bots/{id}/memories/download", s.handleDownloadBotMemory)
	authed.HandleFunc("PATCH /api/bots/{id}/memories/{memoryId}", s.handleUpdateBotMemory)
	authed.HandleFunc("DELETE /api/bots/{id}/memories/{memoryId}", s.handleDeleteBotMemory)
	authed.HandleFunc("POST /api/bots/{id}/tasks", s.handleCreateBotTask)
	authed.HandleFunc("GET /api/bots/{id}/worklist", s.handleGetWorklist)
	authed.HandleFunc("POST /api/bots/{id}/worklist", s.handleAddWorkItem)
	authed.HandleFunc("PATCH /api/bots/{id}/worklist/{itemId}", s.handleUpdateWorkItem)
	authed.HandleFunc("DELETE /api/bots/{id}/worklist/{itemId}", s.handleDeleteWorkItem)
	authed.HandleFunc("DELETE /api/bots/{id}/followups/{followupId}", s.handleCancelFollowup)
	authed.HandleFunc("GET /api/bots/{id}/routines", s.handleListRoutines)
	authed.HandleFunc("POST /api/bots/{id}/routines", s.handleCreateRoutine)
	authed.HandleFunc("PATCH /api/bots/routines/{id}", s.handleUpdateRoutine)
	authed.HandleFunc("DELETE /api/bots/routines/{id}", s.handleDeleteRoutine)
	authed.HandleFunc("POST /api/bots/routines/{id}/run", s.handleRunRoutineNow)
	authed.HandleFunc("POST /api/bots/routines/{id}/webhook/regenerate", s.handleRegenerateRoutineWebhook)
	authed.HandleFunc("GET /api/bot-notifications", s.handleListBotNotifications)
	authed.HandleFunc("POST /api/bot-notifications/read", s.handleReadBotNotifications)
	authed.HandleFunc("GET /api/bots/{id}/runs", s.handleListBotRuns)
	authed.HandleFunc("GET /api/bot-runs/{id}", s.handleGetBotRun)
	authed.HandleFunc("POST /api/bot-runs/{id}/cancel", s.handleCancelBotRun)
	authed.HandleFunc("POST /api/bot-runs/{id}/approvals", s.handleBotRunApprovals)
	authed.HandleFunc("GET /api/research/config", s.handleResearchConfig)
	authed.HandleFunc("POST /api/research", s.handleStartResearch)
	authed.HandleFunc("GET /api/research", s.handleListResearch)
	authed.HandleFunc("GET /api/research/{id}", s.handleGetResearch)
	authed.HandleFunc("POST /api/research/{id}/cancel", s.handleCancelResearch)
	authed.HandleFunc("DELETE /api/research/{id}", s.handleDeleteResearch)
	authed.HandleFunc("GET /api/mcp/catalog", s.handleListMCPCatalog)
	authed.HandleFunc("POST /api/mcp/catalog/{appId}/link", s.handleLinkCatalogApp)
	authed.HandleFunc("POST /api/mcp/catalog/{appId}/unlink", s.handleUnlinkCatalogApp)
	authed.HandleFunc("GET /api/mcp/servers", s.handleListMCPServers)
	s.privileged(authed, "POST /api/mcp/servers", auditSpec{CallerType: "vault", Tool: "mcp_server", Action: "create", BodyFields: true, ResultID: true}, http.HandlerFunc(s.handleCreateMCPServer))
	s.privileged(authed, "PUT /api/mcp/servers/{id}", auditSpec{CallerType: "vault", Tool: "mcp_server", Action: "update", PathValues: []string{"id"}, BodyFields: true}, http.HandlerFunc(s.handleUpdateMCPServer))
	s.privileged(authed, "POST /api/mcp/servers/{id}/toggle", auditSpec{CallerType: "vault", Tool: "mcp_server", Action: "toggle", PathValues: []string{"id"}}, http.HandlerFunc(s.handleToggleMCPServer))
	s.privileged(authed, "POST /api/mcp/servers/{id}/unlink-app", auditSpec{CallerType: "vault", Tool: "mcp_server", Action: "unlink_app", PathValues: []string{"id"}}, http.HandlerFunc(s.handleUnlinkAppMCPServer))
	s.privileged(authed, "DELETE /api/mcp/servers/{id}", auditSpec{CallerType: "vault", Tool: "mcp_server", Action: "delete", PathValues: []string{"id"}}, http.HandlerFunc(s.handleDeleteMCPServer))
	s.privileged(authed, "POST /api/mcp/servers/test", auditSpec{CallerType: "vault", Tool: "mcp_server", Action: "test", BodyFields: true}, http.HandlerFunc(s.handleTestMCPServer))
	s.privileged(authed, "GET /api/mcp/servers/{id}/discover", auditSpec{CallerType: "vault", Tool: "mcp_server", Action: "discover", PathValues: []string{"id"}}, http.HandlerFunc(s.handleDiscoverMCPServer))
	s.privileged(authed, "POST /api/mcp/servers/{id}/resources/read", auditSpec{CallerType: "vault", Tool: "mcp_server", Action: "resource_read", PathValues: []string{"id"}}, http.HandlerFunc(s.handleReadMCPResource))
	s.privileged(authed, "POST /api/mcp/servers/{id}/prompts/get", auditSpec{CallerType: "vault", Tool: "mcp_server", Action: "prompt_get", PathValues: []string{"id"}}, http.HandlerFunc(s.handleGetMCPPrompt))
	authed.HandleFunc("POST /api/mcp", s.handleMCPEndpoint)

	// Admin API: audited, and RBAC-guarded inside the audit wrapper so a
	// refusal is recorded as denied.
	s.privileged(authed, "GET /api/admin/users", auditSpec{CallerType: "admin", Tool: "users", Action: "list", Role: "admin"}, http.HandlerFunc(s.handleAdminListUsers))
	s.privileged(authed, "PATCH /api/admin/users/{id}/role", auditSpec{CallerType: "admin", Tool: "rbac", Action: "update_role", Role: "admin", Summary: roleUpdateSummary}, http.HandlerFunc(s.handleAdminUpdateUserRole))
	s.privileged(authed, "GET /api/admin/audits", auditSpec{CallerType: "admin", Tool: "audits", Action: "list", Role: "admin"}, http.HandlerFunc(s.handleAdminListAudits))
	s.privileged(authed, "GET /api/admin/stats", auditSpec{CallerType: "admin", Tool: "stats", Action: "view", Role: "admin"}, http.HandlerFunc(s.handleAdminStats))
	s.privileged(authed, "GET /api/admin/models", auditSpec{CallerType: "admin", Tool: "models", Action: "list", Role: "admin"}, http.HandlerFunc(s.handleAdminListModels))
	s.privileged(authed, "POST /api/admin/models", auditSpec{CallerType: "admin", Tool: "models", Action: "create", Role: "admin", BodyFields: true, ResultID: true}, http.HandlerFunc(s.handleAdminUpsertModel))
	s.privileged(authed, "PATCH /api/admin/models/{id}", auditSpec{CallerType: "admin", Tool: "models", Action: "update", Role: "admin", PathValues: []string{"id"}, BodyFields: true}, http.HandlerFunc(s.handleAdminUpsertModel))
	s.privileged(authed, "DELETE /api/admin/models/{id}", auditSpec{CallerType: "admin", Tool: "models", Action: "delete", Role: "admin", PathValues: []string{"id"}}, http.HandlerFunc(s.handleAdminDeleteModel))
	s.privileged(authed, "PUT /api/admin/users/{id}/budget", auditSpec{CallerType: "admin", Tool: "budget", Action: "update_budget", Role: "admin", Summary: targetSummary}, http.HandlerFunc(s.handleAdminSetBudget))
	s.privileged(authed, "POST /api/admin/users/{id}/suspend", auditSpec{CallerType: "admin", Tool: "budget", Action: "suspend", Role: "admin", Summary: targetSummary}, http.HandlerFunc(s.handleAdminSuspend))
	s.privileged(authed, "GET /api/admin/users/{id}/usage", auditSpec{CallerType: "admin", Tool: "usage", Action: "view", Role: "admin", Summary: targetSummary}, http.HandlerFunc(s.handleAdminUserUsage))
	s.privileged(authed, "GET /api/admin/providers", auditSpec{CallerType: "admin", Tool: "providers", Action: "list", Role: "admin"}, http.HandlerFunc(s.handleAdminListProviders))
	s.privileged(authed, "PUT /api/admin/providers/{provider}", auditSpec{CallerType: "admin", Tool: "providers", Action: "update", Role: "admin", PathValues: []string{"provider"}, BodyFields: true}, http.HandlerFunc(s.handleAdminUpdateProvider))
	s.privileged(authed, "DELETE /api/admin/providers/{provider}/key", auditSpec{CallerType: "admin", Tool: "providers", Action: "clear_key", Role: "admin", PathValues: []string{"provider"}}, http.HandlerFunc(s.handleAdminClearProviderKey))
	s.privileged(authed, "GET /api/admin/quotas", auditSpec{CallerType: "admin", Tool: "quotas", Action: "view", Role: "admin"}, http.HandlerFunc(s.handleAdminGetQuotas))
	s.privileged(authed, "PUT /api/admin/quotas", auditSpec{CallerType: "admin", Tool: "quotas", Action: "update", Role: "admin", BodyFields: true}, http.HandlerFunc(s.handleAdminSetQuotas))
	s.privileged(authed, "POST /api/admin/users/{id}/unsuspend", auditSpec{CallerType: "admin", Tool: "budget", Action: "unsuspend", Role: "admin", Summary: targetSummary}, http.HandlerFunc(s.handleAdminUnsuspend))

	s.mux.Handle("/api/", s.requireAuth(s.requireActive(authed)))

	// Public API (/v1): API-key authenticated on the root mux, never inside
	// the JWT authed mux. Increment 1 mounts only the authenticated 404
	// placeholder; models/completions routes land on this same gate.
	s.mux.Handle("/v1/", s.authenticateAPIKey(nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeOpenAIError(w, http.StatusNotFound, "not_found", "invalid_request_error", nil, "not found")
	})))

	return s, withCORS(deps.Cfg.FrontendOrigin, securityHeaders(requestID(s.instrument(s.recoverPanics(s.mux)))))
}

func (s *Server) isSecure(r *http.Request) bool {
	if r != nil {
		if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
			return true
		}
	}
	return strings.HasPrefix(s.deps.Cfg.FrontendOrigin, "https://") ||
		strings.HasPrefix(s.deps.Cfg.OAuth.RedirectBase, "https://")
}

// securityHeaders adds defence-in-depth headers to every API response. The
// API never serves documents that need scripts or subresources, so a locked
// down CSP neutralizes any user-supplied HTML/SVG served inline.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}
