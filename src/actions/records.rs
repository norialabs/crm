use laravel::db::sqlx::AssertSqlSafe;
use laravel::db::{self, AnyQuery, FromRow};
use laravel::model::update;
use laravel::str::Uuid;
use laravel::time::Timestamp;
use laravel::validation::invalid;
use serde::Serialize;

use crate::actions::deals;
use crate::events::{self, Change};
use crate::models::{
    Commission, CommissionStatus, Company, Contact, Deal, DealStatus, Entity, Membership, Partner, PipelineStage,
    Sequence, Team,
};

pub fn sql(text: String) -> laravel::Result<AnyQuery<'static>> {
    Ok(db::default_connection()?.query(AssertSqlSafe(text)))
}

struct Reference {
    table: &'static str,
    column: &'static str,
    unique: &'static [&'static str],
    when: Option<&'static str>,
    copied: Option<&'static str>,
}

const fn moved(table: &'static str, column: &'static str) -> Reference {
    Reference {
        table,
        column,
        unique: &[],
        when: None,
        copied: None,
    }
}

const fn kept(table: &'static str, column: &'static str, unique: &'static [&'static str]) -> Reference {
    Reference {
        table,
        column,
        unique,
        when: None,
        copied: None,
    }
}

const CONTACT_REFERENCES: &[Reference] = &[
    moved("deals", "contact_id"),
    moved("activities", "contact_id"),
    moved("attachments", "contact_id"),
    kept("taggings", "contact_id", &["tag_id"]),
    kept("custom_field_values", "contact_id", &["custom_field_id"]),
    moved("messages", "contact_id"),
    Reference {
        table: "sequence_enrollments",
        column: "contact_id",
        unique: &["sequence_id"],
        when: Some("status = 'active'"),
        copied: None,
    },
    kept("ai_insights", "contact_id", &["kind"]),
    Reference {
        table: "contact_consents",
        column: "contact_id",
        unique: &[],
        when: None,
        copied: Some("channel, status, basis, source, note, recorder_id, recorded_at"),
    },
];

const COMPANY_REFERENCES: &[Reference] = &[
    moved("contacts", "company_id"),
    moved("deals", "company_id"),
    moved("activities", "company_id"),
    moved("attachments", "company_id"),
    kept("taggings", "company_id", &["tag_id"]),
    kept("custom_field_values", "company_id", &["custom_field_id"]),
    moved("messages", "company_id"),
    kept("ai_insights", "company_id", &["kind"]),
];

const PARTNER_REFERENCES: &[Reference] = &[
    moved("contacts", "partner_id"),
    moved("deals", "partner_id"),
    moved("activities", "partner_id"),
    moved("attachments", "partner_id"),
    moved("commissions", "partner_id"),
    kept("partner_products", "partner_id", &["product_id"]),
    kept("taggings", "partner_id", &["tag_id"]),
    kept("custom_field_values", "partner_id", &["custom_field_id"]),
    moved("messages", "partner_id"),
    kept("ai_insights", "partner_id", &["kind"]),
    moved("portal_users", "partner_id"),
    moved("deal_registrations", "partner_id"),
];

