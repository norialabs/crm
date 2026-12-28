package migrations

import (
	"context"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/schema"
)

func createEngagementTables(ctx context.Context) error {
	for _, create := range []func(context.Context) error{
		createEventAndRecordToolTables,
		createMessagingAndSequenceTables,
		createAutomationAndAITables,
		createFormAndCommunicationTables,
	} {
		if err := create(ctx); err != nil {
			return err
		}
	}

	return protectWorkspaceTables(ctx,
		"record_events", "record_event_changes", "custom_fields", "custom_field_options", "custom_field_values",
		"tags", "taggings", "saved_views", "attachments", "webhook_deliveries", "mailbox_connections", "messages", "channel_connections", "whatsapp_threads",
		"sequences", "sequence_steps", "sequence_enrollments", "automations", "automation_conditions",
		"automation_actions", "automation_runs", "ai_insights", "agents", "agent_runs", "ai_usage", "knowledge_sources", "knowledge_chunks", "message_templates", "forms", "form_fields", "form_submissions", "reports", "agent_actions", "ai_reservations", "notifications", "notification_preferences", "embeddings", "booking_connections", "call_settings",
	)
}

func createEventAndRecordToolTables(ctx context.Context) error {
	if err := createTable(ctx, "record_events", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "record_events")
		table.String("entity").Length(32)
		table.UUID("record_id")
		table.String("type").Length(64)
		table.ForeignUUID("actor_id").Nullable().References("users").RestrictOnDelete().Name("record_events_actor_id_fkey")
		table.String("source").Length(16)
		jsonbObject(table, "record_events", "metadata")
		table.TimestampTZ("occurred_at")

		workspaceKey(table)
		table.Index("workspace_id", "entity", "record_id", "occurred_at").Name("record_events_workspace_id_entity_record_id_index")
		table.Index("workspace_id", "occurred_at")
		table.Index("workspace_id", "actor_id")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "record_event_changes", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "record_event_changes")
		table.UUID("record_event_id")
		table.String("field").Length(64)
		table.Text("before_value").Nullable()
		table.Text("after_value").Nullable()

		table.Foreign("workspace_id", "record_event_id").References("record_events", "workspace_id", "id").CascadeOnDelete().Name("record_event_changes_record_event_id_foreign")
		table.Index("workspace_id", "record_event_id")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "custom_fields", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "custom_fields")
		table.String("entity").Length(16)
		table.UUID("object_type_id").Nullable()
		table.String("key").Length(64)
		table.String("label").Length(128)
		table.String("kind").Length(16)
		table.Integer("position").Default(0)
		table.TimestampTZ("archived_at").Nullable()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Foreign("workspace_id", "object_type_id").References("object_types", "workspace_id", "id").RestrictOnDelete().Name("custom_fields_object_type_id_foreign")
		table.Index("workspace_id", "object_type_id")
	},
		`CREATE UNIQUE INDEX custom_fields_workspace_id_entity_key_unique ON custom_fields (workspace_id, entity, object_type_id, key) NULLS NOT DISTINCT`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "custom_field_options", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "custom_field_options")
		table.UUID("custom_field_id")
		table.String("label").Length(128)
		table.Integer("position").Default(0)
		table.TimestampTZ("archived_at").Nullable()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Unique("workspace_id", "custom_field_id", "id")
		table.Foreign("workspace_id", "custom_field_id").References("custom_fields", "workspace_id", "id").RestrictOnDelete().Name("custom_field_options_custom_field_id_foreign")
		table.Index("workspace_id", "custom_field_id", "position").Name("custom_field_options_workspace_id_custom_field_id_index")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "custom_field_values", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "custom_field_values")
		table.UUID("custom_field_id")
		recordParents(table, "custom_field_values", true)
		table.Text("text_value").Nullable()
		table.Decimal("number_value", 24, 6).Nullable()
		table.BigInteger("minor_value").Nullable()
		table.Date("date_value").Nullable()
		table.Boolean("boolean_value").Nullable()
		table.UUID("option_id").Nullable()
		requiredTimestamps(table)

		table.Foreign("workspace_id", "custom_field_id").References("custom_fields", "workspace_id", "id").RestrictOnDelete().Name("custom_field_values_custom_field_id_foreign")
		table.Foreign("workspace_id", "custom_field_id", "option_id").References("custom_field_options", "workspace_id", "custom_field_id", "id").RestrictOnDelete().Name("custom_field_values_option_id_foreign")
		table.Index("workspace_id", "option_id")
	},
		`CREATE UNIQUE INDEX custom_field_values_record_unique ON custom_field_values
        (workspace_id, custom_field_id, coalesce(deal_id, company_id, contact_id, partner_id), option_id) NULLS NOT DISTINCT`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "tags", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "tags")
		table.String("name").Length(64)
		table.String("color").Length(16).Default("slate")
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
	},
		`CREATE UNIQUE INDEX tags_workspace_id_name_live_unique ON tags (workspace_id, lower(name)) WHERE deleted_at IS NULL`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "taggings", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "taggings")
		table.UUID("tag_id")
		recordParents(table, "taggings", true)
		requiredTimestamps(table)

		table.Foreign("workspace_id", "tag_id").References("tags", "workspace_id", "id").CascadeOnDelete().Name("taggings_tag_id_foreign")
	},
		`CREATE UNIQUE INDEX taggings_record_unique ON taggings
        (workspace_id, tag_id, coalesce(deal_id, company_id, contact_id, partner_id))`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "saved_views", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "saved_views")
		table.UUID("owner_id")
		table.String("entity").Length(16)
		table.String("name").Length(64)
		table.String("query").Length(2048)
		table.Boolean("shared").Default(false)
		requiredTimestamps(table)

		table.Foreign("workspace_id", "owner_id").References("memberships", "workspace_id", "user_id").CascadeOnDelete().Name("saved_views_owner_id_foreign")
		table.Index("workspace_id", "entity")
		table.Index("workspace_id", "owner_id")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "attachments", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "attachments")
		recordParents(table, "attachments", false)
		table.String("file_name").Length(256)
		table.String("label").Length(64).Nullable()
		table.String("content_type").Length(128)
		table.BigInteger("size_bytes")
		table.String("path").Length(512)
		table.ForeignUUID("uploader_id").References("users").RestrictOnDelete().Name("attachments_uploader_id_fkey")
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Check("attachments_size_bytes_positive", "size_bytes >= 0")
		table.Index("workspace_id", "uploader_id")
	}); err != nil {
		return err
	}

	return execStatements(ctx,
		parentsVisible("attachments", "deal", "company", "contact", "partner", "object"),
	)
}

