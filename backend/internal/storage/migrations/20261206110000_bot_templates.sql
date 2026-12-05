-- +goose Up
-- Bot templates: a bot created from a built-in template remembers which one,
-- so instantiating the same template again returns the existing bot instead
-- of a duplicate (one bot per user + template).
ALTER TABLE "bots" ADD COLUMN "template_id" text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX "idx_bots_user_template" ON "bots" ("user_id", "template_id") WHERE "template_id" <> '';

-- +goose Down
DROP INDEX IF EXISTS "idx_bots_user_template";
ALTER TABLE "bots" DROP COLUMN IF EXISTS "template_id";
