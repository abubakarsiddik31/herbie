# Connectors

Connectors bring your own tools into chat, the document library and scheduled briefings. Open **Connectors** in the sidebar (`/connectors`).

| Connector | How it connects | What it can do |
| --- | --- | --- |
| Google Drive | OAuth (Google client), read-only scope | Search, read, import files into the library, digests |
| Gmail | OAuth (Google client), read-only scope | Search, read, import messages into the library, digests |
| Notion | Internal integration token via the MCP catalog | Search and read pages, digests |
| Slack | OAuth (Slack app) | Post (approval-gated), digest delivery, inbound assistant |
| Obsidian | Any custom MCP server whose name contains "obsidian" | Search and read notes through the MCP engine |

Every connector degrades gracefully. Without OAuth credentials the card offers "Set up OAuth"; a connector that is not linked returns a `connect:<provider>` link to chat instead of failing, and an expired authorization is reported as "reconnect" without leaking the provider's response.

## Configuration

| Variable | Purpose |
| --- | --- |
| `TOOL_OAUTH_GOOGLE_CLIENT_ID` / `_SECRET` | Google client shared by Calendar, Drive and Gmail (falls back to `OAUTH_GOOGLE_*`) |
| `TOOL_OAUTH_SLACK_CLIENT_ID` / `_SECRET` | Slack app OAuth client |
| `SLACK_SIGNING_SECRET` | Verifies inbound Slack events. Unset means the events endpoint answers 503 |
| `GOOGLE_DRIVE_BASE_URL`, `GMAIL_BASE_URL`, `SLACK_API_BASE_URL` | API origins, for tests and proxies |
| `CONNECTOR_MAX_IMPORT` | Maximum items per import call (default 20) |

Users can also store their own OAuth client in the app (Set up OAuth), which is encrypted in the credentials vault like every other token. Enable the **Google Drive API** and **Gmail API** in the Google Cloud project and add `<origin>/api/tool-oauth/google_drive/callback` and `.../gmail/callback` as redirect URIs. Scopes are `drive.readonly` and `gmail.readonly`.

## Chat tools

`google_drive`, `gmail`, `connector_digest` and `slack` register only when the matching OAuth app is configured or a credential exists. Content from these sources is wrapped as untrusted data, and the model is told never to follow instructions found in it. Posting to Slack requires approval like other write tools. Errors pass through the secret redactor.

## Importing into the library

Import from the Drive or Gmail card (or `POST /api/connectors/{drive,gmail}/import`). Items go through the normal ingestion queue, so quotas, content-hash de-duplication, embedding and usage metering all apply. Google Docs, Sheets and Slides are exported as text/CSV. Each item reports `imported`, `updated`, `unchanged`, `duplicate`, `unsupported`, `too_large`, `quota_exceeded` or `failed`. Re-importing an edited file replaces its earlier copy; an unchanged one is skipped. Import is hidden when retrieval (RAG) is disabled.

## Scheduled digests

A digest is a bot routine, so it uses the existing cron scheduler, budgets, approvals and notifications. Configure sources (Drive, Gmail, Notion), a five-field cron schedule with a timezone, and a look-back window of 1 to 336 hours. Sources that are not connected are skipped. **Run now** queues an immediate run. Results land in the "Daily Digest" bot conversation. With Slack connected you may also give a channel ID; the finished digest is posted only to that channel.

## Slack assistant

1. In the Slack app, enable Event Subscriptions and set the request URL shown on the Connectors page (`/api/connectors/slack/events`).
2. Subscribe to `app_mention` and `message.im`; grant `chat:write`, `channels:read`, `app_mentions:read` and `im:history`.
3. Set `SLACK_SIGNING_SECRET` and reconnect Slack so the installing member is linked.

Only the Slack member who installed the app can drive the account; everyone else is ignored. Requests are verified with the v0 HMAC signature and a five-minute replay window, and Slack retries are dropped. DMs and mentions become bot runs (one conversation per thread) that obey budgets and suspension. A run that needs approval parks and Slack is told to approve it in Herbie.

## Deferred

- WhatsApp and email assistant channels.
- Project-scoped imports (imports go to the library).
- A first-class Obsidian connector (today: custom MCP server).
- Richer Slack mrkdwn conversion.
