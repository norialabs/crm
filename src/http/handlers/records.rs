use std::collections::{BTreeMap, HashMap};

use laravel::db::{self, FromRow, col};
use laravel::http::UploadedFile;
use laravel::inertia::{self, Page, props};
use laravel::model::{create, update};
use laravel::numeric::Decimal;
use laravel::prelude::*;
use laravel::storage::{self, FileResponse};
use laravel::str::Uuid;
use laravel::time::Timestamp;
use laravel::time::civil::Date;
use laravel::validation::invalid;
use regex::Regex;
use serde::{Deserialize, Serialize};

use crate::actions::leads::{self, Score};
use crate::actions::records::{self as trash, BulkOutcome, Trashed, sql};
use crate::events::{self, Change};
use crate::http::handlers::accounts::ensure_member;
use crate::http::handlers::lookups::containing;
use crate::models::{
    ActionStatus, AgentAction, Attachment, CustomField, CustomFieldOption, CustomFieldValue, Entity, FieldKind,
    Insight, Message, Object, ObjectType, RecordEvent, RecordLink, SavedView, TAG_COLORS, Tag, Tagging,
};
use crate::money::{self, Money};
use crate::tenancy::Tenant;

#[derive(Clone, Debug, Serialize)]
pub struct FieldEntry {
    pub field: CustomField,
    pub values: Vec<String>,
    pub display: Option<String>,
}

#[derive(Serialize)]
pub struct Extras {
    pub fields: Vec<FieldEntry>,
    pub tags: Vec<Tag>,
    pub all_tags: Vec<Tag>,
    pub attachments: Vec<Attachment>,
    pub history: Vec<serde_json::Value>,
    pub messages: Vec<Message>,
    pub summary: Option<Insight>,
    pub health: Option<Insight>,
    pub suggestions: Vec<Suggestion>,
    pub links: Vec<Link>,
    pub score: Option<Score>,
    pub fit: Option<Insight>,
    pub retro: Option<Insight>,
}

#[derive(Serialize)]
pub struct Suggestion {
    pub id: Uuid,
    pub tool: String,
    pub summary: String,
    pub status: ActionStatus,
    pub path: Option<String>,
    pub undoable: bool,
    pub error: Option<String>,
    pub created_at: Timestamp,
}

#[derive(Serialize, FromRow)]
pub struct Link {
    pub user_id: Uuid,
    pub name: String,
    pub touches: i64,
    pub last_at: Timestamp,
    pub score: f64,
    pub strength: String,
}

#[derive(Serialize)]
pub struct ListExtras {
    pub views: Vec<SavedView>,
    pub tags: Vec<Tag>,
    pub fields: Vec<CustomField>,
    pub row_tags: HashMap<String, Vec<Tag>>,
}

pub async fn load(tenant: &Tenant, entity: Entity, id: Uuid) -> laravel::Result<Extras> {
    let workspace_id = tenant.workspace_id;
    let column = entity.column();

    let attachments = Attachment::query()
        .with(Attachment::uploader)
        .filter(Attachment::workspace_id.eq(workspace_id) & Attachment::is_live())
        .filter(col(column).eq(id))
        .order_by(Attachment::created_at.desc())
        .order_by(Attachment::id.desc())
        .get()
        .await?;

    let mut messages = Vec::new();
    if entity.is_linkable() {
        messages = Message::query()
            .with(Message::user)
            .filter(Message::workspace_id.eq(workspace_id) & Message::deleted_at.is_null())
            .filter(col(column).eq(id))
            .when(!tenant.partners, |query| {
                query.filter(db::raw!(
                    "(partner_id IS NULL OR deal_id IS NOT NULL OR contact_id IS NOT NULL OR company_id IS NOT NULL)"
                ))
            })
            .order_by(Message::sent_at.desc())
            .order_by(Message::id.desc())
            .limit(100)
            .get()
            .await?;
        if !tenant.partners {
            for message in &mut messages {
                message.partner_id = None;
            }
        }
    }

    let mut insights: BTreeMap<String, Insight> = Insight::query()
        .filter(Insight::workspace_id.eq(workspace_id))
        .filter(Insight::kind.is_in(["summary", "health", "qualification", "retro"]))
        .filter(col(column).eq(id))
        .get()
        .await?
        .into_iter()
        .map(|insight| (insight.kind.clone(), insight))
        .collect();

    let history = RecordEvent::query()
        .with(RecordEvent::actor)
        .with(RecordEvent::changes)
        .filter(RecordEvent::workspace_id.eq(workspace_id) & RecordEvent::entity.eq(entity))
        .filter(RecordEvent::record_id.eq(id))
        .order_by(RecordEvent::occurred_at.desc())
        .order_by(RecordEvent::id.desc())
        .limit(100)
        .get()
        .await?;

    Ok(Extras {
        fields: field_entries(tenant, entity, id).await?,
        tags: record_tags(tenant, entity, id).await?,
        all_tags: tags(tenant).await?,
        attachments,
        history: visible_history(history, tenant.partners)?,
        messages,
        summary: insights.remove("summary"),
        health: insights.remove("health"),
        suggestions: suggestions_for(tenant, entity, id).await?,
        links: strongest(tenant, entity, id).await?,
        score: leads::score_of(workspace_id, entity, id).await?,
        fit: insights.remove("qualification"),
        retro: insights.remove("retro"),
    })
}

fn visible_history(history: Vec<RecordEvent>, partners: bool) -> laravel::Result<Vec<serde_json::Value>> {
    let mut kept = Vec::with_capacity(history.len());
    for event in history {
        let mut value = serde_json::to_value(&event)?;
        if !partners && let Some(changes) = value.get_mut("changes").and_then(|changes| changes.as_array_mut()) {
            let had_changes = !changes.is_empty();
            changes.retain(|change| change["field"] != "partner_id");
            if had_changes && changes.is_empty() {
                continue;
            }
        }
        kept.push(value);
    }
    Ok(kept)
}

async fn suggestions_for(tenant: &Tenant, entity: Entity, id: Uuid) -> laravel::Result<Vec<Suggestion>> {
    let about = serde_json::json!({ "id": id, "entity": entity.as_str() }).to_string();
    let keyed = serde_json::json!({ entity.column(): id }).to_string();
    let rows = AgentAction::query()
        .filter(AgentAction::workspace_id.eq(tenant.workspace_id) & AgentAction::requester_id.eq(tenant.user_id))
        .filter(AgentAction::status.eq(ActionStatus::Proposed))
        .filter(db::raw!(
            "((entity = {entity} AND record_id = {id}) OR arguments @> {about}::jsonb OR arguments @> {keyed}::jsonb)"
        ))
        .order_by(AgentAction::created_at.desc())
        .order_by(AgentAction::id.desc())
        .limit(20)
        .get()
        .await?;

    Ok(rows
        .into_iter()
        .map(|row| Suggestion {
            id: row.id,
            tool: row.tool,
            summary: row.summary,
            status: row.status,
            path: None,
            undoable: false,
            error: row.error,
            created_at: row.created_at,
        })
        .collect())
}

pub async fn strongest(tenant: &Tenant, entity: Entity, id: Uuid) -> laravel::Result<Vec<Link>> {
    let touching = |first: usize| match entity {
        Entity::Contact => Some(format!("x.contact_id = ${first}")),
        Entity::Deal => Some(format!("x.deal_id = ${first}")),
        Entity::Company => Some(format!(
            "(x.company_id = ${first} OR x.contact_id IN (SELECT c.id FROM contacts c
                WHERE c.workspace_id = x.workspace_id AND c.company_id = ${first}))"
        )),
        _ => None,
    };
    let (Some(messages), Some(activities)) = (touching(4), touching(4)) else {
        return Ok(Vec::new());
    };

    let now = laravel::now().timestamp();
    let since = laravel::now().saturating_sub(180.days()).timestamp();
    let mut links = sql(format!(
        "SELECT u.id AS user_id, u.name, count(*)::bigint AS touches, max(t.at) AS last_at,
            sum(exp(-extract(epoch FROM ($1 - t.at)) / 86400 / 30))::float8 AS score, '' AS strength
         FROM (
            SELECT x.user_id AS who, x.sent_at AS at FROM messages x
            WHERE x.workspace_id = $2 AND x.deleted_at IS NULL AND x.user_id IS NOT NULL AND x.sent_at >= $3
              AND {messages}
            UNION ALL
            SELECT coalesce(x.assignee_id, x.creator_id), coalesce(x.completed_at, x.due_at, x.created_at)
            FROM activities x
            WHERE x.workspace_id = $2 AND x.deleted_at IS NULL AND x.kind IN ('call', 'meeting', 'email', 'note')
              AND coalesce(x.completed_at, x.due_at, x.created_at) BETWEEN $3 AND $1 AND {activities}
         ) t JOIN users u ON u.id = t.who
         GROUP BY u.id, u.name ORDER BY score DESC, u.id LIMIT 3"
    ))?
    .bind(now)
    .bind(tenant.workspace_id)
    .bind(since)
    .bind(id)
    .select_as::<Link>()
    .await?;

    for link in &mut links {
        link.strength = match link.score {
            score if score >= 3.0 => "strong",
            score if score >= 1.0 => "steady",
            _ => "faint",
        }
        .to_owned();
    }
    Ok(links)
}

