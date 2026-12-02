use laravel::db::AnyTransaction;

const STATEMENTS: &[&str] = &[
    "CREATE FUNCTION app_workspace_id() RETURNS uuid LANGUAGE sql STABLE
        AS $$ SELECT nullif(current_setting('app.workspace_id', true), '')::uuid $$",
    "CREATE FUNCTION app_user_id() RETURNS uuid LANGUAGE sql STABLE
        AS $$ SELECT nullif(current_setting('app.user_id', true), '')::uuid $$",
    "CREATE FUNCTION app_invitation_token() RETURNS text LANGUAGE sql STABLE
        AS $$ SELECT nullif(current_setting('app.invitation_token', true), '') $$",
    "CREATE TABLE workspaces (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        name varchar(128) NOT NULL,
        slug varchar(64) NOT NULL,
        currency varchar(3) NOT NULL,
        timezone varchar(64) NOT NULL DEFAULT 'Africa/Nairobi',
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE UNIQUE INDEX workspaces_slug_unique ON workspaces (slug)",
    "CREATE TABLE memberships (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        user_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        role varchar(16) NOT NULL,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE UNIQUE INDEX memberships_workspace_id_user_id_unique ON memberships (workspace_id, user_id)",
    "CREATE INDEX memberships_user_id_index ON memberships (user_id)",
    "ALTER TABLE memberships ENABLE ROW LEVEL SECURITY",
    "ALTER TABLE memberships FORCE ROW LEVEL SECURITY",
    "CREATE POLICY memberships_workspace ON memberships
        USING (workspace_id = app_workspace_id()) WITH CHECK (workspace_id = app_workspace_id())",
    "CREATE POLICY memberships_own_seats ON memberships FOR SELECT USING (user_id = app_user_id())",
    "CREATE TABLE invitations (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        email varchar(256) NOT NULL,
        role varchar(16) NOT NULL,
        token_hash varchar(64) NOT NULL,
        inviter_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        expires_at timestamptz NOT NULL,
        accepted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE UNIQUE INDEX invitations_token_hash_unique ON invitations (token_hash)",
    "CREATE UNIQUE INDEX invitations_workspace_id_email_pending_unique ON invitations (workspace_id, email)
        WHERE accepted_at IS NULL",
    "CREATE INDEX invitations_workspace_id_inviter_id_index ON invitations (workspace_id, inviter_id)",
    "ALTER TABLE invitations ENABLE ROW LEVEL SECURITY",
    "ALTER TABLE invitations FORCE ROW LEVEL SECURITY",
    "CREATE POLICY invitations_workspace ON invitations
        USING (workspace_id = app_workspace_id()) WITH CHECK (workspace_id = app_workspace_id())",
    "CREATE POLICY invitations_by_token ON invitations FOR SELECT USING (token_hash = app_invitation_token())",
];

pub async fn migrate(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    for statement in STATEMENTS {
        tx.query(*statement).statement().await?;
    }

    Ok(())
}
