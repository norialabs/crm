# What comes next

The working list for Noria CRM. Read it at the start of a session, take items from the top, and
update it in the same commit that finishes or changes an item. Rules for how to build live in
`AGENTS.md`; this file only says what to build.

Last updated 2026-12-05, after adding phone calls in, follow-up out (item 14) prospecting (item 15) and measuring load (item 16). Item 1 runs alongside the rest:
it needs keys and a few steps only Joseph can take. Items 2 to 13 are the current build, in order.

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

Every integration is proven only against fakes in tests (`httpclienttest`, a software
authenticator). This item proves each one against the real service once, in the browser, and
fixes what breaks. It does not block the build: it runs alongside it.

Production (`https://crm.noria.co.ke`) has Google sign-in, Reach mail and SMS, the Telegram ops chat
and OpenRouter set. Locally only `REACH_KEY` is set.

| Integration | Needs | Check | Who |
| --- | --- | --- | --- |
| OpenRouter | `OPENROUTER_API_KEY` | Turn AI on in Settings; run Summarize, Draft, Notes, Ask and Enrich on a demo record; `ai_usage` names the answering model | Claude, once the key is set |
| Google sign-in | `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | The Google button signs in | Joseph makes a `noria-crm-local` client for `http://localhost:8600` |
| Gmail and Calendar | The same client, scopes declared | Connect Gmail on Your account, sync, meetings with known contacts land on timelines, a CRM meeting appears in Calendar | Joseph submits Google's verification (a reason per scope and a demo video); until then the unverified-app warning and the 100-user cap apply |
| Cal.com | A Cal.com API key, a public https `APP_URL` | Book a slot as a guest; the meeting lands on the contact | On production: Cal.com refuses localhost webhooks |
| Reach SMS and WhatsApp | `REACH_SMS_SENDER`, `REACH_WHATSAPP_SENDER`, a Reach webhook at the address in Settings | Send from a contact, reply from the phone, the reply lands in the inbox | Joseph, on production |
| WhatsApp alerts | A Reach template with three body parameters (workspace and title, details, link), `REACH_WHATSAPP_ALERT_TEMPLATE` | `reach:send --user <email> --template <name>` | Joseph gets the template approved |
| Passkeys | A real device in Chrome | Add one on Your account, sign out, sign in with it | Joseph |

Done when every row has worked once against the real service.

### 2. Agents

Done so far: the tools MCP serves live in `tools/` and Ask uses the same ones, writes included,
with update, merge and enrich tools added. A write the workspace has not allowed becomes a proposal
(`agent_actions`) shown as a card in Ask and on Suggestions, to confirm, dismiss or undo (updates
undo by replaying the old values); applied changes are recorded with source `ai`. A decision claims
the card first, so it runs once however many confirms race, and undo refuses once the record changed
after the assistant's change. Settings has the two approval switches, a model for quick work beside
the one for reasoning, and a monthly AI budget, reserved before every provider request
(`ai_reservations`) and failing closed when prices can't be read.
Agents (`agents/`, Settings, Agents) run on a schedule (`agents:run` every five minutes) as their
owner, each with a monthly budget and a run history: the morning brief per person, meeting prep
thirty minutes ahead (`meetings:prep`), the hygiene agent (duplicates, enrichment, quiet deals, each
suggested once) and custom agents from plain instructions. The follow-up writer drafts sequence
steps marked for it per contact (sent or proposed by the approval switches; a proposed step holds
its enrollment until approved, and stopping the sequence drops the card) and reads replies: out
of office resumes in a week, asking to stop records the opt-out, interest and wrong-person replies
suggest a task. Cmd-K sends a typed request straight to the assistant. Evals in
`tests/feature/ai_evals_test.go` (build tag `evals`) check tool choice, triage and reply reading
against live OpenRouter; they have not run yet, as no key is set locally.

One agent runtime, used everywhere. An agent has instructions, tools, a trigger (asked, an event,
a schedule) and an approval mode per kind of action (suggest, ask, do). Its tools are the typed
tools the REST API and MCP use, run inside `tenancy.Run` as the person it acts for.

