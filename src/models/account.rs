use laravel::db::Condition;
use laravel::model::{BelongsTo, model};
use laravel::str::Uuid;
use laravel::time::Timestamp;

use crate::models::{Partner, User};

#[model(table = "companies")]
pub struct Company {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub name: String,
    pub website: Option<String>,
    pub website_status: Option<String>,
    pub website_checked_at: Option<Timestamp>,
    pub website_checked_url: Option<String>,
    pub outreach_opted_out_at: Option<Timestamp>,
    pub discovery_source_url: Option<String>,
    pub discovered_at: Option<Timestamp>,
    pub phone_source_url: Option<String>,
    pub phone_source_at: Option<Timestamp>,
    pub email_source_url: Option<String>,
    pub email_source_at: Option<Timestamp>,
    pub email: Option<String>,
    pub phone: Option<String>,
    pub city: Option<String>,
    pub country: Option<String>,
    pub owner_id: Option<Uuid>,
    pub notes: Option<String>,
    pub score: Option<i16>,
    pub score_reasons: Option<String>,
    pub import_id: Option<Uuid>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to(foreign_key = "owner_id")]
    pub owner: BelongsTo<Option<User>>,
}

impl Company {
    pub fn is_live() -> Condition {
        Company::deleted_at.is_null()
    }
}

#[model]
pub struct Contact {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub company_id: Option<Uuid>,
    pub partner_id: Option<Uuid>,
    pub first_name: String,
    pub last_name: Option<String>,
    pub job_title: Option<String>,
    pub email: Option<String>,
    pub phone: Option<String>,
    pub owner_id: Option<Uuid>,
    pub notes: Option<String>,
    pub score: Option<i16>,
    pub score_reasons: Option<String>,
    pub import_id: Option<Uuid>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to]
    pub company: BelongsTo<Option<Company>>,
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

pub const CONSENT_CHANNELS: [&str; 4] = ["email", "whatsapp", "sms", "phone"];

pub const CONSENT_BASES: [&str; 4] = ["consent", "contract", "legitimate_interest", "legal_obligation"];

#[model(table = "contact_consents")]
pub struct Consent {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub contact_id: Uuid,
    pub channel: String,
    pub status: String,
    pub basis: String,
    pub source: String,
    pub note: Option<String>,
    pub recorder_id: Option<Uuid>,
    pub recorded_at: Timestamp,

    #[belongs_to(foreign_key = "recorder_id")]
    pub recorder: BelongsTo<Option<User>>,
}

#[model]
pub struct DataRequest {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub contact_id: Uuid,
    pub kind: String,
    pub handler_id: Uuid,
    pub note: Option<String>,
    pub completed_at: Timestamp,

    #[belongs_to(foreign_key = "handler_id")]
    pub handler: BelongsTo<User>,
}
