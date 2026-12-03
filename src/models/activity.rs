use laravel::db::Condition;
use laravel::model::{BelongsTo, model};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::Timestamp;
use serde::{Deserialize, Serialize};

use crate::models::{Contact, Deal, Organization, Partner, User};

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum ActivityKind {
    Note,
    Call,
    Meeting,
    Email,
    Task,
}

#[model]
pub struct Activity {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub kind: ActivityKind,
    pub subject: String,
    pub body: Option<String>,
    pub due_at: Option<Timestamp>,
    pub completed_at: Option<Timestamp>,
    pub assignee_id: Option<Uuid>,
    pub creator_id: Uuid,
    pub deal_id: Option<Uuid>,
    pub organization_id: Option<Uuid>,
    pub contact_id: Option<Uuid>,
    pub partner_id: Option<Uuid>,
    pub import_id: Option<Uuid>,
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
    pub organization: BelongsTo<Option<Organization>>,
    #[belongs_to]
    pub contact: BelongsTo<Option<Contact>>,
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