- Ask gains write tools with confirm cards: create and update deals, contacts, organizations and
  tasks, move a stage, log a call or note, enroll in a sequence, draft a message or quote for the
  person to send. A command bar (Cmd-K) takes the same requests anywhere. MCP gains the same tools.
- A model per kind of task: cheap for triage and extraction, stronger for drafts and assessments,
  each overridable per workspace.
- Evals: recorded real cases with checked answers, run locally, so a prompt or model change cannot
  quietly make answers worse.
- A spend cap per agent beside the workspace's monthly ceiling.
- Built-in agents a workspace switches on and edits, in this order: the daily brief and meeting
  prep (each morning, per person, ranked: who to call, what is overdue, deals slipping, replies
  waiting, with drafts; a brief thirty minutes before each meeting); the follow-up writer (sequence
  steps written per contact from their history, replies classified as interested, not now, wrong
  person or unsubscribe, and the enrollment paused, ended or branched on it); the hygiene agent
  (nightly duplicates, missing fields from enrichment, bounced addresses and dead numbers, records
  nobody has touched). Workspaces write their own too.

### 3. Capture without typing

Done: the Capture agent (Settings, Agents) reads every new email, WhatsApp, SMS, synced meeting and
note a person logs, skipping what the AI or automations made, spam, automated senders and anything
under 20 characters, and proposes the contacts, organizations, deals, tasks and updates it implies
through the same tools, never ones that reach customers. Proposals wait on Suggestions (with a count
in the sidebar) and on the record they concern. A call recording attached to a record is transcribed
by the cheapest offered model that takes audio (Gemini 3.7, 3.8 or 4.x), summarized and saved as a
call; quick capture records voice notes the same way when online. Record pages show who in the
workspace knows the person, organization or deal best, from six months of messages and activity.

Not yet tried against the real service: OpenRouter's audio input with browser `webm` recordings.

### 4. Setup and imports by AI

Done: Settings, Pipelines has "Set up with the assistant" for managers when AI is on: a description
of the business becomes proposed pipelines with stages, probabilities and quiet days, custom fields
and tags, each kept or dropped before it is applied. The first pipeline replaces the default while the
workspace has no deals; otherwise pipelines are added, and a field the workspace already has is not
added twice. Import review asks the assistant to match only the fields the column names missed, from
the headers and the first rows, once per file, and marks what it matched. Neither screen has been
seen in Chrome yet: both appear only with a real OpenRouter key.

### 5. The CRM on WhatsApp and Telegram

Done in code: Your account, Talk to the assistant links WhatsApp (send "LINK <code>" from the phone
to Noria's number) and Telegram (the bot's start link). Messages from a linked number or chat go to
the assistant as that person in their current workspace, with the last few turns remembered for a
day per workspace and channel (an erasure forgets them). Each list of proposals has its own code.
Reply with `YES <code>` to confirm that list or `NO <code>` to dismiss it. Telegram joins SMS and
WhatsApp as a notification channel, so the morning brief and alerts can go there.

To turn on in production: set `REACH_ASSISTANT_SECRET`, `REACH_WHATSAPP_NUMBER` (shown to people)
and `REACH_TELEGRAM_BOT` (the bot's @username); in Reach, turn on `receive_updates` for the CRM's
Telegram sender and add a webhook to `https://crm.noria.co.ke/hooks/assistant` for
`message.received` and `telegram.chat_linked`, with its secret as `REACH_ASSISTANT_SECRET`. The
field names read from Reach's Telegram events (`chat_id`, `start_param`) are assumed from its README;
check them against a real event. Voice notes sent on WhatsApp are not transcribed yet.

### 6. Custom objects

Done: Settings, Records lets a manager define the workspace's own kinds of records (one and several
names), each with its own custom fields. Each kind gets a list in the sidebar under Records, search,
a record page with owner, links to an organization, contact or deal, notes, custom fields, tags,
files and history, deletion with Undo and Settings, Deleted, and the `list_records`,
`create_record` and `update_record` tools for Ask, agents and MCP (field values by label). The
schema keeps kinds as workspace data: `object_types`, `objects`, and `object_id` beside the other
record parents. Still to add: tasks and notes logged on a custom record, imports and the REST API.

### 7. Reports you ask for, and a report builder

