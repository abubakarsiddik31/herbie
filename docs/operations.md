# Operations: data safety

Runbook for backing up, restoring and rotating secrets. Everything here is
exercised by CI (`data-safety` job) or by Go tests unless noted.

## Where data lives

| Store | Holds | Backed up by `scripts/backup.sh` |
| --- | --- | --- |
| PostgreSQL | everything authoritative: users, conversations, workflows, vault ciphertext, `goose_db_version` | yes (`pg_dump -Fc`) |
| MinIO (`rag` profile) | original uploaded documents | yes (`mc mirror`), skip with `--skip-minio` |
| Weaviate (`rag` profile) | embeddings derived from documents | no, it is rebuildable |

A backup holds vault *ciphertext* but not the vault keys. Store
`CREDENTIAL_ENCRYPTION_KEY` (and any `CREDENTIAL_ENCRYPTION_KEY_PREVIOUS`
entries) in a secret manager separate from the backups: a restore without the
matching keys leaves stored provider keys and tool credentials unreadable.
`MANIFEST` lists the key ids present (`vault_key_ids=`) so you know which
keys a given backup needs.

Backups also contain password hashes, conversations and the plaintext
`tools.headers` / `mcp_servers.headers` columns (see below). Treat them as
secrets: the scripts create them mode `0700`, keep them off shared disks and
encrypt them at rest wherever they are copied.

## Backup

```bash
set -a; . ./.env; set +a              # or export DATABASE_URL yourself
scripts/backup.sh                     # ./backups/<UTC timestamp>/
scripts/backup.sh /srv/backups/herbie-2026-12-04 --skip-minio
```

- Refuses to write into an existing directory.
- `db.dump` is `pg_dump -Fc --no-owner`. `pg_dump` must not be older than the
  server: set `PG_CLIENT_IMAGE=postgres:17-alpine` (any image matching your
  server) to run the PostgreSQL client tools through
  `docker run --rm --network host`. The script never starts docker unless that
  variable (or `MC_IMAGE`) is set.
- MinIO is mirrored with `mc mirror --preserve` using `MINIO_ENDPOINT`,
  `MINIO_ACCESS_KEY`, `MINIO_SECRET_KEY`, `MINIO_USE_SSL` and
  `DOCUMENTS_BUCKET` (default `golem-chatbot-documents`). Use `MC_IMAGE=minio/mc`
  if `mc` is not installed. Pass `--skip-minio` when RAG is disabled.
- `MANIFEST` records sha256 sums, the goose schema version, Postgres versions
  and vault key-id counts. It never contains secrets or stored values.
- Credentials in `DATABASE_URL` are visible to other local users in the process
  list while `pg_dump` runs; run backups from a host you control.

Schedule it (cron, systemd timer) and copy the directory off the machine.
A backup you have not restored is not a backup: run the drill below, and rehearse
a restore of your latest real backup into a throwaway database regularly.

## Restore

```bash
scripts/restore.sh backups/20261204T120000Z \
  --target-url 'postgres://user:pass@host:5432/herbie_restore?sslmode=disable'
```

- The target is always explicit: the script never reads `.env` or
  `DATABASE_URL`.
- Checksums in `MANIFEST` are verified before anything is touched.
- It refuses any target that has tables in the `public` schema. Restore into a
  fresh, empty database, then repoint the application.
- `--force-wipe` drops the `public` schema first. It asks you to type the
  database name, or accepts `--yes` for automation. Use it only on a database you
  mean to replace.
- Restore runs `pg_restore --no-owner --exit-on-error -1`, so it is all or
  nothing, and then checks that the restored goose version matches the backup.
  Run it as the database owner or a superuser.
- MinIO objects are restored only when `MINIO_ENDPOINT`, `MINIO_ACCESS_KEY` and
  `MINIO_SECRET_KEY` are set explicitly, without overwriting existing objects
  unless `--force-wipe` is given. Use `--skip-minio` to leave object storage alone.
- Weaviate is not restored. Originals stay in MinIO and document rows in
  Postgres, but there is no re-index command yet, so vector search for existing
  documents returns nothing until each document is uploaded again.

### Restore drill

`scripts/restore-drill.sh` builds throwaway databases `herbie_drill_src`,
`herbie_drill_dst` and `herbie_drill_bad`, migrates and seeds the source, backs
it up with `backup.sh`, restores into an empty database and asserts that row
counts, content digests and a sentinel secret value match. It also asserts that
restore **fails** against a non-empty target and against a tampered backup, and
that `--force-wipe --yes` reproduces the data. It drops its databases on exit.

```bash
DRILL_PG_BASE=postgres://postgres:postgres@localhost:5432 \
PG_CLIENT_IMAGE=postgres:17-alpine scripts/restore-drill.sh
```

