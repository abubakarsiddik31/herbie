# Agent rules for `desktop/`

Read [GUIDE.md](GUIDE.md) first; architecture is in `docs/adr/desktop-0001-architecture.md`.

1. **Policy in core.** Validation/allow-deny logic goes in `crates/herbie-desktop-core` with unit tests (hostile inputs). `src-tauri` is thin glue.
2. **New IPC command = 5 places**: core logic, `commands.rs` (`guard(&window)?` first), `generate_handler!`, `build.rs` `COMMANDS`, `capabilities/main-local.json` `allow-*`. `cargo test` enforces consistency.
3. **Typed input, `AppError` output.** Enums/newtypes, never raw paths/URLs. Log the cause, return a safe message. No `unwrap/expect/panic` outside tests.
4. **Least privilege is non-negotiable.** No `fs:`/`shell:`/`http:`/`core:*`/wildcard permissions for the webview, no `remote` capability, no `dangerous*` config, no CSP loosening, no remote scripts, no `innerHTML`.
5. **Secrets** only in the OS keychain (`SecretStore`) or CI secrets. Never in `config.json`, logs, localStorage, code, or git. Never commit `*.key`.
6. **Don't touch the server's security** (CORS, cookies, CSP) from desktop work. If you think you must, stop and write an ADR.
7. **Do not fork `frontend/`.** Desktop shows the server-served UI.
8. **Before you say done:** `make desktop-check` (full, not "skipped" — use CI if you lack WebKit libs), then `make check` and `make fe-check`. Say honestly what you could not run.
9. Branches: `feat/<slug>` (no tool names). Commit trailer per repo convention.
10. Unsure about a Tauri API? Read the crate source in `~/.cargo/registry` or docs.rs for the pinned version; do not guess signatures.