pub async fn tags(tenant: &Tenant) -> laravel::Result<Vec<Tag>> {
    Tag::query()
        .filter(Tag::workspace_id.eq(tenant.workspace_id) & Tag::is_live())
        .order_by(Tag::name)
        .get()
        .await
}

pub async fn tags_by_record(
    tenant: &Tenant,
    entity: Entity,
    ids: &[Uuid],
) -> laravel::Result<HashMap<String, Vec<Tag>>> {
    let mut tagged: HashMap<String, Vec<Tag>> = HashMap::new();
    if ids.is_empty() {
        return Ok(tagged);
    }

    let taggings = Tagging::query()
        .with(Tagging::tag)
        .filter(Tagging::workspace_id.eq(tenant.workspace_id))
        .filter(col(entity.column()).is_in(ids))
        .get()
        .await?;

    for tagging in taggings {
        let tag = &*tagging.tag;
        if tag.deleted_at.is_some() {
            continue;
        }
        let link = RecordLink {
            deal_id: tagging.deal_id,
            company_id: tagging.company_id,
            contact_id: tagging.contact_id,
            partner_id: tagging.partner_id,
            object_id: tagging.object_id,
        };
        if let Some((_, id)) = link.parent() {
            tagged.entry(id.to_string()).or_default().push(tag.clone());
        }
    }
    Ok(tagged)
}

pub async fn views(tenant: &Tenant, entity: Entity) -> laravel::Result<Vec<SavedView>> {
    SavedView::query()
        .filter(SavedView::workspace_id.eq(tenant.workspace_id) & SavedView::entity.eq(entity))
        .filter(SavedView::owner_id.eq(tenant.user_id) | SavedView::shared.eq(true))
        .order_by(SavedView::name)
        .order_by(SavedView::id)
        .get()
        .await
}

pub fn narrowed(
    entity: Entity,
    workspace_id: Uuid,
    tag: Option<Uuid>,
    field: Option<Uuid>,
    value: Option<&str>,
) -> Vec<db::Condition> {
    let column = entity.column();
    let mut conditions = Vec::new();
    if let Some(tag) = tag {
        let tagged = db::table("taggings")
            .select([column])
            .filter(col("workspace_id").eq(workspace_id) & col("tag_id").eq(tag) & !col(column).is_null());
        conditions.push(col("id").is_in(tagged));
    }
    if let (Some(field), Some(value)) = (field, value.map(str::trim).filter(|value| !value.is_empty())) {
        let pattern = containing(value);
        let lower = value.to_lowercase();
        let qualified = format!("v.{column}");
        let matching = db::table("custom_field_values as v")
            .left_join(
                "custom_field_options as o",
                col("o.workspace_id").eq(col("v.workspace_id")) & col("o.id").eq(col("v.option_id")),
            )
            .select([qualified.as_str()])
            .filter(col("v.workspace_id").eq(workspace_id) & col("v.custom_field_id").eq(field))
            .filter(!col(&qualified).is_null())
            .filter(db::raw!(
                "(v.text_value ILIKE {pattern} OR o.label ILIKE {value} OR v.option_id::text = {value}
                    OR v.number_value::text = {value} OR v.minor_value::text = {value}
                    OR v.date_value::text = {value} OR v.boolean_value::text = {lower})"
            ));
        conditions.push(col("id").is_in(matching));
    }
    conditions
}

pub async fn load_list(tenant: &Tenant, entity: Entity, row_ids: &[Uuid]) -> laravel::Result<ListExtras> {
    Ok(ListExtras {
        views: views(tenant, entity).await?,
        tags: tags(tenant).await?,
        fields: active_fields(tenant, entity, None).await?,
        row_tags: tags_by_record(tenant, entity, row_ids).await?,
    })
}

pub async fn active_fields(
    tenant: &Tenant,
    entity: Entity,
    object_type_id: Option<Uuid>,
) -> laravel::Result<Vec<CustomField>> {
    let typed = match object_type_id {
        Some(type_id) => CustomField::object_type_id.eq(type_id),
        None => CustomField::object_type_id.is_null(),
    };
    CustomField::query()
        .with(CustomField::options.query(|options| {
            options
                .filter(CustomFieldOption::is_active())
                .order_by(CustomFieldOption::position)
                .order_by(CustomFieldOption::id)
        }))
        .filter(CustomField::workspace_id.eq(tenant.workspace_id) & CustomField::entity.eq(entity))
        .filter(typed & CustomField::is_active())
        .order_by(CustomField::position)
        .order_by(CustomField::id)
        .get()
        .await
}

async fn fields_for(tenant: &Tenant, entity: Entity, id: Uuid) -> laravel::Result<Vec<CustomField>> {
    if entity != Entity::Object {
        return active_fields(tenant, entity, None).await;
    }
    let workspace_id = tenant.workspace_id;
    let type_id = db::query!("SELECT object_type_id FROM objects WHERE workspace_id = {workspace_id} AND id = {id}")
        .scalar::<Uuid>()
        .await?
        .ok_or_else(|| laravel::abort(404))?;
    active_fields(tenant, entity, Some(type_id)).await
}

pub async fn show_fields(tenant: Tenant) -> laravel::Result<Page> {
    let (fields, tags) = tenant
        .scope(async || {
            let fields = CustomField::query()
                .with(CustomField::options.query(|options| {
                    options
                        .filter(CustomFieldOption::is_active())
                        .order_by(CustomFieldOption::position)
                        .order_by(CustomFieldOption::id)
                }))
                .filter(CustomField::workspace_id.eq(tenant.workspace_id) & CustomField::is_active())
                .order_by(CustomField::entity)
                .order_by(CustomField::position)
                .order_by(CustomField::id)
                .get()
                .await?;
            Ok((fields, tags(&tenant).await?))
        })
        .await?;
    let kinds = FieldKind::ALL;
    let colors = TAG_COLORS;
    let can_manage = tenant.role.can_manage_workspace();
    Ok(inertia::render(
        "settings/Fields",
        props! { fields, tags, kinds, colors, can_manage },
    ))
}

#[laravel::input]
#[validate(authenticated)]
pub struct NewField {
    pub entity: Entity,
    #[serde(default)]
    pub object_type_id: Option<Uuid>,
    #[validate(required, max_length(128))]
    pub label: String,
    pub kind: FieldKind,
    #[serde(default)]
    #[validate(max_items(100), each(max_length(128)))]
    pub options: Vec<String>,
}

#[laravel::input]
#[validate(authenticated)]
pub struct FieldChange {
    #[validate(required, max_length(128))]
    label: String,
    #[serde(default)]
    #[validate(max_items(100), each(max_length(128)))]
    options: Vec<String>,
    #[validate(min_value(0), max_value(10000))]
    position: Option<i32>,
}

#[derive(Deserialize)]
pub struct FieldParams {
    field: Uuid,
}

