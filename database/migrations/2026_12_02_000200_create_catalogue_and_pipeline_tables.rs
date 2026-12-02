use laravel::db::AnyTransaction;
use laravel::db::sqlx::AssertSqlSafe;

const TABLES: &[&str] = &[
    "CREATE TABLE products (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        name varchar(128) NOT NULL,
        code varchar(32) NOT NULL,
        description text,
        price_minor bigint NOT NULL DEFAULT 0,
        currency varchar(3) NOT NULL,
        billing_period varchar(16) NOT NULL,
        archived_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE UNIQUE INDEX products_workspace_id_code_unique ON products (workspace_id, code)",
    "CREATE INDEX products_workspace_id_name_index ON products (workspace_id, name)",
    "CREATE TABLE pipelines (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        name varchar(128) NOT NULL,
        position integer NOT NULL DEFAULT 0,
        archived_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE INDEX pipelines_workspace_id_position_index ON pipelines (workspace_id, position)",
    "CREATE TABLE pipeline_stages (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        pipeline_id uuid NOT NULL,
        name varchar(64) NOT NULL,
        position integer NOT NULL DEFAULT 0,
        probability smallint NOT NULL DEFAULT 0,
        rot_days smallint,
        archived_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE INDEX pipeline_stages_workspace_id_pipeline_id_position_index
        ON pipeline_stages (workspace_id, pipeline_id, position)",
];

const PROTECTED: &[&str] = &["products", "pipelines", "pipeline_stages"];

pub async fn migrate(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    for statement in TABLES {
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
