use laravel::db::Condition;
use laravel::model::{BelongsTo, model};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::Timestamp;
use serde::{Deserialize, Serialize};

use crate::models::{Company, Contact, Deal, Object, Partner, User};

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum ActivityKind {
    Note,
    Call,
    Meeting,
    Email,
    Task,
}

impl ActivityKind {
    pub const ALL: [ActivityKind; 5] = [
        ActivityKind::Note,
        ActivityKind::Call,
        ActivityKind::Meeting,
        ActivityKind::Email,
        ActivityKind::Task,
    ];
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum CallDirection {
    Outbound,
    Inbound,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum CallOutcome {
    Connected,
    NoAnswer,
    LeftVoicemail,
    Busy,
    WrongNumber,
    Failed,
    Canceled,
}

impl CallOutcome {
    pub const ALL: [CallOutcome; 7] = [
        CallOutcome::Connected,
        CallOutcome::NoAnswer,
        CallOutcome::LeftVoicemail,
        CallOutcome::Busy,
        CallOutcome::WrongNumber,
        CallOutcome::Failed,
        CallOutcome::Canceled,
    ];
}

#[model]
pub struct Activity {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub kind: ActivityKind,
    pub subject: String,
    pub body: Option<String>,
    pub due_at: Option<Timestamp>,
    pub ends_at: Option<Timestamp>,
    #[default]
    pub invite_contact: bool,
    pub call_direction: Option<CallDirection>,
    pub call_outcome: Option<CallOutcome>,
    pub duration_seconds: Option<i32>,
    pub completed_at: Option<Timestamp>,
    pub assignee_id: Option<Uuid>,
    pub creator_id: Uuid,
    pub deal_id: Option<Uuid>,
    pub company_id: Option<Uuid>,
    pub contact_id: Option<Uuid>,
    pub object_id: Option<Uuid>,
    pub partner_id: Option<Uuid>,
    pub import_id: Option<Uuid>,
    pub source: Option<String>,
    #[serde(skip)]
    pub external_id: Option<String>,
    #[serde(skip)]
    pub calendar_mailbox_id: Option<Uuid>,
    #[serde(skip)]
    pub overdue_alerted_at: Option<Timestamp>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to(foreign_key = "assignee_id")]
    pub assignee: BelongsTo<Option<User>>,
    #[belongs_to(foreign_key = "creator_id")]
    pub creator: BelongsTo<User>,
    #[belongs_to]
    pub deal: BelongsTo<Option<Deal>>,
    #[belongs_to]
    pub company: BelongsTo<Option<Company>>,
    #[belongs_to]
    pub contact: BelongsTo<Option<Contact>>,
    #[belongs_to]
    pub object: BelongsTo<Option<Object>>,
    #[belongs_to]
    pub partner: BelongsTo<Option<Partner>>,
}

impl Activity {
    pub fn is_live() -> Condition {
        Activity::deleted_at.is_null()
    }

    pub fn is_open_task() -> Condition {
        Activity::deleted_at.is_null() & Activity::completed_at.is_null() & Activity::due_at.is_not_null()
    }
}

#[model]
pub struct CallSettings {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub assignee_id: Option<Uuid>,
    #[default]
    pub callback_tasks: bool,
    #[default]
    pub callback_minutes: i32,
    pub missed_template: Option<String>,
    pub answered_template: Option<String>,
    #[default]
    pub template_language: String,
    #[default]
    pub start_hour: i16,
    #[default]
    pub end_hour: i16,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}
