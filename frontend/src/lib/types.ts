export interface User { id: string; email: string; role?: "admin" | "user" | string }
export interface OAuthProvider { id: string; name: string }
export interface SharedThread { title: string; messages: ChatMessage[] }
export interface Conversation {
  id: string; title: string; createdAt: string; updatedAt: string;
  model: string; temperature: number | null; topP?: number | null;
  maxOutputTokens?: number; reasoning?: "low" | "medium" | "high" | "";
  systemPrompt: string; ragEnabled: boolean;
  botId?: string | null; activeLeafId?: string | null;
  pinnedAt?: string | null; archivedAt?: string | null;
  titleSource?: "heuristic" | "manual" | string;
}
export interface SavedPrompt { id: string; title: string; body: string; createdAt: string; updatedAt: string }
export interface SavedPromptsResponse { prompts: SavedPrompt[] }
/** A saved piece of know-how: when to use it (description) and markdown steps. */
export interface Skill {
  id: string; name: string; description: string; steps: string;
  source: "user" | "bot"; enabled: boolean; createdAt: string; updatedAt: string;
}
export interface SkillsResponse { skills: Skill[]; limit: number }
export interface ModelInfo {
  id: string;
  label: string;
  provider: string;
  capabilities?: Record<string, boolean>;
}
export interface ModelsResponse { default: string; models: ModelInfo[]; semanticSearch?: boolean }
export interface ConversationSettings {
  model: string;
  temperature: number | null;
  topP: number | null;
  maxOutputTokens: number;
  reasoning: "low" | "medium" | "high" | "";
  systemPrompt: string;
  ragEnabled: boolean;
}
export interface MessageUsage { inputTokens: number; outputTokens: number; costUsd: number; model: string }
/** A recorded voice message sent with a user message. */
export interface AudioClip {
  id: string;
  mime: string;
  durationMs: number;
  transcript: string;
  sizeBytes?: number;
}
export interface ChatMessage {
  id: string; role: "user" | "assistant"; content: string;
  truncated: boolean; createdAt: string;
  streaming?: boolean; error?: string;
  images?: { mediaType: string; dataUrl: string }[];
  audio?: AudioClip[];
  /** Gallery images the run created before this answer. */
  generatedImages?: { id: string }[];
  usage?: MessageUsage;
  sources?: Source[];
  branch?: { count: number; index: number; ids: string[] };
  replyToId?: string;
  quoteText?: string;
  feedback?: "up" | "down";
}

export interface Source {
  documentId: string;
  title: string;
  heading: string;
  page: number;
  snippet: string;
  score: number;
  url?: string;
  kind?: string;
}
export interface UsageTotalsRow { kind: string; model: string; inputTokens: number; outputTokens: number; requests: number; costUsd: number }
export interface UsageDailyRow { day: string; inputTokens: number; outputTokens: number; costUsd: number }
export interface SearchProviderCount { provider: string; count: number }
export interface SearchDailyCount { day: string; count: number }
export interface SearchQueryItem {
  id: string;
  query: string;
  kind: string;
  provider: string;
  resultsCount: number;
  durationMs?: number;
  createdAt: string;
  conversationId?: string;
}
export interface SearchQueryCount { query: string; count: number }
export interface SearchAnalysis {
  totalQueries: number;
  webQueries: number;
  docQueries: number;
  byProvider: SearchProviderCount[];
  daily: SearchDailyCount[];
  recent: SearchQueryItem[];
  topQueries: SearchQueryCount[];
}
export interface ToolCount {
  toolName: string;
  count: number;
}
export interface ToolAnalysis {
  totalExecutions: number;
  sandboxExecutions: number;
  successCount: number;
  failedCount: number;
  avgDurationMs: number;
  byTool: ToolCount[];
}
export interface UsageSummary {
  totals: UsageTotalsRow[];
  daily: UsageDailyRow[];
  documents?: UsageDocumentRow[];
  searches?: SearchAnalysis;
  tools?: ToolAnalysis;
}

export interface ToolParam {
  name: string;
  in: "path" | "query";
  type: "string" | "number" | "boolean";
  required: boolean;
  description: string;
}

