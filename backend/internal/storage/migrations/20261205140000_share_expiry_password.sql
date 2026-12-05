-- +goose Up
-- Optional expiry and bcrypt password gate for public share links.
ALTER TABLE "conversation_shares" ADD COLUMN "expires_at" timestamptz NULL;
ALTER TABLE "conversation_shares" ADD COLUMN "password_hash" text NULL;

-- +goose Down
ALTER TABLE "conversation_shares" DROP COLUMN "password_hash";
ALTER TABLE "conversation_shares" DROP COLUMN "expires_at";
