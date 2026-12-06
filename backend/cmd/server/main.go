package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"
	// Embedded tz database: routine schedules are evaluated in IANA zones
	// (Europe/Berlin, ...), and container images often ship without
	// /usr/share/zoneinfo. Blank import only.
	_ "time/tzdata"

	"github.com/abubakarsiddik31/golem"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/auth/oauth"
	"github.com/abubakarsiddik31/golem-chatbot/internal/chat"
	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/cost"
	"github.com/abubakarsiddik31/golem-chatbot/internal/health"
	"github.com/abubakarsiddik31/golem-chatbot/internal/httpapi"
	"github.com/abubakarsiddik31/golem-chatbot/internal/ingest"
	"github.com/abubakarsiddik31/golem-chatbot/internal/mailer"
	"github.com/abubakarsiddik31/golem-chatbot/internal/rag"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/telemetry"
	"github.com/abubakarsiddik31/golem-chatbot/internal/voice"
	"github.com/abubakarsiddik31/golem-chatbot/internal/weaviate"
	"github.com/abubakarsiddik31/golem-chatbot/internal/websearch"
	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/pdfextract"
)

// version is stamped into trace resources; override with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	sub, rest, handled, err := dispatch(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if handled {
		os.Exit(runSubcommand(sub, rest))
	}

	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := config.Load()
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := storage.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Error("database", "err", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := storage.Migrate(ctx, pool); err != nil {
		log.Error("migrate", "err", err)
		os.Exit(1)
	}

	vaultRing, err := cfg.VaultRing()
	if err != nil {
		log.Error("vault", "err", err)
		os.Exit(1)
	}
	if cfg.CredentialKeyFromJWT {
		log.Warn("CREDENTIAL_ENCRYPTION_KEY is unset: the credentials vault key is derived from JWT_SECRET, so rotating JWT_SECRET would make stored credentials unreadable; set CREDENTIAL_ENCRYPTION_KEY explicitly")
	}

	modelCatalog := storage.NewModelCatalog(pool)
	if rows, err := modelCatalog.List(ctx); err == nil && len(rows) > 0 {
		specs := make([]chat.ModelSpec, 0, len(rows))
		for _, m := range rows {
			if !m.Enabled {
				continue
			}
			specs = append(specs, chat.ModelSpec{
				ID: m.ID, Provider: m.Provider, Label: m.Label,
				InputPerM: m.InputPerM, OutputPerM: m.OutputPerM,
				Capabilities: decodeCapabilities(m.Capabilities),
			})
		}
		chat.SetCatalog(specs)
		log.Info("model catalog loaded", "models", len(specs))
	}

	users := storage.NewUsers(pool)
	refresh := storage.NewRefreshTokens(pool)
	svc, err := auth.NewService(users, refresh, storage.NewOAuthIdentities(pool), cfg.JWTSecret)
	if err != nil {
		log.Error("auth", "err", err)
		os.Exit(1)
	}
	if len(cfg.AdminEmails) > 0 {
		svc.SetAdminEmails(cfg.AdminEmails)
	}
	svc.SetAuthTokens(storage.NewAuthTokens(pool))
	svc.SetEmailVerificationRequired(cfg.EmailVerificationRequired)
	authMailer := mailer.NewAsync(mailer.New(mailer.Config{
		Host: cfg.SMTP.Host, Port: cfg.SMTP.Port, User: cfg.SMTP.User, Pass: cfg.SMTP.Pass,
		From: cfg.SMTP.From, ImplicitTLS: cfg.SMTP.ImplicitTLS, AllowPlaintext: cfg.SMTP.AllowPlaintext,
	}, log, cfg.EmailLogLinks), 128)
	defer authMailer.Close()
	tokens, err := auth.NewTokenMaker(cfg.JWTSecret)
	if err != nil {
		log.Error("auth", "err", err)
		os.Exit(1)
	}

	tracing, err := telemetry.Setup(ctx, cfg.TracingEnabled, version, log)
	if err != nil {
		log.Warn("tracing disabled: setup failed", "err", err)
		tracing, _ = telemetry.Setup(ctx, false, version, log)
	}
	if tracing.Enabled() {
		log.Info("tracing enabled")
	}
	defer func() { _ = tracing.Shutdown(context.Background()) }()

	modelKeys := chat.ProviderKeys{
		Gemini: cfg.GeminiAPIKey, GeminiBaseURL: cfg.GeminiBaseURL,
		OpenAI: cfg.OpenAIAPIKey, OpenAIBaseURL: cfg.OpenAIBaseURL,
		Anthropic: cfg.AnthropicAPIKey, AnthropicBaseURL: cfg.AnthropicBaseURL,
		OpenAIReplayReasoning: cfg.OpenAIReplayReasoning,
	}
	registry := chat.NewModelRegistry(modelKeys)
	agent, err := chat.New(registry, golem.UsageLimit{Requests: 25, TotalTokens: 300_000}, chat.ToolEnv{
		HTTPTimeout:       cfg.ToolHTTPTimeout,
		HTTPMaxBytes:      cfg.ToolHTTPMaxBytes,
		ResultMaxBytes:    cfg.ToolResultMaxBytes,
		AllowPrivateHosts: cfg.ToolAllowPrivateHosts,
	})
	if err != nil {
		log.Error("agent", "err", err)
		os.Exit(1)
	}
	if t := tracing.Agent(); t != nil {
		agent = agent.WithTracer(t)
	}

	var sttProvider voice.Transcriber
	var ttsProvider voice.Synthesizer
	var mediaSTT *voice.MediaTranscriber
	// mediaGate is bound once the HTTP server exists: the budget check lives
	// there, and the ingestion worker starts first.
	var mediaGate atomic.Pointer[func(context.Context, string) error]
	if cfg.Voice.Enabled() {
		vp := voice.NewOpenAI(cfg.Voice, nil)
		sttProvider, ttsProvider = vp.STT(), vp.TTS()
		log.Info("voice enabled", "stt", cfg.Voice.STTModel, "tts", cfg.Voice.TTSModel)
		if cfg.Voice.TranscribeEnabled() {
			mediaSTT = voice.NewMediaTranscriber(sttProvider, voice.MediaConfig{
				FFmpeg:       voice.LookFFmpeg(cfg.Voice.FFmpegPath),
				ChunkSeconds: cfg.Voice.ChunkSeconds,
				MaxSeconds:   cfg.Voice.MaxMediaMinutes * 60,
			}, func(ctx context.Context, userID string) error {
				if g := mediaGate.Load(); g != nil {
					return (*g)(ctx, userID)
				}
				return nil
			})
			log.Info("media transcription enabled", "chunking", mediaSTT.ChunkingAvailable())
		}
	}

	// The RAG stack boots only when explicitly enabled: embedder, vector
	// store, and object store all need the rag compose profile running.
	var ragSearch httpapi.RagSearchFunc
	var ragRunner httpapi.RagRunner
	var ragEmbedder *rag.Embedder
	docStore := storage.NewDocuments(pool)
	var ingestWake func()
	var startIngest func(rates cost.Table)
	// ingestWorkerRef holds the queue worker so the HTTP server's budget
	// gate can be attached once it exists (the worker starts first).
	var ingestWorkerRef atomic.Pointer[ingest.Worker]
	// Build the external stores even when RAG serving is off: account
	// deletion must still be able to remove originals and vectors from a
	// previously enabled deployment. Connections are lazy.
	vs := weaviate.New(cfg.RAG.WeaviateURL, cfg.RAG.EmbeddingDims, nil)
	vectors := rag.VectorStore(vs)
	var objects storage.ObjectStore
	if cfg.RAG.MinIOEndpoint != "" {
		objs, err := storage.NewMinIOStore(cfg.RAG.MinIOEndpoint, cfg.RAG.MinIOAccessKey,
			cfg.RAG.MinIOSecretKey, cfg.RAG.DocumentsBucket, cfg.RAG.MinIOUseSSL)
		if err != nil {
			log.Warn("object store unavailable", "err", err)
		} else {
			objects = objs
		}
	}
	if cfg.RAG.Enabled {
		if cfg.GeminiAPIKey == "" {
			log.Error("rag", "err", "RAG_ENABLED requires GEMINI_API_KEY for embeddings")
			os.Exit(1)
		}
		embedder, err := rag.NewEmbedder(cfg.GeminiAPIKey, cfg.RAG.EmbeddingModel, cfg.RAG.EmbeddingDims, cfg.RAG.EmbedBatchSize)
		if err != nil {
			log.Error("rag embedder", "err", err)
			os.Exit(1)
		}
		ragEmbedder = embedder
		if err := vs.EnsureCollection(ctx); err != nil {
			log.Error("rag weaviate", "err", err)
			os.Exit(1)
		}
		objs, ok := objects.(*storage.MinIOStore)
		if !ok {
			log.Error("rag minio", "err", "object store not configured")
			os.Exit(1)
		}
		if err := objs.EnsureBucket(ctx); err != nil {
			log.Error("rag minio bucket", "err", err)
			os.Exit(1)
		}
		svc := rag.NewService(embedder, vs, objs)
		if mediaSTT != nil {
			svc.WithTranscriber(mediaSTT)
		}
		svc.WithTuning(cfg.RAG.RetrievalAlpha, cfg.RAG.RetrieveMult, cfg.RAG.MaxCandidates, cfg.RAG.ExpandBefore, cfg.RAG.ExpandAfter, cfg.RAG.ChunkTargetTokens, cfg.RAG.ChunkOverlapTokens)
		if cfg.RAG.RerankEnabled {
			if client, err := registry.Resolve(chat.RunSpec{Model: cfg.RAG.RerankModel}); err != nil {
				log.Warn("rerank disabled: model unresolvable", "model", cfg.RAG.RerankModel, "err", err)
			} else {
				svc.WithRanker(rag.NewRanker(client, cfg.RAG.RerankModel))
			}
		}
		if cfg.RAG.OCRModel != "" {
			if client, err := registry.Resolve(chat.RunSpec{Model: cfg.RAG.OCRModel}); err != nil {
				log.Warn("ocr disabled: model unresolvable", "model", cfg.RAG.OCRModel, "err", err)
			} else if eng, err := pdfextract.NewModelOCR(client); err != nil {
				log.Warn("ocr disabled", "err", err)
			} else {
				svc.WithOCR(eng)
				log.Info("ocr enabled", "model", cfg.RAG.OCRModel)
			}
		}
		ragSearch = func(ctx context.Context, userID, query string, k int, docIDs []string) ([]rag.Scored, rag.UsageReport, error) {
			return svc.Search(ctx, userID, query, rag.SearchOptions{TopK: k, DocIDs: docIDs})
		}
		ragRunner = svc
		startIngest = func(rates cost.Table) {
			usageStore := storage.NewUsage(pool)
			worker := ingest.NewWorker(docStore, svc, func(ctx context.Context, doc storage.Document, u rag.EmbedUsage) {
				id := doc.ID
				if u.OCRIn > 0 || u.OCROut > 0 {
					_ = usageStore.Add(ctx, storage.UsageEvent{
						UserID: doc.UserID, Kind: "ocr", Model: cfg.RAG.OCRModel, DocumentID: &id,
						InputTokens: u.OCRIn, OutputTokens: u.OCROut,
						CostMicros: rates.RatesFor(cfg.RAG.OCRModel).ChatCostMicros(u.OCRIn, u.OCROut),
					})
				}
				if u.STTSeconds > 0 {
					_ = usageStore.Add(ctx, storage.UsageEvent{
						UserID: doc.UserID, Kind: "stt", Model: u.STTModel, DocumentID: &id,
						OutputTokens: 0, Requests: 1, Estimated: true,
						CostMicros: cfg.Voice.STTCostMicros(u.STTSeconds),
					})
				}
				if u.InputTokens == 0 {
					return
				}
				_ = usageStore.Add(ctx, storage.UsageEvent{
					UserID: doc.UserID, Kind: "embedding", Model: cfg.RAG.EmbeddingModel, DocumentID: &id,
					InputTokens: u.InputTokens, Estimated: u.Estimated,
					CostMicros: rates.RatesFor(cfg.RAG.EmbeddingModel).ChatCostMicros(u.InputTokens, 0),
				})
			}, ingest.Config{
				MaxAttempts: cfg.RAG.IngestMaxAttempts, Workers: cfg.RAG.IngestWorkers, BackoffBase: cfg.RAG.IngestBackoffBase,
			}, log)
			ingestWake = worker.Wake
			ingestWorkerRef.Store(worker)
			go worker.Run(ctx)
			sweeper := &ingest.Sweeper{Docs: docStore, Vectors: vs, Objects: objs, Images: storage.NewImages(pool), Audio: storage.NewAudioClips(pool), Grace: time.Hour, Log: log}
			go sweeper.Run(ctx, 6*time.Hour)
		}
		log.Info("rag enabled", "model", cfg.RAG.EmbeddingModel, "weaviate", cfg.RAG.WeaviateURL, "minio", cfg.RAG.MinIOEndpoint)
	}

	var semanticEmbedder httpapi.MessageEmbedder
	if cfg.SemanticSearchEnabled {
		if cfg.GeminiAPIKey == "" {
			log.Warn("semantic search disabled: GEMINI_API_KEY is required")
		} else {
			if ragEmbedder == nil {
				built, err := rag.NewEmbedder(cfg.GeminiAPIKey, cfg.RAG.EmbeddingModel, cfg.RAG.EmbeddingDims, cfg.RAG.EmbedBatchSize)
				if err != nil {
					log.Warn("semantic search disabled: embedder unavailable", "err", err)
				} else {
					ragEmbedder = built
				}
			}
			if ragEmbedder != nil {
				semanticEmbedder = ragEmbedder
				log.Info("semantic message search enabled", "model", cfg.RAG.EmbeddingModel)
			}
		}
	}

	// Compaction benefits every long thread, not just RAG runs, so the
	// compactor builds whenever its model resolves — independent of the
	// RAG-enabled gate above.
	var compactor *chat.Compactor
	if cfg.RAG.CompactionEnabled {
		if client, err := registry.Resolve(chat.RunSpec{Model: cfg.RAG.CompactionModel}); err != nil {
			log.Warn("compaction disabled: model unresolvable", "model", cfg.RAG.CompactionModel, "err", err)
		} else {
			compactor = chat.NewCompactor(client, cfg.RAG.CompactionModel, cfg.RAG.CompactionThreshold, cfg.RAG.CompactionKeepRecent, cfg.RAG.CompactionSummaryTokens)
		}
	}

	var webSearch websearch.Searcher
	if cfg.WebSearch.Enabled() {
		webSearch = websearch.New(cfg.WebSearch)
		log.Info("web search enabled", "provider", cfg.WebSearch.Provider)
	}

	// Images need object storage for the bytes. Probe (and create) the bucket
	// when RAG has not already, so a missing MinIO turns the feature off
	// instead of failing every generation.
	var imageStore httpapi.ImageStore
	if !cfg.Image.Disabled && objects != nil {
		ready := true
		if minioStore, ok := objects.(*storage.MinIOStore); ok && !cfg.RAG.Enabled {
			probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if err := minioStore.EnsureBucket(probeCtx); err != nil {
				log.Warn("image generation off: object store unavailable", "err", err)
				ready = false
			}
			cancel()
		}
		if ready {
			imageStore = storage.NewImages(pool)
			log.Info("image generation available", "openai", cfg.Image.OpenAIModel, "gemini", cfg.Image.GeminiModel)
		}
	}

	// Voice messages keep their recordings in the object store and need an
	// STT provider to be useful, so both gate the feature.
	var audioStore httpapi.AudioStore
	if sttProvider != nil && objects != nil {
		ready := true
		if minioStore, ok := objects.(*storage.MinIOStore); ok && !cfg.RAG.Enabled {
			probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if err := minioStore.EnsureBucket(probeCtx); err != nil {
				log.Warn("voice messages off: object store unavailable", "err", err)
				ready = false
			}
			cancel()
		}
		if ready {
			audioStore = storage.NewAudioClips(pool)
		}
	}

	// Per-model ledger rates from the catalog; the env rates stay as the
	// fallback for models without a catalog entry.
	byModel := make(map[string]cost.Rates, len(chat.Catalog())+1)
	for _, m := range chat.Catalog() {
		byModel[m.ID] = cost.Rates{ChatInputPerM: m.InputPerM, ChatOutputPerM: m.OutputPerM}
	}
	if cfg.RAG.Enabled || cfg.SemanticSearchEnabled {
		byModel[cfg.RAG.EmbeddingModel] = cost.Rates{ChatInputPerM: cfg.RAG.EmbeddingInputRate}
	}
	rates := cost.Table{
		Default: cost.Rates{ChatInputPerM: cfg.ChatInputRate, ChatOutputPerM: cfg.ChatOutputRate},
		ByModel: byModel,
	}
	if startIngest != nil {
		startIngest(rates)
	}
	var titles httpapi.TitleGenerator
	if cfg.TitleModel != "" {
		titles = chat.NewTitleGenerator(registry, cfg.TitleModel)
	}
	var memoryCapture httpapi.MemoryExtractor
	if cfg.MemoryCaptureModel != "" {
		memoryCapture = chat.NewMemoryExtractor(registry, cfg.MemoryCaptureModel)
	}

	usageStore := storage.NewUsage(pool)

	readyChecks := []health.Check{
		{Name: "postgres", Hard: true, Ping: pool.Ping},
		{Name: "weaviate", Hard: cfg.RAG.Enabled, Ping: vs.Ready},
		{Name: "minio", Hard: cfg.RAG.Enabled},
	}
	if minioStore, ok := objects.(*storage.MinIOStore); ok {
		readyChecks[2].Ping = minioStore.Ping
	}

	readyChecker := health.NewChecker(readyChecks, cfg.ReadyCheckTimeout, 2*time.Second)
	var metrics *telemetry.Metrics
	if cfg.MetricsEnabled {
		metrics = telemetry.NewMetrics()
		metrics.RegisterDependencies(readyChecker)
		metrics.RegisterQueueDepth(storage.NewBotRuns(pool).CountQueued, 5*time.Second, 2*time.Second)
		go refreshReadiness(ctx, readyChecker, 15*time.Second)
	}

	// Optional golem seams: moderation guards (off unless enabled with
	// patterns), tool search for large catalogs, and the SummarizeHistory net.
	agentOpts := chat.AgentOptions{
		ToolSearchThreshold: cfg.ToolSearchThreshold,
		ToolSearchLimit:     cfg.ToolSearchLimit,
	}
	if cfg.ModerationEnabled {
		mod, err := chat.NewPatternModeration(cfg.ModerationPatterns)
		if err != nil {
			log.Error("moderation", "err", err)
			os.Exit(1)
		}
		if mod == nil {
			log.Warn("MODERATION_ENABLED is set but MODERATION_BLOCKED_PATTERNS is empty; moderation stays off")
		}
		agentOpts.Moderation = mod
	}
	if compactor != nil {
		usageStore := storage.NewUsage(pool)
		agentOpts.Compaction = compactor
		agentOpts.CompactionMeter = func(ctx context.Context, userID, convID string, u model.Usage) {
			cm := compactor.ModelName()
			ev := storage.UsageEvent{
				UserID: userID, Kind: "compaction", Model: cm,
				InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
				CostMicros: rates.RatesFor(cm).ChatCostMicros(u.InputTokens, u.OutputTokens),
			}
			if convID != "" {
				ev.ConversationID = &convID
			}
			_ = usageStore.Add(ctx, ev)
		}
	}
	agent.Configure(agentOpts)

	botSrv, handler := httpapi.NewServerWithRunner(httpapi.ServerDeps{
		Cfg:              cfg,
		Log:              log,
		Auth:             svc,
		Tokens:           tokens,
		Mailer:           authMailer,
		OAuth:            oauthProviders(cfg),
		Convos:           storage.NewConversations(pool),
		Prompts:          storage.NewSavedPrompts(pool),
		Skills:           storage.NewSkills(pool),
		Msgs:             storage.NewMessages(pool),
		Feedback:         storage.NewFeedback(pool),
		MessageSearch:    storage.NewMessageSearch(pool),
		UserProviderKeys: storage.NewUserProviderKeys(pool),
		ProviderSettings: storage.NewProviderSettings(pool),
		AppSettings:      storage.NewAppSettings(pool),
		Titles:           titles,
		MemoryCapture:    memoryCapture,
		Shares:           storage.NewShares(pool),
		Profiles:         users,
		Users:            users,
		Memories:         storage.NewMemories(pool),
		Usage:            usageStore,
		Spend:            usageStore,
		Budgets:          storage.NewBudgets(pool),
		Tools:            storage.NewTools(pool),
		Pending:          storage.NewPendingCalls(pool),
		Bots:             storage.NewBots(pool),
		BotMemories:      storage.NewBotMemories(pool),
		BotFiles:         storage.NewBotFiles(pool),
		BotRuns:          storage.NewBotRuns(pool),
		BotNotifications: storage.NewBotNotifications(pool),
		UserLookup:       users,
		BotRoutines:      storage.NewBotRoutines(pool),
		BotWork:          storage.NewBotWork(pool),
		Research:         storage.NewResearchRuns(pool),
		Agent:            agent,
		Rates:            rates,
		ModelKeys:        modelKeys,
		RagSearch:        ragSearch,
		WebSearch:        webSearch,
		STT:              sttProvider,
		TTS:              ttsProvider,
		Compactor:        compactor,
		RAG:              ragRunner,
		Docs:             docStore,
		IngestWake:       ingestWake,
		Projects:         storage.NewProjects(pool),
		Workflows:        storage.NewWorkflows(pool).WithMaxVersions(cfg.MaxWorkflowVersions),
		MCPServers:       storage.NewMCPServers(pool),
		Audits:           storage.NewAudits(pool),
		APIKeys:          storage.NewAPIKeys(pool),
		Vault:            vaultRing,
		Vectors:          vectors,
		Objects:          objects,
		Images:           imageStore,
		ConnectorItems:   storage.NewConnectorItems(pool),
		ConnectorDigests: storage.NewConnectorDigests(pool),
		SlackLinks:       storage.NewSlackLinks(pool),
		ConnectorThreads: storage.NewConnectorThreads(pool),
		Audio:            audioStore,
		Account:          storage.NewAccounts(pool),
		Ready:            readyChecker,
		Metrics:          metrics,
		Tracing:          tracing,
		SemanticEmbedder: semanticEmbedder,
	})
	gate := botSrv.MediaBudgetGate
	mediaGate.Store(&gate)
	// Ingestion spends OCR/embedding tokens, so the queue worker defers
	// documents whose owner is suspended or over budget (S-04).
	if worker := ingestWorkerRef.Load(); worker != nil {
		worker.SetGate(botSrv.BudgetBlocked)
	}
	srv := &http.Server{Addr: ":" + cfg.Port, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	log.Info("listening", "port", cfg.Port)

	// The bot runner shares the signal context: SIGINT/SIGTERM stops
	// claiming, cancels in-flight runs (parked ones keep their rows for
	// the next boot's recovery), then the HTTP shutdown below follows.
	if cfg.BotRunnerEnabled {
		botSrv.StartBotRunner(ctx)
		log.Info("bot runner started", "concurrency", cfg.BotRunnerConcurrency,
			"poll_interval", cfg.BotRunnerPollInterval.String())
	}
	if cfg.ResearchEnabled {
		botSrv.StartResearchRunner(ctx)
		log.Info("research runner started", "concurrency", cfg.ResearchConcurrency)
	}
	if cfg.WorkflowSchedulerEnabled {
		botSrv.StartWorkflowScheduler(ctx)
		log.Info("workflow scheduler started", "tick", cfg.WorkflowSchedulerTickInterval.String())
	}

	select {
	case err := <-errCh:
		log.Error("server", "err", err)
		os.Exit(1)
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("shutdown", "err", err)
	}
	log.Info("stopped")
}

// refreshReadiness keeps the dependency gauge fresh when nothing else is
// polling /readyz. It goes through the checker, so it shares the cache and
// coalescing with real readiness requests.
func refreshReadiness(ctx context.Context, checker *health.Checker, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		checker.Report(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// oauthProviders builds the configured social-login providers in display
// order. Unconfigured providers are omitted; with none set the server
// offers password auth only.
func oauthProviders(cfg config.Config) []*oauth.Provider {
	callback := func(id string) string {
		return cfg.OAuth.RedirectBase + "/api/auth/oauth/" + id + "/callback"
	}
	var providers []*oauth.Provider
	if cfg.OAuth.Google.Enabled() {
		providers = append(providers, oauth.Google(
			cfg.OAuth.Google.ClientID, cfg.OAuth.Google.Secret, callback("google")))
	}
	if cfg.OAuth.GitHub.Enabled() {
		providers = append(providers, oauth.GitHub(
			cfg.OAuth.GitHub.ClientID, cfg.OAuth.GitHub.Secret, callback("github")))
	}
	return providers
}

func decodeCapabilities(raw []byte) map[string]bool {
	if len(raw) == 0 {
		return nil
	}
	var caps map[string]bool
	if json.Unmarshal(raw, &caps) != nil {
		return nil
	}
	return caps
}
