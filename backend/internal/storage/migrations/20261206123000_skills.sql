-- +goose Up
-- Skills library: reusable written know-how (a name, when to use it, and
-- markdown steps) owned by a user. Bots pick matching enabled skills up when a
-- run starts and can save new ones themselves (source = 'bot').
CREATE TABLE "skills" (
  "id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "user_id" uuid NOT NULL,
  "name" text NOT NULL,
  "description" text NOT NULL DEFAULT '',
  "steps" text NOT NULL DEFAULT '',
  "source" text NOT NULL DEFAULT 'user',
  "enabled" boolean NOT NULL DEFAULT true,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "updated_at" timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("id"),
  CONSTRAINT "skills_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON DELETE CASCADE,
  CONSTRAINT "skills_source_chk" CHECK (source IN ('user', 'bot'))
);
CREATE UNIQUE INDEX "idx_skills_user_name" ON "skills" ("user_id", (lower(name)));
CREATE INDEX "idx_skills_user_updated" ON "skills" ("user_id", "updated_at" DESC);

-- +goose Down
DROP TABLE IF EXISTS "skills";
