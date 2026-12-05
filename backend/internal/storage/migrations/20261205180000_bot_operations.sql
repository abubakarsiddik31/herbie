-- +goose Up
-- Bots 2.0 operations: per-bot spend caps, retry policy, notification
-- settings, run retry state, and the in-app notification inbox.
ALTER TABLE "bots" ADD COLUMN "budget_daily_micro_usd" bigint NOT NULL DEFAULT 0;
ALTER TABLE "bots" ADD COLUMN "budget_monthly_micro_usd" bigint NOT NULL DEFAULT 0;
ALTER TABLE "bots" ADD COLUMN "max_retries" integer NOT NULL DEFAULT 2;
ALTER TABLE "bots" ADD COLUMN "notify_on" text NOT NULL DEFAULT 'failure';
ALTER TABLE "bots" ADD COLUMN "notify_email" boolean NOT NULL DEFAULT false;
ALTER TABLE "bots" ADD COLUMN "notify_webhook_url" text NOT NULL DEFAULT '';

ALTER TABLE "bot_runs" ADD COLUMN "attempt" integer NOT NULL DEFAULT 0;
ALTER TABLE "bot_runs" ADD COLUMN "retry_at" timestamptz NULL;

CREATE TABLE "bot_notifications" (
  "id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "user_id" uuid NOT NULL,
  "bot_id" uuid NOT NULL,
  "run_id" uuid NOT NULL,
  "kind" text NOT NULL,
  "title" text NOT NULL DEFAULT '',
  "body" text NOT NULL DEFAULT '',
  "read_at" timestamptz NULL,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("id"),
  CONSTRAINT "bot_notifications_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON DELETE CASCADE,
  CONSTRAINT "bot_notifications_bot_id_fkey" FOREIGN KEY ("bot_id") REFERENCES "bots" ("id") ON DELETE CASCADE,
  CONSTRAINT "bot_notifications_run_id_fkey" FOREIGN KEY ("run_id") REFERENCES "bot_runs" ("id") ON DELETE CASCADE
);
CREATE INDEX "idx_bot_notifications_user" ON "bot_notifications" ("user_id", "created_at" DESC);
CREATE UNIQUE INDEX "idx_bot_notifications_run" ON "bot_notifications" ("run_id");

-- +goose Down
DROP TABLE "bot_notifications";
ALTER TABLE "bot_runs" DROP COLUMN "retry_at";
ALTER TABLE "bot_runs" DROP COLUMN "attempt";
ALTER TABLE "bots" DROP COLUMN "notify_webhook_url";
ALTER TABLE "bots" DROP COLUMN "notify_email";
ALTER TABLE "bots" DROP COLUMN "notify_on";
ALTER TABLE "bots" DROP COLUMN "max_retries";
ALTER TABLE "bots" DROP COLUMN "budget_monthly_micro_usd";
ALTER TABLE "bots" DROP COLUMN "budget_daily_micro_usd";