pub async fn create_field(tenant: &Tenant, mut form: NewField) -> laravel::Result<CustomField> {
    if !matches!(
        form.entity,
        Entity::Deal | Entity::Company | Entity::Contact | Entity::Partner | Entity::Object
    ) {
        invalid!(entity => "Pick what this field is for.");
    }
    let options = clean_options(&form.options);
    if form.kind.has_options() && options.is_empty() {
        invalid!(options => "List at least one choice.");
    }

    tenant
        .scope(async || {
            let workspace_id = tenant.workspace_id;
            if form.entity == Entity::Object {
                let Some(type_id) = form.object_type_id else {
                    invalid!(object_type_id => "Pick which kind of record this field is for.");
                };
                let known = ObjectType::query()
                    .filter(ObjectType::workspace_id.eq(workspace_id) & ObjectType::id.eq(type_id))
                    .exists()
                    .await?;
                if !known {
                    invalid!(object_type_id => "That kind of record is not in this workspace.");
                }
            } else {
                form.object_type_id = None;
            }

            let key = free_key(tenant, form.entity, form.object_type_id, &form.label).await?;
            let count = CustomField::query()
                .filter(CustomField::workspace_id.eq(workspace_id) & CustomField::entity.eq(form.entity))
                .count()
                .await?;
            let field = create!(CustomField {
                workspace_id,
                object_type_id: form.object_type_id,
                entity: form.entity,
                key,
                label: form.label.trim(),
                kind: form.kind,
                position: i32::try_from(count).unwrap_or(i32::MAX),
            })
            .await?;

            if field.kind.has_options() {
                sync_options(tenant, &field, &options).await?;
            }
            Ok(field)
        })
        .await
}

pub async fn store_field(tenant: Tenant, Valid(form): Valid<NewField>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    create_field(&tenant, form).await?;
    inertia::flash("toast", "Field added.")?;
    Ok(Redirect::back())
}

pub async fn update_field(
    tenant: Tenant,
    Params(params): Params<FieldParams>,
    Valid(form): Valid<FieldChange>,
) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            let mut field = find_field(&tenant, params.field).await?;
            let options = clean_options(&form.options);
            if field.kind.has_options() && options.is_empty() {
                invalid!(options => "List at least one choice.");
            }
            let position = form.position.unwrap_or(field.position);
            update!(field {
                label: form.label.trim(),
                position: position,
            })
            .await?;
            if field.kind.has_options() {
                sync_options(&tenant, &field, &options).await?;
            }
            Ok(())
        })
        .await?;
    inertia::flash("toast", "Field saved.")?;
    Ok(Redirect::back())
}

pub async fn destroy_field(tenant: Tenant, Params(params): Params<FieldParams>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            let mut field = find_field(&tenant, params.field).await?;
            update!(field {
                archived_at: laravel::now()
            })
            .await
        })
        .await?;
    inertia::flash("toast", "Field archived. Its values are kept.")?;
    Ok(Redirect::back())
}

#[derive(Deserialize)]
pub struct RecordParams {
    entity: String,
    record: Uuid,
}

impl RecordParams {
    fn resolve(&self, tenant: &Tenant) -> laravel::Result<(Entity, Uuid)> {
        match Entity::parse(&self.entity) {
            Some(entity) if entity.is_attachable() && tenant.offers(entity) => Ok((entity, self.record)),
            _ => Err(laravel::abort(404)),
        }
    }
}

#[laravel::input]
#[validate(authenticated)]
pub struct FieldValues {
    #[serde(default)]
    values: BTreeMap<String, Vec<String>>,
}

pub async fn update_values(
    tenant: Tenant,
    Params(params): Params<RecordParams>,
    Valid(form): Valid<FieldValues>,
) -> laravel::Result<Redirect> {
    let (entity, id) = params.resolve(&tenant)?;
    if form.values.len() > 200 || form.values.values().any(|values| values.len() > 100) {
        invalid!(values => "Too many values.");
    }
    tenant
        .scope(async || {
            ensure_record(&tenant, entity, id).await?;
            save_values(&tenant, entity, id, &form.values).await
        })
        .await?;
    inertia::flash("toast", "Details saved.")?;
    Ok(Redirect::back())
}

pub async fn save_values(
    tenant: &Tenant,
    entity: Entity,
    id: Uuid,
    submitted: &BTreeMap<String, Vec<String>>,
) -> laravel::Result<()> {
    let fields = fields_for(tenant, entity, id).await?;
    let before = field_entries(tenant, entity, id).await?;
    let shown: HashMap<Uuid, Option<String>> = before
        .into_iter()
        .map(|entry| (entry.field.id, entry.display))
        .collect();

    let mut changes = Vec::new();
    for (key, values) in submitted {
        let Some(field) = fields.iter().find(|field| field.id.to_string() == *key) else {
            invalid!(format!("values.{key}") => "This field is not in use.");
        };
        let (rows, display) = match parse_values(tenant, field, entity, id, values) {
            Ok(parsed) => parsed,
            Err(message) => invalid!(format!("values.{key}") => message),
        };

        let (workspace_id, field_id, column) = (tenant.workspace_id, field.id, entity.column());
        sql(format!(
            "DELETE FROM custom_field_values WHERE workspace_id = $1 AND custom_field_id = $2 AND {column} = $3"
        ))?
        .bind(workspace_id)
        .bind(field_id)
        .bind(id)
        .statement()
        .await?;
        for row in rows {
            create!(CustomFieldValue {
                workspace_id,
                custom_field_id: field_id,
                deal_id: row.link.deal_id,
                company_id: row.link.company_id,
                contact_id: row.link.contact_id,
                partner_id: row.link.partner_id,
                object_id: row.link.object_id,
                text_value: row.text,
                number_value: row.number,
                minor_value: row.minor,
                date_value: row.date,
                boolean_value: row.boolean,
                option_id: row.option_id,
            })
            .await?;
        }

        let previous = shown.get(&field.id).cloned().flatten();
        if previous != display {
            changes.push(Change::new(&format!("field:{}", field.key), previous, display));
        }
    }

    if changes.is_empty() {
        return Ok(());
    }
    events::record(tenant.workspace_id, entity, id, "fields_changed", changes).await
}

pub async fn api_decorate(
    tenant: &Tenant,
    entity: Entity,
    id: Uuid,
    fields: &HashMap<String, Vec<String>>,
    tags: Option<&[String]>,
) -> laravel::Result<()> {
    if fields.len() > 200 || fields.values().any(|values| values.len() > 100) {
        invalid!(fields => "Too many custom field values.");
    }
    if let Some(tags) = tags
        && (tags.len() > 50 || tags.iter().any(|tag| tag.chars().count() > 64))
    {
        invalid!(tags => "Too many tags or a tag name is too long.");
    }
    if !fields.is_empty() {
        let type_id = if entity == Entity::Object {
            Some(
                Object::query()
                    .filter(Object::workspace_id.eq(tenant.workspace_id) & Object::id.eq(id) & Object::is_live())
                    .first_or_fail()
                    .await?
                    .object_type_id,
            )
        } else {
            None
        };
        let active = active_fields(tenant, entity, type_id).await?;
        let mut keyed = BTreeMap::new();
        for (key, values) in fields {
            let Some(field) = active
                .iter()
                .find(|field| field.id.to_string() == *key || field.key == *key)
            else {
                invalid!(format!("fields.{key}") => "This field is not in use.");
            };
            keyed.insert(field.id.to_string(), values.clone());
        }
        save_values(tenant, entity, id, &keyed).await?;
    }
    if let Some(tags) = tags {
        let mut wanted = Vec::with_capacity(tags.len());
        for name in tags.iter().map(|name| name.trim()).filter(|name| !name.is_empty()) {
            let tag = ensure_tag(tenant, name, "").await?;
            if !wanted.contains(&tag.id) {
                wanted.push(tag.id);
            }
        }
        set_tags(tenant, entity, id, &wanted).await?;
    }
    Ok(())
}

#[laravel::input]
#[validate(authenticated)]
pub struct NewTag {
    #[validate(required, max_length(64))]
    name: String,
    #[serde(default)]
    color: String,
}

#[derive(Deserialize)]
pub struct TagParams {
    tag: Uuid,
}

pub async fn store_tag(tenant: Tenant, Valid(form): Valid<NewTag>) -> laravel::Result<Redirect> {
    check_color(&form.color)?;
    tenant
        .scope(async || ensure_tag(&tenant, &form.name, &form.color).await)
        .await?;
    inertia::flash("toast", "Tag added.")?;
    Ok(Redirect::back())
}

