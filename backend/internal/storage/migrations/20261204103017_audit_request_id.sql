-- +goose Up
-- Correlate audit rows with the request that produced them, and keep rows
-- when the acting account is deleted: user_id is set to NULL (the actor
-- stays in caller_id) instead of cascading the evidence away.
ALTER TABLE "tool_audit_logs" ADD COLUMN IF NOT EXISTS "request_id" text NOT NULL DEFAULT '';
ALTER TABLE "tool_audit_logs" ALTER COLUMN "user_id" DROP NOT NULL;
ALTER TABLE "tool_audit_logs" DROP CONSTRAINT IF EXISTS "tool_audit_logs_user_id_fkey";
ALTER TABLE "tool_audit_logs"
  ADD CONSTRAINT "tool_audit_logs_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS "idx_tool_audit_logs_created" ON "tool_audit_logs" ("created_at" DESC);

-- +goose Down
DROP INDEX IF EXISTS "idx_tool_audit_logs_created";
DELETE FROM "tool_audit_logs" WHERE "user_id" IS NULL;
ALTER TABLE "tool_audit_logs" DROP CONSTRAINT IF EXISTS "tool_audit_logs_user_id_fkey";
ALTER TABLE "tool_audit_logs"
  ADD CONSTRAINT "tool_audit_logs_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON DELETE CASCADE;
ALTER TABLE "tool_audit_logs" ALTER COLUMN "user_id" SET NOT NULL;
ALTER TABLE "tool_audit_logs" DROP COLUMN IF EXISTS "request_id";
