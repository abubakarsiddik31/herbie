-- +goose Up
-- Inbound routine triggers: a routine fires either on its cron schedule
-- (trigger_type 'cron', the existing behaviour) or when its secret webhook
-- URL is POSTed to (trigger_type 'webhook'). A webhook routine has no
-- schedule (stored as ''), and webhook_secret is the per-routine token half
-- of the URL.
ALTER TABLE "bot_routines" ADD COLUMN "trigger_type" text NOT NULL DEFAULT 'cron';
ALTER TABLE "bot_routines" ADD COLUMN "webhook_secret" text NOT NULL DEFAULT '';
ALTER TABLE "bot_routines" ADD CONSTRAINT "bot_routines_trigger_type_check" CHECK ("trigger_type" IN ('cron', 'webhook'));

-- +goose Down
ALTER TABLE "bot_routines" DROP CONSTRAINT IF EXISTS "bot_routines_trigger_type_check";
ALTER TABLE "bot_routines" DROP COLUMN IF EXISTS "webhook_secret";
ALTER TABLE "bot_routines" DROP COLUMN IF EXISTS "trigger_type";
