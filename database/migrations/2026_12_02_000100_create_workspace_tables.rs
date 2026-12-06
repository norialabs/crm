use laravel::db::AnyTransaction;

use crate::schema::{self, TableExt, rls};

pub async fn migrate(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    create_context_functions(tx).await?;
    create_workspaces_and_users(tx).await?;
    create_tenancy_and_access_tables(tx).await?;

    rls::protect_many(
        tx,
        &[
            "memberships",
            "invitations",
            "teams",
            "team_members",
            "api_tokens",
            "webhook_endpoints",
            "imports",
            "oauth_codes",
        ],
    )
    .await
}

async fn create_context_functions(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    for sql in [
        r#"CREATE FUNCTION app_workspace_id() RETURNS uuid LANGUAGE sql STABLE
            AS $$ SELECT nullif(current_setting('app.workspace_id', true), '')::uuid $$"#,
        r#"CREATE FUNCTION app_user_id() RETURNS uuid LANGUAGE sql STABLE
            AS $$ SELECT nullif(current_setting('app.user_id', true), '')::uuid $$"#,
        r#"CREATE FUNCTION app_invitation_token() RETURNS text LANGUAGE sql STABLE
            AS $$ SELECT nullif(current_setting('app.invitation_token', true), '') $$"#,
        r#"CREATE FUNCTION app_viewer_id() RETURNS uuid LANGUAGE sql STABLE
            AS $$ SELECT nullif(current_setting('app.viewer_id', true), '')::uuid $$"#,
        r#"CREATE FUNCTION app_viewer_scope() RETURNS text LANGUAGE sql STABLE
            AS $$ SELECT coalesce(nullif(current_setting('app.viewer_scope', true), ''), 'everyone') $$"#,
        r#"CREATE FUNCTION app_token_hash() RETURNS text LANGUAGE sql STABLE
            AS $$ SELECT nullif(current_setting('app.token_hash', true), '') $$"#,
        r#"CREATE FUNCTION app_platform_user_id() RETURNS uuid LANGUAGE sql STABLE
            AS $$ SELECT nullif(current_setting('app.platform_user_id', true), '')::uuid $$"#,
    ] {
        schema::exec(tx, sql).await?;
    }

    Ok(())
}

