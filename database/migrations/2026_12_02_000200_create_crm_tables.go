package migrations

import (
	"context"

	"go.laravel.com/schema"
)

func createCRMTables(ctx context.Context) error {
	for _, create := range []func(context.Context) error{
		createCatalogueAndAccountTables,
		createPipelineAndDealTables,
		createRecordAndOutreachTables,
		createQuoteAndPortalTables,
	} {
		if err := create(ctx); err != nil {
			return err
		}
	}

	return protectWorkspaceTables(ctx,
		"products", "companies", "partners", "contacts", "partner_products", "pipelines", "pipeline_stages",
		"deals", "deal_products", "deal_stage_changes", "commissions", "activities", "quotes", "quote_lines", "quotas",
		"portal_users", "deal_registrations", "contact_consents", "data_requests", "object_types", "objects", "outreach_entries", "discovery_searches", "discoveries", "close_reasons", "exchange_rates",
	)
}

func createCatalogueAndAccountTables(ctx context.Context) error {
	if err := createTable(ctx, "products", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "products")
		table.String("name").Length(128)
		table.String("code").Length(32)
		table.Text("description").Nullable()
		table.BigInteger("price_minor").Default(0)
		table.String("currency").Length(3)
		table.String("billing_period").Length(16)
		table.UUID("import_id").Nullable()
		table.TimestampTZ("archived_at").Nullable()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Index("workspace_id", "import_id")
		table.Unique("workspace_id", "code")
		table.Index("workspace_id", "name")
	},
		workspaceForeignNullOnDelete("products", "import_id", "imports", "id"),
	); err != nil {
		return err
	}

	if err := createTable(ctx, "companies", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "companies")
		table.String("name").Length(256)
		table.String("website").Length(256).Nullable()
		table.String("website_status").Length(32).Nullable()
		table.TimestampTZ("website_checked_at").Nullable()
		table.String("website_checked_url").Length(2048).Nullable()
		table.TimestampTZ("outreach_opted_out_at").Nullable()
		table.String("discovery_source_url").Length(2048).Nullable()
		table.TimestampTZ("discovered_at").Nullable()
		table.String("phone_source_url").Length(2048).Nullable()
		table.TimestampTZ("phone_source_at").Nullable()
		table.String("email_source_url").Length(2048).Nullable()
		table.TimestampTZ("email_source_at").Nullable()
		table.String("email").Length(256).Nullable()
		table.String("phone").Length(16).Nullable()
		table.String("city").Length(128).Nullable()
		table.String("country").Length(2).Nullable()
		table.UUID("owner_id").Nullable()
		table.Text("notes").Nullable()
		table.SmallInteger("score").Nullable()
		table.String("score_reasons").Length(256).Nullable()
		jsonbObject(table, "companies", "metadata")
		table.UUID("import_id").Nullable()
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Index("workspace_id", "import_id")
		table.Index("workspace_id", "name")
		table.Index("workspace_id", "owner_id")
	},
		workspaceForeignNullOnDelete("companies", "owner_id", "memberships", "user_id"),
		workspaceForeignNullOnDelete("companies", "import_id", "imports", "id"),
		`CREATE POLICY companies_visible ON companies AS RESTRICTIVE FOR SELECT USING (app_can_see(owner_id))`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "partners", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "partners")
		table.String("name").Length(256)
		table.String("status").Length(16)
		table.Integer("commission_bps").Default(0)
		table.String("website").Length(256).Nullable()
		table.String("email").Length(256).Nullable()
		table.String("phone").Length(16).Nullable()
		table.String("city").Length(128).Nullable()
		table.String("country").Length(2).Nullable()
		table.UUID("owner_id").Nullable()
		table.Date("joined_on").Nullable()
		table.Text("notes").Nullable()
		table.UUID("import_id").Nullable()
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Check("partners_commission_bps_range", "commission_bps BETWEEN 0 AND 10000")
		table.Index("workspace_id", "import_id")
		table.Index("workspace_id", "name")
		table.Index("workspace_id", "status")
		table.Index("workspace_id", "owner_id")
	},
		workspaceForeignNullOnDelete("partners", "owner_id", "memberships", "user_id"),
		workspaceForeignNullOnDelete("partners", "import_id", "imports", "id"),
		`CREATE POLICY partners_visible ON partners AS RESTRICTIVE FOR SELECT USING (app_can_see(owner_id))`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "contacts", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "contacts")
		table.UUID("company_id").Nullable()
		table.UUID("partner_id").Nullable()
		table.String("first_name").Length(128)
		table.String("last_name").Length(128).Nullable()
		table.String("job_title").Length(128).Nullable()
		table.String("email").Length(256).Nullable()
		table.String("phone").Length(16).Nullable()
		table.UUID("owner_id").Nullable()
		table.Text("notes").Nullable()
		table.SmallInteger("score").Nullable()
		table.String("score_reasons").Length(256).Nullable()
		jsonbObject(table, "contacts", "metadata")
		table.UUID("import_id").Nullable()
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Foreign("workspace_id", "company_id").References("companies", "workspace_id", "id").RestrictOnDelete().Name("contacts_company_id_foreign")
		table.Foreign("workspace_id", "partner_id").References("partners", "workspace_id", "id").RestrictOnDelete().Name("contacts_partner_id_foreign")
		table.Index("workspace_id", "import_id")
		table.Index("workspace_id", "first_name")
		table.Index("workspace_id", "company_id")
		table.Index("workspace_id", "partner_id")
		table.Index("workspace_id", "owner_id")
		table.Index("workspace_id", "phone")
	},
		workspaceForeignNullOnDelete("contacts", "owner_id", "memberships", "user_id"),
		workspaceForeignNullOnDelete("contacts", "import_id", "imports", "id"),
		`CREATE INDEX contacts_workspace_id_email_index ON contacts (workspace_id, lower(email))`,
		`CREATE POLICY contacts_visible ON contacts AS RESTRICTIVE FOR SELECT USING (app_can_see(owner_id))`,
	); err != nil {
		return err
	}

	return createTable(ctx, "partner_products", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "partner_products")
		table.UUID("partner_id")
		table.UUID("product_id")
		table.Integer("commission_bps").Nullable()
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		table.Foreign("workspace_id", "partner_id").References("partners", "workspace_id", "id").CascadeOnDelete().Name("partner_products_partner_id_foreign")
		table.Foreign("workspace_id", "product_id").References("products", "workspace_id", "id").RestrictOnDelete().Name("partner_products_product_id_foreign")
		table.Check("partner_products_commission_bps_range", "commission_bps BETWEEN 0 AND 10000")
		table.Index("workspace_id", "partner_id")
		table.Index("workspace_id", "product_id")
	},
		`CREATE UNIQUE INDEX partner_products_workspace_id_partner_id_product_id_unique
        ON partner_products (workspace_id, partner_id, product_id) WHERE deleted_at IS NULL`,
	)
}

