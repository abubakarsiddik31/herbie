package config

import (
	"bufio"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/abubakarsiddik31/golem-chatbot/internal/imagegen"
	"github.com/abubakarsiddik31/golem-chatbot/internal/vault"
	"github.com/abubakarsiddik31/golem-chatbot/internal/voice"
	"github.com/abubakarsiddik31/golem-chatbot/internal/websearch"
)

// Config carries every runtime setting. Values come from the environment;
// a .env file in the working directory or repo root is loaded first, dev
// convenience only.
type Config struct {
	Port             string
	DatabaseURL      string
	GeminiAPIKey     string
	GeminiModel      string
	GeminiBaseURL    string
	OpenAIAPIKey     string
	OpenAIBaseURL    string
	AnthropicAPIKey  string
	AnthropicBaseURL string
	JWTSecret        string
	FrontendOrigin   string
	AdminEmails      []string
	ChatInputRate    float64 // USD per 1M input tokens (fallback rate)
	ChatOutputRate   float64 // USD per 1M output tokens (fallback rate)
	// Golem seams (all off / inert by default). ModerationPatterns are
	// case-insensitive regexes that block a prompt or answer when
	// ModerationEnabled; ToolSearchThreshold hides non-core tool schemas
	// behind search_tools once a run registers more tools than this (0 = off);
	// OpenAIReplayReasoning replays captured reasoning to OpenAI-compatible
	// endpoints that accept it.
	ModerationEnabled     bool
	ModerationPatterns    []string
	ToolSearchThreshold   int
	ToolSearchLimit       int
	OpenAIReplayReasoning bool
	// TitleModel enables asynchronous conversation auto-titling; empty keeps
	// the first-message heuristic title.
	TitleModel string
	// MemoryCaptureModel enables automatic memory capture: after each chat
	// run this model proposes facts for the user to review. Empty disables it.
	MemoryCaptureModel string

	// AppURL is the public SPA origin used in emailed links (defaults to
	// FrontendOrigin). EmailVerificationRequired gates password login on a
	// proven email; EmailLogLinks lets the dev log mailer print the link.
	AppURL string
	// SemanticSearchEnabled turns on embedding-based reranking of message
	// search; it needs a Gemini key and Weaviate is not involved.
	SemanticSearchEnabled     bool
	EmailVerificationRequired bool
	EmailLogLinks             bool
	// AuthRateLimit caps login/register/reset/verify attempts per window;
	// 0 disables the limiter. TrustedProxies are CIDRs whose X-Forwarded-For
	// hop is trusted when deriving the client IP.
	AuthRateLimitMax    int
	AuthRateLimitWindow time.Duration
	TrustedProxies      []string
	// ReadyCheckTimeout bounds each dependency probe behind /readyz.
	ReadyCheckTimeout time.Duration
	// MetricsEnabled serves Prometheus metrics on /metrics (404 when off).
	// MetricsToken, when set, is required as a bearer token.
	MetricsEnabled bool
	MetricsToken   string
	// TracingEnabled turns on OTLP trace export. It is derived from the
	// standard OTEL_EXPORTER_OTLP_(TRACES_)ENDPOINT variables; the exporter
	// reads endpoint and headers itself, so they are never held in Config.
	TracingEnabled bool
	SMTP           SMTPConfig
	// AllowUserProviderKeys lets users store their own provider keys, which
	// override the server keys for their runs.
	AllowUserProviderKeys bool
	// PublicAPIEnabled gates the /v1 API and API-key authentication.
	// MaxAPIKeysPerUser caps a user's active (unrevoked, unexpired) keys.
	PublicAPIEnabled  bool
	MaxAPIKeysPerUser int

	// User-tool runtime settings.
	ToolHTTPTimeout       time.Duration
	ToolHTTPMaxBytes      int64
	ToolResultMaxBytes    int64
	ToolAllowPrivateHosts bool
	MaxToolsPerUser       int

	// MaxBotsPerUser caps the always-on bots one user may keep (archived
	// bots do not count toward the limit).
	MaxBotsPerUser int

	// BotMemoryMaxBytes caps one bot's private memory notes in total
	// (BOT_MEMORY_MAX_KB, default 4). 0 means the built-in default.
	BotMemoryMaxBytes int

	// Budget holds the default per-user spend caps and the warning
	// threshold; admins override caps per user.
	Budget BudgetConfig

	// Bot runner: the in-process worker that drains the bot_runs queue.
	// Enabled defaults on (the queue is simply never drained when off);
	// Concurrency caps runs executing or parked-for-approval at once;
	// PollInterval is the fallback claim cadence when no wake arrives.
	BotRunnerEnabled      bool
	BotRunnerConcurrency  int
	BotRunnerPollInterval time.Duration
	// BotRetryBase/BotRetryMax shape the exponential backoff between
	// automatic retries of a failed bot run (base, 2x base, ... capped).
	BotRetryBase time.Duration
	BotRetryMax  time.Duration

	// Routine scheduler (the runner's second goroutine): TickInterval is
	// how often enabled bot routines are checked for due occurrences;
	// MaxRoutinesPerBot caps the routines one always-on bot may keep.
	BotRoutineTickInterval time.Duration
	MaxRoutinesPerBot      int

	// Workflow scheduler: fires active workflows whose trigger is a cron
	// schedule. TickInterval is how often due schedules are checked;
	// MaxWorkflowVersions caps the retained version history per workflow.
	WorkflowSchedulerEnabled      bool
	WorkflowSchedulerTickInterval time.Duration
	MaxWorkflowVersions           int

	// Deep research: the in-process worker that drains research_runs.
	// MaxTokens/MaxMicroUSD are the per-run hard stops (0 = no per-run cap;
	// the user's budget still applies); MaxActivePerUser bounds queued +
	// running runs per user.
	ResearchEnabled          bool
	ResearchConcurrency      int
	ResearchMaxActivePerUser int
	ResearchMaxSources       int
	ResearchMaxSubQueries    int
	ResearchMaxTokens        int64
	ResearchMaxMicroUSD      int64

	// BotFileMaxBytes caps the per-call content size of a bot's write_file
	// tool (the persistent per-bot workspace).
	BotFileMaxBytes int

	// RAGConfig gates the retrieval stack. Enabled is an explicit opt-in
	// so a running stack never requires the rag compose profile.
	RAG RAGConfig

	// OAuth carries social-login provider credentials. A provider is
	// active only when both its client ID and secret are set; the login
	// UI hides providers that are not configured.
	OAuth OAuthConfig

	// ToolOAuth carries third-party OAuth integrations (GitHub, Slack).
	ToolOAuth ToolOAuthConfig

	// CredentialEncryptionKey is the AES-256 master key for credentials vault.
	// It falls back to JWT_SECRET when CREDENTIAL_ENCRYPTION_KEY is unset;
	// CredentialKeyFromJWT records that fallback so startup can warn.
	CredentialEncryptionKey string
	CredentialKeyFromJWT    bool

	// CredentialEncryptionKeyID names the primary vault key written into
	// every new envelope. Envelopes without a key id are legacy "v0".
	CredentialEncryptionKeyID string

	// CredentialEncryptionKeyPrevious are former vault keys kept readable
	// during a rotation window. They are never used for writes.
	CredentialEncryptionKeyPrevious []vault.Key

	// WebSearch configures live web search (Tavily or Brave). When an API key
	// is provided, the built-in web_search tool is registered.
	WebSearch                websearch.Config
	WebSearchRequireApproval bool

	// Voice configures server-side speech-to-text and text-to-speech.
	Voice voice.Config

	// Image configures image generation and editing. Provider credentials
	// come from the chat provider keys, so setting OPENAI_API_KEY or
	// GEMINI_API_KEY is enough to turn it on.
	Image imagegen.Config
}