export interface UserTool {
  id: string;
  name: string;
  description: string;
  method: string;
  urlTemplate: string;
  params: ToolParam[];
  bodyTemplate: string;
  headers: Record<string, string>;
  requireApproval: boolean;
  enabled: boolean;
  createdAt: string;
  updatedAt: string;
}

export interface PendingApproval {
  callId: string;
  toolName: string;
  args: unknown;
  reason: string;
}

export interface DocumentRec {
  id: string;
  filename: string;
  mime: string;
  sizeBytes: number;
  status: "pending" | "processing" | "ready" | "failed";
  error?: string;
  chunkCount: number;
  createdAt: string;
  projectId?: string;
  attempts?: number;
  /** 0-100 transcription progress while a media document is processing. */
  progress?: number;
}

export interface UsageDocumentRow {
  documentId: string;
  filename: string;
  inputTokens: number;
  costUsd: number;
}

export interface WorkflowNode {
  id: string;
  type: string;
  name: string;
  position: { x: number; y: number };
  data: Record<string, unknown>;
}

export interface WorkflowEdge {
  id: string;
  source: string;
  target: string;
  sourceHandle?: string;
  targetHandle?: string;
}

export interface Workflow {
  id: string;
  name: string;
  description: string;
  triggerType: string;
  webhookSlug?: string | null;
  webhookSecret?: string;
  nodes: WorkflowNode[];
  edges: WorkflowEdge[];
  exposeAsTool: boolean;
  toolName: string;
  toolDescription: string;
  toolRequireApproval?: boolean;
  isActive: boolean;
  createdAt: string;
  updatedAt: string;
  /** Cron (5 fields) for triggerType "schedule"; evaluated in scheduleTimezone. */
  scheduleCron?: string;
  scheduleTimezone?: string;
  nextRunAt?: string | null;
  /** Current graph version; every graph edit creates a new one. */
  version?: number;
  /** Built-in template this workflow was created from, when any. */
  templateId?: string;
}

export interface WorkflowVersion {
  version: number;
  name: string;
  note: string;
  createdAt: string;
}

export interface NodeExecutionResult {
  nodeId: string;
  nodeName: string;
  nodeType: string;
  status: "running" | "success" | "failed" | "skipped";
  input?: unknown;
  output?: unknown;
  error?: string;
  durationMs: number;
  startedAt?: string;
  finishedAt?: string;
  /** Failed, but the node's onError setting kept the run going. */
  handled?: boolean;
  /** Present when retries were used (total attempts). */
  attempts?: number;
  /** Loop nodes: how many times the body ran. */
  iterations?: number;
}

export interface WorkflowRun {
  id: string;
  workflowId: string;
  status: "pending" | "running" | "success" | "failed";
  triggerSource: string;
  inputData: unknown;
  outputData: unknown;
  nodeResults: Record<string, NodeExecutionResult>;
  error?: string | null;
  durationMs: number;
  createdAt: string;
  finishedAt?: string | null;
  workflowVersion?: number;
  /** Id of the run this one replayed, if any. */
  replayOf?: string | null;
}

export interface WorkflowCredential {
  id: string;
  name: string;
  type: string;
  provider?: string;
  scopes?: string[];
  expiresAt?: string | null;
  data: Record<string, string>;
  createdAt: string;
  updatedAt: string;
}

export interface Bot {
  id: string;
  name: string;
  emoji: string;
  color: string;
  instructions: string;
  model: string;
  temperature: number | null;
  topP?: number | null;
  maxOutputTokens?: number;
  reasoning?: "low" | "medium" | "high" | "";
  ragEnabled: boolean;
  isArchived: boolean;
  conversationId: string | null;
  /** Operations: spend caps in USD (0 = unlimited), automatic retries, alerts. */
  budgetDailyUsd?: number;
  budgetMonthlyUsd?: number;
  maxRetries?: number;
  notifyOn?: BotNotifyOn;
  notifyEmail?: boolean;
  notifyWebhookUrl?: string;
  createdAt: string;
  updatedAt: string;
}

export type BotNotifyOn = "none" | "failure" | "always";

