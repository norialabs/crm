use laravel::db::Condition;
use laravel::model::{BelongsTo, HasMany, model};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::{Timestamp, civil::Date};
use serde::{Deserialize, Serialize};

use crate::models::{Contact, Organization, Partner, Pipeline, PipelineStage, Product, User};

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum DealStatus {
    Open,
    Won,
    Lost,
}

#[model]
pub struct Deal {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub pipeline_id: Uuid,
    pub pipeline_stage_id: Uuid,
    pub title: String,
    pub organization_id: Option<Uuid>,
    pub contact_id: Option<Uuid>,
    pub partner_id: Option<Uuid>,
    pub owner_id: Uuid,
    #[default]
    pub value_minor: i64,
    pub currency: String,
    pub expected_close_on: Option<Date>,
    #[default]
    pub status: DealStatus,
    pub stage_entered_at: Timestamp,
    pub closed_at: Option<Timestamp>,
    pub lost_reason: Option<String>,
    pub description: Option<String>,
    pub import_id: Option<Uuid>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to]
    pub pipeline: BelongsTo<Pipeline>,
    #[belongs_to]
    pub pipeline_stage: BelongsTo<PipelineStage>,
    #[belongs_to]
    pub organization: BelongsTo<Option<Organization>>,
    #[belongs_to]
    pub contact: BelongsTo<Option<Contact>>,
    #[belongs_to]
    pub partner: BelongsTo<Option<Partner>>,
    #[belongs_to(foreign_key = "owner_id")]
    pub owner: BelongsTo<User>,
    #[has_many]
    pub products: HasMany<DealProduct>,
}

impl Deal {
    pub fn is_live() -> Condition {
        Deal::deleted_at.is_null()
    }

    pub fn is_open() -> Condition {
        Deal::deleted_at.is_null() & Deal::status.eq(DealStatus::Open)
    }
}

#[model]
pub struct DealProduct {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub deal_id: Uuid,
    pub product_id: Uuid,
    #[default]
    pub quantity: i32,
    pub unit_price_minor: i64,
    pub currency: String,
    #[default]
    pub discount_bps: i32,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to]
    pub product: BelongsTo<Product>,
}

impl DealProduct {
    pub fn is_live() -> Condition {
        DealProduct::deleted_at.is_null()
    }

    pub fn total_minor(&self) -> i64 {
        let gross = i128::from(self.unit_price_minor) * i128::from(self.quantity);
        let net = gross * i128::from(10_000 - self.discount_bps) / 10_000;

        i64::try_from(net).unwrap_or(i64::MAX)
    }
}

#[model]
pub struct DealStageChange {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub deal_id: Uuid,
    pub from_stage_id: Option<Uuid>,
    pub to_stage_id: Uuid,
    pub from_status: Option<DealStatus>,
    pub to_status: DealStatus,
    pub changer_id: Uuid,
    pub changed_at: Timestamp,

    #[belongs_to(foreign_key = "changer_id")]
    pub changer: BelongsTo<User>,
}