// BudgetConfig is the default per-user spend policy. Zero means unlimited;
// a user's stored override beats these. USD caps are whole micro-USD.
type BudgetConfig struct {
	DailyTokens     int64
	MonthlyTokens   int64
	DailyMicroUSD   int64
	MonthlyMicroUSD int64
	// WarnPercent is the share of a cap (1..100) at which clients start
	// warning that the budget is nearly spent.
	WarnPercent int
}

type RAGConfig struct {
	Enabled            bool
	WeaviateURL        string
	MinIOEndpoint      string
	MinIOAccessKey     string
	MinIOSecretKey     string
	MinIOUseSSL        bool
	DocumentsBucket    string
	EmbeddingModel     string
	EmbeddingDims      int
	EmbedBatchSize     int
	EmbeddingInputRate float64
	MaxUploadBytes     int64
	// Per-user stored-document quotas (0 = unlimited) and the ingestion queue.
	MaxDocsPerUser     int
	MaxDocBytesPerUser int64
	// Chat attachments persisted as conversation documents: the per-file cap
	// (larger than the inline cap) and a per-user quota on top of the overall
	// document quota (0 = unlimited).
	AttachmentMaxBytes        int64
	AttachmentMaxPerUser      int
	AttachmentMaxBytesPerUser int64
	IngestMaxAttempts         int
	IngestWorkers             int
	IngestBackoffBase         time.Duration

	RetrievalAlpha float64
	RetrieveMult   int
	MaxCandidates  int
	RerankEnabled  bool
	RerankModel    string
	// OCRModel is the vision model that transcribes scanned PDF pages. Empty
	// (the default) turns OCR off.
	OCRModel                string
	ChunkTargetTokens       int
	ChunkOverlapTokens      int
	ExpandBefore            int
	ExpandAfter             int
	CompactionEnabled       bool
	CompactionModel         string
	CompactionThreshold     int
	CompactionKeepRecent    int
	CompactionSummaryTokens int
}

type SMTPConfig struct {
	Host           string
	Port           int
	User           string
	Pass           string
	From           string
	ImplicitTLS    bool
	AllowPlaintext bool
}

type OAuthProviderConfig struct {
	ClientID string
	Secret   string
}

func (c OAuthProviderConfig) Enabled() bool {
	return c.ClientID != "" && c.Secret != ""
}

type OAuthConfig struct {
	Google       OAuthProviderConfig
	GitHub       OAuthProviderConfig
	RedirectBase string
}

