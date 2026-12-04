-- +goose Up
-- Per-user spend caps and admin suspension. A NULL cap inherits the
-- configured default, 0 means explicitly unlimited, and a positive value is
-- the cap. Spend is never stored here: the usage_events ledger stays the
-- single source of truth and windows are summed from it.
CREATE TABLE "user_budgets" (
  "user_id" uuid NOT NULL,
  "daily_tokens" bigint NULL,
  "monthly_tokens" bigint NULL,
  "daily_micro_usd" bigint NULL,
  "monthly_micro_usd" bigint NULL,
  "suspended_at" timestamptz NULL,
  "suspended_reason" text NOT NULL DEFAULT '',
  "updated_by" uuid NULL,
  "updated_at" timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("user_id"),
  CONSTRAINT "user_budgets_user_id_fkey"
    FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON DELETE CASCADE,
  CONSTRAINT "user_budgets_updated_by_fkey"
    FOREIGN KEY ("updated_by") REFERENCES "users" ("id") ON DELETE SET NULL,
  CONSTRAINT "user_budgets_daily_tokens_check" CHECK ("daily_tokens" IS NULL OR "daily_tokens" >= 0),
  CONSTRAINT "user_budgets_monthly_tokens_check" CHECK ("monthly_tokens" IS NULL OR "monthly_tokens" >= 0),
  CONSTRAINT "user_budgets_daily_micro_usd_check" CHECK ("daily_micro_usd" IS NULL OR "daily_micro_usd" >= 0),
  CONSTRAINT "user_budgets_monthly_micro_usd_check" CHECK ("monthly_micro_usd" IS NULL OR "monthly_micro_usd" >= 0)
);

-- +goose Down
DROP TABLE IF EXISTS "user_budgets";
