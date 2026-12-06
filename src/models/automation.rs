use laravel::db::Condition;
use laravel::model::{BelongsTo, HasMany, model};
use laravel::str::Uuid;
use laravel::time::Timestamp;

use crate::models::{Contact, Entity};

pub const AUTOMATION_TRIGGERS: [&str; 17] = [
    "deal.created",
    "deal.stage_changed",
    "deal.won",
    "deal.lost",
    "deal.reassigned",
    "deal.rotting",
    "deal.updated",
    "contact.created",
    "company.created",
    "partner.created",
    "activity.overdue",
    "call.ended",
    "call.missed",
    "message.received",
    "message.triaged",
    "quote.accepted",
    "quote.declined",
];

pub const CONDITION_OPERATORS: [&str; 9] = [
    "equals",
    "not_equals",
    "contains",
    "greater_than",
    "less_than",
    "is_set",
    "is_not_set",
    "changed",
    "changed_to",
];

pub const ACTION_KINDS: [&str; 13] = [
    "create_task",
    "send_email",
    "send_whatsapp",
    "send_sms",
    "notify_owner",
    "notify_team",
    "assign_owner",
    "add_tag",
    "set_stage",
    "set_field",
    "enroll_sequence",
    "ai_summary",
    "ai_draft",
];

#[model]
pub struct Automation {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub name: String,
    pub trigger: String,
    #[default]
    pub active: bool,
    pub creator_id: Uuid,
    #[default]
    pub run_count: i32,
    pub last_run_at: Option<Timestamp>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[has_many]
    pub conditions: HasMany<AutomationCondition>,
    #[has_many]
    pub actions: HasMany<AutomationAction>,
}

impl Automation {
    pub fn is_live() -> Condition {
        Automation::deleted_at.is_null()
    }
}

#[model]
pub struct AutomationCondition {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub automation_id: Uuid,
    pub field: String,
    pub operator: String,
    pub value: Option<String>,
    #[default]
    pub position: i32,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

#[model]
pub struct AutomationAction {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub automation_id: Uuid,
    pub kind: String,
    #[default]
    pub position: i32,
    #[default]
    pub delay_minutes: i32,
    pub subject: Option<String>,
    pub body: Option<String>,
    pub assignee_id: Option<Uuid>,
    pub stage_id: Option<Uuid>,
    pub tag_id: Option<Uuid>,
    pub sequence_id: Option<Uuid>,
    pub field: Option<String>,
    pub value: Option<String>,
    pub due_in_days: Option<i32>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

#[model]
pub struct AutomationRun {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub automation_id: Uuid,
    pub record_event_id: Option<Uuid>,
    pub entity: Entity,
    pub record_id: Uuid,
    pub status: String,
    pub detail: Option<String>,
    pub ran_at: Timestamp,
}

#[model]
pub struct Sequence {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub name: String,
    #[default]
    pub active: bool,
    #[default]
    pub stop_on_reply: bool,
    pub creator_id: Uuid,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[has_many]
    pub steps: HasMany<SequenceStep>,
}

impl Sequence {
    pub fn is_live() -> Condition {
        Sequence::deleted_at.is_null()
    }
}

#[model]
pub struct SequenceStep {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub sequence_id: Uuid,
    #[default]
    pub position: i32,
    #[default]
    pub wait_days: i32,
    pub channel: String,
    pub subject: Option<String>,
    pub body: String,
    #[default]
    pub written_by_ai: bool,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

#[model]
pub struct SequenceEnrollment {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub sequence_id: Uuid,
    pub contact_id: Uuid,
    pub deal_id: Option<Uuid>,
    pub enroller_id: Uuid,
    #[default]
    pub step_position: i32,
    pub next_run_at: Option<Timestamp>,
    #[default]
    pub status: String,
    pub stopped_reason: Option<String>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to]
    pub contact: BelongsTo<Contact>,
    #[belongs_to]
    pub sequence: BelongsTo<Sequence>,
}
