# Messaging channels

The native defaults are Amazon SES for application mail, Noria SMS for SMS, Meta Cloud API for
WhatsApp, and Telegram Bot API for Telegram. Connected Gmail mailboxes still send and sync their
own conversations. For SMS and WhatsApp, the Go transport follows BillGrid's Noria SMS and Meta
contracts. Workspace credentials are independent.

## Workspace SMS and WhatsApp

Owners and managers can configure Noria SMS and Meta from **Settings → Workspace → WhatsApp and SMS**.
Credentials are encrypted, and empty secret fields keep saved credentials. Disabling a workspace
channel stops that route and its native callbacks.

- **Noria SMS:** enter a provider-approved sender ID, API key, client ID, access key if required,
  and a delivery webhook secret. Configure Noria SMS's HTTP DLR callback to **GET**
  `/hooks/sms/noriasms/{workspace}`. Use the `X-Webhook-Token` header or add `?token=<secret>` to the
  callback URL if the gateway cannot set headers. The receipt uses Noria SMS's `messageId` and
  `status` parameters. A delayed receipt can still match while the original send is being saved.
- **Meta WhatsApp:** enter the phone number ID, access token, Meta app secret, webhook verify token,
  and optionally the business account ID. Set the callback to `/hooks/whatsapp/{workspace}` and
  subscribe to `messages`. A signed event must match the configured phone number ID and, when
  configured, the business account ID. A number can be enabled in only one workspace.
- When a WhatsApp conversation needs an approved template, select **Send an approved template**
  in the composer. With a business account ID the composer can list approved templates with
  positional body parameters. You can also enter an approved name and language manually.
- WhatsApp replies and attachments appear in the inbox. Attachments are fetched from Meta on
  demand through the workspace and record access checks. Each download is limited to 20 MB.
- SMS is one-way for this rollout. Noria SMS sends messages and returns delivery receipts. WhatsApp
  supports sending and receiving replies.

`NATIVE_MESSAGING_WORKSPACE_ID` can explicitly assign environment-configured senders to one
workspace. For merchant rollout use a dedicated sender for each workspace. A platform WhatsApp
number configured for the assistant uses the assistant callback and is reserved for the platform.

## Platform settings

- **Noria SMS:** `SMS_SENDER_ID`, `SMS_API_KEY`, `SMS_CLIENT_ID`, `SMS_ACCESS_KEY` and
  `SMS_WEBHOOK_SECRET`. Keep `SMS_BASE_URL` on an HTTPS host listed in `SMS_ALLOWED_HOSTS`.
  These credentials are used for personal SMS alerts, and for the designated workspace if set.
- **WhatsApp:** `WHATSAPP_PHONE_NUMBER_ID`, `WHATSAPP_BUSINESS_ACCOUNT_ID`, `WHATSAPP_TOKEN`,
  `WHATSAPP_APP_SECRET`, `WHATSAPP_VERIFY_TOKEN`, and `WHATSAPP_GRAPH_VERSION`. To enable contact
  with the assistant, also set `WHATSAPP_NUMBER` and configure `/hooks/whatsapp/assistant` in Meta.
  Personal WhatsApp alerts use an approved `WHATSAPP_ALERT_TEMPLATE` and
  `WHATSAPP_ALERT_LANGUAGE`; the template takes three body parameters.
- **Telegram:** set `TELEGRAM_ASSISTANT_BOT`, `TELEGRAM_ASSISTANT_BOT_TOKEN`, and
  `TELEGRAM_WEBHOOK_SECRET`. With a public HTTPS `APP_URL`, use
  `go run . telegram:webhook --set` to register the assistant callback. The command without
  `--set` inspects it. Add the workspace alert bot to the saved chats and configure its
  `TELEGRAM_WORKSPACE_BOT_TOKEN`. Ops alerts use `TELEGRAM_BOT_TOKEN`.
- **Mail:** `MAIL_MAILER=ses` is the default. Configure an SES-verified `MAIL_FROM_ADDRESS`,
  `AWS_DEFAULT_REGION`, and AWS signing credentials or an IAM role. `SES_CONFIGURATION_SET`
  is optional. To use Reach as an emergency sign-in fallback, set
  `MAIL_SIGNIN_FALLBACK=reach_signin`. For local development, `MAIL_MAILER=log` logs test mail.

Native senders take precedence when configured. A previously configured workspace Reach webhook
can use the Reach sender as a fallback while it connects a native sender. Platform SMS and
WhatsApp alerts can also fall back to Reach when a native route is absent. Once a direct provider
has been contacted, errors do not trigger a second send through Reach. Set
`MESSAGING_REACH_FALLBACK=false` and remove `REACH_KEY` to verify a Reach-free deployment.
An explicit `MESSAGING_PRIMARY=reach` selects the legacy transport for rollback. An explicit
`MAIL_MAILER` or `TELEGRAM_PROVIDER` also overrides its default.

## Verification and rollout

Rebuild the schema using the repository's database rebuild procedure before deploying the code.
Configure provider credentials and callback URLs on an HTTPS test deployment. Use an authorized
test recipient for the first sends:

- `go run . channels:test --channel sms --balance` reads the configured Noria SMS account balance.
- `go run . channels:test --workspace <uuid> --to <phone> --text 'Test message'` sends SMS.
  Send a message from a contact as well to verify that its delivery receipt updates the inbox.
- `go run . channels:test --workspace <uuid> --channel whatsapp --to <phone> --template <name>`
  sends an approved template with no parameters. Verify a send and a reply in the CRM, inspect
  the delivery state, and open a received attachment. Separately test assistant linking and
  voice notes with the platform bot.
- Verify SES sign-in, connected Gmail, and Telegram against the same environment with Reach
  fallback disabled.

The feature tests exercise the Noria SMS and Meta payloads, workspace configuration and access,
delivery callbacks, and WhatsApp templates, replies, and media with Reach disabled. The Postman
callback collection is in `postman/collections/channels`. Production provider access and
end-to-end delivery require live credentials and callback registration.

## Remaining integration work

- Add Meta WhatsApp Flows for structured exchanges in the CRM's two-way WhatsApp conversations.
- Merchant SES domain onboarding, bounce and complaint processing, and authorization for
  self-service Meta Embedded Signup are separate from the platform mail and manual provider setup.
