# Herbie Desktop — engineering guide

Read this before changing anything in `desktop/`. Architecture and the *why*
are in [`docs/adr/desktop-0001-architecture.md`](../docs/adr/desktop-0001-architecture.md)
(force-add ADRs: `docs/` is gitignored). Short rules for agents: [`AGENTS.md`](AGENTS.md).

The app is a **thin Tauri 2 client**: native shell around a user-configured
Herbie server. The web UI is whatever the server serves; we do not fork or
rebuild `frontend/` for desktop.

## 1. Repo layout

```
desktop/
  Cargo.toml                 workspace (lints, shared versions, release profile)
  crates/herbie-desktop-core/  PURE RUST policy + validation. No tauri dependency.
    src/server_url.rs          server URL validation
    src/nav.rs                 navigation policy (allow / external / block)
    src/deeplink.rs            herbie:// parsing (+ shared in-app path charset)
    src/shortcut.rs            global-shortcut string validation
    src/notify.rs              notification request validation + rate limiter
    src/window_state.rs        persisted geometry + off-screen restore guard
    src/config.rs              config.json load/save (atomic)
    src/secrets.rs             SecretKey, SecretStore trait, MemoryStore
    src/error.rs               AppError (the only error the webview sees)
    tests/security_policy.rs   static lint of tauri.conf.json + capabilities + IPC lists
                               (+ the runtime notification-scope exception)
  src-tauri/                 THIN glue (needs WebKit/WebView2 to compile)
    build.rs                   IPC command allowlist (app manifest)
    capabilities/main-local.json   the only static capability; local pages only
    tauri.conf.json            CSP, bundle, deep-link, updater
    src/lib.rs                 builder, window, nav hooks, deep links, plugins
    src/commands.rs            IPC commands
    src/state.rs menu.rs keychain.rs updater.rs
    src/tray.rs                tray icon + its menu (best-effort)
    src/notify.rs              notification bridge + the runtime ACL scope
    src/shortcut.rs            global shortcut registration + conflict handling
    src/connectivity.rs        server reachability probe, offline-screen flow
    src/window_state.rs        save/apply the persisted geometry
  ui/                        bundled pages (plain HTML/JS/CSS, eslint-checked)
    index.html                 connect page
    offline.html               unreachable-server screen (retry / change server)
  scripts/check.sh           what `make desktop-check` runs
  package.json               @tauri-apps/cli + eslint only
```

**Rule of thumb:** if code decides *whether* something is allowed or parses
untrusted input, it goes in `herbie-desktop-core` with unit tests. `src-tauri`
only wires core to Tauri APIs. This keeps CI cheap and tests runnable on a
machine without WebKit.

## 2. Prerequisites and commands

- Rust stable (`rust-toolchain.toml`), Node 22.
- Linux build deps (Debian/Ubuntu):
  `libwebkit2gtk-4.1-dev libgtk-3-dev librsvg2-dev libdbus-1-dev libssl-dev libxdo-dev xdg-utils patchelf pkg-config`.
  macOS: Xcode CLT. Windows: MSVC build tools + WebView2 (preinstalled on Win 11).
- Ports (slot B for local dev): API `8092`, web `5175`. Run the stack, then
  `make desktop-dev` and enter `http://localhost:5175` in the connect page
  (plain http is accepted for loopback only).

```
make desktop-check     # fmt, clippy -D warnings, tests, eslint, frontend typecheck
make desktop-dev       # tauri dev (rebuilds on Rust/ui changes)
cd desktop && npx tauri build --debug --no-bundle   # compile the real app
HERBIE_DESKTOP_SMOKE=1 target/debug/herbie-desktop  # smoke e2e (see §8)
```

Without the Linux GUI libs `make desktop-check` still runs everything that
does not need them and prints a loud `SKIPPED Tauri crate` notice. CI sets
`DESKTOP_FULL=1`, which makes the full workspace mandatory.

## 3. How to add an IPC command

Every command touches **five** places. Miss one and `cargo test` fails
(`ipc_allowlist_is_consistent`, `every_command_calls_guard_first`).

1. **Logic + validation in core** with tests, e.g. `crates/herbie-desktop-core/src/<topic>.rs`.
   Take typed input (enums/newtypes), never raw `String` paths or URLs.
2. **Command** in `src-tauri/src/commands.rs`:

   ```rust
   /// One-line purpose. State what is returned and what is NEVER returned.
   #[tauri::command]
   pub fn widget_count(
       window: WebviewWindow,          // required: used by guard
       state: State<'_, AppState>,
       kind: WidgetKind,               // typed => serde rejects unknown values
   ) -> Result<u32, AppError> {
       guard(&window)?;                // always first
       // validate -> call core -> map errors; log detail, return AppError
       state.widgets().count(kind).map_err(|e| { log::error!("widget_count: {e}"); AppError::internal() })
   }
   ```
3. **Register** it in `generate_handler![...]` in `src-tauri/src/lib.rs`.
4. **Allowlist** it: add `"widget_count"` to `COMMANDS` in `src-tauri/build.rs`.
5. **Grant** it: add `"allow-widget-count"` (kebab-case) to `permissions` in
   `capabilities/main-local.json`.