func createPipelineAndDealTables(ctx context.Context) error {
	if err := createTable(ctx, "pipelines", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "pipelines")
		table.String("name").Length(128)
		table.Integer("position").Default(0)
		table.TimestampTZ("archived_at").Nullable()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Index("workspace_id", "position")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "pipeline_stages", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "pipeline_stages")
		table.UUID("pipeline_id")
		table.String("name").Length(64)
		table.Integer("position").Default(0)
		table.SmallInteger("probability").Default(0)
		table.SmallInteger("rot_days").Nullable()
		table.TimestampTZ("archived_at").Nullable()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Unique("workspace_id", "pipeline_id", "id")
		table.Foreign("workspace_id", "pipeline_id").References("pipelines", "workspace_id", "id").RestrictOnDelete().Name("pipeline_stages_pipeline_id_foreign")
		table.Check("pipeline_stages_probability_range", "probability BETWEEN 0 AND 100")
		table.Check("pipeline_stages_rot_days_positive", "rot_days > 0")
		table.Index("workspace_id", "pipeline_id")
		table.Index("workspace_id", "pipeline_id", "position")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "exchange_rates", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "exchange_rates")
		table.String("currency").Length(3)
		table.Decimal("minor_rate", 24, 12)
		requiredTimestamps(table)

		table.Check("exchange_rates_minor_rate_check", "minor_rate > 0")
		workspaceKey(table)
		table.Unique("workspace_id", "currency")
	}); err != nil {
		return err
	}

	if err := execStatements(ctx,
		`CREATE FUNCTION deal_base_value(workspace uuid, currency varchar, minor bigint) RETURNS bigint LANGUAGE sql STABLE AS $$
        SELECT coalesce((SELECT round(minor * r.minor_rate)::bigint FROM exchange_rates r
            WHERE r.workspace_id = workspace AND r.currency = deal_base_value.currency), minor)
    $$`,
		`CREATE FUNCTION set_deal_base_value() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF TG_OP = 'INSERT' OR NEW.status = 'open' OR NEW.status IS DISTINCT FROM OLD.status
                OR NEW.value_minor IS DISTINCT FROM OLD.value_minor OR NEW.currency IS DISTINCT FROM OLD.currency THEN
                NEW.base_value_minor := deal_base_value(NEW.workspace_id, NEW.currency, NEW.value_minor);
            END IF;
            RETURN NEW;
        END
    $$`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "deals", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "deals")
		table.UUID("pipeline_id")
		table.UUID("pipeline_stage_id")
		table.String("title").Length(256)
		table.UUID("company_id").Nullable()
		table.UUID("contact_id").Nullable()
		table.UUID("partner_id").Nullable()
		table.UUID("owner_id")
		table.BigInteger("value_minor").Default(0)
		table.String("currency").Length(3)
		table.BigInteger("base_value_minor").Default(0)
		table.Date("expected_close_on").Nullable()
		table.String("status").Length(8).Default("open")
		table.String("forecast_category").Length(16).Nullable()
		table.TimestampTZ("stage_entered_at")
		table.TimestampTZ("closed_at").Nullable()
		table.String("lost_reason").Length(256).Nullable()
		table.String("won_reason").Length(256).Nullable()
		table.Text("description").Nullable()
		table.TimestampTZ("rot_alerted_at").Nullable()
		table.SmallInteger("health_score").Nullable()
		table.String("health_reasons").Length(1024).Nullable()
		table.TimestampTZ("health_checked_at").Nullable()
		jsonbObject(table, "deals", "metadata")
		table.UUID("import_id").Nullable()
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Foreign("workspace_id", "pipeline_id").References("pipelines", "workspace_id", "id").RestrictOnDelete().Name("deals_pipeline_id_foreign")
		table.Foreign("workspace_id", "pipeline_id", "pipeline_stage_id").References("pipeline_stages", "workspace_id", "pipeline_id", "id").RestrictOnDelete().Name("deals_pipeline_id_pipeline_stage_id_foreign")
		table.Foreign("workspace_id", "company_id").References("companies", "workspace_id", "id").RestrictOnDelete().Name("deals_company_id_foreign")
		table.Foreign("workspace_id", "contact_id").References("contacts", "workspace_id", "id").RestrictOnDelete().Name("deals_contact_id_foreign")
		table.Foreign("workspace_id", "partner_id").References("partners", "workspace_id", "id").RestrictOnDelete().Name("deals_partner_id_foreign")
		table.Foreign("workspace_id", "owner_id").References("memberships", "workspace_id", "user_id").RestrictOnDelete().Name("deals_owner_id_foreign")
		table.Check("deals_health_score_range", "health_score BETWEEN 0 AND 100")
		table.Index("workspace_id", "import_id")
		table.Index("workspace_id", "status", "closed_at")
		table.Index("workspace_id", "expected_close_on")
		table.Index("workspace_id", "pipeline_id")
		table.Index("workspace_id", "pipeline_id", "pipeline_stage_id")
		table.Index("workspace_id", "company_id")
		table.Index("workspace_id", "contact_id")
		table.Index("workspace_id", "partner_id")
		table.Index("workspace_id", "owner_id")
	},
		workspaceForeignNullOnDelete("deals", "import_id", "imports", "id"),
		`CREATE INDEX deals_whatsapp_source_message ON deals (workspace_id, (metadata ->> 'whatsapp_source_message'))
			WHERE deleted_at IS NULL AND metadata ->> 'whatsapp_source_message' IS NOT NULL`,
		`CREATE TRIGGER deals_base_value BEFORE INSERT OR UPDATE ON deals FOR EACH ROW EXECUTE FUNCTION set_deal_base_value()`,
		`CREATE POLICY deals_visible ON deals AS RESTRICTIVE FOR SELECT USING (app_can_see(owner_id))`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "deal_products", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "deal_products")
		table.UUID("deal_id")
		table.UUID("product_id")
		table.Integer("quantity").Default(1)
		table.BigInteger("unit_price_minor")
		table.String("currency").Length(3)
		table.Integer("discount_bps").Default(0)
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		table.Foreign("workspace_id", "deal_id").References("deals", "workspace_id", "id").CascadeOnDelete().Name("deal_products_deal_id_foreign")
		table.Foreign("workspace_id", "product_id").References("products", "workspace_id", "id").RestrictOnDelete().Name("deal_products_product_id_foreign")
		table.Check("deal_products_discount_bps_range", "discount_bps BETWEEN 0 AND 10000")
		table.Check("deal_products_quantity_positive", "quantity > 0")
		table.Index("workspace_id", "deal_id")
		table.Index("workspace_id", "product_id")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "deal_stage_changes", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "deal_stage_changes")
		table.UUID("deal_id")
		table.UUID("from_stage_id").Nullable()
		table.UUID("to_stage_id")
		table.String("from_status").Length(8).Nullable()
		table.String("to_status").Length(8)
		table.ForeignUUID("changer_id").References("users").RestrictOnDelete().Name("deal_stage_changes_changer_id_fkey")
		table.TimestampTZ("changed_at")

		table.Foreign("workspace_id", "deal_id").References("deals", "workspace_id", "id").RestrictOnDelete().Name("deal_stage_changes_deal_id_foreign")
		table.Foreign("workspace_id", "from_stage_id").References("pipeline_stages", "workspace_id", "id").RestrictOnDelete().Name("deal_stage_changes_from_stage_id_foreign")
		table.Foreign("workspace_id", "to_stage_id").References("pipeline_stages", "workspace_id", "id").RestrictOnDelete().Name("deal_stage_changes_to_stage_id_foreign")
		table.Index("workspace_id", "changed_at")
		table.Index("workspace_id", "changer_id")
		table.Index("workspace_id", "deal_id")
		table.Index("workspace_id", "from_stage_id")
		table.Index("workspace_id", "to_stage_id")
	}); err != nil {
		return err
	}

	return createTable(ctx, "commissions", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "commissions")
		table.UUID("partner_id")
		table.UUID("deal_id")
		table.BigInteger("base_minor")
		table.Integer("rate_bps")
		table.BigInteger("amount_minor")
		table.String("currency").Length(3)
		table.String("status").Length(16).Default("accrued")
		table.String("reference").Length(128).Nullable()
		table.TimestampTZ("approved_at").Nullable()
		table.TimestampTZ("paid_at").Nullable()
		table.TimestampTZ("voided_at").Nullable()
		requiredTimestamps(table)

		table.Foreign("workspace_id", "partner_id").References("partners", "workspace_id", "id").RestrictOnDelete().Name("commissions_partner_id_foreign")
		table.Foreign("workspace_id", "deal_id").References("deals", "workspace_id", "id").RestrictOnDelete().Name("commissions_deal_id_foreign")
		table.Check("commissions_rate_bps_range", "rate_bps BETWEEN 0 AND 10000")
		table.Index("workspace_id", "status")
		table.Index("workspace_id", "partner_id")
		table.Index("workspace_id", "deal_id")
	},
		`CREATE UNIQUE INDEX commissions_workspace_id_deal_id_live_unique ON commissions (workspace_id, deal_id)
        WHERE status <> 'void'`,
	)
}