/** One run-inbox entry: a finished, failed or budget-stopped bot run. */
export interface BotNotification {
  id: string;
  botId: string;
  runId: string;
  kind: "run_succeeded" | "run_failed" | "budget_stopped";
  title: string;
  body: string;
  readAt: string | null;
  createdAt: string;
}

export type BotRunStatus =
  | "queued"
  | "running"
  | "waiting_approval"
  | "succeeded"
  | "failed"
  | "cancelled";

/** One step in a run's activity log; the runner currently emits tool_start /
 *  tool_end events with millisecond timestamps. */
export interface BotRunActivity {
  event: string;
  name?: string;
  ok?: boolean;
  t: number;
}

export interface BotRun {
  id: string;
  botId: string;
  conversationId: string;
  status: BotRunStatus;
  task: string;
  triggerSource: string;
  error: string | null;
  activity: BotRunActivity[];
  inputTokens: number;
  outputTokens: number;
  requests: number;
  costUsd: number;
  createdAt: string;
  startedAt: string | null;
  finishedAt: string | null;
  /** Automatic retries so far; a queued run with attempt > 0 is backing off until retryAt. */
  attempt?: number;
  retryAt?: string | null;
}

export interface PendingCall {
  callId: string;
  toolName: string;
  args: unknown;
  reason: string;
}

/** How a routine is started: on a cron schedule or by an inbound webhook. */
export type RoutineTriggerType = "cron" | "webhook";

/** A prompt the bot runs on its own (cron or inbound webhook); times are ISO strings. */
export interface BotRoutine {
  id: string;
  botId: string;
  name: string;
  /** 5-field cron: "m h dom mon dow". */
  schedule: string;
  /** IANA timezone the schedule is evaluated in, e.g. "Asia/Dhaka". */
  timezone: string;
  prompt: string;
  enabled: boolean;
  lastRunAt: string | null;
  nextRunAt: string | null;
  triggerType: RoutineTriggerType;
  /** Secret inbound path ("/api/routine-webhooks/<token>") for webhook routines, "" for cron. */
  webhookPath: string;
  createdAt: string;
  updatedAt: string;
}

/** A file in the bot's workspace (metadata only — there is no content GET). */
export interface BotFileMeta {
  path: string;
  sizeBytes: number;
  updatedAt: string;
}

/** One private note a bot keeps (written via its remember tool or by hand). */
export interface BotMemory {
  id: string;
  content: string;
  createdAt: string;
  updatedAt: string;
  /** UTF-8 size of the note; the bot's notes share a byte cap. */
  bytes: number;
}

export interface ToolOAuthProvider {
  id: string;
  name: string;
  configured: boolean;
  connected: boolean;
  connectedVia?: "oauth" | "mcp" | "both";
  credentialName?: string;
  mcpServerId?: string;
  mcpServerName?: string;
  scopes?: string[];
  connectedAt?: string;
  expiresAt?: string | null;
}

export interface ToolAuditLog {
  id: string;
  userId: string;
  callerType: string;
  callerId: string;
  toolName: string;
  action: string;
  inputSummary: string;
  outputSummary: string;
  status: "success" | "failed" | "approval_pending" | "rejected" | "approved";
  error?: string | null;
  durationMs: number;
  createdAt: string;
}

/** One full-text message hit. Snippet terms are bracketed with private-use
 *  runes (U+E000/U+E001) and must be rendered as text nodes, never HTML. */
export interface MessageSearchHit {
  messageId: string;
  conversationId: string;
  title: string;
  role: "user" | "assistant";
  snippet: string;
  createdAt: string;
  score?: number;
}
export interface MessageSearchResponse {
  hits: MessageSearchHit[];
  nextOffset: number | null;
  semantic?: boolean;
}

export interface Session {
  id: string;
  userAgent: string;
  ip: string;
  createdAt: string;
  lastUsedAt: string;
  current: boolean;
}

export interface ConversationSummary {
  summary: string;
  updatedAt?: string;
  coveredMessages: number;
  totalMessages: number;
  thresholdTokens: number;
  keepRecent: number;
}

export interface CompareResult {
  model: string;
  messageId?: string;
  content?: string;
  inputTokens: number;
  outputTokens: number;
  costUsd: number;
  error?: string;
}

