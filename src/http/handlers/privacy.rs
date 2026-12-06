use laravel::db::{self, FromRow};
use laravel::inertia;
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::Timestamp;
use serde::{Deserialize, Serialize};

use crate::actions::privacy::{self as consent, ConsentEntry};
use crate::actions::records::sql;
use crate::events::{self, Change};
use crate::models::{
    Activity, Attachment, Consent, Contact, DataRequest, Entity, Message, RecordEvent, SequenceEnrollment, Workspace,
};
use crate::tenancy::{self, Tenant};

#[derive(Serialize)]
pub struct ConsentState {
    pub channel: &'static str,
    pub latest: Option<Consent>,
}

pub async fn for_contact(tenant: &Tenant, contact_id: Uuid) -> laravel::Result<(Vec<ConsentState>, Vec<Consent>)> {
    let history = Consent::query()
        .with(Consent::recorder)
        .filter(Consent::workspace_id.eq(tenant.workspace_id) & Consent::contact_id.eq(contact_id))
        .order_by(Consent::recorded_at.desc())
        .order_by(Consent::id.desc())
        .get()
        .await?;

    let states = crate::models::CONSENT_CHANNELS
        .into_iter()
        .map(|channel| ConsentState {
            channel,
            latest: history.iter().find(|entry| entry.channel == channel).cloned(),
        })
        .collect();

    Ok((states, history))
}

#[laravel::input]
#[validate(authenticated)]
pub struct RecordConsent {
    #[validate(required, one_of("email", "whatsapp", "sms", "phone"))]
    channel: String,
    #[validate(required, one_of("granted", "withdrawn"))]
    status: String,
    #[validate(required, one_of("consent", "contract", "legitimate_interest", "legal_obligation"))]
    basis: String,
    #[validate(required, max_length(64))]
    source: String,
    #[validate(max_length(512))]
    note: Option<String>,
}

#[derive(Deserialize)]
pub struct ContactParams {
    contact: Uuid,
}

pub async fn store_consent(
    tenant: Tenant,
    Params(params): Params<ContactParams>,
    Valid(form): Valid<RecordConsent>,
) -> laravel::Result<Redirect> {
    tenant
        .scope(async || {
            Contact::query()
                .filter(Contact::workspace_id.eq(tenant.workspace_id) & Contact::id.eq(params.contact))
                .filter(Contact::is_live())
                .first_or_fail()
                .await?;
            consent::record_consent(ConsentEntry {
                workspace_id: tenant.workspace_id,
                contact_id: params.contact,
                channel: form.channel,
                status: form.status,
                basis: form.basis,
                source: form.source.trim().to_owned(),
                note: form.note,
                recorder_id: Some(tenant.user_id),
            })
            .await?;
            Ok(())
        })
        .await?;

    inertia::flash("toast", "Consent recorded.")?;
    Ok(Redirect::back())
}

#[derive(Serialize)]
pub struct ContactExport {
    pub exported_at: Timestamp,
    pub contact: Contact,
    pub custom_fields: Vec<CustomFieldExport>,
    pub tags: Vec<String>,
    pub consents: Vec<Consent>,
    pub activities: Vec<Activity>,
    pub messages: Vec<Message>,
    pub deals: Vec<DealExport>,
    pub attachments: Vec<Attachment>,
    pub history: Vec<RecordEvent>,
    pub sequence_enrollments: Vec<SequenceEnrollment>,
    pub assistant_changes: Vec<AssistantChange>,
}

#[derive(Serialize, FromRow)]
pub struct CustomFieldExport {
    pub field: String,
    pub value: String,
}

#[derive(Serialize, FromRow)]
pub struct DealExport {
    pub title: String,
    pub status: String,
    pub created_at: Timestamp,
}

#[derive(Serialize, FromRow)]
pub struct AssistantChange {
    pub tool: String,
    pub status: String,
    pub created_at: Timestamp,
}

