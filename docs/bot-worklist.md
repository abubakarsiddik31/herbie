# Bot open work list and follow-ups

Each bot keeps a short to-do list of things it still owes you. The bot maintains
it itself while it works; you can add, complete or remove items in the bot's
**Work list** tab.

## Tools (bot runs only)

| Tool | What it does |
| --- | --- |
| `add_work_item(text)` | Record a promise or unfinished task (max 300 chars, 50 open items). |
| `complete_work_item(id)` | Mark an item done; its pending follow-ups are cancelled. |
| `remove_work_item(id)` | Drop an item that no longer applies. |
| `set_followup(id, at \| in_hours, note?)` | Schedule a one-shot check on an open item, 1 minute to 90 days ahead, max 20 pending per bot. |

The open items (oldest first, at most 25, ids shortened to 8 characters) and the
pending follow-ups are appended to the bot's system prompt with the current UTC
time. An empty list adds nothing.

## Follow-ups

A follow-up is bound to the conversation it was set in and rides the routine
scheduler's tick. When it is due:

- item done or deleted, or the owner suspended: it settles as `skipped` and the
  bot stays quiet (no run, no message, no spend);
- bot archived or conversation gone: `cancelled`;
- conversation busy or waiting on an approval: left pending and retried next tick;
- otherwise one short background run (trigger `followup`) is queued on that
  conversation. The bot re-checks, completes the item if it can, and posts a
  brief message only if the item is still outstanding.

Pending follow-ups (and recently settled ones) are listed in the Work list tab,
where you can cancel them.

## API

- `GET /api/bots/{id}/worklist` → `{items, followups}`
- `POST /api/bots/{id}/worklist` `{text}`
- `PATCH /api/bots/{id}/worklist/{itemId}` `{text?, status?: open|done}`
- `DELETE /api/bots/{id}/worklist/{itemId}`
- `DELETE /api/bots/{id}/followups/{followupId}`

Tables: `bot_worklist_items`, `bot_followups` (migration `20261206204700`).