CI runs it against a Postgres 17 service on every pull request.

## Vault key rotation

Provider keys (`user_provider_keys.encrypted_key`) and workflow/tool credentials
(`workflow_credentials.data`) are AES-256-GCM envelopes
`{"_enc": "...", "kid": "<key id>"}`. Rows written before key ids existed have no
`kid` and count as id `v0`.

| Variable | Meaning |
| --- | --- |
| `CREDENTIAL_ENCRYPTION_KEY` | primary secret; all new writes use it. Falls back to `JWT_SECRET` when unset (the server logs a warning). |
| `CREDENTIAL_ENCRYPTION_KEY_ID` | id of the primary key, default `v0` |
| `CREDENTIAL_ENCRYPTION_KEY_PREVIOUS` | comma-separated `id:secret` pairs that stay readable but are never written with. Ids must be unique; secrets must not contain commas. |

Procedure (assume rows currently sit under `v0`):

1. **Back up** (`scripts/backup.sh`) and keep that backup until the end.
2. Generate a secret (`openssl rand -base64 32`) and set, keeping the old value
   readable. If `CREDENTIAL_ENCRYPTION_KEY` was unset, the old value is your
   current `JWT_SECRET`:
   ```bash
   CREDENTIAL_ENCRYPTION_KEY=<new secret>
   CREDENTIAL_ENCRYPTION_KEY_ID=v1
   CREDENTIAL_ENCRYPTION_KEY_PREVIOUS=v0:<old secret>
   ```
3. **Deploy.** New writes use `v1`; every existing row is still readable. The
   startup warning about the `JWT_SECRET` fallback should be gone.
4. **Dry run** with the same environment as the server (the command needs
   `DATABASE_URL`, `JWT_SECRET` and a provider key because it reuses the server
   config; it does not migrate and does not start the HTTP server):
   ```bash
   server rotate-vault-key
   # docker: docker run --rm --env-file .env <image> rotate-vault-key
   ```
   It decrypts every envelope (so an unreadable row, or a primary key that does
   not match the data, fails here), re-encrypts and round-trip-verifies the rows
   not yet under the primary key, rolls back, and prints rows per key id before
   and after.
5. **Apply:** `server rotate-vault-key --apply`. One transaction, with writers
   to the two tables blocked briefly: either every row moves to `v1` or none do,
   `updated_at` is untouched, and an error names the table and row (never the
   secret). It refuses to run when rows sit under another key id but
   `CREDENTIAL_ENCRYPTION_KEY_PREVIOUS` is empty.
6. **Verify:** run the dry run again: all rows under `v1`, nothing to rotate.
   Exercise one BYOK key and one connected tool.
7. **Drop `CREDENTIAL_ENCRYPTION_KEY_PREVIOUS`** only after a full release
   cycle, once no instance older than the rotation can still write and the dry
   run shows no rows outside `v1`. An instance still running the previous release
   during a rolling deploy writes legacy (kid-less) envelopes; they stay readable
   through `_PREVIOUS`, and a re-run of step 5 moves them.

Plaintext legacy rows (values stored before the vault existed) are skipped;
`--include-plaintext` encrypts them as well.

Failure modes:

- A rotation that errors changes nothing; fix the named row (usually a value
  encrypted under a key you no longer have) and re-run.
- To undo a rotation, swap the roles (old secret as primary with id `v0`, new one
  in `_PREVIOUS`) and run `--apply` again. Do not roll back to a release older
  than key-id support after `--apply`: it cannot read `v1` rows.
- Some handlers (workflow credential reads, tool OAuth refresh) ignore decrypt
  errors, so a wrong key can look like "credential has no data" rather than an
  error. Always verify after changing keys.

## Rotating JWT_SECRET

`JWT_SECRET` signs 15-minute access tokens (HS256) and seals the short-lived
OAuth state cookies. Refresh tokens are not derived from it: they are random
opaque values stored hashed in Postgres with a 30-day lifetime and rotated on
use.

Because the vault falls back to `JWT_SECRET` when `CREDENTIAL_ENCRYPTION_KEY` is
unset, **decouple them first**:

1. Set `CREDENTIAL_ENCRYPTION_KEY` to the *current* `JWT_SECRET` value (id stays
   `v0`, so no data changes) and deploy. Confirm the fallback warning is gone.
2. Now change `JWT_SECRET` on all instances at once and deploy.

Effects of step 2: every outstanding access token stops verifying. The web
client retries once on `401` through `/api/auth/refresh` using the refresh cookie,
so signed-in users get a new access token without logging in again. Social-login
or tool-connect flows started before the change must be restarted. Mixed old/new instances during a rolling deploy
reject each other's tokens until the roll-out finishes. There is no
dual-secret window.