fn merge_references(entity: Entity) -> Option<(&'static [Reference], &'static [&'static str])> {
    match entity {
        Entity::Contact => Some((
            CONTACT_REFERENCES,
            &[
                "company_id",
                "partner_id",
                "last_name",
                "job_title",
                "email",
                "phone",
                "owner_id",
            ],
        )),
        Entity::Company => Some((
            COMPANY_REFERENCES,
            &["website", "email", "phone", "city", "country", "owner_id"],
        )),
        Entity::Partner => Some((
            PARTNER_REFERENCES,
            &["website", "email", "phone", "city", "country", "owner_id", "joined_on"],
        )),
        _ => None,
    }
}

pub async fn merge(workspace_id: Uuid, entity: Entity, survivor_id: Uuid, duplicate_id: Uuid) -> laravel::Result<()> {
    let Some((references, fillable)) = merge_references(entity) else {
        return Err(laravel::abort(404));
    };
    if survivor_id == duplicate_id {
        return Err(laravel::abort(404));
    }
    let table = entity.table();

    let live = sql(format!(
        "SELECT id FROM {table} WHERE workspace_id = $1 AND id IN ($2, $3) AND deleted_at IS NULL FOR UPDATE"
    ))?
    .bind(workspace_id)
    .bind(survivor_id)
    .bind(duplicate_id)
    .select()
    .await?;
    if live.len() != 2 {
        return Err(laravel::abort(404));
    }

    for reference in references {
        let (table, column) = (reference.table, reference.column);
        if let Some(copied) = reference.copied {
            sql(format!(
                "INSERT INTO {table} (workspace_id, {column}, {copied})
                 SELECT workspace_id, $1, {copied} FROM {table} WHERE workspace_id = $2 AND {column} = $3
                 ORDER BY recorded_at, id"
            ))?
            .bind(survivor_id)
            .bind(workspace_id)
            .bind(duplicate_id)
            .statement()
            .await?;
            continue;
        }
        if !reference.unique.is_empty() {
            let mut matching: Vec<String> = reference
                .unique
                .iter()
                .map(|unique| format!("kept.{unique} = moved.{unique}"))
                .collect();
            if let Some(when) = reference.when {
                matching.push(format!("kept.{when}"));
                matching.push(format!("moved.{when}"));
            }
            sql(format!(
                "DELETE FROM {table} moved USING {table} kept
                 WHERE moved.workspace_id = $1 AND moved.{column} = $2 AND kept.workspace_id = moved.workspace_id
                   AND kept.{column} = $3 AND {}",
                matching.join(" AND ")
            ))?
            .bind(workspace_id)
            .bind(duplicate_id)
            .bind(survivor_id)
            .statement()
            .await?;
        }
        sql(format!(
            "UPDATE {table} SET {column} = $1 WHERE workspace_id = $2 AND {column} = $3"
        ))?
        .bind(survivor_id)
        .bind(workspace_id)
        .bind(duplicate_id)
        .statement()
        .await?;
    }

    let mut assignments: Vec<String> = fillable
        .iter()
        .map(|column| format!("{column} = coalesce(kept.{column}, gone.{column})"))
        .collect();
    assignments.push("notes = nullif(concat_ws(E'\\n\\n', kept.notes, gone.notes), '')".to_owned());
    assignments.push("updated_at = $1".to_owned());
    let now = laravel::now().timestamp();
    sql(format!(
        "UPDATE {table} kept SET {} FROM {table} gone
         WHERE kept.workspace_id = $2 AND kept.id = $3 AND gone.workspace_id = kept.workspace_id AND gone.id = $4",
        assignments.join(", ")
    ))?
    .bind(now)
    .bind(workspace_id)
    .bind(survivor_id)
    .bind(duplicate_id)
    .statement()
    .await?;

    sql(format!(
        "UPDATE {table} SET deleted_at = $1, updated_at = $1 WHERE workspace_id = $2 AND id = $3"
    ))?
    .bind(now)
    .bind(workspace_id)
    .bind(duplicate_id)
    .statement()
    .await?;

    events::record(
        workspace_id,
        entity,
        duplicate_id,
        "merged_into",
        vec![Change::new("merged_into", None, Some(survivor_id.to_string()))],
    )
    .await?;
    events::record(
        workspace_id,
        entity,
        survivor_id,
        "merged",
        vec![Change::new("merged_from", None, Some(duplicate_id.to_string()))],
    )
    .await
}

#[derive(Default)]
pub struct BulkOutcome {
    pub done: usize,
    pub skipped: usize,
    pub reason: String,
}

impl BulkOutcome {
    pub fn skip(&mut self, reason: &str) {
        self.skipped += 1;
        if self.reason.is_empty() {
            self.reason = reason.to_owned();
        }
    }

    fn missing(&mut self, asked: usize, found: usize) {
        for _ in found..asked {
            self.skip("some were not found.");
        }
    }
}

pub async fn bulk_reassign(
    workspace_id: Uuid,
    entity: Entity,
    ids: &[Uuid],
    owner_id: Uuid,
) -> laravel::Result<BulkOutcome> {
    let mut outcome = BulkOutcome::default();
    match entity {
        Entity::Deal => {
            let rows = live_deals(workspace_id, ids).await?;
            outcome.missing(ids.len(), rows.len());
            for mut row in rows {
                update!(row { owner_id: owner_id }).await?;
                outcome.done += 1;
            }
        }
        Entity::Company => {
            let rows = Company::query()
                .filter(Company::workspace_id.eq(workspace_id) & Company::id.is_in(ids) & Company::is_live())
                .get()
                .await?;
            outcome.missing(ids.len(), rows.len());
            for mut row in rows {
                update!(row { owner_id: owner_id }).await?;
                outcome.done += 1;
            }
        }
        Entity::Contact => {
            let rows = Contact::query()
                .filter(Contact::workspace_id.eq(workspace_id) & Contact::id.is_in(ids) & Contact::is_live())
                .get()
                .await?;
            outcome.missing(ids.len(), rows.len());
            for mut row in rows {
                update!(row { owner_id: owner_id }).await?;
                outcome.done += 1;
            }
        }
        _ => {
            let rows = Partner::query()
                .filter(Partner::workspace_id.eq(workspace_id) & Partner::id.is_in(ids) & Partner::is_live())
                .get()
                .await?;
            outcome.missing(ids.len(), rows.len());
            for mut row in rows {
                update!(row { owner_id: owner_id }).await?;
                outcome.done += 1;
            }
        }
    }
    Ok(outcome)
}

pub async fn bulk_move(
    workspace_id: Uuid,
    ids: &[Uuid],
    stage_id: Uuid,
    changer_id: Uuid,
) -> laravel::Result<BulkOutcome> {
    let Some(stage) = PipelineStage::query()
        .filter(
            PipelineStage::workspace_id.eq(workspace_id)
                & PipelineStage::id.eq(stage_id)
                & PipelineStage::archived_at.is_null(),
        )
        .first()
        .await?
    else {
        invalid!(stage_id => "Pick a stage in this workspace.");
    };

    let mut outcome = BulkOutcome::default();
    let rows = live_deals(workspace_id, ids).await?;
    outcome.missing(ids.len(), rows.len());
    for deal in rows {
        if deal.status != DealStatus::Open {
            outcome.skip("closed deals stay where they closed.");
            continue;
        }
        deals::move_to_stage(deal, &stage, changer_id).await?;
        outcome.done += 1;
    }
    Ok(outcome)
}

pub async fn bulk_delete(workspace_id: Uuid, entity: Entity, ids: &[Uuid]) -> laravel::Result<BulkOutcome> {
    let mut outcome = BulkOutcome::default();
    let now = laravel::now().timestamp();
    match entity {
        Entity::Deal => {
            let rows = live_deals(workspace_id, ids).await?;
            outcome.missing(ids.len(), rows.len());
            for mut deal in rows {
                deals::void_unpaid_commissions(&deal, now).await?;
                update!(deal { deleted_at: now }).await?;
                outcome.done += 1;
            }
        }
        Entity::Contact => {
            let rows = Contact::query()
                .filter(Contact::workspace_id.eq(workspace_id) & Contact::id.is_in(ids) & Contact::is_live())
                .get()
                .await?;
            outcome.missing(ids.len(), rows.len());
            for mut contact in rows {
                if has_open_deals(workspace_id, "contact_id", contact.id).await? {
                    outcome.skip("they are the contact on open deals.");
                    continue;
                }
                update!(contact { deleted_at: now }).await?;
                outcome.done += 1;
            }
        }
        Entity::Company => {
            let rows = Company::query()
                .filter(Company::workspace_id.eq(workspace_id) & Company::id.is_in(ids) & Company::is_live())
                .get()
                .await?;
            outcome.missing(ids.len(), rows.len());
            for mut company in rows {
                if has_open_deals(workspace_id, "company_id", company.id).await? {
                    outcome.skip("they still have open deals.");
                    continue;
                }
                update!(company { deleted_at: now }).await?;
                outcome.done += 1;
            }
        }
        _ => {
            let rows = Partner::query()
                .filter(Partner::workspace_id.eq(workspace_id) & Partner::id.is_in(ids) & Partner::is_live())
                .get()
                .await?;
            outcome.missing(ids.len(), rows.len());
            for mut partner in rows {
                let unpaid = Commission::query()
                    .filter(Commission::workspace_id.eq(workspace_id) & Commission::partner_id.eq(partner.id))
                    .filter(Commission::is_unpaid())
                    .exists()
                    .await?;
                if unpaid || has_open_deals(workspace_id, "partner_id", partner.id).await? {
                    outcome.skip("they still have open deals or unpaid commission.");
                    continue;
                }
                update!(partner { deleted_at: now }).await?;
                outcome.done += 1;
            }
        }
    }
    Ok(outcome)
}

async fn live_deals(workspace_id: Uuid, ids: &[Uuid]) -> laravel::Result<Vec<Deal>> {
    Deal::query()
        .filter(Deal::workspace_id.eq(workspace_id) & Deal::id.is_in(ids) & Deal::is_live())
        .get()
        .await
}

async fn has_open_deals(workspace_id: Uuid, column: &str, id: Uuid) -> laravel::Result<bool> {
    Deal::query()
        .filter(Deal::workspace_id.eq(workspace_id) & Deal::is_open())
        .filter(db::col(column).eq(id))
        .exists()
        .await
}

pub const RESTORABLE: [Entity; 9] = [
    Entity::Deal,
    Entity::Company,
    Entity::Contact,
    Entity::Partner,
    Entity::Activity,
    Entity::Team,
    Entity::Automation,
    Entity::Sequence,
    Entity::Object,
];

const MANAGED_SETTINGS: [Entity; 3] = [Entity::Team, Entity::Automation, Entity::Sequence];

pub const STOPPED_BY_DELETION: &str = "The sequence was deleted.";

fn trashed_name(entity: Entity) -> &'static str {
    match entity {
        Entity::Deal => "r.title",
        Entity::Contact => "concat_ws(' ', r.first_name, r.last_name)",
        Entity::Activity => "r.subject",
        _ => "r.name",
    }
}

