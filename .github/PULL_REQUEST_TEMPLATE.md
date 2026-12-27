## Summary

- What does this change do, and why?

## Schema changes

- [ ] No schema changes
- [ ] Edited existing area migration file(s) in place under `database/migrations/` (no forward `ALTER` migrations)
- [ ] Updated `create_schema_guards.go` (`renamedTables`, `carriedColumns`, `droppedData`, `carriedRewrites`, or `derivedColumns`) if needed

## Verification

- [ ] `pnpm run verify` passes locally (`gofmt`, `go vet`, `go test ./...`, `types:check`, `check`, `build`)
- [ ] Added or updated feature tests under `tests/feature/` for backend changes
- [ ] Updated `NEXT.md` if applicable