func createMessagingAndSequenceTables(ctx context.Context) error {
	if err := createTable(ctx, "channel_connections", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "channel_connections")
		table.String("channel").Length(16)
		table.String("provider").Length(32).Default("")
		table.String("name").Length(128).Default("")
		table.Boolean("is_default").Default(false)
		table.Boolean("enabled").Default(true)
		table.String("status").Length(16).Default("active")
		table.String("sender").Length(256)
		jsonbObject(table, "channel_connections", "config")
		table.Text("credentials")
		table.TimestampTZ("verified_at").Nullable()
		table.String("last_error").Length(1024).Nullable()
		requiredTimestamps(table)
		workspaceKey(table)
		table.Unique("workspace_id", "channel", "provider", "sender")
		table.Index("workspace_id", "channel", "enabled")
	},
		`CREATE UNIQUE INDEX channel_connections_default_unique ON channel_connections (workspace_id, channel) WHERE is_default`,
		`CREATE UNIQUE INDEX channel_connections_whatsapp_sender_unique ON channel_connections (sender) WHERE channel = 'whatsapp' AND enabled`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "webhook_deliveries", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "webhook_deliveries")
		table.UUID("webhook_endpoint_id")
		table.UUID("record_event_id")
		table.String("event_type").Length(64)
		table.Text("payload")
		table.String("status").Length(16).Default("pending")
		table.Integer("attempts").Default(0)
		table.Integer("response_status").Nullable()
		table.String("last_error").Length(1024).Nullable()
		table.TimestampTZ("delivered_at").Nullable()
		table.TimestampTZ("failed_at").Nullable()
		requiredTimestamps(table)

		table.Foreign("workspace_id", "webhook_endpoint_id").References("webhook_endpoints", "workspace_id", "id").CascadeOnDelete().Name("webhook_deliveries_webhook_endpoint_id_foreign")
		table.Foreign("workspace_id", "record_event_id").References("record_events", "workspace_id", "id").CascadeOnDelete().Name("webhook_deliveries_record_event_id_foreign")
		table.Index("workspace_id", "webhook_endpoint_id", "created_at").Name("webhook_deliveries_workspace_id_webhook_endpoint_id_index")
		table.Index("workspace_id", "record_event_id")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "mailbox_connections", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "mailbox_connections")
		table.UUID("user_id")
		table.String("provider").Length(16)
		table.String("email").Length(256)
		table.Text("access_token")
		table.Text("refresh_token").Nullable()
		table.TimestampTZ("expires_at").Nullable()
		table.TimestampTZ("mail_synced_until").Nullable()
		table.TimestampTZ("calendar_synced_at").Nullable()
		table.String("status").Length(16).Default("active")
		table.String("last_error").Length(1024).Nullable()
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Foreign("workspace_id", "user_id").References("memberships", "workspace_id", "user_id").CascadeOnDelete().Name("mailbox_connections_user_id_foreign")
	},
		`CREATE UNIQUE INDEX mailbox_connections_live_unique ON mailbox_connections (workspace_id, user_id, provider, lower(email))
        WHERE deleted_at IS NULL`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "messages", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "messages")
		table.String("channel").Length(16)
		table.String("direction").Length(16)
		table.String("provider").Length(16)
		table.String("external_id").Length(512).Nullable()
		table.String("thread_key").Length(512).Nullable()
		table.String("from_address").Length(256).Nullable()
		table.String("from_name").Length(256).Nullable()
		table.Text("to_addresses").Nullable()
		table.Text("cc_addresses").Nullable()
		table.String("subject").Length(1024).Nullable()
		table.Text("body_text").Nullable()
		table.String("snippet").Length(512).Nullable()
		table.String("status").Length(16)
		table.String("error").Length(1024).Nullable()
		table.String("ai_intent").Length(32).Nullable()
		table.String("ai_sentiment").Length(16).Nullable()
		table.String("ai_summary").Length(512).Nullable()
		table.TimestampTZ("sent_at")
		table.UUID("contact_id").Nullable()
		table.UUID("company_id").Nullable()
		table.UUID("deal_id").Nullable()
		table.UUID("partner_id").Nullable()
		table.UUID("mailbox_connection_id").Nullable()
		table.UUID("channel_connection_id").Nullable()
		table.ForeignUUID("user_id").Nullable().Constrained().RestrictOnDelete().Name("messages_user_id_fkey")
		table.String("tracking_token").Length(32).Nullable()
		table.Integer("opens").Default(0)
		table.Integer("clicks").Default(0)
		table.TimestampTZ("opened_at").Nullable()
		table.TimestampTZ("clicked_at").Nullable()
		jsonbObject(table, "messages", "metadata")
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Foreign("workspace_id", "contact_id").References("contacts", "workspace_id", "id").RestrictOnDelete().Name("messages_contact_id_foreign")
		table.Foreign("workspace_id", "company_id").References("companies", "workspace_id", "id").RestrictOnDelete().Name("messages_company_id_foreign")
		table.Foreign("workspace_id", "deal_id").References("deals", "workspace_id", "id").RestrictOnDelete().Name("messages_deal_id_foreign")
		table.Foreign("workspace_id", "partner_id").References("partners", "workspace_id", "id").RestrictOnDelete().Name("messages_partner_id_foreign")
		table.Index("workspace_id", "contact_id", "sent_at").Name("messages_workspace_id_contact_id_index")
		table.Index("workspace_id", "company_id", "sent_at").Name("messages_workspace_id_company_id_index")
		table.Index("workspace_id", "deal_id", "sent_at").Name("messages_workspace_id_deal_id_index")
		table.Index("workspace_id", "partner_id")
		table.Index("workspace_id", "mailbox_connection_id")
		table.Index("workspace_id", "channel_connection_id")
		table.Index("workspace_id", "thread_key")
		table.Index("workspace_id", "user_id")
		table.Index("workspace_id", "sent_at")
	},
		workspaceForeignNullOnDelete("messages", "mailbox_connection_id", "mailbox_connections", "id"),
		workspaceForeignNullOnDelete("messages", "channel_connection_id", "channel_connections", "id"),
		`CREATE UNIQUE INDEX messages_workspace_id_provider_external_id_unique ON messages (workspace_id, provider, external_id)
        WHERE external_id IS NOT NULL`,
		`CREATE UNIQUE INDEX messages_tracking_token_unique ON messages (tracking_token) WHERE tracking_token IS NOT NULL`,
	); err != nil {
		return err
	}

	if err := execStatements(ctx,
		parentsVisible("messages", "deal", "company", "contact", "partner"),
	); err != nil {
		return err
	}

	if err := createTable(ctx, "whatsapp_threads", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "whatsapp_threads")
		table.UUID("channel_connection_id").Nullable()
		table.UUID("contact_id").Nullable()
		table.UUID("deal_id").Nullable()
		table.String("contact_phone").Length(16)
		table.String("contact_name").Length(256).Nullable()
		table.String("status").Length(16).Default("open")
		table.String("ai_state").Length(16).Default("active")
		table.TimestampTZ("ai_paused_until").Nullable()
		table.String("ai_note").Length(512).Nullable()
		table.String("handoff_urgency").Length(16).Nullable()
		table.TimestampTZ("handoff_at").Nullable()
		jsonbObject(table, "whatsapp_threads", "intake")
		table.String("qualification_status").Length(32).Default("new")
		table.Integer("qualification_score").Nullable()
		table.Text("qualification_summary").Nullable()
		table.UUID("assignee_id").Nullable()
		table.TimestampTZ("last_inbound_at").Nullable()
		table.TimestampTZ("last_outbound_at").Nullable()
		table.TimestampTZ("last_message_at").Nullable()
		table.Integer("unread_count").Default(0)
		requiredTimestamps(table)

		workspaceKey(table)
		table.Index("workspace_id", "last_message_at")
		table.Index("workspace_id", "ai_state")
		table.Index("workspace_id", "contact_id")
		table.Index("workspace_id", "deal_id")
		table.Index("workspace_id", "assignee_id")
		table.Index("workspace_id", "channel_connection_id")
	},
		workspaceForeignNullOnDelete("whatsapp_threads", "channel_connection_id", "channel_connections", "id"),
		workspaceForeignNullOnDelete("whatsapp_threads", "contact_id", "contacts", "id"),
		workspaceForeignNullOnDelete("whatsapp_threads", "deal_id", "deals", "id"),
		workspaceForeignNullOnDelete("whatsapp_threads", "assignee_id", "memberships", "user_id"),
		`CREATE UNIQUE INDEX whatsapp_threads_workspace_connection_phone_unique ON whatsapp_threads (workspace_id, coalesce(channel_connection_id, '00000000-0000-0000-0000-000000000000'::uuid), contact_phone)`,
		parentsVisible("whatsapp_threads", "contact", "deal"),
	); err != nil {
		return err
	}

	if err := createTable(ctx, "whatsapp_template_events", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "whatsapp_template_events")
		table.String("business_account_id").Length(64)
		table.String("template_id").Length(64)
		table.String("template_name").Length(128)
		table.String("template_language").Length(16)
		table.String("kind").Length(32)
		table.String("value").Length(64)
		table.String("reason").Length(512).Nullable()
		table.String("event_key").Length(64)
		table.TimestampTZ("reported_at")
		workspaceKey(table)
		table.Unique("workspace_id", "event_key")
		table.Index("workspace_id", "business_account_id", "reported_at")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "whatsapp_thread_reads", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "whatsapp_thread_reads")
		table.UUID("thread_id")
		table.UUID("user_id")
		table.Integer("read_count")
		requiredTimestamps(table)
		workspaceKey(table)
		table.Unique("workspace_id", "thread_id", "user_id")
		table.Foreign("workspace_id", "thread_id").References("whatsapp_threads", "workspace_id", "id").CascadeOnDelete().Name("whatsapp_thread_reads_thread_id_foreign")
		table.Foreign("workspace_id", "user_id").References("memberships", "workspace_id", "user_id").CascadeOnDelete().Name("whatsapp_thread_reads_user_id_foreign")
	},
		`CREATE POLICY whatsapp_thread_reads_viewer ON whatsapp_thread_reads AS RESTRICTIVE
			USING (app_viewer_id() IS NULL OR user_id = app_viewer_id())
			WITH CHECK (app_viewer_id() IS NULL OR user_id = app_viewer_id())`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "whatsapp_campaigns", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "whatsapp_campaigns")
		table.UUID("channel_connection_id").Nullable()
		table.UUID("creator_id").Nullable()
		table.String("sender_phone_id").Length(64)
		table.String("sender_business_id").Length(64)
		table.String("name").Length(128)
		table.String("template_name").Length(128)
		table.String("template_language").Length(16)
		table.Text("template_body")
		table.String("template_fingerprint").Length(64)
		table.Integer("parameter_count").Default(0)
		table.String("status").Length(16).Default("draft")
		table.Integer("revision").Default(0)
		table.Integer("excluded").Default(0)
		requiredTimestamps(table)
		workspaceKey(table)
		table.Index("workspace_id", "created_at")
	},
		workspaceForeignNullOnDelete("whatsapp_campaigns", "channel_connection_id", "channel_connections", "id"),
		`ALTER TABLE whatsapp_campaigns ADD CONSTRAINT whatsapp_campaigns_creator_id_fkey
			FOREIGN KEY (creator_id) REFERENCES users (id) ON DELETE SET NULL`,
	); err != nil {
		return err
	}
	if err := createTable(ctx, "whatsapp_campaign_recipients", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "whatsapp_campaign_recipients")
		table.UUID("campaign_id")
		table.UUID("contact_id")
		table.UUID("message_id").Nullable()
		table.String("phone").Length(16).Nullable()
		table.JSONB("parameters").Default(db.Raw("'[]'::jsonb"))
		table.Check("whatsapp_campaign_recipients_parameters_array", "jsonb_typeof(parameters) = 'array'")
		table.String("status").Length(16).Default("pending")
		table.Integer("attempts").Default(0)
		table.TimestampTZ("replied_at").Nullable()
		requiredTimestamps(table)
		workspaceKey(table)
		table.Foreign("workspace_id", "campaign_id").References("whatsapp_campaigns", "workspace_id", "id").CascadeOnDelete().Name("whatsapp_campaign_recipients_campaign_id_foreign")
		table.Foreign("workspace_id", "contact_id").References("contacts", "workspace_id", "id").CascadeOnDelete().Name("whatsapp_campaign_recipients_contact_id_foreign")
		table.Unique("workspace_id", "campaign_id", "contact_id")
		table.Index("workspace_id", "campaign_id", "status", "id")
		table.Index("workspace_id", "contact_id")
		table.Index("workspace_id", "message_id")
	}, workspaceForeignNullOnDelete("whatsapp_campaign_recipients", "message_id", "messages", "id")); err != nil {
		return err
	}

	if err := createTable(ctx, "sequences", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "sequences")
		table.String("name").Length(128)
		table.Boolean("active").Default(true)
		table.Boolean("stop_on_reply").Default(true)
		table.ForeignUUID("creator_id").References("users").RestrictOnDelete().Name("sequences_creator_id_fkey")
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Index("workspace_id", "creator_id")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "sequence_steps", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "sequence_steps")
		table.UUID("sequence_id")
		table.Integer("position").Default(0)
		table.Integer("wait_days").Default(0)
		table.String("channel").Length(16)
		table.String("subject").Length(256).Nullable()
		table.Text("body")
		table.Boolean("written_by_ai").Default(false)
		requiredTimestamps(table)

		table.Foreign("workspace_id", "sequence_id").References("sequences", "workspace_id", "id").CascadeOnDelete().Name("sequence_steps_sequence_id_foreign")
		table.Check("sequence_steps_wait_days_range", "wait_days BETWEEN 0 AND 365")
		table.Index("workspace_id", "sequence_id", "position").Name("sequence_steps_workspace_id_sequence_id_index")
	}); err != nil {
		return err
	}

	return createTable(ctx, "sequence_enrollments", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "sequence_enrollments")
		table.UUID("sequence_id")
		table.UUID("contact_id")
		table.UUID("deal_id").Nullable()
		table.ForeignUUID("enroller_id").References("users").RestrictOnDelete().Name("sequence_enrollments_enroller_id_fkey")
		table.Integer("step_position").Default(0)
		table.TimestampTZ("next_run_at").Nullable()
		table.String("status").Length(16).Default("active")
		table.String("stopped_reason").Length(256).Nullable()
		table.UUID("workflow_run_id").Nullable()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Foreign("workspace_id", "sequence_id").References("sequences", "workspace_id", "id").RestrictOnDelete().Name("sequence_enrollments_sequence_id_foreign")
		table.Foreign("workspace_id", "contact_id").References("contacts", "workspace_id", "id").RestrictOnDelete().Name("sequence_enrollments_contact_id_foreign")
		table.Foreign("workspace_id", "deal_id").References("deals", "workspace_id", "id").RestrictOnDelete().Name("sequence_enrollments_deal_id_foreign")
		table.Index("workspace_id", "status", "next_run_at").Name("sequence_enrollments_workspace_id_due_index")
		table.Index("workspace_id", "sequence_id")
		table.Index("workspace_id", "contact_id")
		table.Index("workspace_id", "deal_id")
		table.Index("workspace_id", "enroller_id")
	},
		`CREATE UNIQUE INDEX sequence_enrollments_active_unique ON sequence_enrollments (workspace_id, sequence_id, contact_id)
        WHERE status = 'active'`,
	)
}