fn restore_parents(entity: Entity) -> &'static [Entity] {
    match entity {
        Entity::Deal => &[Entity::Company, Entity::Contact, Entity::Partner],
        Entity::Object => &[Entity::Company, Entity::Contact, Entity::Deal],
        Entity::Contact => &[Entity::Company, Entity::Partner],
        Entity::Activity => &[
            Entity::Deal,
            Entity::Company,
            Entity::Contact,
            Entity::Partner,
            Entity::Object,
        ],
        _ => &[],
    }
}

fn owner_column(entity: Entity) -> Option<&'static str> {
    match entity {
        Entity::Activity => Some("assignee_id"),
        Entity::Team | Entity::Automation | Entity::Sequence => None,
        _ => Some("owner_id"),
    }
}

fn trashed_clause(entity: Entity) -> String {
    if MANAGED_SETTINGS.contains(&entity) {
        return "r.deleted_at IS NOT NULL".to_owned();
    }
    let name = entity.as_str();
    let gone = format!(
        "r.deleted_at IS NOT NULL
         AND NOT EXISTS (SELECT 1 FROM record_events e WHERE e.workspace_id = r.workspace_id AND e.entity = '{name}'
             AND e.record_id = r.id AND e.type IN ('{name}.merged_into', '{name}.erased'))"
    );
    if entity == Entity::Object {
        return gone;
    }
    format!(
        "{gone}
         AND NOT EXISTS (SELECT 1 FROM imports i WHERE i.workspace_id = r.workspace_id AND i.id = r.import_id
             AND i.undone_at IS NOT NULL)"
    )
}

