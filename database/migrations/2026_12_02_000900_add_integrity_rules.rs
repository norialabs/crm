use laravel::db::AnyTransaction;
use laravel::db::sqlx::AssertSqlSafe;

const TENANT_PARENTS: &[&str] = &[
    "products",
    "pipelines",
    "pipeline_stages",
    "organizations",
    "partners",
    "contacts",
    "deals",
];

struct TenantKey {
    table: &'static str,
    columns: &'static str,
    parent: &'static str,
    parent_columns: &'static str,
    on_delete: &'static str,
}

const fn key(
    table: &'static str,
    columns: &'static str,
    parent: &'static str,
    parent_columns: &'static str,
    on_delete: &'static str,
) -> TenantKey {
    TenantKey { table, columns, parent, parent_columns, on_delete }
}

const TENANT_KEYS: &[TenantKey] = &[
    key("pipeline_stages", "pipeline_id", "pipelines", "id", "RESTRICT"),
    key("partner_products", "partner_id", "partners", "id", "CASCADE"),
    key("partner_products", "product_id", "products", "id", "RESTRICT"),
    key("contacts", "organization_id", "organizations", "id", "RESTRICT"),
    key("contacts", "partner_id", "partners", "id", "RESTRICT"),
    key("contacts", "owner_id", "memberships", "user_id", "SET NULL (owner_id)"),
    key("organizations", "owner_id", "memberships", "user_id", "SET NULL (owner_id)"),
    key("partners", "owner_id", "memberships", "user_id", "SET NULL (owner_id)"),
    key("deals", "pipeline_id", "pipelines", "id", "RESTRICT"),
    key("deals", "pipeline_id, pipeline_stage_id", "pipeline_stages", "pipeline_id, id", "RESTRICT"),
    key("deals", "organization_id", "organizations", "id", "RESTRICT"),
    key("deals", "contact_id", "contacts", "id", "RESTRICT"),
    key("deals", "partner_id", "partners", "id", "RESTRICT"),
    key("deals", "owner_id", "memberships", "user_id", "RESTRICT"),
    key("deal_products", "deal_id", "deals", "id", "CASCADE"),
    key("deal_products", "product_id", "products", "id", "RESTRICT"),
    key("deal_stage_changes", "deal_id", "deals", "id", "RESTRICT"),
    key("deal_stage_changes", "from_stage_id", "pipeline_stages", "id", "RESTRICT"),
    key("deal_stage_changes", "to_stage_id", "pipeline_stages", "id", "RESTRICT"),
    key("commissions", "partner_id", "partners", "id", "RESTRICT"),
    key("commissions", "deal_id", "deals", "id", "RESTRICT"),
    key("activities", "deal_id", "deals", "id", "RESTRICT"),
    key("activities", "organization_id", "organizations", "id", "RESTRICT"),
    key("activities", "contact_id", "contacts", "id", "RESTRICT"),
    key("activities", "partner_id", "partners", "id", "RESTRICT"),
    key("activities", "assignee_id", "memberships", "user_id", "SET NULL (assignee_id)"),
];

const MONEY_COLUMNS: &[(&str, &str)] = &[
    ("products", "price_minor"),
    ("deals", "value_minor"),
    ("deal_products", "unit_price_minor"),
    ("commissions", "base_minor"),
    ("commissions", "amount_minor"),
];

const CHECKS: &[(&str, &str, &str)] = &[
    ("partners", "commission_bps_range", "commission_bps BETWEEN 0 AND 10000"),
    ("partner_products", "commission_bps_range", "commission_bps BETWEEN 0 AND 10000"),
    ("deal_products", "discount_bps_range", "discount_bps BETWEEN 0 AND 10000"),
    ("deal_products", "quantity_positive", "quantity > 0"),
    ("commissions", "rate_bps_range", "rate_bps BETWEEN 0 AND 10000"),
    ("pipeline_stages", "probability_range", "probability BETWEEN 0 AND 100"),
    ("pipeline_stages", "rot_days_positive", "rot_days > 0"),
];

const TRIGGERS: &[&str] = &[
    "CREATE FUNCTION reject_append_only_change() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            RAISE EXCEPTION '% is append-only', TG_TABLE_NAME USING ERRCODE = 'restrict_violation';
        END
    $$",
    "CREATE TRIGGER deal_stage_changes_append_only BEFORE UPDATE OR DELETE ON deal_stage_changes
        FOR EACH ROW EXECUTE FUNCTION reject_append_only_change()",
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
];

pub async fn migrate(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    for statement in statements() {
        tx.query(AssertSqlSafe(statement)).statement().await?;
    }

    Ok(())
}

fn statements() -> Vec<String> {
    let mut statements = Vec::new();

    for parent in TENANT_PARENTS {
        statements.push(format!(
            "ALTER TABLE {parent} ADD CONSTRAINT {parent}_workspace_id_id_unique UNIQUE (workspace_id, id)"
        ));
    }

    statements.push(
        "ALTER TABLE pipeline_stages ADD CONSTRAINT pipeline_stages_workspace_id_pipeline_id_id_unique
            UNIQUE (workspace_id, pipeline_id, id)"
            .to_owned(),
    );

    for key in TENANT_KEYS {
        let suffix = key.columns.replace(", ", "_");
        let (table, columns, parent, parent_columns, on_delete) =
            (key.table, key.columns, key.parent, key.parent_columns, key.on_delete);

        statements.push(format!(
            "ALTER TABLE {table} ADD CONSTRAINT {table}_{suffix}_foreign
                FOREIGN KEY (workspace_id, {columns}) REFERENCES {parent} (workspace_id, {parent_columns})
                ON DELETE {on_delete}"
        ));
        statements.push(format!(
            "CREATE INDEX IF NOT EXISTS {table}_workspace_id_{suffix}_index ON {table} (workspace_id, {columns})"
        ));
    }

    for (table, column) in MONEY_COLUMNS {
        statements.push(format!(
            "ALTER TABLE {table} ADD CONSTRAINT {table}_{column}_bounds
                CHECK ({column} BETWEEN 0 AND 1000000000000000) NOT VALID"
        ));
    }

    for (table, name, expression) in CHECKS {
        statements.push(format!("ALTER TABLE {table} ADD CONSTRAINT {table}_{name} CHECK ({expression})"));
    }

    statements.extend(TRIGGERS.iter().map(|statement| (*statement).to_owned()));

    statements
}
