-- +goose Up
-- Memory 2.0: pin, scope (global/project), review status, source and a
-- normalized key for dedupe.
ALTER TABLE user_memories ADD COLUMN pinned boolean NOT NULL DEFAULT false;
ALTER TABLE user_memories ADD COLUMN scope text NOT NULL DEFAULT 'global';
ALTER TABLE user_memories ADD COLUMN project_id uuid REFERENCES projects(id) ON DELETE CASCADE;
ALTER TABLE user_memories ADD COLUMN status text NOT NULL DEFAULT 'active';
ALTER TABLE user_memories ADD COLUMN source text NOT NULL DEFAULT 'user';
ALTER TABLE user_memories ADD COLUMN content_key text;

UPDATE user_memories SET content_key = lower(regexp_replace(btrim(content), '\s+', ' ', 'g'));
ALTER TABLE user_memories ALTER COLUMN content_key SET NOT NULL;

-- Collapse pre-existing duplicates (keep the oldest) so the unique index applies.
DELETE FROM user_memories m USING user_memories o
  WHERE m.user_id = o.user_id AND m.content_key = o.content_key
    AND (m.created_at, m.id) > (o.created_at, o.id);

ALTER TABLE user_memories ADD CONSTRAINT user_memories_scope_chk
  CHECK ((scope = 'global' AND project_id IS NULL) OR (scope = 'project' AND project_id IS NOT NULL));
ALTER TABLE user_memories ADD CONSTRAINT user_memories_status_chk
  CHECK (status IN ('active', 'proposed'));
ALTER TABLE user_memories ADD CONSTRAINT user_memories_source_chk
  CHECK (source IN ('user', 'tool', 'auto', 'import'));

CREATE UNIQUE INDEX idx_user_memories_dedupe ON user_memories
  (user_id, COALESCE(project_id, '00000000-0000-0000-0000-000000000000'::uuid), content_key);
CREATE INDEX idx_user_memories_project ON user_memories (project_id) WHERE project_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS idx_user_memories_project;
DROP INDEX IF EXISTS idx_user_memories_dedupe;
ALTER TABLE user_memories DROP CONSTRAINT IF EXISTS user_memories_source_chk;
ALTER TABLE user_memories DROP CONSTRAINT IF EXISTS user_memories_status_chk;
ALTER TABLE user_memories DROP CONSTRAINT IF EXISTS user_memories_scope_chk;
ALTER TABLE user_memories DROP COLUMN IF EXISTS content_key;
ALTER TABLE user_memories DROP COLUMN IF EXISTS source;
ALTER TABLE user_memories DROP COLUMN IF EXISTS status;
ALTER TABLE user_memories DROP COLUMN IF EXISTS project_id;
ALTER TABLE user_memories DROP COLUMN IF EXISTS scope;
ALTER TABLE user_memories DROP COLUMN IF EXISTS pinned;