pub async fn export(tenant: Tenant, Params(params): Params<ContactParams>) -> laravel::Result<Response> {
    let export = tenant
        .scope(async || {
            let contact = Contact::query()
                .with(Contact::company)
                .filter(Contact::workspace_id.eq(tenant.workspace_id) & Contact::id.eq(params.contact))
                .filter(Contact::is_live())
                .first_or_fail()
                .await?;
            let workspace_id = tenant.workspace_id;
            let contact_id = params.contact;
            let custom_fields = db::query!(
                "SELECT f.label AS field,
                    coalesce(o.label, v.text_value, v.number_value::text, v.minor_value::text,
                        v.date_value::text, v.boolean_value::text, '') AS value
                 FROM custom_field_values v
                 JOIN custom_fields f ON f.workspace_id = v.workspace_id AND f.id = v.custom_field_id
                 LEFT JOIN custom_field_options o ON o.workspace_id = v.workspace_id AND o.id = v.option_id
                 WHERE v.workspace_id = {workspace_id} AND v.contact_id = {contact_id}
                 ORDER BY f.position, f.id"
            )
            .select_as::<CustomFieldExport>()
            .await?;
            let tags = db::query!(
                "SELECT t.name FROM taggings g JOIN tags t ON t.workspace_id = g.workspace_id AND t.id = g.tag_id
                 WHERE g.workspace_id = {workspace_id} AND g.contact_id = {contact_id} ORDER BY t.name"
            )
            .select_as::<String>()
            .await?;
            let consents = Consent::query()
                .filter(Consent::workspace_id.eq(workspace_id) & Consent::contact_id.eq(contact_id))
                .order_by(Consent::recorded_at)
                .order_by(Consent::id)
                .get()
                .await?;
            let activities = Activity::query()
                .filter(Activity::workspace_id.eq(workspace_id) & Activity::contact_id.eq(contact_id))
                .filter(Activity::deleted_at.is_null())
                .order_by(Activity::created_at)
                .order_by(Activity::id)
                .get()
                .await?;
            let messages = Message::query()
                .filter(Message::workspace_id.eq(workspace_id) & Message::contact_id.eq(contact_id))
                .filter(Message::deleted_at.is_null())
                .order_by(Message::sent_at)
                .order_by(Message::id)
                .get()
                .await?;
            let deals = db::query!(
                "SELECT title, status::text AS status, created_at FROM deals
                 WHERE workspace_id = {workspace_id} AND contact_id = {contact_id} AND deleted_at IS NULL
                 ORDER BY created_at, id"
            )
            .select_as::<DealExport>()
            .await?;
            let attachments = Attachment::query()
                .filter(Attachment::workspace_id.eq(workspace_id) & Attachment::contact_id.eq(contact_id))
                .filter(Attachment::is_live())
                .order_by(Attachment::created_at)
                .order_by(Attachment::id)
                .get()
                .await?;
            let history = RecordEvent::query()
                .with(RecordEvent::changes)
                .filter(RecordEvent::workspace_id.eq(workspace_id) & RecordEvent::entity.eq(Entity::Contact))
                .filter(RecordEvent::record_id.eq(contact_id))
                .order_by(RecordEvent::occurred_at)
                .order_by(RecordEvent::id)
                .get()
                .await?;
            let sequence_enrollments = SequenceEnrollment::query()
                .filter(
                    SequenceEnrollment::workspace_id.eq(workspace_id) & SequenceEnrollment::contact_id.eq(contact_id),
                )
                .order_by(SequenceEnrollment::created_at)
                .order_by(SequenceEnrollment::id)
                .get()
                .await?;
            let contact_key = contact_id.to_string();
            let viewer_id = tenant.user_id;
            let can_manage = tenant.role.can_manage_workspace();
            let assistant_changes = db::query!(
                "SELECT tool, status::text AS status, created_at FROM agent_actions
                 WHERE workspace_id = {workspace_id} AND (requester_id = {viewer_id} OR {can_manage})
                   AND ((entity = 'contact' AND record_id = {contact_id})
                     OR arguments @> jsonb_build_object('contact_id', {contact_key}::text)
                     OR arguments @> jsonb_build_object('entity', 'contact', 'id', {contact_key}::text))
                 ORDER BY created_at, id"
            )
            .select_as::<AssistantChange>()
            .await?;
            create!(DataRequest {
                workspace_id,
                contact_id,
                kind: "access",
                handler_id: tenant.user_id,
                completed_at: laravel::now(),
            })
            .await?;

            Ok(ContactExport {
                exported_at: laravel::now().timestamp(),
                contact,
                custom_fields,
                tags,
                consents,
                activities,
                messages,
                deals,
                attachments,
                history,
                sequence_enrollments,
                assistant_changes,
            })
        })
        .await?;

    Ok(Json(export).with_header(
        "content-disposition",
        format!("attachment; filename=\"contact-{}.json\"", params.contact),
    ))
}