pub async fn update_tag(
    tenant: Tenant,
    Params(params): Params<TagParams>,
    Valid(form): Valid<NewTag>,
) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    check_color(&form.color)?;
    tenant
        .scope(async || {
            let mut tag = find_tag(&tenant, params.tag).await?;
            ensure_tag_name_free(&tenant, &form.name, Some(tag.id)).await?;
            let color = if form.color.is_empty() {
                tag.color.clone()
            } else {
                form.color.clone()
            };
            update!(tag {
                name: form.name.trim(),
                color: color,
            })
            .await
        })
        .await?;
    inertia::flash("toast", "Tag saved.")?;
    Ok(Redirect::back())
}

pub async fn destroy_tag(tenant: Tenant, Params(params): Params<TagParams>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            let mut tag = find_tag(&tenant, params.tag).await?;
            let (workspace_id, tag_id) = (tenant.workspace_id, tag.id);
            db::query!("DELETE FROM taggings WHERE workspace_id = {workspace_id} AND tag_id = {tag_id}")
                .statement()
                .await?;
            update!(tag {
                deleted_at: laravel::now()
            })
            .await
        })
        .await?;
    inertia::flash("toast", "Tag deleted.")?;
    Ok(Redirect::back())
}

fn check_color(color: &str) -> laravel::Result<()> {
    if !color.is_empty() && !TAG_COLORS.contains(&color) {
        invalid!(color => "Pick one of the listed colors.");
    }
    Ok(())
}

#[laravel::input]
#[validate(authenticated)]
pub struct RecordTags {
    #[serde(default)]
    #[validate(max_items(50))]
    tag_ids: Vec<Uuid>,
    #[validate(max_length(64))]
    new_tag: Option<String>,
}

pub async fn update_tags(
    tenant: Tenant,
    Params(params): Params<RecordParams>,
    Valid(form): Valid<RecordTags>,
) -> laravel::Result<Redirect> {
    let (entity, id) = params.resolve(&tenant)?;
    tenant
        .scope(async || {
            ensure_record(&tenant, entity, id).await?;
            let mut wanted = distinct(&form.tag_ids);
            if let Some(name) = form.new_tag.as_deref().map(str::trim).filter(|name| !name.is_empty()) {
                let tag = ensure_tag(&tenant, name, "").await?;
                if !wanted.contains(&tag.id) {
                    wanted.push(tag.id);
                }
            }
            set_tags(&tenant, entity, id, &wanted).await
        })
        .await?;
    Ok(Redirect::back())
}

pub async fn set_tags(tenant: &Tenant, entity: Entity, id: Uuid, wanted: &[Uuid]) -> laravel::Result<()> {
    let current = record_tags(tenant, entity, id).await?;
    let names: HashMap<Uuid, String> = tags(tenant).await?.into_iter().map(|tag| (tag.id, tag.name)).collect();
    if wanted.iter().any(|tag_id| !names.contains_key(tag_id)) {
        invalid!(tag_ids => "Pick tags in this workspace.");
    }

    let have: Vec<Uuid> = current.iter().map(|tag| tag.id).collect();
    let (workspace_id, column) = (tenant.workspace_id, entity.column());
    for tag_id in have.iter().filter(|tag_id| !wanted.contains(tag_id)) {
        sql(format!(
            "DELETE FROM taggings WHERE workspace_id = $1 AND tag_id = $2 AND {column} = $3"
        ))?
        .bind(workspace_id)
        .bind(*tag_id)
        .bind(id)
        .statement()
        .await?;
    }
    for tag_id in wanted.iter().filter(|tag_id| !have.contains(tag_id)) {
        let link = RecordLink::to(entity, id);
        create!(Tagging {
            workspace_id,
            tag_id: *tag_id,
            deal_id: link.deal_id,
            company_id: link.company_id,
            contact_id: link.contact_id,
            partner_id: link.partner_id,
            object_id: link.object_id,
        })
        .await?;
    }

    let (before, after) = (tag_names(&have, &names), tag_names(wanted, &names));
    if before == after {
        return Ok(());
    }
    events::record(
        workspace_id,
        entity,
        id,
        "tags_changed",
        vec![Change::new("tags", before, after)],
    )
    .await
}

#[laravel::input]
#[validate(authenticated)]
pub struct NewAttachment {
    #[validate(required, file, max_kilobytes(25600))]
    file: UploadedFile,
}

#[derive(Deserialize)]
pub struct AttachmentParams {
    attachment: Uuid,
}

pub async fn store_attachment(
    tenant: Tenant,
    Params(params): Params<RecordParams>,
    Valid(form): Valid<NewAttachment>,
) -> laravel::Result<Redirect> {
    let (entity, id) = params.resolve(&tenant)?;
    tenant
        .scope(async || {
            ensure_record(&tenant, entity, id).await?;
            let path = form.file.store(format!("attachments/{}", tenant.workspace_id)).await?;
            let link = RecordLink::to(entity, id);
            let file_name: String = form.file.client_name().chars().take(256).collect();
            let content_type = form
                .file
                .content_type()
                .map(str::to_owned)
                .or_else(|| form.file.client_content_type().map(str::to_owned))
                .unwrap_or_else(|| "application/octet-stream".to_owned());
            create!(Attachment {
                workspace_id: tenant.workspace_id,
                deal_id: link.deal_id,
                company_id: link.company_id,
                contact_id: link.contact_id,
                partner_id: link.partner_id,
                object_id: link.object_id,
                file_name: &file_name,
                content_type,
                size_bytes: i64::try_from(form.file.size()).unwrap_or(i64::MAX),
                path,
                uploader_id: tenant.user_id,
            })
            .await?;
            events::record(
                tenant.workspace_id,
                entity,
                id,
                "attachment_added",
                vec![Change::new("attachment", None, Some(file_name))],
            )
            .await
        })
        .await?;
    inertia::flash("toast", "File attached.")?;
    Ok(Redirect::back())
}

pub async fn show_attachment(
    tenant: Tenant,
    Params(params): Params<AttachmentParams>,
) -> laravel::Result<FileResponse> {
    let attachment = tenant
        .scope(async || find_attachment(&tenant, params.attachment).await)
        .await?;
    Ok(storage::download(&attachment.path)?.name(&attachment.file_name))
}

pub async fn destroy_attachment(tenant: Tenant, Params(params): Params<AttachmentParams>) -> laravel::Result<Redirect> {
    tenant
        .scope(async || {
            let mut attachment = find_attachment(&tenant, params.attachment).await?;
            update!(attachment {
                deleted_at: laravel::now()
            })
            .await?;
            let Some((entity, record_id)) = attachment.parent() else {
                return Ok(());
            };
            events::record(
                tenant.workspace_id,
                entity,
                record_id,
                "attachment_removed",
                vec![Change::new("attachment", Some(attachment.file_name.clone()), None)],
            )
            .await
        })
        .await?;
    inertia::flash("toast", "File removed.")?;
    Ok(Redirect::back())
}

#[derive(Serialize)]
pub struct Hit {
    pub entity: String,
    pub id: Uuid,
    pub title: String,
    pub subtitle: Option<String>,
    pub url: String,
    pub score: f64,
    #[serde(rename = "match")]
    pub matched: String,
}

#[derive(FromRow)]
struct HitRow {
    entity: String,
    id: Uuid,
    title: String,
    subtitle: Option<String>,
    score: f64,
}

#[laravel::query]
pub struct SearchQuery {
    #[serde(default)]
    #[validate(max_length(128))]
    q: String,
    #[validate(min_value(1), max_value(50))]
    limit: Option<i64>,
}

pub async fn search(tenant: Tenant, Query(query): Query<SearchQuery>) -> laravel::Result<Json<serde_json::Value>> {
    let limit = query.limit.unwrap_or(20);
    let hits = tenant.scope(async || find(&tenant, &query.q, limit).await).await?;
    Ok(Json(serde_json::json!({ "results": hits })))
}

