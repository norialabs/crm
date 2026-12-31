# What comes next

The working list for Noria CRM. Read it at the start of a session, take items from the top, and
update it in the same commit that finishes or changes an item. Rules for how to build live in
`AGENTS.md`; this file only says what to build.

Last updated 2026-12-31.

## Current build

The six feature workstreams are implemented; inbound calls wait for a phone provider (item 14). The
remaining rollout checks are real Google Places and OpenRouter requests, live native messaging and linking, and
real Claude and ChatGPT connector sign-in. Queue Noria's imported opener tasks in production
before retiring the existing script. Live integration checks (item 1) run as access becomes
available.

Next independent build is the remaining phone and tablet layouts and dashboard work (item 16).
Quote payments depend on access to Noria Pay (item 12). Merchant SMS and WhatsApp rollout depends on verified workspace senders and live provider checks.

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

- Deals, pipelines, companies, contacts, partners and commission, products, tasks.
- Record tools: custom fields, tags, saved views, bulk edit, search, files, audit history, duplicate
  merge.
- Search by meaning: when AI is on, `search:embed` indexes companies, contacts, deals, partners,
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
- Workspace modules: each workspace selects only the modules it needs from the catalog in
  `models.Modules` (during workspace creation and in Settings, Workspace), with dependency tracking
  (for example, quotes and forecast require deals), route gating (`tenancy.RequireFeature`), sidebar
  filtering and zero data deletion when a module is turned off.
- Messages: Gmail sync and sending, direct Noria SMS with delivery receipts, direct two-way
  Meta WhatsApp with per-number conversation threads (`whatsapp_threads`), a split Conversations
  inbox with AI pause/resume and 24-hour window enforcement, and an inbound WhatsApp AI responder
  (`agents.WhatsAppReplyJob`, Settings, Agents) with knowledge/catalog/booking tools, interactive
  buttons/lists, lead qualification, company/deal linking, handoff alerts and a dry-run test chat
  simulator. Legacy Reach sender and reply support is available.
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
- REST API under `/api/v1`: deals and their products, companies, contacts, partners, products,
  activities, quotes and their lines (draft, send, revise), commissions, messages, tags and restore.
  The MCP tools cover the same ground.
- MCP server at `/mcp`, partner portal at `/p/{slug}`, privacy (consent, export, erasure, retention),
  offline quick capture.
- The current workspace lives on `users.current_workspace_id`; URLs carry no workspace.
- Deleted deals, companies, contacts, partners, tasks, teams, automations and sequences are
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
- Lists: deals, contacts, companies, partners, products, commissions, tasks (Table view) and the
  inbox search every word typed across the columns a person expects, sort on the server, page at 10,
  25, 50 or 100, and keep all of it in the address. Deals, contacts and companies choose their
  columns (remembered per device) and change stage and owner in place. Every row, card and list item
  ends in the same actions menu, destructive actions confirmed.
- Every route in `routes/web.go` is called by a feature test, and every page renders in
  `TestEveryScreenRendersForAFreshWorkspace`.
- Public status page on `/up` and `/status` (HTML and JSON) with persistent 1-minute samples
  (`status_samples`), 30-day retention, 1h default minute resolution, and `1h`/`24h`/`7d`/`30d`
  range switcher.

## Roadmap details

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
| Noria SMS and Meta WhatsApp | Verified senders and callbacks in `CHANNELS.md` | Send from a contact, confirm delivery receipts, and confirm a WhatsApp reply arrives in the inbox | Test provider accounts |
| WhatsApp alerts | A Meta template with three body parameters (workspace and title, details, link), `WHATSAPP_ALERT_TEMPLATE` | Enable test text alerts and trigger a notification | Approved Meta test template |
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

Custom agents can run on workspace events as well as schedules. Their record-change and message
approval modes are set independently: suggest in the report, ask for approval, or apply within
workspace permissions. Hygiene also surfaces invalid phone numbers and recent email bounces. The
live evals still need an OpenRouter key.

### 3. Capture without typing

Done: the Capture agent (Settings, Agents) reads every new email, WhatsApp, SMS, synced meeting and
note a person logs, skipping what the AI or automations made, spam, automated senders and anything
under 20 characters, and proposes the contacts, companies, deals, tasks and updates it implies
through the same tools, never ones that reach customers. Proposals wait on Suggestions (with a count
in the sidebar) and on the record they concern. A call recording attached to a record is transcribed
by the cheapest offered model that takes audio (Gemini 3.7, 3.8 or 4.x), summarized and saved as a
call; quick capture records voice notes the same way when online. Record pages show who in the
workspace knows the person, company or deal best, from six months of messages and activity.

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

