# Tentative Pricing Options (Ksh)

Working draft for future consideration. Nothing here is enforced in code yet; numbers and limits should be validated against real AI token spend, Meta Cloud API onboarding costs, and early customer willingness to pay before publishing.

Last updated 2026-12-23.

## Positioning and Why Workspace-Based Pricing

Kenyan SMEs generally resist USD per-seat pricing because adding every sales or support rep penalizes growth and FX swings complicate renewals.

- **Competitor anchors (approximate):**
  - WhatsApp-only tools (WATI, Respond.io, Interakt): Ksh 6,500 - 26,000/mo without a full CRM, quotes, or RAG knowledge base.
  - Global CRMs (HubSpot, Zoho Pro with add-ons): Ksh 15,000 - 100,000+/mo with no native M-Pesa or eTIMS workflow.
  - One junior front-desk or sales rep in Nairobi: Ksh 25,000 - 45,000/mo (business hours only).
- **Unit economics baseline:**
  - Workspaces bring their own Meta WhatsApp Business Account (WABA), so Meta bills them directly. Customer-initiated 24-hour service window replies are not billed by Meta.
  - With fast OpenRouter models (e.g. DeepSeek Flash, Gemini Flash, Claude Haiku), ~1,000 AI replies cost roughly Ksh 200 - 700 depending on prompt/KB size.
  - Existing `ai_budget_minor` and `ai_usage` tracking in the CRM already allow hard monthly spend caps per workspace and per agent.
  - Target gross margin: 75% - 85% on base subscriptions.

## Tentative Plan Ladder

Maps cleanly onto the CRM's modular workspace feature selection (each workspace enables only the modules it needs).

| Plan | Suggested Modules / Focus | Monthly (Ksh) | Annual (Ksh/mo) | Included Limits | Key Features |
| --- | --- | ---: | ---: | --- | --- |
| **WhatsApp AI** | `whatsapp`, `knowledge`, `agents`, `deals`, `products` (clinics, salons, real estate, schools, shops) | 4,900 | 3,900 | 3 users, 1 WhatsApp number, up to 25 KB sources, ~1,000 AI replies/mo (unlimited with BYO AI key) | 24/7 WhatsApp AI responder and lead qualifier, knowledge base (files + web pages), lead pipeline, inbox with handoff alerts and AI pause/resume, product catalog, test chat simulator |
| **Growth CRM** | Core + sales & growth modules (SMEs, agencies, B2B teams, property firms) | 12,500 | 9,900 | 10 users (+ Ksh 1,000/extra user), 3 WhatsApp numbers, ~3,500 AI replies/mo | Everything in WhatsApp AI plus Deals, Companies, Quotes and PDFs, Forecast, Reports, Custom Objects and Fields, Lead Capture Forms, Automations and Sequences, Gmail and Cal.com sync, Broadcasts (once live) |
| **Scale** | Multi-team / high-volume (distributors, developers, clinics, resellers) | 29,500 | 24,500 | 25 users (+ Ksh 800/extra user), 10 WhatsApp numbers, ~10,000 AI replies/mo | Everything in Growth CRM plus Partners and Commission portal, REST API, Webhooks, MCP connector (Claude/ChatGPT), priority support |
| **Enterprise** | Corporates, SACCOs, hospitals, franchises | From 65,000 | Custom | Custom seats, numbers and AI budget | Custom roles and SLAs, M-Pesa/eTIMS/ERP integration support, dedicated onboarding |

## Add-Ons and Usage Top-Ups

| Add-On | Tentative Price (Ksh) | Notes |
| --- | --- | --- |
| **Done-For-You Onboarding / Setup** | 15,000 - 35,000 (one-time) | Connect Meta Cloud API WABA, upload and clean knowledge base documents, configure pipelines/custom fields, tune and test the WhatsApp AI responder before go-live |
| **AI Credit Top-Up** | 1,500 per +1,500 AI replies | Sold via M-Pesa/card (Noria Pay); optional zero-markup alternative when a workspace brings its own OpenRouter, Anthropic, or OpenAI key |
| **Managed Email Credits** | Pass-through (e.g. Ksh 100 steps) | Aligns with NoriaMail credit steps when enabled |
| **SMS Credits and Sender ID** | Pass-through SMS bundle + 7,500 first network / 7,000 per extra network (one-time) | Matches existing NoriaSMS sender ID registration fees |

## Land-and-Expand Motion

1. Lead with **WhatsApp AI (Ksh 4,900/mo)** as an accessible alternative to hiring an extra receptionist. Each workspace enables only the modules it needs, keeping the navigation clean and free of unused tabs.
2. Convert growing customers to **Growth CRM (Ksh 12,500/mo)** once they need quotes with M-Pesa payments, multi-step follow-up sequences, reporting, custom objects, or broadcasts - toggling features on in place with zero data migration.

## Open Questions Before Locking Pricing

- Exact AI reply metering unit: reply count vs. dollar spend cap (`ai_budget_minor`), and how to display remaining allowance simply to non-technical owners.
- Whether to include a 7-day or 14-day free trial (with capped AI credits) vs. a paid pilot with onboarding.
- VAT handling on invoices and eTIMS receipts once Noria Pay billing is wired into the CRM.
- Whether **Meta Embedded Signup** approval changes the onboarding fee tier (e.g. lower self-serve setup vs. higher custom KB/playbook tuning fee).
- Entitlement enforcement roadmap: plan column + seat/number/feature limits, trial -> active -> grace -> suspended lifecycle, and M-Pesa top-up webhooks via Noria Pay.