#[derive(Clone, Debug, Serialize, FromRow)]
pub struct Trashed {
    pub entity: String,
    pub id: Uuid,
    pub name: String,
    pub deleted_at: Timestamp,
    pub deleter_id: Option<Uuid>,
    pub deleter_name: Option<String>,
}

pub async fn trash(workspace_id: Uuid, deleter_id: Option<Uuid>) -> laravel::Result<Vec<Trashed>> {
    let mut all = Vec::new();
    for entity in RESTORABLE {
        if deleter_id.is_some() && MANAGED_SETTINGS.contains(&entity) {
            continue;
        }
        let rows = sql(format!(
            "SELECT * FROM (
                SELECT $1::varchar AS entity, r.id, {name} AS name, r.deleted_at, d.actor_id AS deleter_id,
                    u.name AS deleter_name
                FROM {table} r
                LEFT JOIN LATERAL (SELECT e.actor_id FROM record_events e
                    WHERE e.workspace_id = r.workspace_id AND e.entity = $1 AND e.record_id = r.id AND e.type = $2
                    ORDER BY e.occurred_at DESC, e.id DESC LIMIT 1) d ON true
                LEFT JOIN users u ON u.id = d.actor_id
                WHERE r.workspace_id = $3 AND {clause}) trashed
             WHERE $4::uuid IS NULL OR deleter_id = $4::uuid
             ORDER BY deleted_at DESC, id DESC LIMIT 200",
            name = trashed_name(entity),
            table = entity.table(),
            clause = trashed_clause(entity),
        ))?
        .bind(entity.as_str())
        .bind(format!("{}.deleted", entity.as_str()))
        .bind(workspace_id)
        .bind(deleter_id)
        .select_as::<Trashed>()
        .await?;
        all.extend(rows);
    }
    all.sort_by_key(|trashed| std::cmp::Reverse(trashed.deleted_at));
    Ok(all)
}

