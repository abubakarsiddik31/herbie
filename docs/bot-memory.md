# Bot memory

Bots remember what matters between conversations, and you can read, edit, download or delete anything
they keep. This extends herbie's existing memory (`user_memories`, `bot_memories`) with a bot scope and
a lifecycle; it is not a separate system.

## Scopes

| Scope | Stored in | Who writes | Who reads |
| --- | --- | --- | --- |
| **Bot** (private) | `bot_memories` | that bot, via `remember` / `forget`; the user, by hand | that bot only |
| **Shared** | `user_memories` (global + the conversation's project) | the user, plain chats (`remember`), auto-capture | every bot and every chat |

Bots **read** shared memory but never write it: a bot run's `remember` always targets that bot's own
notes. A bot can never read, rewrite or forget another bot's notes — the bot id comes from the run, never
from model input, and note ids the model passes are resolved only among that bot's own notes.

Manage shared memory in **Preferences**; the bot page links there.

## Lifecycle of a bot note

- **One fact per note**, normalized to a single line, at most 512 bytes.
- **Cap per bot**: 4 KB of notes in total (`BOT_MEMORY_MAX_KB`). When the bot's `remember` would overflow
  it, the oldest notes (by last write) are dropped to make room and the tool result says which.
- **Rewrite, don't duplicate**: saving the same fact again refreshes the existing note; passing
  `replaces=<id>` rewrites a note whose fact changed; `forget` deletes one that stopped being true.
- **By hand**: the user can add, edit and delete notes on the bot's Workspace tab. Hand edits never evict:
  if the notes are full the API answers `409 memory_full` and the user deletes something first.
- **Download**: `GET /api/bots/{id}/memories/download` returns the notes as `MEMORY.md`.

## Injection

Every bot run's system prompt contains, in order:

1. `[Shared memory: …]` — the user's shared notes (token-bounded, ~1500 tokens), read-only for the bot.
2. The bot's persona, then a `<bot_memory scope="private" cap_bytes="…">` block with its own notes, most
   recent first, each tagged `[id]`. The block is bounded by the cap (notes that don't fit are skipped),
   and `</bot_memory` inside a note is defanged so a note cannot close the block.

## API

| Method | Path | |
| --- | --- | --- |
| GET | `/api/bots/{id}/memories` | `{memories, usedBytes, capBytes}` |
| POST | `/api/bots/{id}/memories` | add a note by hand |
| PATCH | `/api/bots/{id}/memories/{memoryId}` | rewrite a note |
| DELETE | `/api/bots/{id}/memories/{memoryId}` | delete a note |
| GET | `/api/bots/{id}/memories/download` | `MEMORY.md` |
