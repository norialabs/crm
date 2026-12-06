use laravel::event::{Event, listener};
use laravel::model::{Change as ModelChange, Changes, Created, Updated};
use laravel::str::Uuid;

use crate::events::{self, Change};
use crate::models::{
    Activity, Commission, Company, Contact, Deal, DealProduct, Entity, Membership, Object, Partner, PartnerProduct,
    Pipeline, PipelineStage, Product, Quote, Team,
};

macro_rules! audit {
    ($created:ident, $updated:ident, $model:ty, $entity:expr, $key:expr, $kind:expr) => {
        #[listener(at_dispatch)]
        pub async fn $created(event: Event<Created<$model>>) -> laravel::Result<()> {
            let (workspace_id, id): (Uuid, Uuid) = ($key)(&event.model);
            events::record(workspace_id, $entity, id, "created", Vec::new()).await
        }

        #[listener(at_dispatch)]
        pub async fn $updated(event: Event<Updated<$model>>) -> laravel::Result<()> {
            let changes = meaningful(&event.changes);
            if changes.is_empty() {
                return Ok(());
            }
            let (workspace_id, id): (Uuid, Uuid) = ($key)(&event.model);
            let kind: String = ($kind)(&changes);
            events::record(workspace_id, $entity, id, &kind, changes).await
        }
    };
}

macro_rules! audit_as {
    ($created:ident, $updated:ident, $model:ty, $entity:expr, $part:literal, $key:expr) => {
        #[listener(at_dispatch)]
        pub async fn $created(event: Event<Created<$model>>) -> laravel::Result<()> {
            let (workspace_id, id): (Uuid, Uuid) = ($key)(&event.model);
            let snapshot = events::diff(None::<&()>, &event.model);
            events::record(workspace_id, $entity, id, concat!($part, "_added"), snapshot).await
        }

        #[listener(at_dispatch)]
        pub async fn $updated(event: Event<Updated<$model>>) -> laravel::Result<()> {
            let changes = meaningful(&event.changes);
            if changes.is_empty() {
                return Ok(());
            }
            let (workspace_id, id): (Uuid, Uuid) = ($key)(&event.model);
            let kind = if became_set(&changes, "deleted_at") || became_set(&changes, "archived_at") {
                concat!($part, "_removed")
            } else {
                concat!($part, "_changed")
            };
            events::record(workspace_id, $entity, id, kind, changes).await
        }
    };
}

audit!(
    deal_created,
    deal_updated,
    Deal,
    Entity::Deal,
    |m: &Deal| (m.workspace_id, m.id),
    deal_kind
);
audit_as!(
    deal_line_added,
    deal_line_changed,
    DealProduct,
    Entity::Deal,
    "line",
    |m: &DealProduct| (m.workspace_id, m.deal_id)
);
audit!(
    company_created,
    company_updated,
    Company,
    Entity::Company,
    |m: &Company| (m.workspace_id, m.id),
    lifecycle_kind
);
audit!(
    object_created,
    object_updated,
    Object,
    Entity::Object,
    |m: &Object| (m.workspace_id, m.id),
    lifecycle_kind
);
audit!(
    contact_created,
    contact_updated,
    Contact,
    Entity::Contact,
    |m: &Contact| (m.workspace_id, m.id),
    lifecycle_kind
);
audit!(
    partner_created,
    partner_updated,
    Partner,
    Entity::Partner,
    |m: &Partner| (m.workspace_id, m.id),
    lifecycle_kind
);
audit_as!(
    partner_product_added,
    partner_product_changed,
    PartnerProduct,
    Entity::Partner,
    "product",
    |m: &PartnerProduct| (m.workspace_id, m.partner_id)
);
audit!(
    product_created,
    product_updated,
    Product,
    Entity::Product,
    |m: &Product| (m.workspace_id, m.id),
    archive_kind
);
audit!(
    activity_created,
    activity_updated,
    Activity,
    Entity::Activity,
    |m: &Activity| (m.workspace_id, m.id),
    activity_kind
);
audit!(
    commission_created,
    commission_updated,
    Commission,
    Entity::Commission,
    |m: &Commission| (m.workspace_id, m.id),
    status_kind
);
audit!(
    pipeline_created,
    pipeline_updated,
    Pipeline,
    Entity::Pipeline,
    |m: &Pipeline| (m.workspace_id, m.id),
    archive_kind
);
audit_as!(
    pipeline_stage_added,
    pipeline_stage_changed,
    PipelineStage,
    Entity::Pipeline,
    "stage",
    |m: &PipelineStage| (m.workspace_id, m.pipeline_id)
);
audit!(
    member_created,
    member_updated,
    Membership,
    Entity::Member,
    |m: &Membership| (m.workspace_id, m.user_id),
    lifecycle_kind
);
audit!(
    quote_created,
    quote_updated,
    Quote,
    Entity::Quote,
    |m: &Quote| (m.workspace_id, m.id),
    quote_kind
);
audit!(
    team_created,
    team_updated,
    Team,
    Entity::Team,
    |m: &Team| (m.workspace_id, m.id),
    lifecycle_kind
);

