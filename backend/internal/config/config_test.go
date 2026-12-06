package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadToolDefaults(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ToolHTTPTimeout != 20*time.Second {
		t.Fatalf("ToolHTTPTimeout = %s", cfg.ToolHTTPTimeout)
	}
	if cfg.ToolHTTPMaxBytes != 1<<20 || cfg.ToolResultMaxBytes != 32<<10 {
		t.Fatalf("byte defaults: %d %d", cfg.ToolHTTPMaxBytes, cfg.ToolResultMaxBytes)
	}
	if cfg.ToolAllowPrivateHosts || cfg.MaxToolsPerUser != 20 {
		t.Fatalf("flags: %v %d", cfg.ToolAllowPrivateHosts, cfg.MaxToolsPerUser)
	}
}

func TestLoadToolOverrides(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
	t.Setenv("TOOL_HTTP_TIMEOUT", "5")
	t.Setenv("TOOL_ALLOW_PRIVATE_HOSTS", "true")
	t.Setenv("MAX_TOOLS_PER_USER", "3")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ToolHTTPTimeout != 5*time.Second || !cfg.ToolAllowPrivateHosts || cfg.MaxToolsPerUser != 3 {
		t.Fatalf("overrides not applied: %+v", cfg)
	}
}

func TestLoadPublicAPIDefaultsAndOverrides(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PublicAPIEnabled || cfg.MaxAPIKeysPerUser != 20 {
		t.Fatalf("public API defaults: enabled=%v max=%d, want false/20", cfg.PublicAPIEnabled, cfg.MaxAPIKeysPerUser)
	}

	t.Setenv("PUBLIC_API_ENABLED", "true")
	t.Setenv("MAX_API_KEYS_PER_USER", "7")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.PublicAPIEnabled || cfg.MaxAPIKeysPerUser != 7 {
		t.Fatalf("public API overrides: enabled=%v max=%d, want true/7", cfg.PublicAPIEnabled, cfg.MaxAPIKeysPerUser)
	}

	t.Setenv("MAX_API_KEYS_PER_USER", "not-a-number")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for invalid MAX_API_KEYS_PER_USER")
	}
}

func TestLoadRequiresSecrets(t *testing.T) {
	t.Setenv("APP_PORT", "8080")
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "short")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for short JWT secret")
	}
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Port != "8080" || cfg.GeminiModel != "gemini-2.5-flash" {
		t.Fatalf("defaults not applied: %+v", cfg)
	}

	t.Setenv("PORT", "3000")
	cfgWithPort, err := Load()
	if err != nil || cfgWithPort.Port != "3000" {
		t.Fatalf("PORT not respected: port=%s err=%v", cfgWithPort.Port, err)
	}
	t.Setenv("PORT", "")
	if cfg.ChatInputRate != 0.30 || cfg.ChatOutputRate != 2.50 {
		t.Fatalf("rate defaults: %+v", cfg)
	}
	t.Setenv("CHAT_INPUT_USD_PER_MTOK", "0,5")
	if _, err := Load(); err == nil {
		t.Fatal("expected error for malformed rate override")
	}
}

func TestLoadReadsParentDotenv(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "backend")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("GEMINI_MODEL=from-parent\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
	t.Chdir(sub)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.GeminiModel != "from-parent" {
		t.Fatalf("parent .env not loaded: model = %q", cfg.GeminiModel)
	}
}

func TestLoadAcceptsAnySingleProviderKey(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "sk-test")
	t.Setenv("ANTHROPIC_API_KEY", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("openai-only config must load: %v", err)
	}
	if cfg.OpenAIAPIKey != "sk-test" || cfg.OpenAIBaseURL != "" {
		t.Fatalf("openai key not loaded: %+v", cfg)
	}

	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "ak-test")
	t.Setenv("ANTHROPIC_BASE_URL", "https://proxy.example.com")
	cfg, err = Load()
	if err != nil {
		t.Fatalf("anthropic-only config must load: %v", err)
	}
	if cfg.AnthropicAPIKey != "ak-test" || cfg.AnthropicBaseURL != "https://proxy.example.com" {
		t.Fatalf("anthropic settings not loaded: %+v", cfg)
	}
}

func TestLoadRejectsMissingProviderKeys(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	if _, err := Load(); err == nil {
		t.Fatal("expected error when no provider key is configured")
	}
}

