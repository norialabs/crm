# Contributing to Noria CRM

Thank you for your interest in contributing to Noria CRM.

## Branches

- Open pull requests against `dev`.
- `main` holds releases and is updated by merging `dev`.
- `feat/go` and `feat/rust` are protected long-lived branches.

## Before you open a pull request

1. Read `AGENTS.md` for project layout, tenancy rules, schema conventions and coding style.
2. Run the full verification suite locally:

   ```shell
   pnpm run verify
   ```

   This checks `gofmt`, `go vet`, the full Go test suite, TypeScript types, Vite Plus checks and the
   production frontend build. To run it automatically before every push, configure git hooks once:

   ```shell
   git config core.hooksPath .githooks
   ```

3. Keep changes focused and add or update HTTP feature tests under `tests/feature/` for any backend
   change.

## Schema changes

Noria CRM deliberately uses **in-place, area-grouped migrations** and **database rebuilds** rather
than forward `ALTER` migrations:

- **Lump related work together**: Tables, columns, constraints, indexes, row-level security policies,
  and triggers for an area live in a single migration file under `database/migrations/` (framework,
  workspace, CRM, engagement, and schema guards). Do not create one-off migration files for
  individual tables or column tweaks.
- **Edit migrations in place**: Change the migration file that owns the table directly. Never add a
  forward `ALTER` migration.
- **Declare non-trivial carry-over rules**:
  - Adding tables or nullable/defaulted columns is carried over automatically by `carry_over()`
    during `./rebuild-db`.
  - Renaming a table or column, transforming values, or intentionally dropping data must be declared
    in `renamedTables`, `carriedColumns`, `droppedData`, or `carriedRewrites` in
    `database/migrations/2026_12_02_000400_create_schema_guards.go`.
  - Trigger-computed columns must be registered in `derivedColumns` in the same file.

Rebuild your local database after editing migrations:

```shell
go run . migrate:fresh
go run . demo:seed
```

## License and Contributor Agreement

Noria CRM is licensed under the GNU Affero General Public License v3.0 (AGPL-3.0).

By submitting a pull request, you agree that your contributions are licensed under the project's
AGPL-3.0 license and that Noria Labs may also distribute your contributions under commercial or
alternative licenses.