pub async fn restore(
    workspace_id: Uuid,
    entity: Entity,
    id: Uuid,
    restorer_id: Uuid,
    anyone: bool,
) -> laravel::Result<()> {
    if !RESTORABLE.contains(&entity) || (!anyone && MANAGED_SETTINGS.contains(&entity)) {
        return Err(laravel::abort(404));
    }

    let found = sql(format!(
        "SELECT $1::varchar AS entity, r.id, {name} AS name, r.deleted_at,
            (SELECT e.actor_id FROM record_events e WHERE e.workspace_id = r.workspace_id AND e.entity = $1
                AND e.record_id = r.id AND e.type = $2 ORDER BY e.occurred_at DESC, e.id DESC LIMIT 1) AS deleter_id,
            NULL::varchar AS deleter_name
         FROM {table} r WHERE r.workspace_id = $3 AND r.id = $4 AND {clause}",
        name = trashed_name(entity),
        table = entity.table(),
        clause = trashed_clause(entity),
    ))?
    .bind(entity.as_str())
    .bind(format!("{}.deleted", entity.as_str()))
    .bind(workspace_id)
    .bind(id)
    .select_one_as::<Trashed>()
    .await?;
    let Some(found) = found.filter(|found| anyone || found.deleter_id == Some(restorer_id)) else {
        return Err(laravel::abort(404));
    };

    let mut change = restore_links(workspace_id, entity, id).await?;

    if let Some(column) = owner_column(entity) {
        let owner = sql(format!(
            "SELECT {column} FROM {} WHERE workspace_id = $1 AND id = $2",
            entity.table()
        ))?
        .bind(workspace_id)
        .bind(id)
        .scalar::<Option<Uuid>>()
        .await?
        .flatten();
        if let Some(owner) = owner {
            let seated = Membership::query()
                .filter(Membership::workspace_id.eq(workspace_id) & Membership::user_id.eq(owner))
                .filter(Membership::is_live())
                .exists()
                .await?;
            if !seated {
                change.push((column, Some(restorer_id)));
            }
        }
    }

    if entity == Entity::Team {
        let taken = Team::query()
            .filter(Team::workspace_id.eq(workspace_id) & Team::deleted_at.is_null())
            .filter({
                let name = &found.name;
                db::raw!("lower(name) = lower({name})")
            })
            .exists()
            .await?;
        if taken {
            invalid!(record => format!("Another team is called {}. Rename it, then restore this one.", found.name));
        }
    }

    restore_row(workspace_id, entity, id, &found.deleted_at, &change).await?;

    match entity {
        Entity::Deal => restore_deal(workspace_id, id, found.deleted_at, restorer_id).await,
        Entity::Sequence => restore_sequence(workspace_id, id).await,
        _ => Ok(()),
    }
}

async fn restore_links(
    workspace_id: Uuid,
    entity: Entity,
    id: Uuid,
) -> laravel::Result<Vec<(&'static str, Option<Uuid>)>> {
    #[derive(FromRow)]
    struct Linked {
        name: String,
        deleted: bool,
        gone: bool,
    }

    let mut change = Vec::new();
    for parent in restore_parents(entity) {
        let column: &'static str = match parent {
            Entity::Company => "company_id",
            Entity::Contact => "contact_id",
            Entity::Partner => "partner_id",
            Entity::Deal => "deal_id",
            _ => "object_id",
        };
        let linked = sql(format!(
            "SELECT {name} AS name, r.deleted_at IS NOT NULL AS deleted,
                r.deleted_at IS NOT NULL AND NOT ({clause}) AS gone
             FROM {parent_table} r JOIN {table} c ON c.workspace_id = r.workspace_id AND c.{column} = r.id
             WHERE c.workspace_id = $1 AND c.id = $2",
            name = trashed_name(*parent),
            clause = trashed_clause(*parent),
            parent_table = parent.table(),
            table = entity.table(),
        ))?
        .bind(workspace_id)
        .bind(id)
        .select_one_as::<Linked>()
        .await?;
        let Some(linked) = linked.filter(|linked| linked.deleted) else {
            continue;
        };
        if linked.gone {
            change.push((column, None));
            continue;
        }
        invalid!(record => format!("Restore the {} {} first.", parent.as_str(), linked.name));
    }
    Ok(change)
}

