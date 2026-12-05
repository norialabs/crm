package migrations

import (
	"context"
	"strings"
)

const recordParents = `deal_id uuid,
        company_id uuid,
        contact_id uuid,
        partner_id uuid,
        object_id uuid`

func parentTable(parent string) string {
	if parent == "company" {
		return "companies"
	}

	return parent + "s"
}

func recordParentKeys(table, onDelete string) string {
	keys := ""
	for _, parent := range []string{"deal", "company", "contact", "partner", "object"} {
		keys += `CONSTRAINT ` + table + `_` + parent + `_id_foreign FOREIGN KEY (workspace_id, ` + parent + `_id)
            REFERENCES ` + parentTable(parent) + ` (workspace_id, id) ON DELETE ` + onDelete + `,
        `
	}

	return keys + `CONSTRAINT ` + table + `_one_record CHECK (num_nonnulls(deal_id, company_id, contact_id, partner_id, object_id) = 1)`
}

func recordParentIndexes(table string) []string {
	indexes := make([]string, 0, 4)
	for _, parent := range []string{"deal", "company", "contact", "partner", "object"} {
		indexes = append(indexes, `CREATE INDEX `+table+`_workspace_id_`+parent+`_id_index ON `+table+` (workspace_id, `+parent+`_id)`)
	}

	return indexes
}

func parentsVisible(table string, parents ...string) string {
	conditions := make([]string, 0, len(parents))
	for _, parent := range parents {
		conditions = append(conditions, `(`+parent+`_id IS NULL OR EXISTS (SELECT 1 FROM `+parentTable(parent)+` p
            WHERE p.workspace_id = `+table+`.workspace_id AND p.id = `+table+`.`+parent+`_id))`)
	}

	return `CREATE POLICY ` + table + `_visible ON ` + table + ` AS RESTRICTIVE FOR SELECT USING (app_viewer_scope() = 'everyone'
        OR (` + strings.Join(conditions, "\n        AND ") + `))`
}