func TestRAGDefaultsDisabled(t *testing.T) {
	os.Unsetenv("RAG_ENABLED")
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RAG.Enabled {
		t.Fatal("RAG must default to disabled")
	}
	if cfg.RAG.EmbeddingModel != "gemini-embedding-001" {
		t.Fatalf("EmbeddingModel = %q", cfg.RAG.EmbeddingModel)
	}
	if cfg.RAG.EmbeddingDims != 768 || cfg.RAG.EmbedBatchSize != 96 {
		t.Fatalf("dims/batch: %d %d", cfg.RAG.EmbeddingDims, cfg.RAG.EmbedBatchSize)
	}
	if cfg.RAG.MaxUploadBytes != 20<<20 {
		t.Fatalf("MaxUploadBytes = %d", cfg.RAG.MaxUploadBytes)
	}
	if cfg.RAG.EmbeddingInputRate != 0.15 {
		t.Fatalf("EmbeddingInputRate = %f", cfg.RAG.EmbeddingInputRate)
	}
	if cfg.RAG.DocumentsBucket != "golem-chatbot-documents" || cfg.RAG.WeaviateURL != "http://localhost:8081" {
		t.Fatalf("infra defaults: %+v", cfg.RAG)
	}
}

func TestRAGEnabledParsesEnv(t *testing.T) {
	t.Setenv("RAG_ENABLED", "true")
	t.Setenv("EMBEDDING_MODEL", "gemini-embedding-001")
	t.Setenv("EMBEDDING_DIMS", "768")
	t.Setenv("MINIO_ENDPOINT", "localhost:9000")
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.RAG.Enabled || cfg.RAG.MinIOEndpoint != "localhost:9000" {
		t.Fatalf("env not parsed: %+v", cfg.RAG)
	}
}

func TestRAGBadDimsFails(t *testing.T) {
	t.Setenv("RAG_ENABLED", "true")
	t.Setenv("EMBEDDING_DIMS", "zero")
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
	if _, err := Load(); err == nil {
		t.Fatal("want error for bad dims")
	}
}

func TestRAGRetrievalDefaults(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RAG.RetrievalAlpha != 0.5 {
		t.Fatalf("RetrievalAlpha = %v", cfg.RAG.RetrievalAlpha)
	}
	if cfg.RAG.RetrieveMult != 4 || cfg.RAG.MaxCandidates != 40 {
		t.Fatalf("retrieve defaults: mult=%d max=%d", cfg.RAG.RetrieveMult, cfg.RAG.MaxCandidates)
	}
	if !cfg.RAG.RerankEnabled || cfg.RAG.RerankModel != "gemini-2.5-flash" {
		t.Fatalf("rerank defaults: %v %q", cfg.RAG.RerankEnabled, cfg.RAG.RerankModel)
	}
	if cfg.RAG.ChunkTargetTokens != 512 || cfg.RAG.ChunkOverlapTokens != 64 {
		t.Fatalf("chunk defaults: %d/%d", cfg.RAG.ChunkTargetTokens, cfg.RAG.ChunkOverlapTokens)
	}
	if cfg.RAG.ExpandBefore != 1 || cfg.RAG.ExpandAfter != 1 {
		t.Fatalf("expand defaults: %d/%d", cfg.RAG.ExpandBefore, cfg.RAG.ExpandAfter)
	}
	if !cfg.RAG.CompactionEnabled || cfg.RAG.CompactionModel != "gemini-2.5-flash" {
		t.Fatalf("compaction defaults: %v %q", cfg.RAG.CompactionEnabled, cfg.RAG.CompactionModel)
	}
	if cfg.RAG.CompactionThreshold != 40000 || cfg.RAG.CompactionKeepRecent != 10 || cfg.RAG.CompactionSummaryTokens != 800 {
		t.Fatalf("compaction budgets: %+v", cfg.RAG)
	}
}

