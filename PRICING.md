# Noria CRM Pricing (KES)

Official pricing specification. Last updated 2026-12-29.

Plans, module and resource entitlements, KES AI budgets, the trial/grace/suspension lifecycle, Settings -> Billing, and `/platform` subscription management are implemented in code. Self-serve M-Pesa STK Push / card checkout webhooks and automated eTIMS receipts wait on Noria Pay API keys (tracked in Section 7 and `NEXT.md`).

## 1. Pricing Principles and Positioning

- **Workspace-based KES pricing:** Kenyan solopreneurs, micro-enterprises, and SMEs resist USD per-seat pricing because adding staff penalizes growth and FX swings complicate renewals. Plans are priced per workspace in Kenyan Shillings (KES) with generous included seats.
- **Tax:** All prices are in KES and are **VAT-exclusive**.
- **No free tier:** Replaced by a **14-day self-serve trial** hard-capped at **KES 200** in AI spend.
- **Billing options:** Monthly billing via **M-Pesa STK Push** or card, or **annual prepay with 2 months free (pay for 10 months)**.
- **BYO channels and AI:** Workspaces bring their own Meta WhatsApp Business Account (WABA), so Meta bills them directly. Customer-initiated 24-hour service window replies are not billed by Meta. Any workspace on any tier can connect its own OpenRouter, Anthropic, or OpenAI key for unlimited AI usage at KES 0 markup.
- **Unit economics and margin target:**
  - Competitor anchors (approximate): WhatsApp-only tools (WATI, Respond.io, Interakt) cost KES 6,500 - 26,000/mo without a full CRM, quotes, or RAG knowledge base. Global CRMs (HubSpot, Zoho Pro with add-ons) cost KES 15,000 - 100,000+/mo with no native M-Pesa or eTIMS workflow. A junior front-desk or sales rep in Nairobi costs KES 25,000 - 45,000/mo (business hours only).
  - With fast OpenRouter models (such as DeepSeek Flash, Gemini Flash, and Claude Haiku), ~1,000 AI replies cost roughly KES 200 - 700 depending on prompt and knowledge base size.
  - Built-in monthly AI spend caps stay at or below ~16% of gross revenue on every tier (10% Solo, 13.3% Micro, 15.7% Growth, 16.4% Scale), supporting a **75% - 85% gross margin** target on base subscriptions.
  - Existing `ai_budget_minor`, `ai_usage`, and `ai_reservations` tracking in the CRM already enforces hard monthly spend caps per workspace and per agent.

## 2. Official Plan Matrix

Annual prepay gives **2 months free (pay for 10 months)**; extra seats on annual billing follow the same 10-month rule.

| Plan | Monthly (KES) | Annual (KES/mo eff.) | Annual Total (KES/yr) | Included Seats | Extra Seat (KES/mo) | Meta WhatsApp Numbers | Included AI Spend / mo* | KB Sources | Pipelines | Lead Forms |
| --- | ---: | ---: | ---: | --- | ---: | --- | --- | --- | --- | --- |
| **Solo** | 1,500 | 1,250 | 15,000 | 1 user (fixed) | Not available | 0 (click-to-chat only) | KES 150 (~250 actions) | 5 | 1 | 1 |
| **Micro** | 4,500 | 3,750 | 45,000 | 3 users | +1,200 | 1 WABA number | KES 600 (~1,000 replies) | 25 | 3 | 5 |
| **Growth** | 11,500 | 9,583 | 115,000 | 10 users | +1,000 | 3 WABA numbers | KES 1,800 (~3,500 replies) | 100 | Unlimited | Unlimited |
| **Scale** | 27,500 | 22,917 | 275,000 | 25 users | +800 | 10 WABA numbers | KES 4,500 (~10,000 replies) | 500 | Unlimited | Unlimited |
| **Enterprise** | From 65,000 | Custom | Custom | Custom | Custom | Custom | Custom | Unlimited | Unlimited | Unlimited |

*\*Workspaces may bring their own OpenRouter, Anthropic, or OpenAI key on any plan for unlimited AI usage at KES 0 markup. Built-in allowances are enforced via `ai_budget_minor` with `ai_budget_currency` set to `KES`.*

## 3. Plan Details and Module Entitlements

