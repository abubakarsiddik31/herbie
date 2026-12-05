-- +goose Up
-- Bot open work list: the to-do list a bot keeps for itself (and the user can
-- edit), plus one-shot follow-ups: a scheduled check bound to a conversation
-- that re-opens an item at a known time and stays quiet if it is already done.
CREATE TABLE "bot_worklist_items" (
  "id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "bot_id" uuid NOT NULL,
  "user_id" uuid NOT NULL,
  "text" text NOT NULL,
  "status" text NOT NULL DEFAULT 'open',
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "updated_at" timestamptz NOT NULL DEFAULT now(),
  "completed_at" timestamptz NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "bot_worklist_items_bot_id_fkey" FOREIGN KEY ("bot_id") REFERENCES "bots" ("id") ON DELETE CASCADE,
  CONSTRAINT "bot_worklist_items_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON DELETE CASCADE,
  CONSTRAINT "bot_worklist_items_status_chk" CHECK (status IN ('open', 'done'))
);
CREATE INDEX "idx_bot_worklist_items_bot" ON "bot_worklist_items" ("bot_id", "status", "created_at");

CREATE TABLE "bot_followups" (
  "id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "bot_id" uuid NOT NULL,
  "user_id" uuid NOT NULL,
  "conversation_id" uuid NOT NULL,
  "item_id" uuid NOT NULL,
  "note" text NOT NULL DEFAULT '',
  "due_at" timestamptz NOT NULL,
  "status" text NOT NULL DEFAULT 'pending',
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "fired_at" timestamptz NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "bot_followups_bot_id_fkey" FOREIGN KEY ("bot_id") REFERENCES "bots" ("id") ON DELETE CASCADE,
  CONSTRAINT "bot_followups_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON DELETE CASCADE,
  CONSTRAINT "bot_followups_conversation_id_fkey" FOREIGN KEY ("conversation_id") REFERENCES "conversations" ("id") ON DELETE CASCADE,
  CONSTRAINT "bot_followups_item_id_fkey" FOREIGN KEY ("item_id") REFERENCES "bot_worklist_items" ("id") ON DELETE CASCADE,
  CONSTRAINT "bot_followups_status_chk" CHECK (status IN ('pending', 'fired', 'skipped', 'cancelled'))
);
CREATE INDEX "idx_bot_followups_bot" ON "bot_followups" ("bot_id", "due_at");
CREATE INDEX "idx_bot_followups_due" ON "bot_followups" ("due_at") WHERE status = 'pending';

-- +goose Down
DROP TABLE IF EXISTS "bot_followups";
DROP TABLE IF EXISTS "bot_worklist_items";