#[laravel::input]
#[validate(authenticated)]
pub struct Erasure {
    #[validate(required, one_of("ERASE"))]
    confirm: String,
    #[validate(max_length(512))]
    note: Option<String>,
}

pub async fn erase(
    tenant: Tenant,
    Params(params): Params<ContactParams>,
    Valid(form): Valid<Erasure>,
) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    let paths = tenant
        .scope(async || {
            let contact = Contact::query()
                .filter(Contact::workspace_id.eq(tenant.workspace_id) & Contact::id.eq(params.contact))
                .first_or_fail()
                .await?;
            let workspace_id = tenant.workspace_id;
            let contact_id = params.contact;
            let mut identifiers: Vec<String> = db::query!(
                "SELECT DISTINCT v.value FROM record_event_changes c
                 JOIN record_events e ON e.workspace_id = c.workspace_id AND e.id = c.record_event_id
                 CROSS JOIN LATERAL (VALUES (c.before_value), (c.after_value)) AS v(value)
                 WHERE c.workspace_id = {workspace_id} AND e.entity = 'contact' AND e.record_id = {contact_id}
                   AND c.field IN ('email', 'phone') AND nullif(v.value, '') IS NOT NULL"
            )
            .select_as::<String>()
            .await?;
            identifiers.push(params.contact.to_string());
            if let Some(email) = contact.email {
                identifiers.push(email);
            }
            if let Some(phone) = contact.phone {
                identifiers.push(phone);
            }
            identifiers.sort();
            identifiers.dedup();
            let attachments = Attachment::query()
                .filter(Attachment::workspace_id.eq(tenant.workspace_id) & Attachment::contact_id.eq(params.contact))
                .get()
                .await?;
            let paths: Vec<String> = attachments.iter().map(|attachment| attachment.path.clone()).collect();
            let now = laravel::now().timestamp();
            let workspace_id = tenant.workspace_id;
            let contact_id = params.contact;
            db::query!(
                "UPDATE contacts SET first_name = 'Erased contact', last_name = NULL, job_title = NULL,
                    email = NULL, phone = NULL, notes = NULL, deleted_at = coalesce(deleted_at, {now}), updated_at = {now}
                 WHERE workspace_id = {workspace_id} AND id = {contact_id}"
            )
            .statement()
            .await?;
            db::query!("DELETE FROM custom_field_values WHERE workspace_id = {workspace_id} AND contact_id = {contact_id}")
                .statement()
                .await?;
            db::query!("DELETE FROM taggings WHERE workspace_id = {workspace_id} AND contact_id = {contact_id}")
                .statement()
                .await?;
            db::query!(
                "UPDATE messages SET body_text = NULL, snippet = NULL, subject = NULL, from_address = NULL,
                    from_name = NULL, to_addresses = NULL, cc_addresses = NULL, ai_summary = NULL,
                    deleted_at = coalesce(deleted_at, {now}), updated_at = {now}
                 WHERE workspace_id = {workspace_id} AND contact_id = {contact_id}"
            )
            .statement()
            .await?;
            db::query!(
                "UPDATE activities SET subject = 'Erased activity', body = NULL, updated_at = {now}
                 WHERE workspace_id = {workspace_id} AND contact_id = {contact_id}"
            )
            .statement()
            .await?;
            db::query!(
                "UPDATE sequence_enrollments SET status = 'stopped', next_run_at = NULL,
                    stopped_reason = 'Their data was erased.', updated_at = {now}
                 WHERE workspace_id = {workspace_id} AND contact_id = {contact_id} AND status = 'active'"
            )
            .statement()
            .await?;
            db::query!("DELETE FROM ai_insights WHERE workspace_id = {workspace_id} AND contact_id = {contact_id}")
                .statement()
                .await?;
            db::query!(
                "UPDATE record_event_changes c SET before_value = NULL, after_value = NULL
                 FROM record_events e WHERE c.workspace_id = e.workspace_id AND c.record_event_id = e.id
                   AND e.workspace_id = {workspace_id} AND e.entity = 'contact' AND e.record_id = {contact_id}"
            )
            .statement()
            .await?;
            let identity_checks = identifiers
                .iter()
                .enumerate()
                .map(|(index, _)| {
                    format!(
                        "strpos(lower(concat_ws(' ', arguments::text, previous_value, applied_value, summary, error)), lower(${})) > 0",
                        index + 4
                    )
                })
                .collect::<Vec<_>>()
                .join(" OR ");
            let mut actions = sql(format!(
                "UPDATE agent_actions SET arguments = '{{}}'::jsonb, summary = 'Erased', previous_value = NULL,
                    applied_value = NULL, error = NULL, decided_at = coalesce(decided_at, $1), updated_at = $1,
                    status = CASE WHEN status = 'proposed' THEN 'dismissed' ELSE status END
                 WHERE workspace_id = $2 AND ((entity = 'contact' AND record_id = $3)
                    OR arguments @> jsonb_build_object('contact_id', $3::text)
                    OR arguments @> jsonb_build_object('entity', 'contact', 'id', $3::text)
                    OR {identity_checks})"
            ))?
            .bind(now)
            .bind(workspace_id)
            .bind(contact_id);
            for identifier in identifiers {
                actions = actions.bind(identifier);
            }
            actions.statement().await?;
            db::query!(
                "UPDATE attachments SET deleted_at = coalesce(deleted_at, {now}), file_name = 'erased', updated_at = {now}
                 WHERE workspace_id = {workspace_id} AND contact_id = {contact_id}"
            )
            .statement()
            .await?;
            create!(DataRequest {
                workspace_id,
                contact_id,
                kind: "erasure",
                handler_id: tenant.user_id,
                note: form.note,
                completed_at: now,
            })
            .await?;
            events::record(workspace_id, Entity::Contact, contact_id, "erased", Vec::<Change>::new()).await?;
            Ok(paths)
        })
        .await?;

    crate::agents::chat::forget_workspace(tenant.workspace_id).await?;
    for path in paths {
        laravel::storage::delete(&path).await?;
    }
    inertia::flash(
        "toast",
        "Their personal data was erased. The record of the request is kept.",
    )?;
    Ok(Redirect::to("/contacts"))
}

