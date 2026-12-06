# Desired database schema — source of truth for generated migrations.
# Regenerate SQL after edits with:
#   atlas migrate hash   (once, or after manual dir edits)
#   /opt/homebrew/bin/atlas migrate diff <name> \
#     --dir file://backend/internal/storage/migrations \
#     --dir-format goose \
#     --to file://backend/internal/storage/schema.hcl \
#     --dev-url "docker://postgres/16/dev?search_path=public"
# goose (embedded) applies the generated files at startup and in tests.

schema "public" {}

extension "citext" {
  schema = schema.public
}

table "users" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "email" {
    type    = sql("citext")
    null    = false
  }
  column "password_hash" {
    type    = text
    null    = true
  }
  column "role" {
    type    = text
    null    = false
    default = "user"
  }
  column "default_instructions" {
    type    = text
    null    = false
    default = ""
  }
  column "default_top_p" {
    type = double
    null = true
  }
  column "default_max_output_tokens" {
    type    = integer
    null    = false
    default = 0
  }
  column "default_reasoning" {
    type    = text
    null    = false
    default = ""
  }
  column "email_verified_at" {
    type = timestamptz
    null = true
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  index "users_email_key" {
    unique  = true
    columns = [column.email]
  }
  index "idx_users_role" {
    columns = [column.role]
  }
}

table "user_provider_keys" {
  schema = schema.public
  column "user_id" {
    type = uuid
    null = false
  }
  column "provider" {
    type = text
    null = false
  }
  column "encrypted_key" {
    type = jsonb
    null = false
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.user_id, column.provider]
  }
  foreign_key "user_provider_keys_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  check "user_provider_keys_provider_check" {
    expr = "provider IN ('gemini', 'openai', 'anthropic')"
  }
}

table "user_budgets" {
  schema = schema.public
  column "user_id" {
    type = uuid
    null = false
  }
  column "daily_tokens" {
    type = bigint
    null = true
  }
  column "monthly_tokens" {
    type = bigint
    null = true
  }
  column "daily_micro_usd" {
    type = bigint
    null = true
  }
  column "monthly_micro_usd" {
    type = bigint
    null = true
  }
  column "suspended_at" {
    type = timestamptz
    null = true
  }
  column "suspended_reason" {
    type    = text
    null    = false
    default = ""
  }
  column "updated_by" {
    type = uuid
    null = true
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.user_id]
  }
  foreign_key "user_budgets_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  foreign_key "user_budgets_updated_by_fkey" {
    columns     = [column.updated_by]
    ref_columns = [table.users.column.id]
    on_delete   = SET_NULL
  }
  check "user_budgets_daily_tokens_check" {
    expr = "daily_tokens IS NULL OR daily_tokens >= 0"
  }
  check "user_budgets_monthly_tokens_check" {
    expr = "monthly_tokens IS NULL OR monthly_tokens >= 0"
  }
  check "user_budgets_daily_micro_usd_check" {
    expr = "daily_micro_usd IS NULL OR daily_micro_usd >= 0"
  }
  check "user_budgets_monthly_micro_usd_check" {
    expr = "monthly_micro_usd IS NULL OR monthly_micro_usd >= 0"
  }
}

table "oauth_accounts" {
  schema = schema.public
  column "provider" {
    type = text
    null = false
  }
  column "provider_subject" {
    type = text
    null = false
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.provider, column.provider_subject]
  }
  foreign_key "oauth_accounts_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  index "oauth_accounts_user_provider_key" {
    unique  = true
    columns = [column.user_id, column.provider]
  }
}

table "oauth_codes" {
  schema = schema.public
  column "code_hash" {
    type = text
    null = false
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "expires_at" {
    type = timestamptz
    null = false
  }
  primary_key {
    columns = [column.code_hash]
  }
  foreign_key "oauth_codes_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  index "idx_oauth_codes_user" {
    columns = [column.user_id]
  }
}

table "refresh_tokens" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type    = uuid
    null    = false
  }
  column "token_hash" {
    type    = text
    null    = false
  }
  column "expires_at" {
    type = timestamptz
    null = false
  }
  column "revoked_at" {
    type = timestamptz
    null = true
  }
  column "replaced_by" {
    type = text
    null = true
  }
  column "session_id" {
    type = uuid
    null = false
  }
  column "user_agent" {
    type    = text
    null    = false
    default = ""
  }
  column "ip" {
    type    = text
    null    = false
    default = ""
  }
  column "last_used_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "refresh_tokens_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  index "refresh_tokens_token_hash_key" {
    unique  = true
    columns = [column.token_hash]
  }
  index "idx_refresh_tokens_user" {
    columns = [column.user_id]
  }
  index "idx_refresh_tokens_session" {
    columns = [column.user_id, column.session_id]
  }
}

table "api_keys" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "organization_id" {
    type = uuid
    null = true
  }
  column "name" {
    type = text
    null = false
  }
  column "prefix" {
    type = text
    null = false
  }
  column "key_hash" {
    type = text
    null = false
  }
  column "scopes" {
    type    = sql("text[]")
    null    = false
    default = sql("'{}'::text[]")
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "last_used_at" {
    type = timestamptz
    null = true
  }
  column "expires_at" {
    type = timestamptz
    null = true
  }
  column "revoked_at" {
    type = timestamptz
    null = true
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "api_keys_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  index "api_keys_key_hash_key" {
    unique  = true
    columns = [column.key_hash]
  }
  index "idx_api_keys_user" {
    on {
      column = column.user_id
    }
    on {
      column = column.created_at
      desc   = true
    }
  }
  check "api_keys_scopes_check" {
    expr = sql("cardinality(scopes) > 0 AND scopes <@ ARRAY['models:read','chat:completions:create']::text[]")
  }
}

