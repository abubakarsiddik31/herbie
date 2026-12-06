-- +goose Up
-- Workflow templates: a workflow created from a built-in template remembers
-- which one, so instantiating the same template again returns the existing
-- workflow instead of a duplicate (one workflow per user + template).
ALTER TABLE "workflows" ADD COLUMN "template_id" text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX "idx_workflows_user_template" ON "workflows" ("user_id", "template_id") WHERE "template_id" <> '';

-- +goose Down
-- destructive: drops workflows.template_id; template provenance cannot be recovered
DROP INDEX IF EXISTS "idx_workflows_user_template";
ALTER TABLE "workflows" DROP COLUMN IF EXISTS "template_id";
