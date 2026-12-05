package migrations

import "context"

func createCRMTables(ctx context.Context) error {
	return run(ctx, []string{
		`CREATE TABLE products (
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
        CONSTRAINT products_import_id_foreign FOREIGN KEY (workspace_id, import_id)
            REFERENCES imports (workspace_id, id) ON DELETE SET NULL (import_id)
    )`,
		`CREATE INDEX products_workspace_id_import_id_index ON products (workspace_id, import_id)`,
		`CREATE UNIQUE INDEX products_workspace_id_code_unique ON products (workspace_id, code)`,
		`CREATE INDEX products_workspace_id_name_index ON products (workspace_id, name)`,
		`CREATE TABLE companies (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        name varchar(256) NOT NULL,
        website varchar(256),
        website_status varchar(32),
        website_checked_at timestamptz,
        website_checked_url varchar(2048),
        outreach_opted_out_at timestamptz,
        discovery_source_url varchar(2048),
        discovered_at timestamptz,
        phone_source_url varchar(2048),
        phone_source_at timestamptz,
        email_source_url varchar(2048),
        email_source_at timestamptz,
        email varchar(256),
        phone varchar(16),
        city varchar(128),
        country varchar(2),
        owner_id uuid,
        notes text,
        score smallint,
        score_reasons varchar(256),
        import_id uuid,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT companies_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT companies_owner_id_foreign FOREIGN KEY (workspace_id, owner_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE SET NULL (owner_id),
        CONSTRAINT companies_import_id_foreign FOREIGN KEY (workspace_id, import_id)
            REFERENCES imports (workspace_id, id) ON DELETE SET NULL (import_id)
    )`,
		`CREATE INDEX companies_workspace_id_import_id_index ON companies (workspace_id, import_id)`,
		`CREATE INDEX companies_workspace_id_name_index ON companies (workspace_id, name)`,
		`CREATE INDEX companies_workspace_id_owner_id_index ON companies (workspace_id, owner_id)`,
		`CREATE POLICY companies_visible ON companies AS RESTRICTIVE FOR SELECT USING (app_can_see(owner_id))`,
		`CREATE TABLE partners (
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
    )`,
		`CREATE INDEX partners_workspace_id_import_id_index ON partners (workspace_id, import_id)`,
		`CREATE INDEX partners_workspace_id_name_index ON partners (workspace_id, name)`,
		`CREATE INDEX partners_workspace_id_status_index ON partners (workspace_id, status)`,
		`CREATE INDEX partners_workspace_id_owner_id_index ON partners (workspace_id, owner_id)`,
		`CREATE POLICY partners_visible ON partners AS RESTRICTIVE FOR SELECT USING (app_can_see(owner_id))`,
		`CREATE TABLE contacts (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        company_id uuid,
        partner_id uuid,
        first_name varchar(128) NOT NULL,
        last_name varchar(128),
        job_title varchar(128),
        email varchar(256),
        phone varchar(16),
        owner_id uuid,
        notes text,
        score smallint,
        score_reasons varchar(256),
        import_id uuid,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT contacts_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT contacts_company_id_foreign FOREIGN KEY (workspace_id, company_id)
            REFERENCES companies (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT contacts_partner_id_foreign FOREIGN KEY (workspace_id, partner_id)
            REFERENCES partners (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT contacts_owner_id_foreign FOREIGN KEY (workspace_id, owner_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE SET NULL (owner_id),
        CONSTRAINT contacts_import_id_foreign FOREIGN KEY (workspace_id, import_id)
            REFERENCES imports (workspace_id, id) ON DELETE SET NULL (import_id)
    )`,
		`CREATE INDEX contacts_workspace_id_import_id_index ON contacts (workspace_id, import_id)`,
		`CREATE INDEX contacts_workspace_id_first_name_index ON contacts (workspace_id, first_name)`,
		`CREATE INDEX contacts_workspace_id_company_id_index ON contacts (workspace_id, company_id)`,
		`CREATE INDEX contacts_workspace_id_partner_id_index ON contacts (workspace_id, partner_id)`,
		`CREATE INDEX contacts_workspace_id_owner_id_index ON contacts (workspace_id, owner_id)`,
		`CREATE INDEX contacts_workspace_id_email_index ON contacts (workspace_id, lower(email))`,
		`CREATE INDEX contacts_workspace_id_phone_index ON contacts (workspace_id, phone)`,
		`CREATE POLICY contacts_visible ON contacts AS RESTRICTIVE FOR SELECT USING (app_can_see(owner_id))`,
		`CREATE TABLE partner_products (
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
    )`,
		`CREATE UNIQUE INDEX partner_products_workspace_id_partner_id_product_id_unique
        ON partner_products (workspace_id, partner_id, product_id) WHERE deleted_at IS NULL`,
		`CREATE INDEX partner_products_workspace_id_partner_id_index ON partner_products (workspace_id, partner_id)`,
		`CREATE INDEX partner_products_workspace_id_product_id_index ON partner_products (workspace_id, product_id)`,
		`CREATE TABLE pipelines (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        name varchar(128) NOT NULL,
        position integer NOT NULL DEFAULT 0,
        archived_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT pipelines_workspace_id_id_unique UNIQUE (workspace_id, id)
    )`,
		`CREATE INDEX pipelines_workspace_id_position_index ON pipelines (workspace_id, position)`,
		`CREATE TABLE pipeline_stages (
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
    )`,
		`CREATE INDEX pipeline_stages_workspace_id_pipeline_id_index ON pipeline_stages (workspace_id, pipeline_id)`,
		`CREATE INDEX pipeline_stages_workspace_id_pipeline_id_position_index
        ON pipeline_stages (workspace_id, pipeline_id, position)`,
		`CREATE TABLE exchange_rates (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        currency varchar(3) NOT NULL,
        minor_rate numeric(24, 12) NOT NULL CHECK (minor_rate > 0),
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT exchange_rates_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT exchange_rates_workspace_id_currency_unique UNIQUE (workspace_id, currency)
    )`,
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
		`CREATE TABLE deals (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        pipeline_id uuid NOT NULL,
        pipeline_stage_id uuid NOT NULL,
        title varchar(256) NOT NULL,
        company_id uuid,
        contact_id uuid,
        partner_id uuid,
        owner_id uuid NOT NULL,
        value_minor bigint NOT NULL DEFAULT 0,
        currency varchar(3) NOT NULL,
        base_value_minor bigint NOT NULL DEFAULT 0,
        expected_close_on date,
        status varchar(8) NOT NULL DEFAULT 'open',
        forecast_category varchar(16),
        stage_entered_at timestamptz NOT NULL,
        closed_at timestamptz,
        lost_reason varchar(256),
        won_reason varchar(256),
        description text,
        rot_alerted_at timestamptz,
        health_score smallint,
        health_reasons varchar(1024),
        health_checked_at timestamptz,
        import_id uuid,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT deals_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT deals_pipeline_id_foreign FOREIGN KEY (workspace_id, pipeline_id)
            REFERENCES pipelines (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT deals_pipeline_id_pipeline_stage_id_foreign FOREIGN KEY (workspace_id, pipeline_id, pipeline_stage_id)
            REFERENCES pipeline_stages (workspace_id, pipeline_id, id) ON DELETE RESTRICT,
        CONSTRAINT deals_company_id_foreign FOREIGN KEY (workspace_id, company_id)
            REFERENCES companies (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT deals_contact_id_foreign FOREIGN KEY (workspace_id, contact_id)
            REFERENCES contacts (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT deals_partner_id_foreign FOREIGN KEY (workspace_id, partner_id)
            REFERENCES partners (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT deals_owner_id_foreign FOREIGN KEY (workspace_id, owner_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE RESTRICT,
        CONSTRAINT deals_health_score_range CHECK (health_score BETWEEN 0 AND 100),
        CONSTRAINT deals_import_id_foreign FOREIGN KEY (workspace_id, import_id)
            REFERENCES imports (workspace_id, id) ON DELETE SET NULL (import_id)
    )`,
		`CREATE TRIGGER deals_base_value BEFORE INSERT OR UPDATE ON deals FOR EACH ROW EXECUTE FUNCTION set_deal_base_value()`,
		`CREATE INDEX deals_workspace_id_import_id_index ON deals (workspace_id, import_id)`,
		`CREATE INDEX deals_workspace_id_status_closed_at_index ON deals (workspace_id, status, closed_at)`,
		`CREATE INDEX deals_workspace_id_expected_close_on_index ON deals (workspace_id, expected_close_on)`,
		`CREATE INDEX deals_workspace_id_pipeline_id_index ON deals (workspace_id, pipeline_id)`,
		`CREATE INDEX deals_workspace_id_pipeline_id_pipeline_stage_id_index
        ON deals (workspace_id, pipeline_id, pipeline_stage_id)`,
		`CREATE INDEX deals_workspace_id_company_id_index ON deals (workspace_id, company_id)`,
		`CREATE INDEX deals_workspace_id_contact_id_index ON deals (workspace_id, contact_id)`,
		`CREATE INDEX deals_workspace_id_partner_id_index ON deals (workspace_id, partner_id)`,
		`CREATE INDEX deals_workspace_id_owner_id_index ON deals (workspace_id, owner_id)`,
		`CREATE POLICY deals_visible ON deals AS RESTRICTIVE FOR SELECT USING (app_can_see(owner_id))`,
		`CREATE TABLE deal_products (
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
        CONSTRAINT deal_products_discount_bps_range CHECK (discount_bps BETWEEN 0 AND 10000),
        CONSTRAINT deal_products_quantity_positive CHECK (quantity > 0)
    )`,
		`CREATE INDEX deal_products_workspace_id_deal_id_index ON deal_products (workspace_id, deal_id)`,
		`CREATE INDEX deal_products_workspace_id_product_id_index ON deal_products (workspace_id, product_id)`,
		`CREATE TABLE deal_stage_changes (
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
    )`,
		`CREATE INDEX deal_stage_changes_workspace_id_changed_at_index ON deal_stage_changes (workspace_id, changed_at)`,
		`CREATE INDEX deal_stage_changes_workspace_id_changer_id_index ON deal_stage_changes (workspace_id, changer_id)`,
		`CREATE INDEX deal_stage_changes_workspace_id_deal_id_index ON deal_stage_changes (workspace_id, deal_id)`,
		`CREATE INDEX deal_stage_changes_workspace_id_from_stage_id_index ON deal_stage_changes (workspace_id, from_stage_id)`,
		`CREATE INDEX deal_stage_changes_workspace_id_to_stage_id_index ON deal_stage_changes (workspace_id, to_stage_id)`,
		`CREATE TABLE commissions (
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
        CONSTRAINT commissions_rate_bps_range CHECK (rate_bps BETWEEN 0 AND 10000)
    )`,
		`CREATE UNIQUE INDEX commissions_workspace_id_deal_id_live_unique ON commissions (workspace_id, deal_id)
        WHERE status <> 'void'`,
		`CREATE INDEX commissions_workspace_id_status_index ON commissions (workspace_id, status)`,
		`CREATE INDEX commissions_workspace_id_partner_id_index ON commissions (workspace_id, partner_id)`,
		`CREATE INDEX commissions_workspace_id_deal_id_index ON commissions (workspace_id, deal_id)`,
		`CREATE TABLE object_types (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        key varchar(64) NOT NULL,
        singular varchar(64) NOT NULL,
        plural varchar(64) NOT NULL,
        position integer NOT NULL DEFAULT 0,
        archived_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT object_types_workspace_id_id_unique UNIQUE (workspace_id, id)
    )`,
		`CREATE UNIQUE INDEX object_types_workspace_id_key_unique ON object_types (workspace_id, key)`,
		`CREATE TABLE objects (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        object_type_id uuid NOT NULL,
        name varchar(256) NOT NULL,
        owner_id uuid,
        company_id uuid,
        contact_id uuid,
        deal_id uuid,
        notes text,
        import_id uuid,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT objects_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT objects_object_type_id_foreign FOREIGN KEY (workspace_id, object_type_id)
            REFERENCES object_types (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT objects_owner_id_foreign FOREIGN KEY (workspace_id, owner_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE SET NULL (owner_id),
        CONSTRAINT objects_company_id_foreign FOREIGN KEY (workspace_id, company_id)
            REFERENCES companies (workspace_id, id) ON DELETE SET NULL (company_id),
        CONSTRAINT objects_contact_id_foreign FOREIGN KEY (workspace_id, contact_id)
            REFERENCES contacts (workspace_id, id) ON DELETE SET NULL (contact_id),
        CONSTRAINT objects_import_id_foreign FOREIGN KEY (workspace_id, import_id)
            REFERENCES imports (workspace_id, id) ON DELETE SET NULL (import_id),
        CONSTRAINT objects_deal_id_foreign FOREIGN KEY (workspace_id, deal_id)
            REFERENCES deals (workspace_id, id) ON DELETE SET NULL (deal_id)
    )`,
		`CREATE INDEX objects_workspace_id_object_type_id_index ON objects (workspace_id, object_type_id, created_at)`,
		`CREATE INDEX objects_workspace_id_import_id_index ON objects (workspace_id, import_id)`,
		`CREATE INDEX objects_workspace_id_owner_id_index ON objects (workspace_id, owner_id)`,
		`CREATE INDEX objects_workspace_id_company_id_index ON objects (workspace_id, company_id)`,
		`CREATE INDEX objects_workspace_id_contact_id_index ON objects (workspace_id, contact_id)`,
		`CREATE INDEX objects_workspace_id_deal_id_index ON objects (workspace_id, deal_id)`,
		`CREATE POLICY objects_visible ON objects AS RESTRICTIVE FOR SELECT USING (app_can_see(owner_id))`,
		`CREATE TABLE activities (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        kind varchar(16) NOT NULL,
        subject varchar(256) NOT NULL,
        body text,
        due_at timestamptz,
        ends_at timestamptz,
        invite_contact boolean NOT NULL DEFAULT false,
        call_direction varchar(8),
        call_outcome varchar(16),
        duration_seconds integer,
        completed_at timestamptz,
        overdue_alerted_at timestamptz,
        assignee_id uuid,
        creator_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        deal_id uuid,
        company_id uuid,
        contact_id uuid,
        partner_id uuid,
        object_id uuid,
        source varchar(32),
        external_id varchar(512),
        import_id uuid,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT activities_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT activities_assignee_id_foreign FOREIGN KEY (workspace_id, assignee_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE SET NULL (assignee_id),
        CONSTRAINT activities_deal_id_foreign FOREIGN KEY (workspace_id, deal_id)
            REFERENCES deals (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT activities_company_id_foreign FOREIGN KEY (workspace_id, company_id)
            REFERENCES companies (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT activities_contact_id_foreign FOREIGN KEY (workspace_id, contact_id)
            REFERENCES contacts (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT activities_partner_id_foreign FOREIGN KEY (workspace_id, partner_id)
            REFERENCES partners (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT activities_object_id_foreign FOREIGN KEY (workspace_id, object_id)
            REFERENCES objects (workspace_id, id) ON DELETE SET NULL (object_id),
        CONSTRAINT activities_import_id_foreign FOREIGN KEY (workspace_id, import_id)
            REFERENCES imports (workspace_id, id) ON DELETE SET NULL (import_id)
    )`,
		`CREATE INDEX activities_workspace_id_import_id_index ON activities (workspace_id, import_id)`,
		`CREATE INDEX activities_workspace_id_assignee_id_due_at_index
        ON activities (workspace_id, assignee_id, due_at) WHERE completed_at IS NULL AND deleted_at IS NULL`,
		`CREATE INDEX activities_workspace_id_assignee_id_index ON activities (workspace_id, assignee_id)`,
		`CREATE INDEX activities_workspace_id_creator_id_index ON activities (workspace_id, creator_id)`,
		`CREATE INDEX activities_workspace_id_deal_id_index ON activities (workspace_id, deal_id)`,
		`CREATE INDEX activities_workspace_id_company_id_index ON activities (workspace_id, company_id)`,
		`CREATE INDEX activities_workspace_id_contact_id_index ON activities (workspace_id, contact_id)`,
		`CREATE INDEX activities_workspace_id_partner_id_index ON activities (workspace_id, partner_id)`,
		`CREATE UNIQUE INDEX activities_workspace_id_source_external_id_unique ON activities (workspace_id, source, external_id)
        WHERE external_id IS NOT NULL`,
		`CREATE INDEX activities_workspace_id_object_id_index ON activities (workspace_id, object_id)`,
		`CREATE POLICY activities_visible ON activities AS RESTRICTIVE FOR SELECT
        USING ((app_can_see(assignee_id) OR creator_id = app_viewer_id())
            AND (object_id IS NULL OR EXISTS (
                SELECT 1 FROM objects WHERE objects.workspace_id = activities.workspace_id
                    AND objects.id = activities.object_id AND objects.deleted_at IS NULL
            )))`,
		`CREATE TABLE outreach_entries (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        company_id uuid NOT NULL,
        owner_id uuid NOT NULL,
        task_id uuid,
        deal_id uuid,
        first_stage_id uuid,
        reply_stage_id uuid,
        channel varchar(16) NOT NULL,
        recipient_phone varchar(16),
        draft text NOT NULL,
        segment varchar(64),
        priority integer NOT NULL DEFAULT 0,
        needs_site_problem boolean NOT NULL DEFAULT false,
        due_at timestamptz NOT NULL,
        sent_at timestamptz,
        followed_up_at timestamptz,
        replied_at timestamptz,
        finished_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT outreach_entries_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT outreach_entries_company_id_foreign FOREIGN KEY (workspace_id, company_id)
            REFERENCES companies (workspace_id, id) ON DELETE CASCADE,
        CONSTRAINT outreach_entries_owner_id_foreign FOREIGN KEY (workspace_id, owner_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE CASCADE,
        CONSTRAINT outreach_entries_task_id_foreign FOREIGN KEY (workspace_id, task_id)
            REFERENCES activities (workspace_id, id) ON DELETE SET NULL (task_id),
        CONSTRAINT outreach_entries_deal_id_foreign FOREIGN KEY (workspace_id, deal_id)
            REFERENCES deals (workspace_id, id) ON DELETE SET NULL (deal_id),
        CONSTRAINT outreach_entries_first_stage_id_foreign FOREIGN KEY (workspace_id, first_stage_id)
            REFERENCES pipeline_stages (workspace_id, id) ON DELETE SET NULL (first_stage_id),
        CONSTRAINT outreach_entries_reply_stage_id_foreign FOREIGN KEY (workspace_id, reply_stage_id)
            REFERENCES pipeline_stages (workspace_id, id) ON DELETE SET NULL (reply_stage_id)
    )`,
		`CREATE UNIQUE INDEX outreach_entries_workspace_id_company_id_unique ON outreach_entries (workspace_id, company_id)`,
		`CREATE INDEX outreach_entries_workspace_id_channel_recipient_phone_index ON outreach_entries (workspace_id, channel, recipient_phone)`,
		`CREATE INDEX outreach_entries_workspace_id_deal_id_index ON outreach_entries (workspace_id, deal_id)`,
		`CREATE INDEX outreach_entries_workspace_id_owner_id_due_at_index ON outreach_entries (workspace_id, owner_id, due_at) WHERE finished_at IS NULL`,
		`CREATE POLICY outreach_entries_visible ON outreach_entries AS RESTRICTIVE FOR SELECT USING (
            EXISTS (SELECT 1 FROM companies WHERE companies.workspace_id = outreach_entries.workspace_id
                AND companies.id = outreach_entries.company_id AND companies.deleted_at IS NULL)
        )`,
		`CREATE TABLE discovery_searches (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        owner_id uuid NOT NULL,
        town varchar(128) NOT NULL,
        keyword varchar(128) NOT NULL,
        every_days integer NOT NULL DEFAULT 7,
        site_filter varchar(16) NOT NULL DEFAULT 'any',
        auto_add boolean NOT NULL DEFAULT false,
        auto_queue boolean NOT NULL DEFAULT false,
        channel varchar(16) NOT NULL DEFAULT 'whatsapp',
        next_run_at timestamptz NOT NULL,
        last_run_at timestamptz,
        last_found integer NOT NULL DEFAULT 0,
        last_error varchar(1024),
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT discovery_searches_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT discovery_searches_every_days_range CHECK (every_days BETWEEN 1 AND 365),
        CONSTRAINT discovery_searches_owner_id_foreign FOREIGN KEY (workspace_id, owner_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE CASCADE
    )`,
		`CREATE INDEX discovery_searches_workspace_id_next_run_at_index ON discovery_searches (workspace_id, next_run_at) WHERE deleted_at IS NULL`,
		`CREATE INDEX discovery_searches_workspace_id_owner_id_index ON discovery_searches (workspace_id, owner_id)`,
		`CREATE TABLE discoveries (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        search_id uuid,
        source_url varchar(2048) NOT NULL,
        name varchar(256) NOT NULL,
        category varchar(128),
        website varchar(256),
        website_status varchar(32),
        phone varchar(16),
        city varchar(128),
        status varchar(16) NOT NULL DEFAULT 'new',
        company_id uuid,
        decided_by uuid,
        decided_at timestamptz,
        outreach_pending boolean NOT NULL DEFAULT false,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT discoveries_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT discoveries_workspace_id_source_url_unique UNIQUE (workspace_id, source_url),
        CONSTRAINT discoveries_search_id_foreign FOREIGN KEY (workspace_id, search_id)
            REFERENCES discovery_searches (workspace_id, id) ON DELETE SET NULL (search_id),
        CONSTRAINT discoveries_company_id_foreign FOREIGN KEY (workspace_id, company_id)
            REFERENCES companies (workspace_id, id) ON DELETE SET NULL (company_id),
        CONSTRAINT discoveries_decided_by_foreign FOREIGN KEY (workspace_id, decided_by)
            REFERENCES memberships (workspace_id, user_id) ON DELETE SET NULL (decided_by)
    )`,
		`CREATE INDEX discoveries_workspace_id_status_index ON discoveries (workspace_id, status, created_at)`,
		`CREATE INDEX discoveries_workspace_id_search_id_index ON discoveries (workspace_id, search_id)`,
		`CREATE INDEX discoveries_workspace_id_company_id_index ON discoveries (workspace_id, company_id)`,
		`CREATE INDEX discoveries_workspace_id_decided_by_index ON discoveries (workspace_id, decided_by)`,
		`CREATE TABLE quotes (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        deal_id uuid NOT NULL,
        number integer NOT NULL,
        title varchar(256) NOT NULL,
        status varchar(16) NOT NULL DEFAULT 'draft',
        currency varchar(3) NOT NULL,
        subtotal_minor bigint NOT NULL DEFAULT 0,
        discount_minor bigint NOT NULL DEFAULT 0,
        tax_bps integer NOT NULL DEFAULT 0,
        tax_minor bigint NOT NULL DEFAULT 0,
        total_minor bigint NOT NULL DEFAULT 0,
        valid_until date NOT NULL,
        notes text,
        terms text,
        public_token text,
        token_hash varchar(64),
        creator_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        sent_at timestamptz,
        viewed_at timestamptz,
        accepted_at timestamptz,
        accepted_name varchar(128),
        accepted_email varchar(256),
        accepted_ip varchar(64),
        declined_at timestamptz,
        declined_reason varchar(256),
        approval_requested_at timestamptz,
        approval_requester_id uuid REFERENCES users (id) ON DELETE RESTRICT,
        approved_at timestamptz,
        approver_id uuid REFERENCES users (id) ON DELETE RESTRICT,
        approved_discount_bps integer,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT quotes_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT quotes_workspace_id_id_currency_unique UNIQUE (workspace_id, id, currency),
        CONSTRAINT quotes_deal_id_foreign FOREIGN KEY (workspace_id, deal_id)
            REFERENCES deals (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT quotes_tax_bps_range CHECK (tax_bps BETWEEN 0 AND 10000)
    )`,
		`CREATE UNIQUE INDEX quotes_workspace_id_number_unique ON quotes (workspace_id, number)`,
		`CREATE UNIQUE INDEX quotes_token_hash_unique ON quotes (token_hash)`,
		`CREATE INDEX quotes_workspace_id_deal_id_index ON quotes (workspace_id, deal_id)`,
		`CREATE INDEX quotes_workspace_id_creator_id_index ON quotes (workspace_id, creator_id)`,
		`CREATE POLICY quotes_by_token ON quotes FOR SELECT USING (token_hash = app_token_hash())`,
		`CREATE POLICY quotes_visible ON quotes AS RESTRICTIVE FOR SELECT USING (app_viewer_scope() = 'everyone'
        OR EXISTS (SELECT 1 FROM deals d WHERE d.workspace_id = quotes.workspace_id AND d.id = quotes.deal_id))`,
		`CREATE TABLE quote_lines (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        quote_id uuid NOT NULL,
        product_id uuid,
        name varchar(256) NOT NULL,
        description text,
        quantity integer NOT NULL DEFAULT 1,
        unit_price_minor bigint NOT NULL,
        currency varchar(3) NOT NULL,
        discount_bps integer NOT NULL DEFAULT 0,
        total_minor bigint NOT NULL,
        position integer NOT NULL DEFAULT 0,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT quote_lines_quote_id_foreign FOREIGN KEY (workspace_id, quote_id, currency)
            REFERENCES quotes (workspace_id, id, currency) ON DELETE CASCADE ON UPDATE CASCADE,
        CONSTRAINT quote_lines_product_id_foreign FOREIGN KEY (workspace_id, product_id)
            REFERENCES products (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT quote_lines_quantity_positive CHECK (quantity BETWEEN 1 AND 1000000),
        CONSTRAINT quote_lines_discount_bps_range CHECK (discount_bps BETWEEN 0 AND 10000)
    )`,
		`CREATE INDEX quote_lines_workspace_id_quote_id_index ON quote_lines (workspace_id, quote_id, position)`,
		`CREATE INDEX quote_lines_workspace_id_product_id_index ON quote_lines (workspace_id, product_id)`,
		`CREATE POLICY quote_lines_visible ON quote_lines AS RESTRICTIVE FOR SELECT USING (app_viewer_scope() = 'everyone'
        OR EXISTS (SELECT 1 FROM quotes q WHERE q.workspace_id = quote_lines.workspace_id AND q.id = quote_lines.quote_id))`,
		`CREATE TABLE quotas (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        user_id uuid NOT NULL,
        period_on date NOT NULL,
        amount_minor bigint NOT NULL,
        currency varchar(3) NOT NULL,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT quotas_user_id_foreign FOREIGN KEY (workspace_id, user_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE CASCADE,
        CONSTRAINT quotas_period_on_month_start CHECK (extract(day FROM period_on) = 1)
    )`,
		`CREATE UNIQUE INDEX quotas_workspace_id_user_id_period_on_unique ON quotas (workspace_id, user_id, period_on)`,
		`CREATE TABLE portal_users (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        partner_id uuid NOT NULL,
        email varchar(256) NOT NULL,
        name varchar(128) NOT NULL,
        inviter_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        last_signed_in_at timestamptz,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT portal_users_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT portal_users_partner_id_foreign FOREIGN KEY (workspace_id, partner_id)
            REFERENCES partners (workspace_id, id) ON DELETE RESTRICT
    )`,
		`CREATE UNIQUE INDEX portal_users_workspace_id_email_live_unique ON portal_users (workspace_id, lower(email)) WHERE deleted_at IS NULL`,
		`CREATE INDEX portal_users_workspace_id_partner_id_index ON portal_users (workspace_id, partner_id)`,
		`CREATE INDEX portal_users_workspace_id_inviter_id_index ON portal_users (workspace_id, inviter_id)`,
		`CREATE TABLE deal_registrations (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        partner_id uuid NOT NULL,
        portal_user_id uuid NOT NULL,
        company_name varchar(256) NOT NULL,
        contact_name varchar(256) NOT NULL,
        contact_email varchar(256),
        contact_phone varchar(16),
        estimated_value_minor bigint NOT NULL DEFAULT 0,
        currency varchar(3) NOT NULL,
        expected_close_on date,
        notes text,
        status varchar(16) NOT NULL DEFAULT 'pending',
        decider_id uuid REFERENCES users (id) ON DELETE RESTRICT,
        decided_at timestamptz,
        decision_note varchar(1024),
        deal_id uuid,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT deal_registrations_partner_id_foreign FOREIGN KEY (workspace_id, partner_id)
            REFERENCES partners (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT deal_registrations_portal_user_id_foreign FOREIGN KEY (workspace_id, portal_user_id)
            REFERENCES portal_users (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT deal_registrations_deal_id_foreign FOREIGN KEY (workspace_id, deal_id)
            REFERENCES deals (workspace_id, id) ON DELETE RESTRICT
    )`,
		`CREATE INDEX deal_registrations_workspace_id_partner_id_index ON deal_registrations (workspace_id, partner_id, created_at)`,
		`CREATE INDEX deal_registrations_workspace_id_portal_user_id_index ON deal_registrations (workspace_id, portal_user_id)`,
		`CREATE INDEX deal_registrations_workspace_id_deal_id_index ON deal_registrations (workspace_id, deal_id)`,
		`CREATE INDEX deal_registrations_workspace_id_decider_id_index ON deal_registrations (workspace_id, decider_id)`,
		`CREATE INDEX deal_registrations_workspace_id_status_index ON deal_registrations (workspace_id, status)`,
		`CREATE TABLE contact_consents (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        contact_id uuid NOT NULL,
        channel varchar(16) NOT NULL,
        status varchar(16) NOT NULL,
        basis varchar(32) NOT NULL,
        source varchar(64) NOT NULL,
        note varchar(512),
        recorder_id uuid REFERENCES users (id) ON DELETE RESTRICT,
        recorded_at timestamptz NOT NULL,
        CONSTRAINT contact_consents_contact_id_foreign FOREIGN KEY (workspace_id, contact_id)
            REFERENCES contacts (workspace_id, id) ON DELETE RESTRICT
    )`,
		`CREATE INDEX contact_consents_workspace_id_contact_id_index ON contact_consents (workspace_id, contact_id, channel, recorded_at)`,
		`CREATE INDEX contact_consents_workspace_id_recorder_id_index ON contact_consents (workspace_id, recorder_id)`,
		`CREATE TABLE data_requests (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        contact_id uuid NOT NULL,
        kind varchar(16) NOT NULL,
        handler_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        note varchar(512),
        completed_at timestamptz NOT NULL,
        CONSTRAINT data_requests_contact_id_foreign FOREIGN KEY (workspace_id, contact_id)
            REFERENCES contacts (workspace_id, id) ON DELETE RESTRICT
    )`,
		`CREATE INDEX data_requests_workspace_id_completed_at_index ON data_requests (workspace_id, completed_at)`,
		`CREATE INDEX data_requests_workspace_id_contact_id_index ON data_requests (workspace_id, contact_id)`,
		`CREATE INDEX data_requests_workspace_id_handler_id_index ON data_requests (workspace_id, handler_id)`,
		`CREATE TABLE close_reasons (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        outcome varchar(8) NOT NULL,
        label varchar(128) NOT NULL,
        position integer NOT NULL DEFAULT 0,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT close_reasons_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT close_reasons_workspace_id_outcome_label_unique UNIQUE (workspace_id, outcome, label)
    )`,
	},
		"products", "companies", "partners", "contacts", "partner_products", "pipelines", "pipeline_stages",
		"deals", "deal_products", "deal_stage_changes", "commissions", "activities", "quotes", "quote_lines", "quotas",
		"portal_users", "deal_registrations", "contact_consents", "data_requests", "object_types", "objects", "outreach_entries", "discovery_searches", "discoveries", "close_reasons", "exchange_rates",
	)
}