table "auth_tokens" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "token_hash" {
    type = text
    null = false
  }
  column "purpose" {
    type = text
    null = false
  }
  column "expires_at" {
    type = timestamptz
    null = false
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "auth_tokens_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  index "auth_tokens_token_hash_key" {
    unique  = true
    columns = [column.token_hash]
  }
  index "auth_tokens_user_purpose_key" {
    unique  = true
    columns = [column.user_id, column.purpose]
  }
  index "idx_auth_tokens_user_purpose" {
    columns = [column.user_id, column.purpose]
  }
  index "idx_auth_tokens_expiry" {
    columns = [column.expires_at]
  }
}

table "conversations" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "title" {
    type    = text
    null    = false
    default = ""
  }
  column "summary" {
    type    = text
    null    = false
    default = ""
  }
  column "summary_updated_at" {
    type = timestamptz
    null = true
  }
  column "summary_through_message_id" {
    type = uuid
    null = true
  }
  column "model" {
    type    = text
    null    = false
    default = ""
  }
  column "temperature" {
    type = real
    null = true
  }
  column "system_prompt" {
    type    = text
    null    = false
    default = ""
  }
  column "rag_enabled" {
    type    = boolean
    null    = false
    default = true
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "bot_id" {
    type = uuid
    null = true
  }
  column "project_id" {
    type = uuid
    null = true
  }
  column "active_leaf_id" {
    type = uuid
    null = true
  }
  column "pinned_at" {
    type = timestamptz
    null = true
  }
  column "archived_at" {
    type = timestamptz
    null = true
  }
  column "title_source" {
    type    = text
    null    = false
    default = "heuristic"
  }
  column "top_p" {
    type = double
    null = true
  }
  column "max_output_tokens" {
    type    = integer
    null    = false
    default = 0
  }
  column "reasoning" {
    type    = text
    null    = false
    default = ""
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "conversations_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  foreign_key "conversations_bot_id_fkey" {
    columns     = [column.bot_id]
    ref_columns = [table.bots.column.id]
    on_delete   = SET_NULL
  }
  foreign_key "conversations_project_id_fkey" {
    columns     = [column.project_id]
    ref_columns = [table.projects.column.id]
    on_delete   = CASCADE
  }
  foreign_key "conversations_active_leaf_id_fkey" {
    columns     = [column.active_leaf_id]
    ref_columns = [table.messages.column.id]
    on_delete   = SET_NULL
  }
  index "idx_conversations_user" {
    on {
      column = column.user_id
    }
    on {
      column = column.updated_at
      desc   = true
    }
  }
  index "idx_conversations_bot" {
    columns = [column.bot_id]
  }
  index "idx_conversations_project" {
    columns = [column.project_id]
  }
  index "idx_conversations_pinned" {
    on {
      column = column.user_id
    }
    on {
      column = column.pinned_at
      desc   = true
    }
    where = sql("pinned_at IS NOT NULL")
  }
  index "idx_conversations_archived" {
    on {
      column = column.user_id
    }
    on {
      column = column.archived_at
      desc   = true
    }
    where = sql("archived_at IS NOT NULL")
  }
}

table "messages" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "conversation_id" {
    type = uuid
    null = false
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "parent_id" {
    type = uuid
    null = true
  }
  column "role" {
    type = text
    null = false
  }
  column "content" {
    type = text
    null = false
  }
  column "data" {
    type = jsonb
    null = false
  }
  column "input_tokens" {
    type    = integer
    null    = false
    default = 0
  }
  column "output_tokens" {
    type    = integer
    null    = false
    default = 0
  }
  column "requests" {
    type    = integer
    null    = false
    default = 0
  }
  column "cost_micro_usd" {
    type    = bigint
    null    = false
    default = 0
  }
  column "truncated" {
    type    = boolean
    null    = false
    default = false
  }
  column "model" {
    type    = text
    null    = false
    default = ""
  }
  column "sources" {
    type    = jsonb
    null    = false
    default = sql("'[]'::jsonb")
  }
  column "reply_to_id" {
    type = uuid
    null = true
  }
  column "quote_text" {
    type = text
    null = true
  }
  column "client_message_id" {
    type = text
    null = true
  }
  # Maintained by the messages_search_vector trigger; truncated to 100,000
  # characters to keep the GIN entry bounded.
  column "search_vector" {
    type = tsvector
    null = false
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "messages_conversation_id_fkey" {
    columns     = [column.conversation_id]
    ref_columns = [table.conversations.column.id]
    on_delete   = CASCADE
  }
  foreign_key "messages_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  foreign_key "messages_parent_id_fkey" {
    columns     = [column.parent_id]
    ref_columns = [table.messages.column.id]
    on_delete   = CASCADE
  }
  foreign_key "messages_reply_to_id_fkey" {
    columns     = [column.reply_to_id]
    ref_columns = [table.messages.column.id]
    on_delete   = SET_NULL
  }
  index "idx_messages_conversation" {
    columns = [column.conversation_id, column.created_at, column.id]
  }
  index "idx_messages_parent" {
    columns = [column.parent_id]
  }
  index "idx_messages_reply_to" {
    columns = [column.reply_to_id]
    where   = sql("reply_to_id IS NOT NULL")
  }
  index "idx_messages_client_id" {
    unique  = true
    columns = [column.conversation_id, column.client_message_id]
    where   = sql("client_message_id IS NOT NULL")
  }
  index "idx_messages_search" {
    type    = GIN
    columns = [column.search_vector]
  }
}

table "message_feedback" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "message_id" {
    type = uuid
    null = false
  }
  column "rating" {
    type = text
    null = false
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "message_feedback_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  foreign_key "message_feedback_message_id_fkey" {
    columns     = [column.message_id]
    ref_columns = [table.messages.column.id]
    on_delete   = CASCADE
  }
  check "message_feedback_rating_check" {
    expr = "rating IN ('up', 'down')"
  }
  index "message_feedback_user_message_key" {
    unique  = true
    columns = [column.user_id, column.message_id]
  }
  index "idx_message_feedback_message" {
    columns = [column.message_id]
  }
}