func createRecordAndOutreachTables(ctx context.Context) error {
	if err := createTable(ctx, "object_types", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "object_types")
		table.String("key").Length(64)
		table.String("singular").Length(64)
		table.String("plural").Length(64)
		table.Integer("position").Default(0)
		table.TimestampTZ("archived_at").Nullable()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Unique("workspace_id", "key")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "objects", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "objects")
		table.UUID("object_type_id")
		table.String("name").Length(256)
		table.UUID("owner_id").Nullable()
		table.UUID("company_id").Nullable()
		table.UUID("contact_id").Nullable()
		table.UUID("deal_id").Nullable()
		table.Text("notes").Nullable()
		table.UUID("import_id").Nullable()
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Foreign("workspace_id", "object_type_id").References("object_types", "workspace_id", "id").RestrictOnDelete().Name("objects_object_type_id_foreign")
		table.Index("workspace_id", "object_type_id", "created_at").Name("objects_workspace_id_object_type_id_index")
		table.Index("workspace_id", "import_id")
		table.Index("workspace_id", "owner_id")
		table.Index("workspace_id", "company_id")
		table.Index("workspace_id", "contact_id")
		table.Index("workspace_id", "deal_id")
	},
		workspaceForeignNullOnDelete("objects", "owner_id", "memberships", "user_id"),
		workspaceForeignNullOnDelete("objects", "company_id", "companies", "id"),
		workspaceForeignNullOnDelete("objects", "contact_id", "contacts", "id"),
		workspaceForeignNullOnDelete("objects", "import_id", "imports", "id"),
		workspaceForeignNullOnDelete("objects", "deal_id", "deals", "id"),
		`CREATE POLICY objects_visible ON objects AS RESTRICTIVE FOR SELECT USING (app_can_see(owner_id))`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "activities", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "activities")
		table.String("kind").Length(16)
		table.String("subject").Length(256)
		table.Text("body").Nullable()
		table.TimestampTZ("due_at").Nullable()
		table.TimestampTZ("ends_at").Nullable()
		table.Boolean("invite_contact").Default(false)
		table.String("call_direction").Length(8).Nullable()
		table.String("call_outcome").Length(16).Nullable()
		table.Integer("duration_seconds").Nullable()
		table.TimestampTZ("completed_at").Nullable()
		table.TimestampTZ("overdue_alerted_at").Nullable()
		table.UUID("assignee_id").Nullable()
		table.ForeignUUID("creator_id").References("users").RestrictOnDelete().Name("activities_creator_id_fkey")
		table.UUID("deal_id").Nullable()
		table.UUID("company_id").Nullable()
		table.UUID("contact_id").Nullable()
		table.UUID("partner_id").Nullable()
		table.UUID("object_id").Nullable()
		table.String("source").Length(32).Nullable()
		table.String("external_id").Length(512).Nullable()
		jsonbObject(table, "activities", "metadata")
		table.UUID("import_id").Nullable()
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Foreign("workspace_id", "deal_id").References("deals", "workspace_id", "id").RestrictOnDelete().Name("activities_deal_id_foreign")
		table.Foreign("workspace_id", "company_id").References("companies", "workspace_id", "id").RestrictOnDelete().Name("activities_company_id_foreign")
		table.Foreign("workspace_id", "contact_id").References("contacts", "workspace_id", "id").RestrictOnDelete().Name("activities_contact_id_foreign")
		table.Foreign("workspace_id", "partner_id").References("partners", "workspace_id", "id").RestrictOnDelete().Name("activities_partner_id_foreign")
		table.Index("workspace_id", "import_id")
		table.Index("workspace_id", "assignee_id")
		table.Index("workspace_id", "creator_id")
		table.Index("workspace_id", "deal_id")
		table.Index("workspace_id", "company_id")
		table.Index("workspace_id", "contact_id")
		table.Index("workspace_id", "partner_id")
		table.Index("workspace_id", "object_id")
	},
		workspaceForeignNullOnDelete("activities", "assignee_id", "memberships", "user_id"),
		workspaceForeignNullOnDelete("activities", "object_id", "objects", "id"),
		workspaceForeignNullOnDelete("activities", "import_id", "imports", "id"),
		`CREATE INDEX activities_workspace_id_assignee_id_due_at_index
        ON activities (workspace_id, assignee_id, due_at) WHERE completed_at IS NULL AND deleted_at IS NULL`,
		`CREATE INDEX activities_whatsapp_booking_source ON activities (workspace_id, (metadata ->> 'whatsapp_source_message'))
			WHERE deleted_at IS NULL AND source = 'calcom' AND metadata ->> 'whatsapp_source_message' IS NOT NULL`,
		`CREATE UNIQUE INDEX activities_workspace_id_source_external_id_unique ON activities (workspace_id, source, external_id)
        WHERE external_id IS NOT NULL`,
		`CREATE POLICY activities_visible ON activities AS RESTRICTIVE FOR SELECT
        USING ((app_can_see(assignee_id) OR creator_id = app_viewer_id())
            AND (object_id IS NULL OR EXISTS (
                SELECT 1 FROM objects WHERE objects.workspace_id = activities.workspace_id
                    AND objects.id = activities.object_id AND objects.deleted_at IS NULL
            )))`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "outreach_entries", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "outreach_entries")
		table.UUID("company_id")
		table.UUID("owner_id")
		table.UUID("task_id").Nullable()
		table.UUID("deal_id").Nullable()
		table.UUID("first_stage_id").Nullable()
		table.UUID("reply_stage_id").Nullable()
		table.String("channel").Length(16)
		table.String("recipient_phone").Length(16).Nullable()
		table.Text("draft")
		table.String("segment").Length(64).Nullable()
		table.Integer("priority").Default(0)
		table.Boolean("needs_site_problem").Default(false)
		table.TimestampTZ("due_at")
		table.TimestampTZ("sent_at").Nullable()
		table.TimestampTZ("followed_up_at").Nullable()
		table.TimestampTZ("replied_at").Nullable()
		table.TimestampTZ("finished_at").Nullable()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Foreign("workspace_id", "company_id").References("companies", "workspace_id", "id").CascadeOnDelete().Name("outreach_entries_company_id_foreign")
		table.Foreign("workspace_id", "owner_id").References("memberships", "workspace_id", "user_id").CascadeOnDelete().Name("outreach_entries_owner_id_foreign")
		table.Unique("workspace_id", "company_id")
		table.Index("workspace_id", "channel", "recipient_phone")
		table.Index("workspace_id", "deal_id")
	},
		workspaceForeignNullOnDelete("outreach_entries", "task_id", "activities", "id"),
		workspaceForeignNullOnDelete("outreach_entries", "deal_id", "deals", "id"),
		workspaceForeignNullOnDelete("outreach_entries", "first_stage_id", "pipeline_stages", "id"),
		workspaceForeignNullOnDelete("outreach_entries", "reply_stage_id", "pipeline_stages", "id"),
		`CREATE INDEX outreach_entries_workspace_id_owner_id_due_at_index ON outreach_entries (workspace_id, owner_id, due_at) WHERE finished_at IS NULL`,
		`CREATE POLICY outreach_entries_visible ON outreach_entries AS RESTRICTIVE FOR SELECT USING (
            EXISTS (SELECT 1 FROM companies WHERE companies.workspace_id = outreach_entries.workspace_id
                AND companies.id = outreach_entries.company_id AND companies.deleted_at IS NULL)
        )`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "discovery_searches", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "discovery_searches")
		table.UUID("owner_id")
		table.String("town").Length(128)
		table.String("keyword").Length(128)
		table.Integer("every_days").Default(7)
		table.String("site_filter").Length(16).Default("any")
		table.Boolean("auto_add").Default(false)
		table.Boolean("auto_queue").Default(false)
		table.String("channel").Length(16).Default("whatsapp")
		table.TimestampTZ("next_run_at")
		table.TimestampTZ("last_run_at").Nullable()
		table.Integer("last_found").Default(0)
		table.String("last_error").Length(1024).Nullable()
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Check("discovery_searches_every_days_range", "every_days BETWEEN 1 AND 365")
		table.Foreign("workspace_id", "owner_id").References("memberships", "workspace_id", "user_id").CascadeOnDelete().Name("discovery_searches_owner_id_foreign")
		table.Index("workspace_id", "owner_id")
	},
		`CREATE INDEX discovery_searches_workspace_id_next_run_at_index ON discovery_searches (workspace_id, next_run_at) WHERE deleted_at IS NULL`,
	); err != nil {
		return err
	}

	return createTable(ctx, "discoveries", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "discoveries")
		table.UUID("search_id").Nullable()
		table.String("source_url").Length(2048)
		table.String("name").Length(256)
		table.String("category").Length(128).Nullable()
		table.String("website").Length(256).Nullable()
		table.String("website_status").Length(32).Nullable()
		table.String("phone").Length(16).Nullable()
		table.String("city").Length(128).Nullable()
		table.String("status").Length(16).Default("new")
		table.UUID("company_id").Nullable()
		table.UUID("decided_by").Nullable()
		table.TimestampTZ("decided_at").Nullable()
		table.Boolean("outreach_pending").Default(false)
		jsonbObject(table, "discoveries", "metadata")
		requiredTimestamps(table)

		workspaceKey(table)
		table.Unique("workspace_id", "source_url")
		table.Index("workspace_id", "status", "created_at").Name("discoveries_workspace_id_status_index")
		table.Index("workspace_id", "search_id")
		table.Index("workspace_id", "company_id")
		table.Index("workspace_id", "decided_by")
	},
		workspaceForeignNullOnDelete("discoveries", "search_id", "discovery_searches", "id"),
		workspaceForeignNullOnDelete("discoveries", "company_id", "companies", "id"),
		workspaceForeignNullOnDelete("discoveries", "decided_by", "memberships", "user_id"),
	)
}