### Module and Capability Matrix

Module keys match `models.Modules` in `models/workspace.go` 1:1.

| Module / Capability | Key | Solo | Micro | Growth | Scale | Enterprise |
| --- | --- | :---: | :---: | :---: | :---: | :---: |
| Deals and pipelines | `deals` | 1 | 3 | Unlimited | Unlimited | Unlimited |
| Companies | `companies` | Yes | Yes | Yes | Yes | Yes |
| Products and catalog | `products` | Yes | Yes | Yes | Yes | Yes |
| Quotes and PDFs | `quotes` | Yes | Yes | Yes | Yes | Yes |
| Tasks | `tasks` | Yes | Yes | Yes | Yes | Yes |
| Email (Gmail sync & tracking) | `email` | Yes | Yes | Yes | Yes | Yes |
| Lead forms | `forms` | 1 | 5 | Unlimited | Unlimited | Unlimited |
| Knowledge base | `knowledge` | 5 sources | 25 sources | 100 sources | 500 sources | Unlimited |
| WhatsApp Cloud API & responder | `whatsapp` | - | 1 number | 3 numbers | 10 numbers | Custom |
| Direct SMS | `sms` | - | Yes | Yes | Yes | Yes |
| AI agents & Suggestions | `agents` | - | Built-in | + Custom | + Custom | + Custom |
| Reports & dashboard pins | `reports` | - | Yes | Yes | Yes | Yes |
| Automations and sequences | `automations` | - | - | Yes | Yes | Yes |
| Custom records (objects) | `records` | - | - | Yes | Yes | Yes |
| Forecast & quotas | `forecast` | - | - | Yes | Yes | Yes |
| Outreach and discovery | `outreach` | - | - | Yes | Yes | Yes |
| Partners and commission | `partners` | - | - | - | Yes | Yes |
| Teams & record visibility (RLS) | - | - | - | Yes | Yes | Yes |
| Multi-currency & quote approvals | - | - | - | Yes | Yes | Yes |
| WhatsApp Campaigns & Broadcasts* | - | - | - | Yes | Yes | Yes |
| REST API (`/api/v1`) & Webhooks | - | - | - | - | Yes | Yes |
| OAuth 2.1 MCP connector | - | - | - | - | Yes | Yes |

*\*Included as rolled out per `NEXT.md`.*

### Solo - KES 1,500/mo (KES 15,000/yr annual)

For solopreneurs, freelancers, consultants, and solo brokers who need pipeline, quotes, and email without Meta WABA setup.

- **Modules enabled:** `deals`, `companies`, `products`, `quotes`, `tasks`, `email`, `forms`, `knowledge`.
- **Included limits:** 1 user (fixed; upgrade to Micro to add staff), 1 pipeline, 1 lead capture form, 5 knowledge base sources, KES 150/mo AI spend (~250 actions), 0 WABA numbers.
- **Included features:**
  - Contacts and Companies, 1 Pipeline (Deals board and list), Tasks, Offline quick capture.
  - Product catalog, branded Quotes and PDFs (public accept page and signature; M-Pesa pay-on-quote once live).
  - Gmail two-way sync, Google Calendar and Cal.com booking links, email templates with click tracking.
  - 1 hosted or embedded Lead Capture Form.
  - Click-to-WhatsApp and click-to-SMS links (no Meta Cloud API required).
  - AI Assistant (Ask, Summarize, Draft, Voice notes, Setup) within KES 150/mo cap or BYO key.
  - CSV import/export, 5 Knowledge Base sources, custom branding (logo and brand color).

### Micro - KES 4,500/mo (KES 45,000/yr annual)

For micro-enterprises, clinics, salons, shops, and small service teams ready for a 24/7 WhatsApp front desk.

