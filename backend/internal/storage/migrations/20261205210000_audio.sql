-- +goose Up
-- Transcription progress (0-100) for documents that are audio or video, and
-- the store of recorded voice messages. Clip bytes live in the object store
-- under <user>/audio/<id>.<ext>; a clip is unattached until the message that
-- carries it is sent, and unattached clips are swept after a day.
ALTER TABLE "documents" ADD COLUMN "progress" smallint NOT NULL DEFAULT 0;

CREATE TABLE "audio_clips" (
  "id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "user_id" uuid NOT NULL,
  "conversation_id" uuid NULL,
  "message_id" uuid NULL,
  "object_key" text NOT NULL,
  "mime" text NOT NULL,
  "size_bytes" bigint NOT NULL,
  "duration_ms" integer NOT NULL DEFAULT 0,
  "transcript" text NOT NULL DEFAULT '',
  "created_at" timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("id"),
  CONSTRAINT "audio_clips_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON DELETE CASCADE,
  CONSTRAINT "audio_clips_conversation_id_fkey" FOREIGN KEY ("conversation_id") REFERENCES "conversations" ("id") ON DELETE CASCADE,
  CONSTRAINT "audio_clips_message_id_fkey" FOREIGN KEY ("message_id") REFERENCES "messages" ("id") ON DELETE CASCADE
);
CREATE INDEX "idx_audio_clips_message" ON "audio_clips" ("message_id") WHERE "message_id" IS NOT NULL;
CREATE INDEX "idx_audio_clips_conversation" ON "audio_clips" ("conversation_id") WHERE "conversation_id" IS NOT NULL;
CREATE INDEX "idx_audio_clips_unattached" ON "audio_clips" ("created_at") WHERE "message_id" IS NULL;

-- +goose Down
DROP TABLE IF EXISTS "audio_clips";
ALTER TABLE "documents" DROP COLUMN IF EXISTS "progress";
