# MCP client (mcp-2)

Herbie links external [Model Context Protocol](https://modelcontextprotocol.io) servers
and exposes their tools to chat agents. The client is a thin wrapper
(`backend/internal/mcp/client.go`) over **golem v1.1.0's `mcp` package**
(streamable-HTTP transport, dual-era: legacy `initialize` handshake and the
stateless 2026-07-28 revision). Everything below is what that SDK version
supports; nothing is hand-rolled on top of it except the policy glue.

## Capabilities

| Capability | Status | Notes |
|---|---|---|
| Tools + annotations | yes | `readOnlyHint` / `destructiveHint` / `idempotentHint` / `openWorldHint` kept on `mcp.Tool.Annotations` |
| Resources | yes | list, templates, read. **Application-driven**: not bridged into model tools. API only |
| Prompts | yes | list, get. Application-driven, API only |
| Progress | yes | `notifications/progress` → `chat.ToolProgress` → SSE `meta` event `tool_progress` → run trace |
| Elicitation | partial | golem supports it only on the **2026-07-28 (modern) era**. A chat run has no interactive channel mid-tool-call, so requests are **declined** (never auto-accepted; URL mode never fetched) and the model is told what the server asked |
| Auth-challenge re-auth | partial | 401/403 → `*mcp.AuthError` with the parsed Bearer challenge (`error`, `scope`, `realm`, `resource_metadata`). The client calls `Reauth` once and retries once; Herbie's hook re-reads the stored headers, so a token the user rotated is picked up. There is no OAuth flow: the user pastes a new token |
| Not in golem v1.1.0 | no | sampling, roots, subscriptions/`listChanged`, stdio servers are not used by Herbie |

## Approval cards

Tools whose server declared annotations and did not mark them read-only or
`destructiveHint:false` are **gated**: the call defers for approval and the card
shows the annotation (`... is destructive: may perform destructive updates`) with a
red *destructive* badge. Read-only tools and tools with `destructiveHint:false` run
freely. **Tools with no annotations at all keep the previous behaviour (ungated)**, so
linking an older server does not suddenly park every call.
The curated built-in catalog tools are annotated too; `github_create_issue` and
`slack_post_message` (already described as "requires confirmation") are now actually gated.

The reason string carries the annotation text; no schema change / migration was needed.

## HTTP API (all authed, owner-scoped, no admin routes)

- `GET  /api/mcp/servers/{id}/discover` → tools (with annotations), resources, templates, prompts. Capabilities a server does not implement are listed in `skipped`.
- `POST /api/mcp/servers/{id}/resources/read` `{uri}` → text contents (256 KiB cap per part; blobs report size only).
- `POST /api/mcp/servers/{id}/prompts/get` `{name, arguments}` → rendered messages.
- `POST /api/mcp/servers/test` now also returns resources/prompts/`discovery`.
- Auth failures on these routes answer `502` with `error.code = "auth_required"` and an `authChallenge` object.
- Catalog/server CRUD is the existing `/api/mcp/servers` + `/api/mcp/catalog` set; discovery above is the new part. There is no per-user custom catalog table (would need a migration; not added).

## Security

- Every network call goes through `workflow.NewSafeHTTPClient` (private/loopback/link-local dial guard) and `workflow.ValidatePublicURL`. The new routes **re-validate the stored URL on every use**; `internal://` built-ins are never dialled.
- Each operation has a 30 s ceiling (`mcp.DefaultOpTimeout`) so a server that accepts but never answers cannot hang a handler.
- The internal `token` header alias is never sent on the wire.

## Behaviour changes to be aware of

- The old hand-written client skipped the MCP handshake. The golem client performs it, so a non-conformant server that answered any POST without `initialize` no longer works.
- One golem client per run/tool set; calls on it are serialised.

## Tests

`backend/internal/mcp/mcptest` is a fake MCP server (legacy + modern eras, bearer auth, progress over SSE, elicitation, resources, prompts, annotations). `internal/mcp/client_test.go` and `internal/httpapi/mcp_discovery_test.go` exercise each capability, re-auth, and the SSRF guards (loopback/metadata/non-http create+test rejected; stale private records rejected on discovery; safe dialer refuses private hosts).
