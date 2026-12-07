# Direct Messaging Channels Plan (SES, SMS, WhatsApp, Telegram)

Plan for adding direct provider integrations for Email (Amazon SES), SMS, WhatsApp (Meta Cloud API),
and Telegram (Bot API) as first-class alternatives to Reach, and then making direct integrations the
primary path with Reach kept as a secondary/fallback option.

## Goals

- Remove the single-vendor dependency on Reach so workspaces can go live on their own email domains,
  WhatsApp numbers, SMS sender IDs, and Telegram bots without waiting on Reach multi-tenancy.
- Keep Reach working cleanly as a secondary provider (per-channel or as a failover) so existing
  setups and workspaces that prefer managed sending through Reach continue to work unchanged.
- Unblock the features currently waiting on per-workspace senders in `NEXT.md` (Broadcasts and
  newsletters, Inbound WhatsApp/SMS agent, and direct SES fallback for sign-in codes).
- Keep business logic (inbox, sequences, outreach, calls, notifications, assistant, broadcasts)
  completely decoupled from whichever transport sends or receives the message.

## Current Reach footprint

Every place in the codebase that currently talks to Reach:

- `bootstrap/mail.go` - registers `reach`, `reach_delivery`, `reach_secure`, `reach_signin`, and
  the `secure` / `signin` failover mailers.
- `telegram/telegram.go` - `Channel` (`send`) routes through `reach.Deliver`; `SendNow` falls back
  to `DeliverDirect` only when Reach is unconfigured; `ReportFailure` already uses `DeliverDirect`.
- `handlers/messages/messages.go` - sends outbound WhatsApp text (`reach.WhatsAppText`) and SMS
  (`reach.SMS`), and handles inbound/status webhooks at `POST /hooks/reach/{workspace}`.
- `notifications/notifications.go` - queues user alerts via `reach.SMS`, `reach.Telegram`, and
  `reach.WhatsAppTemplate`.
- `calls/calls.go` - sends post-call WhatsApp templates via `reach.WhatsAppTemplate`.
- `agents/agents.go` - downloads WhatsApp voice notes (`reach.DownloadWhatsAppAudio`), sends
  assistant replies (`reach.WhatsAppText`, `reach.Telegram`), and handles `POST /hooks/assistant`.
- `commands/commands.go` - `reach:send` sends test SMS/templates through Reach.

## Architecture: provider-neutral `channels/` package

Add one package `channels/` (following `AGENTS.md`: one package per area) that owns transport
selection, outbound dispatch, and normalized inbound/status events.

```
channels/
  channels.go   - channel interfaces, workspace/app resolution, normalized Inbound & StatusEvent
  ses.go        - workspace SES v2 client (sending, domain verification, SNS bounce/complaint hook)
  whatsapp.go   - Meta WhatsApp Cloud API (text, templates, media download, webhook verification)
  sms.go        - direct SMS drivers (Africa's Talking, Twilio) + DLR/inbound webhooks
  telegram.go   - Telegram Bot API (outbound, webhook verification, /start link codes)
  reach.go      - thin adapter delegating to existing app/reach
```

### Routing and precedence

Each channel resolves its provider in order:

1. **Workspace connection** (`channel_connections` row for `(workspace_id, channel)` where active).
2. **App-level direct config** (env vars, used for platform mail, sign-in codes, ops alerts, and
   the shared assistant bot).
3. **Reach** (used when `MESSAGING_PRIMARY=reach` during migration, or when a workspace/app
   explicitly selects `reach` or configures it as fallback).

Environment switch:

- `MESSAGING_PRIMARY=reach|direct` (starts as `reach` in Phases 1-3, flips to `direct` in Phase 4).
- Per-channel overrides when needed: `MAIL_MAILER=ses`, `TELEGRAM_PROVIDER=direct`,
  `WHATSAPP_PROVIDER=direct`, `SMS_PROVIDER=africas_talking|twilio|reach`.

### Normalized inbound and status events

Every provider webhook verifies its own signature, parses its provider-specific payload into one of
two shared structs, and hands off to the existing domain handlers:

- `channels.Inbound` (workspace ID, channel, provider, external ID, from address/phone/chat,
  text, optional media reference, received timestamp) -> feeds inbox (`handlers/messages`),
  outreach reply/opt-out matching (`prospecting`), sequences, and assistant (`agents`).
- `channels.StatusEvent` (workspace ID, channel, provider, external ID, reference/message ID,
  status `sent|delivered|read|bounced|complained|failed`, error detail, timestamp) -> updates
  `messages.status`, records bounce/complaint suppressions in `consents`, and notifies Hygiene.

`messages.provider` is already a string column, so storing `ses`, `whatsapp`, `africas_talking`,
`twilio`, `telegram`, or `reach` requires no enum change.

## Per-channel direct integration design

### 1. Email: Amazon SES

