-- +goose Up
-- Bot memory scopes: a normalized key per note so a re-saved fact replaces
-- instead of duplicating, and an (bot, updated_at) index for oldest-first
-- eviction when a bot's notes outgrow their cap.
ALTER TABLE bot_memories ADD COLUMN content_key text;
UPDATE bot_memories SET content_key = lower(regexp_replace(btrim(content), '\s+', ' ', 'g'));
ALTER TABLE bot_memories ALTER COLUMN content_key SET NOT NULL;

-- Collapse pre-existing duplicates (keep the oldest) so the unique index applies.
DELETE FROM bot_memories m USING bot_memories o
  WHERE m.bot_id = o.bot_id AND m.content_key = o.content_key
    AND (m.created_at, m.id) > (o.created_at, o.id);

CREATE UNIQUE INDEX idx_bot_memories_dedupe ON bot_memories (bot_id, content_key);
CREATE INDEX idx_bot_memories_updated ON bot_memories (bot_id, updated_at DESC);

-- +goose Down
DROP INDEX IF EXISTS idx_bot_memories_updated;
DROP INDEX IF EXISTS idx_bot_memories_dedupe;
ALTER TABLE bot_memories DROP COLUMN IF EXISTS content_key;
