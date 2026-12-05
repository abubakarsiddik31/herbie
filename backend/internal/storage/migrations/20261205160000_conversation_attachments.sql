-- +goose Up
-- Chat attachments persist as documents scoped to one conversation. They are
-- searched only in that conversation and removed with it.
ALTER TABLE documents ADD COLUMN conversation_id uuid REFERENCES conversations(id) ON DELETE CASCADE;
CREATE INDEX idx_documents_conversation ON documents (conversation_id) WHERE conversation_id IS NOT NULL;

-- Dedupe per scope: the same file may be a library document and an attachment.
DROP INDEX IF EXISTS idx_documents_hash_scope;
CREATE UNIQUE INDEX idx_documents_hash_scope ON documents
  (user_id, COALESCE(project_id, '00000000-0000-0000-0000-000000000000'::uuid),
   COALESCE(conversation_id, '00000000-0000-0000-0000-000000000000'::uuid), content_hash)
  WHERE content_hash IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS idx_documents_hash_scope;
DELETE FROM documents WHERE conversation_id IS NOT NULL;
CREATE UNIQUE INDEX idx_documents_hash_scope ON documents
  (user_id, COALESCE(project_id, '00000000-0000-0000-0000-000000000000'::uuid), content_hash)
  WHERE content_hash IS NOT NULL;
DROP INDEX IF EXISTS idx_documents_conversation;
ALTER TABLE documents DROP COLUMN IF EXISTS conversation_id;