pub async fn find(tenant: &Tenant, text: &str, limit: i64) -> laravel::Result<Vec<Hit>> {
    let text = text.trim();
    if text.chars().count() < 2 {
        return Ok(Vec::new());
    }
    let pattern = containing(text);
    let (workspace_id, partners) = (tenant.workspace_id, tenant.partners);

    let rows = db::query!(
        "SELECT entity, id, title, subtitle, score::float8 AS score FROM (
            SELECT 'company' AS entity, id, name AS title, city AS subtitle,
                word_similarity({text}, name || ' ' || coalesce(website, '') || ' ' || coalesce(email, '')) AS score
            FROM companies WHERE workspace_id = {workspace_id} AND deleted_at IS NULL
                AND (name || ' ' || coalesce(website, '') || ' ' || coalesce(email, '')) ILIKE {pattern}
            UNION ALL
            SELECT 'contact', id, first_name || coalesce(' ' || last_name, ''), coalesce(email, phone, job_title),
                word_similarity({text}, first_name || ' ' || coalesce(last_name, '') || ' ' || coalesce(email, '')
                    || ' ' || coalesce(phone, ''))
            FROM contacts WHERE workspace_id = {workspace_id} AND deleted_at IS NULL
                AND (first_name || ' ' || coalesce(last_name, '') || ' ' || coalesce(email, '') || ' '
                    || coalesce(phone, '')) ILIKE {pattern}
            UNION ALL
            SELECT 'deal', id, title,
                initcap(status) || coalesce(', ' || (SELECT o.name FROM companies o
                    WHERE o.workspace_id = deals.workspace_id AND o.id = deals.company_id), ''),
                word_similarity({text}, title)
            FROM deals WHERE workspace_id = {workspace_id} AND deleted_at IS NULL AND title ILIKE {pattern}
            UNION ALL
            SELECT 'partner', id, name, status, word_similarity({text}, name)
            FROM partners WHERE workspace_id = {workspace_id} AND {partners} AND deleted_at IS NULL
                AND name ILIKE {pattern}
            UNION ALL
            SELECT 'product', id, name, code, word_similarity({text}, name || ' ' || code)
            FROM products WHERE workspace_id = {workspace_id} AND archived_at IS NULL
                AND (name || ' ' || code) ILIKE {pattern}
            UNION ALL
            SELECT 'activity', id, subject, kind, word_similarity({text}, subject)
            FROM activities WHERE workspace_id = {workspace_id} AND deleted_at IS NULL AND subject ILIKE {pattern}
            UNION ALL
            SELECT 'object', o.id, o.name, t.singular, word_similarity({text}, o.name)
            FROM objects o JOIN object_types t ON t.workspace_id = o.workspace_id AND t.id = o.object_type_id
                AND t.archived_at IS NULL
            WHERE o.workspace_id = {workspace_id} AND o.deleted_at IS NULL AND o.name ILIKE {pattern}
        ) found ORDER BY score DESC, title, id LIMIT {limit}"
    )
    .select_as::<HitRow>()
    .await?;

    let mut hits: Vec<_> = rows.into_iter().map(|row| hit(tenant, row, "words")).collect();
    let meaning = by_meaning(tenant, text, &hits).await?;
    hits.extend(meaning);
    Ok(hits)
}

fn hit(tenant: &Tenant, row: HitRow, matched: &str) -> Hit {
    let url = hit_url(tenant, &row);
    Hit {
        entity: row.entity,
        id: row.id,
        title: row.title,
        subtitle: row.subtitle,
        url,
        score: row.score,
        matched: matched.to_owned(),
    }
}

async fn by_meaning(tenant: &Tenant, text: &str, words: &[Hit]) -> laravel::Result<Vec<Hit>> {
    use crate::ai;
    if ai::ready(tenant.workspace_id).await.is_err() {
        return Ok(Vec::new());
    }
    let workspace = tenant.workspace_id;
    let model = ai::EMBEDDING_MODEL;
    let indexed =
        db::query!("SELECT EXISTS (SELECT 1 FROM embeddings WHERE workspace_id={workspace} AND model={model})")
            .scalar::<bool>()
            .await?
            .unwrap_or(false);
    if !indexed {
        return Ok(Vec::new());
    }
    let Ok(vector) = ai::embed_query(workspace, Some(tenant.user_id), text).await else {
        return Ok(Vec::new());
    };
    let vector = ai::vector_literal(&vector);
    let limit = words.len() as i64 + 10;
    let partners = tenant.partners;
    let rows = db::query!(
        "SELECT e.entity, e.record_id AS id,
            coalesce(o.name, c.first_name || coalesce(' ' || c.last_name, ''), d.title, p.name, a.subject,
                m.subject, m.snippet, 'Message') AS title,
            coalesce(o.city, c.job_title, d.status, p.status, a.kind, m.from_name, m.from_address) AS subtitle,
            (1 - (e.embedding <=> {vector}::halfvec))::float8 AS score
         FROM embeddings e
         LEFT JOIN companies o ON e.entity='company' AND o.workspace_id=e.workspace_id AND o.id=e.record_id AND o.deleted_at IS NULL
         LEFT JOIN contacts c ON e.entity='contact' AND c.workspace_id=e.workspace_id AND c.id=e.record_id AND c.deleted_at IS NULL
         LEFT JOIN deals d ON e.entity='deal' AND d.workspace_id=e.workspace_id AND d.id=e.record_id AND d.deleted_at IS NULL
         LEFT JOIN partners p ON {partners} AND e.entity='partner' AND p.workspace_id=e.workspace_id AND p.id=e.record_id AND p.deleted_at IS NULL
         LEFT JOIN activities a ON e.entity='activity' AND a.workspace_id=e.workspace_id AND a.id=e.record_id AND a.deleted_at IS NULL
           AND ({partners} OR a.partner_id IS NULL OR coalesce(a.deal_id,a.contact_id,a.company_id) IS NOT NULL)
         LEFT JOIN messages m ON e.entity='message' AND m.workspace_id=e.workspace_id AND m.id=e.record_id AND m.deleted_at IS NULL
           AND ({partners} OR m.partner_id IS NULL OR coalesce(m.deal_id,m.contact_id,m.company_id) IS NOT NULL)
         WHERE e.workspace_id={workspace} AND e.model={model} AND coalesce(o.id,c.id,d.id,p.id,a.id,m.id) IS NOT NULL
         ORDER BY e.embedding <=> {vector}::halfvec, e.id LIMIT {limit}"
    ).select_as::<HitRow>().await?;
    Ok(rows
        .into_iter()
        .filter(|row| !words.iter().any(|word| word.entity == row.entity && word.id == row.id))
        .take(10)
        .map(|row| hit(tenant, row, "meaning"))
        .collect())
}

fn hit_url(tenant: &Tenant, hit: &HitRow) -> String {
    let query: String = form_urlencoded::byte_serialize(hit.title.as_bytes()).collect();
    match hit.entity.as_str() {
        "product" => tenant.path(&format!("/products?q={query}")),
        "activity" => tenant.path(&format!("/tasks?q={query}")),
        "message" => tenant.path(&format!("/inbox?q={query}")),
        entity => {
            let path = Entity::parse(entity).map_or_else(|| entity.to_owned(), |entity| entity.path().to_owned());
            tenant.path(&format!("/{path}/{}", hit.id))
        }
    }
}

#[laravel::query]
pub struct DuplicateQuery {
    entity: Option<Entity>,
}

#[derive(Serialize, FromRow)]
pub struct Pair {
    pub survivor_id: Uuid,
    pub survivor_name: String,
    pub survivor_hint: Option<String>,
    pub duplicate_id: Uuid,
    pub duplicate_name: String,
    pub duplicate_hint: Option<String>,
    pub reason: String,
    pub score: f64,
}

pub async fn show_duplicates(tenant: Tenant, Query(query): Query<DuplicateQuery>) -> laravel::Result<Page> {
    let entity = query.entity.unwrap_or(Entity::Contact);
    if !matches!(entity, Entity::Contact | Entity::Company | Entity::Partner) {
        invalid!(entity => "Pick contacts, companies or partners.");
    }
    let pairs = tenant.scope(async || duplicates(&tenant, entity).await).await?;
    Ok(inertia::render("records/Duplicates", props! { entity, pairs }))
}

const SITE_HOST_A: &str =
    r"lower(regexp_replace(regexp_replace(coalesce(a.website, ''), '^https?://(www\.)?', ''), '/.*$', ''))";
const SITE_HOST_B: &str =
    r"lower(regexp_replace(regexp_replace(coalesce(b.website, ''), '^https?://(www\.)?', ''), '/.*$', ''))";