type ToolOAuthConfig struct {
	GitHub          OAuthProviderConfig
	Slack           OAuthProviderConfig
	GoogleCalendar  OAuthProviderConfig
	RedirectBase    string
	CalendarBaseURL string
	// DriveBaseURL, GmailBaseURL and SlackAPIBaseURL point the connector
	// clients at their provider APIs (overridden in tests).
	DriveBaseURL    string
	GmailBaseURL    string
	SlackAPIBaseURL string
	// SlackSigningSecret verifies Slack Events API requests. Empty = the
	// inbound Slack channel is off (outbound posting still works).
	SlackSigningSecret string
	// ConnectorMaxImport caps how many items one import request may pull.
	ConnectorMaxImport int
}

// dotenvPaths are where a repo-root .env may sit relative to the working
// directory: `make backend` runs the server from backend/, so the repo
// root's .env is one level up.
var dotenvPaths = []string{".env", "../.env", "../../.env"}

func Load() (Config, error) {
	for _, path := range dotenvPaths {
		if _, err := os.Stat(path); err == nil {
			loadDotenv(path)
			break
		}
	}
	previousKeys, prevErr := parsePreviousKeys(os.Getenv("CREDENTIAL_ENCRYPTION_KEY_PREVIOUS"))
	if prevErr != nil {
		return Config{}, prevErr
	}
	inputRate, err := envFloat("CHAT_INPUT_USD_PER_MTOK", 0.30)
	if err != nil {
		return Config{}, err
	}
	outputRate, err := envFloat("CHAT_OUTPUT_USD_PER_MTOK", 2.50)
	if err != nil {
		return Config{}, err
	}
	toolTimeout, err := envInt("TOOL_HTTP_TIMEOUT", 20)
	if err != nil {
		return Config{}, err
	}
	maxTools, err := envInt("MAX_TOOLS_PER_USER", 20)
	if err != nil {
		return Config{}, err
	}
	maxBots, err := envInt("MAX_BOTS_PER_USER", 20)
	if err != nil {
		return Config{}, err
	}
	maxAPIKeys, err := envInt("MAX_API_KEYS_PER_USER", 20)
	if err != nil {
		return Config{}, err
	}
	botMemoryKB, err := envInt("BOT_MEMORY_MAX_KB", 4)
	if err != nil {
		return Config{}, err
	}
	if botMemoryKB < 1 {
		return Config{}, fmt.Errorf("BOT_MEMORY_MAX_KB must be at least 1")
	}
	botConc, err := envInt("BOT_RUNNER_CONCURRENCY", 2)
	if err != nil {
		return Config{}, err
	}
	if botConc <= 0 {
		botConc = 2
	}
	botPollMs, err := envInt("BOT_RUNNER_POLL_MS", 2000)
	if err != nil {
		return Config{}, err
	}
	if botPollMs <= 0 {
		botPollMs = 2000
	}
	botRetryBaseSec, err := envInt("BOT_RETRY_BASE_SECONDS", 30)
	if err != nil {
		return Config{}, err
	}
	if botRetryBaseSec <= 0 {
		botRetryBaseSec = 30
	}
	botRetryMaxSec, err := envInt("BOT_RETRY_MAX_SECONDS", 600)
	if err != nil {
		return Config{}, err
	}
	if botRetryMaxSec < botRetryBaseSec {
		botRetryMaxSec = botRetryBaseSec
	}
	routineTickMs, err := envInt("BOT_ROUTINE_TICK_MS", 30000)
	if err != nil {
		return Config{}, err
	}
	if routineTickMs <= 0 {
		routineTickMs = 30000
	}
	wfTickMs, err := envInt("WORKFLOW_SCHEDULER_TICK_MS", 30000)
	if err != nil {
		return Config{}, err
	}
	if wfTickMs <= 0 {
		wfTickMs = 30000
	}
	maxWfVersions, err := envInt("MAX_WORKFLOW_VERSIONS", 100)
	if err != nil {
		return Config{}, err
	}
	if maxWfVersions <= 0 {
		maxWfVersions = 100
	}
	maxRoutines, err := envInt("MAX_ROUTINES_PER_BOT", 10)
	if err != nil {
		return Config{}, err
	}
	if maxRoutines <= 0 {
		maxRoutines = 10
	}
	botFileMaxBytes, err := envInt("BOT_FILE_MAX_BYTES", 262144)
	if err != nil {
		return Config{}, err
	}
	if botFileMaxBytes <= 0 {
		botFileMaxBytes = 262144
	}
	voiceCfg, err := loadVoice()
	if err != nil {
		return Config{}, err
	}
	imageCfg, err := loadImage()
	if err != nil {
		return Config{}, err
	}
	budget, err := loadBudget()
	if err != nil {
		return Config{}, err
	}
	researchTokens, err := envNonNegInt64("RESEARCH_MAX_TOKENS_PER_RUN")
	if err != nil {
		return Config{}, err
	}
	if os.Getenv("RESEARCH_MAX_TOKENS_PER_RUN") == "" {
		researchTokens = 400_000
	}
	researchUSD, err := envFloat("RESEARCH_MAX_USD_PER_RUN", 2)
	if err != nil {
		return Config{}, err
	}
	if researchUSD < 0 || math.IsNaN(researchUSD) || math.IsInf(researchUSD, 0) {
		return Config{}, fmt.Errorf("invalid RESEARCH_MAX_USD_PER_RUN: %q (want a non-negative number)", os.Getenv("RESEARCH_MAX_USD_PER_RUN"))
	}
	researchMicros := int64(math.Round(researchUSD * 1e6))
	dims, err := envInt("EMBEDDING_DIMS", 768)
	if err != nil {
		return Config{}, err
	}
	batch, err := envInt("EMBEDDING_BATCH", 96)
	if err != nil {
		return Config{}, err
	}
	embedRate, err := envFloat("EMBEDDING_INPUT_USD_PER_MTOK", 0.15)
	if err != nil {
		return Config{}, err
	}
	alpha, err := envFloat("RETRIEVAL_ALPHA", 0.5)
	if err != nil {
		return Config{}, err
	}
	if alpha < 0 || alpha > 1 {
		return Config{}, fmt.Errorf("invalid RETRIEVAL_ALPHA: %q (want 0..1)", os.Getenv("RETRIEVAL_ALPHA"))
	}
	retrieveMult, err := envInt("RETRIEVE_MULT", 4)
	if err != nil {
		return Config{}, err
	}
	maxCand, err := envInt("RERANK_MAX_CANDIDATES", 40)
	if err != nil {
		return Config{}, err
	}
	chunkTarget, err := envInt("CHUNK_TARGET_TOKENS", 512)
	if err != nil {
		return Config{}, err
	}
	chunkOverlap, err := envInt("CHUNK_OVERLAP_TOKENS", 64)
	if err != nil {
		return Config{}, err
	}
	if chunkTarget <= 0 || chunkOverlap < 0 || chunkOverlap >= chunkTarget {
		return Config{}, fmt.Errorf("invalid chunk budget: target=%d overlap=%d", chunkTarget, chunkOverlap)
	}
	compThreshold, err := envInt("COMPACTION_THRESHOLD_TOKENS", 40000)
	if err != nil {
		return Config{}, err
	}
	if compThreshold <= 0 {
		return Config{}, fmt.Errorf("invalid COMPACTION_THRESHOLD_TOKENS: %d", compThreshold)
	}
	compKeep, err := envInt("COMPACTION_KEEP_RECENT", 10)
	if err != nil {
		return Config{}, err
	}
	compSummary, err := envInt("COMPACTION_SUMMARY_TOKENS", 800)
	if err != nil {
		return Config{}, err
	}

	wsProvider := strings.ToLower(env("WEB_SEARCH_PROVIDER", ""))
	wsKey := os.Getenv("WEB_SEARCH_API_KEY")
	tavilyKey := os.Getenv("TAVILY_API_KEY")
	braveKey := os.Getenv("BRAVE_API_KEY")
	wigoloToken := os.Getenv("WIGOLO_API_TOKEN")
	wigoloURL := os.Getenv("WIGOLO_URL")
	wigoloBin := env("WIGOLO_BIN", os.Getenv("WIGOLO_PATH"))

	if tavilyKey != "" && wsKey == "" {
		wsKey = tavilyKey
		if wsProvider == "" {
			wsProvider = "tavily"
		}
	} else if braveKey != "" && wsKey == "" {
		wsKey = braveKey
		if wsProvider == "" {
			wsProvider = "brave"
		}
	} else if wigoloToken != "" && wsKey == "" {
		wsKey = wigoloToken
	}

	if wsProvider == "" {
		if wigoloURL != "" || wigoloBin != "" {
			wsProvider = "wigolo"
		} else if wsKey != "" {
			wsProvider = "tavily"
		} else {
			wsProvider = "free"
		}
	}

	wsBaseURL := os.Getenv("WEB_SEARCH_BASE_URL")
	if wsBaseURL == "" && wsProvider == "wigolo" {
		if wigoloURL != "" {
			wsBaseURL = wigoloURL
		} else {
			wsBaseURL = "http://localhost:3333"
		}
	}

	wsTimeout, err := envInt("WEB_SEARCH_TIMEOUT", 15)
	if err != nil {
		return Config{}, err
	}

	var adminEmails []string
	if rawAdmin := strings.TrimSpace(os.Getenv("ADMIN_EMAILS")); rawAdmin != "" {
		for _, e := range strings.Split(rawAdmin, ",") {
			if trimmed := strings.TrimSpace(e); trimmed != "" {
				adminEmails = append(adminEmails, trimmed)
			}
		}
	}

	rateWindow := 15 * time.Minute
	if raw := os.Getenv("AUTH_RATE_LIMIT_WINDOW"); raw != "" {
		parsed, perr := time.ParseDuration(raw)
		if perr != nil {
			return Config{}, fmt.Errorf("invalid AUTH_RATE_LIMIT_WINDOW: %q", raw)
		}
		rateWindow = parsed
	}
	readyTimeout := 2 * time.Second
	if raw := os.Getenv("READY_CHECK_TIMEOUT"); raw != "" {
		parsed, perr := time.ParseDuration(raw)
		if perr != nil || parsed <= 0 {
			return Config{}, fmt.Errorf("invalid READY_CHECK_TIMEOUT: %q", raw)
		}
		readyTimeout = parsed
	}
	var trustedProxies []string
	if raw := strings.TrimSpace(os.Getenv("TRUSTED_PROXIES")); raw != "" {
		for _, p := range strings.Split(raw, ",") {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				trustedProxies = append(trustedProxies, trimmed)
			}
		}
	}
	smtpPort, err := envInt("SMTP_PORT", 587)
	if err != nil {
		return Config{}, err
	}

	cfg := Config{
		Port:                      env("PORT", env("APP_PORT", "8080")),
		DatabaseURL:               os.Getenv("DATABASE_URL"),
		GeminiAPIKey:              os.Getenv("GEMINI_API_KEY"),
		GeminiModel:               env("GEMINI_MODEL", "gemini-2.5-flash"),
		GeminiBaseURL:             os.Getenv("GEMINI_BASE_URL"),
		OpenAIAPIKey:              os.Getenv("OPENAI_API_KEY"),
		OpenAIBaseURL:             os.Getenv("OPENAI_BASE_URL"),
		AnthropicAPIKey:           os.Getenv("ANTHROPIC_API_KEY"),
		AnthropicBaseURL:          os.Getenv("ANTHROPIC_BASE_URL"),
		JWTSecret:                 os.Getenv("JWT_SECRET"),
		FrontendOrigin:            env("FRONTEND_ORIGIN", "http://localhost:5173"),
		AdminEmails:               adminEmails,
		ChatInputRate:             inputRate,
		ChatOutputRate:            outputRate,
		TitleModel:                os.Getenv("TITLE_MODEL"),
		ModerationEnabled:         envBool("MODERATION_ENABLED", false),
		ModerationPatterns:        splitList(os.Getenv("MODERATION_BLOCKED_PATTERNS")),
		ToolSearchThreshold:       envIntOr("TOOL_SEARCH_THRESHOLD", 30),
		ToolSearchLimit:           envIntOr("TOOL_SEARCH_LIMIT", 0),
		OpenAIReplayReasoning:     envBool("OPENAI_REPLAY_REASONING", false),
		MemoryCaptureModel:        os.Getenv("MEMORY_CAPTURE_MODEL"),
		AllowUserProviderKeys:     envBool("ALLOW_USER_PROVIDER_KEYS", false),
		PublicAPIEnabled:          envBool("PUBLIC_API_ENABLED", false),
		MaxAPIKeysPerUser:         maxAPIKeys,
		AppURL:                    os.Getenv("APP_URL"),
		SemanticSearchEnabled:     envBool("SEMANTIC_SEARCH_ENABLED", false),
		EmailVerificationRequired: envBool("EMAIL_VERIFICATION_REQUIRED", false),
		EmailLogLinks:             envBool("EMAIL_LOG_LINKS", false),
		AuthRateLimitMax:          envIntOr("AUTH_RATE_LIMIT_MAX", 20),
		AuthRateLimitWindow:       rateWindow,
		TrustedProxies:            trustedProxies,
		ReadyCheckTimeout:         readyTimeout,
		MetricsEnabled:            envBool("METRICS_ENABLED", false),
		MetricsToken:              os.Getenv("METRICS_TOKEN"),
		TracingEnabled: os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" ||
			os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") != "",
		SMTP: SMTPConfig{
			Host:           os.Getenv("SMTP_HOST"),
			Port:           smtpPort,
			User:           os.Getenv("SMTP_USER"),
			Pass:           os.Getenv("SMTP_PASS"),
			From:           env("SMTP_FROM", os.Getenv("SMTP_USER")),
			ImplicitTLS:    envBool("SMTP_IMPLICIT_TLS", false),
			AllowPlaintext: envBool("SMTP_ALLOW_PLAINTEXT", false),
		},

		OAuth: OAuthConfig{
			Google: OAuthProviderConfig{
				ClientID: os.Getenv("OAUTH_GOOGLE_CLIENT_ID"),
				Secret:   os.Getenv("OAUTH_GOOGLE_CLIENT_SECRET"),
			},
			GitHub: OAuthProviderConfig{
				ClientID: os.Getenv("OAUTH_GITHUB_CLIENT_ID"),
				Secret:   os.Getenv("OAUTH_GITHUB_CLIENT_SECRET"),
			},
			RedirectBase: os.Getenv("OAUTH_REDIRECT_BASE"),
		},

		ToolOAuth: ToolOAuthConfig{
			GitHub: OAuthProviderConfig{
				ClientID: env("TOOL_OAUTH_GITHUB_CLIENT_ID", os.Getenv("OAUTH_GITHUB_CLIENT_ID")),
				Secret:   env("TOOL_OAUTH_GITHUB_CLIENT_SECRET", os.Getenv("OAUTH_GITHUB_CLIENT_SECRET")),
			},
			Slack: OAuthProviderConfig{
				ClientID: env("TOOL_OAUTH_SLACK_CLIENT_ID", os.Getenv("SLACK_CLIENT_ID")),
				Secret:   env("TOOL_OAUTH_SLACK_CLIENT_SECRET", os.Getenv("SLACK_CLIENT_SECRET")),
			},
			GoogleCalendar: OAuthProviderConfig{
				ClientID: env("TOOL_OAUTH_GOOGLE_CLIENT_ID", os.Getenv("OAUTH_GOOGLE_CLIENT_ID")),
				Secret:   env("TOOL_OAUTH_GOOGLE_CLIENT_SECRET", os.Getenv("OAUTH_GOOGLE_CLIENT_SECRET")),
			},
			RedirectBase:    env("TOOL_OAUTH_REDIRECT_BASE", os.Getenv("OAUTH_REDIRECT_BASE")),
			CalendarBaseURL: env("GOOGLE_CALENDAR_BASE_URL", "https://www.googleapis.com"),
			DriveBaseURL:    env("GOOGLE_DRIVE_BASE_URL", "https://www.googleapis.com"),
			GmailBaseURL:    env("GMAIL_BASE_URL", "https://gmail.googleapis.com"),
			SlackAPIBaseURL: env("SLACK_API_BASE_URL", "https://slack.com/api"),

			SlackSigningSecret: os.Getenv("SLACK_SIGNING_SECRET"),
			ConnectorMaxImport: int(envInt64("CONNECTOR_MAX_IMPORT", 20)),
		},

		CredentialEncryptionKey:         env("CREDENTIAL_ENCRYPTION_KEY", os.Getenv("JWT_SECRET")),
		CredentialKeyFromJWT:            os.Getenv("CREDENTIAL_ENCRYPTION_KEY") == "",
		CredentialEncryptionKeyID:       env("CREDENTIAL_ENCRYPTION_KEY_ID", vault.LegacyKeyID),
		CredentialEncryptionKeyPrevious: previousKeys,

		WebSearch: websearch.Config{
			Provider: wsProvider,
			APIKey:   wsKey,
			BaseURL:  wsBaseURL,
			BinPath:  wigoloBin,
			Timeout:  time.Duration(wsTimeout) * time.Second,
		},
		WebSearchRequireApproval: envBool("WEB_SEARCH_REQUIRE_APPROVAL", false),
		Voice:                    voiceCfg,
		Image:                    imageCfg,

		ToolHTTPTimeout:       time.Duration(toolTimeout) * time.Second,
		ToolHTTPMaxBytes:      envInt64("TOOL_HTTP_MAX_BYTES", 1<<20),
		ToolResultMaxBytes:    envInt64("TOOL_RESULT_MAX_BYTES", 32<<10),
		ToolAllowPrivateHosts: envBool("TOOL_ALLOW_PRIVATE_HOSTS", false),
		MaxToolsPerUser:       maxTools,
		MaxBotsPerUser:        maxBots,
		BotMemoryMaxBytes:     botMemoryKB * 1024,
		Budget:                budget,

		BotRunnerEnabled:      envBool("BOT_RUNNER_ENABLED", true),
		BotRunnerConcurrency:  botConc,
		BotRunnerPollInterval: time.Duration(botPollMs) * time.Millisecond,
		BotRetryBase:          time.Duration(botRetryBaseSec) * time.Second,
		BotRetryMax:           time.Duration(botRetryMaxSec) * time.Second,

		BotRoutineTickInterval: time.Duration(routineTickMs) * time.Millisecond,
		MaxRoutinesPerBot:      maxRoutines,

		WorkflowSchedulerEnabled:      envBool("WORKFLOW_SCHEDULER_ENABLED", true),
		WorkflowSchedulerTickInterval: time.Duration(wfTickMs) * time.Millisecond,
		MaxWorkflowVersions:           maxWfVersions,
		BotFileMaxBytes:               botFileMaxBytes,

		ResearchEnabled:          envBool("RESEARCH_ENABLED", true),
		ResearchConcurrency:      envIntOr("RESEARCH_RUNNER_CONCURRENCY", 1),
		ResearchMaxActivePerUser: envIntOr("RESEARCH_MAX_ACTIVE_PER_USER", 2),
		ResearchMaxSources:       envIntOr("RESEARCH_MAX_SOURCES", 10),
		ResearchMaxSubQueries:    envIntOr("RESEARCH_MAX_SUBQUERIES", 5),
		ResearchMaxTokens:        researchTokens,
		ResearchMaxMicroUSD:      researchMicros,

		RAG: RAGConfig{
			Enabled:                   envBool("RAG_ENABLED", false),
			WeaviateURL:               env("WEAVIATE_URL", "http://localhost:8081"),
			MinIOEndpoint:             env("MINIO_ENDPOINT", "localhost:9000"),
			MinIOAccessKey:            env("MINIO_ACCESS_KEY", "golem"),
			MinIOSecretKey:            env("MINIO_SECRET_KEY", "golem1234"),
			MinIOUseSSL:               envBool("MINIO_USE_SSL", false),
			DocumentsBucket:           env("DOCUMENTS_BUCKET", "golem-chatbot-documents"),
			EmbeddingModel:            env("EMBEDDING_MODEL", "gemini-embedding-001"),
			EmbeddingDims:             dims,
			EmbedBatchSize:            batch,
			EmbeddingInputRate:        embedRate,
			MaxUploadBytes:            envInt64("MAX_UPLOAD_BYTES", 20<<20),
			MaxDocsPerUser:            envIntOr("MAX_DOCS_PER_USER", 500),
			MaxDocBytesPerUser:        envInt64("MAX_DOC_BYTES_PER_USER", 1<<30),
			AttachmentMaxBytes:        envInt64("ATTACHMENT_MAX_BYTES", 50<<20),
			AttachmentMaxPerUser:      envIntOr("ATTACHMENT_MAX_PER_USER", 200),
			AttachmentMaxBytesPerUser: envInt64("ATTACHMENT_MAX_BYTES_PER_USER", 512<<20),
			IngestMaxAttempts:         envIntOr("INGEST_MAX_ATTEMPTS", 4),
			IngestWorkers:             envIntOr("INGEST_WORKERS", 2),
			IngestBackoffBase:         time.Duration(envIntOr("INGEST_BACKOFF_SECONDS", 30)) * time.Second,

			RetrievalAlpha:          alpha,
			RetrieveMult:            retrieveMult,
			MaxCandidates:           maxCand,
			RerankEnabled:           envBool("RERANK_ENABLED", true),
			RerankModel:             env("RERANK_MODEL", "gemini-2.5-flash"),
			OCRModel:                os.Getenv("OCR_MODEL"),
			ChunkTargetTokens:       chunkTarget,
			ChunkOverlapTokens:      chunkOverlap,
			ExpandBefore:            envIntOr("EXPAND_BEFORE", 1),
			ExpandAfter:             envIntOr("EXPAND_AFTER", 1),
			CompactionEnabled:       envBool("COMPACTION_ENABLED", true),
			CompactionModel:         env("COMPACTION_MODEL", "gemini-2.5-flash"),
			CompactionThreshold:     compThreshold,
			CompactionKeepRecent:    compKeep,
			CompactionSummaryTokens: compSummary,
		},
	}
	var errs []error
	if err := validateKeyring(cfg); err != nil {
		errs = append(errs, err)
	}
	if cfg.AppURL == "" {
		cfg.AppURL = cfg.FrontendOrigin
	}
	if cfg.OAuth.RedirectBase == "" {
		cfg.OAuth.RedirectBase = "http://localhost:" + cfg.Port
	}
	if cfg.DatabaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL is required"))
	}
	if cfg.GeminiAPIKey == "" && cfg.OpenAIAPIKey == "" && cfg.AnthropicAPIKey == "" {
		errs = append(errs, errors.New("at least one provider key is required (GEMINI_API_KEY, OPENAI_API_KEY, or ANTHROPIC_API_KEY)"))
	}
	if len(cfg.JWTSecret) < 32 {
		errs = append(errs, errors.New("JWT_SECRET must be at least 32 bytes"))
	}
	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return cfg, nil
}

