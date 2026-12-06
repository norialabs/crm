use std::collections::BTreeMap;

use laravel::context;
use laravel::db::Value;
use laravel::event::Event;
use laravel::model::create;
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::Timestamp;
use serde::{Deserialize, Serialize};

use crate::models::{Entity, RecordEvent, RecordEventChange};

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum Source {
    Web,
    Api,
    Mcp,
    Import,
    Automation,
    Ai,
    Portal,
    Sync,
    #[default]
    System,
    Public,
}

impl Source {
    pub fn as_str(self) -> &'static str {
        match self {
            Source::Web => "web",
            Source::Api => "api",
            Source::Mcp => "mcp",
            Source::Import => "import",
            Source::Automation => "automation",
            Source::Ai => "ai",
            Source::Portal => "portal",
            Source::Sync => "sync",
            Source::System => "system",
            Source::Public => "public",
        }
    }
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct Change {
    pub field: String,
    pub before: Option<String>,
    pub after: Option<String>,
}

impl Change {
    pub fn new(field: &str, before: Option<String>, after: Option<String>) -> Self {
        Self {
            field: field.to_owned(),
            before,
            after,
        }
    }
}

#[derive(Clone, Debug, Serialize, Deserialize, Event)]
pub struct Happened {
    pub id: Uuid,
    pub workspace_id: Uuid,
    #[serde(rename = "type")]
    pub kind: String,
    pub entity: Entity,
    pub record_id: Uuid,
    pub actor_id: Option<Uuid>,
    pub source: Source,
    pub changes: Vec<Change>,
    pub occurred_at: Timestamp,
}

impl Happened {
    pub fn changed(&self, field: &str) -> bool {
        self.changes.iter().any(|change| change.field == field)
    }
}

#[derive(Clone, Serialize, Deserialize)]
struct Actor {
    user_id: Option<Uuid>,
    source: Source,
}

pub fn act_as(user_id: Option<Uuid>, source: Source) {
    context::add_hidden("actor", Actor { user_id, source });
}

pub fn actor() -> (Option<Uuid>, Source) {
    context::get_hidden::<Actor>("actor").map_or((None, Source::System), |actor| (actor.user_id, actor.source))
}

pub async fn as_actor<T>(
    user_id: Option<Uuid>,
    source: Source,
    work: impl AsyncFnOnce() -> laravel::Result<T>,
) -> laravel::Result<T> {
    let previous = context::get_hidden::<Actor>("actor");
    act_as(user_id, source);
    let result = work().await;
    match previous {
        Some(previous) => context::add_hidden("actor", previous),
        None => context::forget_hidden("actor"),
    }
    result
}

pub async fn record(
    workspace_id: Uuid,
    entity: Entity,
    record_id: Uuid,
    kind: &str,
    changes: Vec<Change>,
) -> laravel::Result<()> {
    record_type(
        workspace_id,
        entity,
        record_id,
        &format!("{}.{kind}", entity.as_str()),
        changes,
    )
    .await
}

pub async fn record_type(
    workspace_id: Uuid,
    entity: Entity,
    record_id: Uuid,
    event_type: &str,
    changes: Vec<Change>,
) -> laravel::Result<()> {
    let (actor_id, source) = actor();
    let occurred_at = laravel::now().timestamp();
    let recorded = create!(RecordEvent {
        workspace_id,
        entity,
        record_id,
        kind: event_type,
        actor_id,
        source: source.as_str(),
        occurred_at,
    })
    .await?;

    for change in &changes {
        create!(RecordEventChange {
            workspace_id,
            record_event_id: recorded.id,
            field: change.field.as_str(),
            before_value: clip(change.before.as_deref()),
            after_value: clip(change.after.as_deref()),
        })
        .await?;
    }

    Happened {
        id: recorded.id,
        workspace_id,
        kind: event_type.to_owned(),
        entity,
        record_id,
        actor_id,
        source,
        changes,
        occurred_at,
    }
    .dispatch()
    .await
}

const IGNORED_FIELDS: [&str; 6] = [
    "id",
    "workspace_id",
    "created_at",
    "updated_at",
    "deleted_at",
    "import_id",
];

pub fn diff(before: Option<&impl Serialize>, after: &impl Serialize) -> Vec<Change> {
    let old = before.map(flatten).unwrap_or_default();
    let current = flatten(after);

    current
        .into_iter()
        .filter(|(field, _)| !IGNORED_FIELDS.contains(&field.as_str()))
        .filter_map(|(field, is)| {
            let was = old.get(&field).cloned().flatten();
            (was != is).then_some(Change {
                field,
                before: was,
                after: is,
            })
        })
        .collect()
}

fn flatten(record: &impl Serialize) -> BTreeMap<String, Option<String>> {
    let Ok(serde_json::Value::Object(fields)) = serde_json::to_value(record) else {
        return BTreeMap::new();
    };

    fields
        .into_iter()
        .filter_map(|(field, value)| match value {
            serde_json::Value::Object(_) | serde_json::Value::Array(_) => None,
            serde_json::Value::Null => Some((field, None)),
            serde_json::Value::String(text) => Some((field, Some(text))),
            other => Some((field, Some(other.to_string()))),
        })
        .collect()
}

pub fn text(value: &Value<'_>) -> Option<String> {
    match value {
        Value::Boolean(value) => value.map(|value| value.to_string()),
        Value::SmallInteger(value) => value.map(|value| value.to_string()),
        Value::Integer(value) => value.map(|value| value.to_string()),
        Value::BigInteger(value) => value.map(|value| value.to_string()),
        Value::UnsignedInteger(value) => value.map(|value| value.to_string()),
        Value::Real(value) => value.map(|value| value.to_string()),
        Value::Double(value) => value.map(|value| value.to_string()),
        Value::Text(value) => value.as_ref().map(|value| value.to_string()),
        Value::Date(value) => value.map(|value| value.to_string()),
        Value::Time(value) => value.map(|value| value.to_string()),
        Value::DateTime(value) => value.map(|value| value.to_string()),
        Value::Timestamp(value) => value.map(|value| value.strftime("%Y-%m-%dT%H:%M:%SZ").to_string()),
        Value::Decimal(value) => value.as_ref().map(|value| value.to_string()),
        Value::Uuid(value) => value.map(|value| value.to_string()),
        Value::Ulid(value) => value.map(|value| value.to_string()),
        _ => None,
    }
}

fn clip(value: Option<&str>) -> Option<String> {
    value.map(|value| value[..value.floor_char_boundary(4000)].to_owned())
}