table "model_catalog" {
  schema = schema.public
  column "id" {
    type = text
    null = false
  }
  column "provider" {
    type = text
    null = false
  }
  column "label" {
    type = text
    null = false
  }
  column "input_per_m" {
    type    = double
    null    = false
    default = 0
  }
  column "output_per_m" {
    type    = double
    null    = false
    default = 0
  }
  column "enabled" {
    type    = boolean
    null    = false
    default = true
  }
  column "capabilities" {
    type    = jsonb
    null    = false
    default = sql("'{}'::jsonb")
  }
  column "sort_order" {
    type    = integer
    null    = false
    default = 0
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  check "model_catalog_provider_check" {
    expr = "provider IN ('gemini', 'openai', 'anthropic')"
  }
}

table "usage_events" {
  schema = schema.public
  column "id" {
    type = bigserial
    null = false
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "kind" {
    type = text
    null = false
  }
  column "model" {
    type = text
    null = false
  }
  column "conversation_id" {
    type = uuid
    null = true
  }
  column "document_id" {
    type = uuid
    null = true
  }
  column "input_tokens" {
    type    = integer
    null    = false
    default = 0
  }
  column "output_tokens" {
    type    = integer
    null    = false
    default = 0
  }
  column "requests" {
    type    = integer
    null    = false
    default = 0
  }
  column "estimated" {
    type    = boolean
    null    = false
    default = false
  }
  column "cost_micro_usd" {
    type    = bigint
    null    = false
    default = 0
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "usage_events_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  foreign_key "usage_events_conversation_id_fkey" {
    columns     = [column.conversation_id]
    ref_columns = [table.conversations.column.id]
    on_delete   = SET_NULL
  }
  foreign_key "usage_events_document_id_fkey" {
    columns     = [column.document_id]
    ref_columns = [table.documents.column.id]
    on_delete   = SET_NULL
  }
  index "idx_usage_events_user_time" {
    columns = [column.user_id, column.created_at]
  }
}

table "tools" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "name" {
    type = text
    null = false
  }
  column "description" {
    type = text
    null = false
  }
  column "method" {
    type = text
    null = false
  }
  column "url_template" {
    type = text
    null = false
  }
  column "params" {
    type    = jsonb
    null    = false
    default = "[]"
  }
  column "body_template" {
    type    = text
    null    = false
    default = ""
  }
  column "headers" {
    type    = jsonb
    null    = false
    default = "{}"
  }
  column "require_approval" {
    type    = boolean
    null    = false
    default = false
  }
  column "enabled" {
    type    = boolean
    null    = false
    default = true
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "tools_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  index "tools_user_id_name_key" {
    unique  = true
    columns = [column.user_id, column.name]
  }
}

table "pending_tool_calls" {
  schema = schema.public
  # Surrogate PK: providers synthesize call IDs per request (Gemini emits
  # call-1, call-2, …), so call_id repeats across pauses of one conversation.
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "call_id" {
    type = text
    null = false
  }
  column "conversation_id" {
    type = uuid
    null = false
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "message_id" {
    type = uuid
    null = true
  }
  column "tool_name" {
    type = text
    null = false
  }
  column "args" {
    type = jsonb
    null = false
  }
  column "reason" {
    type    = text
    null    = false
    default = ""
  }
  column "status" {
    type    = text
    null    = false
    default = "pending"
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "pending_tool_calls_conversation_id_fkey" {
    columns     = [column.conversation_id]
    ref_columns = [table.conversations.column.id]
    on_delete   = CASCADE
  }
  foreign_key "pending_tool_calls_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  foreign_key "pending_tool_calls_message_id_fkey" {
    columns     = [column.message_id]
    ref_columns = [table.messages.column.id]
    on_delete   = CASCADE
  }
  index "idx_pending_tool_calls_conversation" {
    columns = [column.conversation_id, column.status]
  }
}

table "documents" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "project_id" {
    type = uuid
    null = true
  }
  column "conversation_id" {
    type = uuid
    null = true
  }
  column "object_key" {
    type = text
    null = false
  }
  column "filename" {
    type = text
    null = false
  }
  column "mime" {
    type = text
    null = false
  }
  column "size_bytes" {
    type = bigint
    null = false
  }
  column "status" {
    type    = text
    null    = false
    default = "pending"
  }
  column "error" {
    type = text
    null = true
  }
  column "chunk_count" {
    type    = integer
    null    = false
    default = 0
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "content_hash" {
    type = text
    null = true
  }
  column "attempts" {
    type    = integer
    null    = false
    default = 0
  }
  column "next_attempt_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "locked_at" {
    type = timestamptz
    null = true
  }
  column "status_changed_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "progress" {
    type    = smallint
    null    = false
    default = 0
  }
  primary_key {
    columns = [column.id]
  }
  check "documents_status_chk" {
    expr = "status IN ('pending', 'processing', 'ready', 'failed')"
  }
  foreign_key "documents_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  foreign_key "documents_project_id_fkey" {
    columns     = [column.project_id]
    ref_columns = [table.projects.column.id]
    on_delete   = CASCADE
  }
  foreign_key "documents_conversation_id_fkey" {
    columns     = [column.conversation_id]
    ref_columns = [table.conversations.column.id]
    on_delete   = CASCADE
  }
  index "idx_documents_user" {
    columns = [column.user_id, column.created_at]
  }
  index "idx_documents_project" {
    columns = [column.project_id]
  }
  index "idx_documents_conversation" {
    columns = [column.conversation_id]
    where   = sql("conversation_id IS NOT NULL")
  }
  index "idx_documents_hash_scope" {
    unique  = true
    on {
      column = column.user_id
    }
    on {
      expr = "COALESCE(project_id, '00000000-0000-0000-0000-000000000000'::uuid)"
    }
    on {
      expr = "COALESCE(conversation_id, '00000000-0000-0000-0000-000000000000'::uuid)"
    }
    on {
      column = column.content_hash
    }
    where = sql("content_hash IS NOT NULL")
  }
  index "idx_documents_queue" {
    columns = [column.next_attempt_at]
    where   = sql("status = 'pending'")
  }
  index "idx_documents_locked" {
    columns = [column.locked_at]
    where   = sql("status = 'processing'")
  }
}

