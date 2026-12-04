package migrations

import (
	"context"
	"fmt"

	"go.laravel.com/db"
)

var All = []db.Migration{
	{Name: "0001_01_01_000000_create_framework_tables", Run: createFrameworkTables},
	{Name: "2026_12_02_000100_create_workspace_tables", Run: createWorkspaceTables},
	{Name: "2026_12_02_000200_create_crm_tables", Run: createCRMTables},
	{Name: "2026_12_02_000300_create_engagement_tables", Run: createEngagementTables},
	{Name: "2026_12_02_000400_create_schema_guards", Run: createSchemaGuards},
	{Name: "2026_12_04_000100_add_telegram_topics", Run: addTelegramTopics},
	{Name: "2026_12_04_000200_add_text_alerts", Run: addTextAlerts},
}

func run(ctx context.Context, statements []string, protected ...string) error {
	for _, statement := range statements {
		if _, err := db.Exec(ctx, statement); err != nil {
			return err
		}
	}

	for _, table := range protected {
		for _, statement := range []string{
			fmt.Sprintf("ALTER TABLE %s ENABLE ROW LEVEL SECURITY", table),
			fmt.Sprintf("ALTER TABLE %s FORCE ROW LEVEL SECURITY", table),
			fmt.Sprintf(`CREATE POLICY %[1]s_workspace ON %[1]s
                    USING (workspace_id = app_workspace_id()) WITH CHECK (workspace_id = app_workspace_id())`, table),
		} {
			if _, err := db.Exec(ctx, statement); err != nil {
				return err
			}
		}
	}

	return nil
}
