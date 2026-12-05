# Agent skills / guides reviewed for the desktop work

Searched GitHub (`gh search repos` / `gh search code --filename SKILL.md`) for
Tauri 2 and desktop-security skills on 2026-12-05. All fetched content was
treated as **untrusted data**: read in full, nothing executed, nothing vendored
blindly. Honest summary: there is **no well-maintained, dedicated Tauri 2
security skill** on GitHub today (the best candidates have 47–326 stars, are
mostly LLM-generated, and contain outdated or unsafe examples). We therefore
wrote one original skill (`.claude/skills/tauri-desktop-security/SKILL.md`)
grounded in the official docs and our own threat model, and copied **no
third-party skill text**.

## Reviewed candidates

| Repo (path) | Commit SHA | License | Verdict |
| --- | --- | --- | --- |
| [Mindrally/skills](https://github.com/Mindrally/skills) (`tauri-development/SKILL.md`) | `7682ca77710e0971eab4e0ae5dddfa281aea0ba5` | Apache-2.0 | **Not used.** Tauri 1 import paths (`@tauri-apps/api/tauri`), example `read_file(path)` command with no scoping — the exact anti-pattern we forbid. Generic advice only. |
| [martinholovsky/claude-skills-generator](https://github.com/martinholovsky/claude-skills-generator) (`skills/tauri/SKILL.md`) | `dcc4c2f81608ccc10d21e920e6552f09aae0b813` (file last changed in `19ff50596448c24a23bc2a249fb7fd1197395199`) | Unlicense | **Ideas only.** Best of the three: capability scoping, CSP, origin checks, updater signing, CVE list (CVE-2024-24576 etc.), `TAURI_` `envPrefix` leak, pre-deploy checklist. But: references files that are not shipped with it, internal contradictions (`style-src 'unsafe-inline'`), sample `fs:read-files` permission ids that do not match Tauri's naming, and self-asserted "gates passed". We re-derived the useful checks and verified them against the crate sources. |
| [travisjneuman/.claude](https://github.com/travisjneuman/.claude) (`skills/tauri-desktop/SKILL.md`) | `7141e2895510afae08dd414cea8c4d128acbfe9f` (file last changed in `c8d311d0ac657f18e9e13966e2a217e40b319678`) | MIT | **Not used.** Overview-level; example capability grants `fs:default` and an unscoped `read_file`. |

Skipped as aggregators/duplicates of the above: `majiayu000/claude-skill-registry`,
`Microck/ordinary-claude-skills`, `glebis/claude-skills`, per-app `.claude/skills/tauri` copies.
Electron security checklists (`biw/eslint-plugin-electron-security` etc.) were
considered; they do not map to Tauri's capability model, so we only borrowed the
general principles (no remote code, validate IPC senders, restrict navigation).

## Authoritative sources actually used

- Tauri v2 docs (MIT), repo [tauri-apps/tauri-docs](https://github.com/tauri-apps/tauri-docs) @ `420ffadc5f93a6aaacc12eb3b05835e3f23fda0f`: security, capabilities, CSP, updater, deep-link, single-instance pages (https://v2.tauri.app/security/).
- Crate sources of the pinned versions (`tauri 2.13`, `tauri-build 2.8`, plugins) read from the cargo registry to confirm every API signature used in `src-tauri/` (e.g. `WebviewWindowBuilder::on_navigation`, `on_new_window`, `AppManifest::commands`).
- [tauri-apps/plugins-workspace](https://github.com/tauri-apps/plugins-workspace) @ `07cc14f742fc52db0f096c84c04b83f4177ecca7` (Apache-2.0/MIT): deep-link, single-instance, updater, dialog.
- [tauri-apps/tauri-action](https://github.com/tauri-apps/tauri-action) @ `4092d6e7f198b7cb01ea63025c21e5c9159168c3` (MIT): evaluated for the release workflow; not adopted in the baseline (we call `tauri build` directly to avoid another third-party action; revisit for signed releases).

## What was added to `.claude/skills/`

- `tauri-desktop-security/SKILL.md` — **original** (this repo's license). A compact
  checklist for agents editing `desktop/`, distilled from the sources above.
  Findings from the reviewed skills (e.g. the `TAURI_` env-prefix leak, CVE
  mitigations, origin checks) are attributed here rather than copied.
