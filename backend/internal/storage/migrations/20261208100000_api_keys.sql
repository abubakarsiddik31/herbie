-- +goose Up
-- API keys: long-lived, scoped credentials users mint for the public /v1 API.
-- Only a SHA-256 hash of the secret is stored; organization_id stays NULL
-- (personal keys) until workspaces land and it gains a real FK.
CREATE TABLE "api_keys" (
  "id" uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  "user_id" uuid NOT NULL REFERENCES "users" ("id") ON DELETE CASCADE,
  "organization_id" uuid,
  "name" text NOT NULL CHECK (length(btrim("name")) > 0),
  "prefix" text NOT NULL,
  "key_hash" text NOT NULL UNIQUE,
  "scopes" text[] NOT NULL DEFAULT '{}' CHECK (
    cardinality("scopes") > 0
    AND "scopes" <@ ARRAY['models:read', 'chat:completions:create']::text[]
  ),
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "last_used_at" timestamptz,
  "expires_at" timestamptz,
  "revoked_at" timestamptz
);
CREATE INDEX "idx_api_keys_user" ON "api_keys" ("user_id", "created_at" DESC);

-- +goose Down
-- destructive: drops api_keys; every issued API key stops working and this cannot be recovered
DROP TABLE IF EXISTS "api_keys";