async fn create_workspaces_and_users(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    tx.schema()
        .create("workspaces", |table| {
            table.uuid_id();
            table.string("name").length(128);
            table.string("slug").length(64).unique();
            table.string("currency").length(3);
            table.string("timezone").length(64).default("Africa/Nairobi");
            table.string("telegram_chat").length(64).nullable();
            table.integer("telegram_deals_topic").nullable();
            table.integer("telegram_partners_topic").nullable();
            table.integer("telegram_commissions_topic").nullable();
            table.integer("telegram_team_topic").nullable();
            table.integer("telegram_automations_topic").nullable();
            table.string("member_visibility").length(16).default("everyone");
            table.integer("tax_bps").default(0);
            table.text("quote_terms").nullable();
            table.integer("last_quote_number").default(0);
            table.text("reach_signing_secret").nullable();
            table.boolean("ai_enabled").default(false);
            table.string("ai_provider").length(16).default("openrouter");
            table.text("ai_openrouter_key").nullable();
            table.text("ai_anthropic_key").nullable();
            table.text("ai_openai_key").nullable();
            table.string("ai_model").length(64).nullable();
            table.string("ai_quick_model").length(64).nullable();
            table.boolean("ai_applies_changes").default(false);
            table.boolean("ai_sends_messages").default(false);
            table.big_integer("ai_budget_minor").nullable();
            table.string("ai_budget_currency").length(3).default("USD");
            table.integer("places_monthly_limit").nullable();
            table.integer("places_used").default(0);
            table.string("places_month").length(8).nullable();
            table.text("ideal_customer").nullable();
            table.string("brand_color").length(8).nullable();
            table.string("logo_path").length(512).nullable();
            table.integer("quote_approval_bps").nullable();
            table.integer("message_retention_days").nullable();
            table.boolean("outreach_needs_consent").default(false);
            table.integer("outreach_follow_up_days").default(3);
            table.integer("outreach_close_days").default(7);
            table.boolean("outreach_lose_deals").default(true);
            table.text("outreach_opt_out_words").nullable();
            table.boolean("partners_enabled").default(false);
            table.boolean("sms_alerts").default(false);
            table.boolean("whatsapp_alerts").default(false);
            table.timestamp("deletion_requested_at").nullable();
            table.timestamp("suspended_at").nullable();
            table.required_timestamps();
        })
        .await?;

    schema::check(tx, "workspaces", "workspaces_quote_approval_bps_check", "quote_approval_bps BETWEEN 0 AND 10000").await?;
    schema::check(tx, "workspaces", "workspaces_tax_bps_range", "tax_bps BETWEEN 0 AND 10000").await?;
    schema::check(tx, "workspaces", "workspaces_message_retention_days_range", "message_retention_days BETWEEN 30 AND 3650").await?;
    schema::check(
        tx,
        "workspaces",
        "workspaces_outreach_days_range",
        "outreach_follow_up_days BETWEEN 1 AND 365 AND outreach_close_days BETWEEN 1 AND 3650",
    )
    .await?;
    schema::check(
        tx,
        "workspaces",
        "workspaces_telegram_topics_range",
        "telegram_deals_topic > 1 AND telegram_partners_topic > 1 AND telegram_commissions_topic > 1 \
         AND telegram_team_topic > 1 AND telegram_automations_topic > 1",
    )
    .await?;

    tx.schema()
        .create("users", |table| {
            table.uuid_id();
            table.string("name").length(128);
            table.string("email").length(256).unique();
            table.timestamp("email_verified_at").nullable();
            table.string("phone").length(16).nullable();
            table.string("avatar_path").length(256).nullable();
            table.string("password").length(256).nullable();
            table.string("remember_token").length(128).nullable();
            table.text("two_factor_secret").nullable();
            table.text("two_factor_recovery_codes").nullable();
            table.timestamp("two_factor_confirmed_at").nullable();
            table.big_integer("two_factor_last_step").nullable();
            table
                .foreign_uuid("current_workspace_id")
                .nullable()
                .references("workspaces")
                .null_on_delete();
            table.string("telegram_chat").length(32).nullable();
            table.string("whatsapp_phone").length(16).nullable();
            table.string("platform_role").length(16).nullable();
            table.timestamp("retired_at").nullable();
            table.required_timestamps();

            table.index("current_workspace_id");
        })
        .await?;

    schema::unique_index(tx, "users_telegram_chat_unique", "users", "telegram_chat", Some("telegram_chat IS NOT NULL")).await?;
    schema::unique_index(tx, "users_whatsapp_phone_unique", "users", "whatsapp_phone", Some("whatsapp_phone IS NOT NULL")).await?;

    tx.schema()
        .create("user_identities", |table| {
            table.uuid_id();
            table.foreign_uuid("user_id").references("users").cascade_on_delete();
            table.string("provider").length(32);
            table.string("subject").length(256);
            table.string("email").length(256).nullable();
            table.required_timestamps();

            table.unique(["provider", "subject"]);
            table.index("user_id");
        })
        .await?;

    tx.schema()
        .create("passkeys", |table| {
            table.uuid_id();
            table.foreign_uuid("user_id").references("users").cascade_on_delete();
            table.string("name").length(64);
            table.string("credential_id").length(512).unique();
            table.text("public_key");
            table.integer("algorithm");
            table.big_integer("sign_count").default(0);
            table.timestamp("last_used_at").nullable();
            table.required_timestamps();

            table.index("user_id");
        })
        .await?;

    tx.schema()
        .create("sessions", |table| {
            table.string("id").length(128).primary();
            table.foreign_uuid("user_id").nullable().references("users").cascade_on_delete();
            table.string("ip_address").length(64).nullable();
            table.text("user_agent").nullable();
            table.text("payload");
            table.timestamp("last_activity").index();

            table.index("user_id");
        })
        .await?;

    Ok(())
}