async fn restore_row(
    workspace_id: Uuid,
    entity: Entity,
    id: Uuid,
    deleted_at: &Timestamp,
    change: &[(&'static str, Option<Uuid>)],
) -> laravel::Result<()> {
    let mut assignments = vec!["deleted_at = NULL".to_owned(), "updated_at = $3".to_owned()];
    let mut query_changes = vec![Change::new("deleted_at", events::text(&deleted_at.into()), None)];
    for (index, (column, value)) in change.iter().enumerate() {
        assignments.push(format!("{column} = ${}", index + 4));
        query_changes.push(Change::new(column, None, value.map(|value| value.to_string())));
    }
    let mut query = sql(format!(
        "UPDATE {} SET {} WHERE workspace_id = $1 AND id = $2 AND deleted_at IS NOT NULL",
        entity.table(),
        assignments.join(", ")
    ))?
    .bind(workspace_id)
    .bind(id)
    .bind(laravel::now().timestamp());
    for (_, value) in change {
        query = query.bind(*value);
    }
    if query.update().await? == 0 {
        return Err(laravel::abort(404));
    }

    events::record(workspace_id, entity, id, "restored", query_changes).await
}

async fn restore_deal(workspace_id: Uuid, id: Uuid, deleted_at: Timestamp, restorer_id: Uuid) -> laravel::Result<()> {
    let deal = Deal::query()
        .filter(Deal::workspace_id.eq(workspace_id) & Deal::id.eq(id))
        .first_or_fail()
        .await?;

    if deal.status == DealStatus::Won {
        let voided = Commission::query()
            .filter(Commission::workspace_id.eq(workspace_id) & Commission::deal_id.eq(deal.id))
            .filter(Commission::status.eq(CommissionStatus::Void) & Commission::voided_at.eq(deleted_at))
            .get()
            .await?;
        for mut commission in voided {
            let status = if commission.approved_at.is_some() {
                CommissionStatus::Approved
            } else {
                CommissionStatus::Accrued
            };
            update!(commission {
                status: status,
                voided_at: None::<Timestamp>,
            })
            .await?;
        }
    }

    if deal.status != DealStatus::Open {
        return Ok(());
    }

    let stage = PipelineStage::query()
        .filter(PipelineStage::workspace_id.eq(workspace_id) & PipelineStage::archived_at.is_null())
        .filter(db::raw!(
            "EXISTS (SELECT 1 FROM pipelines p WHERE p.workspace_id = pipeline_stages.workspace_id
                AND p.id = pipeline_stages.pipeline_id AND p.archived_at IS NULL)"
        ))
        .order_by({
            let stage_id = deal.pipeline_stage_id;
            db::raw!("id = {stage_id}").desc()
        })
        .order_by({
            let pipeline_id = deal.pipeline_id;
            db::raw!("pipeline_id = {pipeline_id}").desc()
        })
        .order_by(db::raw!(
            "(SELECT p.position FROM pipelines p WHERE p.workspace_id = pipeline_stages.workspace_id
                AND p.id = pipeline_stages.pipeline_id)"
        ))
        .order_by(PipelineStage::position)
        .order_by(PipelineStage::id)
        .first_or_fail()
        .await?;
    deals::move_to_stage(deal, &stage, restorer_id).await?;
    Ok(())
}

async fn restore_sequence(workspace_id: Uuid, id: Uuid) -> laravel::Result<()> {
    let sequence = Sequence::query()
        .filter(Sequence::workspace_id.eq(workspace_id) & Sequence::id.eq(id))
        .first_or_fail()
        .await?;
    if !sequence.active {
        return Ok(());
    }
    let now = laravel::now().timestamp();
    db::query!(
        "UPDATE sequence_enrollments e SET status = 'active', next_run_at = {now}, stopped_reason = NULL, updated_at = {now}
         WHERE e.workspace_id = {workspace_id} AND e.sequence_id = {id} AND e.status = 'stopped'
           AND e.stopped_reason = {STOPPED_BY_DELETION}
           AND NOT EXISTS (SELECT 1 FROM sequence_enrollments live WHERE live.workspace_id = e.workspace_id
               AND live.sequence_id = e.sequence_id AND live.contact_id = e.contact_id AND live.status = 'active')"
    )
    .statement()
    .await?;
    Ok(())
}
