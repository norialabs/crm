package migrations

import "context"

func addTelegramTopics(ctx context.Context) error {
	return run(ctx, []string{
		`ALTER TABLE workspaces
        ADD COLUMN telegram_deals_topic integer,
        ADD COLUMN telegram_partners_topic integer,
        ADD COLUMN telegram_commissions_topic integer,
        ADD COLUMN telegram_team_topic integer,
        ADD COLUMN telegram_automations_topic integer,
        ADD CONSTRAINT workspaces_telegram_topics_range CHECK (
            telegram_deals_topic > 1 AND telegram_partners_topic > 1 AND telegram_commissions_topic > 1
            AND telegram_team_topic > 1 AND telegram_automations_topic > 1)`,
	})
}
