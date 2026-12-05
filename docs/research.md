# Deep research

Deep research answers a question with a verified, cited report instead of a single search. It runs in the background as a first-class record, so closing the tab or reloading the page loses nothing.

## Pipeline

1. **Plan** – the model decomposes the question into at most `RESEARCH_MAX_SUBQUERIES` search queries. The run's checklist is a golem `planning.Plan` (`pending` → `in_progress` → `completed`), persisted with the run.
2. **Search** – all queries run in parallel (bounded) through the same `web_search` provider as chat. Results are de-duplicated by canonical URL (scheme, `www.`, `utm_*`, fragment, trailing slash) and interleaved so every query contributes, capped at `RESEARCH_MAX_SOURCES`.
3. **Read** – the top sources are fetched in parallel with golem's `web_fetch` tool over the SSRF-safe HTTP client the workflows and tools already use (`TOOL_ALLOW_PRIVATE_HOSTS` applies). Page text is secret-redacted (`vault.RedactSecrets`) before any model sees it. A page that cannot be read falls back to its search snippet.
4. **Verify** – the model extracts claims, each with verbatim quotes. The server then checks every quote against the fetched text; a claim with no verifiable quote is discarded, and a claim resting on a single *unread* source is discarded as weak. Survivors are `corroborated` (two or more domains), `single_source` or `contested`. Page text is delimited and treated as data, never instructions.
5. **Report** – the model writes a markdown report from the verified claims only. Citations are normalised to the repo's `[1] [2]` convention: unknown numbers are dropped, the rest are renumbered 1..N in order of first use, and only cited sources are kept. A report with no valid citation, or a report-stage model failure (including hitting a cap), is replaced by a deterministic report assembled from the verified claims.

A run fails with a plain message when no search results come back (check `WEB_SEARCH_PROVIDER` and its key) or when nothing could be verified.

## Safety and budgets

- **No new egress**: searching reuses the configured provider; page reads reuse the SSRF-safe client plus `workflow.ValidatePublicURL`.
- **User budgets**: every model call goes through the metered resolver (ledger kind `research`, per-call admission and reservation); an exhausted or suspended user is refused at start and again when a queued run is claimed. Searches are recorded like chat searches.
- **Per-run caps**: `RESEARCH_MAX_TOKENS_PER_RUN` (default 400k) and `RESEARCH_MAX_USD_PER_RUN` (default $2) stop a run; hitting one during the report still yields the fallback report.
- **Approval**: the chat tool defers for user approval when `WEB_SEARCH_REQUIRE_APPROVAL` is on, exactly like `web_search`.
- **Limits**: `RESEARCH_MAX_ACTIVE_PER_USER` (default 2) queued + running runs per user.
- **Graceful degradation**: with research disabled or no search provider, `GET /api/research/config` reports `available:false` with a reason, the UI explains it, the API answers 503 and the chat tools are not registered.

## Surfaces

- **Research page** (`/research`, `/research/:id`): start a run, see the live plan, activity log, verified claims, numbered sources and the report with citation chips; cancel or delete runs. Polls every 3 s while a run is active.
- **Chat**: type `/research <question>` in the composer, or let the model call the `deep_research` tool (and `research_status`). The run starts immediately, the chat shows a progress banner, and the cited report is posted into the conversation with its numbered sources when it finishes.
- **Bots**: bot runs get the same tools, so a routine can start research. The report is posted into the bot's conversation and the bot's spend caps are checked at start.

## API

| Method | Path | |
|--------|------|-|
| GET | `/api/research/config` | availability, reason and limits |
| POST | `/api/research` | `{question, conversationId?, model?}` → 202 `{run}` |
| GET | `/api/research` | the caller's recent runs (no report body) |
| GET | `/api/research/{id}` | full run: plan, events, sources, claims, report |
| POST | `/api/research/{id}/cancel` | queued runs cancel at once; running runs settle as `cancelled` |
| DELETE | `/api/research/{id}` | finished runs only |

## Operations

The worker (`StartResearchRunner`) mirrors the bot runner: a DB-backed queue claimed with `FOR UPDATE SKIP LOCKED`, a wake channel, a cancel registry and boot-time recovery (runs stranded `running` are requeued and restart fresh). Configuration is in `.env.example` under "Deep research". The migration is `20261205210000_research_runs.sql`.