// parsePreviousKeys parses "id:secret,id:secret". Errors never echo secrets.
func parsePreviousKeys(raw string) ([]vault.Key, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var keys []vault.Key
	for i, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, secret, ok := strings.Cut(part, ":")
		id = strings.TrimSpace(id)
		if !ok || id == "" || secret == "" {
			return nil, fmt.Errorf("CREDENTIAL_ENCRYPTION_KEY_PREVIOUS entry %d must be id:secret", i+1)
		}
		keys = append(keys, vault.Key{ID: id, Secret: secret})
	}
	return keys, nil
}

func validateKeyring(cfg Config) error {
	if cfg.CredentialEncryptionKey == "" {
		return nil
	}
	if _, err := cfg.VaultRing(); err != nil {
		return fmt.Errorf("credential encryption keys: %w", err)
	}
	return nil
}

// VaultRing builds the credentials vault key ring: the primary key writes and
// every previous key is readable.
func (c Config) VaultRing() (*vault.Ring, error) {
	return vault.NewRing(
		vault.Key{ID: c.CredentialEncryptionKeyID, Secret: c.CredentialEncryptionKey},
		c.CredentialEncryptionKeyPrevious...,
	)
}

func loadBudget() (BudgetConfig, error) {
	var b BudgetConfig
	for _, f := range []struct {
		key string
		dst *int64
	}{
		{"BUDGET_DEFAULT_DAILY_TOKENS", &b.DailyTokens},
		{"BUDGET_DEFAULT_MONTHLY_TOKENS", &b.MonthlyTokens},
	} {
		n, err := envNonNegInt64(f.key)
		if err != nil {
			return BudgetConfig{}, err
		}
		*f.dst = n
	}
	for _, f := range []struct {
		key string
		dst *int64
	}{
		{"BUDGET_DEFAULT_DAILY_USD", &b.DailyMicroUSD},
		{"BUDGET_DEFAULT_MONTHLY_USD", &b.MonthlyMicroUSD},
	} {
		usd, err := envFloat(f.key, 0)
		if err != nil {
			return BudgetConfig{}, err
		}
		if usd < 0 || math.IsNaN(usd) || math.IsInf(usd, 0) {
			return BudgetConfig{}, fmt.Errorf("invalid %s: %q (want a non-negative number)", f.key, os.Getenv(f.key))
		}
		*f.dst = int64(math.Round(usd * 1e6))
	}
	warn, err := envInt("BUDGET_WARN_PERCENT", 80)
	if err != nil {
		return BudgetConfig{}, err
	}
	if warn < 1 || warn > 100 {
		return BudgetConfig{}, fmt.Errorf("invalid BUDGET_WARN_PERCENT: %d (want 1..100)", warn)
	}
	b.WarnPercent = warn
	return b, nil
}

