# What comes next

The working list for Noria CRM. Read it at the start of a session, take items from the top, and
update it in the same commit that finishes or changes an item. Rules for how to build live in
`AGENTS.md`; this file only says what to build.

Last updated 2026-12-03, after restoring deleted records.

## Where things stand

Built, tested through HTTP feature tests and checked in Chrome against the seeded demo workspace:

- Deals, pipelines, organizations, contacts, partners and commission, products, tasks.
- Record tools: custom fields, tags, saved views, bulk edit, search, files, audit history, duplicate
  merge.
- Access: teams and record visibility (enforced by Postgres RLS), Google sign-in, emailed-code
  sign-in, password sign-in with a mandatory second step, two-factor, passkeys, signed-in devices,
  API tokens with a REST API, webhooks.
- Sales: quotes with a public accept page, forecast categories, quotas, forecast page.
- Messages: Gmail and Outlook sync and sending, calendar meetings imported, two-way WhatsApp and SMS
  through Reach, inbox.
- Automations, sequences, stalled-deal and overdue alerts.
- AI through OpenRouter: summaries, next steps, drafts, transcript to notes, Ask, enrichment, inbound
  triage. Offered models live in `ai.Offered` in `ai/ai.go`, cheapest first.
- MCP server at `/mcp`, partner portal at `/p/{slug}`, privacy (consent, export, erasure, retention),
  offline quick capture.
- The current workspace lives on `users.current_workspace_id`; URLs carry no workspace.
- Deleted deals, organizations, contacts, partners, tasks, teams, automations and sequences are
  restored from Settings, Deleted, or from Undo on the delete toast (`actions.Restore`). Members
  restore records they deleted; managers restore anything. A team returns with its members, an
  automation with its switch, a sequence with the enrollments its deletion stopped. Merged, erased
  and undone-import records never come back.
- Every route in `routes/web.go` is called by a feature test, and every page renders in
  `TestEveryScreenRendersForAFreshWorkspace`.

## Next, in order

### 1. Merge PR #3 into main

Everything above is on `dev`. Review and merge `dev` into `main` (never push to `main` directly).

### 2. Turn on the real integrations and try each one

Every integration has only run against fakes in tests. Set the keys in `.env`, then use each feature
once in the browser and fix what breaks.

- `OPENROUTER_API_KEY`: switch AI on in Settings, then run Summarize, Draft, Notes, Ask and
  Enrich on a demo record. Check that `ai_usage` rows show the answering model.
- `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`: the Google button appears on the sign-in page. Sign in
  with Google, then connect Gmail from Your account and run a sync. Meetings with known contacts
  should land on their timelines.
- `MICROSOFT_CLIENT_ID`, `MICROSOFT_CLIENT_SECRET`, `MICROSOFT_TENANT`: only if Outlook mailboxes
  are wanted.
- Reach: send a real WhatsApp or SMS from a contact, and point a Reach webhook at the address shown
  in Settings to receive replies.
- Passkeys: add one from Your account with a real device in Chrome, sign out, and sign in with it.
  The endpoints are tested with a software authenticator (`tests.Authenticator`).

Done when each feature works once against the real service.

Real features come before cosmetics: work that changes what the CRM can do, or proves that it
works, goes ahead of reshaping screens.

### 3. Workspace and account lifecycle

- A member leaves a workspace on their own; their deals go to an owner.
- An owner hands ownership to another member and steps down in one step.
- An owner deletes a workspace: a grace period, then a purge of every row it holds.
- Decide here whether deleted records are purged after a retention period. Paid commissions and the
  append-only audit trail reference them, so a purge must say what it keeps.
- A person deletes their own account, refused while they are the last owner of a workspace.

### 4. Two-way calendar sync

Meetings come in from Google and Microsoft calendars (`mailboxes.Events`), but a meeting logged in
the CRM does not create a calendar event. Add event creation and updates through the Google Calendar
API and Microsoft Graph for activities of kind `meeting`, using the connected mailbox's token
(`jobs/mailboxes.go`). Store the provider's event id in `activities.external_id` so the next import
does not duplicate it.

### 5. Complete the REST API

`/api/v1` covers deals, organizations, contacts, partners, products and activities. Add quotes and
their lines, commissions, a deal's products, tags and custom field values, messages, deleting a
product, editing an activity and restoring a deleted record, so an integration can act on every
event a webhook announces.
The MCP tools follow the same list.

### 6. In-app notifications

Alerts reach people only by email and Telegram. Add a notifications table and an unread list in
the app for assignments, stalled deals, overdue tasks, quote answers and mentions, with each
person choosing per event which channels they get.

### 7. Microsoft sign-in

Sign-in offers Google only (`signInProviderList` in `handlers/auth`). The framework's social driver
supports Microsoft, and `MICROSOFT_CLIENT_ID` and `MICROSOFT_CLIENT_SECRET` are already read for
Outlook mailboxes. Offer Microsoft beside Google, with the same verified-email linking and tests.

### 8. AI-written deal health

`ai.ScoreDeal` is a free, instant rule-based score. Add an AI assessment on top through OpenRouter,
run on demand and on the nightly `deals:health` pass when AI is on, with its reasons stored beside
the rule-based ones and its cost recorded in `ai_usage`.

### 9. Generated quote PDFs

Today the quote's print page is printed to PDF from the browser. Generate the PDF on the server, so
a sent quote carries it as an attachment and the public page offers a download.

### 10. Semantic search

Search is trigram matching, and Ask answers questions through tool use. Add embeddings for records,
notes and messages so search and Ask find by meaning, not only by spelling.

### 11. Show the new data on the dashboard

`resources/js/pages/Dashboard.tsx` predates forecast, deal health, the inbox and AI. Add, from data
that already exists: the month's forecast against quota, the deals at risk with their reasons
(`deals.health_score`, `health_reasons`), and unanswered and buying inbound messages
(`messages.ai_intent`). Keep it an instrument panel.

## Paused until a client asks

Only single sign-on is paused. Sign-in is Google first, an emailed one-time code second, and a
password last. A password never signs in alone: it is followed by the authenticator app, a passkey,
or an emailed code.

- **Single sign-on (OIDC) and SCIM provisioning.** Built and tested, then removed because nobody
  needs them yet. Restore from commit `67fb673`: `sso/`, `handlers/scim/`, the SSO parts of
  `handlers/auth` and `handlers/access`, the `sso_connections` table, and their tests.
- **SAML.** Needs a vetted XML-signature library. Decide on the dependency first.

## Outside this repo

- The schema checker fix is on branch `fix/composite-key-shapes` in `~/code/claude-standards`
  (version 1.2.2). Push it, merge it, then update the installed `schema` plugin, which is still 1.1.0.

## Working locally

- `npm run verify` runs every check. Run `git config core.hooksPath .githooks` once per clone so it
  runs before each push. GitHub Actions only runs the light checks.
- While pre-production, change a migration in place and rebuild with `go run . migrate:fresh` then
  `go run . demo:seed`. Drop the `crm_go_test_*` databases so tests rebuild them.
- Sign in as `demo@noria.co.ke`. Local Reach delivers email to the Mailpit on port 8035, not 8025.
