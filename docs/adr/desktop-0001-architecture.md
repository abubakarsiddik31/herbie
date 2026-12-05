# ADR desktop-0001: Desktop architecture — Tauri 2 thin client

- Status: accepted
- Date: 2026-12-05
- Scope: `desktop/`

## Context

Herbie is a Go API + Postgres backend (`backend/`) and a React SPA (`frontend/`).
The frontend is served by nginx, which also reverse-proxies `/api/` to the Go
server, so a deployed Herbie is **one browser origin** (see
`frontend/nginx.conf.template`). Auth is: short-lived access token in memory
(`Authorization: Bearer`) plus an `HttpOnly; SameSite=Lax` `refresh_token`
cookie scoped to `/api/auth` (`backend/internal/httpapi/auth.go`). The server's
CORS layer allows exactly one origin (`FRONTEND_ORIGIN`) with credentials, and
API responses carry a strict `Content-Security-Policy: default-src 'none'`.

We need a desktop app. The framework decision (Tauri 2, not Electron) is made.
This ADR decides **what the app contains** and **how it talks to the server**.

## Options

**(a) Thin client.** The app is a native shell (window, menu, deep links,
keychain, updates). The user configures the URL of a Herbie server; the main
webview navigates to it and the server-delivered SPA runs as in a browser.

**(b) Bundled Go sidecar.** The app ships the Go server as a Tauri sidecar and
talks to it on loopback, fully offline.

**(c) Bundled SPA from `tauri://localhost` calling a remote API.** Rejected, see
"Why not (c)".

## Decision

Implement **(a)** fully. Keep **(b)** as a documented extension point.

### How (a) works

1. First run shows a tiny bundled page (`desktop/ui/`, plain HTML/JS, no
   framework, served from the local `tauri://` origin) asking for the server URL.
2. Rust validates it (`herbie-desktop-core::server_url`: https only, http only
   for loopback, no credentials/query/fragment), persists it to `config.json`
   in the OS app-config dir, and navigates the main window to it.
3. On later launches the connect page auto-continues to the saved server. The
   native menu offers **Change Server…**.
4. The frontend is **not forked and not rebuilt for desktop**: the desktop app
   shows exactly the SPA the server deploys, so UI and server versions can never
   drift apart, and web fixes ship to desktop users immediately.

### Cookies / CORS / CSRF (the `tauri://` origin question)

The SPA runs on the **server's own origin**, so it behaves exactly as in a
browser:

- API calls are same-origin: **no CORS change, no new allowed origin**.
- The refresh cookie stays `SameSite=Lax`, `HttpOnly`, first-party: it is sent,
  and CSRF protection is unchanged (the refresh endpoint only mints a token for
  the cookie holder; the access token travels in a header, which cross-site
  forms cannot set).
- The server's API CSP (`default-src 'none'; frame-ancestors 'none'`) is
  untouched and still applies to every API response.
- The `tauri://localhost` origin is used only by the local connect page, which
  **makes no network requests** (its CSP `connect-src` allows only Tauri IPC).

**Net server change: none.** That is the point of the decision.

### Why not (c)

A SPA on `tauri://localhost` calling `https://server/api` is cross-site:

- the `SameSite=Lax` refresh cookie would not be sent on `fetch`, so sessions
  could not refresh; fixing it needs `SameSite=None; Secure`, which re-opens CSRF
  on `/api/auth/*` and needs a new CSRF token scheme;
- CORS would need `tauri://localhost` and `http://tauri.localhost` as extra
  credentialed origins (the server supports exactly one today);
- the UI would be pinned to the build in the installer and could go out of sync
  with the server API.

If an offline/bundled UI is ever required, the safe route is: add an opt-in
`DESKTOP_ORIGINS` allowlist to CORS, deliver the refresh token in the response
body for a `X-Herbie-Client: desktop` header (stored in the OS keychain via
`SecretKey::RefreshToken`), and never use cookies cross-site. That is a server
change and needs its own ADR.

### Security model

- **Remote pages get no IPC.** The only capability (`main-local`) has no
  `remote` block, so the Herbie-served SPA cannot call any Rust command. Native
  features reach the user through the menu and deep links (Rust-initiated), not
  through a JS bridge exposed to remote content.
- **IPC allowlist.** `build.rs` lists the app commands; only listed commands
  exist as `allow-*` permissions; the capability grants exactly those. Each
  command re-checks that the caller is the main window on the local origin.
- **Navigation policy** (`nav.rs`): server origin + local origin + a small set
  of OAuth IdP hosts load in-app; other `https` links open in the system
  browser; everything else (`file:`, `javascript:`, `data:`, `blob:`, non-loopback
  `http:`) is blocked. `window.open` never creates webviews.
- **No remote code loading** beyond the user-chosen Herbie origin; the bundled
  page's CSP is `default-src 'self'` with no inline script/eval.
- **Updater**: signature-verified (minisign) against a public key compiled into
  the config; checks are user-initiated from Rust; the webview has no updater
  permission. The committed key is a **stub with no held private key**, so no
  update can verify until release engineering replaces it.
- **Secrets** go to the OS keychain behind a closed `SecretKey` enum; values
  never cross back to the webview. The server URL is *not* secret and lives in
  `config.json` (readable pre-unlock; headless Linux without a Secret Service
  must not brick startup).
- **Deep links** (`herbie://open/<path>`, `herbie://connect?server=`) are
  untrusted: paths use a strict charset, `connect` only pre-fills the form (the
  user confirms), and nothing can reach IPC.

### Known limitations of (a)

- Requires network access to a Herbie server (that is the product model today).
- OAuth connectors whose IdP is not in the allowlist open in the system browser;
  add the host to `trusted_hosts` in `config.json` (documented in GUIDE.md).
- The webview keeps the session cookie in the platform webview data dir; there
  is no cross-device or keychain-level session protection beyond that.

## Extension point: (b) bundled sidecar

Not implemented. When someone picks it up:

1. **Blocker first:** the Go server requires Postgres. A bundled server needs
   either an embedded/SQLite storage option in `backend/` or a managed local
   Postgres; that is a backend ADR, not a desktop task.
2. Ship the server as `bundle.externalBin` (`binaries/herbie-server-<triple>`),
   built per target by CI (`GOOS/GOARCH`, `CGO_ENABLED=0`).
3. Spawn it from **Rust** (`tauri-plugin-shell` sidecar API or `std::process`),
   never from the webview: no `shell:*` capability for any window. Bind
   `127.0.0.1:<random port>`, generate a per-launch JWT secret, store durable
   secrets in the keychain, pass config via env.
4. Treat it as one more "server URL" (`http://127.0.0.1:<port>`, already
   accepted by `ServerUrl` as loopback) so nav/cookie behaviour is identical to
   (a); add a `mode: remote | local` field to `Config`.
5. Lifecycle: start on launch, health-check `/healthz`, kill on exit
   (`RunEvent::Exit`), single-instance already prevents double sidecars.

## Consequences

- Smallest possible attack surface and zero server-side changes.
- The Rust crate stays small; policy lives in a GUI-free crate
  (`herbie-desktop-core`) that is unit-tested on any machine.
- Offline use and a fully local install are out of scope until (b) is built.