table "conversation_shares" {
  schema = schema.public
  column "conversation_id" {
    type = uuid
    null = false
  }
  column "token_hash" {
    type = text
    null = false
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "expires_at" {
    type = timestamptz
    null = true
  }
  column "password_hash" {
    type = text
    null = true
  }
  primary_key {
    columns = [column.conversation_id]
  }
  foreign_key "conversation_shares_conversation_id_fkey" {
    columns     = [column.conversation_id]
    ref_columns = [table.conversations.column.id]
    on_delete   = CASCADE
  }
}

table "user_memories" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "content" {
    type = text
    null = false
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "pinned" {
    type    = boolean
    null    = false
    default = false
  }
  column "scope" {
    type    = text
    null    = false
    default = "global"
  }
  column "project_id" {
    type = uuid
    null = true
  }
  column "status" {
    type    = text
    null    = false
    default = "active"
  }
  column "source" {
    type    = text
    null    = false
    default = "user"
  }
  column "content_key" {
    type = text
    null = false
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "user_memories_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  foreign_key "user_memories_project_id_fkey" {
    columns     = [column.project_id]
    ref_columns = [table.projects.column.id]
    on_delete   = CASCADE
  }
  check "user_memories_scope_chk" {
    expr = "(scope = 'global' AND project_id IS NULL) OR (scope = 'project' AND project_id IS NOT NULL)"
  }
  check "user_memories_status_chk" {
    expr = "status IN ('active', 'proposed')"
  }
  check "user_memories_source_chk" {
    expr = "source IN ('user', 'tool', 'auto', 'import')"
  }
  index "idx_user_memories_user" {
    columns = [column.user_id, column.created_at]
  }
  index "idx_user_memories_dedupe" {
    unique = true
    on {
      column = column.user_id
    }
    on {
      expr = "COALESCE(project_id, '00000000-0000-0000-0000-000000000000'::uuid)"
    }
    on {
      column = column.content_key
    }
  }
  index "idx_user_memories_project" {
    columns = [column.project_id]
    where   = sql("project_id IS NOT NULL")
  }
}

table "projects" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "name" {
    type = text
    null = false
  }
  column "description" {
    type    = text
    null    = false
    default = ""
  }
  column "instructions" {
    type    = text
    null    = false
    default = ""
  }
  column "default_top_p" {
    type = double
    null = true
  }
  column "default_max_output_tokens" {
    type    = integer
    null    = false
    default = 0
  }
  column "default_reasoning" {
    type    = text
    null    = false
    default = ""
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "projects_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  index "idx_projects_user" {
    on {
      column = column.user_id
    }
    on {
      column = column.updated_at
      desc   = true
    }
  }
}

table "workflows" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "name" {
    type = text
    null = false
  }
  column "description" {
    type    = text
    null    = false
    default = ""
  }
  column "trigger_type" {
    type    = text
    null    = false
    default = "manual"
  }
  column "webhook_slug" {
    type = text
    null = true
  }
  column "webhook_secret" {
    type    = text
    null    = false
    default = ""
  }
  column "nodes" {
    type    = jsonb
    null    = false
    default = sql("'[]'::jsonb")
  }
  column "edges" {
    type    = jsonb
    null    = false
    default = sql("'[]'::jsonb")
  }
  column "expose_as_tool" {
    type    = boolean
    null    = false
    default = false
  }
  column "tool_name" {
    type    = text
    null    = false
    default = ""
  }
  column "tool_description" {
    type    = text
    null    = false
    default = ""
  }
  column "tool_require_approval" {
    type    = boolean
    null    = false
    default = true
  }
  column "is_active" {
    type    = boolean
    null    = false
    default = false
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "schedule_cron" {
    type    = text
    null    = false
    default = ""
  }
  column "schedule_timezone" {
    type    = text
    null    = false
    default = "UTC"
  }
  column "last_scheduled_at" {
    type = timestamptz
    null = true
  }
  column "version" {
    type    = integer
    null    = false
    default = 1
  }
  column "template_id" {
    type    = text
    null    = false
    default = ""
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "workflows_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  index "workflows_webhook_slug_key" {
    unique  = true
    columns = [column.webhook_slug]
  }
  index "idx_workflows_user" {
    on {
      column = column.user_id
    }
    on {
      column = column.updated_at
      desc   = true
    }
  }
  index "idx_workflows_scheduled" {
    columns = [column.trigger_type]
    where   = sql("is_active = true AND trigger_type = 'schedule'")
  }
  index "idx_workflows_user_template" {
    unique  = true
    columns = [column.user_id, column.template_id]
    where   = sql("template_id <> ''")
  }
}

table "workflow_versions" {
  schema = schema.public
  column "workflow_id" {
    type = uuid
    null = false
  }
  column "version" {
    type = integer
    null = false
  }
  column "name" {
    type = text
    null = false
  }
  column "nodes" {
    type    = jsonb
    null    = false
    default = sql("'[]'::jsonb")
  }
  column "edges" {
    type    = jsonb
    null    = false
    default = sql("'[]'::jsonb")
  }
  column "note" {
    type    = text
    null    = false
    default = ""
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.workflow_id, column.version]
  }
  foreign_key "workflow_versions_workflow_id_fkey" {
    columns     = [column.workflow_id]
    ref_columns = [table.workflows.column.id]
    on_delete   = CASCADE
  }
}

