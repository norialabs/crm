# Marketing Automations Plan

A product and engineering plan for turning Noria CRM's existing sales, messaging, workflow and AI
stack into a sellable **CRM + Marketing Automation** platform for SMEs, with a Nairobi property
management and marketing company as our first target ICP -- while keeping the entire core
industry-neutral and adaptable to any business.

## Design principle: generic primitives, industry data in the workspace

Per `AGENTS.md`, industry vocabulary never enters a table, enum, route or default. Every marketing
capability below is built from general CRM primitives:

- **Custom objects & custom fields** (`object_types`, `objects`, `custom_fields`) hold whatever a
  business markets or manages (properties, units, courses, vehicles, clinics, retainers).
- **Pipelines, stages, tags, saved views and templates** live in workspace data and can be generated
  on onboarding by the assistant ("Set up with the assistant").
- **Extensible `jsonb` fields** (`workspaces.settings`, `contacts.metadata`, `deals.metadata`,
  `messages.metadata`, `activities.metadata`, `form_submissions.payload`, `agents.config`) carry
  attribution (UTMs, campaign refs), provider metadata and feature configuration without schema churn.
- **Channel-agnostic messaging** (`CHANNELS.md`) lets every workspace send email, WhatsApp and SMS
  from its own verified domain, WhatsApp Business number and SMS sender ID, with Reach kept as a
  secondary/fallback path.

---

## What we already have (~70% of the foundation)

Noria CRM already ships most of the underlying infrastructure required for marketing automation:

| Capability | Already built in the CRM |
| --- | --- |
| **Audience data & segmentation** | Contacts, companies, deals, custom objects, custom fields, tags, saved views, 0-100 lead scoring |
| **Consent & compliance** | Append-only `contact_consents` ledger per channel, opt-out word detection, privacy export & erasure |
| **Lead capture** | Hosted & embeddable `/f/<token>` forms with custom questions, brand logo/color, bot honeypot, rate limiting, round-robin routing, AI fit checks, `form_submissions.payload` |
| **Automations** | 17 event triggers (`deal.*`, `contact.created`, `message.received`, `quote.accepted`, `call.missed`, etc.), condition rules, delayed execution, 13 actions (email/WhatsApp/SMS, sequence enroll, tag, stage, field, task, AI draft) |
| **Sequences** | Multi-step email/WhatsApp/SMS follow-ups with AI-written steps, stop-on-reply, and reply triage (OOO, opt-out, interest) |
| **Templates & tracking** | Shared/personal email, WhatsApp and SMS templates with merge fields, signed click-tracking redirects, HTML open pixels |
| **Booking & calendar** | Cal.com webhook integration + booking link insertion + Google Calendar sync |
| **AI & workspace knowledge** | RAG over uploaded PDFs/brochures/price lists/web pages (`knowledge_sources`), Ask, Capture, Hygiene, custom event/scheduled agents, WhatsApp/Telegram assistant |
| **Durable execution** | `go.laravel.com/workflow` tables and runner for multi-day sleeps, throttled fan-out batches and resumable waits |
| **Reporting** | Typed report builder + AI natural-language reports + pinned dashboard widgets |

---

## Core marketing capabilities to build

### 1. Attribution & lead funnel tracking (Phase 1 -- no channel blocker)

Give companies visibility into which ads, portals, listings and links actually produce deals and
revenue:

- **Automatic UTM & source capture on forms:** Capture `utm_source`, `utm_medium`, `utm_campaign`,
  `utm_content`, `utm_term`, `referrer` and `page_url` into `form_submissions.payload`, first-touch
  and last-touch fields in `contacts.metadata`, and propagate to newly opened `deals.metadata`.
- **Form-to-funnel controls:**
  - Auto-tag contacts on form submission (e.g. `inbound-ad`, `newsletter`, `landlord-lead`).
  - Optional **double opt-in** confirmation email/WhatsApp for newsletter/list signups.
  - Optional **auto-enroll in a sequence** or **redirect URL** after submission (e.g. redirect straight
    to a Cal.com booking page or brochure download).
- **Attribution reporting:** Add `source` / `campaign` grouping to `reports/` so a company can ask
  "Leads and won revenue by campaign this quarter" and pin it to the dashboard.

### 2. Marketing automation triggers, branching & date-based journeys (Phase 1)