Changing `JWT_SECRET` *without* step 1 makes every stored credential
undecryptable.

## Not encrypted by the vault

`tools.headers` and `mcp_servers.headers` are stored as plaintext JSON. Do not
put long-lived secrets there unless your database and backups are protected
accordingly. Key rotation does not touch them.

## Migrations

Schema changes are hand-written goose files in
`backend/internal/storage/migrations/`, embedded in the server binary and applied
automatically at startup. `server migrate` applies them and exits (used by the
drill and handy before a deploy). `schema.hcl` and `atlas.sum` are the Atlas
description and hash file; refresh the hash with
`atlas migrate hash --dir file://backend/internal/storage/migrations` after adding
a migration. Do not run `atlas migrate diff` against `schema.hcl` while it has
drift: write the migration by hand.

`TestMigrationsLint` (plain Go, no database) runs in `make check` and fails when
a migration lacks `-- +goose Up` followed by `-- +goose Down`, has a Down section
with no SQL statement, or is missing from `atlas.sum`.

### Rollback policy

- **Down is for unreleased migrations, development, tests, and an immediate
  rollback right after a bad deploy while no data exists in the new shape.**
  Run it with the goose CLI
  (`go install github.com/pressly/goose/v3/cmd/goose@v3.27.3`, then
  `goose -dir backend/internal/storage/migrations postgres "$DATABASE_URL" down`).
- **In production, roll forward**: ship a new corrective migration. Never edit or
  delete a migration that has shipped; `atlas.sum` and every deployed database
  already depend on it.
- A Down that destroys data (drops a column or table, deletes rows) carries a
  `-- destructive:` comment saying what is lost, e.g.
  `-- destructive: drops messages.client_id; the values cannot be recovered`.
- Before releasing a risky migration, rehearse it: restore the latest backup
  into a throwaway database (`scripts/restore.sh ... --target-url`), point a local
  server at it and run `server migrate`.

## OCR for scanned PDFs

Scanned PDFs (pages that are images with no text layer) are indexed only when OCR is
configured. Set `OCR_MODEL` to a vision-capable model from the catalog (for example
`gemini-2.5-flash`); the page images are sent to that provider, so it is **off by default**.
No extra binary is needed.

- OCR off: a PDF with no readable text fails permanently with
  `... is a scanned PDF (N pages without a text layer) and OCR is unavailable: set OCR_MODEL ...`
  (visible on the document in the UI). Mixed PDFs index their text pages and skip the scans.
  After setting `OCR_MODEL`, use **Retry** on the failed document.
- OCR on: each scanned page is transcribed to Markdown, chunked with its page number, and cached
  in `pages.json` next to the original in object storage (OCR is paid per page, so it is never
  re-run for previews). Spend is recorded in the usage ledger as kind `ocr`.
- Citations with a page number open a page preview (`GET /api/documents/{id}/pages/{n}`);
  OCR'd pages are badged. Documents indexed before this feature fall back to re-reading the
  text layer of the original.

## Bot retries, budgets and notifications

Always-on bots run unattended, so each bot carries its own operating policy
(edit it in the bot form under "Unattended runs"):

- **Retries** — up to `maxRetries` (0–5, default 2) automatic retries of a
  failed run. The run goes back to `queued` with `retry_at` set and is not
  claimed until the backoff elapses: `BOT_RETRY_BASE_SECONDS` (30) doubling
  per retry, capped at `BOT_RETRY_MAX_SECONDS` (600). Budget stops, the
  per-run token hard stop and user cancels are never retried. Only the final
  outcome raises a notification; failed attempts' usage accumulates on the run.
- **Per-bot budgets** — optional daily/monthly USD caps over the bot's own
  runs (UTC windows, settled runs only). They stack with the per-user caps
  from the budget feature: a reached cap fails the run with
  `bot_budget_exceeded` before any model call, and the remaining headroom also
  tightens that run's token ceiling. Concurrent in-flight runs of one bot can
  overshoot by up to their own ceilings.
- **Notifications** — `notifyOn` is `failure` (default; failed runs and budget
  stops), `always`, or `none`. Each run yields one inbox entry (`GET
  /api/bot-notifications`, `POST /api/bot-notifications/read`), plus optional
  email (needs `SMTP_*`; otherwise the log mailer suppresses it) and a JSON
  webhook (also Slack/Discord-compatible via `text`/`content`). Webhook
  destinations are checked when saved and again at dial time (private
  addresses blocked unless `TOOL_ALLOW_PRIVATE_HOSTS=true`). Email/webhook
  delivery is best-effort and never affects the run's status.

The migration adds columns to `bots` and `bot_runs` and a `bot_notifications`
table; rolling back the code leaves them unused but harmless.