table "workflow_runs" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "workflow_id" {
    type = uuid
    null = false
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "status" {
    type    = text
    null    = false
    default = "pending"
  }
  column "trigger_source" {
    type    = text
    null    = false
    default = "manual"
  }
  column "input_data" {
    type    = jsonb
    null    = false
    default = sql("'{}'::jsonb")
  }
  column "output_data" {
    type    = jsonb
    null    = false
    default = sql("'{}'::jsonb")
  }
  column "node_results" {
    type    = jsonb
    null    = false
    default = sql("'{}'::jsonb")
  }
  column "error" {
    type = text
    null = true
  }
  column "duration_ms" {
    type    = bigint
    null    = false
    default = 0
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "finished_at" {
    type = timestamptz
    null = true
  }
  column "workflow_version" {
    type    = integer
    null    = false
    default = 0
  }
  column "replay_of" {
    type = uuid
    null = true
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "workflow_runs_replay_of_fkey" {
    columns     = [column.replay_of]
    ref_columns = [column.id]
    on_delete   = SET_NULL
  }
  foreign_key "workflow_runs_workflow_id_fkey" {
    columns     = [column.workflow_id]
    ref_columns = [table.workflows.column.id]
    on_delete   = CASCADE
  }
  foreign_key "workflow_runs_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  index "idx_workflow_runs_workflow" {
    columns = [column.workflow_id, column.created_at]
  }
  index "idx_workflow_runs_user" {
    columns = [column.user_id, column.created_at]
  }
}

table "workflow_credentials" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "name" {
    type = text
    null = false
  }
  column "type" {
    type = text
    null = false
  }
  column "provider" {
    type    = text
    null    = false
    default = ""
  }
  column "scopes" {
    type    = sql("text[]")
    null    = false
    default = sql("'{}'::text[]")
  }
  column "expires_at" {
    type = timestamptz
    null = true
  }
  column "data" {
    type    = jsonb
    null    = false
    default = sql("'{}'::jsonb")
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "workflow_credentials_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  index "workflow_credentials_user_name_key" {
    unique  = true
    columns = [column.user_id, column.name]
  }
}

table "tool_audit_logs" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = true
  }
  column "caller_type" {
    type = text
    null = false
  }
  column "caller_id" {
    type    = text
    null    = false
    default = ""
  }
  column "tool_name" {
    type = text
    null = false
  }
  column "action" {
    type    = text
    null    = false
    default = "execute"
  }
  column "input_summary" {
    type    = text
    null    = false
    default = ""
  }
  column "output_summary" {
    type    = text
    null    = false
    default = ""
  }
  column "status" {
    type    = text
    null    = false
    default = "success"
  }
  column "error" {
    type = text
    null = true
  }
  column "duration_ms" {
    type    = bigint
    null    = false
    default = 0
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "request_id" {
    type    = text
    null    = false
    default = ""
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "tool_audit_logs_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = SET_NULL
  }
  index "idx_tool_audit_logs_user" {
    columns = [column.user_id, column.created_at]
  }
  index "idx_tool_audit_logs_created" {
    on {
      column = column.created_at
      desc   = true
    }
  }
}

table "search_queries" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "conversation_id" {
    type = uuid
    null = true
  }
  column "query" {
    type = text
    null = false
  }
  column "kind" {
    type    = text
    null    = false
    default = "web_search"
  }
  column "provider" {
    type    = text
    null    = false
    default = ""
  }
  column "results_count" {
    type    = integer
    null    = false
    default = 0
  }
  column "duration_ms" {
    type    = bigint
    null    = false
    default = 0
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "search_queries_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  foreign_key "search_queries_conversation_id_fkey" {
    columns     = [column.conversation_id]
    ref_columns = [table.conversations.column.id]
    on_delete   = SET_NULL
  }
  index "idx_search_queries_user_time" {
    columns = [column.user_id, column.created_at]
  }
  index "idx_search_queries_user_kind" {
    columns = [column.user_id, column.kind, column.created_at]
  }
}

table "bots" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "name" {
    type = text
    null = false
  }
  column "emoji" {
    type    = text
    null    = false
    default = "🤖"
  }
  column "color" {
    type    = text
    null    = false
    default = "sage"
  }
  column "instructions" {
    type    = text
    null    = false
    default = ""
  }
  column "model" {
    type    = text
    null    = false
    default = ""
  }
  column "temperature" {
    type = real
    null = true
  }
  column "top_p" {
    type = double
    null = true
  }
  column "max_output_tokens" {
    type    = integer
    null    = false
    default = 0
  }
  column "reasoning" {
    type    = text
    null    = false
    default = ""
  }
  column "rag_enabled" {
    type    = boolean
    null    = false
    default = true
  }
  column "is_archived" {
    type    = boolean
    null    = false
    default = false
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "budget_daily_micro_usd" {
    type    = bigint
    null    = false
    default = 0
  }
  column "budget_monthly_micro_usd" {
    type    = bigint
    null    = false
    default = 0
  }
  column "max_retries" {
    type    = integer
    null    = false
    default = 2
  }
  column "notify_on" {
    type    = text
    null    = false
    default = "failure"
  }
  column "notify_email" {
    type    = boolean
    null    = false
    default = false
  }
  column "notify_webhook_url" {
    type    = text
    null    = false
    default = ""
  }
  column "template_id" {
    type    = text
    null    = false
    default = ""
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "bots_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  index "idx_bots_user" {
    on {
      column = column.user_id
    }
    on {
      column = column.updated_at
      desc   = true
    }
  }
  index "idx_bots_user_template" {
    unique  = true
    columns = [column.user_id, column.template_id]
    where   = sql("template_id <> ''")
  }
}