#[laravel::input]
#[validate(authenticated)]
pub struct PrivacySettings {
    #[validate(min_value(30), max_value(3650))]
    message_retention_days: Option<i32>,
    outreach_needs_consent: bool,
}

pub async fn update_settings(tenant: Tenant, Valid(form): Valid<PrivacySettings>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            let mut workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
            update!(workspace {
                message_retention_days: form.message_retention_days,
                outreach_needs_consent: form.outreach_needs_consent,
            })
            .await
        })
        .await?;
    inertia::flash("toast", "Privacy settings saved.")?;
    Ok(Redirect::back())
}

pub async fn purge_old_messages() -> laravel::Result<u64> {
    let workspaces: Vec<Uuid> = db::query!(
        "SELECT id FROM workspaces WHERE message_retention_days IS NOT NULL AND deletion_requested_at IS NULL"
    )
    .select_as::<Uuid>()
    .await?;
    let mut scrubbed = 0;
    for workspace_id in workspaces {
        scrubbed += tenancy::run(workspace_id, async || {
            let now = laravel::now().timestamp();
            let changed = db::query!(
                "UPDATE messages m SET body_text = NULL, snippet = NULL, ai_summary = NULL,
                    deleted_at = coalesce(m.deleted_at, {now}), updated_at = {now}
                 FROM workspaces w WHERE m.workspace_id = w.id AND w.id = {workspace_id}
                   AND m.sent_at < {now} - make_interval(days => w.message_retention_days)
                   AND m.body_text IS NOT NULL"
            )
            .statement()
            .await?;
            Ok(changed.rows_affected())
        })
        .await?;
    }
    Ok(scrubbed)
}

pub async fn purge_old_messages_task() -> laravel::Result<()> {
    purge_old_messages().await?;
    Ok(())
}