func TestRAGRetrievalOverrides(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
	t.Setenv("RETRIEVAL_ALPHA", "0.7")
	t.Setenv("RETRIEVE_MULT", "2")
	t.Setenv("RERANK_ENABLED", "false")
	t.Setenv("RERANK_MODEL", "gpt-4.1")
	t.Setenv("CHUNK_TARGET_TOKENS", "256")
	t.Setenv("EXPAND_BEFORE", "2")
	t.Setenv("COMPACTION_THRESHOLD_TOKENS", "20000")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RAG.RetrievalAlpha != 0.7 || cfg.RAG.RetrieveMult != 2 {
		t.Fatalf("overrides: %+v", cfg.RAG)
	}
	if cfg.RAG.RerankEnabled || cfg.RAG.RerankModel != "gpt-4.1" {
		t.Fatalf("rerank overrides: %+v", cfg.RAG)
	}
	if cfg.RAG.ChunkTargetTokens != 256 || cfg.RAG.ExpandBefore != 2 || cfg.RAG.CompactionThreshold != 20000 {
		t.Fatalf("budget overrides: %+v", cfg.RAG)
	}
}

func TestRAGBadAlphaFails(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
	t.Setenv("RETRIEVAL_ALPHA", "1.5")
	if _, err := Load(); err == nil {
		t.Fatal("want error for alpha > 1")
	}
}

func TestRAGBadChunkFails(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
	t.Setenv("CHUNK_OVERLAP_TOKENS", "512")
	t.Setenv("CHUNK_TARGET_TOKENS", "256")
	if _, err := Load(); err == nil {
		t.Fatal("want error for overlap >= target")
	}
}

func TestRAGBadCompactionFails(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
	t.Setenv("COMPACTION_THRESHOLD_TOKENS", "0")
	if _, err := Load(); err == nil {
		t.Fatal("want error for non-positive compaction threshold")
	}
}

func TestWigoloConfig(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
	t.Setenv("WIGOLO_URL", "http://wigolo:3333")
	t.Setenv("WIGOLO_API_TOKEN", "test-token")
	t.Setenv("WIGOLO_PATH", "/path/to/dist/index.js")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.WebSearch.Provider != "wigolo" {
		t.Errorf("Provider = %q, want %q", cfg.WebSearch.Provider, "wigolo")
	}
	if cfg.WebSearch.BaseURL != "http://wigolo:3333" {
		t.Errorf("BaseURL = %q, want %q", cfg.WebSearch.BaseURL, "http://wigolo:3333")
	}
	if cfg.WebSearch.APIKey != "test-token" {
		t.Errorf("APIKey = %q, want %q", cfg.WebSearch.APIKey, "test-token")
	}
	if cfg.WebSearch.BinPath != "/path/to/dist/index.js" {
		t.Errorf("BinPath = %q, want %q", cfg.WebSearch.BinPath, "/path/to/dist/index.js")
	}
}

func TestSemanticSearchFlag(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
	if cfg, err := Load(); err != nil || cfg.SemanticSearchEnabled {
		t.Fatalf("default semantic search = %v %v", cfg.SemanticSearchEnabled, err)
	}
	t.Setenv("SEMANTIC_SEARCH_ENABLED", "true")
	cfg, err := Load()
	if err != nil || !cfg.SemanticSearchEnabled {
		t.Fatalf("enabled semantic search = %v %v", cfg.SemanticSearchEnabled, err)
	}
}

func baseVaultEnv(t *testing.T) {
	t.Helper()
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
	t.Setenv("CREDENTIAL_ENCRYPTION_KEY", "")
	t.Setenv("CREDENTIAL_ENCRYPTION_KEY_ID", "")
	t.Setenv("CREDENTIAL_ENCRYPTION_KEY_PREVIOUS", "")
}

func TestLoadVaultKeyDefaultsFallBackToJWT(t *testing.T) {
	baseVaultEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.CredentialKeyFromJWT || cfg.CredentialEncryptionKey != cfg.JWTSecret {
		t.Fatalf("expected JWT fallback, got %+v", cfg)
	}
	if cfg.CredentialEncryptionKeyID != "v0" || len(cfg.CredentialEncryptionKeyPrevious) != 0 {
		t.Fatalf("unexpected defaults: id=%q previous=%d", cfg.CredentialEncryptionKeyID, len(cfg.CredentialEncryptionKeyPrevious))
	}
}

