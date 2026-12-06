use laravel::db;
use laravel::db::AnyTransaction;

use crate::schema::{self, TableExt, rls};

pub async fn migrate(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    create_events_and_custom_field_tables(tx).await?;
    create_messaging_and_sequence_tables(tx).await?;
    create_automation_and_ai_tables(tx).await?;
    create_forms_booking_and_notification_tables(tx).await?;

    rls::protect_many(
        tx,
        &[
            "record_events",
            "record_event_changes",
            "custom_fields",
            "custom_field_options",
            "custom_field_values",
            "tags",
            "taggings",
            "saved_views",
            "attachments",
            "webhook_deliveries",
            "messages",
            "sequences",
            "sequence_steps",
            "sequence_enrollments",
            "automations",
            "automation_conditions",
            "automation_actions",
            "automation_runs",
            "automation_action_receipts",
            "ai_insights",
            "agents",
            "agent_runs",
            "ai_usage",
            "knowledge_sources",
            "knowledge_chunks",
            "message_templates",
            "forms",
            "form_fields",
            "form_submissions",
            "reports",
            "agent_actions",
            "ai_reservations",
            "booking_connections",
            "booking_activity_references",
            "call_settings",
            "embeddings",
            "notifications",
            "notification_preferences",
        ],
    )
    .await
}

