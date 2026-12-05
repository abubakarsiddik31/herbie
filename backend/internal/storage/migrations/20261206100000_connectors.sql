-- +goose Up
-- Connectors: Drive/Gmail items imported into the document corpus (for
-- change-aware re-sync), the per-user scheduled digest, and the Slack
-- assistant channel (workspace link + conversation threads).
CREATE TABLE "connector_items" (
  "user_id" uuid NOT NULL,
  "provider" text NOT NULL,
  "external_id" text NOT NULL,
  "document_id" uuid NULL,
  "version" text NOT NULL DEFAULT '',
  "title" text NOT NULL DEFAULT '',
  "synced_at" timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("user_id", "provider", "external_id"),
  CONSTRAINT "connector_items_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON DELETE CASCADE,
  CONSTRAINT "connector_items_document_id_fkey" FOREIGN KEY ("document_id") REFERENCES "documents" ("id") ON DELETE SET NULL
);
CREATE INDEX "idx_connector_items_document" ON "connector_items" ("document_id") WHERE "document_id" IS NOT NULL;

CREATE TABLE "connector_digests" (
  "user_id" uuid NOT NULL,
  "bot_id" uuid NOT NULL,
  "routine_id" uuid NULL,
  "sources" text[] NOT NULL DEFAULT '{}',
  "window_hours" integer NOT NULL DEFAULT 24,
  "slack_channel" text NOT NULL DEFAULT '',
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "updated_at" timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("user_id"),
  CONSTRAINT "connector_digests_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON DELETE CASCADE,
  CONSTRAINT "connector_digests_bot_id_fkey" FOREIGN KEY ("bot_id") REFERENCES "bots" ("id") ON DELETE CASCADE,
  CONSTRAINT "connector_digests_routine_id_fkey" FOREIGN KEY ("routine_id") REFERENCES "bot_routines" ("id") ON DELETE SET NULL
);
CREATE UNIQUE INDEX "idx_connector_digests_bot" ON "connector_digests" ("bot_id");

CREATE TABLE "slack_links" (
  "user_id" uuid NOT NULL,
  "team_id" text NOT NULL,
  "slack_user_id" text NOT NULL,
  "bot_user_id" text NOT NULL DEFAULT '',
  "bot_id" uuid NULL,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("user_id"),
  CONSTRAINT "slack_links_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON DELETE CASCADE,
  CONSTRAINT "slack_links_bot_id_fkey" FOREIGN KEY ("bot_id") REFERENCES "bots" ("id") ON DELETE SET NULL
);
CREATE UNIQUE INDEX "idx_slack_links_identity" ON "slack_links" ("team_id", "slack_user_id");

CREATE TABLE "connector_threads" (
  "conversation_id" uuid NOT NULL,
  "user_id" uuid NOT NULL,
  "team_id" text NOT NULL,
  "channel_id" text NOT NULL,
  "thread_ts" text NOT NULL DEFAULT '',
  "created_at" timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("conversation_id"),
  CONSTRAINT "connector_threads_conversation_id_fkey" FOREIGN KEY ("conversation_id") REFERENCES "conversations" ("id") ON DELETE CASCADE,
  CONSTRAINT "connector_threads_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON DELETE CASCADE
);
CREATE UNIQUE INDEX "idx_connector_threads_slack" ON "connector_threads" ("team_id", "channel_id", "thread_ts");

-- +goose Down
DROP TABLE IF EXISTS "connector_threads";
DROP TABLE IF EXISTS "slack_links";
DROP TABLE IF EXISTS "connector_digests";
DROP TABLE IF EXISTS "connector_items";