table "bot_memories" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "bot_id" {
    type = uuid
    null = false
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "content" {
    type = text
    null = false
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "content_key" {
    type = text
    null = false
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "bot_memories_bot_id_fkey" {
    columns     = [column.bot_id]
    ref_columns = [table.bots.column.id]
    on_delete   = CASCADE
  }
  foreign_key "bot_memories_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  index "idx_bot_memories_bot" {
    on {
      column = column.bot_id
    }
    on {
      column = column.created_at
      desc   = true
    }
  }
  index "idx_bot_memories_dedupe" {
    unique = true
    on {
      column = column.bot_id
    }
    on {
      column = column.content_key
    }
  }
  index "idx_bot_memories_updated" {
    on {
      column = column.bot_id
    }
    on {
      column = column.updated_at
      desc   = true
    }
  }
}

table "bot_runs" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "bot_id" {
    type = uuid
    null = false
  }
  column "conversation_id" {
    type = uuid
    null = false
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "status" {
    type    = text
    null    = false
    default = "queued"
  }
  column "task" {
    type    = text
    null    = false
    default = ""
  }
  column "trigger_source" {
    type    = text
    null    = false
    default = "manual"
  }
  column "error" {
    type = text
    null = true
  }
  column "activity" {
    type    = jsonb
    null    = false
    default = sql("'[]'::jsonb")
  }
  column "input_tokens" {
    type    = integer
    null    = false
    default = 0
  }
  column "output_tokens" {
    type    = integer
    null    = false
    default = 0
  }
  column "requests" {
    type    = integer
    null    = false
    default = 0
  }
  column "cost_micro_usd" {
    type    = bigint
    null    = false
    default = 0
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "started_at" {
    type = timestamptz
    null = true
  }
  column "finished_at" {
    type = timestamptz
    null = true
  }
  column "attempt" {
    type    = integer
    null    = false
    default = 0
  }
  column "retry_at" {
    type = timestamptz
    null = true
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "bot_runs_bot_id_fkey" {
    columns     = [column.bot_id]
    ref_columns = [table.bots.column.id]
    on_delete   = CASCADE
  }
  foreign_key "bot_runs_conversation_id_fkey" {
    columns     = [column.conversation_id]
    ref_columns = [table.conversations.column.id]
    on_delete   = CASCADE
  }
  foreign_key "bot_runs_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  index "idx_bot_runs_bot" {
    on {
      column = column.bot_id
    }
    on {
      column = column.created_at
      desc   = true
    }
  }
  index "idx_bot_runs_active" {
    on {
      column = column.status
    }
    where = sql("status IN ('queued','running','waiting_approval')")
  }
}

table "bot_notifications" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "bot_id" {
    type = uuid
    null = false
  }
  column "run_id" {
    type = uuid
    null = false
  }
  column "kind" {
    type = text
    null = false
  }
  column "title" {
    type    = text
    null    = false
    default = ""
  }
  column "body" {
    type    = text
    null    = false
    default = ""
  }
  column "read_at" {
    type = timestamptz
    null = true
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "bot_notifications_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  foreign_key "bot_notifications_bot_id_fkey" {
    columns     = [column.bot_id]
    ref_columns = [table.bots.column.id]
    on_delete   = CASCADE
  }
  foreign_key "bot_notifications_run_id_fkey" {
    columns     = [column.run_id]
    ref_columns = [table.bot_runs.column.id]
    on_delete   = CASCADE
  }
  index "idx_bot_notifications_user" {
    on {
      column = column.user_id
    }
    on {
      column = column.created_at
      desc   = true
    }
  }
  index "idx_bot_notifications_run" {
    unique  = true
    columns = [column.run_id]
  }
}

table "bot_routines" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "bot_id" {
    type = uuid
    null = false
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "name" {
    type = text
    null = false
  }
  column "schedule" {
    type = text
    null = false
  }
  column "timezone" {
    type    = text
    null    = false
    default = "UTC"
  }
  column "prompt" {
    type = text
    null = false
  }
  column "enabled" {
    type    = boolean
    null    = false
    default = true
  }
  column "last_run_at" {
    type = timestamptz
    null = true
  }
  column "trigger_type" {
    type    = text
    null    = false
    default = "cron"
  }
  column "webhook_secret" {
    type    = text
    null    = false
    default = ""
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  check "bot_routines_trigger_type_check" {
    expr = "trigger_type IN ('cron', 'webhook')"
  }
  foreign_key "bot_routines_bot_id_fkey" {
    columns     = [column.bot_id]
    ref_columns = [table.bots.column.id]
    on_delete   = CASCADE
  }
  foreign_key "bot_routines_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  index "idx_bot_routines_bot" {
    on {
      column = column.bot_id
    }
    on {
      column = column.created_at
      desc   = true
    }
  }
  index "idx_bot_routines_enabled" {
    on {
      column = column.enabled
    }
    where = sql("enabled = true")
  }
}

table "bot_files" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "bot_id" {
    type = uuid
    null = false
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "path" {
    type = text
    null = false
  }
  column "content" {
    type    = text
    null    = false
    default = ""
  }
  column "size_bytes" {
    type    = bigint
    null    = false
    default = 0
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "bot_files_bot_id_fkey" {
    columns     = [column.bot_id]
    ref_columns = [table.bots.column.id]
    on_delete   = CASCADE
  }
  foreign_key "bot_files_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  index "bot_files_bot_path_key" {
    unique  = true
    columns = [column.bot_id, column.path]
  }
}


table "mcp_servers" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "name" {
    type = text
    null = false
  }
  column "url" {
    type = text
    null = false
  }
  column "transport" {
    type    = text
    null    = false
    default = "http"
  }
  column "enabled" {
    type    = boolean
    null    = false
    default = true
  }
  column "headers" {
    type    = jsonb
    null    = false
    default = sql("'{}'::jsonb")
  }
  column "app_id" {
    type = text
    null = true
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "mcp_servers_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  index "mcp_servers_user_id_name_key" {
    unique  = true
    columns = [column.user_id, column.name]
  }
  index "idx_mcp_servers_user_enabled" {
    columns = [column.user_id, column.enabled]
  }
  index "idx_mcp_servers_user_app" {
    columns = [column.user_id, column.app_id]
  }
}

table "saved_prompts" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "title" {
    type = text
    null = false
  }
  column "body" {
    type = text
    null = false
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "saved_prompts_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  index "idx_saved_prompts_user" {
    on {
      column = column.user_id
    }
    on {
      column = column.updated_at
      desc   = true
    }
  }
}

table "provider_settings" {
  schema = schema.public
  column "provider" {
    type = text
    null = false
  }
  column "enabled" {
    type    = boolean
    null    = false
    default = true
  }
  column "encrypted_key" {
    type = jsonb
    null = true
  }
  column "updated_by" {
    type = uuid
    null = true
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.provider]
  }
  foreign_key "provider_settings_updated_by_fkey" {
    columns     = [column.updated_by]
    ref_columns = [table.users.column.id]
    on_delete   = SET_NULL
  }
  check "provider_settings_provider_check" {
    expr = "provider IN ('gemini', 'openai', 'anthropic')"
  }
}