pub async fn duplicates(tenant: &Tenant, entity: Entity) -> laravel::Result<Vec<Pair>> {
    let workspace_id = tenant.workspace_id;
    match entity {
        Entity::Contact => {
            db::query!(
                "SELECT a.id AS survivor_id, a.first_name || coalesce(' ' || a.last_name, '') AS survivor_name,
                    coalesce(a.email, a.phone) AS survivor_hint,
                    b.id AS duplicate_id, b.first_name || coalesce(' ' || b.last_name, '') AS duplicate_name,
                    coalesce(b.email, b.phone) AS duplicate_hint,
                    CASE WHEN lower(a.email) = lower(b.email) THEN 'Same email'
                         WHEN a.phone = b.phone THEN 'Same phone'
                         ELSE 'Similar name' END AS reason,
                    (CASE WHEN lower(a.email) = lower(b.email) OR a.phone = b.phone THEN 1
                         ELSE similarity(a.first_name || ' ' || coalesce(a.last_name, ''),
                             b.first_name || ' ' || coalesce(b.last_name, '')) END)::float8 AS score
                FROM contacts a JOIN contacts b ON b.workspace_id = a.workspace_id AND b.id > a.id
                WHERE a.workspace_id = {workspace_id} AND a.deleted_at IS NULL AND b.deleted_at IS NULL
                  AND (lower(a.email) = lower(b.email) OR a.phone = b.phone
                       OR ((a.first_name || ' ' || coalesce(a.last_name, ''))
                               % (b.first_name || ' ' || coalesce(b.last_name, ''))
                           AND similarity(a.first_name || ' ' || coalesce(a.last_name, ''),
                               b.first_name || ' ' || coalesce(b.last_name, '')) >= 0.6
                           AND a.company_id IS NOT DISTINCT FROM b.company_id))
                ORDER BY score DESC, a.id, b.id LIMIT 200"
            )
            .select_as::<Pair>()
            .await
        }
        Entity::Company => {
            sql(format!(
                "SELECT a.id AS survivor_id, a.name AS survivor_name, coalesce(a.website, a.city) AS survivor_hint,
                    b.id AS duplicate_id, b.name AS duplicate_name, coalesce(b.website, b.city) AS duplicate_hint,
                    CASE WHEN {SITE_HOST_A} = {SITE_HOST_B} THEN 'Same website' ELSE 'Similar name' END AS reason,
                    (CASE WHEN {SITE_HOST_A} = {SITE_HOST_B} THEN 1 ELSE similarity(a.name, b.name) END)::float8 AS score
                FROM companies a JOIN companies b ON b.workspace_id = a.workspace_id AND b.id > a.id
                WHERE a.workspace_id = $1 AND a.deleted_at IS NULL AND b.deleted_at IS NULL
                  AND ((a.website IS NOT NULL AND {SITE_HOST_A} = {SITE_HOST_B})
                       OR (a.name % b.name AND similarity(a.name, b.name) >= 0.6))
                ORDER BY score DESC, a.id, b.id LIMIT 200"
            ))?
            .bind(workspace_id)
            .select_as::<Pair>()
            .await
        }
        _ => {
            db::query!(
                "SELECT a.id AS survivor_id, a.name AS survivor_name, a.email AS survivor_hint,
                    b.id AS duplicate_id, b.name AS duplicate_name, b.email AS duplicate_hint,
                    CASE WHEN lower(a.email) = lower(b.email) THEN 'Same email' ELSE 'Similar name' END AS reason,
                    (CASE WHEN lower(a.email) = lower(b.email) THEN 1 ELSE similarity(a.name, b.name) END)::float8 AS score
                FROM partners a JOIN partners b ON b.workspace_id = a.workspace_id AND b.id > a.id
                WHERE a.workspace_id = {workspace_id} AND a.deleted_at IS NULL AND b.deleted_at IS NULL
                  AND (lower(a.email) = lower(b.email) OR (a.name % b.name AND similarity(a.name, b.name) >= 0.6))
                ORDER BY score DESC, a.id, b.id LIMIT 200"
            )
            .select_as::<Pair>()
            .await
        }
    }
}

#[laravel::input]
#[validate(authenticated)]
pub struct MergeForm {
    entity: Entity,
    survivor_id: Uuid,
    #[validate(different(survivor_id))]
    duplicate_id: Uuid,
}

pub async fn store_merge(tenant: Tenant, Valid(form): Valid<MergeForm>) -> laravel::Result<Redirect> {
    if !matches!(form.entity, Entity::Contact | Entity::Company | Entity::Partner) || !tenant.offers(form.entity) {
        invalid!(entity => "Pick contacts, companies or partners.");
    }
    tenant
        .scope(async || trash::merge(tenant.workspace_id, form.entity, form.survivor_id, form.duplicate_id).await)
        .await?;
    inertia::flash("toast", "Records merged.")?;
    Ok(Redirect::back())
}

#[laravel::input]
#[validate(authenticated)]
pub struct NewView {
    entity: Entity,
    #[validate(required, max_length(64))]
    name: String,
    #[serde(default)]
    #[validate(max_length(2048))]
    query: String,
    #[serde(default)]
    shared: bool,
}

#[derive(Deserialize)]
pub struct ViewParams {
    view: Uuid,
}

pub async fn store_view(tenant: Tenant, Valid(form): Valid<NewView>) -> laravel::Result<Redirect> {
    if !matches!(
        form.entity,
        Entity::Deal | Entity::Company | Entity::Contact | Entity::Partner | Entity::Activity
    ) {
        invalid!(entity => "Pick a list to save this view for.");
    }
    let pairs: Vec<(String, String)> = form_urlencoded::parse(form.query.trim_start_matches('?').as_bytes())
        .filter(|(key, _)| key != "page")
        .map(|(key, value)| (key.into_owned(), value.into_owned()))
        .collect();
    let mut pairs = pairs;
    pairs.sort_by(|a, b| a.0.cmp(&b.0));
    let query_string = form_urlencoded::Serializer::new(String::new())
        .extend_pairs(pairs)
        .finish();

    tenant
        .scope(async || {
            create!(SavedView {
                workspace_id: tenant.workspace_id,
                owner_id: tenant.user_id,
                entity: form.entity,
                name: form.name.trim(),
                query_string,
                shared: form.shared,
            })
            .await
        })
        .await?;
    inertia::flash("toast", "View saved.")?;
    Ok(Redirect::back())
}

