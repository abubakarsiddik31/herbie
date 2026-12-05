# Bot templates

Ready-made bots for common jobs, offered as a gallery on the Bots page ("Start from a template").

- **Catalog**: built-in Go code in `backend/internal/bottemplates` (no table). Each template has an id,
  name, description, example output, bot instructions, the tools it relies on, a draft cron routine,
  per-bot budget defaults and a suggested model (applied only if that model is configured).
- **Templates**: morning-briefing, inbox-triage, topic-digest, research-brief, site-monitor, slack-digest.
- **API**
  - `GET /api/bot-templates` — catalog with per-user tool readiness (`available` / `needs`) and the
    user's existing bot per template (`bot`).
  - `POST /api/bot-templates/{id}/instantiate` body `{ "timezone": "Europe/Berlin" }` (optional, default UTC) —
    creates the bot and its routine (**paused**, in that timezone). `201` + `created: true` when new.
- **Idempotence**: `bots.template_id` (migration `20261206110000_bot_templates`) with a unique index on
  `(user_id, template_id)`. Instantiating again returns the existing bot (`200`, `created: false`);
  an archived one is restored. A concurrent duplicate resolves to the winner.
- **Tools are not per-bot**: herbie enables tools per user/server, so a template's tools are
  suggestions with readiness hints ("Connect Gmail"); nothing is connected on the user's behalf.
