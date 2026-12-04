# What comes next

The working list for Noria CRM. Read it at the start of a session, take items from the top, and
update it in the same commit that finishes or changes an item. Rules for how to build live in
`AGENTS.md`; this file only says what to build.

Last updated 2026-12-04, after the table and row-menu overhaul (PR #14, open). What remains needs real keys, plus the UI items below.

## Where things stand

Built, tested through HTTP feature tests and checked in Chrome against the seeded demo workspace:

- Deals, pipelines, organizations, contacts, partners and commission, products, tasks.
- Record tools: custom fields, tags, saved views, bulk edit, search, files, audit history, duplicate
  merge.
- Search by meaning: when AI is on, `search:embed` indexes organizations, contacts, deals, partners,
  notes and messages every five minutes with `google/gemini-embedding-2` (pgvector `halfvec`). Search,
  Ask and MCP return every word match first, unchanged, then up to 10 meaning matches. The vector half
  is an exact search with no approximate index, so it never drops a match.
- Access: teams and record visibility (enforced by Postgres RLS), Google sign-in, emailed-code
  sign-in, password sign-in with a mandatory second step, two-factor, passkeys, signed-in devices,
  API tokens with a REST API, webhooks.
- Sales: quotes with a public accept page and a server-made PDF (downloaded from the quote and its
  public page, and attached when a quote is emailed), forecast categories, quotas, forecast page. The
  PDF comes from the dependency-free writer in `pdf/`, which embeds Noto Sans (SIL Open Font
  License, `pdf/fonts/OFL.txt`) subset to the glyphs used, so Latin, Greek and Cyrillic text prints
  and copies correctly. Scripts outside those, such as Chinese or Arabic, print as question marks.
- Messages: Gmail sync and sending, two-way WhatsApp and SMS through Reach, inbox.
- Cal.com: each person connects with an API key on Your account; the CRM registers a signed webhook
  for them. Bookings, reschedules and cancellations become meetings on the right contact (created if
  new, linked to their open deal), with a notification, and Booking link in the message composer
  inserts their public event types' links. Cal.com writes to their calendar itself, so these
  meetings are not pushed to Google again.
- Calendars: meetings import from Google Calendar, and a meeting logged in the CRM is written to
  the assignee's calendar, updated and deleted with it (`jobs.PushMeeting`). No invitation goes to
  the contact. Mailboxes connected before calendar writes must be connected again.
- Dashboard: pipeline, wins, win rate and commission readouts, the month's forecast against quota,
  deals at risk by health score, contacts awaiting a reply with buying signals first, tasks, stale and
  closing deals, partners.
- Automations, sequences, stalled-deal and overdue alerts.
- Notifications: in the app (with an unread count in the sidebar) and by email for deals handed over,
  wins, stalled deals, overdue tasks, quote answers, commission to approve, new members and
  @mentions in notes. Each person chooses per kind and channel under Your account. Read ones are
  pruned after 90 days.
- AI through OpenRouter: summaries, next steps, drafts, transcript to notes, Ask, enrichment, inbound
  triage, and a deal assessment (score, verdict, reasons, advice) beside the free rule-based health
  score, on demand and nightly for deals that changed, at most 100 per workspace a night. Offered models live in `ai.Offered` in `ai/ai.go`, cheapest first.
- REST API under `/api/v1`: deals and their products, organizations, contacts, partners, products,
  activities, quotes and their lines (draft, send, revise), commissions, messages, tags and restore.
  The MCP tools cover the same ground.
- MCP server at `/mcp`, partner portal at `/p/{slug}`, privacy (consent, export, erasure, retention),
  offline quick capture.
- The current workspace lives on `users.current_workspace_id`; URLs carry no workspace.
- Deleted deals, organizations, contacts, partners, tasks, teams, automations and sequences are
  restored from Settings, Deleted, or from Undo on the delete toast (`actions.Restore`). Members
  restore records they deleted; managers restore anything. A team returns with its members, an
  automation with its switch, a sequence with the enrollments its deletion stopped. Merged, erased
  and undone-import records never come back.
- Workspace and account lifecycle: members leave on their own, an owner hands the workspace over
  and steps down in one step, an owner deletes a workspace (locked at once, purged after 30 days by
  `workspaces:purge`, any owner can keep it until then), and a person deletes their own account
  (anonymized and retired, refused while they are a workspace's only owner). Deleted records are
  never purged on their own: they stay restorable until their workspace is deleted, and personal
  data goes through erasure.
- Lists: deals, contacts, organizations, partners, products, commissions, tasks (Table view) and the
  inbox search every word typed across the columns a person expects, sort on the server, page at 10,
  25, 50 or 100, and keep all of it in the address. Deals, contacts and organizations choose their
  columns (remembered per device) and change stage and owner in place. Every row, card and list item
  ends in the same actions menu, destructive actions confirmed.
- Every route in `routes/web.go` is called by a feature test, and every page renders in
  `TestEveryScreenRendersForAFreshWorkspace`.

## Next, in order

### 1. Turn on the real integrations and try each one

Every integration has only run against fakes in tests. Set the keys in `.env`, then use each feature
once in the browser and fix what breaks.

Production runs at `https://crm.noria.co.ke` (README, Deploying) with Google sign-in, Reach mail and
SMS, the Telegram ops chat and OpenRouter keys set. `reach:send --user <email> --template <name>` (or
`--sms "<text>"`) and `telegram:test` send a live check. Still to do there:

- The Gmail and Calendar scopes are not declared on the `noria-crm` consent screen: saving them is
  Google's verification submission (a justification per scope and a demo video), so until then
  Gmail shows the unverified-app warning and the 100-user cap applies.
- A `noria-crm-local` client for `http://localhost:8600` in the same Google project, for local work.
- WhatsApp alerts: get a template approved in Reach with three body parameters (workspace and title,
  details, link) and set `REACH_WHATSAPP_ALERT_TEMPLATE`. SMS alerts work now once a workspace turns
  them on.

- `OPENROUTER_API_KEY`: switch AI on in Settings, then run Summarize, Draft, Notes, Ask and
  Enrich on a demo record. Check that `ai_usage` rows show the answering model.
- `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`: the Google button appears on the sign-in page. Sign in
  with Google, then connect Gmail from Your account and run a sync. Meetings with known contacts
  should land on their timelines.
- Cal.com: connect with a real API key on a server whose `APP_URL` is public https (Cal.com refuses
  localhost webhooks), book a slot as a guest, and check the meeting lands on the contact.
- Reach: send a real WhatsApp or SMS from a contact, and point a Reach webhook at the address shown
  in Settings to receive replies.
- Passkeys: add one from Your account with a real device in Chrome, sign out, and sign in with it.
  The endpoints are tested with a software authenticator (`tests.Authenticator`).

Done when each feature works once against the real service.

### 2. Finish the UI overhaul

- Phone and tablet layouts: check every list, record page and the board at narrow widths.
- Dashboard polish.
- Tasks are edited in a dialog; deals, contacts and organizations still edit only stage and owner in
  place. Expected close and value would need a single-field update path.

Real features come before cosmetics: work that changes what the CRM can do, or proves that it
works, goes ahead of reshaping screens.

## Sign-in

Google first, an emailed one-time code second, and a password last. A password never
signs in alone: it is followed by the authenticator app, a passkey, or an emailed code.

## Microsoft

Microsoft sign-in and Outlook mailboxes were built, then removed until a client uses Microsoft 365.
Restore them from commit `f7ab684`: the Microsoft provider in `handlers/auth`, the Graph code in
`mailboxes/`, the `MICROSOFT_*` settings in `services/`, the Outlook mark and button, and their tests.

## Outside this repo

- The schema checker fix (version 1.2.2) waits as https://github.com/thekiharani/claude-standards/pull/2.
  Its `main` is protected, so it needs approving or merging by hand. Then update the installed
  `schema` plugin, which is still 1.1.0.

## Working locally

- `npm run verify` runs every check. Run `git config core.hooksPath .githooks` once per clone so it
  runs before each push. GitHub Actions only runs the light checks.
- Never add a forward migration: edit the file that owns the table. Locally, `go run . migrate:fresh`
  then `go run . demo:seed` rebuilds; production is rebuilt with `./rebuild-db <tag>`, which reloads
  every row. Drop the `crm_go_test_*` databases so tests rebuild them.
- Sign in as `demo@noria.co.ke`. Local Reach delivers email to the Mailpit on port 8035, not 8025.
