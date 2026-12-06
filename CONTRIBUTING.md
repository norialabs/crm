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
   npm run verify
   ```

   This checks `gofmt`, `go vet`, the full Go test suite, TypeScript types, ESLint/Prettier and the
   production frontend build. To run it automatically before every push, configure git hooks once:

   ```shell
   git config core.hooksPath .githooks
   ```

3. Keep changes focused and add or update HTTP feature tests under `tests/feature/` for any backend
   change.

## Schema changes

Noria CRM does not use forward `ALTER` migrations. Edit the migration file that owns the table
under `database/migrations/`.

- If a change only adds tables or nullable/defaulted columns, `carry_over()` carries existing rows
  automatically during `./rebuild-db`.
- If a change renames a table or column, transforms values, or intentionally drops data, declare it
  in `renamedTables`, `carriedColumns`, `droppedData` or `carriedRewrites` in
  `database/migrations/2026_12_02_000400_create_schema_guards.go`.
- If a trigger computes a column, register it in `derivedColumns` in the same file.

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
