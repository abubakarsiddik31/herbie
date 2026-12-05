-- +goose Up
-- Gallery of images produced by the generate_image/edit_image tools and the
-- gallery API. Bytes live in the object store under <user>/images/<id>.<ext>;
-- rows are scoped to the conversation and/or project they were made in and go
-- away with them.
CREATE TABLE "generated_images" (
  "id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "user_id" uuid NOT NULL,
  "conversation_id" uuid NULL,
  "project_id" uuid NULL,
  "source_image_id" uuid NULL,
  "object_key" text NOT NULL,
  "media_type" text NOT NULL,
  "size_bytes" bigint NOT NULL,
  "prompt" text NOT NULL,
  "revised_prompt" text NOT NULL DEFAULT '',
  "provider" text NOT NULL,
  "model" text NOT NULL,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY ("id"),
  CONSTRAINT "generated_images_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON DELETE CASCADE,
  CONSTRAINT "generated_images_conversation_id_fkey" FOREIGN KEY ("conversation_id") REFERENCES "conversations" ("id") ON DELETE CASCADE,
  CONSTRAINT "generated_images_project_id_fkey" FOREIGN KEY ("project_id") REFERENCES "projects" ("id") ON DELETE CASCADE,
  CONSTRAINT "generated_images_source_image_id_fkey" FOREIGN KEY ("source_image_id") REFERENCES "generated_images" ("id") ON DELETE SET NULL
);
CREATE INDEX "idx_generated_images_user" ON "generated_images" ("user_id", "created_at" DESC, "id" DESC);
CREATE INDEX "idx_generated_images_conversation" ON "generated_images" ("conversation_id") WHERE "conversation_id" IS NOT NULL;
CREATE INDEX "idx_generated_images_project" ON "generated_images" ("project_id") WHERE "project_id" IS NOT NULL;

-- +goose Down
DROP TABLE IF EXISTS "generated_images";