func createAutomationAndAITables(ctx context.Context) error {
	if err := createTable(ctx, "automations", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "automations")
		table.String("name").Length(128)
		table.String("trigger").Length(64)
		table.Boolean("active").Default(true)
		table.ForeignUUID("creator_id").References("users").RestrictOnDelete().Name("automations_creator_id_fkey")
		table.Integer("run_count").Default(0)
		table.TimestampTZ("last_run_at").Nullable()
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Index("workspace_id", "trigger")
		table.Index("workspace_id", "creator_id")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "automation_conditions", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "automation_conditions")
		table.UUID("automation_id")
		table.String("field").Length(64)
		table.String("operator").Length(16)
		table.String("value").Length(1024).Nullable()
		table.Integer("position").Default(0)
		requiredTimestamps(table)

		table.Foreign("workspace_id", "automation_id").References("automations", "workspace_id", "id").CascadeOnDelete().Name("automation_conditions_automation_id_foreign")
		table.Index("workspace_id", "automation_id")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "automation_actions", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "automation_actions")
		table.UUID("automation_id")
		table.String("kind").Length(32)
		table.Integer("position").Default(0)
		table.Integer("delay_minutes").Default(0)
		table.String("subject").Length(256).Nullable()
		table.Text("body").Nullable()
		table.UUID("assignee_id").Nullable()
		table.UUID("stage_id").Nullable()
		table.UUID("tag_id").Nullable()
		table.UUID("sequence_id").Nullable()
		table.UUID("object_type_id").Nullable()
		table.String("field").Length(64).Nullable()
		table.String("value").Length(1024).Nullable()
		table.Integer("due_in_days").Nullable()
		requiredTimestamps(table)

		table.Foreign("workspace_id", "automation_id").References("automations", "workspace_id", "id").CascadeOnDelete().Name("automation_actions_automation_id_foreign")
		table.Foreign("workspace_id", "stage_id").References("pipeline_stages", "workspace_id", "id").RestrictOnDelete().Name("automation_actions_stage_id_foreign")
		table.Check("automation_actions_delay_minutes_range", "delay_minutes BETWEEN 0 AND 525600")
		table.Index("workspace_id", "automation_id", "position").Name("automation_actions_workspace_id_automation_id_index")
		table.Index("workspace_id", "assignee_id")
		table.Index("workspace_id", "stage_id")
		table.Index("workspace_id", "tag_id")
		table.Index("workspace_id", "sequence_id")
		table.Index("workspace_id", "object_type_id")
	},
		workspaceForeignNullOnDelete("automation_actions", "assignee_id", "memberships", "user_id"),
		workspaceForeignNullOnDelete("automation_actions", "tag_id", "tags", "id"),
		workspaceForeignNullOnDelete("automation_actions", "sequence_id", "sequences", "id"),
		workspaceForeignNullOnDelete("automation_actions", "object_type_id", "object_types", "id"),
	); err != nil {
		return err
	}

	if err := createTable(ctx, "automation_runs", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "automation_runs")
		table.UUID("automation_id")
		table.UUID("record_event_id").Nullable()
		table.String("entity").Length(32)
		table.UUID("record_id")
		table.String("status").Length(16)
		table.String("detail").Length(1024).Nullable()
		table.TimestampTZ("ran_at")

		table.Foreign("workspace_id", "automation_id").References("automations", "workspace_id", "id").RestrictOnDelete().Name("automation_runs_automation_id_foreign")
		table.Foreign("workspace_id", "record_event_id").References("record_events", "workspace_id", "id").RestrictOnDelete().Name("automation_runs_record_event_id_foreign")
		table.Index("workspace_id", "automation_id", "ran_at").Name("automation_runs_workspace_id_automation_id_index")
		table.Index("workspace_id", "record_event_id")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "ai_insights", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "ai_insights")
		recordParents(table, "ai_insights", true)
		table.String("kind").Length(32)
		table.Text("content")
		table.String("model").Length(64)
		table.ForeignUUID("requester_id").Nullable().References("users").RestrictOnDelete().Name("ai_insights_requester_id_fkey")
		requiredTimestamps(table)

		table.Index("workspace_id", "requester_id")
	},
		`CREATE UNIQUE INDEX ai_insights_record_kind_unique ON ai_insights
        (workspace_id, kind, coalesce(deal_id, company_id, contact_id, partner_id, object_id))`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "agents", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "agents")
		table.String("kind").Length(16)
		table.String("name").Length(128)
		table.Text("instructions").Default("")
		table.UUID("owner_id").Nullable()
		table.String("cadence").Length(16)
		table.SmallInteger("run_hour").Default(7)
		table.SmallInteger("run_weekday").Nullable()
		table.Boolean("applies_changes").Default(false)
		table.String("change_mode").Length(8).Nullable()
		table.String("message_mode").Length(8).Nullable()
		table.String("event_trigger").Length(32).Nullable()
		jsonbObject(table, "agents", "config")
		table.Boolean("enabled").Default(false)
		table.BigInteger("budget_minor").Nullable()
		table.String("currency").Length(3).Default("USD")
		table.TimestampTZ("next_run_at").Nullable()
		table.TimestampTZ("last_run_at").Nullable()
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Index("workspace_id", "owner_id")
	},
		workspaceForeignNullOnDelete("agents", "owner_id", "memberships", "user_id"),
		`CREATE UNIQUE INDEX agents_workspace_id_kind_unique ON agents (workspace_id, kind) WHERE kind NOT IN ('custom', 'whatsapp') AND deleted_at IS NULL`,
		`CREATE INDEX agents_workspace_id_event_trigger_index ON agents (workspace_id, event_trigger) WHERE enabled AND deleted_at IS NULL AND event_trigger IS NOT NULL`,
		`CREATE INDEX agents_due_index ON agents (workspace_id, next_run_at) WHERE enabled AND deleted_at IS NULL`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "agent_runs", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "agent_runs")
		table.UUID("agent_id")
		table.ForeignUUID("user_id").Nullable().Constrained().RestrictOnDelete().Name("agent_runs_user_id_fkey")
		table.String("status").Length(16)
		table.Text("summary").Nullable()
		table.String("error").Length(1024).Nullable()
		table.Integer("proposed").Default(0)
		table.Integer("applied").Default(0)
		jsonbObject(table, "agent_runs", "metadata")
		table.TimestampTZ("started_at")
		table.TimestampTZ("finished_at")

		workspaceKey(table)
		table.Foreign("workspace_id", "agent_id").References("agents", "workspace_id", "id").Name("agent_runs_agent_id_foreign")
		table.Index("workspace_id", "agent_id", "started_at")
		table.Index("workspace_id", "user_id")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "ai_usage", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "ai_usage")
		table.ForeignUUID("user_id").Nullable().Constrained().RestrictOnDelete().Name("ai_usage_user_id_fkey")
		table.UUID("agent_id").Nullable()
		table.String("feature").Length(32)
		table.String("model").Length(64)
		table.Integer("input_tokens")
		table.Integer("output_tokens")
		table.Decimal("cost_usd", 24, 12).Nullable()
		table.TimestampTZ("created_at")

		table.Foreign("workspace_id", "agent_id").References("agents", "workspace_id", "id").Name("ai_usage_agent_id_foreign")
		table.Index("workspace_id", "created_at")
		table.Index("workspace_id", "user_id")
		table.Index("workspace_id", "agent_id", "created_at")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "knowledge_sources", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "knowledge_sources")
		table.String("title").Length(256)
		table.String("kind").Length(16)
		table.String("url").Length(2048).Nullable()
		table.String("status").Length(16).Default("pending")
		table.String("error").Length(1024).Nullable()
		table.Integer("chunks").Default(0)
		table.Integer("refresh_days").Default(0)
		table.TimestampTZ("next_refresh_at").Nullable()
		table.TimestampTZ("last_read_at").Nullable()
		table.String("content_hash").Length(64).Nullable()
		jsonbObject(table, "knowledge_sources", "metadata")
		table.ForeignUUID("creator_id").References("users").RestrictOnDelete().Name("knowledge_sources_creator_id_fkey")
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Index("workspace_id", "creator_id")
	},
		`CREATE INDEX knowledge_sources_workspace_id_next_refresh_at_index ON knowledge_sources (workspace_id, next_refresh_at) WHERE deleted_at IS NULL AND refresh_days > 0`,
	); err != nil {
		return err
	}

	return createTable(ctx, "knowledge_chunks", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "knowledge_chunks")
		table.UUID("source_id")
		table.Integer("position")
		table.Text("content")
		table.TimestampTZ("created_at")

		workspaceKey(table)
		table.Foreign("workspace_id", "source_id").References("knowledge_sources", "workspace_id", "id").CascadeOnDelete().Name("knowledge_chunks_source_id_foreign")
		table.Index("workspace_id", "source_id", "position").Name("knowledge_chunks_workspace_id_source_id_index")
	})
}

