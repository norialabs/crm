use laravel::db::AnyTransaction;
use laravel::db::sqlx::AssertSqlSafe;

const STATEMENTS: &[&str] = &[
    "CREATE TABLE products (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        name varchar(128) NOT NULL,
        code varchar(32) NOT NULL,
        description text,
        price_minor bigint NOT NULL DEFAULT 0,
        currency varchar(3) NOT NULL,
        billing_period varchar(16) NOT NULL,
        import_id uuid,
        archived_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT products_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT products_price_minor_bounds CHECK (price_minor BETWEEN 0 AND 1000000000000000),
        CONSTRAINT products_import_id_foreign FOREIGN KEY (workspace_id, import_id)
            REFERENCES imports (workspace_id, id) ON DELETE SET NULL (import_id)
    )",
    "CREATE INDEX products_workspace_id_import_id_index ON products (workspace_id, import_id)",
    "CREATE UNIQUE INDEX products_workspace_id_code_unique ON products (workspace_id, code)",
    "CREATE INDEX products_workspace_id_name_index ON products (workspace_id, name)",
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
        import_id uuid,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT organizations_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT organizations_owner_id_foreign FOREIGN KEY (workspace_id, owner_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE SET NULL (owner_id),
        CONSTRAINT organizations_import_id_foreign FOREIGN KEY (workspace_id, import_id)
            REFERENCES imports (workspace_id, id) ON DELETE SET NULL (import_id)
    )",
    "CREATE INDEX organizations_workspace_id_import_id_index ON organizations (workspace_id, import_id)",
    "CREATE INDEX organizations_workspace_id_name_index ON organizations (workspace_id, name)",
    "CREATE INDEX organizations_workspace_id_owner_id_index ON organizations (workspace_id, owner_id)",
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
        import_id uuid,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT partners_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT partners_owner_id_foreign FOREIGN KEY (workspace_id, owner_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE SET NULL (owner_id),
        CONSTRAINT partners_commission_bps_range CHECK (commission_bps BETWEEN 0 AND 10000),
        CONSTRAINT partners_import_id_foreign FOREIGN KEY (workspace_id, import_id)
            REFERENCES imports (workspace_id, id) ON DELETE SET NULL (import_id)
    )",
    "CREATE INDEX partners_workspace_id_import_id_index ON partners (workspace_id, import_id)",
    "CREATE INDEX partners_workspace_id_name_index ON partners (workspace_id, name)",
    "CREATE INDEX partners_workspace_id_status_index ON partners (workspace_id, status)",
    "CREATE INDEX partners_workspace_id_owner_id_index ON partners (workspace_id, owner_id)",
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
        import_id uuid,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT contacts_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT contacts_organization_id_foreign FOREIGN KEY (workspace_id, organization_id)
            REFERENCES organizations (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT contacts_partner_id_foreign FOREIGN KEY (workspace_id, partner_id)
            REFERENCES partners (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT contacts_owner_id_foreign FOREIGN KEY (workspace_id, owner_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE SET NULL (owner_id),
        CONSTRAINT contacts_import_id_foreign FOREIGN KEY (workspace_id, import_id)
            REFERENCES imports (workspace_id, id) ON DELETE SET NULL (import_id)
    )",
    "CREATE INDEX contacts_workspace_id_import_id_index ON contacts (workspace_id, import_id)",
    "CREATE INDEX contacts_workspace_id_first_name_index ON contacts (workspace_id, first_name)",
    "CREATE INDEX contacts_workspace_id_organization_id_index ON contacts (workspace_id, organization_id)",
    "CREATE INDEX contacts_workspace_id_partner_id_index ON contacts (workspace_id, partner_id)",
    "CREATE INDEX contacts_workspace_id_owner_id_index ON contacts (workspace_id, owner_id)",
    "CREATE TABLE partner_products (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        partner_id uuid NOT NULL,
        product_id uuid NOT NULL,
        commission_bps integer,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT partner_products_partner_id_foreign FOREIGN KEY (workspace_id, partner_id)
            REFERENCES partners (workspace_id, id) ON DELETE CASCADE,
        CONSTRAINT partner_products_product_id_foreign FOREIGN KEY (workspace_id, product_id)
            REFERENCES products (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT partner_products_commission_bps_range CHECK (commission_bps BETWEEN 0 AND 10000)
    )",
    "CREATE UNIQUE INDEX partner_products_workspace_id_partner_id_product_id_unique
        ON partner_products (workspace_id, partner_id, product_id) WHERE deleted_at IS NULL",
    "CREATE INDEX partner_products_workspace_id_partner_id_index ON partner_products (workspace_id, partner_id)",
    "CREATE INDEX partner_products_workspace_id_product_id_index ON partner_products (workspace_id, product_id)",
];

const PROTECTED: &[&str] = &["products", "organizations", "partners", "contacts", "partner_products"];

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
