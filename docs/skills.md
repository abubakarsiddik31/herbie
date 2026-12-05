# Skills library

A skill is written know-how a bot follows for a specific task: a **name**, **when to use it**, and
markdown **steps**. Skills are per user and shared by all of that user's bots.

## Use a skill

- **Bots pick them up on their own.** When a bot run starts, enabled skills whose name or
  description match the task are added to the run's system prompt inside a clearly delimited
  `[Saved skills …]` block (guidance only; it never overrides the task).
- **Explicitly.** Type `/` at the start of a message (or after a space) in a chat or a bot's task box
  and pick a skill. The composer inserts `/skill-name`; the backend injects that skill for the
  message. In plain chats only explicit `/skill-name` references are injected; bots also match by
  keyword.

## Matching

Deterministic keyword/phrase matching, no embeddings (`chat.MatchSkills`). Terms are lower-cased,
stop-words dropped and lightly stemmed (`expenses`/`expense`, `filing`/`filed`/`file`). Name terms
score 3, description terms 1, the whole name as a phrase +10. A skill matches when every term of its
name appears or its score is at least 4. At most 3 auto-matched skills (5 including explicit
references) are injected, each capped at 4000 characters.

## Manage skills

Sidebar → **Skills** (`/skills`), or the **Skills** button on the Bots page: list, create, edit,
delete, and enable/disable. Disabled skills are never injected and don't appear in the picker.

## Bots save skills too

Bot runs get a `save_skill` tool (`name`, `when_to_use`, `steps`). It stores a `source = bot` skill.
Saving the same name again refreshes the bot's own skill; a user-written skill is never overwritten.

## API

`/api/skills` (auth-scoped): `GET` list (`{skills, limit}`), `POST` create, `PATCH /{id}`,
`DELETE /{id}`. Names are normalised to lower-case hyphenated slugs (letters, digits, `-`, `_`,
max 48), unique per user (case-insensitive → `409 duplicate`). Description ≤ 500, steps ≤ 8000
characters. A user holds at most 50 skills (`409 skill_limit`; `save_skill` is told the library is
full).
