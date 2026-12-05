-- +goose Up
-- Deep research: a first-class background run (plan -> search -> read ->
-- verify -> cited report). Progress, sources and claims are journaled as jsonb
-- so a reloaded page can render a run mid-flight.
CREATE TABLE "research_runs" (
  "id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "user_id" uuid NOT NULL,
  "conversation_id" uuid NULL,
  "bot_id" uuid NULL,
  "question" text NOT NULL,
  "model" text NOT NULL DEFAULT '',
  "status" text NOT NULL DEFAULT 'queued',
  "stage" text NOT NULL DEFAULT '',
  "plan" jsonb NOT NULL DEFAULT '{"items":[]}'::jsonb,
  "events" jsonb NOT NULL DEFAULT '[]'::jsonb,
  "sources" jsonb NOT NULL DEFAULT '[]'::jsonb,
  "claims" jsonb NOT NULL DEFAULT '[]'::jsonb,
  "report" text NOT NULL DEFAULT '',
  "error" text NOT NULL DEFAULT '',
  "input_tokens" integer NOT NULL DEFAULT 0,
  "output_tokens" integer NOT NULL DEFAULT 0,
  "requests" integer NOT NULL DEFAULT 0,
  "cost_micro_usd" bigint NOT NULL DEFAULT 0,
  "delivered_at" timestamptz NULL,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "started_at" timestamptz NULL,
  "finished_at" timestamptz NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "research_runs_status_check" CHECK ("status" IN ('queued', 'running', 'succeeded', 'failed', 'cancelled')),
  CONSTRAINT "research_runs_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON DELETE CASCADE,
  CONSTRAINT "research_runs_conversation_id_fkey" FOREIGN KEY ("conversation_id") REFERENCES "conversations" ("id") ON DELETE SET NULL,
  CONSTRAINT "research_runs_bot_id_fkey" FOREIGN KEY ("bot_id") REFERENCES "bots" ("id") ON DELETE SET NULL
);
CREATE INDEX "idx_research_runs_user" ON "research_runs" ("user_id", "created_at" DESC);
CREATE INDEX "idx_research_runs_queue" ON "research_runs" ("created_at") WHERE "status" = 'queued';

-- +goose Down
DROP TABLE "research_runs";
