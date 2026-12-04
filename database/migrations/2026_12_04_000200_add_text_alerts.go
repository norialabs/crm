package migrations

import "context"

func addTextAlerts(ctx context.Context) error {
	return run(ctx, []string{
		`ALTER TABLE workspaces
        ADD COLUMN sms_alerts boolean NOT NULL DEFAULT false,
        ADD COLUMN whatsapp_alerts boolean NOT NULL DEFAULT false`,
		`ALTER TABLE notification_preferences
        ADD COLUMN sms boolean NOT NULL DEFAULT false,
        ADD COLUMN whatsapp boolean NOT NULL DEFAULT false`,
	})
}