pub async fn destroy_view(tenant: Tenant, Params(params): Params<ViewParams>) -> laravel::Result<Redirect> {
    tenant
        .scope(async || {
            let view = SavedView::query()
                .filter(SavedView::workspace_id.eq(tenant.workspace_id) & SavedView::id.eq(params.view))
                .first_or_fail()
                .await?;
            if view.owner_id != tenant.user_id && !tenant.role.can_manage_workspace() {
                return Err(laravel::abort(403));
            }
            view.delete().await
        })
        .await?;
    inertia::flash("toast", "View removed.")?;
    Ok(Redirect::back())
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Deserialize, Serialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum BulkAction {
    Owner,
    Stage,
    Tag,
    Untag,
    Delete,
}

#[laravel::input]
#[validate(authenticated)]
pub struct Bulk {
    entity: Entity,
    #[validate(required, max_items(500))]
    ids: Vec<Uuid>,
    action: BulkAction,
    #[validate(required_if(action, "owner"))]
    owner_id: Option<Uuid>,
    #[validate(required_if(action, "stage"))]
    stage_id: Option<Uuid>,
    tag_id: Option<Uuid>,
}

pub async fn store_bulk(tenant: Tenant, Valid(form): Valid<Bulk>) -> laravel::Result<Redirect> {
    if !matches!(
        form.entity,
        Entity::Deal | Entity::Company | Entity::Contact | Entity::Partner
    ) || !tenant.offers(form.entity)
    {
        invalid!(entity => "Pick deals, companies, contacts or partners.");
    }
    if form.action == BulkAction::Stage && form.entity != Entity::Deal {
        invalid!(action => "Only deals move between stages.");
    }
    let tag_id = match (form.action, form.tag_id) {
        (BulkAction::Tag | BulkAction::Untag, None) => invalid!(tag_id => "Pick a tag."),
        (_, tag_id) => tag_id,
    };
    let ids = distinct(&form.ids);
    let workspace_id = tenant.workspace_id;

    let outcome = tenant
        .scope(async || match form.action {
            BulkAction::Owner => {
                ensure_member(&tenant, form.owner_id, "owner_id").await?;
                let owner_id = form.owner_id.ok_or_else(|| laravel::abort(422))?;
                trash::bulk_reassign(workspace_id, form.entity, &ids, owner_id).await
            }
            BulkAction::Stage => {
                let stage_id = form.stage_id.ok_or_else(|| laravel::abort(422))?;
                trash::bulk_move(workspace_id, &ids, stage_id, tenant.user_id).await
            }
            BulkAction::Delete => trash::bulk_delete(workspace_id, form.entity, &ids).await,
            BulkAction::Tag | BulkAction::Untag => {
                let tag_id = tag_id.ok_or_else(|| laravel::abort(422))?;
                if find_tag(&tenant, tag_id).await.is_err() {
                    invalid!(tag_id => "Pick a tag in this workspace.");
                }
                let mut outcome = BulkOutcome::default();
                for id in &ids {
                    if ensure_record(&tenant, form.entity, *id).await.is_err() {
                        outcome.skip("some were not found");
                        continue;
                    }
                    let mut wanted: Vec<Uuid> = record_tags(&tenant, form.entity, *id)
                        .await?
                        .into_iter()
                        .map(|tag| tag.id)
                        .filter(|id| *id != tag_id)
                        .collect();
                    if form.action == BulkAction::Tag {
                        wanted.push(tag_id);
                    }
                    set_tags(&tenant, form.entity, *id, &wanted).await?;
                    outcome.done += 1;
                }
                Ok(outcome)
            }
        })
        .await?;

    let mut message = format!("Updated {}.", outcome.done);
    if outcome.skipped > 0 {
        message.push_str(&format!(" Skipped {}: {}", outcome.skipped, outcome.reason));
    }
    inertia::flash("toast", message)?;
    Ok(Redirect::back())
}

pub async fn show_trash(tenant: Tenant) -> laravel::Result<Page> {
    let everyone = tenant.role.can_manage_workspace();
    let deleter = (!everyone).then_some(tenant.user_id);
    let trashed: Vec<Trashed> = tenant
        .scope(async || trash::trash(tenant.workspace_id, deleter).await)
        .await?;
    Ok(inertia::render("settings/Deleted", props! { trashed, everyone }))
}

pub async fn restore(tenant: Tenant, Params(params): Params<RecordParams>) -> laravel::Result<Redirect> {
    let entity = Entity::parse(&params.entity)
        .filter(|entity| tenant.offers(*entity))
        .ok_or_else(|| laravel::abort(404))?;
    tenant
        .scope(async || {
            trash::restore(
                tenant.workspace_id,
                entity,
                params.record,
                tenant.user_id,
                tenant.role.can_manage_workspace(),
            )
            .await
        })
        .await?;
    inertia::flash("toast", "Restored.")?;
    Ok(Redirect::back())
}

pub async fn ensure_record(tenant: &Tenant, entity: Entity, id: Uuid) -> laravel::Result<()> {
    if !entity.is_attachable() {
        return Err(laravel::abort(404));
    }
    let found = sql(format!(
        "SELECT EXISTS (SELECT 1 FROM {} WHERE workspace_id = $1 AND id = $2 AND deleted_at IS NULL)",
        entity.table()
    ))?
    .bind(tenant.workspace_id)
    .bind(id)
    .scalar::<bool>()
    .await?
    .unwrap_or(false);
    if found { Ok(()) } else { Err(laravel::abort(404)) }
}

pub async fn field_entries(tenant: &Tenant, entity: Entity, id: Uuid) -> laravel::Result<Vec<FieldEntry>> {
    let fields = fields_for(tenant, entity, id).await?;
    if fields.is_empty() {
        return Ok(Vec::new());
    }
    let values = CustomFieldValue::query()
        .filter(CustomFieldValue::workspace_id.eq(tenant.workspace_id))
        .filter(col(entity.column()).eq(id))
        .order_by(CustomFieldValue::created_at)
        .order_by(CustomFieldValue::id)
        .get()
        .await?;

    Ok(fields
        .into_iter()
        .map(|field| {
            let (raw, shown): (Vec<String>, Vec<String>) = values
                .iter()
                .filter(|value| value.custom_field_id == field.id)
                .map(|value| describe(&field, value, &tenant.currency))
                .unzip();
            let display = (!shown.is_empty()).then(|| shown.join(", "));
            FieldEntry {
                field,
                values: raw,
                display,
            }
        })
        .collect())
}

fn describe(field: &CustomField, value: &CustomFieldValue, currency: &str) -> (String, String) {
    if let Some(option_id) = value.option_id {
        return match field.options.iter().find(|option| option.id == option_id) {
            Some(option) => (option.id.to_string(), option.label.clone()),
            None => (option_id.to_string(), "-".to_owned()),
        };
    }
    if let Some(minor) = value.minor_value {
        return (money::major(minor, currency), money::display(minor, currency));
    }
    if let Some(number) = &value.number_value {
        let text = number.normalized().to_string();
        return (text.clone(), text);
    }
    if let Some(day) = value.date_value {
        return (day.to_string(), day.to_string());
    }
    if let Some(yes) = value.boolean_value {
        return if yes {
            ("true".to_owned(), "Yes".to_owned())
        } else {
            ("false".to_owned(), "No".to_owned())
        };
    }
    value
        .text_value
        .clone()
        .map(|text| (text.clone(), text))
        .unwrap_or_default()
}

#[derive(Default)]
pub struct ParsedValue {
    link: RecordLink,
    text: Option<String>,
    number: Option<Decimal>,
    minor: Option<i64>,
    date: Option<Date>,
    boolean: Option<bool>,
    option_id: Option<Uuid>,
}

pub fn check_value(tenant: &Tenant, field: &CustomField, submitted: &[String]) -> Result<(), String> {
    parse_values(tenant, field, field.entity, Uuid::nil(), submitted).map(|_| ())
}

fn parse_values(
    tenant: &Tenant,
    field: &CustomField,
    entity: Entity,
    id: Uuid,
    submitted: &[String],
) -> Result<(Vec<ParsedValue>, Option<String>), String> {
    let cleaned: Vec<&str> = submitted
        .iter()
        .map(|value| value.trim())
        .filter(|value| !value.is_empty())
        .collect();
    if cleaned.is_empty() {
        return Ok((Vec::new(), None));
    }
    if field.kind != FieldKind::MultiChoice && cleaned.len() > 1 {
        return Err("This field takes one value.".to_owned());
    }

    let link = RecordLink::to(entity, id);
    let mut rows: Vec<ParsedValue> = Vec::with_capacity(cleaned.len());
    let mut shown = Vec::with_capacity(cleaned.len());
    for raw in cleaned {
        let mut row = ParsedValue {
            link,
            ..ParsedValue::default()
        };
        let mut display = raw.to_owned();

        match field.kind {
            FieldKind::Text | FieldKind::LongText => {
                let limit = if field.kind == FieldKind::LongText { 10000 } else { 1024 };
                if raw.chars().count() > limit {
                    return Err(format!("Keep this under {limit} characters."));
                }
                row.text = Some(raw.to_owned());
            }
            FieldKind::Url => {
                let valid = url::Url::parse(raw)
                    .is_ok_and(|parsed| matches!(parsed.scheme(), "http" | "https") && parsed.host_str().is_some());
                if !valid || raw.len() > 1024 {
                    return Err("Enter a full web address starting with https://.".to_owned());
                }
                row.text = Some(raw.to_owned());
            }
            FieldKind::Email => {
                if !is_email(raw) || raw.len() > 256 {
                    return Err("Enter a valid email address.".to_owned());
                }
                row.text = Some(raw.to_owned());
            }
            FieldKind::Phone => {
                if !phone_pattern().is_match(raw) {
                    return Err("Enter a valid phone number.".to_owned());
                }
                row.text = Some(raw.to_owned());
            }
            FieldKind::Number => {
                let number: Decimal = raw.parse().map_err(|_| "Enter a number.".to_owned())?;
                display = number.normalized().to_string();
                row.number = Some(number);
            }
            FieldKind::Money => {
                let number: Decimal = raw.parse().map_err(|_| "Enter an amount.".to_owned())?;
                let places = number.fractional_digit_count();
                let amount = Money::from_decimal(&number, &tenant.currency)
                    .filter(|_| places <= i64::from(money::exponent(&tenant.currency)))
                    .ok_or_else(|| "Enter a positive amount with at most two decimal places.".to_owned())?;
                display = money::display(amount.minor, &tenant.currency);
                row.minor = Some(amount.minor);
            }
            FieldKind::Date => {
                let day: Date = raw.parse().map_err(|_| "Enter a date as YYYY-MM-DD.".to_owned())?;
                display = day.to_string();
                row.date = Some(day);
            }
            FieldKind::Boolean => {
                let yes = raw == "true" || raw == "1" || raw.eq_ignore_ascii_case("yes");
                if !yes && raw != "false" && raw != "0" && !raw.eq_ignore_ascii_case("no") {
                    return Err("Choose yes or no.".to_owned());
                }
                display = if yes { "Yes" } else { "No" }.to_owned();
                row.boolean = Some(yes);
            }
            FieldKind::Choice | FieldKind::MultiChoice => {
                let option = field
                    .options
                    .iter()
                    .find(|option| option.id.to_string() == raw || option.label.eq_ignore_ascii_case(raw))
                    .ok_or_else(|| "Pick one of the listed choices.".to_owned())?;
                if rows.iter().any(|existing| existing.option_id == Some(option.id)) {
                    continue;
                }
                row.option_id = Some(option.id);
                display = option.label.clone();
            }
        }

        rows.push(row);
        shown.push(display);
    }

    Ok((rows, Some(shown.join(", "))))
}

fn phone_pattern() -> &'static Regex {
    static PATTERN: std::sync::OnceLock<Regex> = std::sync::OnceLock::new();
    PATTERN.get_or_init(|| Regex::new(r"^\+?[0-9 ()-]{6,20}$").expect("phone pattern compiles"))
}

