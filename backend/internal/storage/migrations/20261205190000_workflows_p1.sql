-- +goose Up
-- Workflows P1: cron schedule columns, graph version history, run replay lineage.
ALTER TABLE "workflows"
  ADD COLUMN "schedule_cron" text NOT NULL DEFAULT '',
  ADD COLUMN "schedule_timezone" text NOT NULL DEFAULT 'UTC',
  ADD COLUMN "last_scheduled_at" timestamptz NULL,
  ADD COLUMN "version" integer NOT NULL DEFAULT 1;
CREATE INDEX "idx_workflows_scheduled" ON "workflows" ("trigger_type") WHERE "is_active" = true AND "trigger_type" = 'schedule';

CREATE TABLE "workflow_versions" (
  "workflow_id" uuid NOT NULL,
  "version" integer NOT NULL,
  "name" text NOT NULL,
  "nodes" jsonb NOT NULL DEFAULT '[]'::jsonb,
  "edges" jsonb NOT NULL DEFAULT '[]'::jsonb,
  "note" text NOT NULL DEFAULT '',
  "created_at" timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("workflow_id", "version"),
  CONSTRAINT "workflow_versions_workflow_id_fkey" FOREIGN KEY ("workflow_id") REFERENCES "workflows" ("id") ON DELETE CASCADE
);

-- Backfill: every existing workflow starts with its current graph as v1.
INSERT INTO "workflow_versions" ("workflow_id", "version", "name", "nodes", "edges", "note")
SELECT "id", 1, "name", "nodes", "edges", 'initial' FROM "workflows";

ALTER TABLE "workflow_runs"
  ADD COLUMN "workflow_version" integer NOT NULL DEFAULT 0,
  ADD COLUMN "replay_of" uuid NULL,
  ADD CONSTRAINT "workflow_runs_replay_of_fkey" FOREIGN KEY ("replay_of") REFERENCES "workflow_runs" ("id") ON DELETE SET NULL;

-- +goose Down
ALTER TABLE "workflow_runs" DROP CONSTRAINT IF EXISTS "workflow_runs_replay_of_fkey";
ALTER TABLE "workflow_runs" DROP COLUMN IF EXISTS "replay_of", DROP COLUMN IF EXISTS "workflow_version";
DROP TABLE IF EXISTS "workflow_versions";
DROP INDEX IF EXISTS "idx_workflows_scheduled";
ALTER TABLE "workflows"
  DROP COLUMN IF EXISTS "version",
  DROP COLUMN IF EXISTS "last_scheduled_at",
  DROP COLUMN IF EXISTS "schedule_timezone",
  DROP COLUMN IF EXISTS "schedule_cron";
