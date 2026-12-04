# What comes next

The working list for Noria CRM. Read it at the start of a session, take items from the top, and
update it in the same commit that finishes or changes an item. Rules for how to build live in
`AGENTS.md`; this file only says what to build.

Last updated 2026-12-04, after widening the AI model families and setting the AI-native roadmap
(items 2 to 16). Item 1 needs real keys; everything from 2 on can be built now.

## Direction: AI-native

The CRM should do the data entry, the remembering and the first draft, and leave people to decide.
Every item below is built that way:

- AI acts through the same typed tools as the REST API and MCP, inside `tenancy.Run`, so it can
  never do more than the person it acts for.
- Each workspace picks how far AI goes per kind of action: suggest, ask (a card the person
  confirms), or do it and say so. Anything that leaves the building (a message, a quote) is never
  sent without a confirm unless a workspace has turned that on explicitly.
- Every AI write lands in the audit history with the model that made it, and can be undone.
- Spend stays visible and capped: `ai_usage` per workspace, a monthly ceiling in Settings, and
  the cheapest offered model unless a workspace picks another.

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

### 2. An assistant that acts, not only answers

Ask reads through six tools and changes nothing. Give it write tools with confirm cards: create
and update deals, contacts, organizations and tasks, move a stage, log a call or note, enroll in a
sequence, draft a message or quote for the person to send. A command bar (Cmd-K) takes the same
requests anywhere: "move Acme to negotiation and remind me Friday". The MCP server gains the same
write tools. This is the foundation for everything below.

### 3. Capture without typing

Every synced email, WhatsApp, SMS, meeting and call note is read once and turned into proposed
changes: new contacts and organizations from signatures, a deal when someone asks for a price,
tasks from promises ("I'll send it Thursday"), next step and expected close updated, and fields
filled. They queue on the record and in a Suggestions list to accept, edit or dismiss, or apply on
their own where the workspace allows. Voice notes from the phone (quick capture) and uploaded call
recordings are transcribed and go through the same path.

### 4. Reports you ask for, and a report builder

A report is a typed spec (object, filters, group by, measure, period, chart), never raw SQL, run
inside the workspace scope. People build one by hand or by asking ("win rate by owner this
quarter"), save it, and pin it to dashboards of their own. Ask answers with the same charts.

### 5. Daily brief and meeting prep

Each morning, per person, ranked: who to call, what is overdue, deals slipping, replies waiting,
with one-tap drafts. Thirty minutes before a meeting, a brief on the people, the deal and the last
conversation. In the app, by email, and on Telegram or WhatsApp where the person turned it on.

### 6. Lead capture and routing

Web forms (hosted page and embed snippet) that create or match contacts, with consent. Assignment
rules: round-robin, by team, by field. AI qualifies each new lead against the workspace's own
description of a good customer, writes why, and routes it.

### 7. Lead and contact scoring

A rule-based fit and engagement score for contacts and organizations, free like deal health, plus
an AI score with reasons on demand and nightly for changed records. Lists sort and filter by it.

### 8. Each workspace sends as itself

Today one `REACH_KEY` and one sender per channel serve every workspace, so a customer's WhatsApp,
SMS and email would leave from Noria's number, sender ID and domain. A merchant never signs up to
Reach or sees it: the CRM creates a Reach account for each workspace the first time it turns a
channel on, and drives everything from a Channels page in Settings.

- Email works at once from a shared Noria sending domain under the workspace's name, replies to
  the workspace. "Use your own domain" shows the DNS records and verifies them.
- SMS works at once from a shared Noria sender ID. "Request your own sender ID" walks Reach's
  sender ID request (documents, Pay checkout, staff approval) inside the CRM.
- WhatsApp stays off until the workspace connects its own number with Meta Embedded Signup. No
  shared WhatsApp number.

Noria's own account stays for the CRM's notifications. Reach keeps owning the providers; the CRM
never talks to SES, Onfon or Meta for workspace messages. This needs three things in Reach first
(see Outside this repo).

Sign-in codes get a direct Amazon SES fallback, used only when Reach refuses or cannot be reached,
so emailed sign-in survives a Reach outage. Nothing else bypasses Reach.

### 9. Templates and email tracking

Message templates and snippets per channel with merge fields, shared or personal, and AI that
fills the gaps per recipient. Opens and link clicks on email sent from the CRM, shown on the
timeline and fed to scores, health and the brief.

### 10. A WhatsApp and SMS agent

An optional first-response agent on inbound WhatsApp and SMS: answers from the workspace's
knowledge (item 11), qualifies, books a meeting through Cal.com, and hands over to a person with a
summary. Business hours, a handover keyword, and a full transcript on the contact. Built in the
CRM, not with Reach's AI replies, because it needs the deal, the history and the knowledge; Reach
only carries the messages.

### 11. Workspace knowledge

Upload product sheets, price lists and FAQs, or point at web pages. They are chunked and embedded
beside records, and drafts, Ask and the agent answer from them with the source named.

### 12. Agentic sequences

A sequence step can be "AI writes this from the brief", personalized per contact from their history.
A reply is classified (interested, not now, wrong person, unsubscribe) and the enrollment pauses,
ends or branches on it.

### 13. Broadcasts

Send one message to a list (saved view or tag) by email, WhatsApp template or SMS, honoring consent
and quiet hours, with delivery, reply and unsubscribe counts.

### 14. Sales depth

- Multi-currency: exchange rates per workspace, so pipeline, forecast and reports total in the
  workspace currency.
- Quote approvals above a discount set per workspace, and a typed-name signature on the accept page.
- Win and loss: a reason picked on close, an AI review of the deal's history, and a report of why
  deals are won and lost.
- AI forecast: a predicted close probability per deal from its history, beside the rep's category.

### 15. Data hygiene agent

Nightly: duplicate suggestions, missing fields filled from enrichment, bounced addresses and dead
numbers flagged, records nobody has touched in a long time listed for review.

### 16. Support cases (optional feature)

Off unless a workspace turns it on, like partners: inbound messages become cases with status,
owner and an SLA, AI drafts the reply and suggests the answer from workspace knowledge.

### 17. Finish the UI overhaul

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

- Reach, for item 8. Its `/ops` API takes only a staff session, SES senders need the customer's
  own AWS keys, and WhatsApp needs a Meta system-user token, so none of it works for a merchant
  as it stands. It needs:
  - A partner key: one key the CRM holds that creates accounts under it and issues their keys.
  - Managed email, like NoriaSMS: Noria's SES account sends for the customer from a shared domain,
    and verifies a customer's own domain from DNS records it hands back.
  - WhatsApp Embedded Signup, so a merchant connects a number by signing in with Facebook. Noria
    has to be approved as a Meta Tech Provider first; start that early, it is paperwork, not code.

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
