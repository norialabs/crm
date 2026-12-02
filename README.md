# Noria CRM

Deals, pipelines, organizations, contacts, reseller partners and their commission, the product
catalogue, and the tasks that keep it all moving. Built on Laravel for Rust with Inertia and React,
in workspaces so a team shares one and a second business can have its own.

The PHP version this replaces is archived at `norialabs/crm-legacy`.

## Running it locally

You need Rust 1.99 or later, Node 24, Postgres 18 or later, and the Laravel CLI from
`curl -fsSL https://laravel.com/install.sh | sh`. The Composer-installed `laravel` command has the
same name, so put `~/.laravel/bin` first on your `PATH` or call it by its full path.

1. Copy `.env.example` to `.env`, set `DATABASE_URL`, and run `laravel key:generate`. The database
   role needs `CREATEDB`, because the test suite makes its own copies.
2. `npm install`, then `laravel migrate`.
3. `laravel dev` starts the server on `:8600`, a queue worker and Vite.

`laravel demo:seed` builds a populated demo workspace. Sign in as `demo@noria.co.ke`, or as the
admin `achieng@noria.co.ke`; every demo account's password is `Demo@2026!`. Running it again resets
those passwords instead of building a second workspace, and it refuses to run in production.

## Checks

Everything runs locally before a push:

```shell
cargo fmt --check
cargo clippy --all-targets -- -D warnings
cargo test
npm run types:check && npm run check && npm run build
```

CI runs formatting, clippy, the unit tests, the frontend checks and build, and a check that
`.env.example` carries no secret values. The database suite does not run in CI.

## Deploying

Not deployed yet. `cargo build --release` and `npm run build` produce the binary and the assets.
The binary runs migrations with `migrate --force`, serves with no arguments, works the queue with
`queue:work`, and runs scheduled tasks from a cron entry calling `schedule:run` every minute.
