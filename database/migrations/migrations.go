package migrations

import (
	"context"
	"fmt"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

var All = []db.Migration{
	{Name: "0001_01_01_000000_create_framework_tables", Run: createFrameworkTables},
	{Name: "2026_12_02_000100_create_workspace_tables", Run: createWorkspaceTables},
	{Name: "2026_12_02_000200_create_crm_tables", Run: createCRMTables},
	{Name: "2026_12_02_000300_create_engagement_tables", Run: createEngagementTables},
	{Name: "2026_12_02_000400_create_schema_guards", Run: createSchemaGuards},
}

func createTable(ctx context.Context, name string, define func(*schema.Blueprint), statements ...string) error {
	if err := schema.Create(ctx, name, define); err != nil {
		return err
	}

	// The Laravel Go blueprint emits timestamp without time zone on PostgreSQL.
	alters, err := db.Select[string](ctx, `SELECT format('ALTER TABLE %s %s', to_regclass(?),
        string_agg(format('ALTER COLUMN %I TYPE timestamptz', attname), ', ' ORDER BY attnum))
        FROM pg_attribute WHERE attrelid = to_regclass(?) AND attnum > 0 AND NOT attisdropped
          AND atttypid = 'timestamp'::regtype HAVING count(*) > 0`, name, name)
	if err != nil {
		return err
	}
	if err := execStatements(ctx, alters...); err != nil {
		return err
	}

	return execStatements(ctx, statements...)
}

func uuidID(table *schema.Blueprint) {
	table.UUID("id").Primary().Default(db.Raw("uuidv7()"))
}

func workspaceID(table *schema.Blueprint, name string) {
	table.ForeignUUID("workspace_id").Constrained().CascadeOnDelete().Name(name + "_workspace_id_fkey")
}

func workspaceKey(table *schema.Blueprint) {
	table.Unique("workspace_id", "id")
}

func requiredTimestamps(table *schema.Blueprint) {
	table.Timestamp("created_at")
	table.Timestamp("updated_at")
}

func jsonbObject(table *schema.Blueprint, name, column string) {
	table.JSONB(column).Default(db.Raw("'{}'::jsonb"))
	table.Check(name+"_"+column+"_object", "jsonb_typeof("+column+") = 'object'")
}

func workspaceForeignNullOnDelete(table, column, referencedTable, referencedColumn string) string {
	return fmt.Sprintf(`ALTER TABLE %[1]s ADD CONSTRAINT %[1]s_%[2]s_foreign
        FOREIGN KEY (workspace_id, %[2]s) REFERENCES %[3]s (workspace_id, %[4]s) ON DELETE SET NULL (%[2]s)`,
		table, column, referencedTable, referencedColumn)
}

func execStatements(ctx context.Context, statements ...string) error {
	for _, statement := range statements {
		if _, err := db.Exec(ctx, statement); err != nil {
			return err
		}
	}

	return nil
}

func protectWorkspaceTables(ctx context.Context, tables ...string) error {
	for _, table := range tables {
		if err := execStatements(ctx,
			fmt.Sprintf("ALTER TABLE %s ENABLE ROW LEVEL SECURITY", table),
			fmt.Sprintf("ALTER TABLE %s FORCE ROW LEVEL SECURITY", table),
			fmt.Sprintf(`CREATE POLICY %[1]s_workspace ON %[1]s
                    USING (workspace_id = app_workspace_id()) WITH CHECK (workspace_id = app_workspace_id())`, table),
		); err != nil {
			return err
		}
	}

	return nil
}
