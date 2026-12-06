use laravel::db::AnyTransaction;

use crate::schema;

const MONEY_COLUMNS: &[(&str, &str)] = &[
    ("agents", "budget_minor"),
    ("commissions", "amount_minor"),
    ("commissions", "base_minor"),
    ("custom_field_values", "minor_value"),
    ("deal_products", "unit_price_minor"),
    ("deal_registrations", "estimated_value_minor"),
    ("deals", "base_value_minor"),
    ("deals", "value_minor"),
    ("products", "price_minor"),
    ("quotas", "amount_minor"),
    ("quote_lines", "total_minor"),
    ("quote_lines", "unit_price_minor"),
    ("quotes", "discount_minor"),
    ("quotes", "subtotal_minor"),
    ("quotes", "tax_minor"),
    ("quotes", "total_minor"),
    ("workspaces", "ai_budget_minor"),
];

const SEARCH_INDEXES: &[(&str, &str, &str)] = &[
    ("activities_search_index", "activities", "subject"),
    ("companies_search_index", "companies", "name || ' ' || coalesce(website, '') || ' ' || coalesce(email, '')"),
    ("contacts_search_index", "contacts", "first_name || ' ' || coalesce(last_name, '') || ' ' || coalesce(email, '') || ' ' || coalesce(phone, '')"),
    ("deals_search_index", "deals", "title"),
    ("knowledge_chunks_search_index", "knowledge_chunks", "content"),
    ("messages_search_index", "messages", "coalesce(subject, '') || ' ' || coalesce(snippet, '')"),
    ("objects_search_index", "objects", "name"),
    ("partners_search_index", "partners", "name"),
    ("products_search_index", "products", "name || ' ' || code"),
];

const APPEND_ONLY_TABLES: &[&str] = &[
    "agent_runs",
    "ai_usage",
    "automation_runs",
    "contact_consents",
    "data_requests",
    "deal_stage_changes",
    "record_events",
];

pub async fn migrate(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    schema::extension(tx, "pg_trgm").await?;
    schema::extension(tx, "btree_gin").await?;

    schema::exec(
        tx,
        r#"CREATE FUNCTION reject_append_only_change() RETURNS trigger LANGUAGE plpgsql AS $$
            BEGIN
                IF TG_OP = 'DELETE' AND OLD.workspace_id::text = current_setting('app.purging_workspace', true) THEN
                    RETURN OLD;
                END IF;
                RAISE EXCEPTION '% is append-only', TG_TABLE_NAME USING ERRCODE = 'restrict_violation';
            END
        $$"#,
    )
    .await?;

    schema::exec(
        tx,
        r#"CREATE FUNCTION reject_settled_amount_change() RETURNS trigger LANGUAGE plpgsql AS $$
            BEGIN
                IF (NEW.base_minor, NEW.rate_bps, NEW.amount_minor, NEW.currency)
                    IS DISTINCT FROM (OLD.base_minor, OLD.rate_bps, OLD.amount_minor, OLD.currency) THEN
                    RAISE EXCEPTION 'commission amounts are immutable; void it and accrue a new one'
                        USING ERRCODE = 'restrict_violation';
                END IF;
                RETURN NEW;
            END
        $$"#,
    )
    .await?;

    for (table, column) in MONEY_COLUMNS {
        schema::bound_minor(tx, table, column).await?;
    }

    for (name, table, expr) in SEARCH_INDEXES {
        schema::trigram_index(tx, name, table, expr).await?;
    }

    for table in APPEND_ONLY_TABLES {
        schema::append_only(tx, table).await?;
    }

    schema::exec(
        tx,
        r#"CREATE TRIGGER commissions_amounts_immutable BEFORE UPDATE ON commissions
            FOR EACH ROW EXECUTE FUNCTION reject_settled_amount_change()"#,
    )
    .await?;

    schema::exec(
        tx,
        r#"CREATE FUNCTION restore_derived_columns(restored text[]) RETURNS void LANGUAGE plpgsql AS $$
            BEGIN
                IF 'deals.base_value_minor' = ANY(restored) THEN
                    UPDATE deals SET base_value_minor = deal_base_value(workspace_id, currency, value_minor);
                    IF EXISTS (SELECT 1 FROM deals WHERE base_value_minor IS DISTINCT FROM deal_base_value(workspace_id, currency, value_minor)) THEN
                        RAISE EXCEPTION 'restored deal base values do not match';
                    END IF;
                END IF;
                IF 'workspaces.last_quote_number' = ANY(restored) THEN
                    UPDATE workspaces w SET last_quote_number =
                        coalesce((SELECT max(q.number) FROM quotes q WHERE q.workspace_id = w.id), 0);
                END IF;
            END
        $$"#,
    )
    .await?;

    schema::convert_timestamps_to_tz(tx).await
}