func createEngagementTables(ctx context.Context) error {
	statements := []string{
		`CREATE TABLE record_events (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        entity varchar(32) NOT NULL,
        record_id uuid NOT NULL,
        type varchar(64) NOT NULL,
        actor_id uuid REFERENCES users (id) ON DELETE RESTRICT,
        source varchar(16) NOT NULL,
        occurred_at timestamptz NOT NULL,
        CONSTRAINT record_events_workspace_id_id_unique UNIQUE (workspace_id, id)
    )`,
		`CREATE INDEX record_events_workspace_id_entity_record_id_index
        ON record_events (workspace_id, entity, record_id, occurred_at)`,
		`CREATE INDEX record_events_workspace_id_occurred_at_index ON record_events (workspace_id, occurred_at)`,
		`CREATE INDEX record_events_workspace_id_actor_id_index ON record_events (workspace_id, actor_id)`,
		`CREATE TABLE record_event_changes (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        record_event_id uuid NOT NULL,
        field varchar(64) NOT NULL,
        before_value text,
        after_value text,
        CONSTRAINT record_event_changes_record_event_id_foreign FOREIGN KEY (workspace_id, record_event_id)
            REFERENCES record_events (workspace_id, id) ON DELETE CASCADE
    )`,
		`CREATE INDEX record_event_changes_workspace_id_record_event_id_index
        ON record_event_changes (workspace_id, record_event_id)`,
		`CREATE TABLE custom_fields (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        entity varchar(16) NOT NULL,
        object_type_id uuid,
        key varchar(64) NOT NULL,
        label varchar(128) NOT NULL,
        kind varchar(16) NOT NULL,
        position integer NOT NULL DEFAULT 0,
        archived_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT custom_fields_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT custom_fields_object_type_id_foreign FOREIGN KEY (workspace_id, object_type_id)
            REFERENCES object_types (workspace_id, id) ON DELETE RESTRICT
    )`,
		`CREATE UNIQUE INDEX custom_fields_workspace_id_entity_key_unique ON custom_fields (workspace_id, entity, object_type_id, key) NULLS NOT DISTINCT`,
		`CREATE INDEX custom_fields_workspace_id_object_type_id_index ON custom_fields (workspace_id, object_type_id)`,
		`CREATE TABLE custom_field_options (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        custom_field_id uuid NOT NULL,
        label varchar(128) NOT NULL,
        position integer NOT NULL DEFAULT 0,
        archived_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT custom_field_options_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT custom_field_options_workspace_id_custom_field_id_id_unique UNIQUE (workspace_id, custom_field_id, id),
        CONSTRAINT custom_field_options_custom_field_id_foreign FOREIGN KEY (workspace_id, custom_field_id)
            REFERENCES custom_fields (workspace_id, id) ON DELETE RESTRICT
    )`,
		`CREATE INDEX custom_field_options_workspace_id_custom_field_id_index
        ON custom_field_options (workspace_id, custom_field_id, position)`,
		`CREATE TABLE custom_field_values (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        custom_field_id uuid NOT NULL,
        ` + recordParents + `,
        text_value text,
        number_value numeric(24, 6),
        minor_value bigint,
        date_value date,
        boolean_value boolean,
        option_id uuid,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT custom_field_values_custom_field_id_foreign FOREIGN KEY (workspace_id, custom_field_id)
            REFERENCES custom_fields (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT custom_field_values_option_id_foreign FOREIGN KEY (workspace_id, custom_field_id, option_id)
            REFERENCES custom_field_options (workspace_id, custom_field_id, id) ON DELETE RESTRICT,
        ` + recordParentKeys("custom_field_values", "CASCADE") + `
    )`,
		`CREATE UNIQUE INDEX custom_field_values_record_unique ON custom_field_values
        (workspace_id, custom_field_id, coalesce(deal_id, company_id, contact_id, partner_id), option_id) NULLS NOT DISTINCT`,
		`CREATE INDEX custom_field_values_workspace_id_option_id_index ON custom_field_values (workspace_id, option_id)`,
		`CREATE TABLE tags (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        name varchar(64) NOT NULL,
        color varchar(16) NOT NULL DEFAULT 'slate',
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT tags_workspace_id_id_unique UNIQUE (workspace_id, id)
    )`,
		`CREATE UNIQUE INDEX tags_workspace_id_name_live_unique ON tags (workspace_id, lower(name)) WHERE deleted_at IS NULL`,
		`CREATE TABLE taggings (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        tag_id uuid NOT NULL,
        ` + recordParents + `,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT taggings_tag_id_foreign FOREIGN KEY (workspace_id, tag_id)
            REFERENCES tags (workspace_id, id) ON DELETE CASCADE,
        ` + recordParentKeys("taggings", "CASCADE") + `
    )`,
		`CREATE UNIQUE INDEX taggings_record_unique ON taggings
        (workspace_id, tag_id, coalesce(deal_id, company_id, contact_id, partner_id))`,
		`CREATE TABLE saved_views (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        owner_id uuid NOT NULL,
        entity varchar(16) NOT NULL,
        name varchar(64) NOT NULL,
        query varchar(2048) NOT NULL,
        shared boolean NOT NULL DEFAULT false,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT saved_views_owner_id_foreign FOREIGN KEY (workspace_id, owner_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE CASCADE
    )`,
		`CREATE INDEX saved_views_workspace_id_entity_index ON saved_views (workspace_id, entity)`,
		`CREATE INDEX saved_views_workspace_id_owner_id_index ON saved_views (workspace_id, owner_id)`,
		`CREATE TABLE attachments (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        ` + recordParents + `,
        file_name varchar(256) NOT NULL,
        content_type varchar(128) NOT NULL,
        size_bytes bigint NOT NULL,
        path varchar(512) NOT NULL,
        uploader_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT attachments_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT attachments_size_bytes_positive CHECK (size_bytes >= 0),
        ` + recordParentKeys("attachments", "RESTRICT") + `
    )`,
		`CREATE INDEX attachments_workspace_id_uploader_id_index ON attachments (workspace_id, uploader_id)`,
		parentsVisible("attachments", "deal", "company", "contact", "partner", "object"),
		`CREATE TABLE webhook_deliveries (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        webhook_endpoint_id uuid NOT NULL,
        record_event_id uuid NOT NULL,
        event_type varchar(64) NOT NULL,
        payload text NOT NULL,
        status varchar(16) NOT NULL DEFAULT 'pending',
        attempts integer NOT NULL DEFAULT 0,
        response_status integer,
        last_error varchar(1024),
        delivered_at timestamptz,
        failed_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT webhook_deliveries_webhook_endpoint_id_foreign FOREIGN KEY (workspace_id, webhook_endpoint_id)
            REFERENCES webhook_endpoints (workspace_id, id) ON DELETE CASCADE,
        CONSTRAINT webhook_deliveries_record_event_id_foreign FOREIGN KEY (workspace_id, record_event_id)
            REFERENCES record_events (workspace_id, id) ON DELETE CASCADE
    )`,
		`CREATE INDEX webhook_deliveries_workspace_id_webhook_endpoint_id_index
        ON webhook_deliveries (workspace_id, webhook_endpoint_id, created_at)`,
		`CREATE INDEX webhook_deliveries_workspace_id_record_event_id_index ON webhook_deliveries (workspace_id, record_event_id)`,
		`CREATE TABLE mailbox_connections (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        user_id uuid NOT NULL,
        provider varchar(16) NOT NULL,
        email varchar(256) NOT NULL,
        access_token text NOT NULL,
        refresh_token text,
        expires_at timestamptz,
        mail_synced_until timestamptz,
        calendar_synced_at timestamptz,
        status varchar(16) NOT NULL DEFAULT 'active',
        last_error varchar(1024),
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT mailbox_connections_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT mailbox_connections_user_id_foreign FOREIGN KEY (workspace_id, user_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE CASCADE
    )`,
		`CREATE UNIQUE INDEX mailbox_connections_live_unique ON mailbox_connections (workspace_id, user_id, provider, lower(email))
        WHERE deleted_at IS NULL`,
		`CREATE TABLE messages (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        channel varchar(16) NOT NULL,
        direction varchar(16) NOT NULL,
        provider varchar(16) NOT NULL,
        external_id varchar(512),
        thread_key varchar(512),
        from_address varchar(256),
        from_name varchar(256),
        to_addresses text,
        cc_addresses text,
        subject varchar(1024),
        body_text text,
        snippet varchar(512),
        status varchar(16) NOT NULL,
        error varchar(1024),
        ai_intent varchar(32),
        ai_sentiment varchar(16),
        ai_summary varchar(512),
        sent_at timestamptz NOT NULL,
        contact_id uuid,
        company_id uuid,
        deal_id uuid,
        partner_id uuid,
        mailbox_connection_id uuid,
        user_id uuid REFERENCES users (id) ON DELETE RESTRICT,
        tracking_token varchar(32),
        opens integer NOT NULL DEFAULT 0,
        clicks integer NOT NULL DEFAULT 0,
        opened_at timestamptz,
        clicked_at timestamptz,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT messages_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT messages_contact_id_foreign FOREIGN KEY (workspace_id, contact_id)
            REFERENCES contacts (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT messages_company_id_foreign FOREIGN KEY (workspace_id, company_id)
            REFERENCES companies (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT messages_deal_id_foreign FOREIGN KEY (workspace_id, deal_id)
            REFERENCES deals (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT messages_partner_id_foreign FOREIGN KEY (workspace_id, partner_id)
            REFERENCES partners (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT messages_mailbox_connection_id_foreign FOREIGN KEY (workspace_id, mailbox_connection_id)
            REFERENCES mailbox_connections (workspace_id, id) ON DELETE SET NULL (mailbox_connection_id)
    )`,
		`CREATE UNIQUE INDEX messages_workspace_id_provider_external_id_unique ON messages (workspace_id, provider, external_id)
        WHERE external_id IS NOT NULL`,
		`CREATE INDEX messages_workspace_id_contact_id_index ON messages (workspace_id, contact_id, sent_at)`,
		`CREATE UNIQUE INDEX messages_tracking_token_unique ON messages (tracking_token) WHERE tracking_token IS NOT NULL`,
		`CREATE INDEX messages_workspace_id_company_id_index ON messages (workspace_id, company_id, sent_at)`,
		`CREATE INDEX messages_workspace_id_deal_id_index ON messages (workspace_id, deal_id, sent_at)`,
		`CREATE INDEX messages_workspace_id_partner_id_index ON messages (workspace_id, partner_id)`,
		`CREATE INDEX messages_workspace_id_mailbox_connection_id_index ON messages (workspace_id, mailbox_connection_id)`,
		`CREATE INDEX messages_workspace_id_user_id_index ON messages (workspace_id, user_id)`,
		`CREATE INDEX messages_workspace_id_sent_at_index ON messages (workspace_id, sent_at)`,
		parentsVisible("messages", "deal", "company", "contact", "partner"),
		`CREATE TABLE sequences (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        name varchar(128) NOT NULL,
        active boolean NOT NULL DEFAULT true,
        stop_on_reply boolean NOT NULL DEFAULT true,
        creator_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT sequences_workspace_id_id_unique UNIQUE (workspace_id, id)
    )`,
		`CREATE INDEX sequences_workspace_id_creator_id_index ON sequences (workspace_id, creator_id)`,
		`CREATE TABLE sequence_steps (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        sequence_id uuid NOT NULL,
        position integer NOT NULL DEFAULT 0,
        wait_days integer NOT NULL DEFAULT 0,
        channel varchar(16) NOT NULL,
        subject varchar(256),
        body text NOT NULL,
        written_by_ai boolean NOT NULL DEFAULT false,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT sequence_steps_sequence_id_foreign FOREIGN KEY (workspace_id, sequence_id)
            REFERENCES sequences (workspace_id, id) ON DELETE CASCADE,
        CONSTRAINT sequence_steps_wait_days_range CHECK (wait_days BETWEEN 0 AND 365)
    )`,
		`CREATE INDEX sequence_steps_workspace_id_sequence_id_index ON sequence_steps (workspace_id, sequence_id, position)`,
		`CREATE TABLE sequence_enrollments (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        sequence_id uuid NOT NULL,
        contact_id uuid NOT NULL,
        deal_id uuid,
        enroller_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        step_position integer NOT NULL DEFAULT 0,
        next_run_at timestamptz,
        status varchar(16) NOT NULL DEFAULT 'active',
        stopped_reason varchar(256),
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT sequence_enrollments_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT sequence_enrollments_sequence_id_foreign FOREIGN KEY (workspace_id, sequence_id)
            REFERENCES sequences (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT sequence_enrollments_contact_id_foreign FOREIGN KEY (workspace_id, contact_id)
            REFERENCES contacts (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT sequence_enrollments_deal_id_foreign FOREIGN KEY (workspace_id, deal_id)
            REFERENCES deals (workspace_id, id) ON DELETE RESTRICT
    )`,
		`CREATE UNIQUE INDEX sequence_enrollments_active_unique ON sequence_enrollments (workspace_id, sequence_id, contact_id)
        WHERE status = 'active'`,
		`CREATE INDEX sequence_enrollments_workspace_id_due_index ON sequence_enrollments (workspace_id, status, next_run_at)`,
		`CREATE INDEX sequence_enrollments_workspace_id_sequence_id_index ON sequence_enrollments (workspace_id, sequence_id)`,
		`CREATE INDEX sequence_enrollments_workspace_id_contact_id_index ON sequence_enrollments (workspace_id, contact_id)`,
		`CREATE INDEX sequence_enrollments_workspace_id_deal_id_index ON sequence_enrollments (workspace_id, deal_id)`,
		`CREATE INDEX sequence_enrollments_workspace_id_enroller_id_index ON sequence_enrollments (workspace_id, enroller_id)`,
		`CREATE TABLE automations (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        name varchar(128) NOT NULL,
        trigger varchar(64) NOT NULL,
        active boolean NOT NULL DEFAULT true,
        creator_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        run_count integer NOT NULL DEFAULT 0,
        last_run_at timestamptz,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT automations_workspace_id_id_unique UNIQUE (workspace_id, id)
    )`,
		`CREATE INDEX automations_workspace_id_trigger_index ON automations (workspace_id, trigger)`,
		`CREATE INDEX automations_workspace_id_creator_id_index ON automations (workspace_id, creator_id)`,
		`CREATE TABLE automation_conditions (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        automation_id uuid NOT NULL,
        field varchar(64) NOT NULL,
        operator varchar(16) NOT NULL,
        value varchar(1024),
        position integer NOT NULL DEFAULT 0,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT automation_conditions_automation_id_foreign FOREIGN KEY (workspace_id, automation_id)
            REFERENCES automations (workspace_id, id) ON DELETE CASCADE
    )`,
		`CREATE INDEX automation_conditions_workspace_id_automation_id_index ON automation_conditions (workspace_id, automation_id)`,
		`CREATE TABLE automation_actions (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        automation_id uuid NOT NULL,
        kind varchar(32) NOT NULL,
        position integer NOT NULL DEFAULT 0,
        delay_minutes integer NOT NULL DEFAULT 0,
        subject varchar(256),
        body text,
        assignee_id uuid,
        stage_id uuid,
        tag_id uuid,
        sequence_id uuid,
        field varchar(64),
        value varchar(1024),
        due_in_days integer,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT automation_actions_automation_id_foreign FOREIGN KEY (workspace_id, automation_id)
            REFERENCES automations (workspace_id, id) ON DELETE CASCADE,
        CONSTRAINT automation_actions_assignee_id_foreign FOREIGN KEY (workspace_id, assignee_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE SET NULL (assignee_id),
        CONSTRAINT automation_actions_stage_id_foreign FOREIGN KEY (workspace_id, stage_id)
            REFERENCES pipeline_stages (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT automation_actions_tag_id_foreign FOREIGN KEY (workspace_id, tag_id)
            REFERENCES tags (workspace_id, id) ON DELETE SET NULL (tag_id),
        CONSTRAINT automation_actions_sequence_id_foreign FOREIGN KEY (workspace_id, sequence_id)
            REFERENCES sequences (workspace_id, id) ON DELETE SET NULL (sequence_id),
        CONSTRAINT automation_actions_delay_minutes_range CHECK (delay_minutes BETWEEN 0 AND 525600)
    )`,
		`CREATE INDEX automation_actions_workspace_id_automation_id_index ON automation_actions (workspace_id, automation_id, position)`,
		`CREATE INDEX automation_actions_workspace_id_assignee_id_index ON automation_actions (workspace_id, assignee_id)`,
		`CREATE INDEX automation_actions_workspace_id_stage_id_index ON automation_actions (workspace_id, stage_id)`,
		`CREATE INDEX automation_actions_workspace_id_tag_id_index ON automation_actions (workspace_id, tag_id)`,
		`CREATE INDEX automation_actions_workspace_id_sequence_id_index ON automation_actions (workspace_id, sequence_id)`,
		`CREATE TABLE automation_runs (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        automation_id uuid NOT NULL,
        record_event_id uuid,
        entity varchar(32) NOT NULL,
        record_id uuid NOT NULL,
        status varchar(16) NOT NULL,
        detail varchar(1024),
        ran_at timestamptz NOT NULL,
        CONSTRAINT automation_runs_automation_id_foreign FOREIGN KEY (workspace_id, automation_id)
            REFERENCES automations (workspace_id, id) ON DELETE RESTRICT,
        CONSTRAINT automation_runs_record_event_id_foreign FOREIGN KEY (workspace_id, record_event_id)
            REFERENCES record_events (workspace_id, id) ON DELETE RESTRICT
    )`,
		`CREATE INDEX automation_runs_workspace_id_automation_id_index ON automation_runs (workspace_id, automation_id, ran_at)`,
		`CREATE INDEX automation_runs_workspace_id_record_event_id_index ON automation_runs (workspace_id, record_event_id)`,
		`CREATE TABLE ai_insights (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        ` + recordParents + `,
        kind varchar(32) NOT NULL,
        content text NOT NULL,
        model varchar(64) NOT NULL,
        requester_id uuid REFERENCES users (id) ON DELETE RESTRICT,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        ` + recordParentKeys("ai_insights", "CASCADE") + `
    )`,
		`CREATE UNIQUE INDEX ai_insights_record_kind_unique ON ai_insights
        (workspace_id, kind, coalesce(deal_id, company_id, contact_id, partner_id, object_id))`,
		`CREATE INDEX ai_insights_workspace_id_requester_id_index ON ai_insights (workspace_id, requester_id)`,
		`CREATE TABLE agents (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        kind varchar(16) NOT NULL,
        name varchar(128) NOT NULL,
        instructions text NOT NULL DEFAULT '',
        owner_id uuid,
        cadence varchar(16) NOT NULL,
        run_hour smallint NOT NULL DEFAULT 7,
        run_weekday smallint,
        applies_changes boolean NOT NULL DEFAULT false,
        change_mode varchar(8),
        message_mode varchar(8),
        event_trigger varchar(32),
        enabled boolean NOT NULL DEFAULT false,
        budget_minor bigint,
        currency varchar(3) NOT NULL DEFAULT 'USD',
        next_run_at timestamptz,
        last_run_at timestamptz,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT agents_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT agents_owner_id_foreign FOREIGN KEY (workspace_id, owner_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE SET NULL (owner_id)
    )`,
		`CREATE UNIQUE INDEX agents_workspace_id_kind_unique ON agents (workspace_id, kind) WHERE kind <> 'custom' AND deleted_at IS NULL`,
		`CREATE INDEX agents_workspace_id_owner_id_index ON agents (workspace_id, owner_id)`,
		`CREATE INDEX agents_workspace_id_event_trigger_index ON agents (workspace_id, event_trigger) WHERE enabled AND deleted_at IS NULL AND event_trigger IS NOT NULL`,
		`CREATE INDEX agents_due_index ON agents (workspace_id, next_run_at) WHERE enabled AND deleted_at IS NULL`,
		`CREATE TABLE agent_runs (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        agent_id uuid NOT NULL,
        user_id uuid REFERENCES users (id) ON DELETE RESTRICT,
        status varchar(16) NOT NULL,
        summary text,
        error varchar(1024),
        proposed integer NOT NULL DEFAULT 0,
        applied integer NOT NULL DEFAULT 0,
        started_at timestamptz NOT NULL,
        finished_at timestamptz NOT NULL,
        CONSTRAINT agent_runs_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT agent_runs_agent_id_foreign FOREIGN KEY (workspace_id, agent_id) REFERENCES agents (workspace_id, id)
    )`,
		`CREATE INDEX agent_runs_workspace_id_agent_id_started_at_index ON agent_runs (workspace_id, agent_id, started_at)`,
		`CREATE INDEX agent_runs_workspace_id_user_id_index ON agent_runs (workspace_id, user_id)`,
		`CREATE TABLE ai_usage (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        user_id uuid REFERENCES users (id) ON DELETE RESTRICT,
        agent_id uuid,
        feature varchar(32) NOT NULL,
        model varchar(64) NOT NULL,
        input_tokens integer NOT NULL,
        output_tokens integer NOT NULL,
        cost_usd numeric(24, 12),
        created_at timestamptz NOT NULL,
        CONSTRAINT ai_usage_agent_id_foreign FOREIGN KEY (workspace_id, agent_id) REFERENCES agents (workspace_id, id)
    )`,
		`CREATE INDEX ai_usage_workspace_id_created_at_index ON ai_usage (workspace_id, created_at)`,
		`CREATE TABLE knowledge_sources (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        title varchar(256) NOT NULL,
        kind varchar(16) NOT NULL,
        url varchar(2048),
        status varchar(16) NOT NULL DEFAULT 'pending',
        error varchar(1024),
        chunks integer NOT NULL DEFAULT 0,
        refresh_days integer NOT NULL DEFAULT 0,
        next_refresh_at timestamptz,
        last_read_at timestamptz,
        content_hash varchar(64),
        creator_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT knowledge_sources_workspace_id_id_unique UNIQUE (workspace_id, id)
    )`,
		`CREATE INDEX knowledge_sources_workspace_id_creator_id_index ON knowledge_sources (workspace_id, creator_id)`,
		`CREATE INDEX knowledge_sources_workspace_id_next_refresh_at_index ON knowledge_sources (workspace_id, next_refresh_at) WHERE deleted_at IS NULL AND refresh_days > 0`,
		`CREATE TABLE knowledge_chunks (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        source_id uuid NOT NULL,
        position integer NOT NULL,
        content text NOT NULL,
        created_at timestamptz NOT NULL,
        CONSTRAINT knowledge_chunks_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT knowledge_chunks_source_id_foreign FOREIGN KEY (workspace_id, source_id)
            REFERENCES knowledge_sources (workspace_id, id) ON DELETE CASCADE
    )`,
		`CREATE INDEX knowledge_chunks_workspace_id_source_id_index ON knowledge_chunks (workspace_id, source_id, position)`,
		`CREATE TABLE message_templates (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        name varchar(128) NOT NULL,
        channel varchar(16) NOT NULL,
        subject varchar(256),
        body text NOT NULL,
        creator_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        shared boolean NOT NULL DEFAULT true,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT message_templates_workspace_id_id_unique UNIQUE (workspace_id, id)
    )`,
		`CREATE INDEX message_templates_workspace_id_creator_id_index ON message_templates (workspace_id, creator_id)`,
		`CREATE TABLE forms (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        name varchar(128) NOT NULL,
        token varchar(32) NOT NULL,
        title varchar(128) NOT NULL,
        intro varchar(1024),
        thanks varchar(512),
        submit_label varchar(64),
        consent_text varchar(512),
        creates_deal boolean NOT NULL DEFAULT false,
        pipeline_stage_id uuid,
        assignment varchar(16) NOT NULL DEFAULT 'fixed',
        owner_id uuid,
        team_id uuid,
        last_assignee_id uuid,
        active boolean NOT NULL DEFAULT true,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT forms_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT forms_pipeline_stage_id_foreign FOREIGN KEY (workspace_id, pipeline_stage_id)
            REFERENCES pipeline_stages (workspace_id, id) ON DELETE SET NULL (pipeline_stage_id),
        CONSTRAINT forms_owner_id_foreign FOREIGN KEY (workspace_id, owner_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE SET NULL (owner_id),
        CONSTRAINT forms_team_id_foreign FOREIGN KEY (workspace_id, team_id)
            REFERENCES teams (workspace_id, id) ON DELETE SET NULL (team_id),
        CONSTRAINT forms_last_assignee_id_foreign FOREIGN KEY (workspace_id, last_assignee_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE SET NULL (last_assignee_id)
    )`,
		`CREATE TABLE form_fields (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        form_id uuid NOT NULL,
        position integer NOT NULL DEFAULT 0,
        kind varchar(16) NOT NULL,
        custom_field_id uuid,
        label varchar(128) NOT NULL,
        placeholder varchar(256),
        required boolean NOT NULL DEFAULT false,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT form_fields_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT form_fields_form_id_foreign FOREIGN KEY (workspace_id, form_id)
            REFERENCES forms (workspace_id, id) ON DELETE CASCADE,
        CONSTRAINT form_fields_custom_field_id_foreign FOREIGN KEY (workspace_id, custom_field_id)
            REFERENCES custom_fields (workspace_id, id) ON DELETE CASCADE
    )`,
		`CREATE UNIQUE INDEX form_fields_form_id_kind_unique ON form_fields (workspace_id, form_id, kind) WHERE kind <> 'custom'`,
		`CREATE UNIQUE INDEX form_fields_form_id_custom_field_id_unique ON form_fields (workspace_id, form_id, custom_field_id) WHERE custom_field_id IS NOT NULL`,
		`CREATE UNIQUE INDEX forms_token_unique ON forms (token)`,
		`CREATE INDEX forms_workspace_id_pipeline_stage_id_index ON forms (workspace_id, pipeline_stage_id)`,
		`CREATE INDEX forms_workspace_id_owner_id_index ON forms (workspace_id, owner_id)`,
		`CREATE INDEX forms_workspace_id_team_id_index ON forms (workspace_id, team_id)`,
		`CREATE INDEX forms_workspace_id_last_assignee_id_index ON forms (workspace_id, last_assignee_id)`,
		`CREATE POLICY forms_by_token ON forms FOR SELECT USING (token = app_token_hash())`,
		`CREATE TABLE form_submissions (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        form_id uuid NOT NULL,
        contact_id uuid,
        deal_id uuid,
        created_at timestamptz NOT NULL,
        CONSTRAINT form_submissions_form_id_foreign FOREIGN KEY (workspace_id, form_id)
            REFERENCES forms (workspace_id, id) ON DELETE CASCADE,
        CONSTRAINT form_submissions_contact_id_foreign FOREIGN KEY (workspace_id, contact_id)
            REFERENCES contacts (workspace_id, id) ON DELETE SET NULL (contact_id),
        CONSTRAINT form_submissions_deal_id_foreign FOREIGN KEY (workspace_id, deal_id)
            REFERENCES deals (workspace_id, id) ON DELETE SET NULL (deal_id)
    )`,
		`CREATE INDEX form_submissions_workspace_id_form_id_index ON form_submissions (workspace_id, form_id, created_at)`,
		`CREATE INDEX form_submissions_workspace_id_contact_id_index ON form_submissions (workspace_id, contact_id)`,
		`CREATE INDEX form_submissions_workspace_id_deal_id_index ON form_submissions (workspace_id, deal_id)`,
		`CREATE TABLE reports (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        name varchar(128) NOT NULL,
        spec jsonb NOT NULL,
        creator_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        shared boolean NOT NULL DEFAULT false,
        pinned boolean NOT NULL DEFAULT false,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT reports_workspace_id_id_unique UNIQUE (workspace_id, id)
    )`,
		`CREATE INDEX reports_workspace_id_creator_id_index ON reports (workspace_id, creator_id)`,
		`CREATE TABLE agent_actions (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        requester_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        agent_id uuid,
        tool varchar(64) NOT NULL,
        arguments jsonb NOT NULL,
        summary varchar(512) NOT NULL,
        status varchar(16) NOT NULL,
        model varchar(64),
        entity varchar(32),
        record_id uuid,
        previous_value text,
        applied_value text,
        enrollment_id uuid,
        step_position integer,
        step_id uuid,
        error varchar(1024),
        decider_id uuid REFERENCES users (id) ON DELETE RESTRICT,
        decided_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT agent_actions_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT agent_actions_agent_id_foreign FOREIGN KEY (workspace_id, agent_id) REFERENCES agents (workspace_id, id),
        CONSTRAINT agent_actions_enrollment_id_foreign FOREIGN KEY (workspace_id, enrollment_id)
            REFERENCES sequence_enrollments (workspace_id, id) ON DELETE RESTRICT
    )`,
		`CREATE INDEX agent_actions_workspace_id_enrollment_id_index ON agent_actions (workspace_id, enrollment_id) WHERE enrollment_id IS NOT NULL`,
		`CREATE FUNCTION dismiss_enrollment_proposals() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            UPDATE agent_actions SET status = 'dismissed', decided_at = NEW.updated_at, updated_at = NEW.updated_at
            WHERE workspace_id = NEW.workspace_id AND enrollment_id = NEW.id AND status = 'proposed';
            RETURN NEW;
        END
    $$`,
		`CREATE TRIGGER sequence_enrollments_dismiss_proposals AFTER UPDATE OF status ON sequence_enrollments
        FOR EACH ROW WHEN (OLD.status = 'active' AND NEW.status <> 'active') EXECUTE FUNCTION dismiss_enrollment_proposals()`,
		`CREATE TABLE ai_reservations (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        agent_id uuid,
        model varchar(64) NOT NULL,
        input_tokens integer NOT NULL,
        output_tokens integer NOT NULL,
        cost_usd numeric(24, 12) NOT NULL,
        expires_at timestamptz NOT NULL,
        created_at timestamptz NOT NULL,
        CONSTRAINT ai_reservations_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT ai_reservations_agent_id_foreign FOREIGN KEY (workspace_id, agent_id) REFERENCES agents (workspace_id, id)
    )`,
		`CREATE INDEX ai_reservations_workspace_id_expires_at_index ON ai_reservations (workspace_id, expires_at)`,
		`CREATE INDEX agent_actions_workspace_id_agent_id_index ON agent_actions (workspace_id, agent_id)`,
		`CREATE INDEX agent_actions_workspace_id_requester_id_status_index ON agent_actions (workspace_id, requester_id, status)`,
		`CREATE INDEX agent_actions_workspace_id_decider_id_index ON agent_actions (workspace_id, decider_id)`,
		`CREATE INDEX ai_usage_workspace_id_user_id_index ON ai_usage (workspace_id, user_id)`,
		`CREATE INDEX ai_usage_workspace_id_agent_id_created_at_index ON ai_usage (workspace_id, agent_id, created_at)`,
		`CREATE TABLE booking_connections (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        user_id uuid NOT NULL,
        provider varchar(16) NOT NULL,
        base_url varchar(256) NOT NULL,
        api_key text NOT NULL,
        username varchar(128),
        webhook_id varchar(64),
        webhook_secret text NOT NULL,
        status varchar(16) NOT NULL DEFAULT 'active',
        last_error varchar(1024),
        last_booking_at timestamptz,
        deleted_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT booking_connections_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT booking_connections_user_id_foreign FOREIGN KEY (workspace_id, user_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE CASCADE
    )`,
		`CREATE UNIQUE INDEX booking_connections_workspace_id_user_id_provider_live_unique
        ON booking_connections (workspace_id, user_id, provider) WHERE deleted_at IS NULL`,
		`CREATE TABLE call_settings (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        assignee_id uuid,
        callback_tasks boolean NOT NULL DEFAULT true,
        callback_minutes integer NOT NULL DEFAULT 15,
        missed_template varchar(128),
        answered_template varchar(128),
        template_language varchar(16) NOT NULL DEFAULT 'en',
        start_hour smallint NOT NULL DEFAULT 8,
        end_hour smallint NOT NULL DEFAULT 20,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT call_settings_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT call_settings_workspace_id_unique UNIQUE (workspace_id),
        CONSTRAINT call_settings_hours_range CHECK (start_hour BETWEEN 0 AND 23 AND end_hour BETWEEN 1 AND 24 AND start_hour < end_hour),
        CONSTRAINT call_settings_callback_minutes_range CHECK (callback_minutes BETWEEN 0 AND 10080),
        CONSTRAINT call_settings_assignee_id_foreign FOREIGN KEY (workspace_id, assignee_id)
            REFERENCES memberships (workspace_id, user_id) ON DELETE SET NULL (assignee_id)
    )`,
		`CREATE INDEX call_settings_workspace_id_assignee_id_index ON call_settings (workspace_id, assignee_id)`,
		`CREATE EXTENSION IF NOT EXISTS vector`,
		`CREATE TABLE embeddings (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        entity varchar(16) NOT NULL,
        record_id uuid NOT NULL,
        model varchar(64) NOT NULL,
        content_hash varchar(64) NOT NULL,
        embedding halfvec(3072) NOT NULL,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT embeddings_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT embeddings_workspace_id_entity_record_id_unique UNIQUE (workspace_id, entity, record_id)
    )`,
		`CREATE TABLE notifications (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        user_id uuid NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
        kind varchar(32) NOT NULL,
        title varchar(256) NOT NULL,
        body varchar(512),
        url varchar(512) NOT NULL,
        read_at timestamptz,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT notifications_workspace_id_id_unique UNIQUE (workspace_id, id)
    )`,
		`CREATE INDEX notifications_workspace_id_user_id_created_at_index ON notifications (workspace_id, user_id, created_at)`,
		`CREATE INDEX notifications_workspace_id_user_id_unread_index ON notifications (workspace_id, user_id) WHERE read_at IS NULL`,
		`CREATE TABLE notification_preferences (
        id uuid PRIMARY KEY DEFAULT uuidv7(),
        workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
        user_id uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
        kind varchar(32) NOT NULL,
        in_app boolean NOT NULL,
        email boolean NOT NULL,
        sms boolean NOT NULL DEFAULT false,
        whatsapp boolean NOT NULL DEFAULT false,
        telegram boolean NOT NULL DEFAULT false,
        created_at timestamptz NOT NULL,
        updated_at timestamptz NOT NULL,
        CONSTRAINT notification_preferences_workspace_id_id_unique UNIQUE (workspace_id, id),
        CONSTRAINT notification_preferences_workspace_id_user_id_kind_unique UNIQUE (workspace_id, user_id, kind)
    )`,
	}
	for _, table := range []string{"custom_field_values", "taggings", "attachments", "ai_insights"} {
		statements = append(statements, recordParentIndexes(table)...)
	}

	return run(ctx, statements,
		"record_events", "record_event_changes", "custom_fields", "custom_field_options", "custom_field_values",
		"tags", "taggings", "saved_views", "attachments", "webhook_deliveries", "mailbox_connections", "messages",
		"sequences", "sequence_steps", "sequence_enrollments", "automations", "automation_conditions",
		"automation_actions", "automation_runs", "ai_insights", "agents", "agent_runs", "ai_usage", "knowledge_sources", "knowledge_chunks", "message_templates", "forms", "form_fields", "form_submissions", "reports", "agent_actions", "ai_reservations", "notifications", "notification_preferences", "embeddings", "booking_connections", "call_settings",
	)
}
