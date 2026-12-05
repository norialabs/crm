package migrations

import "context"

func createWorkspaceTables(ctx context.Context) error {
	return run(ctx, []string{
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
		`CREATE TABLE workspaces (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        name varchar(128) NOT NULL,
        slug varchar(64) NOT NULL,
        currency varchar(3) NOT NULL,
        timezone varchar(64) NOT NULL DEFAULT 'Africa/Nairobi',
        telegram_chat varchar(64),
        telegram_deals_topic integer,
        telegram_partners_topic integer,
        telegram_commissions_topic integer,
        telegram_team_topic integer,
        telegram_automations_topic integer,
        member_visibility varchar(16) NOT NULL DEFAULT 'everyone',
        tax_bps integer NOT NULL DEFAULT 0,
        quote_terms text,
        last_quote_number integer NOT NULL DEFAULT 0,
        reach_signing_secret text,
        ai_enabled boolean NOT NULL DEFAULT false,
        ai_provider varchar(16) NOT NULL DEFAULT 'openrouter',
        ai_openrouter_key text,
        ai_anthropic_key text,
        ai_openai_key text,
        ai_model varchar(64),
        ai_quick_model varchar(64),
        ai_applies_changes boolean NOT NULL DEFAULT false,
        ai_sends_messages boolean NOT NULL DEFAULT false,
        ai_budget_minor bigint,
        ai_budget_currency varchar(3) NOT NULL DEFAULT 'USD',
        places_monthly_limit integer,
        places_used integer NOT NULL DEFAULT 0,
        places_month varchar(8),
        ideal_customer text,
        brand_color varchar(8),
        logo_path varchar(512),
        quote_approval_bps integer CHECK (quote_approval_bps BETWEEN 0 AND 10000),
        message_retention_days integer,
        outreach_needs_consent boolean NOT NULL DEFAULT false,
        outreach_follow_up_days integer NOT NULL DEFAULT 3,
        outreach_close_days integer NOT NULL DEFAULT 7,
        outreach_lose_deals boolean NOT NULL DEFAULT true,
        outreach_opt_out_words text,
        partners_enabled boolean NOT NULL DEFAULT false,
        sms_alerts boolean NOT NULL DEFAULT false,
        whatsapp_alerts boolean NOT NULL DEFAULT false,
        deletion_requested_at timestamptz,
        suspended_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT workspaces_tax_bps_range CHECK (tax_bps BETWEEN 0 AND 10000),
        CONSTRAINT workspaces_message_retention_days_range CHECK (message_retention_days BETWEEN 30 AND 3650),
        CONSTRAINT workspaces_outreach_days_range CHECK (outreach_follow_up_days BETWEEN 1 AND 365
            AND outreach_close_days BETWEEN 1 AND 3650),
        CONSTRAINT workspaces_telegram_topics_range CHECK (
            telegram_deals_topic > 1 AND telegram_partners_topic > 1 AND telegram_commissions_topic > 1
            AND telegram_team_topic > 1 AND telegram_automations_topic > 1)
    )`,
		`CREATE UNIQUE INDEX workspaces_slug_unique ON workspaces (slug)`,
		`CREATE TABLE users (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        name varchar(128) NOT NULL,
        email varchar(256) NOT NULL,
        email_verified_at timestamptz,
        phone varchar(16),
        avatar_path varchar(256),
        password varchar(256),
        remember_token varchar(128),
        two_factor_secret text,
        two_factor_recovery_codes text,
        two_factor_confirmed_at timestamptz,
        two_factor_last_step bigint,
        current_workspace_id uuid REFERENCES workspaces (id) ON DELETE SET NULL,
        telegram_chat varchar(32),
        whatsapp_phone varchar(16),
        platform_role varchar(16),
        retired_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )`,
		`CREATE UNIQUE INDEX users_email_unique ON users (email)`,
		`CREATE INDEX users_current_workspace_id_index ON users (current_workspace_id)`,
		`CREATE UNIQUE INDEX users_telegram_chat_unique ON users (telegram_chat) WHERE telegram_chat IS NOT NULL`,
		`CREATE UNIQUE INDEX users_whatsapp_phone_unique ON users (whatsapp_phone) WHERE whatsapp_phone IS NOT NULL`,
		`CREATE TABLE user_identities (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
        provider varchar(32) NOT NULL,
        subject varchar(256) NOT NULL,
        email varchar(256),
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )`,
		`CREATE UNIQUE INDEX user_identities_provider_subject_unique ON user_identities (provider, subject)`,
		`CREATE INDEX user_identities_user_id_index ON user_identities (user_id)`,
		`CREATE TABLE passkeys (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
        name varchar(64) NOT NULL,
        credential_id varchar(512) NOT NULL,
        public_key text NOT NULL,
        algorithm integer NOT NULL,
        sign_count bigint NOT NULL DEFAULT 0,
        last_used_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )`,
		`CREATE UNIQUE INDEX passkeys_credential_id_unique ON passkeys (credential_id)`,
		`CREATE INDEX passkeys_user_id_index ON passkeys (user_id)`,
		`CREATE TABLE sessions (
        id varchar(128) PRIMARY KEY,
        user_id uuid REFERENCES users (id) ON DELETE CASCADE,
        ip_address varchar(64),
        user_agent text,
        payload text NOT NULL,
        last_activity timestamptz NOT NULL
    )`,
		`CREATE INDEX sessions_user_id_index ON sessions (user_id)`,
		`CREATE INDEX sessions_last_activity_index ON sessions (last_activity)`,
		`CREATE TABLE memberships (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        user_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        role varchar(16) NOT NULL,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )`,
		`CREATE UNIQUE INDEX memberships_workspace_id_user_id_unique ON memberships (workspace_id, user_id)`,
		`CREATE INDEX memberships_user_id_index ON memberships (user_id)`,
		`CREATE POLICY memberships_own_seats ON memberships FOR SELECT
        USING (user_id = app_user_id() AND deleted_at IS NULL)`,
		`CREATE POLICY memberships_platform ON memberships FOR SELECT
        USING (EXISTS (SELECT 1 FROM users u WHERE u.id = app_platform_user_id()
            AND u.platform_role IS NOT NULL AND u.retired_at IS NULL))`,
		`CREATE TABLE invitations (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        email varchar(256) NOT NULL,
        role varchar(16) NOT NULL,
        token_hash varchar(64) NOT NULL,
        inviter_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        expires_at timestamptz NOT NULL,
        accepted_at timestamptz,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )`,
		`CREATE UNIQUE INDEX invitations_token_hash_unique ON invitations (token_hash)`,
		`CREATE UNIQUE INDEX invitations_workspace_id_email_pending_unique ON invitations (workspace_id, email)
        WHERE accepted_at IS NULL AND deleted_at IS NULL`,
		`CREATE INDEX invitations_workspace_id_inviter_id_index ON invitations (workspace_id, inviter_id)`,
		`CREATE POLICY invitations_by_token ON invitations FOR SELECT
        USING (token_hash = app_invitation_token() AND deleted_at IS NULL)`,
		`CREATE TABLE teams (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        name varchar(64) NOT NULL,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT teams_workspace_id_id_unique UNIQUE (workspace_id, id)
    )`,
		`CREATE UNIQUE INDEX teams_workspace_id_name_live_unique ON teams (workspace_id, lower(name)) WHERE deleted_at IS NULL`,
		`CREATE TABLE team_members (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        team_id uuid NOT NULL,
        user_id uuid NOT NULL,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT team_members_team_id_foreign FOREIGN KEY (workspace_id, team_id)
            REFERENCES teams (workspace_id, id) ON DELETE CASCADE,
        CONSTRAINT team_members_user_id_foreign FOREIGN KEY (workspace_id, user_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE CASCADE
    )`,
		`CREATE UNIQUE INDEX team_members_workspace_id_team_id_user_id_unique ON team_members (workspace_id, team_id, user_id)`,
		`CREATE INDEX team_members_workspace_id_user_id_index ON team_members (workspace_id, user_id)`,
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
		`CREATE TABLE oauth_clients (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        client_id varchar(2048) NOT NULL UNIQUE,
        name varchar(128) NOT NULL,
        redirect_uris text NOT NULL,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )`,
		`CREATE TABLE api_tokens (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        user_id uuid NOT NULL,
        name varchar(64) NOT NULL,
        prefix varchar(16) NOT NULL,
        token_hash varchar(64) NOT NULL,
        ability varchar(16) NOT NULL,
        last_used_at timestamptz,
        expires_at timestamptz,
        revoked_at timestamptz,
        oauth_client_id uuid REFERENCES oauth_clients (id) ON DELETE CASCADE,
        oauth_resource varchar(2048),
        refresh_hash varchar(64),
        refresh_expires_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT api_tokens_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT api_tokens_user_id_foreign FOREIGN KEY (workspace_id, user_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE CASCADE
    )`,
		`CREATE UNIQUE INDEX api_tokens_token_hash_unique ON api_tokens (token_hash)`,
		`CREATE INDEX api_tokens_workspace_id_user_id_index ON api_tokens (workspace_id, user_id)`,
		`CREATE POLICY api_tokens_by_hash ON api_tokens FOR SELECT USING (token_hash = app_token_hash())`,
		`CREATE UNIQUE INDEX api_tokens_refresh_hash_unique ON api_tokens (refresh_hash) WHERE refresh_hash IS NOT NULL`,
		`CREATE POLICY api_tokens_by_refresh ON api_tokens FOR SELECT USING (refresh_hash = app_token_hash())`,
		`CREATE TABLE oauth_codes (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
        oauth_client_id uuid NOT NULL REFERENCES oauth_clients (id) ON DELETE CASCADE,
        code_hash varchar(64) NOT NULL UNIQUE,
        redirect_uri varchar(2048) NOT NULL,
        code_challenge varchar(128) NOT NULL,
        ability varchar(16) NOT NULL,
        resource varchar(2048),
        expires_at timestamptz NOT NULL,
        used_at timestamptz,
        created_at timestamptz NOT NULL,
        CONSTRAINT oauth_codes_workspace_id_id_unique UNIQUE (workspace_id, id)
    )`,
		`CREATE POLICY oauth_codes_by_hash ON oauth_codes FOR SELECT USING (code_hash = app_token_hash())`,
		`CREATE TABLE webhook_endpoints (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        url varchar(1024) NOT NULL,
        description varchar(256),
        events varchar(2048) NOT NULL,
        secret text NOT NULL,
        creator_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        disabled_at timestamptz,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT webhook_endpoints_workspace_id_id_unique UNIQUE (workspace_id, id)
    )`,
		`CREATE INDEX webhook_endpoints_workspace_id_creator_id_index ON webhook_endpoints (workspace_id, creator_id)`,
		`CREATE TABLE imports (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        kind varchar(32) NOT NULL,
        file_name varchar(256) NOT NULL,
        importer_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        created_count integer NOT NULL DEFAULT 0,
        updated_count integer NOT NULL DEFAULT 0,
        skipped_count integer NOT NULL DEFAULT 0,
        undone_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT imports_workspace_id_id_unique UNIQUE (workspace_id, id)
    )`,
		`CREATE INDEX imports_workspace_id_created_at_index ON imports (workspace_id, created_at)`,
		`CREATE INDEX imports_workspace_id_importer_id_index ON imports (workspace_id, importer_id)`,
	}, "memberships", "invitations", "teams", "team_members", "api_tokens", "webhook_endpoints", "imports", "oauth_codes")
}
