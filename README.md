# Noria CRM

A general-purpose, AI-native CRM built on Laravel for Go with Inertia, React, TypeScript, and
Tailwind CSS. Workspaces keep every business isolated with PostgreSQL row-level security.

Core capabilities include deals and pipelines (board and list), companies and contacts, a unified
inbox for email, WhatsApp and SMS, tasks and Google/Cal.com calendars, quotes with server-side PDFs
and approvals, multi-currency forecasting, a report builder, custom objects and custom fields, lead
capture forms, workspace knowledge, automations and sequences, prospecting/outreach, a REST API, and
an OAuth 2.1 MCP server for Claude and ChatGPT. Businesses that sell through agents or resellers can
turn on Partners and commission under Settings, Features (off by default).

The PHP version this replaces is archived at `norialabs/crm-legacy`.

- [Contributing](CONTRIBUTING.md)
- [Security Policy](SECURITY.md)
- [Code of Conduct](CODE_OF_CONDUCT.md)
- [Roadmap](NEXT.md)
- [Pricing](PRICING.md)
- [License (AGPL-3.0)](LICENSE)

## Running it locally

You need Go 1.27 (latest patch), Node 26, [pnpm](https://pnpm.io/installation) 12.31.0, Postgres 18 or later, and the Laravel CLI 0.5.5 or later from `curl -fsSL https://laravel.com/install.sh | sh`.

1. From the repo root, put the project's Laravel launcher first on your PATH:

   ```shell
   export PATH="$PWD/bin:$PATH"
   ```

   The launcher runs `laravel dev` with pnpm and forwards other commands to the official CLI at
   `~/.laravel/bin/laravel`. Set `LARAVEL_CLI` to its absolute path if you installed it elsewhere. You
   can also invoke `./bin/laravel` directly from the repo root.
2. Copy `.env.example` to `.env`, set `DATABASE_URL` and `REDIS_URL`, and run `laravel key:generate`.
   The database role needs `CREATEDB`, because the test suite makes its own copies. The cache and
   its locks live in the Redis database `REDIS_DB`; `laravel cache:clear` empties that whole database.
3. Run `pnpm install --frozen-lockfile`, then `laravel migrate`.
4. `laravel dev` starts the server on `:8600`, a queue worker and Vite.

`laravel demo:seed` builds a populated demo workspace. Sign in as `demo@noria.co.ke`, or as the
admin `achieng@noria.co.ke`; every demo account's password is `Demo@2026!`. Running it again resets
those passwords instead of building a second workspace, and it refuses to run in production.

## Email and Telegram

Every email is a queued mailable in `mails/mails.go`, rendered from `resources/views/mail/` on a shared
layout and components, with a plain-text version generated from the same view. `MAIL_MAILER=log`
writes them to the log locally; set `MAIL_MAILER=resend` and `RESEND_API_KEY` to send for real.
While developing, `/dev/mail` lists a preview of each one (it is a 404 in production).

| Email | Sent when |
| --- | --- |
| Welcome | A workspace is created |
| Invitation | Someone is invited, with a link that works for 14 days |
| Reset your password, and Password changed | Through the forgot password flow |
| Member joined | An invitation is accepted, to whoever sent it |
| Deal assigned | Someone else makes you a deal's owner |
| Deal won | A deal is won, to owners, admins and the deal's owner |
| Commission to approve | A partner's deal is won, to owners and admins |
| Commission paid | Commission is marked paid, to the partner's email |
| Task digest | 07:00 in the workspace's timezone, to anyone with tasks due |

Telegram goes through `telegram/`. To switch it on:

1. Create a bot with @BotFather and put its token in `TELEGRAM_BOT_TOKEN`.
2. For server errors, put your ops chat's ID in `TELEGRAM_OPS_CHAT`, and the topic for them in
   `TELEGRAM_OPS_TOPIC` if that group uses topics. Every 5xx is sent there, at most once per distinct
   error every five minutes. These go straight to Telegram, never through Reach, so a Reach outage
   is still reported.
3. For a workspace, add the bot to the team's group and paste the group's chat ID under Settings,
   Telegram alerts. If the group uses topics, paste a message link from each topic into Deals,
   Partners, Commissions, Team and Automations; an empty field, or the General topic, posts in
   General. Send test posts once to General and once into every mapped topic, and names any topic
   Telegram refuses.

`laravel telegram:test` sends a test message to the ops chat, and `laravel telegram:test
--workspace <slug>` to a workspace's group and each of its topics. Without a token, messages are
written to the log.

### SMS and WhatsApp alerts

Personal notifications can also go by SMS and WhatsApp, to the phone on each person's account. Both
are off at two levels: an owner or admin turns a channel on for the workspace under Settings, Text
alerts, and each person then ticks it per kind under Your account, Notifications, where the columns
only appear once the channel is on and they have a phone. The morning task digest stays email only.

SMS alerts go through Noria SMS as plain text and include the workspace, what happened and a link.
WhatsApp alerts use a Meta-approved template. Set `WHATSAPP_ALERT_TEMPLATE` and, if needed,
`WHATSAPP_ALERT_LANGUAGE`. Give the template three body parameters for the workspace and title,
the details, and the link. See [Channels](CHANNELS.md) for provider setup and Reach fallback.

## AI providers

AI runs through OpenRouter by default, which reaches every offered model with one key. A workspace
can instead connect to Anthropic or OpenAI directly, through their official Go SDKs. Server keys go
in `OPENROUTER_API_KEY`, `ANTHROPIC_API_KEY` and `OPENAI_API_KEY`; each `*_BASE_URL` defaults to the
provider's own address. A workspace can also save its own key for any of the three in Settings; it
is stored encrypted and used instead of the server's. Search by meaning uses OpenRouter embeddings
when a key is available and falls back to matching words. Transcription and scanned pages use the
workspace's provider when it can read them, and OpenRouter otherwise.
Direct model selection and budget estimates use the published standard token rates from
[Anthropic](https://platform.claude.com/docs/en/about-claude/pricing) and
[OpenAI](https://developers.openai.com/api/docs/pricing). Update the native catalog when model
availability or standard prices change.

## Outreach and inbound calls

Outreach turns a reviewed opener into a phone link, tracks replies and opt-outs, and can queue the
open tasks of any import, keeping their due dates. Follow-up and close delays, whether an unanswered
outreach loses its deal, and the replies that count as an opt-out are workspace settings in
Outreach.

Set `GOOGLE_MAPS_API_KEY` to enable Google Places search, with an optional monthly request cap per
workspace. The public directory search and scheduled searches use OpenStreetMap: the keyword matches
business names and categories, businesses without a website are kept, and results wait in
Discovered with their source link until someone adds or dismisses them. A scheduled search can keep
only businesses without a website or with a broken one, add them automatically, and queue a drafted
opener for review. Archive and site checks show where and when a detail was found.

### Inbound calls

No phone provider is chosen yet, so calls are not visible anywhere in the app. The provider-neutral
logic lives in `calls/`: `calls.Record` logs a call once per provider call id, matches or creates the
caller, emits `call.ended` and `call.missed`, opens a callback task and queues the WhatsApp
follow-up; `calls.SaveRecording` stores a recording and queues its transcription. Per-workspace
behavior lives in `call_settings`. Plugging in a provider means adding its signed webhook, mapping
its payload to `calls.Call`, and adding the settings screen.

## Schema and migrations (design decision)

Noria CRM intentionally does **not** follow the traditional pattern of one migration file per table
plus an ever-growing chain of forward `ALTER` migrations. That is a deliberate architectural choice:

1. **Lumped domain migration files**: Related tables, columns, constraints, indexes, row-level
   security policies, and triggers are grouped together into a handful of area files under
   `database/migrations/`:
   - `0001_01_01_000000_create_framework_tables.go` - sessions, jobs, cache, framework internals
   - `2026_12_02_000100_create_workspace_tables.go` - users, workspaces, memberships, access, teams
   - `2026_12_02_000200_create_crm_tables.go` - pipelines, deals, companies, contacts, products, quotes, partners, custom objects
   - `2026_12_02_000300_create_engagement_tables.go` - activities, messages, automations, sequences, forms, outreach, AI, knowledge
   - `2026_12_02_000400_create_schema_guards.go` - money bounds, append-only triggers, search indexes, derived-column restores, and `carry_over()`

   Keeping related work in one file makes the full schema of an area readable in one place without
   mentally replaying dozens of historical diffs.

2. **Edit migrations in place, never add forward `ALTER` migrations**: When a table changes, you edit
   the migration file that owns it directly.

3. **Rebuild the database instead of incremental `ALTER`s**:
   - **Locally**: run `go run . migrate:fresh` followed by `go run . demo:seed`.
   - **In production**: `./rebuild-db <tag>` stops the app, copies the database aside, dumps the old
     rows to `backups/`, runs `migrate:fresh` at the new release, loads the old rows into a
     `previous` schema, and executes `carry_over()` (generated from `create_schema_guards.go`).
     `carry_over()` copies every matching table and column, verifies every row count and money total
     by workspace, currency and status, refuses any unmapped old column, runs declared renames,
     rewrites, or intentional drops (`renamedTables`, `carriedColumns`, `droppedData`,
     `carriedRewrites`), fills trigger-computed `derivedColumns`, and resets sequences. Any failure
     restores the copy and restarts the previous release automatically.

See [CONTRIBUTING.md](CONTRIBUTING.md) and `schema-conventions.toml` for the full schema rules.

## Checks

Run the full verification suite locally before pushing:

```shell
pnpm run verify
```

Or run each check individually:

```shell
test -z "$(gofmt -l .)"
go vet ./...
go test ./...
pnpm run types:check && pnpm run check && pnpm run build
```

Run `git config core.hooksPath .githooks` once per clone to run `pnpm run verify` automatically before
every push. CI runs formatting, `go vet`, the full Go + PostgreSQL feature test suite, the
`carry_over` rebuild check, TypeScript typechecking, lint/format checks, the production frontend
build, and a check that `.env.example` carries no secret values.

## Deploying

Live at `https://crm.noria.co.ke` on `norialabs-vm1`. `~/docker/crm` holds:

- `compose.yaml`, `deploy` and `rebuild-db`, copied unchanged from this repository, and `backups/`,
  where `rebuild-db` keeps each data dump.
- `.env`: `CRM_IMAGE`, the image that is deployed, then the settings in `.env.example`'s groups.
  `DATABASE_URL` connects as `crm_svc`, the runtime role, which is not a superuser and cannot bypass
  row level security. `REDIS_URL` points at the shared `redis` container with its password, and
  `REDIS_DB=4` is the CRM's one Redis database.
- `.env.migrate`: only `DATABASE_URL`, as `crm_ops`, which owns `crm_core`. Only the `migrate`
  service reads it; default privileges give `crm_svc` read and write on every table `crm_ops`
  creates. Passwords come from `openssl rand -base64 24 | tr '+/' '-_' | tr -d '='`.

`./deploy [tag]` pulls `ghcr.io/norialabs/crm:<tag>` (or the `CRM_IMAGE` already in `.env`), runs the
migrations, records the image in `.env`, recreates `web-blue` then `web-green`, each waiting for
healthy, then the worker and scheduler. Because `.env` names the image, a plain `docker compose up -d`
there starts what was last deployed. `vps.Caddyfile` is `/etc/caddy/sites-available/crm.Caddyfile`,
built on the host's shared `edge` and `access_log` snippets.

When the schema changes, ship with `./rebuild-db main-<sha>` in place of `./deploy`. Migrations are
edited in place, never added, so production is rebuilt rather than migrated: it stops the app, copies
`crm_core` aside as `crm_core_pre_<time>`, counts every table, dumps the rows to `backups/`, runs
`migrate:fresh` at the new release, loads the old rows into a `previous` schema and runs
`carry_over()` (generated from `database/migrations/2026_12_02_000400_create_schema_guards.go`),
which carries every table and column across, verifies every row count and money total, fills new
derived columns and resets sequences. Any unmapped old column, failure or mismatch puts the copy
back and restarts the old release; on success it hands over to `./deploy`.

To ship: merge into `main`. Release builds the image and checks whether `database/migrations/`
changed since the previous build. If it did not, the `deploy` job runs `./deploy <tag>` through
the `production` environment; if it did, the `rebuild` job waits for approval on the
`production-rebuild` environment and runs `./rebuild-db <tag>`. Both connect over SSH to a
forced-command key wired to `./ci-deploy`.

`platform:owner` gives someone a verified account, the platform owner role that opens `/platform`,
and ownership of the named workspace, creating either as needed; running it again changes nothing
else. On the server: `docker compose run --rm --no-deps web-blue platform:owner --name "..." --email
... --phone "+254 ..." --workspace "..."`.

Every push to `main` runs the Release workflow: it reserves a build number (`build/main/N`), builds
the image natively on amd64 and arm64 runners, and publishes one multi-arch manifest to
`ghcr.io/norialabs/crm` as `latest`, `1.0.N`, `main-latest`, `main-1.0.N` and `main-<sha>`. Run it
by hand from the Actions tab to rebuild without a commit.

`docker build -t noria-crm .` produces one image, about 41 MB: the static binary, with its views,
migrations and time zone data built in, the built assets, CA certificates and the MIME types table, on
an empty base, running as a non-root user with nothing else inside, not even a shell. The same image
plays every part, chosen by its command:

| Service | Command | Does |
| --- | --- | --- |
| `migrate` | `migrate --force` | Runs once per deploy; everything else waits for it to succeed |
| `web-blue`, `web-green` | (none) | Serve on `127.0.0.1:8700` and `:8710`, health-checked through `crm health` |
| `worker` | `queue:work` | Sends queued email and Telegram messages |
| `scheduler` | `schedule:loop` | Runs the schedule every minute (task digests, invitation pruning) |

`compose.yaml` runs them on the shared `norialabs` network, read-only, with every capability
dropped, a writable `storage` volume and capped logs. Put the settings in `.env` next to it (never
in the image): at least `APP_KEY` (`docker run --rm noria-crm key:generate --show`),
`APP_URL`, `DATABASE_URL`, `MAIL_MAILER` and its key, `MAIL_FROM_ADDRESS`, Cloudflare R2 storage
(`R2_ENDPOINT`, `R2_ACCESS_KEY_ID`, `R2_SECRET_ACCESS_KEY`, `R2_PRIVATE_BUCKET`, `R2_PUBLIC_BUCKET`,
and optional `R2_PUBLIC_URL`; existing files on the local `storage` volume read through and promote
to R2 automatically), and `TRUSTED_PROXIES` set to the gateway of the Docker network (`docker network inspect norialabs`;
`10.44.102.1` on `norialabs-vm1`), which is the address the host Caddy's requests arrive from. Trust
nothing wider: any container on a trusted range could claim another client's address, and with the
wrong value the app ignores `X-Forwarded-Proto` and builds `http://` links, which Google refuses.

```shell
docker compose up -d
```

`./deploy` ships a new version without downtime by recreating one color at a time.

## License

Noria CRM is licensed under the [GNU Affero General Public License v3.0](LICENSE) (AGPL-3.0).

"Noria" and "Noria CRM" are trademarks of Noria Labs. The AGPL-3.0 license does not grant
permission to use Noria Labs' names, logos or branding for forks or hosted services.