table "app_settings" {
  schema = schema.public
  column "key" {
    type = text
    null = false
  }
  column "value" {
    type = jsonb
    null = false
  }
  column "updated_by" {
    type = uuid
    null = true
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.key]
  }
  foreign_key "app_settings_updated_by_fkey" {
    columns     = [column.updated_by]
    ref_columns = [table.users.column.id]
    on_delete   = SET_NULL
  }
}

table "generated_images" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "conversation_id" {
    type = uuid
    null = true
  }
  column "project_id" {
    type = uuid
    null = true
  }
  column "source_image_id" {
    type = uuid
    null = true
  }
  column "object_key" {
    type = text
    null = false
  }
  column "media_type" {
    type = text
    null = false
  }
  column "size_bytes" {
    type = bigint
    null = false
  }
  column "prompt" {
    type = text
    null = false
  }
  column "revised_prompt" {
    type    = text
    null    = false
    default = ""
  }
  column "provider" {
    type = text
    null = false
  }
  column "model" {
    type = text
    null = false
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "generated_images_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  foreign_key "generated_images_conversation_id_fkey" {
    columns     = [column.conversation_id]
    ref_columns = [table.conversations.column.id]
    on_delete   = CASCADE
  }
  foreign_key "generated_images_project_id_fkey" {
    columns     = [column.project_id]
    ref_columns = [table.projects.column.id]
    on_delete   = CASCADE
  }
  foreign_key "generated_images_source_image_id_fkey" {
    columns     = [column.source_image_id]
    ref_columns = [table.generated_images.column.id]
    on_delete   = SET_NULL
  }
  index "idx_generated_images_user" {
    on {
      column = column.user_id
    }
    on {
      column = column.created_at
      desc   = true
    }
    on {
      column = column.id
      desc   = true
    }
  }
  index "idx_generated_images_conversation" {
    columns = [column.conversation_id]
    where   = "conversation_id IS NOT NULL"
  }
  index "idx_generated_images_project" {
    columns = [column.project_id]
    where   = "project_id IS NOT NULL"
  }
}

table "research_runs" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "conversation_id" {
    type = uuid
    null = true
  }
  column "bot_id" {
    type = uuid
    null = true
  }
  column "question" {
    type = text
    null = false
  }
  column "model" {
    type    = text
    null    = false
    default = ""
  }
  column "status" {
    type    = text
    null    = false
    default = "queued"
  }
  column "stage" {
    type    = text
    null    = false
    default = ""
  }
  column "plan" {
    type    = jsonb
    null    = false
    default = sql("'{\"items\":[]}'::jsonb")
  }
  column "events" {
    type    = jsonb
    null    = false
    default = sql("'[]'::jsonb")
  }
  column "sources" {
    type    = jsonb
    null    = false
    default = sql("'[]'::jsonb")
  }
  column "claims" {
    type    = jsonb
    null    = false
    default = sql("'[]'::jsonb")
  }
  column "report" {
    type    = text
    null    = false
    default = ""
  }
  column "error" {
    type    = text
    null    = false
    default = ""
  }
  column "input_tokens" {
    type    = integer
    null    = false
    default = 0
  }
  column "output_tokens" {
    type    = integer
    null    = false
    default = 0
  }
  column "requests" {
    type    = integer
    null    = false
    default = 0
  }
  column "cost_micro_usd" {
    type    = bigint
    null    = false
    default = 0
  }
  column "delivered_at" {
    type = timestamptz
    null = true
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "started_at" {
    type = timestamptz
    null = true
  }
  column "finished_at" {
    type = timestamptz
    null = true
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "research_runs_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  foreign_key "research_runs_conversation_id_fkey" {
    columns     = [column.conversation_id]
    ref_columns = [table.conversations.column.id]
    on_delete   = SET_NULL
  }
  foreign_key "research_runs_bot_id_fkey" {
    columns     = [column.bot_id]
    ref_columns = [table.bots.column.id]
    on_delete   = SET_NULL
  }
  check "research_runs_status_check" {
    expr = "status IN ('queued', 'running', 'succeeded', 'failed', 'cancelled')"
  }
  index "idx_research_runs_user" {
    on {
      column = column.user_id
    }
    on {
      column = column.created_at
      desc   = true
    }
  }
  index "idx_research_runs_queue" {
    on {
      column = column.created_at
    }
    where = sql("status = 'queued'")
  }
}

table "audio_clips" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "conversation_id" {
    type = uuid
    null = true
  }
  column "message_id" {
    type = uuid
    null = true
  }
  column "object_key" {
    type = text
    null = false
  }
  column "mime" {
    type = text
    null = false
  }
  column "size_bytes" {
    type = bigint
    null = false
  }
  column "duration_ms" {
    type    = integer
    null    = false
    default = 0
  }
  column "transcript" {
    type    = text
    null    = false
    default = ""
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "audio_clips_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  foreign_key "audio_clips_conversation_id_fkey" {
    columns     = [column.conversation_id]
    ref_columns = [table.conversations.column.id]
    on_delete   = CASCADE
  }
  foreign_key "audio_clips_message_id_fkey" {
    columns     = [column.message_id]
    ref_columns = [table.messages.column.id]
    on_delete   = CASCADE
  }
  index "idx_audio_clips_message" {
    columns = [column.message_id]
    where   = "message_id IS NOT NULL"
  }
  index "idx_audio_clips_conversation" {
    columns = [column.conversation_id]
    where   = "conversation_id IS NOT NULL"
  }
  index "idx_audio_clips_unattached" {
    columns = [column.created_at]
    where   = "message_id IS NULL"
  }
}

table "connector_items" {
  schema = schema.public
  column "user_id" {
    type = uuid
    null = false
  }
  column "provider" {
    type = text
    null = false
  }
  column "external_id" {
    type = text
    null = false
  }
  column "document_id" {
    type = uuid
    null = true
  }
  column "version" {
    type    = text
    null    = false
    default = ""
  }
  column "title" {
    type    = text
    null    = false
    default = ""
  }
  column "synced_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.user_id, column.provider, column.external_id]
  }
  foreign_key "connector_items_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  foreign_key "connector_items_document_id_fkey" {
    columns     = [column.document_id]
    ref_columns = [table.documents.column.id]
    on_delete   = SET_NULL
  }
  index "idx_connector_items_document" {
    columns = [column.document_id]
    where   = "document_id IS NOT NULL"
  }
}

