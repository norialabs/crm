use laravel::db::AnyTransaction;
use laravel::db::sqlx::AssertSqlSafe;

const STATEMENTS: &[&str] = &[
    "CREATE TABLE pipelines (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        name varchar(128) NOT NULL,
        position integer NOT NULL DEFAULT 0,
        archived_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT pipelines_workspace_id_id_unique UNIQUE (workspace_id, id)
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
        updated_at timestamptz NOT NULL,
        CONSTRAINT pipeline_stages_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT pipeline_stages_workspace_id_pipeline_id_id_unique UNIQUE (workspace_id, pipeline_id, id),
        CONSTRAINT pipeline_stages_pipeline_id_foreign FOREIGN KEY (workspace_id, pipeline_id)
            REFERENCES pipelines (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT pipeline_stages_probability_range CHECK (probability BETWEEN 0 AND 100),
        CONSTRAINT pipeline_stages_rot_days_positive CHECK (rot_days > 0)
    )",
    "CREATE INDEX pipeline_stages_workspace_id_pipeline_id_index ON pipeline_stages (workspace_id, pipeline_id)",
    "CREATE INDEX pipeline_stages_workspace_id_pipeline_id_position_index
        ON pipeline_stages (workspace_id, pipeline_id, position)",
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
        import_id uuid,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT deals_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT deals_pipeline_id_foreign FOREIGN KEY (workspace_id, pipeline_id)
            REFERENCES pipelines (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT deals_pipeline_id_pipeline_stage_id_foreign FOREIGN KEY (workspace_id, pipeline_id, pipeline_stage_id)
            REFERENCES pipeline_stages (workspace_id, pipeline_id, id) ON DELETE RESTRICT,
        CONSTRAINT deals_organization_id_foreign FOREIGN KEY (workspace_id, organization_id)
            REFERENCES organizations (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT deals_contact_id_foreign FOREIGN KEY (workspace_id, contact_id)
            REFERENCES contacts (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT deals_partner_id_foreign FOREIGN KEY (workspace_id, partner_id)
            REFERENCES partners (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT deals_owner_id_foreign FOREIGN KEY (workspace_id, owner_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE RESTRICT,
        CONSTRAINT deals_value_minor_bounds CHECK (value_minor BETWEEN 0 AND 1000000000000000),
        CONSTRAINT deals_import_id_foreign FOREIGN KEY (workspace_id, import_id)
            REFERENCES imports (workspace_id, id) ON DELETE SET NULL (import_id)
    )",
    "CREATE INDEX deals_workspace_id_import_id_index ON deals (workspace_id, import_id)",
    "CREATE INDEX deals_workspace_id_status_closed_at_index ON deals (workspace_id, status, closed_at)",
    "CREATE INDEX deals_workspace_id_expected_close_on_index ON deals (workspace_id, expected_close_on)",
    "CREATE INDEX deals_workspace_id_pipeline_id_index ON deals (workspace_id, pipeline_id)",
    "CREATE INDEX deals_workspace_id_pipeline_id_pipeline_stage_id_index
        ON deals (workspace_id, pipeline_id, pipeline_stage_id)",
    "CREATE INDEX deals_workspace_id_organization_id_index ON deals (workspace_id, organization_id)",
    "CREATE INDEX deals_workspace_id_contact_id_index ON deals (workspace_id, contact_id)",
    "CREATE INDEX deals_workspace_id_partner_id_index ON deals (workspace_id, partner_id)",
    "CREATE INDEX deals_workspace_id_owner_id_index ON deals (workspace_id, owner_id)",
    "CREATE TABLE deal_products (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        deal_id uuid NOT NULL,
        product_id uuid NOT NULL,
        quantity integer NOT NULL DEFAULT 1,
        unit_price_minor bigint NOT NULL,
        currency varchar(3) NOT NULL,
        discount_bps integer NOT NULL DEFAULT 0,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT deal_products_deal_id_foreign FOREIGN KEY (workspace_id, deal_id)
            REFERENCES deals (workspace_id, id) ON DELETE CASCADE,
        CONSTRAINT deal_products_product_id_foreign FOREIGN KEY (workspace_id, product_id)
            REFERENCES products (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT deal_products_unit_price_minor_bounds CHECK (unit_price_minor BETWEEN 0 AND 1000000000000000),
        CONSTRAINT deal_products_discount_bps_range CHECK (discount_bps BETWEEN 0 AND 10000),
        CONSTRAINT deal_products_quantity_positive CHECK (quantity > 0)
    )",
    "CREATE INDEX deal_products_workspace_id_deal_id_index ON deal_products (workspace_id, deal_id)",
    "CREATE INDEX deal_products_workspace_id_product_id_index ON deal_products (workspace_id, product_id)",
    "CREATE TABLE deal_stage_changes (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        deal_id uuid NOT NULL,
        from_stage_id uuid,
        to_stage_id uuid NOT NULL,
        from_status varchar(8),
        to_status varchar(8) NOT NULL,
        changer_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        changed_at timestamptz NOT NULL,
        CONSTRAINT deal_stage_changes_deal_id_foreign FOREIGN KEY (workspace_id, deal_id)
            REFERENCES deals (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT deal_stage_changes_from_stage_id_foreign FOREIGN KEY (workspace_id, from_stage_id)
            REFERENCES pipeline_stages (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT deal_stage_changes_to_stage_id_foreign FOREIGN KEY (workspace_id, to_stage_id)
            REFERENCES pipeline_stages (workspace_id, id) ON DELETE RESTRICT
    )",
    "CREATE INDEX deal_stage_changes_workspace_id_changed_at_index ON deal_stage_changes (workspace_id, changed_at)",
    "CREATE INDEX deal_stage_changes_workspace_id_changer_id_index ON deal_stage_changes (workspace_id, changer_id)",
    "CREATE INDEX deal_stage_changes_workspace_id_deal_id_index ON deal_stage_changes (workspace_id, deal_id)",
    "CREATE INDEX deal_stage_changes_workspace_id_from_stage_id_index ON deal_stage_changes (workspace_id, from_stage_id)",
    "CREATE INDEX deal_stage_changes_workspace_id_to_stage_id_index ON deal_stage_changes (workspace_id, to_stage_id)",
    "CREATE FUNCTION reject_append_only_change() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            RAISE EXCEPTION '% is append-only', TG_TABLE_NAME USING ERRCODE = 'restrict_violation';
        END
    $$",
    "CREATE TRIGGER deal_stage_changes_append_only BEFORE UPDATE OR DELETE ON deal_stage_changes
        FOR EACH ROW EXECUTE FUNCTION reject_append_only_change()",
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
        updated_at timestamptz NOT NULL,
        CONSTRAINT commissions_partner_id_foreign FOREIGN KEY (workspace_id, partner_id)
            REFERENCES partners (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT commissions_deal_id_foreign FOREIGN KEY (workspace_id, deal_id)
            REFERENCES deals (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT commissions_base_minor_bounds CHECK (base_minor BETWEEN 0 AND 1000000000000000),
        CONSTRAINT commissions_amount_minor_bounds CHECK (amount_minor BETWEEN 0 AND 1000000000000000),
        CONSTRAINT commissions_rate_bps_range CHECK (rate_bps BETWEEN 0 AND 10000)
    )",
    "CREATE UNIQUE INDEX commissions_workspace_id_deal_id_live_unique ON commissions (workspace_id, deal_id)
        WHERE status <> 'void'",
    "CREATE INDEX commissions_workspace_id_status_index ON commissions (workspace_id, status)",
    "CREATE INDEX commissions_workspace_id_partner_id_index ON commissions (workspace_id, partner_id)",
    "CREATE INDEX commissions_workspace_id_deal_id_index ON commissions (workspace_id, deal_id)",
    "CREATE FUNCTION reject_settled_amount_change() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF (NEW.base_minor, NEW.rate_bps, NEW.amount_minor, NEW.currency)
                IS DISTINCT FROM (OLD.base_minor, OLD.rate_bps, OLD.amount_minor, OLD.currency) THEN
                RAISE EXCEPTION 'commission amounts are immutable; void it and accrue a new one'
                    USING ERRCODE = 'restrict_violation';
            END IF;
            RETURN NEW;
        END
    $$",
    "CREATE TRIGGER commissions_amounts_immutable BEFORE UPDATE ON commissions
        FOR EACH ROW EXECUTE FUNCTION reject_settled_amount_change()",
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
        import_id uuid,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT activities_assignee_id_foreign FOREIGN KEY (workspace_id, assignee_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE SET NULL (assignee_id),
        CONSTRAINT activities_deal_id_foreign FOREIGN KEY (workspace_id, deal_id)
            REFERENCES deals (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT activities_organization_id_foreign FOREIGN KEY (workspace_id, organization_id)
            REFERENCES organizations (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT activities_contact_id_foreign FOREIGN KEY (workspace_id, contact_id)
            REFERENCES contacts (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT activities_partner_id_foreign FOREIGN KEY (workspace_id, partner_id)
            REFERENCES partners (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT activities_import_id_foreign FOREIGN KEY (workspace_id, import_id)
            REFERENCES imports (workspace_id, id) ON DELETE SET NULL (import_id)
    )",
    "CREATE INDEX activities_workspace_id_import_id_index ON activities (workspace_id, import_id)",
    "CREATE INDEX activities_workspace_id_assignee_id_due_at_index
        ON activities (workspace_id, assignee_id, due_at) WHERE completed_at IS NULL AND deleted_at IS NULL",
    "CREATE INDEX activities_workspace_id_assignee_id_index ON activities (workspace_id, assignee_id)",
    "CREATE INDEX activities_workspace_id_creator_id_index ON activities (workspace_id, creator_id)",
    "CREATE INDEX activities_workspace_id_deal_id_index ON activities (workspace_id, deal_id)",
    "CREATE INDEX activities_workspace_id_organization_id_index ON activities (workspace_id, organization_id)",
    "CREATE INDEX activities_workspace_id_contact_id_index ON activities (workspace_id, contact_id)",
    "CREATE INDEX activities_workspace_id_partner_id_index ON activities (workspace_id, partner_id)",
];

const PROTECTED: &[&str] = &[
    "pipelines",
    "pipeline_stages",
    "deals",
    "deal_products",
    "deal_stage_changes",
    "commissions",
    "activities",
];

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
