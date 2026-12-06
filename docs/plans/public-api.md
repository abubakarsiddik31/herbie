# Public API — execution plan

Status: planned 2026-12-06; phase 0 committed (see below); increment 1
(`feat/api-keys`) implemented 2026-12-06, increments 2+ pending. Decisions
locked: **stateless OpenAI-compatible completions first**, **scoped
per-user API keys** (nullable organization from day one), **outbound
webhooks in phase 2**. Source item: TODO.md "Public API"
(platform direction: public API + keys + OpenAPI + webhooks, then
workspaces/roles/SSO, then SDKs/CLI, marketplace last).

## Prerequisite (phase 0)

Land the current P1 work first so this starts from a clean `main`: the
changes on `feat/bot-timezone-ux` (bot timezone UX + workflow
template gallery + TODO corrections), committed 2026-12-06 as three commits
(`feat(bots)`, `feat(workflows)`, `docs`). `feat/api-keys` is stacked on
that branch until it merges; rebase before its PR merges. Every increment
below then follows the repo pipeline: one branch per item,
adversarial plan review for migrations/security seams, `make check` +
`make fe-check`, live-verify on `:8090` before merge.

## What exists today (inventory)

- Auth is JWT-only: `requireAuth` verifies the bearer access token and puts
  user/role/session on the context (`backend/internal/httpapi/middleware.go:106`);
  suspended accounts are gated separately (`requireActive`,
  `backend/internal/httpapi/budget.go:370`). There is no API-key concept.
- Chat execution is the golem agent: `chat.Agent.Run` streams through a
  `Sink`, supports zero tools, takes a `RunSpec` (model, temperature, top_p,
  max output tokens, reasoning, system prompt) and returns usage + the
  concrete model used for `auto` (`backend/internal/chat/agent.go:351`,
  `backend/internal/chat/registry.go:21`). A stateless completions adapter
  is therefore a mapping layer, not a new execution engine.
- Per-user provider keys (BYOK) resolve through `providerKeysFor`
  (`backend/internal/httpapi/byok.go:193`) and `Agent.WithRegistry`; model
  validation (`validateModelID`) currently checks server/admin keys only and
  must become key-aware for per-user availability.
- Budgets already reserve/tighten/disallow runs (`admit`,
  `backend/internal/httpapi/budget.go:193`) and every run meters into
  `usage_events` (`storage.UsageEvent`, kind column is free-form).
  Rate limiting exists in-process (`internal/ratelimit`) for auth/webhooks.
- Audit exists for privileged mutations (`privileged` route wrapper).
- Outbound webhook delivery exists for bot notifications with a safe,
  SSRF-resistant client (`postNotificationWebhook`,
  `backend/internal/httpapi/botops.go:341`) — phase 2 reuses it.
- No OpenAPI document is served today.

## V1 contract (locked)

Endpoints (API-key authenticated, separate from the JWT `/api/*` surface):