Done: Reports (sidebar, Sales) builds a report from a typed spec (`reports/`): deals, contacts,
organizations, activities or messages; counted, totalled, averaged, weighted or as a win rate; split
by stage, pipeline, person, status, month, week, organization and more; over a period and date, as
bars, columns, one figure or a table. Totals come from one ungrouped query, so they cover every
group, and a capped chart says so and keeps the latest periods. Queries come only from whitelisted pieces and run as the
viewer, so visibility rules hold. With AI on, a question becomes the spec. Reports save, share with
the workspace on request, and pin to the person's own dashboard; Ask and agents use `run_report`.

### 8. Lead capture and routing

Done: Settings, Forms makes lead forms with a hosted page (`/f/<token>`) and an iframe embed. A
submission matches or creates the contact (by email, or by phone when no email was typed) and the
organization, optionally opens a deal in a chosen stage, logs the message, page and any phone it did
not store as a note, records email consent for the typed address only when ticked, and goes to one person or round-robin across a team or everyone, who is notified. Bots are
caught by a hidden field and submissions are rate limited per visitor. With AI on, each lead is
judged against the workspace's own description of a good customer (same page) and the fit lands on
the contact's timeline. Phones that are not international numbers stay in the note as typed.

### 9. Lead and contact scoring

Done: contacts and organizations carry a free 0 to 100 score from replies this month, calls and
meetings, how recently someone was in touch, completeness, open deals and past wins, with the
reasons (`actions.ScoreRecords`, nightly at 04:00, and live on the record page; it never touches
history or `updated_at`). Lists show and sort by it and filter to 60 and up. "Judge fit" asks the
assistant how the record fits the workspace's description of a good customer.

### 10. Templates and email tracking

Done: Settings, Templates holds email, WhatsApp and SMS templates, shared or personal; the composer
inserts them and "Tailor what is in the box" asks the assistant to fit one to the recipient. Merge
fields (`{{first_name}}`, `{{last_name}}`, `{{full_name}}`, `{{organization}}`, `{{deal}}`,
`{{my_name}}`, `{{workspace}}`) are filled for every message sent from a record. Email links are
rewritten to signed `/t/<workspace>/<token>/...` redirects that count clicks; the first click
lands on the contact's history and adds to the score. Mail the CRM sends itself as HTML carries an
open pixel (Gmail mail is plain text, so opens count only there); opens show as a weak signal.

### 11. Workspace knowledge

Done: Settings, Knowledge takes pasted text, a web page or a text, Markdown, CSV, HTML or JSON file.
A queued job reads it, splits it into passages and embeds them beside records. Ask and agents have a
`search_knowledge` tool and are told to name the document; drafts add the closest passages above a
similarity floor. Without the assistant, passages are still found by their words.
Later: PDF and Word files, and refreshing web pages on a schedule.

### 12. Sales depth

- Done, multiple currencies: a workspace keeps a rate for each other supported currency (Settings,
  Currencies), a deal can be priced in any of them, and a trigger keeps each deal's value in the
  workspace currency for every total: board, dashboard, forecast, reports, partners and the tools.
  Open deals follow a changed rate; closed deals keep the rate they closed at. Products priced in
  another currency need a price in the deal's or quote's currency.
- Done, quote approvals and signature: a workspace sets the discount above which a quote needs a
  manager (Settings, Quotes). The discount counts line discounts and the quote discount against list
  value. A member asks for approval and managers are told; a manager approves, sends back, or
  approves by sending. Raising the discount after approval asks again. The accept page shows the
  typed name as the signature and asks the buyer to agree to the terms.