func TestLoadVaultKeyExplicitAndPrevious(t *testing.T) {
	baseVaultEnv(t)
	t.Setenv("CREDENTIAL_ENCRYPTION_KEY", "explicit-vault-secret")
	t.Setenv("CREDENTIAL_ENCRYPTION_KEY_ID", "v2")
	t.Setenv("CREDENTIAL_ENCRYPTION_KEY_PREVIOUS", "v1:secret:with:colons, v0:old-secret ,")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.CredentialKeyFromJWT {
		t.Fatal("explicit key must not be flagged as JWT fallback")
	}
	if cfg.CredentialEncryptionKeyID != "v2" {
		t.Fatalf("id = %q", cfg.CredentialEncryptionKeyID)
	}
	prev := cfg.CredentialEncryptionKeyPrevious
	if len(prev) != 2 || prev[0].ID != "v1" || prev[0].Secret != "secret:with:colons" || prev[1].ID != "v0" || prev[1].Secret != "old-secret" {
		t.Fatalf("previous = %+v", prev)
	}
	if _, err := cfg.VaultRing(); err != nil {
		t.Fatalf("VaultRing: %v", err)
	}
}

func TestLoadVaultKeyRejectsBadPrevious(t *testing.T) {
	for _, bad := range []string{"no-colon-zq81", ":zq81secret", "id:"} {
		baseVaultEnv(t)
		t.Setenv("CREDENTIAL_ENCRYPTION_KEY_PREVIOUS", bad)
		_, err := Load()
		if err == nil {
			t.Fatalf("%q: expected error", bad)
		}
		if strings.Contains(err.Error(), "zq81") {
			t.Fatalf("error must not echo key material: %v", err)
		}
	}
}

func TestLoadVaultKeyRejectsDuplicateID(t *testing.T) {
	baseVaultEnv(t)
	t.Setenv("CREDENTIAL_ENCRYPTION_KEY_ID", "v1")
	t.Setenv("CREDENTIAL_ENCRYPTION_KEY_PREVIOUS", "v1:other")
	if _, err := Load(); err == nil {
		t.Fatal("expected duplicate key id error")
	}
}

func TestLoadReadyCheckTimeout(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")

	cfg, err := Load()
	if err != nil || cfg.ReadyCheckTimeout != 2*time.Second {
		t.Fatalf("default = %v %v", cfg.ReadyCheckTimeout, err)
	}
	t.Setenv("READY_CHECK_TIMEOUT", "750ms")
	cfg, err = Load()
	if err != nil || cfg.ReadyCheckTimeout != 750*time.Millisecond {
		t.Fatalf("override = %v %v", cfg.ReadyCheckTimeout, err)
	}
	for _, bad := range []string{"soon", "0s", "-1s"} {
		t.Setenv("READY_CHECK_TIMEOUT", bad)
		if _, err := Load(); err == nil {
			t.Fatalf("READY_CHECK_TIMEOUT=%q accepted", bad)
		}
	}
}

func TestLoadMetricsConfig(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
	cfg, err := Load()
	if err != nil || cfg.MetricsEnabled || cfg.MetricsToken != "" {
		t.Fatalf("defaults = %v %q %v", cfg.MetricsEnabled, cfg.MetricsToken, err)
	}
	t.Setenv("METRICS_ENABLED", "true")
	t.Setenv("METRICS_TOKEN", "tok")
	cfg, err = Load()
	if err != nil || !cfg.MetricsEnabled || cfg.MetricsToken != "tok" {
		t.Fatalf("override = %v %q %v", cfg.MetricsEnabled, cfg.MetricsToken, err)
	}
}

func budgetEnv(t *testing.T) {
	baseVaultEnv(t)
}

func TestLoadBudgetDefaultsAreUnlimited(t *testing.T) {
	budgetEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := BudgetConfig{WarnPercent: 80}
	if cfg.Budget != want {
		t.Fatalf("Budget = %+v, want %+v", cfg.Budget, want)
	}
}

func TestLoadBudgetOverrides(t *testing.T) {
	budgetEnv(t)
	t.Setenv("BUDGET_DEFAULT_DAILY_TOKENS", "1000")
	t.Setenv("BUDGET_DEFAULT_MONTHLY_TOKENS", "25000")
	t.Setenv("BUDGET_DEFAULT_DAILY_USD", "1.5")
	t.Setenv("BUDGET_DEFAULT_MONTHLY_USD", "20")
	t.Setenv("BUDGET_WARN_PERCENT", "90")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := BudgetConfig{DailyTokens: 1000, MonthlyTokens: 25000, DailyMicroUSD: 1_500_000, MonthlyMicroUSD: 20_000_000, WarnPercent: 90}
	if cfg.Budget != want {
		t.Fatalf("Budget = %+v, want %+v", cfg.Budget, want)
	}
}