export interface CompareResponse {
  promptMessageId: string;
  results: CompareResult[];
}

export type BudgetState = "ok" | "warn" | "exceeded";
export type BudgetWindow = "daily" | "monthly";
export type BudgetMetric = "tokens" | "usd";

export interface BudgetUsedLimit { used: number; limit: number }
export interface BudgetWindowStatus {
  tokens: BudgetUsedLimit;
  costUsd: BudgetUsedLimit;
  resetsAt: string;
}
export interface BudgetStatus {
  state: BudgetState;
  suspended: boolean;
  suspendedReason?: string;
  warnPercent: number;
  breach: { window: BudgetWindow; metric: BudgetMetric } | null;
  daily: BudgetWindowStatus;
  monthly: BudgetWindowStatus;
}

export interface BudgetCaps {
  dailyTokens: number | null;
  monthlyTokens: number | null;
  dailyUsd: number | null;
  monthlyUsd: number | null;
}
export interface AdminUserBudget {
  limits: BudgetCaps;
  effective: { dailyTokens: number; monthlyTokens: number; dailyUsd: number; monthlyUsd: number };
  usage: { dayTokens: number; monthTokens: number; dayCostUsd: number; monthCostUsd: number };
  state: BudgetState;
}
export interface AdminProvider {
  provider: string;
  enabled: boolean;
  keySource: "admin" | "env" | "none";
  available: boolean;
  models: number;
}
export interface AdminQuotas {
  defaults: BudgetCaps;
  effective: { dailyTokens: number; monthlyTokens: number; dailyUsd: number; monthlyUsd: number };
  environment: { dailyTokens: number; monthlyTokens: number; dailyUsd: number; monthlyUsd: number };
  warnPercent: number;
}
export interface AdminUserUsageRow {
  kind: string;
  model: string;
  inputTokens: number;
  outputTokens: number;
  requests: number;
  costUsd: number;
}
export interface AdminUser {
  id: string;
  email: string;
  role: string;
  createdAt: string;
  suspended: boolean;
  suspendedReason: string;
  budget: AdminUserBudget;
}

export type ResearchStatus = "queued" | "running" | "succeeded" | "failed" | "cancelled";
export type ResearchStepStatus = "pending" | "in_progress" | "completed" | "cancelled";
export type ResearchClaimStatus = "corroborated" | "single_source" | "contested";
export interface ResearchPlanItem { id: string; content: string; activeForm?: string; status: ResearchStepStatus }
export interface ResearchEvent { at: string; stage: string; message: string }
export interface ResearchSource { index: number; title: string; url: string; snippet: string; read: boolean }
export interface ResearchClaim { text: string; sources: number[]; status: ResearchClaimStatus }
export interface ResearchRun {
  id: string; question: string; model: string; status: ResearchStatus; stage: string;
  conversationId: string; botId: string;
  plan: { items: ResearchPlanItem[] }; events: ResearchEvent[]; sources: ResearchSource[]; claims: ResearchClaim[];
  report: string; error: string;
  inputTokens: number; outputTokens: number; requests: number; costUsd: number;
  createdAt: string; startedAt: string | null; finishedAt: string | null;
}
export interface ResearchConfig {
  available: boolean; reason: string; provider: string;
  maxSources: number; maxSubQueries: number; maxTokensPerRun: number; maxUsdPerRun: number; maxActivePerUser: number;
}

/** One entry on a bot's open work list (the bot and the user both edit it). */
export interface BotWorkItem {
  id: string;
  botId: string;
  text: string;
  status: "open" | "done";
  createdAt: string;
  updatedAt: string;
  completedAt: string | null;
}

export type BotFollowupStatus = "pending" | "fired" | "skipped" | "cancelled";

/** A one-shot check the bot scheduled on a work item. `skipped` means the item
 *  was already done by then, so the bot stayed quiet. */
export interface BotFollowup {
  id: string;
  botId: string;
  conversationId: string;
  itemId: string;
  itemText: string;
  note: string;
  dueAt: string;
  status: BotFollowupStatus;
  createdAt: string;
  firedAt: string | null;
}