async fn create_tenancy_and_access_tables(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    tx.schema()
        .create("memberships", |table| {
            table.uuid_id();
            table.workspace_id();
            table.foreign_uuid("user_id").references("users").restrict_on_delete();
            table.string("role").length(16);
            table.soft_deletes();
            table.required_timestamps();

            table.unique(["workspace_id", "user_id"]);
            table.index("user_id");
        })
        .await?;

    schema::convert_table_timestamps_to_tz(tx, "users").await?;
    schema::convert_table_timestamps_to_tz(tx, "memberships").await?;
    rls::policy(
        tx,
        "memberships",
        "memberships_own_seats",
        "FOR SELECT USING (user_id = app_user_id() AND deleted_at IS NULL)",
    )
    .await?;
    rls::policy(
        tx,
        "memberships",
        "memberships_platform",
        "FOR SELECT USING (EXISTS (SELECT 1 FROM users u WHERE u.id = app_platform_user_id() \
         AND u.platform_role IS NOT NULL AND u.retired_at IS NULL))",
    )
    .await?;

    tx.schema()
        .create("invitations", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("email").length(256);
            table.string("role").length(16);
            table.string("token_hash").length(64).unique();
            table.foreign_uuid("inviter_id").references("users").restrict_on_delete();
            table.timestamp("expires_at");
            table.timestamp("accepted_at").nullable();
            table.soft_deletes();
            table.required_timestamps();

            table.index(["workspace_id", "inviter_id"]);
        })
        .await?;

    schema::unique_index(
        tx,
        "invitations_workspace_id_email_pending_unique",
        "invitations",
        "workspace_id, email",
        Some("accepted_at IS NULL AND deleted_at IS NULL"),
    )
    .await?;
    schema::convert_table_timestamps_to_tz(tx, "invitations").await?;
    rls::policy(
        tx,
        "invitations",
        "invitations_by_token",
        "FOR SELECT USING (token_hash = app_invitation_token() AND deleted_at IS NULL)",
    )
    .await?;

    tx.schema()
        .create("teams", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("name").length(64);
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
        })
        .await?;

    schema::unique_index(
        tx,
        "teams_workspace_id_name_live_unique",
        "teams",
        "workspace_id, lower(name)",
        Some("deleted_at IS NULL"),
    )
    .await?;

    tx.schema()
        .create("team_members", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("team_id");
            table.uuid("user_id");
            table.required_timestamps();

            table
                .foreign(["workspace_id", "team_id"])
                .references("teams", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("team_members_team_id_foreign");
            table
                .foreign(["workspace_id", "user_id"])
                .references("memberships", ["workspace_id", "user_id"])
                .cascade_on_delete()
                .name("team_members_user_id_foreign");

            table.unique(["workspace_id", "team_id", "user_id"]);
            table.index(["workspace_id", "user_id"]);
        })
        .await?;

    schema::exec(
        tx,
        r#"CREATE FUNCTION app_can_see(owner uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
            SELECT CASE app_viewer_scope()
                WHEN 'own' THEN owner IS NULL OR owner = app_viewer_id()
                WHEN 'team' THEN owner IS NULL OR owner = app_viewer_id() OR EXISTS (
                    SELECT 1 FROM team_members mine JOIN team_members theirs
                        ON theirs.workspace_id = mine.workspace_id AND theirs.team_id = mine.team_id
                        JOIN teams t ON t.workspace_id = mine.workspace_id AND t.id = mine.team_id AND t.deleted_at IS NULL
                    WHERE mine.workspace_id = app_workspace_id() AND mine.user_id = app_viewer_id() AND theirs.user_id = owner)
                ELSE true
            END
        $$"#,
    )
    .await?;

    tx.schema()
        .create("oauth_clients", |table| {
            table.uuid_id();
            table.string("client_id").length(2048).unique();
            table.string("name").length(128);
            table.text("redirect_uris");
            table.required_timestamps();
        })
        .await?;

    tx.schema()
        .create("api_tokens", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("user_id");
            table.string("name").length(64);
            table.string("prefix").length(16);
            table.string("token_hash").length(64).unique();
            table.string("ability").length(16);
            table.timestamp("last_used_at").nullable();
            table.timestamp("expires_at").nullable();
            table.timestamp("revoked_at").nullable();
            table
                .foreign_uuid("oauth_client_id")
                .nullable()
                .references("oauth_clients")
                .cascade_on_delete();
            table.string("oauth_resource").length(2048).nullable();
            table.string("refresh_hash").length(64).nullable();
            table.timestamp("refresh_expires_at").nullable();
            table.required_timestamps();

            table.workspace_key();
            table
                .foreign(["workspace_id", "user_id"])
                .references("memberships", ["workspace_id", "user_id"])
                .cascade_on_delete()
                .name("api_tokens_user_id_foreign");
            table.index(["workspace_id", "user_id"]);
        })
        .await?;

    schema::unique_index(
        tx,
        "api_tokens_refresh_hash_unique",
        "api_tokens",
        "refresh_hash",
        Some("refresh_hash IS NOT NULL"),
    )
    .await?;
    rls::policy(tx, "api_tokens", "api_tokens_by_hash", "FOR SELECT USING (token_hash = app_token_hash())").await?;
    rls::policy(tx, "api_tokens", "api_tokens_by_refresh", "FOR SELECT USING (refresh_hash = app_token_hash())").await?;

    tx.schema()
        .create("oauth_codes", |table| {
            table.uuid_id();
            table.workspace_id();
            table.foreign_uuid("user_id").references("users").cascade_on_delete();
            table.foreign_uuid("oauth_client_id").references("oauth_clients").cascade_on_delete();
            table.string("code_hash").length(64).unique();
            table.string("redirect_uri").length(2048);
            table.string("code_challenge").length(128);
            table.string("ability").length(16);
            table.string("resource").length(2048).nullable();
            table.timestamp("expires_at");
            table.timestamp("used_at").nullable();
            table.timestamp("created_at");

            table.workspace_key();
        })
        .await?;

    rls::policy(tx, "oauth_codes", "oauth_codes_by_hash", "FOR SELECT USING (code_hash = app_token_hash())").await?;

    tx.schema()
        .create("webhook_endpoints", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("url").length(1024);
            table.string("description").length(256).nullable();
            table.string("events").length(2048);
            table.text("secret");
            table.foreign_uuid("creator_id").references("users").restrict_on_delete();
            table.timestamp("disabled_at").nullable();
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table.index(["workspace_id", "creator_id"]);
        })
        .await?;

    tx.schema()
        .create("imports", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("kind").length(32);
            table.string("file_name").length(256);
            table.foreign_uuid("importer_id").references("users").restrict_on_delete();
            table.integer("created_count").default(0);
            table.integer("updated_count").default(0);
            table.integer("skipped_count").default(0);
            table.timestamp("undone_at").nullable();
            table.required_timestamps();

            table.workspace_key();
            table.index(["workspace_id", "created_at"]);
            table.index(["workspace_id", "importer_id"]);
        })
        .await?;

    Ok(())
}
