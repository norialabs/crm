use laravel::db::AnyTransaction;

const STATEMENTS: &[&str] = &[
    "CREATE TABLE activities (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        kind varchar(16) NOT NULL,
        subject varchar(256) NOT NULL,
        body text,
        due_at timestamptz,
        completed_at timestamptz,
        assignee_id uuid,
        creator_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        deal_id uuid,
        organization_id uuid,
        contact_id uuid,
        partner_id uuid,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE INDEX activities_workspace_id_assignee_id_due_at_index
        ON activities (workspace_id, assignee_id, due_at) WHERE completed_at IS NULL AND deleted_at IS NULL",
    "CREATE INDEX activities_workspace_id_creator_id_index ON activities (workspace_id, creator_id)",
    "ALTER TABLE activities ENABLE ROW LEVEL SECURITY",
    "ALTER TABLE activities FORCE ROW LEVEL SECURITY",
    "CREATE POLICY activities_workspace ON activities
        USING (workspace_id = app_workspace_id()) WITH CHECK (workspace_id = app_workspace_id())",
];

pub async fn migrate(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    for statement in STATEMENTS {
        tx.query(*statement).statement().await?;
    }

    Ok(())
}