Configure the direct Meta and Telegram assistant callbacks as described in `CHANNELS.md`. The
assistant downloads audio from the selected provider and transcribes it in the linked person's
workspace. The live webhook and voice-note round trip remain to be checked.

### 6. Custom objects

Done: Settings, Records lets a manager define the workspace's own kinds of records (one and several
names), each with its own custom fields. Each kind gets a list in the sidebar under Records, search,
a record page with owner, links to a company, contact or deal, notes, custom fields, tags,
files and history, deletion with Undo and Settings, Deleted, and the `list_records`,
`create_record` and `update_record` tools for Ask, agents and MCP (field values by label). The
schema keeps kinds as workspace data: `object_types`, `objects`, and `object_id` beside the other
record parents. Custom records have a timeline and activity composer, and support the normal
review-and-undo import flow with custom field values. The REST API exposes record types, record CRUD
and restoration, and activities filtered by custom record.

### 7. Reports you ask for, and a report builder

Done: Reports (sidebar, Sales) builds a report from a typed spec (`reports/`): deals, contacts,
companies, activities or messages; counted, totalled, averaged, weighted or as a win rate; split
by stage, pipeline, person, status, month, week, company and more; over a period and date, as
bars, columns, one figure or a table. Totals come from one ungrouped query, so they cover every
group, and a capped chart says so and keeps the latest periods. Queries come only from whitelisted pieces and run as the
viewer, so visibility rules hold. With AI on, a question becomes the spec. Reports save, share with
the workspace on request, and pin to the person's own dashboard; Ask and agents use `run_report`.

### 8. Lead capture and routing

Done: Settings, Forms makes lead forms with a hosted page (`/f/<token>`) and an iframe embed. A
submission matches or creates the contact (by email, or by phone when no email was typed) and the
company, optionally opens a deal in a chosen stage, logs the message, page and any phone it did
not store as a note, records email consent for the typed address only when ticked, and goes to one person or round-robin across a team or everyone, who is notified. Bots are
caught by a hidden field and submissions are rate limited per visitor. With AI on, each lead is
judged against the workspace's own description of a good customer (same page) and the fit lands on
the contact's timeline. Phones that are not international numbers stay in the note as typed.

### 9. Lead and contact scoring

Done: contacts and companies carry a free 0 to 100 score from replies this month, calls and
meetings, how recently someone was in touch, completeness, open deals and past wins, with the
reasons (`actions.ScoreRecords`, nightly at 04:00, and live on the record page; it never touches
history or `updated_at`). Lists show and sort by it and filter to 60 and up. "Judge fit" asks the
assistant how the record fits the workspace's description of a good customer.

### 10. Templates and email tracking

Done: Settings, Templates holds email, WhatsApp and SMS templates, shared or personal; the composer
inserts them and "Tailor what is in the box" asks the assistant to fit one to the recipient. Merge
fields (`{{first_name}}`, `{{last_name}}`, `{{full_name}}`, `{{company}}`, `{{deal}}`,
`{{my_name}}`, `{{workspace}}`) are filled for every message sent from a record. Email links are
rewritten to signed `/t/<workspace>/<token>/...` redirects that count clicks; the first click
lands on the contact's history and adds to the score. Mail the CRM sends itself as HTML carries an
open pixel (Gmail mail is plain text, so opens count only there); opens show as a weak signal.

### 11. Workspace knowledge

Done: Settings, Knowledge takes pasted text, a web page, or a file up to 50 MB: PDF, Word, Excel,
PowerPoint, OpenDocument, RTF, images, text, Markdown, CSV, HTML or JSON. A queued job reads it,
splits it into passages and embeds them beside records. PDF pages with text stay in order alongside
transcribed pages. Vision models receive only the scanned pages in each batch, up to 20 pages and
16 MiB per request. Ask and agents have a `search_knowledge` tool
and are told to name the document; drafts add the closest passages above a similarity floor. Without
the assistant, passages are still found by their words. Web sources refresh on demand or on a
schedule up to yearly and keep the last successful text when a refresh fails. Old .doc, .xls and
.ppt files are refused with an instruction to save them in the newer format.

