# Noria CRM

Deals, pipelines, organizations, contacts, reseller partners and their commission, the product
catalogue, and the tasks that keep it all moving. Built on Laravel for Rust with Inertia and React,
in workspaces so a team shares one and a second business can have its own.

The PHP version this replaces is archived at `norialabs/crm-legacy`.

## Running it locally

You need Rust 1.99 or later, Node 26, Postgres 18 or later with pgvector, and the Laravel CLI from
`curl -fsSL https://laravel.com/install.sh | sh`. The Composer-installed `laravel` command has the
same name, so put `~/.laravel/bin` first on your `PATH` or call it by its full path.

1. Copy `.env.example` to `.env`, set `DATABASE_URL`, and run `laravel key:generate`. The database
   role needs `CREATEDB`, because the test suite makes its own copies.
2. `npm ci`, then `cargo run -- migrate:fresh --force` against the local development database.
   Install the `vector` extension in the database template if the app role cannot install it.
   Repeat the fresh migration locally after changing the schema.
3. `laravel dev` starts the server on `:8600`, a queue worker and Vite.

`laravel demo:seed` builds a populated demo workspace. Sign in as `demo@noria.co.ke`, or as the
admin `achieng@noria.co.ke`; every demo account's password is `Demo@2026!`. Running it again resets
those passwords instead of building a second workspace, and it refuses to run in production.

## Email and Telegram

Every email is a queued mailable in `src/mail.rs`, rendered from `resources/views/mail/` on a shared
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

Telegram goes through `src/telegram.rs`. To switch it on:

1. Create a bot with @BotFather and put its token in `TELEGRAM_BOT_TOKEN`.
2. For server errors, put your ops chat's ID in `TELEGRAM_OPS_CHAT`. Every 5xx is sent there, at
   most once per distinct error every five minutes.
3. For a workspace, add the bot to the team's group and paste the group's chat ID under Settings,
   Telegram alerts. New deals, wins, losses, commission and new members are posted there.

`laravel telegram:test` sends a test message to the ops chat, and `laravel telegram:test
--workspace <slug>` to a workspace's group. Without a token, messages are written to the log.

## Checks

Everything runs locally before a push:

```shell
cargo fmt --check
cargo clippy --all-targets -- -D warnings
cargo test
npm run types:check && npm run check && npm run build
```

CI runs formatting, Clippy, the unit tests, the frontend checks and build, and a check that
`.env.example` carries no secret values. The database suite does not run in CI. If parallel tests
exhaust the PostgreSQL lock table, run `cargo test -- --test-threads=2` or increase
`max_locks_per_transaction` on the local test server.

## Deploying

The Rust branch is staged separately from the serving CRM. Its five bootstrap migrations use the
shared PostgreSQL schema and table column order.

`docker build -t noria-crm .` produces one image, about 72 MB: the release binary, the built
assets and the views on a distroless base, running as a non-root user with nothing else inside, not
even a shell. The same image plays every part, chosen by its command:

| Service | Command | Does |
| --- | --- | --- |
| `migrate` | `migrate --force` | Runs once per deploy; everything else waits for it to succeed |
| `web-blue`, `web-green` | (none) | Serve on `127.0.0.1:8700` and `:8710`, health-checked through `crm health` |
| `worker` | `queue:work` | Sends queued email and Telegram messages |
| `scheduler` | `schedule:loop` | Runs the schedule every minute (task digests, invitation pruning) |

`compose.yaml` runs them on the shared `norialabs` network, read-only, with every capability
dropped, a writable `storage` volume and capped logs. Put the settings in `.env` next to it (or set
`CRM_ENV_FILE` for a local Compose run), outside the image: at least `APP_KEY` (`docker run --rm noria-crm key:generate --show`),
`APP_URL`, `DATABASE_URL`, `MAIL_MAILER` and its key, `MAIL_FROM_ADDRESS`, and
`TRUSTED_PROXIES=172.16.0.0/12,127.0.0.1/32` so the app believes the host Caddy. `vps.Caddyfile`
serves `{$CRM_DOMAIN}` behind Cloudflare and balances across both web containers.

```shell
docker compose up -d
```

Schema changes belong in the existing table definitions. In production, put the database-owner URL
in `.env.migrate` and use `./rebuild-db <tag>`. It stops CRM, preserves a copy of the database, dumps
the rows, runs `migrate:fresh`, restores the rows and reconciles counts and monetary totals. If a
step fails, it restores the old database and restarts the previous image. `./deploy <tag>` rolls out
images with the same schema.

For the first Go-to-Rust deployment, use `./rebuild-db --from-go <tag>`. Go and Rust serialize jobs
differently. After stopping the Go services, the rebuild checks for pending Go jobs and restarts Go
if any remain. Drain or reconcile them before retrying. Prepare the Rust environment with the
defaults in `.env.example`, including `CACHE_STORE=database`.
