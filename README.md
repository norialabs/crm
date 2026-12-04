# Noria CRM

Deals, pipelines, organizations, contacts, reseller partners and their commission, the product
catalogue, and the tasks that keep it all moving. Built on Laravel for Go with Inertia and React,
in workspaces so a team shares one and a second business can have its own.

The PHP version this replaces is archived at `norialabs/crm-legacy`.

## Running it locally

You need Go 1.27 (latest patch), Node 26, Postgres 18 or later, and the Laravel CLI 0.4 or later from
`curl -fsSL https://laravel.com/install.sh | sh`. The Composer-installed `laravel` command has the
same name, so put `~/.laravel/bin` first on your `PATH` or call it by its full path.

1. Copy `.env.example` to `.env`, set `DATABASE_URL`, and run `laravel key:generate`. The database
   role needs `CREATEDB`, because the test suite makes its own copies.
2. `npm install`, then `laravel migrate`.
3. `laravel dev` starts the server on `:8600`, a queue worker and Vite.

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
2. For server errors, put your ops chat's ID in `TELEGRAM_OPS_CHAT`. Every 5xx is sent there, at
   most once per distinct error every five minutes.
3. For a workspace, add the bot to the team's group and paste the group's chat ID under Settings,
   Telegram alerts. New deals, wins, losses, commission and new members are posted there.

`laravel telegram:test` sends a test message to the ops chat, and `laravel telegram:test
--workspace <slug>` to a workspace's group. Without a token, messages are written to the log.

## Checks

Everything runs locally before a push:

```shell
test -z "$(gofmt -l .)"
go vet ./...
go test ./...
npm run types:check && npm run check && npm run build
```

CI runs formatting, vet, the unit tests, the frontend checks and build, and a check that
`.env.example` carries no secret values. The database suite does not run in CI.

## Deploying

Live at `https://crm.noria.co.ke` on `norialabs-vm1`, from `~/docker/crm`:

- `compose.yaml` is this repository's, unchanged. `compose.override.yaml` adds `.env.migrate` to the
  `migrate` service only.
- `.env` holds the settings and connects as `crm_svc`, the runtime role, which is not a superuser and
  cannot bypass row level security. `.env.migrate` connects as `crm_ops`, which owns `crm_core` and
  runs migrations; default privileges give `crm_svc` read and write on every table it creates.
  Passwords come from `openssl rand -base64 24 | tr '+/' '-_' | tr -d '='`.
- `./deploy [tag]` pulls `ghcr.io/norialabs/crm:<tag>` (default: the one in `.image_tag`), runs the
  migrations, recreates `web-blue` then `web-green`, each waiting for healthy, then the worker and
  scheduler, and records the tag.
- `/etc/caddy/sites-available/crm.Caddyfile` uses the host's shared `edge` and `access_log`
  snippets and balances across both web containers.

To ship: merge into `main`, wait for Release, then `ssh norialabs-vm1 ~/docker/crm/deploy main-<sha>`.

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
dropped, a writable `storage` volume and capped logs. Put the settings in `.env.production` next to
it (never in the image): at least `APP_KEY` (`docker run --rm noria-crm key:generate --show`),
`APP_URL`, `DATABASE_URL`, `MAIL_MAILER` and its key, `MAIL_FROM_ADDRESS`, and
`TRUSTED_PROXIES=172.16.0.0/12,127.0.0.1/32` so the app believes the host Caddy. `vps.Caddyfile`
serves `{$CRM_DOMAIN}` behind Cloudflare and balances across both web containers.

```shell
docker compose up -d
```

To ship a new version without downtime, rebuild, then recreate one colour at a time:
`docker compose run --rm migrate`, `docker compose up -d --no-deps web-blue`, wait for healthy, then
`web-green`, `worker` and `scheduler`.