- **Everything in Solo, plus modules:** `whatsapp`, `sms`, `agents`, `reports`.
- **Included limits:** 3 users (+KES 1,200/extra user), up to 3 pipelines, 5 lead capture forms, 25 knowledge base sources, 1 Meta WhatsApp Cloud API number, KES 600/mo AI spend (~1,000 replies).
- **Included features:**
  - 1 Meta WhatsApp Cloud API number (workspace-owned WABA) and two-way Split Conversations inbox.
  - 24/7 Inbound WhatsApp AI Responder (KB-grounded answers, catalog lookup, Cal.com booking, lead qualification, interactive buttons and lists, handoff alerts, AI pause/resume, dry-run test simulator).
  - Direct Noria SMS (with delivery receipts), plus WhatsApp and SMS templates.
  - Personal WhatsApp and Telegram assistant linking.
  - Built-in AI agents: Morning Brief, Meeting Prep, Capture (from messages and calls), and Hygiene.
  - Lead and contact scoring (0 - 100), Saved Reports, and Dashboard pins.

### Growth - KES 11,500/mo (KES 115,000/yr annual)

For SMEs, B2B sales teams, agencies, and property management firms running multi-channel pipelines and follow-up workflows.

- **Everything in Micro, plus modules:** `automations`, `records`, `forecast`, `outreach`.
- **Included limits:** 10 users (+KES 1,000/extra user), 3 Meta WhatsApp Cloud API numbers, 100 knowledge base sources, unlimited pipelines and lead capture forms, KES 1,800/mo AI spend (~3,500 replies).
- **Included features:**
  - Automations and multi-step follow-up Sequences (email, WhatsApp, and SMS, AI-drafted steps, reply triage, opt-out handling).
  - Custom Objects and Custom Fields (such as Properties/Units, Projects, Vehicles, or Courses).
  - Forecast and Quotas (with predicted close probability), multi-currency deals, quote discount approvals, and AI Win/Loss reviews.
  - Prospecting and Outreach (OpenStreetMap and Google Places discovery, website checks, scheduled searches).
  - Teams and record visibility (owner, team, or workspace RLS).
  - Custom AI Agents (scheduled and event-driven).
  - WhatsApp Campaigns and Broadcasts (email, WhatsApp, and SMS, as rolled out).

### Scale - KES 27,500/mo (KES 275,000/yr annual)

For distributors, resellers, developers, and multi-branch SMEs needing partner channels and programmatic integrations.

- **Everything in Growth, plus module:** `partners` (plus developer and integration access).
- **Included limits:** 25 users (+KES 800/extra user), 10 Meta WhatsApp Cloud API numbers, 500 knowledge base sources, unlimited pipelines and lead capture forms, KES 4,500/mo AI spend (~10,000 replies).
- **Included features:**
  - Partners and Commission portal (`/p/{slug}`), deal registrations, commission approvals, and statements.
  - REST API (`/api/v1`) and signed Webhooks.
  - OAuth 2.1 MCP Connector (connect workspace directly to Claude and ChatGPT).
  - Priority support.

### Enterprise - From KES 65,000/mo (Custom annual)

For corporates, SACCOs, hospitals, and franchises.

- Everything in Scale with custom seats, WhatsApp numbers, AI budget, and unlimited knowledge base sources.
- Custom data retention policies and SLAs.
- Dedicated onboarding and custom eTIMS / NoriaBooks / ERP integration support.

## 4. Add-Ons, Top-Ups, and Pass-Through Fees

| Item | Price (KES) | Terms and Notes |
| --- | --- | --- |
| **Extra Users** | Micro: +1,200/mo; Growth: +1,000/mo; Scale: +800/mo | Solo is fixed at 1 user; upgrade to Micro to add staff |
| **AI Credit Top-Up** | 1,000 per +KES 750 raw provider token credit | ~1,200 - 1,500 fast-model replies; paid via M-Pesa STK Push; valid within the active billing year; unnecessary when using a BYO AI key |
| **Self-Serve Setup** | 0 | Guided AI setup; self-serve Meta Embedded Signup once live |
| **Quick WhatsApp Setup** (optional, Micro) | 5,000 (one-time) | Connect 1 Meta WABA, upload up to 10 KB docs, tune and test the responder (waived once Meta Embedded Signup is live) |
| **Full SME Rollout** (optional, Growth / Scale) | 20,000 - 35,000 (one-time) | Custom objects, pipelines, CSV migration, forms, playbooks, and team training |
| **SMS and Email Credits** | Pass-through (from KES 100 steps) | Workspace-funded bundles aligned with NoriaSMS / NoriaMail |
| **Dedicated SMS Sender ID Registration** | 7,500 first network + 7,000 per extra network (one-time) | Pass-through fee matching NoriaSMS sender ID registration |