func createFormAndCommunicationTables(ctx context.Context) error {
	if err := createTable(ctx, "message_templates", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "message_templates")
		table.String("name").Length(128)
		table.String("channel").Length(16)
		table.String("subject").Length(256).Nullable()
		table.Text("body")
		table.ForeignUUID("creator_id").References("users").RestrictOnDelete().Name("message_templates_creator_id_fkey")
		table.Boolean("shared").Default(true)
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Index("workspace_id", "creator_id")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "forms", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "forms")
		table.String("name").Length(128)
		table.String("token").Length(32).Unique()
		table.String("title").Length(128)
		table.String("intro").Length(1024).Nullable()
		table.String("thanks").Length(512).Nullable()
		table.String("submit_label").Length(64).Nullable()
		table.String("consent_text").Length(512).Nullable()
		table.Boolean("creates_deal").Default(false)
		table.UUID("pipeline_stage_id").Nullable()
		table.String("assignment").Length(16).Default("fixed")
		table.UUID("owner_id").Nullable()
		table.UUID("team_id").Nullable()
		table.UUID("last_assignee_id").Nullable()
		table.Boolean("active").Default(true)
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Index("workspace_id", "pipeline_stage_id")
		table.Index("workspace_id", "owner_id")
		table.Index("workspace_id", "team_id")
		table.Index("workspace_id", "last_assignee_id")
	},
		workspaceForeignNullOnDelete("forms", "pipeline_stage_id", "pipeline_stages", "id"),
		workspaceForeignNullOnDelete("forms", "owner_id", "memberships", "user_id"),
		workspaceForeignNullOnDelete("forms", "team_id", "teams", "id"),
		workspaceForeignNullOnDelete("forms", "last_assignee_id", "memberships", "user_id"),
		`CREATE POLICY forms_by_token ON forms FOR SELECT USING (token = app_token_hash())`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "form_fields", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "form_fields")
		table.UUID("form_id")
		table.Integer("position").Default(0)
		table.String("kind").Length(16)
		table.UUID("custom_field_id").Nullable()
		table.String("label").Length(128)
		table.String("placeholder").Length(256).Nullable()
		table.Boolean("required").Default(false)
		requiredTimestamps(table)

		workspaceKey(table)
		table.Foreign("workspace_id", "form_id").References("forms", "workspace_id", "id").CascadeOnDelete().Name("form_fields_form_id_foreign")
		table.Foreign("workspace_id", "custom_field_id").References("custom_fields", "workspace_id", "id").CascadeOnDelete().Name("form_fields_custom_field_id_foreign")
	},
		`CREATE UNIQUE INDEX form_fields_form_id_kind_unique ON form_fields (workspace_id, form_id, kind) WHERE kind <> 'custom'`,
		`CREATE UNIQUE INDEX form_fields_form_id_custom_field_id_unique ON form_fields (workspace_id, form_id, custom_field_id) WHERE custom_field_id IS NOT NULL`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "form_submissions", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "form_submissions")
		table.UUID("form_id")
		table.UUID("contact_id").Nullable()
		table.UUID("deal_id").Nullable()
		jsonbObject(table, "form_submissions", "payload")
		table.TimestampTZ("created_at")

		table.Foreign("workspace_id", "form_id").References("forms", "workspace_id", "id").CascadeOnDelete().Name("form_submissions_form_id_foreign")
		table.Index("workspace_id", "form_id", "created_at").Name("form_submissions_workspace_id_form_id_index")
		table.Index("workspace_id", "contact_id")
		table.Index("workspace_id", "deal_id")
	},
		workspaceForeignNullOnDelete("form_submissions", "contact_id", "contacts", "id"),
		workspaceForeignNullOnDelete("form_submissions", "deal_id", "deals", "id"),
	); err != nil {
		return err
	}

	if err := createTable(ctx, "reports", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "reports")
		table.String("name").Length(128)
		table.JSONB("spec")
		table.ForeignUUID("creator_id").References("users").RestrictOnDelete().Name("reports_creator_id_fkey")
		table.Boolean("shared").Default(false)
		table.Boolean("pinned").Default(false)
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Check("reports_spec_object", "jsonb_typeof(spec) = 'object'")
		table.Index("workspace_id", "creator_id")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "agent_actions", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "agent_actions")
		table.ForeignUUID("requester_id").References("users").RestrictOnDelete().Name("agent_actions_requester_id_fkey")
		table.UUID("agent_id").Nullable()
		table.String("tool").Length(64)
		table.JSONB("arguments")
		table.String("summary").Length(512)
		table.String("status").Length(16)
		table.String("model").Length(64).Nullable()
		table.String("entity").Length(32).Nullable()
		table.UUID("record_id").Nullable()
		table.Text("previous_value").Nullable()
		table.Text("applied_value").Nullable()
		table.UUID("enrollment_id").Nullable()
		table.Integer("step_position").Nullable()
		table.UUID("step_id").Nullable()
		table.String("error").Length(1024).Nullable()
		table.ForeignUUID("decider_id").Nullable().References("users").RestrictOnDelete().Name("agent_actions_decider_id_fkey")
		table.TimestampTZ("decided_at").Nullable()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Check("agent_actions_arguments_object", "jsonb_typeof(arguments) = 'object'")
		table.Foreign("workspace_id", "agent_id").References("agents", "workspace_id", "id").Name("agent_actions_agent_id_foreign")
		table.Foreign("workspace_id", "enrollment_id").References("sequence_enrollments", "workspace_id", "id").RestrictOnDelete().Name("agent_actions_enrollment_id_foreign")
		table.Index("workspace_id", "agent_id")
		table.Index("workspace_id", "requester_id", "status")
		table.Index("workspace_id", "tool", "created_at")
		table.Index("workspace_id", "decider_id")
	},
		`CREATE INDEX agent_actions_workspace_id_enrollment_id_index ON agent_actions (workspace_id, enrollment_id) WHERE enrollment_id IS NOT NULL`,
		`CREATE INDEX agent_actions_workspace_id_record_index ON agent_actions (workspace_id, entity, record_id) WHERE entity IS NOT NULL AND record_id IS NOT NULL`,
	); err != nil {
		return err
	}

	if err := execStatements(ctx,
		`CREATE FUNCTION dismiss_enrollment_proposals() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            UPDATE agent_actions SET status = 'dismissed', decided_at = NEW.updated_at, updated_at = NEW.updated_at
            WHERE workspace_id = NEW.workspace_id AND enrollment_id = NEW.id AND status = 'proposed';
            RETURN NEW;
        END
    $$`,
		`CREATE TRIGGER sequence_enrollments_dismiss_proposals AFTER UPDATE OF status ON sequence_enrollments
        FOR EACH ROW WHEN (OLD.status = 'active' AND NEW.status <> 'active') EXECUTE FUNCTION dismiss_enrollment_proposals()`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "ai_reservations", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "ai_reservations")
		table.UUID("agent_id").Nullable()
		table.String("model").Length(64)
		table.Integer("input_tokens")
		table.Integer("output_tokens")
		table.Decimal("cost_usd", 24, 12)
		table.TimestampTZ("expires_at")
		table.TimestampTZ("created_at")

		workspaceKey(table)
		table.Foreign("workspace_id", "agent_id").References("agents", "workspace_id", "id").Name("ai_reservations_agent_id_foreign")
		table.Index("workspace_id", "expires_at")
	}); err != nil {
		return err
	}

	if err := createTable(ctx, "booking_connections", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "booking_connections")
		table.UUID("user_id")
		table.String("provider").Length(16)
		table.String("base_url").Length(256)
		table.Text("api_key")
		table.String("username").Length(128).Nullable()
		table.String("webhook_id").Length(64).Nullable()
		table.Text("webhook_secret")
		table.String("status").Length(16).Default("active")
		table.String("last_error").Length(1024).Nullable()
		table.TimestampTZ("last_booking_at").Nullable()
		table.SoftDeletesTZ()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Foreign("workspace_id", "user_id").References("memberships", "workspace_id", "user_id").CascadeOnDelete().Name("booking_connections_user_id_foreign")
	},
		`CREATE UNIQUE INDEX booking_connections_workspace_id_user_id_provider_live_unique
        ON booking_connections (workspace_id, user_id, provider) WHERE deleted_at IS NULL`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "call_settings", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "call_settings")
		table.UUID("assignee_id").Nullable()
		table.Boolean("callback_tasks").Default(true)
		table.Integer("callback_minutes").Default(15)
		table.String("missed_template").Length(128).Nullable()
		table.String("answered_template").Length(128).Nullable()
		table.String("template_language").Length(16).Default("en")
		table.SmallInteger("start_hour").Default(8)
		table.SmallInteger("end_hour").Default(20)
		requiredTimestamps(table)

		workspaceKey(table)
		table.Unique("workspace_id")
		table.Check("call_settings_hours_range", "start_hour BETWEEN 0 AND 23 AND end_hour BETWEEN 1 AND 24 AND start_hour < end_hour")
		table.Check("call_settings_callback_minutes_range", "callback_minutes BETWEEN 0 AND 10080")
		table.Index("workspace_id", "assignee_id")
	},
		workspaceForeignNullOnDelete("call_settings", "assignee_id", "memberships", "user_id"),
	); err != nil {
		return err
	}

	if err := schema.EnsureVectorExtension(ctx); err != nil {
		return err
	}

	if err := createTable(ctx, "embeddings", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "embeddings")
		table.String("entity").Length(16)
		table.UUID("record_id")
		table.String("model").Length(64)
		table.String("content_hash").Length(64)
		table.Vector("embedding", 3072)
		requiredTimestamps(table)

		workspaceKey(table)
		table.Unique("workspace_id", "entity", "record_id")
	},
		`ALTER TABLE embeddings ALTER COLUMN embedding TYPE halfvec(3072) USING embedding::halfvec(3072)`,
	); err != nil {
		return err
	}

	if err := createTable(ctx, "notifications", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "notifications")
		table.ForeignUUID("user_id").Constrained().RestrictOnDelete().Name("notifications_user_id_fkey")
		table.String("kind").Length(32)
		table.String("title").Length(256)
		table.String("body").Length(512).Nullable()
		table.String("url").Length(512)
		table.TimestampTZ("read_at").Nullable()
		requiredTimestamps(table)

		workspaceKey(table)
		table.Index("workspace_id", "user_id", "created_at")
	},
		`CREATE INDEX notifications_workspace_id_user_id_unread_index ON notifications (workspace_id, user_id) WHERE read_at IS NULL`,
	); err != nil {
		return err
	}

	return createTable(ctx, "notification_preferences", func(table *schema.Blueprint) {
		uuidID(table)
		workspaceID(table, "notification_preferences")
		table.ForeignUUID("user_id").Constrained().CascadeOnDelete().Name("notification_preferences_user_id_fkey")
		table.String("kind").Length(32)
		table.Boolean("in_app")
		table.Boolean("email")
		table.Boolean("sms").Default(false)
		table.Boolean("whatsapp").Default(false)
		table.Boolean("telegram").Default(false)
		requiredTimestamps(table)

		workspaceKey(table)
		table.Unique("workspace_id", "user_id", "kind")
	})
}

var recordParentTables = []struct{ column, table string }{
	{"deal_id", "deals"},
	{"company_id", "companies"},
	{"contact_id", "contacts"},
	{"partner_id", "partners"},
	{"object_id", "objects"},
}

func recordParents(table *schema.Blueprint, name string, cascade bool) {
	for _, parent := range recordParentTables {
		table.ForeignUUID(parent.column).Nullable()
		key := table.Foreign("workspace_id", parent.column).
			References(parent.table, "workspace_id", "id").
			Name(name + "_" + parent.column + "_foreign")
		if cascade {
			key.CascadeOnDelete()
		} else {
			key.RestrictOnDelete()
		}
		table.Index("workspace_id", parent.column)
	}
	table.Check(name+"_one_record", "num_nonnulls(deal_id, company_id, contact_id, partner_id, object_id) = 1")
}

func parentTable(parent string) string {
	if parent == "company" {
		return "companies"
	}

	return parent + "s"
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