async fn create_events_and_custom_field_tables(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    tx.schema()
        .create("record_events", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("entity").length(32);
            table.uuid("record_id");
            table.string("type").length(64);
            table.foreign_uuid("actor_id").nullable().references("users").restrict_on_delete();
            table.string("source").length(16);
            table.timestamp("occurred_at");

            table.workspace_key();
            table
                .index(["workspace_id", "entity", "record_id", "occurred_at"])
                .name("record_events_workspace_id_entity_record_id_index");
            table.index(["workspace_id", "occurred_at"]);
            table.index(["workspace_id", "actor_id"]);
        })
        .await?;

    tx.schema()
        .create("record_event_changes", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("record_event_id");
            table.string("field").length(64);
            table.text("before_value").nullable();
            table.text("after_value").nullable();

            table
                .foreign(["workspace_id", "record_event_id"])
                .references("record_events", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("record_event_changes_record_event_id_foreign");
            table.index(["workspace_id", "record_event_id"]);
        })
        .await?;

    tx.schema()
        .create("custom_fields", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("entity").length(16);
            table.uuid("object_type_id").nullable();
            table.string("key").length(64);
            table.string("label").length(128);
            table.string("kind").length(16);
            table.integer("position").default(0);
            table.timestamp("archived_at").nullable();
            table.required_timestamps();

            table.workspace_key();
            table
                .foreign(["workspace_id", "object_type_id"])
                .references("object_types", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("custom_fields_object_type_id_foreign");
            table.index(["workspace_id", "object_type_id"]);
        })
        .await?;
    schema::exec(
        tx,
        "CREATE UNIQUE INDEX custom_fields_workspace_id_entity_key_unique \
         ON custom_fields (workspace_id, entity, object_type_id, key) NULLS NOT DISTINCT",
    )
    .await?;

    tx.schema()
        .create("custom_field_options", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("custom_field_id");
            table.string("label").length(128);
            table.integer("position").default(0);
            table.timestamp("archived_at").nullable();
            table.required_timestamps();

            table.workspace_key();
            table.unique(["workspace_id", "custom_field_id", "id"]);
            table
                .foreign(["workspace_id", "custom_field_id"])
                .references("custom_fields", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("custom_field_options_custom_field_id_foreign");
            table
                .index(["workspace_id", "custom_field_id", "position"])
                .name("custom_field_options_workspace_id_custom_field_id_index");
        })
        .await?;

    tx.schema()
        .create("custom_field_values", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("custom_field_id");
            table.uuid("deal_id").nullable();
            table.uuid("company_id").nullable();
            table.uuid("contact_id").nullable();
            table.uuid("partner_id").nullable();
            table.uuid("object_id").nullable();
            table.text("text_value").nullable();
            table.decimal("number_value", 24, 6).nullable();
            table.big_integer("minor_value").nullable();
            table.date("date_value").nullable();
            table.boolean("boolean_value").nullable();
            table.uuid("option_id").nullable();
            table.required_timestamps();

            table
                .foreign(["workspace_id", "custom_field_id"])
                .references("custom_fields", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("custom_field_values_custom_field_id_foreign");
            table
                .foreign(["workspace_id", "custom_field_id", "option_id"])
                .references("custom_field_options", ["workspace_id", "custom_field_id", "id"])
                .restrict_on_delete()
                .name("custom_field_values_option_id_foreign");
            table
                .foreign(["workspace_id", "deal_id"])
                .references("deals", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("custom_field_values_deal_id_foreign");
            table
                .foreign(["workspace_id", "company_id"])
                .references("companies", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("custom_field_values_company_id_foreign");
            table
                .foreign(["workspace_id", "contact_id"])
                .references("contacts", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("custom_field_values_contact_id_foreign");
            table
                .foreign(["workspace_id", "partner_id"])
                .references("partners", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("custom_field_values_partner_id_foreign");
            table
                .foreign(["workspace_id", "object_id"])
                .references("objects", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("custom_field_values_object_id_foreign");

            table.index(["workspace_id", "option_id"]);
            table.index(["workspace_id", "deal_id"]);
            table.index(["workspace_id", "company_id"]);
            table.index(["workspace_id", "contact_id"]);
            table.index(["workspace_id", "partner_id"]);
            table.index(["workspace_id", "object_id"]);
        })
        .await?;
    schema::check(
        tx,
        "custom_field_values",
        "custom_field_values_one_record",
        "num_nonnulls(deal_id, company_id, contact_id, partner_id, object_id) = 1",
    )
    .await?;
    schema::exec(
        tx,
        "CREATE UNIQUE INDEX custom_field_values_record_unique ON custom_field_values \
         (workspace_id, custom_field_id, coalesce(deal_id, company_id, contact_id, partner_id), option_id) NULLS NOT DISTINCT",
    )
    .await?;

    tx.schema()
        .create("tags", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("name").length(64);
            table.string("color").length(16).default("slate");
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
        })
        .await?;
    schema::unique_index(
        tx,
        "tags_workspace_id_name_live_unique",
        "tags",
        "workspace_id, lower(name)",
        Some("deleted_at IS NULL"),
    )
    .await?;

    tx.schema()
        .create("taggings", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("tag_id");
            table.uuid("deal_id").nullable();
            table.uuid("company_id").nullable();
            table.uuid("contact_id").nullable();
            table.uuid("partner_id").nullable();
            table.uuid("object_id").nullable();
            table.required_timestamps();

            table
                .foreign(["workspace_id", "tag_id"])
                .references("tags", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("taggings_tag_id_foreign");
            table
                .foreign(["workspace_id", "deal_id"])
                .references("deals", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("taggings_deal_id_foreign");
            table
                .foreign(["workspace_id", "company_id"])
                .references("companies", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("taggings_company_id_foreign");
            table
                .foreign(["workspace_id", "contact_id"])
                .references("contacts", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("taggings_contact_id_foreign");
            table
                .foreign(["workspace_id", "partner_id"])
                .references("partners", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("taggings_partner_id_foreign");
            table
                .foreign(["workspace_id", "object_id"])
                .references("objects", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("taggings_object_id_foreign");

            table.index(["workspace_id", "deal_id"]);
            table.index(["workspace_id", "company_id"]);
            table.index(["workspace_id", "contact_id"]);
            table.index(["workspace_id", "partner_id"]);
            table.index(["workspace_id", "object_id"]);
        })
        .await?;
    schema::check(
        tx,
        "taggings",
        "taggings_one_record",
        "num_nonnulls(deal_id, company_id, contact_id, partner_id, object_id) = 1",
    )
    .await?;
    schema::unique_index(
        tx,
        "taggings_record_unique",
        "taggings",
        "workspace_id, tag_id, coalesce(deal_id, company_id, contact_id, partner_id)",
        None,
    )
    .await?;

    tx.schema()
        .create("saved_views", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("owner_id");
            table.string("entity").length(16);
            table.string("name").length(64);
            table.string("query").length(2048);
            table.boolean("shared").default(false);
            table.required_timestamps();

            table
                .foreign(["workspace_id", "owner_id"])
                .references("memberships", ["workspace_id", "user_id"])
                .cascade_on_delete()
                .name("saved_views_owner_id_foreign");

            table.index(["workspace_id", "entity"]);
            table.index(["workspace_id", "owner_id"]);
        })
        .await?;

    tx.schema()
        .create("attachments", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("deal_id").nullable();
            table.uuid("company_id").nullable();
            table.uuid("contact_id").nullable();
            table.uuid("partner_id").nullable();
            table.uuid("object_id").nullable();
            table.string("file_name").length(256);
            table.string("content_type").length(128);
            table.big_integer("size_bytes");
            table.string("path").length(512);
            table.foreign_uuid("uploader_id").references("users").restrict_on_delete();
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table
                .foreign(["workspace_id", "deal_id"])
                .references("deals", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("attachments_deal_id_foreign");
            table
                .foreign(["workspace_id", "company_id"])
                .references("companies", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("attachments_company_id_foreign");
            table
                .foreign(["workspace_id", "contact_id"])
                .references("contacts", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("attachments_contact_id_foreign");
            table
                .foreign(["workspace_id", "partner_id"])
                .references("partners", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("attachments_partner_id_foreign");
            table
                .foreign(["workspace_id", "object_id"])
                .references("objects", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("attachments_object_id_foreign");

            table.index(["workspace_id", "uploader_id"]);
            table.index(["workspace_id", "deal_id"]);
            table.index(["workspace_id", "company_id"]);
            table.index(["workspace_id", "contact_id"]);
            table.index(["workspace_id", "partner_id"]);
            table.index(["workspace_id", "object_id"]);
        })
        .await?;
    schema::check(tx, "attachments", "attachments_size_bytes_positive", "size_bytes >= 0").await?;
    schema::check(
        tx,
        "attachments",
        "attachments_one_record",
        "num_nonnulls(deal_id, company_id, contact_id, partner_id, object_id) = 1",
    )
    .await?;
    rls::policy(
        tx,
        "attachments",
        "attachments_visible",
        "AS RESTRICTIVE FOR SELECT USING (app_viewer_scope() = 'everyone' \
         OR ((deal_id IS NULL OR EXISTS (SELECT 1 FROM deals p \
             WHERE p.workspace_id = attachments.workspace_id AND p.id = attachments.deal_id)) \
         AND (company_id IS NULL OR EXISTS (SELECT 1 FROM companies p \
             WHERE p.workspace_id = attachments.workspace_id AND p.id = attachments.company_id)) \
         AND (contact_id IS NULL OR EXISTS (SELECT 1 FROM contacts p \
             WHERE p.workspace_id = attachments.workspace_id AND p.id = attachments.contact_id)) \
         AND (partner_id IS NULL OR EXISTS (SELECT 1 FROM partners p \
             WHERE p.workspace_id = attachments.workspace_id AND p.id = attachments.partner_id)) \
         AND (object_id IS NULL OR EXISTS (SELECT 1 FROM objects p \
             WHERE p.workspace_id = attachments.workspace_id AND p.id = attachments.object_id))))",
    )
    .await?;

    tx.schema()
        .create("webhook_deliveries", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("webhook_endpoint_id");
            table.uuid("record_event_id");
            table.string("event_type").length(64);
            table.text("payload");
            table.string("status").length(16).default("pending");
            table.integer("attempts").default(0);
            table.integer("response_status").nullable();
            table.string("last_error").length(1024).nullable();
            table.timestamp("delivered_at").nullable();
            table.timestamp("failed_at").nullable();
            table.required_timestamps();

            table
                .foreign(["workspace_id", "webhook_endpoint_id"])
                .references("webhook_endpoints", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("webhook_deliveries_webhook_endpoint_id_foreign");
            table
                .foreign(["workspace_id", "record_event_id"])
                .references("record_events", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("webhook_deliveries_record_event_id_foreign");

            table
                .index(["workspace_id", "webhook_endpoint_id", "created_at"])
                .name("webhook_deliveries_workspace_id_webhook_endpoint_id_index");
            table.index(["workspace_id", "record_event_id"]);
        })
        .await?;

    Ok(())
}

async fn create_messaging_and_sequence_tables(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    tx.schema()
        .create("messages", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("channel").length(16);
            table.string("direction").length(16);
            table.string("provider").length(16);
            table.string("external_id").length(512).nullable();
            table.string("thread_key").length(512).nullable();
            table.string("from_address").length(256).nullable();
            table.string("from_name").length(256).nullable();
            table.text("to_addresses").nullable();
            table.text("cc_addresses").nullable();
            table.string("subject").length(1024).nullable();
            table.text("body_text").nullable();
            table.string("snippet").length(512).nullable();
            table.string("status").length(16);
            table.string("error").length(1024).nullable();
            table.string("ai_intent").length(32).nullable();
            table.string("ai_sentiment").length(16).nullable();
            table.string("ai_summary").length(512).nullable();
            table.timestamp("sent_at");
            table.uuid("contact_id").nullable();
            table.uuid("company_id").nullable();
            table.uuid("deal_id").nullable();
            table.uuid("partner_id").nullable();
            table.uuid("mailbox_connection_id").nullable();
            table.foreign_uuid("user_id").nullable().references("users").restrict_on_delete();
            table.string("tracking_token").length(32).nullable();
            table.integer("opens").default(0);
            table.integer("clicks").default(0);
            table.timestamp("opened_at").nullable();
            table.timestamp("clicked_at").nullable();
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table
                .foreign(["workspace_id", "contact_id"])
                .references("contacts", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("messages_contact_id_foreign");
            table
                .foreign(["workspace_id", "company_id"])
                .references("companies", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("messages_company_id_foreign");
            table
                .foreign(["workspace_id", "deal_id"])
                .references("deals", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("messages_deal_id_foreign");
            table
                .foreign(["workspace_id", "partner_id"])
                .references("partners", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("messages_partner_id_foreign");

            table
                .index(["workspace_id", "contact_id", "sent_at"])
                .name("messages_workspace_id_contact_id_index");
            table
                .index(["workspace_id", "company_id", "sent_at"])
                .name("messages_workspace_id_company_id_index");
            table
                .index(["workspace_id", "deal_id", "sent_at"])
                .name("messages_workspace_id_deal_id_index");
            table.index(["workspace_id", "partner_id"]);
            table.index(["workspace_id", "mailbox_connection_id"]);
            table.index(["workspace_id", "user_id"]);
            table.index(["workspace_id", "sent_at"]);
        })
        .await?;
    schema::foreign_set_null(tx, "messages", "mailbox_connection_id", "mailbox_connections", "id").await?;
    schema::unique_index(
        tx,
        "messages_workspace_id_provider_external_id_unique",
        "messages",
        "workspace_id, provider, external_id",
        Some("external_id IS NOT NULL"),
    )
    .await?;
    schema::unique_index(
        tx,
        "messages_tracking_token_unique",
        "messages",
        "tracking_token",
        Some("tracking_token IS NOT NULL"),
    )
    .await?;
    rls::policy(
        tx,
        "messages",
        "messages_visible",
        "AS RESTRICTIVE FOR SELECT USING (app_viewer_scope() = 'everyone' \
         OR ((deal_id IS NULL OR EXISTS (SELECT 1 FROM deals p \
             WHERE p.workspace_id = messages.workspace_id AND p.id = messages.deal_id)) \
         AND (company_id IS NULL OR EXISTS (SELECT 1 FROM companies p \
             WHERE p.workspace_id = messages.workspace_id AND p.id = messages.company_id)) \
         AND (contact_id IS NULL OR EXISTS (SELECT 1 FROM contacts p \
             WHERE p.workspace_id = messages.workspace_id AND p.id = messages.contact_id)) \
         AND (partner_id IS NULL OR EXISTS (SELECT 1 FROM partners p \
             WHERE p.workspace_id = messages.workspace_id AND p.id = messages.partner_id))))",
    )
    .await?;

    tx.schema()
        .create("sequences", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("name").length(128);
            table.boolean("active").default(true);
            table.boolean("stop_on_reply").default(true);
            table.foreign_uuid("creator_id").references("users").restrict_on_delete();
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table.index(["workspace_id", "creator_id"]);
        })
        .await?;

    tx.schema()
        .create("sequence_steps", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("sequence_id");
            table.integer("position").default(0);
            table.integer("wait_days").default(0);
            table.string("channel").length(16);
            table.string("subject").length(256).nullable();
            table.text("body");
            table.boolean("written_by_ai").default(false);
            table.required_timestamps();

            table
                .foreign(["workspace_id", "sequence_id"])
                .references("sequences", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("sequence_steps_sequence_id_foreign");
            table
                .index(["workspace_id", "sequence_id", "position"])
                .name("sequence_steps_workspace_id_sequence_id_index");
        })
        .await?;
    schema::check(tx, "sequence_steps", "sequence_steps_wait_days_range", "wait_days BETWEEN 0 AND 365").await?;

    tx.schema()
        .create("sequence_enrollments", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("sequence_id");
            table.uuid("contact_id");
            table.uuid("deal_id").nullable();
            table.foreign_uuid("enroller_id").references("users").restrict_on_delete();
            table.integer("step_position").default(0);
            table.timestamp("next_run_at").nullable();
            table.string("status").length(16).default("active");
            table.string("stopped_reason").length(256).nullable();
            table.required_timestamps();

            table.workspace_key();
            table
                .foreign(["workspace_id", "sequence_id"])
                .references("sequences", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("sequence_enrollments_sequence_id_foreign");
            table
                .foreign(["workspace_id", "contact_id"])
                .references("contacts", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("sequence_enrollments_contact_id_foreign");
            table
                .foreign(["workspace_id", "deal_id"])
                .references("deals", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("sequence_enrollments_deal_id_foreign");

            table
                .index(["workspace_id", "status", "next_run_at"])
                .name("sequence_enrollments_workspace_id_due_index");
            table.index(["workspace_id", "sequence_id"]);
            table.index(["workspace_id", "contact_id"]);
            table.index(["workspace_id", "deal_id"]);
            table.index(["workspace_id", "enroller_id"]);
        })
        .await?;
    schema::unique_index(
        tx,
        "sequence_enrollments_active_unique",
        "sequence_enrollments",
        "workspace_id, sequence_id, contact_id",
        Some("status = 'active'"),
    )
    .await?;

    Ok(())
}

async fn create_automation_and_ai_tables(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    tx.schema()
        .create("automations", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("name").length(128);
            table.string("trigger").length(64);
            table.boolean("active").default(true);
            table.foreign_uuid("creator_id").references("users").restrict_on_delete();
            table.integer("run_count").default(0);
            table.timestamp("last_run_at").nullable();
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table.index(["workspace_id", "trigger"]);
            table.index(["workspace_id", "creator_id"]);
        })
        .await?;

    tx.schema()
        .create("automation_conditions", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("automation_id");
            table.string("field").length(64);
            table.string("operator").length(16);
            table.string("value").length(1024).nullable();
            table.integer("position").default(0);
            table.required_timestamps();

            table
                .foreign(["workspace_id", "automation_id"])
                .references("automations", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("automation_conditions_automation_id_foreign");
            table.index(["workspace_id", "automation_id"]);
        })
        .await?;

    tx.schema()
        .create("automation_actions", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("automation_id");
            table.string("kind").length(32);
            table.integer("position").default(0);
            table.integer("delay_minutes").default(0);
            table.string("subject").length(256).nullable();
            table.text("body").nullable();
            table.uuid("assignee_id").nullable();
            table.uuid("stage_id").nullable();
            table.uuid("tag_id").nullable();
            table.uuid("sequence_id").nullable();
            table.string("field").length(64).nullable();
            table.string("value").length(1024).nullable();
            table.integer("due_in_days").nullable();
            table.required_timestamps();

            table
                .foreign(["workspace_id", "automation_id"])
                .references("automations", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("automation_actions_automation_id_foreign");
            table
                .foreign(["workspace_id", "stage_id"])
                .references("pipeline_stages", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("automation_actions_stage_id_foreign");

            table
                .index(["workspace_id", "automation_id", "position"])
                .name("automation_actions_workspace_id_automation_id_index");
            table.index(["workspace_id", "assignee_id"]);
            table.index(["workspace_id", "stage_id"]);
            table.index(["workspace_id", "tag_id"]);
            table.index(["workspace_id", "sequence_id"]);
        })
        .await?;
    schema::foreign_set_null(tx, "automation_actions", "assignee_id", "memberships", "user_id").await?;
    schema::foreign_set_null(tx, "automation_actions", "tag_id", "tags", "id").await?;
    schema::foreign_set_null(tx, "automation_actions", "sequence_id", "sequences", "id").await?;
    schema::check(
        tx,
        "automation_actions",
        "automation_actions_delay_minutes_range",
        "delay_minutes BETWEEN 0 AND 525600",
    )
    .await?;

    tx.schema()
        .create("automation_runs", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("automation_id");
            table.uuid("record_event_id").nullable();
            table.string("entity").length(32);
            table.uuid("record_id");
            table.string("status").length(16);
            table.string("detail").length(1024).nullable();
            table.timestamp("ran_at");

            table
                .foreign(["workspace_id", "automation_id"])
                .references("automations", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("automation_runs_automation_id_foreign");
            table
                .foreign(["workspace_id", "record_event_id"])
                .references("record_events", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("automation_runs_record_event_id_foreign");

            table
                .index(["workspace_id", "automation_id", "ran_at"])
                .name("automation_runs_workspace_id_automation_id_index");
            table.index(["workspace_id", "record_event_id"]);
        })
        .await?;

    tx.schema()
        .create("automation_action_receipts", |table| {
            table.workspace_id();
            table.uuid("record_event_id");
            table.uuid("action_id");
            table.timestamp("created_at").default(db::raw!("now()"));

            table.primary(["workspace_id", "record_event_id", "action_id"]);
            table
                .foreign(["workspace_id", "record_event_id"])
                .references("record_events", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("automation_action_receipts_record_event_id_foreign");
        })
        .await?;

    tx.schema()
        .create("ai_insights", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("deal_id").nullable();
            table.uuid("company_id").nullable();
            table.uuid("contact_id").nullable();
            table.uuid("partner_id").nullable();
            table.uuid("object_id").nullable();
            table.string("kind").length(32);
            table.text("content");
            table.string("model").length(64);
            table.foreign_uuid("requester_id").nullable().references("users").restrict_on_delete();
            table.required_timestamps();

            table
                .foreign(["workspace_id", "deal_id"])
                .references("deals", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("ai_insights_deal_id_foreign");
            table
                .foreign(["workspace_id", "company_id"])
                .references("companies", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("ai_insights_company_id_foreign");
            table
                .foreign(["workspace_id", "contact_id"])
                .references("contacts", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("ai_insights_contact_id_foreign");
            table
                .foreign(["workspace_id", "partner_id"])
                .references("partners", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("ai_insights_partner_id_foreign");
            table
                .foreign(["workspace_id", "object_id"])
                .references("objects", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("ai_insights_object_id_foreign");

            table.index(["workspace_id", "requester_id"]);
            table.index(["workspace_id", "deal_id"]);
            table.index(["workspace_id", "company_id"]);
            table.index(["workspace_id", "contact_id"]);
            table.index(["workspace_id", "partner_id"]);
            table.index(["workspace_id", "object_id"]);
        })
        .await?;
    schema::check(
        tx,
        "ai_insights",
        "ai_insights_one_record",
        "num_nonnulls(deal_id, company_id, contact_id, partner_id, object_id) = 1",
    )
    .await?;
    schema::unique_index(
        tx,
        "ai_insights_record_kind_unique",
        "ai_insights",
        "workspace_id, kind, coalesce(deal_id, company_id, contact_id, partner_id, object_id)",
        None,
    )
    .await?;

    tx.schema()
        .create("agents", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("kind").length(16);
            table.string("name").length(128);
            table.text("instructions").default("");
            table.uuid("owner_id").nullable();
            table.string("cadence").length(16);
            table.small_integer("run_hour").default(7);
            table.small_integer("run_weekday").nullable();
            table.boolean("applies_changes").default(false);
            table.string("change_mode").length(8).nullable();
            table.string("message_mode").length(8).nullable();
            table.string("event_trigger").length(32).nullable();
            table.boolean("enabled").default(false);
            table.big_integer("budget_minor").nullable();
            table.string("currency").length(3).default("USD");
            table.timestamp("next_run_at").nullable();
            table.timestamp("last_run_at").nullable();
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table.index(["workspace_id", "owner_id"]);
        })
        .await?;
    schema::foreign_set_null(tx, "agents", "owner_id", "memberships", "user_id").await?;
    schema::unique_index(
        tx,
        "agents_workspace_id_kind_unique",
        "agents",
        "workspace_id, kind",
        Some("kind <> 'custom' AND deleted_at IS NULL"),
    )
    .await?;
    schema::index(
        tx,
        "agents_workspace_id_event_trigger_index",
        "agents",
        "workspace_id, event_trigger",
        Some("enabled AND deleted_at IS NULL AND event_trigger IS NOT NULL"),
    )
    .await?;
    schema::index(
        tx,
        "agents_due_index",
        "agents",
        "workspace_id, next_run_at",
        Some("enabled AND deleted_at IS NULL"),
    )
    .await?;

    tx.schema()
        .create("agent_runs", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("agent_id");
            table.foreign_uuid("user_id").nullable().references("users").restrict_on_delete();
            table.string("status").length(16);
            table.text("summary").nullable();
            table.string("error").length(1024).nullable();
            table.integer("proposed").default(0);
            table.integer("applied").default(0);
            table.timestamp("started_at");
            table.timestamp("finished_at");

            table.workspace_key();
            table
                .foreign(["workspace_id", "agent_id"])
                .references("agents", ["workspace_id", "id"])
                .name("agent_runs_agent_id_foreign");

            table.index(["workspace_id", "agent_id", "started_at"]);
            table.index(["workspace_id", "user_id"]);
        })
        .await?;

    tx.schema()
        .create("ai_usage", |table| {
            table.uuid_id();
            table.workspace_id();
            table.foreign_uuid("user_id").nullable().references("users").restrict_on_delete();
            table.uuid("agent_id").nullable();
            table.string("feature").length(32);
            table.string("model").length(64);
            table.integer("input_tokens");
            table.integer("output_tokens");
            table.decimal("cost_usd", 24, 12).nullable();
            table.timestamp("created_at");

            table
                .foreign(["workspace_id", "agent_id"])
                .references("agents", ["workspace_id", "id"])
                .name("ai_usage_agent_id_foreign");

            table.index(["workspace_id", "created_at"]);
            table.index(["workspace_id", "user_id"]);
            table.index(["workspace_id", "agent_id", "created_at"]);
        })
        .await?;

    tx.schema()
        .create("knowledge_sources", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("title").length(256);
            table.string("kind").length(16);
            table.string("url").length(2048).nullable();
            table.string("status").length(16).default("pending");
            table.string("error").length(1024).nullable();
            table.integer("chunks").default(0);
            table.integer("refresh_days").default(0);
            table.timestamp("next_refresh_at").nullable();
            table.timestamp("last_read_at").nullable();
            table.string("content_hash").length(64).nullable();
            table.foreign_uuid("creator_id").references("users").restrict_on_delete();
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table.index(["workspace_id", "creator_id"]);
        })
        .await?;
    schema::index(
        tx,
        "knowledge_sources_workspace_id_next_refresh_at_index",
        "knowledge_sources",
        "workspace_id, next_refresh_at",
        Some("deleted_at IS NULL AND refresh_days > 0"),
    )
    .await?;

    tx.schema()
        .create("knowledge_chunks", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("source_id");
            table.integer("position");
            table.text("content");
            table.timestamp("created_at");

            table.workspace_key();
            table
                .foreign(["workspace_id", "source_id"])
                .references("knowledge_sources", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("knowledge_chunks_source_id_foreign");
            table
                .index(["workspace_id", "source_id", "position"])
                .name("knowledge_chunks_workspace_id_source_id_index");
        })
        .await?;

    tx.schema()
        .create("agent_actions", |table| {
            table.uuid_id();
            table.workspace_id();
            table.foreign_uuid("requester_id").references("users").restrict_on_delete();
            table.uuid("agent_id").nullable();
            table.string("tool").length(64);
            table.jsonb("arguments");
            table.string("summary").length(512);
            table.string("status").length(16);
            table.string("model").length(64).nullable();
            table.string("entity").length(32).nullable();
            table.uuid("record_id").nullable();
            table.text("previous_value").nullable();
            table.text("applied_value").nullable();
            table.uuid("enrollment_id").nullable();
            table.integer("step_position").nullable();
            table.uuid("step_id").nullable();
            table.string("error").length(1024).nullable();
            table.foreign_uuid("decider_id").nullable().references("users").restrict_on_delete();
            table.timestamp("decided_at").nullable();
            table.required_timestamps();

            table.workspace_key();
            table
                .foreign(["workspace_id", "agent_id"])
                .references("agents", ["workspace_id", "id"])
                .name("agent_actions_agent_id_foreign");
            table
                .foreign(["workspace_id", "enrollment_id"])
                .references("sequence_enrollments", ["workspace_id", "id"])
                .restrict_on_delete()
                .name("agent_actions_enrollment_id_foreign");

            table.index(["workspace_id", "agent_id"]);
            table.index(["workspace_id", "requester_id", "status"]);
            table.index(["workspace_id", "decider_id"]);
        })
        .await?;
    schema::index(
        tx,
        "agent_actions_workspace_id_enrollment_id_index",
        "agent_actions",
        "workspace_id, enrollment_id",
        Some("enrollment_id IS NOT NULL"),
    )
    .await?;

    schema::exec(
        tx,
        r#"CREATE FUNCTION dismiss_enrollment_proposals() RETURNS trigger LANGUAGE plpgsql AS $$
            BEGIN
                UPDATE agent_actions SET status = 'dismissed', decided_at = NEW.updated_at, updated_at = NEW.updated_at
                WHERE workspace_id = NEW.workspace_id AND enrollment_id = NEW.id AND status = 'proposed';
                RETURN NEW;
            END
        $$"#,
    )
    .await?;
    schema::exec(
        tx,
        r#"CREATE TRIGGER sequence_enrollments_dismiss_proposals AFTER UPDATE OF status ON sequence_enrollments
            FOR EACH ROW WHEN (OLD.status = 'active' AND NEW.status <> 'active') EXECUTE FUNCTION dismiss_enrollment_proposals()"#,
    )
    .await?;

    tx.schema()
        .create("ai_reservations", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("agent_id").nullable();
            table.string("model").length(64);
            table.integer("input_tokens");
            table.integer("output_tokens");
            table.decimal("cost_usd", 24, 12);
            table.timestamp("expires_at");
            table.timestamp("created_at");

            table.workspace_key();
            table
                .foreign(["workspace_id", "agent_id"])
                .references("agents", ["workspace_id", "id"])
                .name("ai_reservations_agent_id_foreign");
            table.index(["workspace_id", "expires_at"]);
        })
        .await?;

    Ok(())
}

async fn create_forms_booking_and_notification_tables(tx: &mut AnyTransaction<'_>) -> laravel::Result<()> {
    tx.schema()
        .create("message_templates", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("name").length(128);
            table.string("channel").length(16);
            table.string("subject").length(256).nullable();
            table.text("body");
            table.foreign_uuid("creator_id").references("users").restrict_on_delete();
            table.boolean("shared").default(true);
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table.index(["workspace_id", "creator_id"]);
        })
        .await?;

    tx.schema()
        .create("forms", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("name").length(128);
            table.string("token").length(32).unique();
            table.string("title").length(128);
            table.string("intro").length(1024).nullable();
            table.string("thanks").length(512).nullable();
            table.string("submit_label").length(64).nullable();
            table.string("consent_text").length(512).nullable();
            table.boolean("creates_deal").default(false);
            table.uuid("pipeline_stage_id").nullable();
            table.string("assignment").length(16).default("fixed");
            table.uuid("owner_id").nullable();
            table.uuid("team_id").nullable();
            table.uuid("last_assignee_id").nullable();
            table.boolean("active").default(true);
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table.index(["workspace_id", "pipeline_stage_id"]);
            table.index(["workspace_id", "owner_id"]);
            table.index(["workspace_id", "team_id"]);
            table.index(["workspace_id", "last_assignee_id"]);
        })
        .await?;
    schema::foreign_set_null(tx, "forms", "pipeline_stage_id", "pipeline_stages", "id").await?;
    schema::foreign_set_null(tx, "forms", "owner_id", "memberships", "user_id").await?;
    schema::foreign_set_null(tx, "forms", "team_id", "teams", "id").await?;
    schema::foreign_set_null(tx, "forms", "last_assignee_id", "memberships", "user_id").await?;
    rls::policy(tx, "forms", "forms_by_token", "FOR SELECT USING (token = app_token_hash())").await?;

    tx.schema()
        .create("form_fields", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("form_id");
            table.integer("position").default(0);
            table.string("kind").length(16);
            table.uuid("custom_field_id").nullable();
            table.string("label").length(128);
            table.string("placeholder").length(256).nullable();
            table.boolean("required").default(false);
            table.required_timestamps();

            table.workspace_key();
            table
                .foreign(["workspace_id", "form_id"])
                .references("forms", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("form_fields_form_id_foreign");
            table
                .foreign(["workspace_id", "custom_field_id"])
                .references("custom_fields", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("form_fields_custom_field_id_foreign");
        })
        .await?;
    schema::unique_index(
        tx,
        "form_fields_form_id_kind_unique",
        "form_fields",
        "workspace_id, form_id, kind",
        Some("kind <> 'custom'"),
    )
    .await?;
    schema::unique_index(
        tx,
        "form_fields_form_id_custom_field_id_unique",
        "form_fields",
        "workspace_id, form_id, custom_field_id",
        Some("custom_field_id IS NOT NULL"),
    )
    .await?;

    tx.schema()
        .create("form_submissions", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("form_id");
            table.uuid("contact_id").nullable();
            table.uuid("deal_id").nullable();
            table.timestamp("created_at");

            table
                .foreign(["workspace_id", "form_id"])
                .references("forms", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("form_submissions_form_id_foreign");

            table
                .index(["workspace_id", "form_id", "created_at"])
                .name("form_submissions_workspace_id_form_id_index");
            table.index(["workspace_id", "contact_id"]);
            table.index(["workspace_id", "deal_id"]);
        })
        .await?;
    schema::foreign_set_null(tx, "form_submissions", "contact_id", "contacts", "id").await?;
    schema::foreign_set_null(tx, "form_submissions", "deal_id", "deals", "id").await?;

    tx.schema()
        .create("reports", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("name").length(128);
            table.jsonb("spec");
            table.foreign_uuid("creator_id").references("users").restrict_on_delete();
            table.boolean("shared").default(false);
            table.boolean("pinned").default(false);
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table.index(["workspace_id", "creator_id"]);
        })
        .await?;

    tx.schema()
        .create("booking_connections", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("user_id");
            table.string("provider").length(16);
            table.string("base_url").length(256);
            table.text("api_key");
            table.string("username").length(128).nullable();
            table.string("webhook_id").length(64).nullable();
            table.text("webhook_secret");
            table.string("status").length(16).default("active");
            table.string("last_error").length(1024).nullable();
            table.timestamp("last_booking_at").nullable();
            table.soft_deletes();
            table.required_timestamps();

            table.workspace_key();
            table
                .foreign(["workspace_id", "user_id"])
                .references("memberships", ["workspace_id", "user_id"])
                .cascade_on_delete()
                .name("booking_connections_user_id_foreign");
        })
        .await?;
    schema::unique_index(
        tx,
        "booking_connections_workspace_id_user_id_provider_live_unique",
        "booking_connections",
        "workspace_id, user_id, provider",
        Some("deleted_at IS NULL"),
    )
    .await?;

    tx.schema()
        .create("booking_activity_references", |table| {
            table.workspace_id();
            table.string("booking_uid").length(512);
            table.uuid("activity_id");

            table.primary(["workspace_id", "booking_uid"]);
            table
                .foreign(["workspace_id", "activity_id"])
                .references("activities", ["workspace_id", "id"])
                .cascade_on_delete()
                .name("booking_activity_references_activity_id_foreign");
            table.index(["workspace_id", "activity_id"]);
        })
        .await?;

    tx.schema()
        .create("call_settings", |table| {
            table.uuid_id();
            table.workspace_id();
            table.uuid("assignee_id").nullable();
            table.boolean("callback_tasks").default(true);
            table.integer("callback_minutes").default(15);
            table.string("missed_template").length(128).nullable();
            table.string("answered_template").length(128).nullable();
            table.string("template_language").length(16).default("en");
            table.small_integer("start_hour").default(8);
            table.small_integer("end_hour").default(20);
            table.required_timestamps();

            table.workspace_key();
            table.unique(["workspace_id"]);
            table.index(["workspace_id", "assignee_id"]);
        })
        .await?;
    schema::check(
        tx,
        "call_settings",
        "call_settings_hours_range",
        "start_hour BETWEEN 0 AND 23 AND end_hour BETWEEN 1 AND 24 AND start_hour < end_hour",
    )
    .await?;
    schema::check(
        tx,
        "call_settings",
        "call_settings_callback_minutes_range",
        "callback_minutes BETWEEN 0 AND 10080",
    )
    .await?;
    schema::foreign_set_null(tx, "call_settings", "assignee_id", "memberships", "user_id").await?;

    schema::extension(tx, "vector").await?;
    tx.schema()
        .create("embeddings", |table| {
            table.uuid_id();
            table.workspace_id();
            table.string("entity").length(16);
            table.uuid("record_id");
            table.string("model").length(64);
            table.string("content_hash").length(64);
            table.required_timestamps();

            table.workspace_key();
            table.unique(["workspace_id", "entity", "record_id"]);
        })
        .await?;
    schema::exec(tx, "ALTER TABLE embeddings ADD COLUMN embedding halfvec(3072) NOT NULL").await?;

    tx.schema()
        .create("notifications", |table| {
            table.uuid_id();
            table.workspace_id();
            table.foreign_uuid("user_id").references("users").restrict_on_delete();
            table.string("kind").length(32);
            table.string("title").length(256);
            table.string("body").length(512).nullable();
            table.string("url").length(512);
            table.timestamp("read_at").nullable();
            table.required_timestamps();

            table.workspace_key();
            table.index(["workspace_id", "user_id", "created_at"]);
        })
        .await?;
    schema::index(
        tx,
        "notifications_workspace_id_user_id_unread_index",
        "notifications",
        "workspace_id, user_id",
        Some("read_at IS NULL"),
    )
    .await?;

    tx.schema()
        .create("notification_preferences", |table| {
            table.uuid_id();
            table.workspace_id();
            table.foreign_uuid("user_id").references("users").cascade_on_delete();
            table.string("kind").length(32);
            table.boolean("in_app");
            table.boolean("email");
            table.boolean("sms").default(false);
            table.boolean("whatsapp").default(false);
            table.boolean("telegram").default(false);
            table.required_timestamps();

            table.workspace_key();
            table.unique(["workspace_id", "user_id", "kind"]);
        })
        .await?;

    Ok(())
}