## 5. Billing, Trial, Tax, and Lifecycle Policy

- **Trial:** 14-day self-serve trial with **no free tier**, hard-capped at **KES 200** in AI spend. Workspaces convert to a paid plan via M-Pesa STK Push or card, or move to suspended until paid.
- **Subscription lifecycle:**
  1. `trial` (14 days, KES 200 AI cap)
  2. `active` (paid monthly or annual)
  3. `grace` (5 days past due with in-app and email alerts)
  4. `suspended` (reuses `workspaces.suspended_at`; workspace data is retained and access resumes automatically upon payment)
- **Upgrades and downgrades:**
  - Upgrades apply immediately and are prorated for the remainder of the billing cycle.
  - Downgrades apply at the next billing cycle with zero data deletion (matching `models.Modules` toggle behavior). Any excess seats, WhatsApp numbers, or modules above the new plan's limits are gated until brought back within plan limits.
- **AI metering and display:**
  - Built-in spend caps are enforced through `ai_budget_minor` with `ai_budget_currency = 'KES'` (replacing the current USD default when billing ships).
  - Settings displays remaining allowance in plain KES credit alongside approximate replies remaining.
- **Invoices and receipts:**
  - Receipts are issued via Noria Pay / NoriaBooks / BillGrid once connected.

## 6. Land-and-Expand Motion

Workspaces upgrade in place by toggling modules and raising limits with zero data migration:

1. **Solo (KES 1,500/mo):** Capture solopreneurs with pipeline, branded quotes, Gmail sync, and a lead form -- zero Meta WABA friction.
2. **Micro (KES 4,500/mo):** Expand when they add staff or want a 24/7 WhatsApp AI receptionist, direct SMS, built-in agents, and reports.
3. **Growth (KES 11,500/mo):** Expand when they need automations, sequences, custom objects, forecasting, outreach, multi-currency/approvals, teams, or broadcasts.
4. **Scale (KES 27,500/mo):** Expand when they add partner/commission portals, REST API integrations, webhooks, or Claude/ChatGPT MCP connectors.
5. **Enterprise (from KES 65,000/mo):** Tailor seats, SLAs, retention, and ERP/eTIMS integrations.

## 7. Entitlement and Billing Implementation Status

### Implemented in code

- Plan catalog (`models.PlanCatalog`) matching this specification 1:1, with subscription state on `workspaces` (`plan`, `billing_cycle`, `subscription_status`, `trial_ends_at`, `current_period_ends_at`, `grace_ends_at`, `extra_seats`, `ai_topup_minor`, `ai_topup_expires_at`, `pending_plan`, `pending_billing_cycle`) and append-only `billing_events` ledger with forced RLS.
- 17 toggleable workspace modules (`models.Modules` and `tenancy.RequireFeature`) intersected with the workspace's plan, hiding UI and gating routes with zero data deletion.
- Hard monthly AI spend caps in **KES** (`ai_budget_currency = 'KES'` default, `ai_budget_minor`, `ai_usage`, `ai_reservations`) enforcing trial (KES 200), plan, and top-up allowances while failing closed when prices cannot be read and bypassing plan caps for encrypted BYO AI keys (OpenRouter, Anthropic, OpenAI).
- Full entitlement enforcement on member invitations/acceptances, extra seats, Meta WhatsApp Cloud API numbers, pipelines, lead forms, KB sources, module toggles, custom AI agents, teams/record visibility, multi-currency rates, quote discount approvals, WhatsApp campaigns, REST API (`/api/v1`), webhooks, and OAuth 2.1 MCP connections.
- Hourly `billing:enforce` scheduler job handling `trial` -> `grace` (5 days) -> `suspended` (reusing `workspaces.suspended_at`) transitions.
- Signup and new-workspace plan picker, **Settings -> Billing** dashboard, trial/grace header banners, and `/platform/workspaces` subscription and AI top-up management.

### Remaining (waits on Noria Pay API keys)

- Noria Pay integration for self-serve M-Pesa STK Push and card checkouts, self-serve AI credit top-up payments, idempotent payment webhooks, invoices, and eTIMS receipt issuance.