- Pay on the quote (needs Noria Pay's API and keys, so it waits with item 1): an accepted quote
  offers M-Pesa or card through Noria Pay, payment marks the deal won, and the invoice goes to
  NoriaBooks or BillGrid for eTIMS. Integration, not billing in the CRM.
- Done, win and loss: each workspace keeps its own win and loss reasons (Settings, Pipelines), offered
  when a deal closes on its page or the board; the assistant reviews a closed deal's history into a
  "Why it was won/lost" panel; reports group deals by reason.
- Done, predicted forecast: each open deal on the forecast gets a predicted chance of closing, from
  how deals that reached its stage have closed in this workspace (smoothed toward the stage's own
  probability), lowered for poor health or a passed close date, with the reasons on hover. A
  "Predicted open" figure sits beside the weighted one. It is plain arithmetic, so it costs nothing
  and needs no assistant.

### 13. MCP sign-in for Claude and ChatGPT

Done: the MCP server at `/mcp` speaks OAuth 2.1 as the MCP authorization spec asks. It publishes
protected resource and authorization server metadata, lets clients register themselves, and runs
the code flow with PKCE (S256) and resource checks. A consent screen lets the person pick the
workspace and read-only or read-and-change access. Access tokens are API tokens that last an hour,
with rotating refresh tokens that last 60 days. Each connection shows as a "connected app" under
Settings, Access and integrations, where revoking it ends the refresh too. Unauthenticated MCP
calls answer with `WWW-Authenticate` pointing at the metadata.
Not yet tried against the live Claude and ChatGPT connector flows: that needs the app on a public
https address. Client ID metadata documents (the newer alternative to registration) are not
supported yet.

### 14. Phone calls in, follow-up out

Seen 2026-12-05 in a buyer's public request: a business answering a growing number of calls by hand
keeps missing the WhatsApp follow-up it means to send after each one, and wants a ready-made answer,
not a project. Calls arrive, the person handling them is busy, and the message that should follow
never goes. This is a feature of the CRM, not a product of its own: the call log, contact matching,
WhatsApp through Reach, templates with merge fields, automations and sequences already exist. What is
missing is the call reaching the CRM without anyone typing it in.

- Call events in: a webhook per phone provider (start with the one a first customer uses, such as
  Africa's Talking or Twilio) logs each inbound and outbound call as a call activity with direction,
  outcome and minutes, matches the caller to a contact by number, and creates one when nobody
  matches. Signed like the Reach hook, and idempotent on the provider's call id.
- Triggers: `call.ended` and `call.missed` in `AutomationTriggers`, with direction, outcome, minutes
  and whether the caller was new available as conditions.
- Ready-made recipes a workspace turns on in one step: a missed call sends a WhatsApp template within
  a minute and opens a call-back task; an answered call sends a thank-you or next-step message. Both
  honor consent and quiet hours, and both go through the existing approval rules.
- WhatsApp only allows free text within 24 hours of the customer's last message, so a message to a
  caller who has not written first must be an approved template. The recipe picks the template and
  says so when none is approved.
- If the provider sends a recording, it goes through capture (item 3) to become the call's notes and
  next steps.

Out of scope: being the phone system. Numbers, routing callers to agents, call menus, queues and a
browser softphone belong to a dedicated product; the CRM connects to whichever one a workspace
already uses.

Done when a missed call on a real provider number produces a logged call, a matched or new contact,
a WhatsApp template within a minute and a call-back task, with no one touching the CRM.

### 15. Prospecting: find, research and reach new customers

Today Noria prospects outside the CRM (`~/automate/job-hunt/clients`, `scripts/leads.js`): businesses
with strong Google ratings but a broken website are found by hand, researched (phone, an email from
the live or archived site, industry, the product that fits, a priority), re-checked just before
contact, sent a personal WhatsApp or SMS opener from Joseph's phone through `wa.me` links in daily
batches by segment, nudged after 3 days and given up after 7. The CRM should do all of it for any
workspace. "Broken website" is Noria's angle, not the feature: the ideal-customer description, the
signals that matter and the opener's angle live in workspace data, so a hardware supplier prospects
with the same tools.

Already there: organizations, pipelines and deals, `enrich_organization` (fills a record from its
website), the fit check against the workspace's description of a good customer, templates with merge
fields, sequences with wait days and stop-on-reply, the follow-up writer (drafts each step, reads
replies), scheduled custom agents with approval cards, capture of pasted replies, consent records.

Done: organizations can be listed with No deal yet; an open task with details, or the message composer,
offers Send from phone, which opens WhatsApp or SMS on the person's own phone (`wa.me` and `sms:` links)
with the text filled in, then Mark sent logs the message (provider `phone`), completes the task and can
open a deal at a chosen stage or link the message to the open deal already there. Noria's own 135
uncontacted leads with a phone and a still-broken site went in as dated opener tasks
(`crm-import/4-openers.csv`, 20 a weekday).

To build:

- Place search: a `search_places` tool on the Google Places API (official API, never scraping Maps):
  by type, keyword and town, returning name, rating, review count, phone, website and address.
  Needs a Google Maps Platform key; each request is paid, so it counts against a monthly ceiling
  shown in Settings like the AI budget. Results that already exist in the workspace (by name, phone
  or website) are marked, never duplicated.
- Website check: a `check_website` tool, ported from `checkSite` in `leads.js`: whether the domain
  resolves, the certificate is valid for it, the page answers or errors, it redirects to another
  host, or it shows an error or parked page. Stored on the organization as a status with the date
  checked, and usable as a report field and an automation condition.
- Archived pages: a `read_archived_site` tool on the Wayback Machine's availability API, to recover
  an email or phone from a site that no longer loads, recording where each came from.
- Where each fact came from: every researched field keeps its source (Google listing, live site,
  archived copy) and date, shown on the record, because direct marketing under the Data Protection
  Act needs it.
- Prospect records: researched businesses land as organizations tagged as prospects with their
  rating, review count and website status, so the CRM stays the single list; nothing about
  prospecting is a new enum or table name.
- The opener: the follow-up writer drafts a first message from what research found (the reviews, the
  problem, the product that fits), in the workspace's own voice and templates, plus the message for
  after a reply and the offer.
- Outreach queue: a daily page that picks a batch per segment (by fit, priority and review count),
  re-checks each signal first and drops what no longer applies, and shows each pick with its drafted
  message and an Open in WhatsApp (or SMS) button using `wa.me` and `sms:` links, so sending stays
  manual from the person's own phone. Mark sent logs the message on the record, moves the deal to the
  first outreach stage and schedules the nudge; no reply in 7 days closes it as lost with a reason.
  Cold first messages never go through the WhatsApp Business API: they need approved templates and
  risk the number. Once a workspace has its own Reach number, warm follow-ups can send from the CRM.
- Replies: replies that reach the person's own phone are pasted into capture, which matches the
  business, logs the reply and moves the deal; replies that reach a Reach number are read by the
  follow-up writer as now.
- Prospecting agent: a scheduled agent from a plain brief ("20 construction firms in Nakuru and
  Eldoret with a strong Google rating and a website that no longer works, every Monday") that
  searches, skips what the workspace already has, checks each site, judges fit and proposes each find
  as a card; accepted cards become prospect records with their opener drafted.
- Opting out: the second message offers an opt-out, the first "no" or "stop" records it, and no
  prospect is contacted twice from a fresh search once they have said no.
- Moving Noria over: the 207 existing leads import through the prepared files in
  `~/automate/job-hunt/clients/crm-import` (checked and rehearsed by its `check.py` and
  `rehearse/run`); after that the CRM is the record and `leads.js` retires.

Done when a workspace describes its ideal customer, the agent proposes real businesses with their
facts and sources, the queue shows the day's openers with working WhatsApp links, and a reply moves
the deal, with no spreadsheet involved.

### 16. Measure the load it takes, before adding capacity

Nothing about performance has been measured yet; every limit is a default. Production runs one worker
with `--concurrency 4` (0.5 CPU, 256 MB), two web containers (1 CPU, 512 MB each) and the framework's
pool of 10 database connections per process (`DB_MAX_CONNECTIONS`). Raise any of them only when a
measurement shows the need, never ahead of real load.

- A local load test, run on demand like the other heavy checks and never in GitHub Actions: a
  workspace seeded at realistic volume (tens of thousands of organizations, contacts, deals,
  activities and messages, several members with owner-only visibility), then a load tool against the
  lists with sorting and search, record pages, the board, the dashboard, reports and the API.
- Record latency at the 50th, 95th and 99th percentile, the error rate and database time per request,
  and check `EXPLAIN` on the slowest queries, including the restrictive visibility policies that run a
  subquery per row on quotes, quote lines, attachments and messages.
- The worker: queue a burst of slow jobs (AI calls against a faked slow provider, captures, webhooks)
  and check that chat replies and webhooks still go out promptly at concurrency 4, and how memory
  behaves with several large audio captures at once.
- The frontend: the main bundle is 554 kB; split it by page so phones load less on first visit.
- Write the results and the limits they justify here, and only then change worker concurrency, the
  connection pool (keep it above worker concurrency plus the scheduler) or container counts.

Done when there is a repeatable local command that produces those numbers, and every capacity setting
in `compose.yaml` traces back to one of them.

### 17. Finish the UI overhaul

- Phone and tablet layouts: check every list, record page and the board at narrow widths.
- Dashboard polish.
- Done: the deals list edits value and expected close in place through a single-field
  `PATCH /deals/{deal}`; a deal whose value comes from its products refuses a typed value.
- Done: every select is a searchable picker (one `PickerMenu` behind `Select`, `Combobox` and
  `InlineSelect`).
- Done: each form is a list of questions the workspace controls: labels, hints, required, order, the
  button text, and its own questions on contact, organization or deal custom fields, whose answers
  are filed onto those records and listed in the lead's note. Name and email are always asked.
- Done: the assistant drafts or reworks a form from a plain description (Settings, Forms, in the
  editor), reusing the workspace's fields and proposing at most three new ones, which are created
  only when the form is saved. A `create_form` tool lets Ask and MCP clients build one, saved
  switched off for review. An eval case covers live drafts (`go test -tags evals`).
- Done: workspaces set a brand color and logo; the public web form, the public quote page and the
  partner portal wear them, with a small Powered by Noria CRM.
- The screens added in this round (templates, knowledge, reasons, currencies, quote approval,
  forecast prediction, the connector consent page) were checked at phone width.

Real features come before cosmetics: work that changes what the CRM can do, or proves that it
works, goes ahead of reshaping screens.

## Waiting on the Reach work

These can be built, but no merchant goes live on them until each workspace sends from its own
number and senders (see Later: the CRM and Reach).

- An inbound WhatsApp and SMS agent: answers from workspace knowledge, qualifies, books a meeting
  through Cal.com, and hands over to a person with a summary. Business hours, a handover keyword,
  a full transcript on the contact. Built on the agent runtime in the CRM, not Reach's AI replies;
  Reach only carries the messages.
- Broadcasts: one message to a list (saved view or tag) by email, WhatsApp template or SMS,
  honoring consent and quiet hours, with delivery, reply and unsubscribe counts.

## Parked

On the roadmap, out of the current build.

- Support cases (optional feature, off unless a workspace turns it on, like partners): inbound
  messages become cases with status, owner and an SLA, and AI drafts the reply from workspace
  knowledge.
- A notetaker bot that joins video calls: third-party bot services charge per hour. Uploaded
  recordings and voice notes (item 3) cover most of it.

## Later: the CRM and Reach

Decided 2026-12-04: keep one Reach account for now and build the roadmap above first. Every
workspace's SMS and WhatsApp leave from Noria's senders until this is done, so no merchant goes
live on SMS or WhatsApp before it. Email to contacts goes through each person's Gmail.

- The CRM talks to Reach on the merchant's behalf: it creates a Reach account per workspace,
  proxies sender ID requests (documents, payment, approval) from a Channels page in Settings, and
  provisions senders there. Merchants never sign up to Reach.
- Reach lets a customer bring their own AWS credentials and their verified identities to send
  through their own SES account, or verify a domain through Noria's SES account and send there.
- WhatsApp connects through Meta Embedded Signup, which needs Noria approved as a Tech Provider.
- A direct SES fallback for sign-in codes, so emailed sign-in survives a Reach outage.
- Pricing for all of it is open.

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
  every row, fills new derived columns (including deal base values and workspace quote counters),
  and compares existing row counts and money totals before deploying. Drop the `crm_go_test_*`
  databases so tests rebuild them.
- Evals: `OPENROUTER_API_KEY=... go test -tags evals ./tests/feature -run Eval -v`, with
  `EVAL_MODEL=<id>` to try one model. Run them after changing a prompt, a tool or the offered models.
- Sign in as `demo@noria.co.ke`. Local Reach delivers email to the Mailpit on port 8035, not 8025.