Then add a core test for the logic (the template below) and call it from
`ui/` via `window.__TAURI__.core.invoke("widget_count", { kind: "x" })`.

```rust
#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn rejects_unknown_kind() {
        assert!(serde_json::from_str::<WidgetKind>("\"../etc\"").is_err());
    }
    #[test]
    fn counts_known_kind() { /* arrange with MemoryStore / tempfile, assert */ }
}
```

Never: expose a generic `read_file`/`run`/`fetch`/`eval`; accept paths or URLs
the user did not pick through a native dialog; return secret values; add a
command that remote pages could use (the capability has no `remote` block —
keep it that way).

**One documented exception:** `notify` may also be called while the main
window shows the configured server origin, because the SPA raises native
notifications through the injected `window.Notification` shim
(`src-tauri/src/notify.rs`). The grant is added at runtime — one capability,
one command, one window, exactly the validated server origin (needs the tauri
`dynamic-acl` feature) — and the command re-checks the caller's origin against
the live config. `tests/security_policy.rs::runtime_notification_scope_is_minimal`
pins this: no second runtime capability, no static `remote` block, no other
file calling `add_capability`. If you need another remote exception, stop and
write an ADR first.

## 4. Error handling

- Commands return `Result<T, AppError>` (`{ code, message }`, codes:
  `invalid_input | forbidden | not_configured | internal`).
- `message` is user-safe: no paths, no upstream error text, no secrets.
- Log the real cause (`log::error!`) where it happens, then return
  `AppError::internal()`.
- No `unwrap`/`expect`/`panic` in non-test code (clippy denies `unwrap_used`).
  Startup failure in `run()` prints once and exits non-zero.
- The UI shows `error.message` via `textContent` and may branch on `code`.

## 5. Logging

`log` macros, backed by `tauri-plugin-log` (stdout + rotating file in the OS log
dir; Info in release, Debug in dev).

- **Never log:** secrets, tokens, full URLs (use scheme/host at most), deep-link
  contents, file paths from users, config contents.
- Levels: `error` = action failed and user-visible; `warn` = rejected/ignored
  untrusted input or degraded mode; `info` = lifecycle; `debug` = dev only.
- Keep messages constant strings plus short non-sensitive fields.

## 6. State and persistence

| What | Where | Notes |
| --- | --- | --- |
| Server URL, trusted hosts | `config.json` in app-config dir | non-secret; validated on load *and* save; atomic write |
| Close-to-tray, global shortcut, window geometry | `config.json` | geometry = physical px, re-validated against current monitors on restore; shortcut validated by `core::shortcut`, read at startup |
| Credentials / tokens | OS keychain via `SecretStore` | closed `SecretKey` enum; never returned to the webview |
| Session cookie | platform webview data dir | managed by the web app/server |
| Runtime state | `AppState` (`app.manage`) | `Mutex<Config>`; mutate via `update_config` (persist-then-swap) |

Not allowed: `localStorage` for anything the shell depends on, ad-hoc files,
`tauri-plugin-store`/`fs` exposed to the webview. Add a field to `Config`
(`deny_unknown_fields`, sanitize it in `Config::sanitize`) rather than a new file.

## 7. Secrets

- Runtime secrets: keychain (`KeychainStore`; Linux needs a Secret Service such
  as gnome-keyring/KWallet; failure is an `internal` error, not a crash).
- Build/release secrets (`TAURI_SIGNING_PRIVATE_KEY(_PASSWORD)`, Apple and
  Windows signing material): **GitHub Actions secrets only**. `*.key`, `*.p12`,
  `*.pfx`, `*.pem`, `.env*` are gitignored; a test greps for key material.
- The committed updater `pubkey` is a **stub whose private key was destroyed**.
  Replace it before the first real release (see §10).
- `vite`/frontend env: never put `TAURI_*` in a frontend `envPrefix` (it would
  bundle the signing key). The desktop UI has no bundler.

## 8. Testing

| Layer | Where | Runs |
| --- | --- | --- |
| Rust unit tests | `herbie-desktop-core` `#[cfg(test)]` | every OS, no GUI libs |
| Security-policy lint | `core/tests/security_policy.rs` | every OS; fails on wildcard/remote/fs/shell permissions, loose CSP, IPC list drift, missing `guard`, bad updater config |
| Frontend typecheck + eslint | `make desktop-check` | everywhere |
| Smoke e2e | `HERBIE_DESKTOP_SMOKE=1` | CI (Linux + xvfb) |

**Smoke e2e**: the debug binary launches, builds the window, loads the bundled
page (CSP applied), the page calls `report_ready` over IPC (exercising ACL +
`guard`), and the app exits 0. A 90 s watchdog exits 1 if the UI never reports.
CI: `xvfb-run -a target/debug/herbie-desktop`. Locally on Linux:
`WEBKIT_DISABLE_DMABUF_RENDERER=1 xvfb-run -a target/debug/herbie-desktop`.
It deliberately does **not** need a Herbie server.