const UNAUDITED: [&str; 11] = [
    "updated_at",
    "created_at",
    "stage_entered_at",
    "public_token",
    "token_hash",
    "accepted_ip",
    "rot_alerted_at",
    "overdue_alerted_at",
    "health_score",
    "health_reasons",
    "health_checked_at",
];

pub fn meaningful<M>(changes: &Changes<M>) -> Vec<Change> {
    changes
        .into_iter()
        .filter(|change: &&ModelChange| !UNAUDITED.contains(&change.column))
        .map(|change| Change::new(change.column, events::text(&change.old), events::text(&change.new)))
        .collect()
}

pub fn deal_kind(changes: &[Change]) -> String {
    let kind = lifecycle_kind(changes);
    if kind != "updated" {
        return kind;
    }
    if let Some(status) = find(changes, "status").and_then(|change| change.after.as_deref()) {
        return match status {
            "won" => "won",
            "lost" => "lost",
            _ => "reopened",
        }
        .to_owned();
    }
    if find(changes, "pipeline_stage_id").is_some() {
        return "stage_changed".to_owned();
    }
    if find(changes, "owner_id").is_some() {
        return "reassigned".to_owned();
    }
    "updated".to_owned()
}

pub fn lifecycle_kind(changes: &[Change]) -> String {
    if became_set(changes, "deleted_at") {
        "deleted"
    } else if became_cleared(changes, "deleted_at") {
        "restored"
    } else {
        "updated"
    }
    .to_owned()
}

pub fn archive_kind(changes: &[Change]) -> String {
    if became_set(changes, "archived_at") {
        "archived"
    } else if became_cleared(changes, "archived_at") {
        "restored"
    } else {
        "updated"
    }
    .to_owned()
}

pub fn activity_kind(changes: &[Change]) -> String {
    if became_set(changes, "completed_at") {
        "completed".to_owned()
    } else if became_cleared(changes, "completed_at") {
        "reopened".to_owned()
    } else {
        lifecycle_kind(changes)
    }
}

pub fn quote_kind(changes: &[Change]) -> String {
    let kind = lifecycle_kind(changes);
    if kind != "updated" {
        return kind;
    }
    status_kind(changes)
}

pub fn status_kind(changes: &[Change]) -> String {
    find(changes, "status")
        .and_then(|change| change.after.clone())
        .unwrap_or_else(|| "updated".to_owned())
}

fn find<'a>(changes: &'a [Change], field: &str) -> Option<&'a Change> {
    changes.iter().find(|change| change.field == field)
}

fn became_set(changes: &[Change], field: &str) -> bool {
    find(changes, field).is_some_and(|change| change.before.is_none() && change.after.is_some())
}

fn became_cleared(changes: &[Change], field: &str) -> bool {
    find(changes, field).is_some_and(|change| change.before.is_some() && change.after.is_none())
}

#[listener]
pub async fn notify_people(event: Event<events::Happened>) -> laravel::Result<()> {
    match event.kind.as_str() {
        "deal.rotting" => {
            crate::notifications::settle(crate::notifications::deal_stalled(event.workspace_id, event.record_id).await)
        }
        "activity.overdue" => {
            crate::notifications::settle(crate::notifications::task_overdue(event.workspace_id, event.record_id).await)
        }
        _ => {}
    }
    Ok(())
}

#[listener]
pub async fn publish_calendar_change(event: Event<events::Happened>) -> laravel::Result<()> {
    if event.entity != Entity::Activity || event.source == events::Source::Sync {
        return Ok(());
    }
    let fields = [
        "subject",
        "body",
        "due_at",
        "ends_at",
        "invite_contact",
        "contact_id",
        "kind",
        "deleted_at",
        "assignee_id",
    ];
    if event.kind != "activity.created" && !fields.iter().any(|field| event.changed(field)) {
        return Ok(());
    }
    laravel::queue::dispatch(crate::mailboxes::PushMeeting {
        workspace_id: event.workspace_id,
        activity_id: event.record_id,
    })
    .await?;
    Ok(())
}

#[listener]
pub async fn deliver_webhooks(event: Event<events::Happened>) -> laravel::Result<()> {
    crate::webhooks::enqueue(&event).await
}

#[listener]
pub async fn outreach_incoming_reply(event: Event<events::Happened>) -> laravel::Result<()> {
    crate::prospecting::incoming_reply(&event).await
}

#[listener]
pub async fn ai_queue_triage(event: Event<events::Happened>) -> laravel::Result<()> {
    crate::ai::queue_triage(&event).await
}

#[listener]
pub async fn ai_queue_retro(event: Event<events::Happened>) -> laravel::Result<()> {
    crate::ai::queue_retro(&event).await
}