fn is_email(text: &str) -> bool {
    let Some((local, domain)) = text.split_once('@') else {
        return false;
    };
    !local.is_empty()
        && !domain.is_empty()
        && !domain.starts_with('.')
        && !domain.ends_with('.')
        && !text
            .chars()
            .any(|character| character.is_whitespace() || matches!(character, '<' | '>' | ',' | ';'))
        && !domain.contains('@')
}

async fn sync_options(tenant: &Tenant, field: &CustomField, labels: &[String]) -> laravel::Result<()> {
    let existing = CustomFieldOption::query()
        .filter(
            CustomFieldOption::workspace_id.eq(tenant.workspace_id) & CustomFieldOption::custom_field_id.eq(field.id),
        )
        .get()
        .await?;

    for mut option in existing.clone() {
        match labels
            .iter()
            .position(|label| label.eq_ignore_ascii_case(&option.label))
        {
            None => {
                if option.archived_at.is_none() {
                    update!(option {
                        archived_at: laravel::now()
                    })
                    .await?;
                }
            }
            Some(position) => {
                update!(option {
                    archived_at: None::<Timestamp>,
                    position: i32::try_from(position).unwrap_or(i32::MAX),
                    label: &labels[position],
                })
                .await?;
            }
        }
    }

    for (position, label) in labels.iter().enumerate() {
        if existing.iter().any(|option| option.label.eq_ignore_ascii_case(label)) {
            continue;
        }
        create!(CustomFieldOption {
            workspace_id: tenant.workspace_id,
            custom_field_id: field.id,
            label,
            position: i32::try_from(position).unwrap_or(i32::MAX),
        })
        .await?;
    }
    Ok(())
}

fn clean_options(options: &[String]) -> Vec<String> {
    let mut cleaned: Vec<String> = Vec::new();
    for label in options.iter().flat_map(|option| option.split('\n')).map(str::trim) {
        if label.is_empty() || cleaned.iter().any(|seen| seen.eq_ignore_ascii_case(label)) {
            continue;
        }
        cleaned.push(label.to_owned());
    }
    cleaned
}

async fn free_key(tenant: &Tenant, entity: Entity, type_id: Option<Uuid>, label: &str) -> laravel::Result<String> {
    let mut base = String::new();
    for character in label.to_lowercase().chars() {
        if character.is_ascii_lowercase() || character.is_ascii_digit() {
            base.push(character);
        } else if !base.ends_with('_') {
            base.push('_');
        }
    }
    let mut base = base.trim_matches('_').to_owned();
    if base.is_empty() {
        base = "field".to_owned();
    }
    base.truncate(56);

    for attempt in 1.. {
        let key = if attempt > 1 {
            format!("{base}_{attempt}")
        } else {
            base.clone()
        };
        let typed = match type_id {
            Some(type_id) => CustomField::object_type_id.eq(type_id),
            None => CustomField::object_type_id.is_null(),
        };
        let taken = CustomField::query()
            .filter(CustomField::workspace_id.eq(tenant.workspace_id) & CustomField::entity.eq(entity))
            .filter(CustomField::key.eq(&key) & typed)
            .exists()
            .await?;
        if !taken {
            return Ok(key);
        }
    }
    unreachable!("the key search always ends")
}

async fn find_field(tenant: &Tenant, id: Uuid) -> laravel::Result<CustomField> {
    CustomField::query()
        .filter(CustomField::workspace_id.eq(tenant.workspace_id) & CustomField::id.eq(id))
        .filter(CustomField::is_active())
        .first_or_fail()
        .await
}

async fn find_tag(tenant: &Tenant, id: Uuid) -> laravel::Result<Tag> {
    Tag::query()
        .filter(Tag::workspace_id.eq(tenant.workspace_id) & Tag::id.eq(id) & Tag::is_live())
        .first_or_fail()
        .await
}

pub async fn ensure_tag(tenant: &Tenant, name: &str, color: &str) -> laravel::Result<Tag> {
    let name = name.trim();
    let existing = Tag::query()
        .filter(Tag::workspace_id.eq(tenant.workspace_id) & Tag::is_live())
        .filter(db::raw!("lower(name) = lower({name})"))
        .first()
        .await?;
    if let Some(tag) = existing {
        return Ok(tag);
    }
    let color = if color.is_empty() { TAG_COLORS[0] } else { color };
    create!(Tag {
        workspace_id: tenant.workspace_id,
        name,
        color,
    })
    .await
}

async fn ensure_tag_name_free(tenant: &Tenant, name: &str, except: Option<Uuid>) -> laravel::Result<()> {
    let name = name.trim();
    let taken = Tag::query()
        .filter(Tag::workspace_id.eq(tenant.workspace_id) & Tag::is_live())
        .filter(db::raw!("lower(name) = lower({name})"))
        .when(except.is_some(), |query| {
            query.filter(Tag::id.ne(except.unwrap_or_default()))
        })
        .exists()
        .await?;
    if taken {
        invalid!(name => "Another tag already has this name.");
    }
    Ok(())
}

pub async fn record_tags(tenant: &Tenant, entity: Entity, id: Uuid) -> laravel::Result<Vec<Tag>> {
    let mut tags = tags_by_record(tenant, entity, &[id])
        .await?
        .remove(&id.to_string())
        .unwrap_or_default();
    tags.sort_by_key(|tag| tag.name.to_lowercase());
    Ok(tags)
}

async fn find_attachment(tenant: &Tenant, id: Uuid) -> laravel::Result<Attachment> {
    let attachment = Attachment::query()
        .filter(Attachment::workspace_id.eq(tenant.workspace_id) & Attachment::id.eq(id))
        .filter(Attachment::is_live())
        .first_or_fail()
        .await?;
    let Some((entity, record_id)) = attachment.parent() else {
        return Err(laravel::abort(404));
    };
    if !tenant.offers(entity) {
        return Err(laravel::abort(404));
    }
    ensure_record(tenant, entity, record_id).await?;
    Ok(attachment)
}

fn tag_names(ids: &[Uuid], names: &HashMap<Uuid, String>) -> Option<String> {
    if ids.is_empty() {
        return None;
    }
    let mut labels: Vec<&str> = ids.iter().map(|id| names.get(id).map_or("", String::as_str)).collect();
    labels.sort_unstable();
    Some(labels.join(", "))
}

fn distinct(ids: &[Uuid]) -> Vec<Uuid> {
    let mut seen = Vec::with_capacity(ids.len());
    for id in ids {
        if !seen.contains(id) {
            seen.push(*id);
        }
    }
    seen
}