func envNonNegInt64(key string) (int64, error) {
	v := os.Getenv(key)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid %s: %q (want a non-negative integer)", key, v)
	}
	return n, nil
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envFloat(key string, def float64) (float64, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %q", key, v)
	}
	return f, nil
}

func envInt(key string, def int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %q", key, v)
	}
	return n, nil
}

func envInt64(key string, def int64) int64 {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return def
}

func envIntOr(key string, def int) int {
	if n, err := envInt(key, def); err == nil && n >= 0 {
		return n
	}
	return def
}

// loadDotenv applies KEY=VALUE lines that are not already in the
// environment. Existing environment always wins.
func loadDotenv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.Trim(strings.TrimSpace(v), `"'`)
		if os.Getenv(k) == "" {
			os.Setenv(k, v)
		}
	}
}

// splitList splits a comma-separated env value, dropping blanks.
func splitList(raw string) []string {
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// loadVoice reads the VOICE_* settings. The provider key defaults to the
// OpenAI key, so setting OPENAI_API_KEY is enough to turn voice on.
func loadVoice() (voice.Config, error) {
	sttRate, err := envFloat("VOICE_STT_USD_PER_MINUTE", 0.006)
	if err != nil {
		return voice.Config{}, err
	}
	ttsRate, err := envFloat("VOICE_TTS_USD_PER_M_CHARS", 15)
	if err != nil {
		return voice.Config{}, err
	}
	maxChars, err := envInt("VOICE_MAX_TTS_CHARS", 4000)
	if err != nil {
		return voice.Config{}, err
	}
	if sttRate < 0 || ttsRate < 0 || maxChars <= 0 {
		return voice.Config{}, errors.New("invalid VOICE_* settings: rates must be >= 0 and VOICE_MAX_TTS_CHARS > 0")
	}
	mediaMax := envInt64("TRANSCRIBE_MAX_BYTES", 100<<20)
	maxMinutes, err := envInt("TRANSCRIBE_MAX_MINUTES", 240)
	if err != nil {
		return voice.Config{}, err
	}
	chunkSeconds, err := envInt("TRANSCRIBE_CHUNK_SECONDS", 600)
	if err != nil {
		return voice.Config{}, err
	}
	if mediaMax <= 0 || maxMinutes <= 0 || chunkSeconds < 30 {
		return voice.Config{}, errors.New("invalid TRANSCRIBE_* settings: max bytes and minutes must be > 0 and chunk seconds >= 30")
	}
	return voice.Config{
		TTSVoices:          splitList(os.Getenv("VOICE_TTS_VOICES")),
		TranscribeDisabled: !envBool("TRANSCRIBE_ENABLED", true),
		MediaMaxBytes:      mediaMax,
		MaxMediaMinutes:    maxMinutes,
		ChunkSeconds:       chunkSeconds,
		FFmpegPath:         os.Getenv("TRANSCRIBE_FFMPEG"),
		APIKey:             env("VOICE_API_KEY", os.Getenv("OPENAI_API_KEY")),
		BaseURL:            env("VOICE_BASE_URL", os.Getenv("OPENAI_BASE_URL")),
		Disabled:           !envBool("VOICE_ENABLED", true),
		STTModel:           env("VOICE_STT_MODEL", "whisper-1"),
		TTSModel:           env("VOICE_TTS_MODEL", "tts-1"),
		TTSVoice:           env("VOICE_TTS_VOICE", "alloy"),
		STTPerMinuteUSD:    sttRate,
		TTSPerMCharsUSD:    ttsRate,
		MaxAudioBytes:      envInt64("VOICE_MAX_AUDIO_BYTES", 10<<20),
		MaxTTSChars:        maxChars,
	}, nil
}

// loadImage reads the IMAGE_* settings. Approval defaults on because every
// generation spends money.
func loadImage() (imagegen.Config, error) {
	openAIRate, err := envFloat("IMAGE_OPENAI_USD_PER_IMAGE", 0.04)
	if err != nil {
		return imagegen.Config{}, err
	}
	geminiRate, err := envFloat("IMAGE_GEMINI_USD_PER_IMAGE", 0.039)
	if err != nil {
		return imagegen.Config{}, err
	}
	perCall, err := envInt("IMAGE_MAX_PER_CALL", 4)
	if err != nil {
		return imagegen.Config{}, err
	}
	if openAIRate < 0 || geminiRate < 0 || perCall < 1 || perCall > 10 {
		return imagegen.Config{}, errors.New("invalid IMAGE_* settings: rates must be >= 0 and IMAGE_MAX_PER_CALL 1..10")
	}
	def := strings.ToLower(strings.TrimSpace(os.Getenv("IMAGE_PROVIDER")))
	if def != "" && def != imagegen.ProviderOpenAI && def != imagegen.ProviderGemini {
		return imagegen.Config{}, errors.New("invalid IMAGE_PROVIDER: use openai or gemini")
	}
	return imagegen.Config{
		Disabled:          !envBool("IMAGE_ENABLED", true),
		Default:           def,
		OpenAIModel:       env("IMAGE_OPENAI_MODEL", "gpt-image-1"),
		GeminiModel:       env("IMAGE_GEMINI_MODEL", "gemini-2.5-flash-image"),
		OpenAIUSDPerImage: openAIRate,
		GeminiUSDPerImage: geminiRate,
		MaxPerCall:        perCall,
		MaxBytes:          envInt64("IMAGE_MAX_BYTES", 20<<20),
		RequireApproval:   envBool("IMAGE_REQUIRE_APPROVAL", true),
	}, nil
}
