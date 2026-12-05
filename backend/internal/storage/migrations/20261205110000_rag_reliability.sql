-- +goose Up
-- Durable ingestion queue state, content-hash dedupe, and a CHECK on status.
ALTER TABLE documents ADD COLUMN content_hash text;
ALTER TABLE documents ADD COLUMN attempts integer NOT NULL DEFAULT 0;
ALTER TABLE documents ADD COLUMN next_attempt_at timestamptz NOT NULL DEFAULT now();
ALTER TABLE documents ADD COLUMN locked_at timestamptz;
ALTER TABLE documents ADD COLUMN status_changed_at timestamptz NOT NULL DEFAULT now();

UPDATE documents SET status = 'pending' WHERE status = 'processing';
ALTER TABLE documents ALTER COLUMN status SET DEFAULT 'pending';
ALTER TABLE documents ADD CONSTRAINT documents_status_chk
  CHECK (status IN ('pending', 'processing', 'ready', 'failed'));

CREATE UNIQUE INDEX idx_documents_hash_scope ON documents
  (user_id, COALESCE(project_id, '00000000-0000-0000-0000-000000000000'::uuid), content_hash)
  WHERE content_hash IS NOT NULL;
CREATE INDEX idx_documents_queue ON documents (next_attempt_at) WHERE status = 'pending';
CREATE INDEX idx_documents_locked ON documents (locked_at) WHERE status = 'processing';

-- +goose Down
DROP INDEX IF EXISTS idx_documents_locked;
DROP INDEX IF EXISTS idx_documents_queue;
DROP INDEX IF EXISTS idx_documents_hash_scope;
ALTER TABLE documents DROP CONSTRAINT IF EXISTS documents_status_chk;
UPDATE documents SET status = 'processing' WHERE status = 'pending';
ALTER TABLE documents ALTER COLUMN status SET DEFAULT 'processing';
ALTER TABLE documents DROP COLUMN IF EXISTS status_changed_at;
ALTER TABLE documents DROP COLUMN IF EXISTS locked_at;
ALTER TABLE documents DROP COLUMN IF EXISTS next_attempt_at;
ALTER TABLE documents DROP COLUMN IF EXISTS attempts;
ALTER TABLE documents DROP COLUMN IF EXISTS content_hash;
