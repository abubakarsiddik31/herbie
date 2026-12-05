---
name: tauri-desktop-security
description: Use when adding or changing anything under desktop/ (Tauri 2 shell): IPC commands, capabilities, CSP, navigation, deep links, updater, secrets, release signing. Gives the least-privilege checklist and the repo's 5-place IPC rule.
---

# Tauri 2 desktop security checklist (Herbie)

Read `desktop/GUIDE.md` and `desktop/AGENTS.md` first. This is the condensed
review checklist; the guide is authoritative.

## Mental model

- Herbie desktop is a **thin client**: the webview shows the user's Herbie
  server. Remote pages get **no IPC** (capability has no `remote` block).
- Rust decides policy; the webview is untrusted input. Policy code lives in
  `desktop/crates/herbie-desktop-core` (unit-testable without WebKit).

## Adding an IPC command (all five, or tests fail)

1. core logic + tests (typed input, hostile cases)
2. `src-tauri/src/commands.rs`: `guard(&window)?` first, `Result<T, AppError>`
3. `generate_handler![...]` in `src-tauri/src/lib.rs`
4. `COMMANDS` in `src-tauri/build.rs` (creates the `allow-*` permission)
5. `allow-<kebab-name>` in `src-tauri/capabilities/main-local.json`

## Review questions

- Can a remote page, an iframe, or a deep link reach this? (It must not.)
- Is any path/URL/command accepted as a raw string? Use enums/newtypes/validators.
- Does the error text, log line, or config leak a path, URL, token or secret?
- Did a permission broaden (`*`, `:default`, `fs:`, `shell:`, `http:`, `core:*`, `updater:`)? Use Rust-side APIs instead.
- Did CSP gain `unsafe-*`, wildcard, `http:`/`https:` sources? Don't.
- Did navigation policy (`nav.rs`) allow a new scheme/host? Needs tests + ADR note.
- Do deep-link inputs still pass `deeplink::parse` (strict charset; `connect` only pre-fills)?
- Secrets: OS keychain via `SecretKey`; never returned to the webview; never in `config.json`/localStorage.

## Known pitfalls (from Tauri advisories and prior art)

- Never expose `TAURI_*` env vars to a frontend bundler (`envPrefix`): leaks the updater signing key (CVE-2023-46115).
- Keep Rust current: Windows command-argument injection (CVE-2024-24576, fixed Rust 1.77.2) affects any code that spawns processes with user data. We spawn none; keep it that way.
- iframes/remote origins can bypass naive origin checks (CVE-2024-35222): rely on ACL + our `guard`, don't invent string-matching origin checks.
- Overly broad fs/glob scopes (CVE-2022-46171 class): we grant no fs to the webview at all.
- CSP applies to bundled assets only; the server-delivered UI is governed by the server's headers. Never loosen server CORS/cookies/CSP from desktop work.
- (CVE ids above come from third-party summaries; confirm in the GitHub advisory DB before citing externally.)
- Updater: keep signature verification on; endpoints https; the committed pubkey is a stub; private keys only in CI secrets.

## Before saying "done"

`make desktop-check` (full, or via CI), `make check`, `make fe-check`; state
honestly what could not be run (e.g. no WebKit libs locally).
