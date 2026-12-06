use laravel::db::Condition;
use laravel::model::{BelongsTo, model};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::{Timestamp, civil::Date};
use serde::{Deserialize, Serialize};

use crate::models::{Deal, Product, User};

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum PartnerStatus {
    Prospect,
    Onboarding,
    Active,
    Paused,
    Ended,
}

#[model]
pub struct Partner {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub name: String,
    pub status: PartnerStatus,
    #[default]
    pub commission_bps: i32,
    pub website: Option<String>,
    pub email: Option<String>,
    pub phone: Option<String>,
    pub city: Option<String>,
    pub country: Option<String>,
    pub owner_id: Option<Uuid>,
    pub joined_on: Option<Date>,
    pub notes: Option<String>,
    pub import_id: Option<Uuid>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to(foreign_key = "owner_id")]
    pub owner: BelongsTo<Option<User>>,
}

impl Partner {
    pub fn is_live() -> Condition {
        Partner::deleted_at.is_null()
    }
}

#[model]
pub struct PartnerProduct {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub partner_id: Uuid,
    pub product_id: Uuid,
    pub commission_bps: Option<i32>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to]
    pub product: BelongsTo<Product>,
}

impl PartnerProduct {
    pub fn is_live() -> Condition {
        PartnerProduct::deleted_at.is_null()
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum CommissionStatus {
    Accrued,
    Approved,
    Paid,
    Void,
}

#[model]
pub struct Commission {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub partner_id: Uuid,
    pub deal_id: Uuid,
    pub base_minor: i64,
    pub rate_bps: i32,
    pub amount_minor: i64,
    pub currency: String,
    #[default]
    pub status: CommissionStatus,
    pub reference: Option<String>,
    pub approved_at: Option<Timestamp>,
    pub paid_at: Option<Timestamp>,
    pub voided_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to]
    pub partner: BelongsTo<Partner>,
    #[belongs_to]
    pub deal: BelongsTo<Deal>,
}

impl Commission {
    pub fn is_live() -> Condition {
        Commission::status.ne(CommissionStatus::Void)
    }

    pub fn is_unpaid() -> Condition {
        Commission::status.is_in([CommissionStatus::Accrued, CommissionStatus::Approved])
    }
}

#[model]
pub struct PortalUser {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub partner_id: Uuid,
    pub email: String,
    pub name: String,
    pub inviter_id: Uuid,
    pub last_signed_in_at: Option<Timestamp>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to]
    pub partner: BelongsTo<Partner>,
}

impl PortalUser {
    pub fn is_live() -> Condition {
        PortalUser::deleted_at.is_null()
    }
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum RegistrationStatus {
    #[default]
    Pending,
    Approved,
    Rejected,
}

#[model]
pub struct DealRegistration {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub partner_id: Uuid,
    pub portal_user_id: Uuid,
    pub company_name: String,
    pub contact_name: String,
    pub contact_email: Option<String>,
    pub contact_phone: Option<String>,
    #[default]
    pub estimated_value_minor: i64,
    pub currency: String,
    pub expected_close_on: Option<Date>,
    pub notes: Option<String>,
    #[default]
    pub status: RegistrationStatus,
    pub decider_id: Option<Uuid>,
    pub decided_at: Option<Timestamp>,
    pub decision_note: Option<String>,
    pub deal_id: Option<Uuid>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to]
    pub portal_user: BelongsTo<PortalUser>,
}
