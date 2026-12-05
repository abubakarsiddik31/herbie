-- +goose Up
-- Admin-managed runtime settings so routine operations never need a .env edit.
-- provider_settings holds a per-provider kill switch and an optional server
-- API key (vault-encrypted before it reaches this table, never returned by
-- the API); the environment stays the bootstrap fallback. app_settings holds
-- small JSON documents such as the global default quotas.
CREATE TABLE "provider_settings" (
  "provider" text NOT NULL,
  "enabled" boolean NOT NULL DEFAULT true,
  "encrypted_key" jsonb NULL,
  "updated_by" uuid NULL,
  "updated_at" timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("provider"),
  CONSTRAINT "provider_settings_provider_check"
    CHECK ("provider" IN ('gemini', 'openai', 'anthropic')),
  CONSTRAINT "provider_settings_updated_by_fkey"
    FOREIGN KEY ("updated_by") REFERENCES "users" ("id") ON DELETE SET NULL
);

CREATE TABLE "app_settings" (
  "key" text NOT NULL,
  "value" jsonb NOT NULL,
  "updated_by" uuid NULL,
  "updated_at" timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("key"),
  CONSTRAINT "app_settings_updated_by_fkey"
    FOREIGN KEY ("updated_by") REFERENCES "users" ("id") ON DELETE SET NULL
);

-- +goose Down
DROP TABLE IF EXISTS "app_settings";
DROP TABLE IF EXISTS "provider_settings";
