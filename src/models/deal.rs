use laravel::db::Condition;
use laravel::model::{BelongsTo, HasMany, model};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::{Timestamp, civil::Date};
use serde::{Deserialize, Serialize};

use crate::models::{Company, Contact, Partner, Pipeline, PipelineStage, Product, User};

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum DealStatus {
    Open,
    Won,
    Lost,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum ForecastCategory {
    Pipeline,
    BestCase,
    Commit,
    Omitted,
}

impl ForecastCategory {
    pub const ALL: [Self; 4] = [Self::Pipeline, Self::BestCase, Self::Commit, Self::Omitted];

    pub fn by_probability(probability: i16) -> Self {
        match probability {
            80.. => Self::Commit,
            50.. => Self::BestCase,
            _ => Self::Pipeline,
        }
    }
}

#[model]
pub struct Deal {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub pipeline_id: Uuid,
    pub pipeline_stage_id: Uuid,
    pub title: String,
    pub company_id: Option<Uuid>,
    pub contact_id: Option<Uuid>,
    pub partner_id: Option<Uuid>,
    pub owner_id: Uuid,
    #[default]
    pub value_minor: i64,
    #[default]
    pub base_value_minor: i64,
    pub currency: String,
    pub expected_close_on: Option<Date>,
    pub forecast_category: Option<ForecastCategory>,
    pub rot_alerted_at: Option<Timestamp>,
    pub health_score: Option<i16>,
    pub health_reasons: Option<String>,
    pub health_checked_at: Option<Timestamp>,
    #[default]
    pub status: DealStatus,
    pub stage_entered_at: Timestamp,
    pub closed_at: Option<Timestamp>,
    pub lost_reason: Option<String>,
    pub won_reason: Option<String>,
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
    pub company: BelongsTo<Option<Company>>,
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
        Self::line_total(self.quantity, self.unit_price_minor, self.discount_bps)
    }

    pub fn line_total(quantity: i32, unit_price_minor: i64, discount_bps: i32) -> i64 {
        let gross = i128::from(unit_price_minor) * i128::from(quantity);
        let net = gross * i128::from(10_000 - discount_bps);

        crate::money::saturate(crate::money::divide_rounded(net, 10_000))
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

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum CloseOutcome {
    Won,
    Lost,
}

#[model]
pub struct CloseReason {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub outcome: CloseOutcome,
    pub label: String,
    pub position: i32,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

impl CloseReason {
    pub async fn for_workspace(workspace_id: Uuid) -> laravel::Result<Vec<Self>> {
        Self::query()
            .filter(Self::workspace_id.eq(workspace_id))
            .order_by(Self::outcome)
            .order_by(Self::position)
            .order_by(Self::id)
            .get()
            .await
    }
}

#[model]
pub struct ExchangeRate {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub currency: String,
    pub minor_rate: laravel::numeric::Decimal,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}