Upgrade the existing `automations` and `sequences` engines from sales-only rules into full lifecycle
marketing journeys:

- **New event triggers:**
  - `form.submitted` (filterable by specific `form_id`)
  - `tag.added` / `tag.removed`
  - `message.clicked` / `message.opened` (trigger follow-up when a prospect clicks a brochure or
    booking link)
  - `quote.viewed` (nudge if viewed and still open after N hours)
  - `object.created` / `object.updated` (triggers on custom objects, e.g. a new listing goes live or
    a contract nears expiry)
- **Date-offset / scheduled triggers:**
  - Fire N days **before or after** any date field on a contact, deal or custom object (e.g. 60 days
    before a renewal/expiry date, 7 days after a deal is won, 90 days after a deal is lost, or
    contact inactive for 45 days).
  - Backed by a lightweight daily/hourly sweep + idempotency key so a record never fires twice for
    the same date cycle.
- **Goal-based exit & simple branching in sequences:**
  - Exit conditions beyond "replied": stop a sequence when a deal moves stage, a meeting is booked
    (Cal.com), a tag is added, or a link is clicked.
  - Fallback channel step: "If email not opened/replied in 48h -> send WhatsApp or SMS step."
- **Quiet hours & local sending windows:**
  - Workspace-level sending hours in `workspaces.settings` (e.g. 08:00-19:00 Africa/Nairobi,
    weekdays/Saturdays) honored by sequences, broadcasts and automated nudges.

### 3. Prebuilt automation recipes (Phase 1 -- fast time-to-value)

Instead of dropping customers into a blank automation builder, ship **1-click installable recipes**
(pure workspace data created on demand, editable like any automation/sequence):

1. **Instant lead response (<60 seconds):** Form submitted -> send branded WhatsApp/email
   acknowledgement with booking link + assign rep + create follow-up task if no reply in 2 hours.
2. **Missed-call text-back:** Inbound call missed -> instant WhatsApp/SMS with booking link +
   callback task (completes the existing `calls/` work).
3. **Meeting / appointment reminders & no-show recovery:** Cal.com or CRM meeting booked ->
   reminder 24h and 1h before via WhatsApp/SMS; if marked no-show -> auto-send reschedule link.
4. **Quote viewed nudge:** Quote viewed, not accepted after 48h -> polite WhatsApp/email check-in
   and rep alert.
5. **Lost-deal win-back:** 60 or 90 days after `deal.lost` (for timing/budget reasons) -> AI-drafted
   personal check-in (confirmable or automatic per workspace policy).
6. **Post-win onboarding, review & referral loop:** 7 days after `deal.won` -> check-in; 30 days ->
   ask for a Google review or referral.
7. **Upcoming renewal / expiry reminder:** 60 days and 30 days before a custom date field -> notify
   owner and message contact.

### 4. Per-workspace messaging channels (Phase 2 -- prerequisite to sell broadcasts & WhatsApp agents)

Follow `CHANNELS.md` so each customer workspace sends under its own identity:

1. **Amazon SES** (managed DKIM domain verification on Noria's SES account or BYO AWS SES) + SNS
   bounce/complaint webhooks writing directly to `contact_consents`.
2. **Meta WhatsApp Cloud API** (per-workspace WABA/phone number, template sync, media download,
   delivery/read receipts into `messages.metadata`).
3. **Direct SMS** (Africa's Talking for Kenya/East Africa + Twilio globally) with sender IDs and
   delivery reports.
4. **Reach** kept as a secondary/fallback transport.

### 5. Broadcasts & campaigns: Email, WhatsApp & SMS (Phase 3)

Built on durable workflows (`go.laravel.com/workflow`) and the existing consent/template/tracking
stack (expanding the summary in `NEXT.md`):

- **Audiences:** Target a Saved View, one or more Tags, a Custom Object segment, or all consented
  contacts. Show a **pre-send breakdown**: reachable vs. skipped (unsubscribed, hard-bounced,
  missing email/phone, missing consent).
- **Authoring:**
  - Email: clean block/Markdown composer rendered into a responsive HTML email wearing the
    workspace's brand color and logo, plain-text fallback, merge fields with fallbacks, test send,
    and AI drafting grounded in Workspace Knowledge.
  - WhatsApp: pick an approved Meta template, map merge fields to template parameters, preview.
  - SMS: character/segment counter, merge fields, opt-out footer.
- **Durable delivery:** Snapshot recipients at launch into `broadcast_recipients`; durable workflow
  sleeps until scheduled time / quiet hours, fans out in throttled chunks (`queue.NewBatch` +
  `run.WaitFor`), enforces per-recipient idempotency, supports mid-send cancel, and auto-pauses if
  bounce or complaint rates spike.
- **Compliance:** RFC 8058 one-click unsubscribe (`List-Unsubscribe` + branded unsubscribe page),
  WhatsApp `STOP` replies, and a web opt-out link in one-way SMS all write to `contact_consents`.
  Broadcasts, sequences and outreach respect that record.
- **Revenue attribution & CRM tie-in:** Track sent, delivered, read (WhatsApp), bounced, clicked
  (per link), replied (routed to Inbox), unsubscribed, plus **deals created and won** from
  recipients. Compact timeline entry on contacts (only replies enter the Inbox).

### 6. Inbound WhatsApp AI qualification agent (Phase 3 -- highest-ROI SME feature)

Turn a company's WhatsApp Business number into a 24/7 front desk tied directly to the CRM:

- **Knowledge-grounded answers:** Uses `search_knowledge` (uploaded brochures, FAQs, pricing sheets,
  availability docs) and live CRM lookup (`list_records` on custom objects) to answer questions
  accurately.
- **Structured qualification:** Captures key fields (stored into contact/deal custom fields via the
  existing typed `tools/`), scores fit, opens or updates a deal, and inserts a Cal.com booking link.
- **Safe handover:** Configured in `agents.config` (business hours, handover keywords like "agent" /
  "human" / "call me", max turns before escalation). Hands over to the assigned rep with a compact
  summary and full transcript on the contact timeline.
- **Approval & budget guardrails:** Reuses `ai_reservations`, workspace/agent monthly budgets, and
  audit logging (`record_events` + `agent_actions`).

### 7. Multi-channel lead webhooks & ad/portal capture (Phase 4)

Companies running marketing rarely capture leads only on one web form:

- **Inbound webhook / Zapier / Make endpoint** per workspace (`POST /hooks/leads/{token}`): maps any
  external JSON payload (Facebook/Instagram Lead Ads, Meta Click-to-WhatsApp, website forms,
  third-party portals) into a contact + optional deal + `form_submissions.payload` + triggers
  automations instantly.
- **Inbound email lead parser (AI-powered):** Forward listing portal enquiry emails (e.g.
  BuyRentKenya, Property24, Jumia/classifieds, or general `sales@` inbox) into the CRM; the Capture
  agent extracts contact details, enquiry item and budget, creates/links the deal, and triggers
  instant WhatsApp/email response.

---

## First ICP playbook: Nairobi property management & marketing company

This section shows how a property management and real-estate marketing firm in Nairobi runs its
entire acquisition, letting, sales and landlord-retention engine on Noria CRM **using zero
industry-specific code** -- only workspace setup, custom objects, custom fields, forms, knowledge,
automations, broadcasts and the WhatsApp agent.

### Why this ICP is a strong beachhead

1. **WhatsApp-first market:** Almost every tenant, buyer and landlord in Nairobi communicates on
   WhatsApp and phone calls, not just email. Competitors like HubSpot/Mailchimp are email-heavy and
   expensive in USD.
2. **Speed-to-lead wins deals:** A prospect enquiring on Instagram, Property24 or BuyRentKenya at
   8 PM who gets an instant WhatsApp reply with photos, availability and a viewing slot books with
   that agency instead of three others.
3. **High drop-off on viewings & follow-ups:** Agents forget to confirm viewings, follow up after
   viewings, re-engage cold buyers when a matching unit opens up, or start lease renewals 60 days
   out.
4. **Two sides to market to:**
   - **Demand side (tenants & buyers):** lead capture, instant WhatsApp qualification, viewing
     booking/reminders, post-viewing nurture, new-listing alerts.
   - **Supply side (landlords & developers):** landlord acquisition outreach, quarterly market
     updates/newsletters, valuation/management proposals (Quotes), investor broadcasts for off-plan
     projects.

### How the workspace is configured (100% workspace data)

| Generic CRM primitive | Configured for this ICP |
| --- | --- |
| **Custom Objects** | `Property` (estate/building, area, landlord contact, brochure link) and `Unit` (unit code, bedrooms, rent/price, status: vacant/occupied/reserved, available_on, linked Property) |
| **Pipelines** | 1. **Lettings** (Enquiry -> Qualified -> Viewing Booked -> Viewed -> Application -> Lease Signed)<br>2. **Property Sales** (Enquiry -> Qualified -> Site Visit -> Offer -> Deposit -> Closed)<br>3. **Landlord Onboarding** (Lead -> Valuation -> Proposal Sent -> Mandate Signed) |
| **Custom Fields (Contacts / Deals)** | `Preferred Area` (Kilimani, Westlands, Lavington, Runda, Karen, Kileleshwa, etc.), `Budget`, `Bedrooms`, `Move-in Date`, `Buyer vs Tenant`, `Lease End Date` |
| **Workspace Knowledge** | Uploaded PDF brochures, off-plan payment plans, service-charge FAQs, tenancy requirements, agency fee schedules |
| **Branded Forms (`/f/<token>`)** | "Book a Viewing", "List Your Property With Us", "Request Off-Plan Brochure" -- embedded on website and linked from Instagram/Facebook ads with UTM capture |
| **Partners (optional toggle)** | Turn `partners_enabled` ON if they work with external sub-agents / referral brokers and pay split commissions |

### Concrete marketing automations they run on day 1

1. **Portal & ad lead -> instant WhatsApp + viewing slot (<60s):**
   - Lead arrives via `/f/<token>`, Meta Lead Ad webhook, or forwarded Property24/BuyRentKenya
     enquiry email.
   - CRM captures UTM/portal source, creates Contact + Deal in `Lettings` or `Sales`, assigns
     round-robin to the area's agent, and sends an instant WhatsApp message with property details +
     the agent's Cal.com viewing link.
2. **24/7 WhatsApp qualification agent:**
   - Prospect clicks "Send WhatsApp Message" on an Instagram ad for a 2BR in Kilimani.
   - Inbound WhatsApp agent answers questions from uploaded brochures (rent, deposit, parking,
     pets, service charge), asks budget + move-in date, saves custom fields, creates the Deal,
     offers a viewing slot, and hands over to the human agent when ready.
3. **Viewing reminders & post-viewing follow-up:**
   - Meeting booked -> WhatsApp reminder 24h before (with Google Maps pin from template/metadata)
     and 2h before.
   - 24h after viewing -> automated check-in ("How did you find the unit? Ready to reserve or want to
     see 2 similar options?").
4. **Matched-unit / new-listing broadcasts:**
   - A 3BR unit in Westlands becomes vacant (or a new off-plan block launches).
   - Marketing manager filters a Saved View (`Tag = active-seeker`, `Preferred Area = Westlands`,
     `Bedrooms = 3`, `Budget >= 120,000`) and sends a targeted WhatsApp + Email broadcast with
     brochure link and 1-tap booking link. Clicks automatically score the contact and alert the
     owner.
5. **Landlord & investor newsletter (monthly/quarterly):**
   - Branded email broadcast to `Tag = landlord` or `Tag = investor` with Nairobi rental yield
     insights, occupancy updates, and new off-plan opportunities -- tracked for opens, clicks and
     attributed deals.
6. **Lease renewal & vacancy prevention (date-based automation):**
   - 60 days before `Lease End Date` -> WhatsApp/email check-in to tenant + task for property
     manager; if not renewing -> automatically alert leasing team and kick off re-marketing.
7. **Cold lead & past-client win-back:**
   - 60 days after a lost enquiry ("not ready yet") -> personalized AI check-in with current
     availability.
   - 30 days after lease signed / sale closed -> ask for a Google review and landlord/buyer
     referral.

### Scope boundary: Noria CRM vs. custom MVP

Do **not** build a custom property-management ERP/MVP first. Land on the ~80% that fits directly
inside Noria CRM with zero industry-specific code, and keep accounting/billing out of the CRM:

| Fits in Noria CRM (no custom code) | Out of CRM scope (separate product / future integration) |
| --- | --- |
| Lead capture (website forms, ads, listing portals, WhatsApp) | Monthly rent invoicing & M-Pesa paybill auto-reconciliation |
| 24/7 WhatsApp + email qualification (including diaspora timezones) | Service-charge accounting & utility meter billing |
| 4 pipelines: Lettings, Sales, Valuations, Landlord Onboarding | Automated landlord disbursement & monthly financial statements |
| Properties & Units catalog via Custom Objects + Custom Fields | Contractor work-order / maintenance ticketing & inspections |
| Quotes & proposals (valuation fees, management mandates, offers) | |
| Viewing scheduling (Cal.com), reminders & post-viewing follow-ups | |
| Matched-unit broadcasts, diaspora newsletters, lease-renewal nudges | |
| Co-broking / referral agent commissions (`partners_enabled`) | |

If a client later wants rent collection or landlord statements, integrate with NoriaBooks /
BillGrid / Noria Pay rather than putting accounting ledgers into the CRM.

### Reference prospect & discovery playbook: Giroy Properties (`giroyproperties.com`)

**Snapshot (from public site):** Giroy Property Management Ltd (Nairobi, since 2009; Parklands
Road). Covers prime Nairobi areas (Westlands, Kilimani, Kileleshwa, Lavington, Karen, Runda,
Muthaiga, Kitisuru, Hurlingham, Upperhill) across four lines: **Property Sales**, **Property
Marketing & Lettings**, **Property Management** (strongly pitched to diaspora landlords), and
**Registered Valuation & Diaspora Advisory**. Their site explicitly positions **WhatsApp** as
their fastest response channel alongside `info@giroyproperties.com`.

**Best approach when re-engaging the MD:**

1. **Keep the MD as the sponsor, not the day-to-day discovery contact.** MDs care about faster
   unit occupancy, fewer lost diaspora/WhatsApp leads, and visibility into their agents' pipelines --
   not tool setup details.
2. **Ask the MD for a 20-minute intro to their Marketing / Lettings Lead** so you can understand
   how enquiries move today before showing a tailored demo (never pitch blindly before discovery).
3. **Discovery questions for the Marketing / Lettings Lead (keep it to 6 sharp questions):**
   - Where do most enquiries come from today (WhatsApp, website, Instagram/Facebook, Property24,
     BuyRentKenya, walk-ins/calls), and where are they logged?
   - What happens when a diaspora buyer or tenant messages on WhatsApp at 9 PM or on a weekend?
   - When a new unit becomes vacant or an off-plan project launches, how do you notify past
     enquiries who wanted that area and budget?
   - How do agents track viewings, valuation quotes, and follow-ups today (WhatsApp chats, Excel,
     or a CRM)?
   - How do you stay in touch with landlords and diaspora investors (newsletters, market updates,
     lease renewal reminders)?
   - What tool (if any) do you already use for rent collection and landlord statements? *(Tells you
     whether they already have accounting covered and only need the front-office CRM + marketing
     engine.)*
4. **Follow up with a live, Giroy-configured Noria CRM demo** (their 4 pipelines, Properties/Units
   custom objects, sample brochures loaded into Workspace Knowledge, and a live WhatsApp/form-to-
   viewing flow) and present the 2-3 concrete leaks it plugs to both the Marketing Lead and the MD.

### Proof of adaptability: same engine, other ICPs (zero code changes)

| Business type | Custom Objects | Primary Channels | Top Automations Used |
| --- | --- | --- | --- |
| **Property management & marketing (ICP #1)** | Properties, Units | WhatsApp + Email + SMS | Instant ad/portal response, WhatsApp qualifier, viewing reminders, matched-unit broadcasts, lease renewal nudges |
| **B2B agency / consultancy** | Projects, Retainers | Email + WhatsApp | Lead magnet form -> nurture sequence, quote-viewed nudge, lost-deal win-back, quarterly client newsletter |
| **Private clinic / dental / wellness** | Treatments, Packages | WhatsApp + SMS | Missed-call text-back, appointment reminders, 6-month recall/checkup date trigger, review request |
| **Training institute / school** | Courses, Cohorts | WhatsApp + Email + SMS | Brochure form -> drip sequence, cohort-start countdown broadcast, fee quote follow-up, alumni referral loop |
| **B2B distributor / supplier** | Catalog / Accounts | WhatsApp + Email | Restock/reorder date trigger, new-stock price list broadcast, dormant-account win-back |

---

## Schema additions needed (minimal, relational + `jsonb`)

Following `AGENTS.md` (relational for entities, references, money and lifecycle state; `jsonb` for
variable payloads/specs):

- `broadcasts` (soft-delete): `id`, `workspace_id`, `name`, `channel`, `subject`, `body`,
  `template_name`, `audience_spec jsonb` (saved view / tags / filters), `status`
  (`draft|scheduled|sending|paused|sent|cancelled`), `scheduled_at`, `started_at`, `finished_at`,
  `workflow_run_id`, `creator_id`, `stats jsonb` (cached summary counts), timestamps.
- `broadcast_recipients` (composed): `id`, `workspace_id`, `broadcast_id`, `contact_id`,
  `message_id`, `address`, `status` (`queued|sent|delivered|bounced|failed|skipped`),
  `skip_reason`, `sent_at`, `opened_at`, `clicked_at`, `replied_at`, `unsubscribed_at`.
- `automation_triggers` / extension on `automations`: optional `schedule_field` +
  `schedule_offset_days` (for date-based triggers) and `config jsonb` for trigger-specific filters
  (e.g. specific `form_id` or `tag_id`).
- `lead_webhooks` (soft-delete): `id`, `workspace_id`, `name`, `token`, `mapping jsonb`,
  `default_owner_id`, `pipeline_stage_id`, `auto_tag_id`, `active`.

No new tables are needed for attribution, quiet hours, or inbound agent configuration -- those live
directly in the `jsonb` columns already added (`form_submissions.payload`, `contacts.metadata`,
`deals.metadata`, `workspaces.settings`, `agents.config`, `messages.metadata`).

---

## Recommended delivery sequence

| Phase | Scope | Unlocks |
| --- | --- | --- |
| **Phase 1: Funnel & Journey Upgrades** | UTM/source capture on forms, form auto-tag/redirect/auto-enroll, new automation triggers (`form.submitted`, `tag.added`, `message.clicked`, `quote.viewed`, date-offset), sequence goal-exits, workspace quiet hours, 1-click recipe installer, attribution reports | Immediately demoable & usable for the Nairobi property ICP via Gmail + Reach/booking links |
| **Phase 2: Per-Workspace Channels** | Implement `CHANNELS.md` (Amazon SES domain verification + SNS bounces, Meta WhatsApp Cloud API, Africa's Talking / Twilio SMS) | Unblocks multi-tenant sending so every customer uses their own domain, WhatsApp number and SMS sender ID |
| **Phase 3: Broadcasts & Inbound WhatsApp Agent** | Durable-workflow Email/WhatsApp/SMS broadcasts with revenue attribution + 24/7 Knowledge-grounded WhatsApp qualification & booking agent | Full sellable "CRM + Marketing Automation" product |
| **Phase 4: Portal & Ad Lead Capture** | Generic inbound lead webhook (`POST /hooks/leads/{token}` for Meta/Zapier/Make) + AI email enquiry parser for property portals and forwarded leads | Zero manual lead entry from ads and listing portals |

---

## Commercial packaging (aligned with `PRICING.md`)

All plans are workspace-based in **KES (VAT-exclusive)** (2 months free on annual billing -- pay for 10 months; no free tier; 14-day trial capped at KES 200 in AI spend). See `PRICING.md` for the full plan matrix, limits, and module entitlements.

1. **Micro (KES 4,500/mo):** Entry WhatsApp AI tier for small teams (3 users, 1 WABA number, KB, built-in agents, reports, quotes, forms).
2. **Growth (KES 11,500/mo) -- primary fit for ICP #1:** Adds automations, multi-step sequences, custom objects (Properties & Units), forecast & quotas, multi-currency & quote approvals, outreach, teams/RLS, custom agents, and broadcasts (as rolled out).
3. **Scale (KES 27,500/mo):** Adds Partners & Commission portal (for external sub-agents/referral brokers), REST API, webhooks, and OAuth 2.1 MCP connector.
4. **Full SME Rollout add-on (KES 20,000 - 35,000 one-time):** Configure custom objects (Properties & Units), pipelines, forms, knowledge brochures, and 5 core recipes in one session -- then turn that exact setup into a reusable onboarding blueprint for the next client.