- **App-level transactional & sign-in mail:**
  Laravel for Go already ships a built-in `ses` mailer (`MAIL_MAILER=ses`, `AWS_DEFAULT_REGION`,
  `SES_CONFIGURATION_SET`, standard AWS credentials or IAM role). Update `bootstrap/mail.go` so
  `secure` and `signin` work cleanly with `ses` as primary and `reach_signin` as optional failover
  (`MAIL_SIGNIN_FALLBACK=reach_signin`), reversing the current Reach-first default.
- **Workspace-level email (quotes, sequences, broadcasts):**
  Implement an SES v2 client in `channels/ses.go` supporting two modes per workspace:
  - **Managed domain on Noria's SES account:** workspace enters its domain, CRM creates an SES
    email identity, displays the 3 DKIM CNAME + SPF/DMARC records in Settings, and checks
    verification status.
  - **BYO AWS SES:** workspace enters its own AWS region, verified from-address/domain, and
    IAM access key/secret (encrypted at rest).
- **Bounces, complaints and delivery events:**
  `POST /hooks/ses/events` receives Amazon SNS notifications from the SES configuration set:
  - Verifies SNS message signatures (and handles `SubscriptionConfirmation` safely).
  - Maps `Delivery`, `Bounce` (permanent vs. transient), and `Complaint` to `channels.StatusEvent`.
  - Permanent bounces and complaints automatically write a suppression/withdrawal record so
    sequences, outreach, and broadcasts stop emailing that address.

### 2. Telegram: Bot API

Telegram is the smallest delta because `telegram/telegram.go` already implements `DeliverDirect`
against `TELEGRAM_API_URL` (`https://api.telegram.org`) with `TELEGRAM_BOT_TOKEN`.

- **Outbound:** route `telegram.Channel`, `notifications.go`, and `agents.go` through direct Bot API
  when direct mode is active, keeping Reach as fallback.