table "connector_digests" {
  schema = schema.public
  column "user_id" {
    type = uuid
    null = false
  }
  column "bot_id" {
    type = uuid
    null = false
  }
  column "routine_id" {
    type = uuid
    null = true
  }
  column "sources" {
    type    = sql("text[]")
    null    = false
    default = sql("'{}'::text[]")
  }
  column "window_hours" {
    type    = integer
    null    = false
    default = 24
  }
  column "slack_channel" {
    type    = text
    null    = false
    default = ""
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.user_id]
  }
  foreign_key "connector_digests_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  foreign_key "connector_digests_bot_id_fkey" {
    columns     = [column.bot_id]
    ref_columns = [table.bots.column.id]
    on_delete   = CASCADE
  }
  foreign_key "connector_digests_routine_id_fkey" {
    columns     = [column.routine_id]
    ref_columns = [table.bot_routines.column.id]
    on_delete   = SET_NULL
  }
  index "idx_connector_digests_bot" {
    unique  = true
    columns = [column.bot_id]
  }
}

table "slack_links" {
  schema = schema.public
  column "user_id" {
    type = uuid
    null = false
  }
  column "team_id" {
    type = text
    null = false
  }
  column "slack_user_id" {
    type = text
    null = false
  }
  column "bot_user_id" {
    type    = text
    null    = false
    default = ""
  }
  column "bot_id" {
    type = uuid
    null = true
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.user_id]
  }
  foreign_key "slack_links_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  foreign_key "slack_links_bot_id_fkey" {
    columns     = [column.bot_id]
    ref_columns = [table.bots.column.id]
    on_delete   = SET_NULL
  }
  index "idx_slack_links_identity" {
    unique  = true
    columns = [column.team_id, column.slack_user_id]
  }
}

table "connector_threads" {
  schema = schema.public
  column "conversation_id" {
    type = uuid
    null = false
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "team_id" {
    type = text
    null = false
  }
  column "channel_id" {
    type = text
    null = false
  }
  column "thread_ts" {
    type    = text
    null    = false
    default = ""
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.conversation_id]
  }
  foreign_key "connector_threads_conversation_id_fkey" {
    columns     = [column.conversation_id]
    ref_columns = [table.conversations.column.id]
    on_delete   = CASCADE
  }
  foreign_key "connector_threads_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  index "idx_connector_threads_slack" {
    unique  = true
    columns = [column.team_id, column.channel_id, column.thread_ts]
  }
}

table "skills" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "name" {
    type = text
    null = false
  }
  column "description" {
    type    = text
    null    = false
    default = ""
  }
  column "steps" {
    type    = text
    null    = false
    default = ""
  }
  column "source" {
    type    = text
    null    = false
    default = "user"
  }
  column "enabled" {
    type    = boolean
    null    = false
    default = true
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "skills_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  check "skills_source_chk" {
    expr = "source IN ('user', 'bot')"
  }
  index "idx_skills_user_name" {
    unique = true
    on {
      column = column.user_id
    }
    on {
      expr = "lower(name)"
    }
  }
  index "idx_skills_user_updated" {
    on {
      column = column.user_id
    }
    on {
      column = column.updated_at
      desc   = true
    }
  }
}

table "bot_worklist_items" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "bot_id" {
    type = uuid
    null = false
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "text" {
    type = text
    null = false
  }
  column "status" {
    type    = text
    null    = false
    default = "open"
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "completed_at" {
    type = timestamptz
    null = true
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "bot_worklist_items_bot_id_fkey" {
    columns     = [column.bot_id]
    ref_columns = [table.bots.column.id]
    on_delete   = CASCADE
  }
  foreign_key "bot_worklist_items_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  check "bot_worklist_items_status_chk" {
    expr = "status IN ('open', 'done')"
  }
  index "idx_bot_worklist_items_bot" {
    on {
      column = column.bot_id
    }
    on {
      column = column.status
    }
    on {
      column = column.created_at
    }
  }
}

table "bot_followups" {
  schema = schema.public
  column "id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }
  column "bot_id" {
    type = uuid
    null = false
  }
  column "user_id" {
    type = uuid
    null = false
  }
  column "conversation_id" {
    type = uuid
    null = false
  }
  column "item_id" {
    type = uuid
    null = false
  }
  column "note" {
    type    = text
    null    = false
    default = ""
  }
  column "due_at" {
    type = timestamptz
    null = false
  }
  column "status" {
    type    = text
    null    = false
    default = "pending"
  }
  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }
  column "fired_at" {
    type = timestamptz
    null = true
  }
  primary_key {
    columns = [column.id]
  }
  foreign_key "bot_followups_bot_id_fkey" {
    columns     = [column.bot_id]
    ref_columns = [table.bots.column.id]
    on_delete   = CASCADE
  }
  foreign_key "bot_followups_user_id_fkey" {
    columns     = [column.user_id]
    ref_columns = [table.users.column.id]
    on_delete   = CASCADE
  }
  foreign_key "bot_followups_conversation_id_fkey" {
    columns     = [column.conversation_id]
    ref_columns = [table.conversations.column.id]
    on_delete   = CASCADE
  }
  foreign_key "bot_followups_item_id_fkey" {
    columns     = [column.item_id]
    ref_columns = [table.bot_worklist_items.column.id]
    on_delete   = CASCADE
  }
  check "bot_followups_status_chk" {
    expr = "status IN ('pending', 'fired', 'skipped', 'cancelled')"
  }
  index "idx_bot_followups_bot" {
    on {
      column = column.bot_id
    }
    on {
      column = column.due_at
    }
  }
  index "idx_bot_followups_due" {
    on {
      column = column.due_at
    }
    where = sql("status = 'pending'")
  }
}
