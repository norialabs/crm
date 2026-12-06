use laravel::db::AnyTransaction;

use crate::schema::{self, TableExt, rls};

pub async fn migrate(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    create_catalogue_and_account_tables(tx).await?;
    create_pipeline_and_deal_tables(tx).await?;
    create_activity_and_outreach_tables(tx).await?;
    create_quote_and_partner_portal_tables(tx).await?;

    rls::protect_many(
        tx,
        &[
            "products",
            "companies",
            "partners",
            "contacts",
            "partner_products",
            "pipelines",
            "pipeline_stages",
            "exchange_rates",
            "deals",
            "deal_products",
            "deal_stage_changes",
            "commissions",
            "object_types",
            "objects",
            "mailbox_connections",
            "activities",
            "outreach_entries",
            "discovery_searches",
            "discoveries",
            "quotes",
            "quote_lines",
            "quotas",
            "portal_users",
            "deal_registrations",
            "contact_consents",
            "data_requests",
            "close_reasons",
        ],
    )
    .await
}

async fn create_catalogue_and_account_tables(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    tx.schema()
        .create("products", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("name").length(128);
            table.string("code").length(32);
            table.text("description").nullable();
            table.big_integer("price_minor").default(0);
            table.string("currency").length(3);
            table.string("billing_period").length(16);
            table.uuid("import_id").nullable();
            table.timestamp("archived_at").nullable();
            table.required_timestamps();

            table.workspace_key();
            table.unique(["workspace_id", "code"]);
            table.index(["workspace_id", "import_id"]);
            table.index(["workspace_id", "name"]);
        })
        .await?;
    schema::foreign_set_null(tx, "products", "import_id", "imports", "id").await?;

    tx.schema()
        .create("companies", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("name").length(256);
            table.string("website").length(256).nullable();
            table.string("website_status").length(32).nullable();
            table.timestamp("website_checked_at").nullable();
            table.string("website_checked_url").length(2048).nullable();
            table.timestamp("outreach_opted_out_at").nullable();
            table.string("discovery_source_url").length(2048).nullable();
            table.timestamp("discovered_at").nullable();
            table.string("phone_source_url").length(2048).nullable();
            table.timestamp("phone_source_at").nullable();
            table.string("email_source_url").length(2048).nullable();
            table.timestamp("email_source_at").nullable();
            table.string("email").length(256).nullable();
            table.string("phone").length(16).nullable();
            table.string("city").length(128).nullable();
            table.string("country").length(2).nullable();
            table.uuid("owner_id").nullable();
            table.text("notes").nullable();
            table.small_integer("score").nullable();
            table.string("score_reasons").length(256).nullable();
            table.uuid("import_id").nullable();
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table.index(["workspace_id", "import_id"]);
            table.index(["workspace_id", "name"]);
            table.index(["workspace_id", "owner_id"]);
        })
        .await?;
    schema::foreign_set_null(tx, "companies", "owner_id", "memberships", "user_id").await?;
    schema::foreign_set_null(tx, "companies", "import_id", "imports", "id").await?;
    rls::restrict_visibility(tx, "companies", "owner_id").await?;

    tx.schema()
        .create("partners", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("name").length(256);
            table.string("status").length(16);
            table.integer("commission_bps").default(0);
            table.string("website").length(256).nullable();
            table.string("email").length(256).nullable();
            table.string("phone").length(16).nullable();
            table.string("city").length(128).nullable();
            table.string("country").length(2).nullable();
            table.uuid("owner_id").nullable();
            table.date("joined_on").nullable();
            table.text("notes").nullable();
            table.uuid("import_id").nullable();
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table.index(["workspace_id", "import_id"]);
            table.index(["workspace_id", "name"]);
            table.index(["workspace_id", "status"]);
            table.index(["workspace_id", "owner_id"]);
        })
        .await?;
    schema::foreign_set_null(tx, "partners", "owner_id", "memberships", "user_id").await?;
    schema::foreign_set_null(tx, "partners", "import_id", "imports", "id").await?;
    schema::check(tx, "partners", "partners_commission_bps_range", "commission_bps BETWEEN 0 AND 10000").await?;
    rls::restrict_visibility(tx, "partners", "owner_id").await?;

    tx.schema()
        .create("contacts", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("company_id").nullable();
            table.uuid("partner_id").nullable();
            table.string("first_name").length(128);
            table.string("last_name").length(128).nullable();
            table.string("job_title").length(128).nullable();
            table.string("email").length(256).nullable();
            table.string("phone").length(16).nullable();
            table.uuid("owner_id").nullable();
            table.text("notes").nullable();
            table.small_integer("score").nullable();
            table.string("score_reasons").length(256).nullable();
            table.uuid("import_id").nullable();
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table
                .foreign(["workspace_id", "company_id"])
                .references("companies", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("contacts_company_id_foreign");
            table
                .foreign(["workspace_id", "partner_id"])
                .references("partners", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("contacts_partner_id_foreign");

            table.index(["workspace_id", "import_id"]);
            table.index(["workspace_id", "first_name"]);
            table.index(["workspace_id", "company_id"]);
            table.index(["workspace_id", "partner_id"]);
            table.index(["workspace_id", "owner_id"]);
            table.index(["workspace_id", "phone"]);
        })
        .await?;
    schema::foreign_set_null(tx, "contacts", "owner_id", "memberships", "user_id").await?;
    schema::foreign_set_null(tx, "contacts", "import_id", "imports", "id").await?;
    schema::index(tx, "contacts_workspace_id_email_index", "contacts", "workspace_id, lower(email)", None).await?;
    rls::restrict_visibility(tx, "contacts", "owner_id").await?;

    tx.schema()
        .create("partner_products", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("partner_id");
            table.uuid("product_id");
            table.integer("commission_bps").nullable();
            table.soft_deletes();
            table.required_timestamps();

            table
                .foreign(["workspace_id", "partner_id"])
                .references("partners", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("partner_products_partner_id_foreign");
            table
                .foreign(["workspace_id", "product_id"])
                .references("products", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("partner_products_product_id_foreign");

            table.index(["workspace_id", "partner_id"]);
            table.index(["workspace_id", "product_id"]);
        })
        .await?;
    schema::check(
        tx,
        "partner_products",
        "partner_products_commission_bps_range",
        "commission_bps BETWEEN 0 AND 10000",
    )
    .await?;
    schema::unique_index(
        tx,
        "partner_products_workspace_id_partner_id_product_id_unique",
        "partner_products",
        "workspace_id, partner_id, product_id",
        Some("deleted_at IS NULL"),
    )
    .await?;

    Ok(())
}

async fn create_pipeline_and_deal_tables(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    tx.schema()
        .create("pipelines", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("name").length(128);
            table.integer("position").default(0);
            table.timestamp("archived_at").nullable();
            table.required_timestamps();

            table.workspace_key();
            table.index(["workspace_id", "position"]);
        })
        .await?;

    tx.schema()
        .create("pipeline_stages", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("pipeline_id");
            table.string("name").length(64);
            table.integer("position").default(0);
            table.small_integer("probability").default(0);
            table.small_integer("rot_days").nullable();
            table.timestamp("archived_at").nullable();
            table.required_timestamps();

            table.workspace_key();
            table.unique(["workspace_id", "pipeline_id", "id"]);
            table
                .foreign(["workspace_id", "pipeline_id"])
                .references("pipelines", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("pipeline_stages_pipeline_id_foreign");

            table.index(["workspace_id", "pipeline_id"]);
            table.index(["workspace_id", "pipeline_id", "position"]);
        })
        .await?;
    schema::check(tx, "pipeline_stages", "pipeline_stages_probability_range", "probability BETWEEN 0 AND 100").await?;
    schema::check(tx, "pipeline_stages", "pipeline_stages_rot_days_positive", "rot_days > 0").await?;

    tx.schema()
        .create("exchange_rates", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("currency").length(3);
            table.decimal("minor_rate", 24, 12);
            table.required_timestamps();

            table.workspace_key();
            table.unique(["workspace_id", "currency"]);
        })
        .await?;
    schema::check(tx, "exchange_rates", "exchange_rates_minor_rate_check", "minor_rate > 0").await?;

    schema::exec(
        tx,
        r#"CREATE FUNCTION deal_base_value(workspace uuid, currency varchar, minor bigint) RETURNS bigint LANGUAGE sql STABLE AS $$
            SELECT coalesce((SELECT round(minor * r.minor_rate)::bigint FROM exchange_rates r
                WHERE r.workspace_id = workspace AND r.currency = deal_base_value.currency), minor)
        $$"#,
    )
    .await?;
    schema::exec(
        tx,
        r#"CREATE FUNCTION set_deal_base_value() RETURNS trigger LANGUAGE plpgsql AS $$
            BEGIN
                IF TG_OP = 'INSERT' OR NEW.status = 'open' OR NEW.status IS DISTINCT FROM OLD.status
                    OR NEW.value_minor IS DISTINCT FROM OLD.value_minor OR NEW.currency IS DISTINCT FROM OLD.currency THEN
                    NEW.base_value_minor := deal_base_value(NEW.workspace_id, NEW.currency, NEW.value_minor);
                END IF;
                RETURN NEW;
            END
        $$"#,
    )
    .await?;

    tx.schema()
        .create("deals", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("pipeline_id");
            table.uuid("pipeline_stage_id");
            table.string("title").length(256);
            table.uuid("company_id").nullable();
            table.uuid("contact_id").nullable();
            table.uuid("partner_id").nullable();
            table.uuid("owner_id");
            table.big_integer("value_minor").default(0);
            table.string("currency").length(3);
            table.big_integer("base_value_minor").default(0);
            table.date("expected_close_on").nullable();
            table.string("status").length(8).default("open");
            table.string("forecast_category").length(16).nullable();
            table.timestamp("stage_entered_at");
            table.timestamp("closed_at").nullable();
            table.string("lost_reason").length(256).nullable();
            table.string("won_reason").length(256).nullable();
            table.text("description").nullable();
            table.timestamp("rot_alerted_at").nullable();
            table.small_integer("health_score").nullable();
            table.string("health_reasons").length(1024).nullable();
            table.timestamp("health_checked_at").nullable();
            table.uuid("import_id").nullable();
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table
                .foreign(["workspace_id", "pipeline_id"])
                .references("pipelines", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("deals_pipeline_id_foreign");
            table
                .foreign(["workspace_id", "pipeline_id", "pipeline_stage_id"])
                .references("pipeline_stages", ["workspace_id", "pipeline_id", "id"])
                .restrict_on_delete()
                .name("deals_pipeline_id_pipeline_stage_id_foreign");
            table
                .foreign(["workspace_id", "company_id"])
                .references("companies", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("deals_company_id_foreign");
            table
                .foreign(["workspace_id", "contact_id"])
                .references("contacts", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("deals_contact_id_foreign");
            table
                .foreign(["workspace_id", "partner_id"])
                .references("partners", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("deals_partner_id_foreign");
            table
                .foreign(["workspace_id", "owner_id"])
                .references("memberships", ["workspace_id", "user_id"])
                .restrict_on_delete()
                .name("deals_owner_id_foreign");

            table.index(["workspace_id", "import_id"]);
            table.index(["workspace_id", "status", "closed_at"]);
            table.index(["workspace_id", "expected_close_on"]);
            table.index(["workspace_id", "pipeline_id"]);
            table.index(["workspace_id", "pipeline_id", "pipeline_stage_id"]);
            table.index(["workspace_id", "company_id"]);
            table.index(["workspace_id", "contact_id"]);
            table.index(["workspace_id", "partner_id"]);
            table.index(["workspace_id", "owner_id"]);
        })
        .await?;
    schema::check(tx, "deals", "deals_health_score_range", "health_score BETWEEN 0 AND 100").await?;
    schema::foreign_set_null(tx, "deals", "import_id", "imports", "id").await?;
    schema::exec(
        tx,
        "CREATE TRIGGER deals_base_value BEFORE INSERT OR UPDATE ON deals FOR EACH ROW EXECUTE FUNCTION set_deal_base_value()",
    )
    .await?;
    rls::restrict_visibility(tx, "deals", "owner_id").await?;

    tx.schema()
        .create("deal_products", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("deal_id");
            table.uuid("product_id");
            table.integer("quantity").default(1);
            table.big_integer("unit_price_minor");
            table.string("currency").length(3);
            table.integer("discount_bps").default(0);
            table.soft_deletes();
            table.required_timestamps();

            table
                .foreign(["workspace_id", "deal_id"])
                .references("deals", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("deal_products_deal_id_foreign");
            table
                .foreign(["workspace_id", "product_id"])
                .references("products", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("deal_products_product_id_foreign");

            table.index(["workspace_id", "deal_id"]);
            table.index(["workspace_id", "product_id"]);
        })
        .await?;
    schema::check(tx, "deal_products", "deal_products_discount_bps_range", "discount_bps BETWEEN 0 AND 10000").await?;
    schema::check(tx, "deal_products", "deal_products_quantity_positive", "quantity > 0").await?;

    tx.schema()
        .create("deal_stage_changes", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("deal_id");
            table.uuid("from_stage_id").nullable();
            table.uuid("to_stage_id");
            table.string("from_status").length(8).nullable();
            table.string("to_status").length(8);
            table.foreign_uuid("changer_id").references("users").restrict_on_delete();
            table.timestamp("changed_at");

            table
                .foreign(["workspace_id", "deal_id"])
                .references("deals", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("deal_stage_changes_deal_id_foreign");
            table
                .foreign(["workspace_id", "from_stage_id"])
                .references("pipeline_stages", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("deal_stage_changes_from_stage_id_foreign");
            table
                .foreign(["workspace_id", "to_stage_id"])
                .references("pipeline_stages", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("deal_stage_changes_to_stage_id_foreign");

            table.index(["workspace_id", "changed_at"]);
            table.index(["workspace_id", "changer_id"]);
            table.index(["workspace_id", "deal_id"]);
            table.index(["workspace_id", "from_stage_id"]);
            table.index(["workspace_id", "to_stage_id"]);
        })
        .await?;

    tx.schema()
        .create("commissions", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("partner_id");
            table.uuid("deal_id");
            table.big_integer("base_minor");
            table.integer("rate_bps");
            table.big_integer("amount_minor");
            table.string("currency").length(3);
            table.string("status").length(16).default("accrued");
            table.string("reference").length(128).nullable();
            table.timestamp("approved_at").nullable();
            table.timestamp("paid_at").nullable();
            table.timestamp("voided_at").nullable();
            table.required_timestamps();

            table
                .foreign(["workspace_id", "partner_id"])
                .references("partners", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("commissions_partner_id_foreign");
            table
                .foreign(["workspace_id", "deal_id"])
                .references("deals", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("commissions_deal_id_foreign");

            table.index(["workspace_id", "status"]);
            table.index(["workspace_id", "partner_id"]);
            table.index(["workspace_id", "deal_id"]);
        })
        .await?;
    schema::check(tx, "commissions", "commissions_rate_bps_range", "rate_bps BETWEEN 0 AND 10000").await?;
    schema::unique_index(
        tx,
        "commissions_workspace_id_deal_id_live_unique",
        "commissions",
        "workspace_id, deal_id",
        Some("status <> 'void'"),
    )
    .await?;

    Ok(())
}

async fn create_activity_and_outreach_tables(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    tx.schema()
        .create("object_types", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("key").length(64);
            table.string("singular").length(64);
            table.string("plural").length(64);
            table.integer("position").default(0);
            table.timestamp("archived_at").nullable();
            table.required_timestamps();

            table.workspace_key();
            table.unique(["workspace_id", "key"]);
        })
        .await?;

    tx.schema()
        .create("objects", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("object_type_id");
            table.string("name").length(256);
            table.uuid("owner_id").nullable();
            table.uuid("company_id").nullable();
            table.uuid("contact_id").nullable();
            table.uuid("deal_id").nullable();
            table.text("notes").nullable();
            table.uuid("import_id").nullable();
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table
                .foreign(["workspace_id", "object_type_id"])
                .references("object_types", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("objects_object_type_id_foreign");

            table
                .index(["workspace_id", "object_type_id", "created_at"])
                .name("objects_workspace_id_object_type_id_index");
            table.index(["workspace_id", "import_id"]);
            table.index(["workspace_id", "owner_id"]);
            table.index(["workspace_id", "company_id"]);
            table.index(["workspace_id", "contact_id"]);
            table.index(["workspace_id", "deal_id"]);
        })
        .await?;
    schema::foreign_set_null(tx, "objects", "owner_id", "memberships", "user_id").await?;
    schema::foreign_set_null(tx, "objects", "company_id", "companies", "id").await?;
    schema::foreign_set_null(tx, "objects", "contact_id", "contacts", "id").await?;
    schema::foreign_set_null(tx, "objects", "import_id", "imports", "id").await?;
    schema::foreign_set_null(tx, "objects", "deal_id", "deals", "id").await?;
    rls::restrict_visibility(tx, "objects", "owner_id").await?;

    tx.schema()
        .create("mailbox_connections", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("user_id");
            table.string("provider").length(16);
            table.string("email").length(256);
            table.text("access_token");
            table.text("refresh_token").nullable();
            table.timestamp("expires_at").nullable();
            table.timestamp("mail_synced_until").nullable();
            table.timestamp("calendar_synced_at").nullable();
            table.string("status").length(16).default("active");
            table.string("last_error").length(1024).nullable();
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table
                .foreign(["workspace_id", "user_id"])
                .references("memberships", ["workspace_id", "user_id"])
                .cascade_on_delete()
                .name("mailbox_connections_user_id_foreign");
        })
        .await?;
    schema::unique_index(
        tx,
        "mailbox_connections_live_unique",
        "mailbox_connections",
        "workspace_id, user_id, provider, lower(email)",
        Some("deleted_at IS NULL"),
    )
    .await?;

    tx.schema()
        .create("activities", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("kind").length(16);
            table.string("subject").length(256);
            table.text("body").nullable();
            table.timestamp("due_at").nullable();
            table.timestamp("ends_at").nullable();
            table.boolean("invite_contact").default(false);
            table.string("call_direction").length(8).nullable();
            table.string("call_outcome").length(16).nullable();
            table.integer("duration_seconds").nullable();
            table.timestamp("completed_at").nullable();
            table.timestamp("overdue_alerted_at").nullable();
            table.uuid("assignee_id").nullable();
            table.foreign_uuid("creator_id").references("users").restrict_on_delete();
            table.uuid("deal_id").nullable();
            table.uuid("company_id").nullable();
            table.uuid("contact_id").nullable();
            table.uuid("partner_id").nullable();
            table.uuid("object_id").nullable();
            table.string("source").length(32).nullable();
            table.string("external_id").length(512).nullable();
            table.uuid("calendar_mailbox_id").nullable();
            table.uuid("import_id").nullable();
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table
                .foreign(["workspace_id", "deal_id"])
                .references("deals", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("activities_deal_id_foreign");
            table
                .foreign(["workspace_id", "company_id"])
                .references("companies", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("activities_company_id_foreign");
            table
                .foreign(["workspace_id", "contact_id"])
                .references("contacts", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("activities_contact_id_foreign");
            table
                .foreign(["workspace_id", "partner_id"])
                .references("partners", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("activities_partner_id_foreign");

            table.index(["workspace_id", "calendar_mailbox_id"]);
            table.index(["workspace_id", "import_id"]);
            table.index(["workspace_id", "assignee_id"]);
            table.index(["workspace_id", "creator_id"]);
            table.index(["workspace_id", "deal_id"]);
            table.index(["workspace_id", "company_id"]);
            table.index(["workspace_id", "contact_id"]);
            table.index(["workspace_id", "partner_id"]);
            table.index(["workspace_id", "object_id"]);
        })
        .await?;
    schema::foreign_set_null(tx, "activities", "assignee_id", "memberships", "user_id").await?;
    schema::foreign_set_null(tx, "activities", "object_id", "objects", "id").await?;
    schema::foreign_set_null(tx, "activities", "calendar_mailbox_id", "mailbox_connections", "id").await?;
    schema::foreign_set_null(tx, "activities", "import_id", "imports", "id").await?;
    schema::index(
        tx,
        "activities_workspace_id_assignee_id_due_at_index",
        "activities",
        "workspace_id, assignee_id, due_at",
        Some("completed_at IS NULL AND deleted_at IS NULL"),
    )
    .await?;
    schema::unique_index(
        tx,
        "activities_workspace_id_source_external_id_unique",
        "activities",
        "workspace_id, source, external_id",
        Some("external_id IS NOT NULL"),
    )
    .await?;
    schema::convert_table_timestamps_to_tz(tx, "objects").await?;
    rls::policy(
        tx,
        "activities",
        "activities_visible",
        "AS RESTRICTIVE FOR SELECT USING ((app_can_see(assignee_id) OR creator_id = app_viewer_id()) \
         AND (object_id IS NULL OR EXISTS ( \
             SELECT 1 FROM objects WHERE objects.workspace_id = activities.workspace_id \
                 AND objects.id = activities.object_id AND objects.deleted_at IS NULL \
         )))",
    )
    .await?;

    tx.schema()
        .create("outreach_entries", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("company_id");
            table.uuid("owner_id");
            table.uuid("task_id").nullable();
            table.uuid("deal_id").nullable();
            table.uuid("first_stage_id").nullable();
            table.uuid("reply_stage_id").nullable();
            table.string("channel").length(16);
            table.string("recipient_phone").length(16).nullable();
            table.text("draft");
            table.string("segment").length(64).nullable();
            table.integer("priority").default(0);
            table.boolean("needs_site_problem").default(false);
            table.timestamp("due_at");
            table.timestamp("sent_at").nullable();
            table.timestamp("followed_up_at").nullable();
            table.timestamp("replied_at").nullable();
            table.timestamp("finished_at").nullable();
            table.required_timestamps();

            table.workspace_key();
            table.unique(["workspace_id", "company_id"]);
            table
                .foreign(["workspace_id", "company_id"])
                .references("companies", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("outreach_entries_company_id_foreign");
            table
                .foreign(["workspace_id", "owner_id"])
                .references("memberships", ["workspace_id", "user_id"])
                .cascade_on_delete()
                .name("outreach_entries_owner_id_foreign");

            table.index(["workspace_id", "channel", "recipient_phone"]);
            table.index(["workspace_id", "deal_id"]);
        })
        .await?;
    schema::foreign_set_null(tx, "outreach_entries", "task_id", "activities", "id").await?;
    schema::foreign_set_null(tx, "outreach_entries", "deal_id", "deals", "id").await?;
    schema::foreign_set_null(tx, "outreach_entries", "first_stage_id", "pipeline_stages", "id").await?;
    schema::foreign_set_null(tx, "outreach_entries", "reply_stage_id", "pipeline_stages", "id").await?;
    schema::index(
        tx,
        "outreach_entries_workspace_id_owner_id_due_at_index",
        "outreach_entries",
        "workspace_id, owner_id, due_at",
        Some("finished_at IS NULL"),
    )
    .await?;
    schema::convert_table_timestamps_to_tz(tx, "companies").await?;
    rls::policy(
        tx,
        "outreach_entries",
        "outreach_entries_visible",
        "AS RESTRICTIVE FOR SELECT USING ( \
             EXISTS (SELECT 1 FROM companies WHERE companies.workspace_id = outreach_entries.workspace_id \
                 AND companies.id = outreach_entries.company_id AND companies.deleted_at IS NULL) \
         )",
    )
    .await?;

    tx.schema()
        .create("discovery_searches", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("owner_id");
            table.string("town").length(128);
            table.string("keyword").length(128);
            table.integer("every_days").default(7);
            table.string("site_filter").length(16).default("any");
            table.boolean("auto_add").default(false);
            table.boolean("auto_queue").default(false);
            table.string("channel").length(16).default("whatsapp");
            table.timestamp("next_run_at");
            table.timestamp("last_run_at").nullable();
            table.integer("last_found").default(0);
            table.string("last_error").length(1024).nullable();
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table
                .foreign(["workspace_id", "owner_id"])
                .references("memberships", ["workspace_id", "user_id"])
                .cascade_on_delete()
                .name("discovery_searches_owner_id_foreign");

            table.index(["workspace_id", "owner_id"]);
        })
        .await?;
    schema::check(tx, "discovery_searches", "discovery_searches_every_days_range", "every_days BETWEEN 1 AND 365").await?;
    schema::index(
        tx,
        "discovery_searches_workspace_id_next_run_at_index",
        "discovery_searches",
        "workspace_id, next_run_at",
        Some("deleted_at IS NULL"),
    )
    .await?;

    tx.schema()
        .create("discoveries", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("search_id").nullable();
            table.string("source_url").length(2048);
            table.string("name").length(256);
            table.string("category").length(128).nullable();
            table.string("website").length(256).nullable();
            table.string("website_status").length(32).nullable();
            table.string("phone").length(16).nullable();
            table.string("city").length(128).nullable();
            table.string("status").length(16).default("new");
            table.uuid("company_id").nullable();
            table.uuid("decided_by").nullable();
            table.timestamp("decided_at").nullable();
            table.boolean("outreach_pending").default(false);
            table.required_timestamps();

            table.workspace_key();
            table.unique(["workspace_id", "source_url"]);
            table
                .index(["workspace_id", "status", "created_at"])
                .name("discoveries_workspace_id_status_index");
            table.index(["workspace_id", "search_id"]);
            table.index(["workspace_id", "company_id"]);
            table.index(["workspace_id", "decided_by"]);
        })
        .await?;
    schema::foreign_set_null(tx, "discoveries", "search_id", "discovery_searches", "id").await?;
    schema::foreign_set_null(tx, "discoveries", "company_id", "companies", "id").await?;
    schema::foreign_set_null(tx, "discoveries", "decided_by", "memberships", "user_id").await?;

    Ok(())
}

async fn create_quote_and_partner_portal_tables(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    tx.schema()
        .create("quotes", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("deal_id");
            table.integer("number");
            table.string("title").length(256);
            table.string("status").length(16).default("draft");
            table.string("currency").length(3);
            table.big_integer("subtotal_minor").default(0);
            table.big_integer("discount_minor").default(0);
            table.integer("tax_bps").default(0);
            table.big_integer("tax_minor").default(0);
            table.big_integer("total_minor").default(0);
            table.date("valid_until");
            table.text("notes").nullable();
            table.text("terms").nullable();
            table.text("public_token").nullable();
            table.string("token_hash").length(64).nullable().unique();
            table.foreign_uuid("creator_id").references("users").restrict_on_delete();
            table.timestamp("sent_at").nullable();
            table.timestamp("viewed_at").nullable();
            table.timestamp("accepted_at").nullable();
            table.string("accepted_name").length(128).nullable();
            table.string("accepted_email").length(256).nullable();
            table.string("accepted_ip").length(64).nullable();
            table.timestamp("declined_at").nullable();
            table.string("declined_reason").length(256).nullable();
            table.timestamp("approval_requested_at").nullable();
            table
                .foreign_uuid("approval_requester_id")
                .nullable()
                .references("users")
                .restrict_on_delete();
            table.timestamp("approved_at").nullable();
            table
                .foreign_uuid("approver_id")
                .nullable()
                .references("users")
                .restrict_on_delete();
            table.integer("approved_discount_bps").nullable();
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table.unique(["workspace_id", "id", "currency"]);
            table.unique(["workspace_id", "number"]);
            table
                .foreign(["workspace_id", "deal_id"])
                .references("deals", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("quotes_deal_id_foreign");

            table.index(["workspace_id", "deal_id"]);
            table.index(["workspace_id", "creator_id"]);
        })
        .await?;
    schema::check(tx, "quotes", "quotes_tax_bps_range", "tax_bps BETWEEN 0 AND 10000").await?;
    rls::policy(tx, "quotes", "quotes_by_token", "FOR SELECT USING (token_hash = app_token_hash())").await?;
    rls::policy(
        tx,
        "quotes",
        "quotes_visible",
        "AS RESTRICTIVE FOR SELECT USING (app_viewer_scope() = 'everyone' \
         OR EXISTS (SELECT 1 FROM deals d WHERE d.workspace_id = quotes.workspace_id AND d.id = quotes.deal_id))",
    )
    .await?;

    tx.schema()
        .create("quote_lines", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("quote_id");
            table.uuid("product_id").nullable();
            table.string("name").length(256);
            table.text("description").nullable();
            table.integer("quantity").default(1);
            table.big_integer("unit_price_minor");
            table.string("currency").length(3);
            table.integer("discount_bps").default(0);
            table.big_integer("total_minor");
            table.integer("position").default(0);
            table.required_timestamps();

            table
                .foreign(["workspace_id", "quote_id", "currency"])
                .references("quotes", ["workspace_id", "id", "currency"])
                .cascade_on_delete()
                .cascade_on_update()
                .name("quote_lines_quote_id_foreign");
            table
                .foreign(["workspace_id", "product_id"])
                .references("products", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("quote_lines_product_id_foreign");

            table
                .index(["workspace_id", "quote_id", "position"])
                .name("quote_lines_workspace_id_quote_id_index");
            table.index(["workspace_id", "product_id"]);
        })
        .await?;
    schema::check(tx, "quote_lines", "quote_lines_quantity_positive", "quantity BETWEEN 1 AND 1000000").await?;
    schema::check(tx, "quote_lines", "quote_lines_discount_bps_range", "discount_bps BETWEEN 0 AND 10000").await?;
    rls::policy(
        tx,
        "quote_lines",
        "quote_lines_visible",
        "AS RESTRICTIVE FOR SELECT USING (app_viewer_scope() = 'everyone' \
         OR EXISTS (SELECT 1 FROM quotes q WHERE q.workspace_id = quote_lines.workspace_id AND q.id = quote_lines.quote_id))",
    )
    .await?;

    tx.schema()
        .create("quotas", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("user_id");
            table.date("period_on");
            table.big_integer("amount_minor");
            table.string("currency").length(3);
            table.required_timestamps();

            table.unique(["workspace_id", "user_id", "period_on"]);
            table
                .foreign(["workspace_id", "user_id"])
                .references("memberships", ["workspace_id", "user_id"])
                .cascade_on_delete()
                .name("quotas_user_id_foreign");
        })
        .await?;
    schema::check(tx, "quotas", "quotas_period_on_month_start", "extract(day FROM period_on) = 1").await?;

    tx.schema()
        .create("portal_users", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("partner_id");
            table.string("email").length(256);
            table.string("name").length(128);
            table.foreign_uuid("inviter_id").references("users").restrict_on_delete();
            table.timestamp("last_signed_in_at").nullable();
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table
                .foreign(["workspace_id", "partner_id"])
                .references("partners", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("portal_users_partner_id_foreign");

            table.index(["workspace_id", "partner_id"]);
            table.index(["workspace_id", "inviter_id"]);
        })
        .await?;
    schema::unique_index(
        tx,
        "portal_users_workspace_id_email_live_unique",
        "portal_users",
        "workspace_id, lower(email)",
        Some("deleted_at IS NULL"),
    )
    .await?;

    tx.schema()
        .create("deal_registrations", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("partner_id");
            table.uuid("portal_user_id");
            table.string("company_name").length(256);
            table.string("contact_name").length(256);
            table.string("contact_email").length(256).nullable();
            table.string("contact_phone").length(16).nullable();
            table.big_integer("estimated_value_minor").default(0);
            table.string("currency").length(3);
            table.date("expected_close_on").nullable();
            table.text("notes").nullable();
            table.string("status").length(16).default("pending");
            table
                .foreign_uuid("decider_id")
                .nullable()
                .references("users")
                .restrict_on_delete();
            table.timestamp("decided_at").nullable();
            table.string("decision_note").length(1024).nullable();
            table.uuid("deal_id").nullable();
            table.required_timestamps();

            table
                .foreign(["workspace_id", "partner_id"])
                .references("partners", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("deal_registrations_partner_id_foreign");
            table
                .foreign(["workspace_id", "portal_user_id"])
                .references("portal_users", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("deal_registrations_portal_user_id_foreign");
            table
                .foreign(["workspace_id", "deal_id"])
                .references("deals", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("deal_registrations_deal_id_foreign");

            table
                .index(["workspace_id", "partner_id", "created_at"])
                .name("deal_registrations_workspace_id_partner_id_index");
            table.index(["workspace_id", "portal_user_id"]);
            table.index(["workspace_id", "deal_id"]);
            table.index(["workspace_id", "decider_id"]);
            table.index(["workspace_id", "status"]);
        })
        .await?;

    tx.schema()
        .create("contact_consents", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("contact_id");
            table.string("channel").length(16);
            table.string("status").length(16);
            table.string("basis").length(32);
            table.string("source").length(64);
            table.string("note").length(512).nullable();
            table
                .foreign_uuid("recorder_id")
                .nullable()
                .references("users")
                .restrict_on_delete();
            table.timestamp("recorded_at");

            table
                .foreign(["workspace_id", "contact_id"])
                .references("contacts", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("contact_consents_contact_id_foreign");

            table
                .index(["workspace_id", "contact_id", "channel", "recorded_at"])
                .name("contact_consents_workspace_id_contact_id_index");
            table.index(["workspace_id", "recorder_id"]);
        })
        .await?;

    tx.schema()
        .create("data_requests", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("contact_id");
            table.string("kind").length(16);
            table.foreign_uuid("handler_id").references("users").restrict_on_delete();
            table.string("note").length(512).nullable();
            table.timestamp("completed_at");

            table
                .foreign(["workspace_id", "contact_id"])
                .references("contacts", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("data_requests_contact_id_foreign");

            table.index(["workspace_id", "completed_at"]);
            table.index(["workspace_id", "contact_id"]);
            table.index(["workspace_id", "handler_id"]);
        })
        .await?;

    tx.schema()
        .create("close_reasons", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("outcome").length(8);
            table.string("label").length(128);
            table.integer("position").default(0);
            table.required_timestamps();

            table.workspace_key();
            table.unique(["workspace_id", "outcome", "label"]);
        })
        .await?;

    Ok(())
}