- **Inbound & account linking:** add `POST /hooks/telegram/assistant` verified with
  `X-Telegram-Bot-Api-Secret-Token` (`TELEGRAM_WEBHOOK_SECRET`).
  - Handles `/start <code>` deep links directly (replacing Reach's `telegram.chat_linked` event).
  - Routes regular messages and voice notes (downloaded via `getFile`) to the existing assistant
    pipeline (`agents.ChatJob`).
- **Setup command:** add `telegram:webhook` CLI command to register/inspect the webhook URL and
  secret token with Telegram's `setWebhook` API.

### 3. WhatsApp: Meta Cloud API

- **Outbound (`channels/whatsapp.go`):**
  Calls Meta Graph API (`https://graph.facebook.com/v21.0/{phone_number_id}/messages`) with
  bearer token:
  - Free-form text replies within the 24-hour customer service window.
  - Approved template messages with body parameters (for calls follow-up, notifications, and
    broadcasts).
  - Template list sync (`GET /{waba_id}/message_templates`) so workspaces can pick approved
    templates in Settings instead of typing raw template names.
- **Media download:**
  Direct 2-step media download (`GET /{media_id}` -> authenticated `GET` on the returned URL,
  capped to max audio size and SSRF-checked to Meta hosts) replacing `reach.DownloadWhatsAppAudio`.
- **Webhooks:**
  - `GET /hooks/whatsapp/{workspace}` for Meta `hub.verify_token` challenge.
  - `POST /hooks/whatsapp/{workspace}` verified with `X-Hub-Signature-256` (HMAC-SHA256 using
    app secret). Handles inbound text/audio and `sent`/`delivered`/`read`/`failed` status updates.
  - `GET/POST /hooks/whatsapp/assistant` for the platform assistant WhatsApp number.
- **Onboarding:**
  Phase 2 supports pasting `phone_number_id`, `waba_id`, access token, and app secret in Settings.
  Meta Embedded Signup can layer on top of the same `channel_connections` row once Tech Provider
  approval is complete.

### 4. SMS: Direct provider drivers

Because SMS delivery and sender IDs are regional, keep `channels/sms.go` behind a small
`SMSDriver` interface with two direct drivers first (plus Reach as an adapter):

- **Africa's Talking** (Kenya / East Africa primary): REST send API, alphanumeric sender ID /
  shortcode, webhook DLR + inbound SMS (`POST /hooks/sms/africas-talking/{workspace}`).
- **Twilio** (global): Messages REST API (`AccountSID`, `AuthToken`, `From` number / Messaging
  Service SID), `X-Twilio-Signature` webhook verification (`POST /hooks/sms/twilio/{workspace}`).

Both drivers normalize inbound replies into `channels.Inbound` (feeding inbox and outreach opt-out)
and delivery reports into `channels.StatusEvent`.

## Schema and tenancy

Edit `database/migrations/2026_12_02_000300_create_engagement_tables.go` (no forward migrations,
per `AGENTS.md`) to add one workspace-scoped table:

`channel_connections`
- `id` UUID v7 PK
- `workspace_id` UUID FK -> `workspaces(id)` cascade, composite unique `(workspace_id, id)`
- `channel` varchar(16) (`email`, `sms`, `whatsapp`, `telegram`) - closed set enforced in Go
- `provider` varchar(32) (`ses`, `whatsapp`, `africas_talking`, `twilio`, `telegram`, `reach`)
- `status` varchar(16) (`pending`, `active`, `error`, `disabled`)
- `sender` varchar(256) (verified email/domain, phone number ID, SMS sender ID, or bot username)
- `config` jsonb (non-secret metadata: AWS region, WABA ID, DNS verification records, configuration set)
- `credentials` text (`crypt.Encrypted[string]` holding serialized secret keys/tokens)
- `webhook_secret` text (`crypt.Encrypted[string]` for verifying inbound webhooks)
- `verified_at` timestamptz nullable
- `last_error` varchar(1024) nullable
- `deleted_at` timestamptz nullable
- `created_at`, `updated_at` timestamptz

Constraints and policies:
- Row-level security enabled and forced (`protectWorkspaceTables`).
- Partial unique index on `(workspace_id, channel)` where `deleted_at IS NULL AND status = 'active'`
  so a workspace has at most one active primary connection per channel (with optional secondary
  fallback flagged in `config` or a separate `priority` smallint column).
- Because `channel_connections` is a new table, `carry_over()` in `create_schema_guards.go` needs
  no rename/drop entry; verify with the carry-over test suite.

## Settings UI and security

- **Settings -> Channels** (manager/owner only):
  - Four cards: Email (SES), WhatsApp, SMS, Telegram.
  - Each card lets the workspace pick **Direct** or **Reach** (or disable), enter credentials /
    DNS setup, copy the generated webhook URL, click **Verify / Test send**, and see live status
    and `last_error`.
  - Secrets are never returned to the frontend (only `has_credentials: bool` and masked hints);
    blank secret inputs on update preserve existing encrypted values.
- **Webhook security:**
  - Every direct webhook verifies its provider signature before touching the database.
  - Unknown or disabled workspace IDs return `404` (never leaking existence).
  - Every outbound send carries a deterministic idempotency key (message ID or workflow step key)
    and respects `actions.Reachable` consent checks.
- **CLI tools:**
  - `channels:test` - send a test email, SMS, WhatsApp template, or Telegram message through the
    resolved provider (or `--provider=direct|reach`).
  - `telegram:webhook` - set and verify the Telegram Bot API webhook.

## Phased rollout

### Phase 1: Abstraction + Telegram direct + App-level SES mailer
- Add `channels/` package with Reach adapter so all existing call sites route through `channels/`.
- Wire `bootstrap/mail.go` to support `MAIL_MAILER=ses` with `reach_signin` as fallback.
- Move Telegram outbound + `/hooks/telegram/assistant` direct webhook to Bot API (`telegram:webhook`).
- Keep `MESSAGING_PRIMARY=reach` as default; zero behavior change for existing deployments.

### Phase 2: `channel_connections` + Workspace SES + Direct WhatsApp Cloud API
- Add `channel_connections` table and Settings -> Channels UI.
- Implement `channels/ses.go` (domain verification, BYO AWS, SNS bounce/complaint webhook).
- Implement `channels/whatsapp.go` (text, templates, template sync, media download, signed webhooks).
- Validate both against real AWS SES and Meta Cloud API accounts.

### Phase 3: Direct SMS (Africa's Talking + Twilio)
- Implement `channels/sms.go` with Africa's Talking and Twilio drivers plus signed DLR/inbound hooks.
- Expose SMS provider setup in Settings -> Channels and validate live delivery and reply opt-outs.

### Phase 4: Flip Direct to primary, Reach to secondary
- Switch default `MESSAGING_PRIMARY=direct` and production `MAIL_MAILER=ses` (with Reach kept
  available as a secondary/failover option in Settings and `MAIL_SIGNIN_FALLBACK`).
- Update `NEXT.md` to unblock Broadcasts and newsletters and the Inbound WhatsApp/SMS agent.
- Retire `reach:send` in favor of `channels:test` (or keep it as an alias).

## Testing strategy

- Feature tests under `tests/feature/channels_test.go` using `httpclienttest` fakes for SES v2,
  SNS, Meta Graph API, Africa's Talking, Twilio, and Telegram Bot API.
- Cover:
  - Provider resolution precedence (workspace direct -> app direct -> Reach fallback).
  - Webhook signature verification (valid, bad signature -> 401/403, unknown workspace -> 404).
  - SES bounce/complaint SNS events writing consent withdrawals and suppressing subsequent sends.
  - WhatsApp voice-note download + transcription flow without Reach.
  - SMS inbound opt-out matching outreach entries.
  - Credential encryption at rest and non-leakage in Inertia/API responses.