func createQuoteAndPortalTables(ctx context.Context) error {
	if err := createTable(ctx, "quotes", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "quotes")
		table.UUID("deal_id")
		table.Integer("number")
		table.String("title").Length(256)
		table.String("status").Length(16).Default("draft")
		table.String("currency").Length(3)
		table.BigInteger("subtotal_minor").Default(0)
		table.BigInteger("discount_minor").Default(0)
		table.Integer("tax_bps").Default(0)
		table.BigInteger("tax_minor").Default(0)
		table.BigInteger("total_minor").Default(0)
		table.Date("valid_until")
		table.Text("notes").Nullable()
		table.Text("terms").Nullable()
		table.Text("public_token").Nullable()
		table.String("token_hash").Length(64).Nullable().Unique()
		table.ForeignUUID("creator_id").References("users").RestrictOnDelete().Name("quotes_creator_id_fkey")
		table.TimestampTZ("sent_at").Nullable()
		table.TimestampTZ("viewed_at").Nullable()
		table.TimestampTZ("accepted_at").Nullable()
		table.String("accepted_name").Length(128).Nullable()
		table.String("accepted_email").Length(256).Nullable()
		table.String("accepted_ip").Length(64).Nullable()
		table.TimestampTZ("declined_at").Nullable()
		table.String("declined_reason").Length(256).Nullable()
		table.TimestampTZ("approval_requested_at").Nullable()
		table.ForeignUUID("approval_requester_id").Nullable().References("users").RestrictOnDelete().Name("quotes_approval_requester_id_fkey")
		table.TimestampTZ("approved_at").Nullable()
		table.ForeignUUID("approver_id").Nullable().References("users").RestrictOnDelete().Name("quotes_approver_id_fkey")
		table.Integer("approved_discount_bps").Nullable()
		jsonbObject(table, "quotes", "metadata")
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Unique("workspace_id", "id", "currency")
		table.Foreign("workspace_id", "deal_id").References("deals", "workspace_id", "id").RestrictOnDelete().Name("quotes_deal_id_foreign")
		table.Check("quotes_tax_bps_range", "tax_bps BETWEEN 0 AND 10000")
		table.Unique("workspace_id", "number")
		table.Index("workspace_id", "deal_id")
		table.Index("workspace_id", "creator_id")
	},
		`CREATE POLICY quotes_by_token ON quotes FOR SELECT USING (token_hash = app_token_hash())`,
		`CREATE POLICY quotes_visible ON quotes AS RESTRICTIVE FOR SELECT USING (app_viewer_scope() = 'everyone'
        OR EXISTS (SELECT 1 FROM deals d WHERE d.workspace_id = quotes.workspace_id AND d.id = quotes.deal_id))`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "quote_lines", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "quote_lines")
		table.UUID("quote_id")
		table.UUID("product_id").Nullable()
		table.String("name").Length(256)
		table.Text("description").Nullable()
		table.Integer("quantity").Default(1)
		table.BigInteger("unit_price_minor")
		table.String("currency").Length(3)
		table.Integer("discount_bps").Default(0)
		table.BigInteger("total_minor")
		table.Integer("position").Default(0)
		requiredTimestamps(table)

		table.Foreign("workspace_id", "quote_id", "currency").References("quotes", "workspace_id", "id", "currency").CascadeOnDelete().Name("quote_lines_quote_id_foreign").CascadeOnUpdate()
		table.Foreign("workspace_id", "product_id").References("products", "workspace_id", "id").RestrictOnDelete().Name("quote_lines_product_id_foreign")
		table.Check("quote_lines_quantity_positive", "quantity BETWEEN 1 AND 1000000")
		table.Check("quote_lines_discount_bps_range", "discount_bps BETWEEN 0 AND 10000")
		table.Index("workspace_id", "quote_id", "position").Name("quote_lines_workspace_id_quote_id_index")
		table.Index("workspace_id", "product_id")
	},
		`CREATE POLICY quote_lines_visible ON quote_lines AS RESTRICTIVE FOR SELECT USING (app_viewer_scope() = 'everyone'
        OR EXISTS (SELECT 1 FROM quotes q WHERE q.workspace_id = quote_lines.workspace_id AND q.id = quote_lines.quote_id))`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "quotas", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "quotas")
		table.UUID("user_id")
		table.Date("period_on")
		table.BigInteger("amount_minor")
		table.String("currency").Length(3)
		requiredTimestamps(table)

		table.Foreign("workspace_id", "user_id").References("memberships", "workspace_id", "user_id").CascadeOnDelete().Name("quotas_user_id_foreign")
		table.Check("quotas_period_on_month_start", "extract(day FROM period_on) = 1")
		table.Unique("workspace_id", "user_id", "period_on")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "portal_users", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "portal_users")
		table.UUID("partner_id")
		table.String("email").Length(256)
		table.String("name").Length(128)
		table.ForeignUUID("inviter_id").References("users").RestrictOnDelete().Name("portal_users_inviter_id_fkey")
		table.TimestampTZ("last_signed_in_at").Nullable()
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Foreign("workspace_id", "partner_id").References("partners", "workspace_id", "id").RestrictOnDelete().Name("portal_users_partner_id_foreign")
		table.Index("workspace_id", "partner_id")
		table.Index("workspace_id", "inviter_id")
	},
		`CREATE UNIQUE INDEX portal_users_workspace_id_email_live_unique ON portal_users (workspace_id, lower(email)) WHERE deleted_at IS NULL`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "deal_registrations", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "deal_registrations")
		table.UUID("partner_id")
		table.UUID("portal_user_id")
		table.String("company_name").Length(256)
		table.String("contact_name").Length(256)
		table.String("contact_email").Length(256).Nullable()
		table.String("contact_phone").Length(16).Nullable()
		table.BigInteger("estimated_value_minor").Default(0)
		table.String("currency").Length(3)
		table.Date("expected_close_on").Nullable()
		table.Text("notes").Nullable()
		table.String("status").Length(16).Default("pending")
		table.ForeignUUID("decider_id").Nullable().References("users").RestrictOnDelete().Name("deal_registrations_decider_id_fkey")
		table.TimestampTZ("decided_at").Nullable()
		table.String("decision_note").Length(1024).Nullable()
		table.UUID("deal_id").Nullable()
		requiredTimestamps(table)

		table.Foreign("workspace_id", "partner_id").References("partners", "workspace_id", "id").RestrictOnDelete().Name("deal_registrations_partner_id_foreign")
		table.Foreign("workspace_id", "portal_user_id").References("portal_users", "workspace_id", "id").RestrictOnDelete().Name("deal_registrations_portal_user_id_foreign")
		table.Foreign("workspace_id", "deal_id").References("deals", "workspace_id", "id").RestrictOnDelete().Name("deal_registrations_deal_id_foreign")
		table.Index("workspace_id", "partner_id", "created_at").Name("deal_registrations_workspace_id_partner_id_index")
		table.Index("workspace_id", "portal_user_id")
		table.Index("workspace_id", "deal_id")
		table.Index("workspace_id", "decider_id")
		table.Index("workspace_id", "status")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "contact_consents", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "contact_consents")
		table.UUID("contact_id")
		table.String("channel").Length(16)
		table.String("status").Length(16)
		table.String("basis").Length(32)
		table.String("source").Length(64)
		table.String("note").Length(512).Nullable()
		table.ForeignUUID("recorder_id").Nullable().References("users").RestrictOnDelete().Name("contact_consents_recorder_id_fkey")
		table.TimestampTZ("recorded_at")

		table.Foreign("workspace_id", "contact_id").References("contacts", "workspace_id", "id").RestrictOnDelete().Name("contact_consents_contact_id_foreign")
		table.Index("workspace_id", "contact_id", "channel", "recorded_at").Name("contact_consents_workspace_id_contact_id_index")
		table.Index("workspace_id", "recorder_id")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "data_requests", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "data_requests")
		table.UUID("contact_id")
		table.String("kind").Length(16)
		table.ForeignUUID("handler_id").References("users").RestrictOnDelete().Name("data_requests_handler_id_fkey")
		table.String("note").Length(512).Nullable()
		table.TimestampTZ("completed_at")

		table.Foreign("workspace_id", "contact_id").References("contacts", "workspace_id", "id").RestrictOnDelete().Name("data_requests_contact_id_foreign")
		table.Index("workspace_id", "completed_at")
		table.Index("workspace_id", "contact_id")
		table.Index("workspace_id", "handler_id")
	}); err != nil {
		return err
	}

	return createTable(ctx, "close_reasons", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "close_reasons")
		table.String("outcome").Length(8)
		table.String("label").Length(128)
		table.Integer("position").Default(0)
		requiredTimestamps(table)

		workspaceKey(table)
		table.Unique("workspace_id", "outcome", "label")
	})
}