- `GET /v1/models`, `GET /v1/models/{id}` — OpenAI model objects for the
  models available to the key owner (server/admin keys merged with the
  owner's BYOK), including the `auto` alias when available.
- `POST /v1/chat/completions` — OpenAI-compatible, `stream: false` JSON and
  `stream: true` SSE chunks ending in `[DONE]`.
- `GET /v1/openapi.json` — the embedded contract (increment 5).

Request v1: `model` (required; `auto` allowed), `messages` (required,
non-empty; roles system/developer/user/assistant, string or text-part
content), `stream`, `temperature`, `top_p`, `max_tokens` /
`max_completion_tokens`, `reasoning_effort` (mapped to `RunSpec.Reasoning`).
Everything else (`tools`, `response_format`, `seed`, `n`, `logprobs`,
non-text content parts, tool-role messages) is rejected with
`400 unsupported_parameter` — never silently ignored. Responses use the
OpenAI error envelope `{error:{message,type,param,code}}` and ids like
`chatcmpl-<uuid>`; `model` in the response is the concrete model that
answered (matters for `auto`).

Execution model: stateless — no conversation/message rows, no tools, no
RAG, no memory, no approvals. System/developer messages fold into
`RunSpec.SystemPrompt`; the remaining messages become agent history with
the last user message as the prompt. Runs still go through `admit()`
(budgets/suspension), per-key/per-user rate limits, and metering
(`kind="api_chat"`, no conversation id).

### API keys

Table `api_keys`: `id`, `user_id` (FK cascade), `organization_id` (nullable
uuid, no FK until workspaces land), `name`, `prefix` (public identifier),
`key_hash` (unique; SHA-256 hex of the secret — secrets are 256-bit, so a
fast hash is appropriate, matching refresh tokens), `scopes` (canonical
list; v1: `models:read`, `chat:completions:create`), `created_at`,
`last_used_at`, `expires_at` (nullable), `revoked_at` (nullable).

- Secret format `hbk_<prefix>_<base64url(32 random bytes)>`, shown once at
  creation; only the hash is stored and lookups are by hash.
- Management (JWT-authenticated, audited): `GET/POST /api/api-keys`,
  `DELETE /api/api-keys/{id}` (soft revoke). Cap active keys per user via
  config (default 20). Suspended users' keys stop working.
- A separate `requireAPIKey(...scopes)` middleware authenticates `/v1/*`
  and stamps key id + scopes on the context. API keys never satisfy the
  JWT surface, and JWTs never satisfy `/v1/*`. `last_used_at` updates are
  throttled (at most once a minute per key).
- Master switch `PUBLIC_API_ENABLED` (default off, like BYOK): when off,
  `/v1/*` answers 404 and key management reports `enabled:false`.

## Increments

| # | Branch | Scope | Migration | Plan-review |
|---|--------|-------|-----------|-------------|
| 1 | `feat/api-keys` ✓ | Table + storage + management API + auth middleware + config flag | yes | yes |
| 2 | `feat/public-models` | `/v1/models` (+rate limit wiring) | no | no |
| 3 | `feat/openai-chat-completions` | Non-streaming completions, budgets/metering, OpenAI errors | no | yes |
| 4 | `feat/openai-streaming` | SSE chunk streaming + mid-stream error semantics | no | no |
| 5 | `feat/api-keys-ui` | Settings → API Keys tab (create once-reveal, revoke, scopes/expiry) | no | no |
| 6 | `feat/openapi-docs` | Embedded `/v1/openapi.json` + `docs/public-api.md` quickstart | no | no |
| 7 | `feat/public-webhooks` (phase 2) | Signed outbound events, delivery log, retries | yes | yes |
| 8 | (later) | Persistent Herbie API: bot tasks/workflow runs/conversations under scoped keys | maybe | yes |
| 9 | (later) | TS/Python SDKs + CLI once the contract freezes | no | no |

### 1. API keys (backend)

Goal: users can mint, list, and revoke scoped keys; `/v1/*` can authenticate
them. Scope: migration + `schema.hcl` + `atlas.sum`; storage
CRUD (`Create`, `GetByHash`, `ListByUser`, `Revoke`, `TouchUsed`);
management handlers behind `privileged` audit specs; `PUBLIC_API_ENABLED`
config (default off) + max-keys config; key-aware model validation refactor
(`validateModelIDForKeys`) so later increments price per-user availability.
Out of scope: endpoints consuming keys, UI. Acceptance: Go tests for
hash-only storage, secret shown once, revoked/expired/suspended rejection,
scope enforcement, cross-user revoke 404, key cap; storage integration test
against `TEST_DATABASE_URL`; migration lint green.

Locked semantics (adversarial plan review, 2026-12-06 — PROCEED WITH
CHANGES; all of the following land in increment 1):

- Secret: `hbk_<16 hex chars>_<base64url(32 random bytes)>`; lookup is by
  `hex(sha256(whole secret))` only (unique index), prefix is display-only.
  Uniform 401 `invalid_api_key` for malformed/unknown/revoked/expired;
  length cap before DB work; bounded regenerate on hash collision.
- Management contract: `GET /api/api-keys` → `{enabled, keys}` (all keys,
  newest first, no hash/secret); `POST` (flag on) → flat `201` incl. the
  one-time `key` field + `Cache-Control: no-store`; `DELETE` → `204` first
  revoke, `404` repeat/cross-user/malformed. Flag off: GET still lists,
  POST → `403 public_api_disabled`, DELETE still works so pre-disable keys
  can be revoked. Store nil → `501`. Name: sanitized, 1–64 runes.
- Mounting: `/v1/` on the root mux, never inside the JWT `authed` mux;
  API-key identity uses its own context keys (never `withUser`). Cross-
  surface tests both directions.
- Migration timestamp strictly after the current maximum; FK cascade from
  users; unique `key_hash`; `scopes text[]` with allowlist check; index on
  `(user_id, created_at DESC)`; nullable `organization_id` with **no** FK
  and no input accepted in v1 (always NULL = personal key).
- Suspended users: API-key DELETE joins `suspendedAllowed`;
  `requireAPIKey` enforces suspension on every `/v1` route (fail-closed
  when budgets are enabled). Password reset revokes all active API keys in
  the same transaction as session revocation; session revoke does not.
- Scopes: constants + allowlist; create canonicalizes (trim/dedupe/order),
  rejects empty/unknown; middleware is AND-semantics and zero required
  scopes denies all. Route table: models → `models:read`, completions →
  `chat:completions:create`, openapi.json → `models:read`.
- Key cap is enforced atomically in storage `Create` (advisory lock +
  active count in-tx; "active" = not revoked and not expired), sentinel →
  `400 api_key_limit_reached`. Concurrency integration test required.
- Audit: POST/DELETE go through `privileged` (golden registry updated);
  GET stays ordinary. Create response is flat so `ResultID` works; the
  secret must never appear in audit summaries.
- `/v1` errors use a dedicated OpenAI-envelope writer (sets `errCode`);
  management routes keep the existing `writeError` shape.
- Config: `PUBLIC_API_ENABLED` (default false), `MAX_API_KEYS_PER_USER`
  (default 20; `<=0` → 20 in handlers); routes register unconditionally;
  `ServerDeps.APIKeys` + `main.go` wiring; config tests + `.env.example`.
- Model validation: land only the pure
  `validateModelIDForProviderKeys(id, keys)` helper in increment 1
  (`validateModelID` wraps it; no caller changes yet).
- `last_used_at`: conditional SQL + middleware-side staleness check
  (≥1 min), best-effort (log, never fail the request).
- Abuse bounds: per-IP limiter on unauthenticated `/v1` auth attempts;
  `allowAuth` throttle on key creation; DELETE stays unthrottled.
- Privacy: account export gains an `apiKeys` allowlist table (never
  `key_hash`; `key_hash` also joins the redactor secret-key set); user
  deletion cascades (FK). Vault redaction learns the `hbk_` pattern.

### 2. Public models

Goal: `GET /v1/models[/{id}]` in OpenAI shape for the authenticated owner.
Scope: handler over `chat.Available(providerKeysFor(user))` (plus `auto`),
stable ordering, per-key rate limiting scaffold (config defaults, in-process
buckets keyed by key id + user id, `Retry-After`). Acceptance: tests for
shape, BYOK-only model visibility, unknown model 404 in OpenAI envelope,
flag-off 404.

### 3. Chat completions (non-streaming)

Goal: `POST /v1/chat/completions` with `stream:false` works end to end for
OpenAI SDK pointed at `base_url = https://<host>/v1`.
Scope: request validation (parameter allowlist, message/size caps via config,
text-only content v1); system-message folding; `Agent.Run` with no tools via
the BYOK registry; `admit()` budget gate before execution; usage metering
(`kind="api_chat"`); error mapping (validation 400, model-not-found 404,
budget 429 with `Retry-After`, provider 502 — all OpenAI-enveloped).
Acceptance: handler tests with a fake streaming model (shape, usage fields,
auto→concrete model name, budget refusal, unsupported-parameter table) and a
live `:8090` curl: register → create key → completions → usage summary shows
the `api_chat` row.

### 4. Streaming

Goal: `stream:true` emits OpenAI-style chunks (`role` first delta, content
deltas, final chunk with `finish_reason`, then `[DONE]`), including usage in
the final chunk (`stream_options.include_usage`). Scope: sink adapter that
writes SSE per delta; errors before first byte → HTTP status; errors after
→ SSE error event then `[DONE]`; client disconnect cancels the run context
and still meters partial usage where available. Acceptance: fake-model
stream tests (chunk order, `[DONE]` terminator, disconnect, mid-stream
provider error), metering on streamed runs.

### 5. API keys UI

Goal: manage keys in Settings (new "API Keys" tab): create with name,
scopes (checkboxes, both on by default), optional expiry; one-time secret
reveal with copy button and "store it now" warning; list with prefix,
created/last-used/expiry; revoke with confirm. Gate the tab on the
management endpoint's `enabled` flag. Acceptance: vitest/MSW for
create-reveal, list, revoke, disabled state; a11y labels on all controls.

### 6. OpenAPI + docs

Goal: `/v1/openapi.json` (embedded, hand-maintained) describes security
scheme, models, completions, error envelope, and examples;
`docs/public-api.md` covers quickstart (curl + OpenAI SDK snippets), limits,
unsupported parameters, and the stateless/no-tools semantics.
Acceptance: contract test asserting the document parses and lists the v1
paths with the API-key security scheme; docs linked from README.

### 7. Outbound webhooks (phase 2)

Goal: signed event delivery for `chat.completion.created` (metered),
`bot.run.completed|failed`, `workflow.run.completed|failed`.
Scope: `webhook_subscriptions` + `webhook_deliveries` tables (endpoint URL
validated with the existing safe-URL checks, HMAC-SHA256 signing header
`t=…,v1=…` with timestamp, per-delivery attempt/backoff/dead-letter),
background delivery worker reusing `workflow.NewSafeHTTPClient`, management
API + minimal UI. Acceptance: signature verification test, retry/backoff
schedule test, SSRF/private-host rejection, delivery log visibility.

### 8+. Later

Persistent Herbie surface under scoped keys (`bots:tasks:create`,
`bots:runs:read`, `workflows:runs:create`, conversation read/write with an
explicit no-approval-required tool policy per key), then workspaces
(`organization_id` becomes an FK; keys gain org roles), then SDKs/CLI,
marketplace last. `chat.completions` stays stateless regardless.

## Risks and mitigations

- Streaming correctness vs OpenAI SDK expectations → fake-model chunk tests
  in increment 4 before docs claim compatibility.
- Cost abuse via keys → budgets/`admit()` apply unchanged; per-key rate
  limits from increment 2; keys are revocable and hash-only.
- BYOK availability mismatches → key-aware validation (increment 1) so
  `/v1/models` never advertises a model the registry cannot serve for
  that user.
- Scope creep into agent features → stateless/no-tools is contractual for
  v1; agent endpoints are increment 8, not a completions flag.
