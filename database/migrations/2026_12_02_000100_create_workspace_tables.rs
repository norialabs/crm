use laravel::db::AnyTransaction;
use laravel::db::sqlx::AssertSqlSafe;

const STATEMENTS: &[&str] = &[
    "CREATE FUNCTION app_workspace_id() RETURNS uuid LANGUAGE sql STABLE
        AS $$ SELECT nullif(current_setting('app.workspace_id', true), '')::uuid $$",
    "CREATE FUNCTION app_user_id() RETURNS uuid LANGUAGE sql STABLE
        AS $$ SELECT nullif(current_setting('app.user_id', true), '')::uuid $$",
    "CREATE FUNCTION app_invitation_token() RETURNS text LANGUAGE sql STABLE
        AS $$ SELECT nullif(current_setting('app.invitation_token', true), '') $$",
    "CREATE TABLE users (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        name varchar(128) NOT NULL,
        email varchar(256) NOT NULL,
        email_verified_at timestamptz,
        password varchar(256),
        remember_token varchar(128),
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE UNIQUE INDEX users_email_unique ON users (email)",
    "CREATE TABLE user_identities (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
        provider varchar(32) NOT NULL,
        subject varchar(256) NOT NULL,
        email varchar(256),
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE UNIQUE INDEX user_identities_provider_subject_unique ON user_identities (provider, subject)",
    "CREATE INDEX user_identities_user_id_index ON user_identities (user_id)",
    "CREATE TABLE sessions (
        id varchar(128) PRIMARY KEY,
        user_id uuid REFERENCES users (id) ON DELETE CASCADE,
        ip_address varchar(64),
        user_agent text,
        payload text NOT NULL,
        last_activity timestamptz NOT NULL
    )",
    "CREATE INDEX sessions_user_id_index ON sessions (user_id)",
    "CREATE INDEX sessions_last_activity_index ON sessions (last_activity)",
    "CREATE TABLE workspaces (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        name varchar(128) NOT NULL,
        slug varchar(64) NOT NULL,
        currency varchar(3) NOT NULL,
        timezone varchar(64) NOT NULL DEFAULT 'Africa/Nairobi',
        telegram_chat varchar(64),
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE UNIQUE INDEX workspaces_slug_unique ON workspaces (slug)",
    "CREATE TABLE memberships (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        user_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        role varchar(16) NOT NULL,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE UNIQUE INDEX memberships_workspace_id_user_id_unique ON memberships (workspace_id, user_id)",
    "CREATE INDEX memberships_user_id_index ON memberships (user_id)",
    "CREATE POLICY memberships_own_seats ON memberships FOR SELECT
        USING (user_id = app_user_id() AND deleted_at IS NULL)",
    "CREATE TABLE invitations (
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
    )",
    "CREATE UNIQUE INDEX invitations_token_hash_unique ON invitations (token_hash)",
    "CREATE UNIQUE INDEX invitations_workspace_id_email_pending_unique ON invitations (workspace_id, email)
        WHERE accepted_at IS NULL AND deleted_at IS NULL",
    "CREATE INDEX invitations_workspace_id_inviter_id_index ON invitations (workspace_id, inviter_id)",
    "CREATE POLICY invitations_by_token ON invitations FOR SELECT
        USING (token_hash = app_invitation_token() AND deleted_at IS NULL)",
    "CREATE TABLE imports (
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
    )",
    "CREATE INDEX imports_workspace_id_created_at_index ON imports (workspace_id, created_at)",
    "CREATE INDEX imports_workspace_id_importer_id_index ON imports (workspace_id, importer_id)",
];

const PROTECTED: &[&str] = &["memberships", "invitations", "imports"];

pub async fn migrate(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    for statement in STATEMENTS {
        tx.query(*statement).statement().await?;
    }

    for table in PROTECTED {
        for statement in [
            format!("ALTER TABLE {table} ENABLE ROW LEVEL SECURITY"),
            format!("ALTER TABLE {table} FORCE ROW LEVEL SECURITY"),
            format!(
                "CREATE POLICY {table}_workspace ON {table}
                    USING (workspace_id = app_workspace_id()) WITH CHECK (workspace_id = app_workspace_id())"
            ),
        ] {
            tx.query(AssertSqlSafe(statement)).statement().await?;
        }
    }

    Ok(())
}
