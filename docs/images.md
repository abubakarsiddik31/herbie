# Image generation and editing

Herbie can draw and edit images from chat or from the Gallery page.

## Providers

| Provider | Create | Edit | Default model |
| --- | --- | --- | --- |
| OpenAI images API | `/images/generations` | `/images/edits` | `gpt-image-1` (`dall-e-*` also works) |
| Gemini image generation | `generateContent` | source image sent as `inlineData` | `gemini-2.5-flash-image` |

Keys come from the same places as chat models: environment, admin settings, or a user's own key (BYOK). A provider without a key is simply not offered. With no usable key the tools are not registered, `GET /api/images/config` reports `enabled: false`, and the Gallery shows a notice instead of the create box. Images that already exist stay viewable.

## Chat tools

- `generate_image(prompt, size?, count?)` and `edit_image(prompt, image_id | use_attachment, size?)`. Both are approval-gated by default because each call costs money. Approval cards read "Generate/Edit N image(s): …".
- `view_image(image_id)` re-attaches a stored image so the model can look at it again on a later turn.
- Generated pixels are returned to the model as tool-result image parts for that run only. The stored tool message keeps just text with `[herbie-image:<id>]` markers, which keeps conversation rows small; the transcript builder turns the markers into `generatedImages` on the following assistant message.
- Follow-ups: ask for a change ("make it night") and the model calls `edit_image` on the latest image, or use the pencil button on an inline image / "Use in chat" in the Gallery to attach it to your next message as vision input.
- Prompts and error text pass through the secret redactor. Provider error bodies are never echoed to the model or the user.

## Storage and lifecycle

Bytes live in MinIO under `<user>/images/<id>.<ext>`; metadata (prompt, revised prompt, provider, model, source image, conversation, project) lives in `generated_images`. Deleting a conversation, project or account removes the images. Shared transcripts never expose generated images.

## HTTP API

- `GET /api/images/config`
- `GET /api/images?conversationId=&projectId=&before=&limit=`
- `GET /api/images/{id}/content` (`?download=1` for an attachment)
- `DELETE /api/images/{id}`
- `POST /api/images/generate` `{prompt, provider?, size?, count?, sourceImageId?, conversationId?}`. Used by the Gallery; the click is the approval.

## Metering

Each generated image writes a ledger row (`kind` = `image`, estimated, micro-USD from `IMAGE_*_USD_PER_IMAGE`) and counts toward daily and monthly budgets. Suspended or over-cap users are refused before any provider call.

## Configuration

See the `IMAGE_*` block in `.env.example`: `IMAGE_ENABLED`, `IMAGE_PROVIDER`, `IMAGE_OPENAI_MODEL`, `IMAGE_GEMINI_MODEL`, `IMAGE_OPENAI_USD_PER_IMAGE`, `IMAGE_GEMINI_USD_PER_IMAGE`, `IMAGE_MAX_PER_CALL`, `IMAGE_MAX_BYTES`, `IMAGE_REQUIRE_APPROVAL`.
