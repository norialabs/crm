package migrations

import (
	"context"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

func createWorkspaceTables(ctx context.Context) error {
	for _, create := range []func(context.Context) error{
		createWorkspaceContextFunctions,
		createIdentityTables,
		createWorkspaceAccessTables,
	} {
		if err := create(ctx); err != nil {
			return err
		}
	}

	return protectWorkspaceTables(ctx, "memberships", "invitations", "teams", "team_members", "api_tokens", "webhook_endpoints", "imports", "oauth_codes", "billing_events")
}

func createWorkspaceContextFunctions(ctx context.Context) error {
	return execStatements(ctx,
		`CREATE FUNCTION app_workspace_id() RETURNS uuid LANGUAGE sql STABLE
        AS $$ SELECT nullif(current_setting('app.workspace_id', true), '')::uuid $$`,
		`CREATE FUNCTION app_user_id() RETURNS uuid LANGUAGE sql STABLE
        AS $$ SELECT nullif(current_setting('app.user_id', true), '')::uuid $$`,
		`CREATE FUNCTION app_invitation_token() RETURNS text LANGUAGE sql STABLE
        AS $$ SELECT nullif(current_setting('app.invitation_token', true), '') $$`,
		`CREATE FUNCTION app_viewer_id() RETURNS uuid LANGUAGE sql STABLE
        AS $$ SELECT nullif(current_setting('app.viewer_id', true), '')::uuid $$`,
		`CREATE FUNCTION app_viewer_scope() RETURNS text LANGUAGE sql STABLE
        AS $$ SELECT coalesce(nullif(current_setting('app.viewer_scope', true), ''), 'everyone') $$`,
		`CREATE FUNCTION app_token_hash() RETURNS text LANGUAGE sql STABLE
        AS $$ SELECT nullif(current_setting('app.token_hash', true), '') $$`,
		`CREATE FUNCTION app_platform_user_id() RETURNS uuid LANGUAGE sql STABLE
        AS $$ SELECT nullif(current_setting('app.platform_user_id', true), '')::uuid $$`,
	)
}

func createIdentityTables(ctx context.Context) error {
	if err := createTable(ctx, "workspaces", func(table *schema.Blueprint) {
		uuidID(table)
		table.String("name").Length(128)
		table.String("slug").Length(64).Unique()
		table.String("currency").Length(3)
		table.String("timezone").Length(64).Default("Africa/Nairobi")
		table.String("telegram_chat").Length(64).Nullable()
		table.Integer("telegram_deals_topic").Nullable()
		table.Integer("telegram_partners_topic").Nullable()
		table.Integer("telegram_commissions_topic").Nullable()
		table.Integer("telegram_team_topic").Nullable()
		table.Integer("telegram_automations_topic").Nullable()
		table.String("member_visibility").Length(16).Default("everyone")
		table.Integer("tax_bps").Default(0)
		table.Text("quote_terms").Nullable()
		table.Integer("last_quote_number").Default(0)
		table.Text("reach_signing_secret").Nullable()
		table.Boolean("ai_enabled").Default(false)
		table.String("ai_provider").Length(16).Default("openrouter")
		table.Text("ai_openrouter_key").Nullable()
		table.Text("ai_anthropic_key").Nullable()
		table.Text("ai_openai_key").Nullable()
		table.String("ai_model").Length(64).Nullable()
		table.String("ai_quick_model").Length(64).Nullable()
		table.Boolean("ai_applies_changes").Default(false)
		table.Boolean("ai_sends_messages").Default(false)
		table.BigInteger("ai_budget_minor").Nullable()
		table.String("ai_budget_currency").Length(3).Default("KES")
		table.String("plan").Length(16).Default("enterprise")
		table.String("billing_cycle").Length(16).Default("monthly")
		table.String("subscription_status").Length(16).Default("active")
		table.TimestampTZ("trial_ends_at").Nullable()
		table.TimestampTZ("current_period_ends_at").Nullable()
		table.TimestampTZ("grace_ends_at").Nullable()
		table.Integer("extra_seats").Default(0)
		table.BigInteger("ai_topup_minor").Default(0)
		table.TimestampTZ("ai_topup_expires_at").Nullable()
		table.String("pending_plan").Length(16).Nullable()
		table.String("pending_billing_cycle").Length(16).Nullable()
		table.Integer("places_monthly_limit").Nullable()
		table.Integer("places_used").Default(0)
		table.String("places_month").Length(8).Nullable()
		table.Text("ideal_customer").Nullable()
		table.String("brand_color").Length(8).Nullable()
		table.String("logo_path").Length(512).Nullable()
		table.Integer("quote_approval_bps").Nullable()
		table.Integer("message_retention_days").Nullable()
		table.Boolean("outreach_needs_consent").Default(false)
		table.Integer("outreach_follow_up_days").Default(3)
		table.Integer("outreach_close_days").Default(7)
		table.Boolean("outreach_lose_deals").Default(true)
		table.Text("outreach_opt_out_words").Nullable()
		table.Boolean("partners_enabled").Default(false)
		table.Boolean("sms_alerts").Default(false)
		table.Boolean("whatsapp_alerts").Default(false)
		jsonbObject(table, "workspaces", "settings")
		table.TimestampTZ("deletion_requested_at").Nullable()
		table.TimestampTZ("suspended_at").Nullable()
		requiredTimestamps(table)

		table.Check("workspaces_extra_seats_range", "extra_seats BETWEEN 0 AND 10000")
		table.Check("workspaces_quote_approval_bps_check", "quote_approval_bps BETWEEN 0 AND 10000")
		table.Check("workspaces_tax_bps_range", "tax_bps BETWEEN 0 AND 10000")
		table.Check("workspaces_message_retention_days_range", "message_retention_days BETWEEN 30 AND 3650")
		table.Check("workspaces_outreach_days_range", "outreach_follow_up_days BETWEEN 1 AND 365 AND outreach_close_days BETWEEN 1 AND 3650")
		table.Check("workspaces_telegram_topics_range", `telegram_deals_topic > 1 AND telegram_partners_topic > 1
            AND telegram_commissions_topic > 1 AND telegram_team_topic > 1 AND telegram_automations_topic > 1`)
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "users", func(table *schema.Blueprint) {
		uuidID(table)
		table.String("name").Length(128)
		table.String("email").Length(256).Unique()
		table.TimestampTZ("email_verified_at").Nullable()
		table.String("phone").Length(16).Nullable()
		table.String("avatar_path").Length(256).Nullable()
		table.String("password").Length(256).Nullable()
		table.String("remember_token").Length(128).Nullable()
		table.Text("two_factor_secret").Nullable()
		table.Text("two_factor_recovery_codes").Nullable()
		table.TimestampTZ("two_factor_confirmed_at").Nullable()
		table.BigInteger("two_factor_last_step").Nullable()
		table.ForeignUUID("current_workspace_id").Nullable().References("workspaces").NullOnDelete().Name("users_current_workspace_id_fkey")
		table.String("telegram_chat").Length(32).Nullable()
		table.String("whatsapp_phone").Length(16).Nullable()
		table.String("platform_role").Length(16).Nullable()
		table.TimestampTZ("retired_at").Nullable()
		requiredTimestamps(table)

		table.Index("current_workspace_id")
	},
		`CREATE UNIQUE INDEX users_telegram_chat_unique ON users (telegram_chat) WHERE telegram_chat IS NOT NULL`,
		`CREATE UNIQUE INDEX users_whatsapp_phone_unique ON users (whatsapp_phone) WHERE whatsapp_phone IS NOT NULL`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "user_identities", func(table *schema.Blueprint) {
		uuidID(table)
		table.ForeignUUID("user_id").Constrained().CascadeOnDelete().Name("user_identities_user_id_fkey")
		table.String("provider").Length(32)
		table.String("subject").Length(256)
		table.String("email").Length(256).Nullable()
		requiredTimestamps(table)

		table.Unique("provider", "subject")
		table.Index("user_id")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "passkeys", func(table *schema.Blueprint) {
		uuidID(table)
		table.ForeignUUID("user_id").Constrained().CascadeOnDelete().Name("passkeys_user_id_fkey")
		table.String("name").Length(64)
		table.String("credential_id").Length(512).Unique()
		table.Text("public_key")
		table.Integer("algorithm")
		table.BigInteger("sign_count").Default(0)
		table.TimestampTZ("last_used_at").Nullable()
		requiredTimestamps(table)

		table.Index("user_id")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "sessions", func(table *schema.Blueprint) {
		table.String("id").Length(128).Primary()
		table.ForeignUUID("user_id").Nullable().Constrained().CascadeOnDelete().Name("sessions_user_id_fkey")
		table.String("ip_address").Length(64).Nullable()
		table.Text("user_agent").Nullable()
		table.Text("payload")
		table.TimestampTZ("last_activity").Index()

		table.Index("user_id")
	}); err != nil {
		return err
	}

	return createTable(ctx, "status_samples", func(table *schema.Blueprint) {
		table.TimestampTZ("bucket_at").Primary()
		table.String("status").Length(16)
		table.JSONB("components").Default(db.Raw("'[]'::jsonb"))
		table.TimestampTZ("checked_at")

		table.Check("status_samples_components_array", "jsonb_typeof(components) = 'array'")
	})
}

func createWorkspaceAccessTables(ctx context.Context) error {
	if err := createTable(ctx, "memberships", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "memberships")
		table.ForeignUUID("user_id").Constrained().RestrictOnDelete().Name("memberships_user_id_fkey")
		table.String("role").Length(16)
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		table.Unique("workspace_id", "user_id")
		table.Index("user_id")
	},
		`CREATE POLICY memberships_own_seats ON memberships FOR SELECT
        USING (user_id = app_user_id() AND deleted_at IS NULL)`,
		`CREATE POLICY memberships_platform ON memberships FOR SELECT
        USING (EXISTS (SELECT 1 FROM users u WHERE u.id = app_platform_user_id()
            AND u.platform_role IS NOT NULL AND u.retired_at IS NULL))`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "invitations", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "invitations")
		table.String("email").Length(256)
		table.String("role").Length(16)
		table.String("token_hash").Length(64).Unique()
		table.ForeignUUID("inviter_id").References("users").RestrictOnDelete().Name("invitations_inviter_id_fkey")
		table.TimestampTZ("expires_at")
		table.TimestampTZ("accepted_at").Nullable()
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		table.Index("workspace_id", "inviter_id")
	},
		`CREATE UNIQUE INDEX invitations_workspace_id_email_pending_unique ON invitations (workspace_id, email)
        WHERE accepted_at IS NULL AND deleted_at IS NULL`,
		`CREATE POLICY invitations_by_token ON invitations FOR SELECT
        USING (token_hash = app_invitation_token() AND deleted_at IS NULL)`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "teams", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "teams")
		table.String("name").Length(64)
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
	},
		`CREATE UNIQUE INDEX teams_workspace_id_name_live_unique ON teams (workspace_id, lower(name)) WHERE deleted_at IS NULL`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "team_members", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "team_members")
		table.UUID("team_id")
		table.UUID("user_id")
		requiredTimestamps(table)

		table.Foreign("workspace_id", "team_id").References("teams", "workspace_id", "id").CascadeOnDelete().Name("team_members_team_id_foreign")
		table.Foreign("workspace_id", "user_id").References("memberships", "workspace_id", "user_id").CascadeOnDelete().Name("team_members_user_id_foreign")
		table.Unique("workspace_id", "team_id", "user_id")
		table.Index("workspace_id", "user_id")
	}); err != nil {
		return err
	}

	if err := execStatements(ctx,
		`CREATE FUNCTION app_can_see(owner uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
        SELECT CASE app_viewer_scope()
            WHEN 'own' THEN owner IS NULL OR owner = app_viewer_id()
            WHEN 'team' THEN owner IS NULL OR owner = app_viewer_id() OR EXISTS (
                SELECT 1 FROM team_members mine JOIN team_members theirs
                    ON theirs.workspace_id = mine.workspace_id AND theirs.team_id = mine.team_id
                    JOIN teams t ON t.workspace_id = mine.workspace_id AND t.id = mine.team_id AND t.deleted_at IS NULL
                WHERE mine.workspace_id = app_workspace_id() AND mine.user_id = app_viewer_id() AND theirs.user_id = owner)
            ELSE true
        END
    $$`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "oauth_clients", func(table *schema.Blueprint) {
		uuidID(table)
		table.String("client_id").Length(2048)
		table.String("name").Length(128)
		table.Text("redirect_uris")
		requiredTimestamps(table)

		table.Unique("client_id").Name("oauth_clients_client_id_key")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "api_tokens", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "api_tokens")
		table.UUID("user_id")
		table.String("name").Length(64)
		table.String("prefix").Length(16)
		table.String("token_hash").Length(64).Unique()
		table.String("ability").Length(16)
		table.TimestampTZ("last_used_at").Nullable()
		table.TimestampTZ("expires_at").Nullable()
		table.TimestampTZ("revoked_at").Nullable()
		table.ForeignUUID("oauth_client_id").Nullable().Constrained().CascadeOnDelete().Name("api_tokens_oauth_client_id_fkey")
		table.String("oauth_resource").Length(2048).Nullable()
		table.String("refresh_hash").Length(64).Nullable()
		table.TimestampTZ("refresh_expires_at").Nullable()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Foreign("workspace_id", "user_id").References("memberships", "workspace_id", "user_id").CascadeOnDelete().Name("api_tokens_user_id_foreign")
		table.Index("workspace_id", "user_id")
	},
		`CREATE POLICY api_tokens_by_hash ON api_tokens FOR SELECT USING (token_hash = app_token_hash())`,
		`CREATE UNIQUE INDEX api_tokens_refresh_hash_unique ON api_tokens (refresh_hash) WHERE refresh_hash IS NOT NULL`,
		`CREATE POLICY api_tokens_by_refresh ON api_tokens FOR SELECT USING (refresh_hash = app_token_hash())`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "oauth_codes", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "oauth_codes")
		table.ForeignUUID("user_id").Constrained().CascadeOnDelete().Name("oauth_codes_user_id_fkey")
		table.ForeignUUID("oauth_client_id").Constrained().CascadeOnDelete().Name("oauth_codes_oauth_client_id_fkey")
		table.String("code_hash").Length(64)
		table.String("redirect_uri").Length(2048)
		table.String("code_challenge").Length(128)
		table.String("ability").Length(16)
		table.String("resource").Length(2048).Nullable()
		table.TimestampTZ("expires_at")
		table.TimestampTZ("used_at").Nullable()
		table.TimestampTZ("created_at")

		table.Unique("code_hash").Name("oauth_codes_code_hash_key")
		workspaceKey(table)
	},
		`CREATE POLICY oauth_codes_by_hash ON oauth_codes FOR SELECT USING (code_hash = app_token_hash())`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "webhook_endpoints", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "webhook_endpoints")
		table.String("url").Length(1024)
		table.String("description").Length(256).Nullable()
		table.String("events").Length(2048)
		table.Text("secret")
		table.ForeignUUID("creator_id").References("users").RestrictOnDelete().Name("webhook_endpoints_creator_id_fkey")
		table.TimestampTZ("disabled_at").Nullable()
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Index("workspace_id", "creator_id")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "billing_events", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "billing_events")
		table.String("kind").Length(32)
		table.String("plan").Length(16).Nullable()
		table.String("billing_cycle").Length(16).Nullable()
		table.BigInteger("amount_minor").Default(0)
		table.String("currency").Length(3).Default("KES")
		table.String("reference").Length(128).Nullable()
		table.Text("note").Nullable()
		table.ForeignUUID("actor_id").Nullable().References("users").NullOnDelete().Name("billing_events_actor_id_fkey")
		table.TimestampTZ("created_at").UseCurrent()

		workspaceKey(table)
		table.Index("workspace_id", "created_at")
	}); err != nil {
		return err
	}

	return createTable(ctx, "imports", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "imports")
		table.String("kind").Length(32)
		table.String("file_name").Length(256)
		table.ForeignUUID("importer_id").References("users").RestrictOnDelete().Name("imports_importer_id_fkey")
		table.Integer("created_count").Default(0)
		table.Integer("updated_count").Default(0)
		table.Integer("skipped_count").Default(0)
		table.TimestampTZ("undone_at").Nullable()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Index("workspace_id", "created_at")
		table.Index("workspace_id", "importer_id")
	})
}