Rules: every new pure function gets table-style tests including hostile input;
every new command needs a core test for its validation; if you add UI behaviour
that matters, extend the smoke test rather than adding WebDriver (heavy).

## 9. Lint and format

- `cargo fmt --all` (`rustfmt.toml`), `cargo clippy --workspace --all-targets -- -D warnings`.
  Workspace lints deny `unsafe_code`, `unwrap_used`, `dbg_macro`, `todo`.
- `eslint ui` (flat config): `no-eval`, `eqeqeq`, and a ban on
  `innerHTML/outerHTML/insertAdjacentHTML` — use `textContent`.
- `cargo audit` / `cargo deny` are recommended before releases (not in CI yet).

## 10. Versioning, release, signing

- Single source of truth: `[workspace.package] version` in `desktop/Cargo.toml`
  (tauri.conf has no `version`, so it follows Cargo). Keep `package.json`
  version equal. Tags: `desktop-vX.Y.Z` (triggers the bundle matrix).
- Desktop version is independent of the web app version; the server API is
  what must stay compatible.
- **Updater keys** (one-time, by a maintainer, offline):
  `npx tauri signer generate -w ~/.tauri/herbie.key` → put the **public** key in
  `plugins.updater.pubkey`; store the private key + password as repo secrets
  `TAURI_SIGNING_PRIVATE_KEY` / `TAURI_SIGNING_PRIVATE_KEY_PASSWORD`. In the
  release job pass `--config '{"bundle":{"createUpdaterArtifacts":true}}'` so
  only CI with the secret produces updater artifacts, and publish `latest.json`
  to the endpoint in `tauri.conf.json`.
- **macOS**: Developer ID Application cert + notarization. Secrets:
  `APPLE_CERTIFICATE`, `APPLE_CERTIFICATE_PASSWORD`, `APPLE_SIGNING_IDENTITY`,
  `APPLE_ID`, `APPLE_PASSWORD` (app-specific), `APPLE_TEAM_ID`. Hardened runtime
  is on by default; no extra entitlements are needed by the baseline.
- **Windows**: Authenticode (EV or OV; or Azure Trusted Signing). Configure
  `bundle.windows.signCommand` / certificate thumbprint in the release workflow;
  NSIS installer, `installMode: passive` for updates.
- **Linux**: `.deb`, `.rpm`, `.AppImage` unsigned by default; sign release
  checksums (GPG/cosign) if distributing outside GitHub Releases.
- Baseline bundles built by CI on tags/dispatch are **unsigned**; do not
  distribute them.

## 11. CI

`.github/workflows/desktop.yml` (separate from `ci.yml`, **not a required check**):

| Job | When | What |
| --- | --- | --- |
| `desktop` (ubuntu) | PRs/pushes touching `desktop/**` | `make desktop-check` (full), debug build, smoke e2e |
| `bundle` (ubuntu, macOS, windows) | `workflow_dispatch`, tags `desktop-v*` | `tauri build`, upload bundles |

Cargo is cached with `rust-cache`; actions are pinned by SHA. Do not add the
macOS/Windows matrix to PRs (cost). Do not make `desktop` required without
maintainer sign-off.

## 12. Definition of done

- [ ] Logic with a security implication lives in `herbie-desktop-core` with tests (incl. hostile input).
- [ ] New IPC command: all 5 places updated, `guard()` first, typed input, `AppError` out, no secrets returned.
- [ ] No new capability/permission without justification; none of `fs:`, `shell:`, `http:`, `core:*` for the webview; no `remote` block.
- [ ] No new network origin, CSP loosening, `unsafe-*`, `withGlobalTauri` expansion, or remote script.
- [ ] Nothing sensitive in logs, errors, `config.json` or git.
- [ ] `make desktop-check` passes (full workspace, not "skipped") and the `desktop` CI job is green.
- [ ] Smoke e2e passes; extended if you added startup behaviour.
- [ ] `make check` and `make fe-check` still pass (no unrelated regressions).
- [ ] ADR updated if the architecture/threat model changed; this guide updated if the process changed.
- [ ] PR description lists: what changed, security impact, what was *not* verified.

## 13. Gotchas

- Tauri CSP only governs **bundled** pages. The Herbie-served SPA uses the
  server/nginx headers; the shell cannot and should not relax them.
- On Windows/Android the local origin is `http(s)://tauri.localhost`, on
  macOS/Linux `tauri://localhost`; always use `is_local_app_url`, never string
  compare.
- `on_navigation` sees programmatic `navigate()` too; core policy must allow
  every URL we navigate to ourselves.
- macOS needs the Edit menu for copy/paste shortcuts; do not remove it.
- Dev deep links on Linux/Windows are registered at runtime in debug builds;
  packaged builds register `herbie://` via the installer.
- Tray icon, global shortcut and native notifications are **best-effort**:
  headless desktops (CI's xvfb) and desktops without a tray may refuse them;
  the app logs a warning and runs on. Never fail startup for them.
- The `window.Notification` shim replaces whatever the webview provides so
  notifications behave identically on all platforms; it must keep failing
  closed (silent no-op) when the IPC is denied.
