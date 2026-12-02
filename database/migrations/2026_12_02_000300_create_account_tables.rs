use laravel::db::AnyTransaction;
use laravel::db::sqlx::AssertSqlSafe;

const TABLES: &[&str] = &[
    "CREATE TABLE organizations (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        name varchar(256) NOT NULL,
        website varchar(256),
        email varchar(256),
        phone varchar(16),
        city varchar(128),
        country varchar(2),
        owner_id uuid,
        notes text,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE INDEX organizations_workspace_id_name_index ON organizations (workspace_id, name)",
    "CREATE TABLE partners (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        name varchar(256) NOT NULL,
        status varchar(16) NOT NULL,
        commission_bps integer NOT NULL DEFAULT 0,
        website varchar(256),
        email varchar(256),
        phone varchar(16),
        city varchar(128),
        country varchar(2),
        owner_id uuid,
        joined_on date,
        notes text,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE INDEX partners_workspace_id_name_index ON partners (workspace_id, name)",
    "CREATE INDEX partners_workspace_id_status_index ON partners (workspace_id, status)",
    "CREATE TABLE contacts (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        organization_id uuid,
        partner_id uuid,
        first_name varchar(128) NOT NULL,
        last_name varchar(128),
        job_title varchar(128),
        email varchar(256),
        phone varchar(16),
        owner_id uuid,
        notes text,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE INDEX contacts_workspace_id_first_name_index ON contacts (workspace_id, first_name)",
    "CREATE TABLE partner_products (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        partner_id uuid NOT NULL,
        product_id uuid NOT NULL,
        commission_bps integer,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE UNIQUE INDEX partner_products_workspace_id_partner_id_product_id_unique
        ON partner_products (workspace_id, partner_id, product_id)",
];

const PROTECTED: &[&str] = &["organizations", "partners", "contacts", "partner_products"];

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
