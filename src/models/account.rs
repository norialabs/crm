use laravel::db::Condition;
use laravel::model::{BelongsTo, model};
use laravel::str::Uuid;
use laravel::time::Timestamp;

use crate::models::{Partner, User};

#[model]
pub struct Organization {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub name: String,
    pub website: Option<String>,
    pub email: Option<String>,
    pub phone: Option<String>,
    pub city: Option<String>,
    pub country: Option<String>,
    pub owner_id: Option<Uuid>,
    pub notes: Option<String>,
    pub import_id: Option<Uuid>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to(foreign_key = "owner_id")]
    pub owner: BelongsTo<Option<User>>,
}

impl Organization {
    pub fn is_live() -> Condition {
        Organization::deleted_at.is_null()
    }
}

#[model]
pub struct Contact {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub organization_id: Option<Uuid>,
    pub partner_id: Option<Uuid>,
    pub first_name: String,
    pub last_name: Option<String>,
    pub job_title: Option<String>,
    pub email: Option<String>,
    pub phone: Option<String>,
    pub owner_id: Option<Uuid>,
    pub notes: Option<String>,
    pub import_id: Option<Uuid>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to]
    pub organization: BelongsTo<Option<Organization>>,
    #[belongs_to]
    pub partner: BelongsTo<Option<Partner>>,
    #[belongs_to(foreign_key = "owner_id")]
    pub owner: BelongsTo<Option<User>>,
}

impl Contact {
    pub fn is_live() -> Condition {
        Contact::deleted_at.is_null()
    }

    pub fn full_name(&self) -> String {
        match &self.last_name {
            Some(last) => format!("{} {last}", self.first_name),
            None => self.first_name.clone(),
        }
    }
}