AI providers: OpenRouter is the default; a workspace can switch to native Anthropic or OpenAI
(through `go.laravel.com/ai`, with OpenRouter as a custom `ai.TextProvider` and `ai.EmbeddingProvider`),
and can save its own key for any of the three. Direct providers have their
own model lists and standard token rates. OpenAI uses the Responses API for tools and files.
Validate a real Anthropic and OpenAI key once available, including a scanned PDF on each.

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
- Pay on the quote and post-win billing handoff (needs Noria Pay's API and keys, so it waits with item 1):
  - An accepted quote offers M-Pesa or card through Noria Pay; webhook confirmation records the payment reference and receipt in `quotes.metadata` and `deals.metadata`, automatically marks the deal won (firing `deal.won` automations such as `create_object` for a linked Contract/Lease/Project), and pushes the invoice to NoriaBooks or BillGrid for eTIMS (storing the external invoice ID and eTIMS receipt in `deals.metadata` / `quotes.metadata`). Integration, not billing in the CRM.
- Done, post-win handoff and document labels: `deal.won` (or any trigger) can run a `create_object` automation action to spawn a linked Custom Object carrying the deal, contact, company and owner; deals also offer a one-click "New record" / "Create linked record" dialog; and `attachments` accept an optional `label` (such as Contract or Payment receipt) cleared on contact erasure.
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
Settings, Access, where revoking it ends the refresh too. Unauthenticated MCP
calls answer with `WWW-Authenticate` pointing at the metadata.
Client-hosted metadata documents work alongside dynamic registration. Live Claude and ChatGPT
connector validation remains to be done against the public deployment.

### 14. Phone calls in, follow-up out

The provider-neutral logic is built in `calls/` and hidden until a provider is chosen: logging each
call once per provider call id, matching or creating the caller, `call.ended` and `call.missed` with
direction, outcome, minutes and whether the contact was new, a callback task routed to the chosen
member after the chosen delay, the approved WhatsApp template within local sending hours, and
transcription of recordings, split into parts for long calls.
Edits preserve the provider's exact call duration unless the duration is changed.

To finish: choose the provider (Joseph decides), add its signed webhook mapping to `calls.Call`,
add the call settings screen, and validate a missed call and a recording on a real number.

### 15. Prospecting: find, research and reach new customers

Outreach lists every due message for existing companies and queues the open tasks of any import,
keeping their due dates, on WhatsApp or SMS. It drafts messages, rechecks required website problems
before opening WhatsApp or SMS, logs sends, and schedules the follow-up and the close after the
workspace's own delays; losing the untouched outreach deal is a workspace choice. A pasted or
matching connected-channel reply stops the follow-up and can move the deal. The CRM can match
unlinked replies to the number used for outreach. Replies matching the workspace's opt-out list
suppress future outreach to the company, including after an earlier reply.

Google Places search in Outreach pages through every result, with an optional monthly request cap.
The OpenStreetMap directory search matches names and categories, keeps businesses without a website,
and stores results in Discovered with their source until someone adds or dismisses them. Scheduled
searches run every few days, can keep only businesses without a working website, and can add them
and queue a drafted opener for review. Draft jobs retry independently of discovery while the
company stays saved. Website checks are dated on the company and groupable in
reports. People can add a phone or email visible in the Internet Archive with its original source.

Validate paid Google Places requests once a key is available. Queue Noria's existing opener import
(135 tasks out of the original 207 leads), run a first real batch through Outreach, and retire
`leads.js` after reconciling it with the CRM. Places results stay on the review screen and are not
stored, as Google's terms require; stored prospects come from OpenStreetMap.

### 16. Finish the UI overhaul

- Done: phone and tablet layouts across lists, record pages (mobile `Overview | Timeline` tabs),
  Forecast, Tasks Week view, charts, Settings tabs (with active-tab scroll and Workspace section
  jump-links), and the Deals board (visible mobile breadcrumbs and view switchers, stage-jumper
  pills on narrow boards, stacked Forecast and Products tables, touch-friendly targets and
  interactive charts).
- Done: first-visit JS optimization by gating lazy overlays (`CommandPalette`, `AskDrawer`,
  `ScheduleNext`, `EditActivity`, `PhoneSend`) on demand (~98 KB deferred) and splitting `vendor`
  (`node_modules`) into its own long-term cached chunk in `vite.config.ts`.
- Done: Dashboard polish (fixed duplicate pinned reports inside the top readout grid, compacted the
  forecast strip, fixed narrow partner rows and truncation) plus smoother Kanban/stage/task
  interactions (instant optimistic moves and completions, unified `CloseDialog` across Board,
  List and DealShow, confirmations on destructive deletes, tabbed Outreach, forecast category in
  Deal summary, `New task` in all Tasks views, combobox ARIA on `CommandPalette`, and one-click
  example prompts in `AskDrawer`).
- Done: the deals list edits value and expected close in place through a single-field
  `PATCH /deals/{deal}`; a deal whose value comes from its products refuses a typed value.
- Done: every select is a searchable picker (one `PickerMenu` behind `Select`, `Combobox` and
  `InlineSelect`).
- Done: each form is a list of questions the workspace controls: labels, hints, required, order, the
  button text, and its own questions on contact, company or deal custom fields, whose answers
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

## Waiting on messaging rollout

See `MARKETING.md` for the full marketing automation plan, phased rollout, and adaptable ICP
playbook (starting with a Nairobi property management and marketing company).

These can be built, but no merchant goes live on them until each workspace sends from its own
number and senders (see Messaging channels).

- Inbound WhatsApp AI responder is built (knowledge base, catalog, booking links, lead qualification,
  handoff alerts, pause/resume, interactive replies, dry-run simulator). Live Meta webhook and
  end-to-end provider checks wait on messaging rollout. Before enabling multiple numbers, verify each
  sender's webhook delivery and replies. Conversations follow contact and deal visibility.
- Conversations has server-side Mine, Unassigned, Needs human, and Expiring queues. Reps can claim
  and transfer threads independently of deal ownership. Opening a chat does not clear the handoff.
  A successful manual reply clears it; a new inbound brings an AI-handed-off thread
  back into the queue. Unread state is per person. Conversations open at the latest messages and
  paginate backward with a stable cursor. Ask and MCP can read queues and conversation history
  without marking anything read.
- Native inbound captures Click-to-WhatsApp ad and post IDs on the source message. Deals created by
  the WhatsApp responder keep the source message and ad or post from the current 24-hour window.
  Reports group contacts by first recorded WhatsApp referral and count inquiries, qualified inquiries,
  inquiries with linked Cal.com bookings, wins and won revenue by source or inquiry period.
  A tracked Cal.com booking link identifies the source inquiry in the signed booking callback,
  counted separately from bookings inferred through the deal link.
- Workspace messaging settings can check each Meta sender, list its current template statuses,
  and show observed traffic. This is not a live round-trip test. The responder's optional booking
  keyword sends public Cal.com links without an AI call, or hands off if none are available.
  A qualification keyword can start an eight-step playbook with buttons, validated text, and
  attachments, branching to a later question, booking, handoff, or end. Active runs hold the
  original questions and transitions. Human takeover cancels an outstanding intake.
  The sender check reads current statuses from Meta and shows signed status, quality, and component events.
- WhatsApp campaigns are in Workspace, Messaging: choose a native sender, an approved template
  with optional numbered body variables, and all opted-in contacts, a tag, or a saved contact view.
  Preview and freeze the audience and rendered values, confirm to launch, and see delivery and
  replies. Managers can page through older campaigns to resume or cancel them. Launch requires
  an inbound message and a delivery receipt tied to the current Meta phone number ID.
  Historical messages without a recorded phone number ID cannot verify a sender. Sending runs
  in paced workflow batches during workspace business hours. Each recipient's phone and consent
  are rechecked. A rejected send
  pauses the campaign and can be retried; an uncertain send is never replayed automatically.
  Validate the full provider round trip before merchant rollout.
- WhatsApp Flows: add structured exchanges to two-way WhatsApp conversations.
- Broadcasts and newsletters: one feature for email newsletters, WhatsApp templates and SMS blasts,
  built on durable workflows (`go.laravel.com/workflow`) once workspaces send from their own verified
  SES domains and verified SMS and WhatsApp senders.
  - Audiences: target a saved view, tags, or all consented contacts, with a pre-send breakdown of
    reachable vs. skipped (unsubscribed, bounced, missing address, or missing consent). Existing
    `/f/<token>` lead forms double as signup forms (with optional double opt-in and auto-tagging).
  - Authoring: clean block/Markdown editor (headings, text, images, CTA button, divider) rendered
    into a responsive HTML email wearing the workspace's brand color and logo, with automatic
    plain-text fallback and a toggleable "View in browser" link; no drag-and-drop HTML builder.
    Reuses templates and merge fields (with fallbacks), supports test sends to team members, and
    lets the assistant draft from a brief or workspace knowledge (always human-confirmed).
  - Delivery: snapshots recipients at launch and fans out in throttled chunks via a durable workflow
    (`run.SleepUntil` for scheduling and workspace quiet hours, `queue.NewBatch` + `run.WaitFor`
    for chunked sending, idempotent per recipient, cancellable mid-send, and auto-paused if bounce
    or complaint rates spike).
  - Compliance and deliverability: RFC 8058 one-click unsubscribe (`List-Unsubscribe` headers plus
    a branded unsubscribe page) writing directly to `consents` so sequences and outreach honor it
    too; workspace footer address; automatic hard-bounce and complaint suppression from Reach
    webhooks.
  - Reporting and CRM tie-in: sent, delivered, bounced, clicked (per link), replied (matched in the
    inbox), unsubscribed, and weak-signal opens; filter or tag clickers, enroll them in a sequence,
    and attribute deals created or won from recipients. Compact timeline entries on contacts (only
    replies enter the inbox). Read/draft tools for Ask and MCP, never sending without confirmation.

## Parked

On the roadmap, out of the current build.

- Support cases (optional feature, off unless a workspace turns it on, like partners): inbound
  messages become cases with status, owner and an SLA, and AI drafts the reply from workspace
  knowledge.
- A notetaker bot that joins video calls: third-party bot services charge per hour. Uploaded
  recordings and voice notes (item 3) cover most of it.

## Messaging channels

See `CHANNELS.md` for provider setup, callback URLs and migration checks.

Direct transport is the code default. BillGrid's Noria SMS and Meta WhatsApp transport contracts
are implemented in Go alongside SES application mail and Telegram Bot API. Workspace owners can
configure native SMS and WhatsApp senders. Noria SMS delivery receipts and Meta messages, templates,
receipts, and attachments are covered by feature tests. Live delivery and callbacks still need
provider credentials and a test environment. The rollout covers one-way SMS with delivery receipts
and two-way WhatsApp. Reach is available for legacy senders and optional fallback.

Verify each workspace's sender before merchant rollout. Connected Gmail still handles contact mail.
The following Reach-managed options remain follow-up work for customers using Reach:

- The CRM talks to Reach on the merchant's behalf: it creates a Reach account per workspace,
  proxies sender ID requests (documents, payment, approval) from a Channels page in Settings, and
  provisions senders there. Merchants never sign up to Reach.
- Reach lets a customer bring their own AWS credentials and their verified identities to send
  through their own SES account, or verify a domain through Noria's SES account and send there.
- WhatsApp connects through Meta Embedded Signup, which needs Noria approved as a Tech Provider.
- Official workspace plans, entitlements, KES AI budgets, trial/grace/suspension lifecycle, Settings -> Billing, and `/platform` subscription management are implemented per `PRICING.md`; self-serve Noria Pay M-Pesa/card checkout webhooks and eTIMS receipts wait on Noria Pay keys.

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

- Laravel for Go is on v0.7.0. Offline capture uses the CSRF mismatch header to prompt for sign-in
  when its session token expires.
- `pnpm run verify` runs every check. Run `git config core.hooksPath .githooks` once per clone so it
  runs before each push. GitHub Actions runs the full Go, carry-over, typecheck, lint and build suite.
- Migrations build tables, columns, constraints and indexes with the Laravel schema builder and keep
  SQL for row-level security, partial indexes, triggers and functions. The framework's feature flag
  and workflow tables are created but not used yet.
- Never add a forward migration: edit the file that owns the table. Locally, `go run . migrate:fresh`
  then `go run . demo:seed` rebuilds; production is rebuilt with `./rebuild-db <tag>`, which is
  generic and driven by `carry_over()` in `create_schema_guards.go` (declare any table/column
  renames, transforms or drops there instead of editing `rebuild-db`). Release auto-deploys `main`
  when migrations did not change, and gates on `production-rebuild` when they did. Drop the
  `crm_go_test_*` databases so tests rebuild them.
- Evals: `OPENROUTER_API_KEY=... go test -tags evals ./tests/feature -run Eval -v`, with
  `EVAL_MODEL=<id>` to try one model. Run them after changing a prompt, a tool or the offered models.
- Sign in as `demo@noria.co.ke`. Local Reach delivers email to the Mailpit on port 8035, not 8025.