func TestLoadBudgetRejectsBadValues(t *testing.T) {
	for _, tc := range []struct{ key, val string }{
		{"BUDGET_DEFAULT_DAILY_TOKENS", "-1"},
		{"BUDGET_DEFAULT_MONTHLY_TOKENS", "lots"},
		{"BUDGET_DEFAULT_DAILY_USD", "-0.5"},
		{"BUDGET_DEFAULT_MONTHLY_USD", "NaN"},
		{"BUDGET_WARN_PERCENT", "0"},
		{"BUDGET_WARN_PERCENT", "101"},
		{"BUDGET_WARN_PERCENT", "x"},
	} {
		t.Run(tc.key+"="+tc.val, func(t *testing.T) {
			budgetEnv(t)
			t.Setenv(tc.key, tc.val)
			if _, err := Load(); err == nil {
				t.Fatalf("%s=%s should be rejected", tc.key, tc.val)
			}
		})
	}
}

func TestLoadGolemSeamDefaultsAndOverrides(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ModerationEnabled || len(cfg.ModerationPatterns) != 0 || cfg.OpenAIReplayReasoning ||
		cfg.ToolSearchThreshold != 30 || cfg.ToolSearchLimit != 0 {
		t.Fatalf("defaults: %+v", cfg)
	}
	t.Setenv("MODERATION_ENABLED", "true")
	t.Setenv("MODERATION_BLOCKED_PATTERNS", " foo , ,bar\\d+ ")
	t.Setenv("TOOL_SEARCH_THRESHOLD", "0")
	t.Setenv("TOOL_SEARCH_LIMIT", "8")
	t.Setenv("OPENAI_REPLAY_REASONING", "true")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.ModerationEnabled || len(cfg.ModerationPatterns) != 2 || cfg.ModerationPatterns[1] != `bar\d+` ||
		cfg.ToolSearchThreshold != 0 || cfg.ToolSearchLimit != 8 || !cfg.OpenAIReplayReasoning {
		t.Fatalf("overrides: %+v", cfg)
	}
}

func researchEnv(t *testing.T) {
	t.Helper()
	t.Setenv("DATABASE_URL", "postgres://localhost/gc")
	t.Setenv("JWT_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("GEMINI_API_KEY", "k")
}

func TestResearchDefaults(t *testing.T) {
	researchEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.ResearchEnabled || cfg.ResearchConcurrency != 1 || cfg.ResearchMaxActivePerUser != 2 ||
		cfg.ResearchMaxSources != 10 || cfg.ResearchMaxSubQueries != 5 {
		t.Fatalf("defaults: %+v", cfg)
	}
	if cfg.ResearchMaxTokens != 400_000 || cfg.ResearchMaxMicroUSD != 2_000_000 {
		t.Fatalf("per-run caps: %d tokens, %d micro-USD", cfg.ResearchMaxTokens, cfg.ResearchMaxMicroUSD)
	}
}

func TestResearchOverrides(t *testing.T) {
	researchEnv(t)
	t.Setenv("RESEARCH_ENABLED", "false")
	t.Setenv("RESEARCH_MAX_TOKENS_PER_RUN", "0")
	t.Setenv("RESEARCH_MAX_USD_PER_RUN", "0.5")
	t.Setenv("RESEARCH_MAX_SOURCES", "4")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ResearchEnabled || cfg.ResearchMaxTokens != 0 || cfg.ResearchMaxMicroUSD != 500_000 || cfg.ResearchMaxSources != 4 {
		t.Fatalf("overrides: %+v", cfg)
	}
}

func TestResearchBadCapsFail(t *testing.T) {
	for _, kv := range [][2]string{{"RESEARCH_MAX_USD_PER_RUN", "-1"}, {"RESEARCH_MAX_USD_PER_RUN", "abc"}, {"RESEARCH_MAX_TOKENS_PER_RUN", "-5"}} {
		researchEnv(t)
		t.Setenv(kv[0], kv[1])
		if _, err := Load(); err == nil {
			t.Fatalf("%s=%s must fail", kv[0], kv[1])
		}
	}
}
