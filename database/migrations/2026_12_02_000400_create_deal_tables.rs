use laravel::db::AnyTransaction;
use laravel::db::sqlx::AssertSqlSafe;

const TABLES: &[&str] = &[
    "CREATE TABLE deals (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        pipeline_id uuid NOT NULL,
        pipeline_stage_id uuid NOT NULL,
        title varchar(256) NOT NULL,
        organization_id uuid,
        contact_id uuid,
        partner_id uuid,
        owner_id uuid NOT NULL,
        value_minor bigint NOT NULL DEFAULT 0,
        currency varchar(3) NOT NULL,
        expected_close_on date,
        status varchar(8) NOT NULL DEFAULT 'open',
        stage_entered_at timestamptz NOT NULL,
        closed_at timestamptz,
        lost_reason varchar(256),
        description text,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE INDEX deals_workspace_id_status_closed_at_index ON deals (workspace_id, status, closed_at)",
    "CREATE INDEX deals_workspace_id_expected_close_on_index ON deals (workspace_id, expected_close_on)",
    "CREATE TABLE deal_products (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        deal_id uuid NOT NULL,
        product_id uuid NOT NULL,
        quantity integer NOT NULL DEFAULT 1,
        unit_price_minor bigint NOT NULL,
        currency varchar(3) NOT NULL,
        discount_bps integer NOT NULL DEFAULT 0,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE TABLE deal_stage_changes (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        deal_id uuid NOT NULL,
        from_stage_id uuid,
        to_stage_id uuid NOT NULL,
        from_status varchar(8),
        to_status varchar(8) NOT NULL,
        changer_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        changed_at timestamptz NOT NULL
    )",
    "CREATE INDEX deal_stage_changes_workspace_id_changed_at_index ON deal_stage_changes (workspace_id, changed_at)",
    "CREATE INDEX deal_stage_changes_workspace_id_changer_id_index ON deal_stage_changes (workspace_id, changer_id)",
    "CREATE TABLE commissions (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        partner_id uuid NOT NULL,
        deal_id uuid NOT NULL,
        base_minor bigint NOT NULL,
        rate_bps integer NOT NULL,
        amount_minor bigint NOT NULL,
        currency varchar(3) NOT NULL,
        status varchar(16) NOT NULL DEFAULT 'accrued',
        reference varchar(128),
        approved_at timestamptz,
        paid_at timestamptz,
        voided_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL
    )",
    "CREATE UNIQUE INDEX commissions_workspace_id_deal_id_live_unique ON commissions (workspace_id, deal_id)
        WHERE status <> 'void'",
    "CREATE INDEX commissions_workspace_id_status_index ON commissions (workspace_id, status)",
];

const PROTECTED: &[&str] = &["deals", "deal_products", "deal_stage_changes", "commissions"];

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
