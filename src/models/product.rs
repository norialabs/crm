use laravel::db::Condition;
use laravel::model::model;
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::Timestamp;
use serde::{Deserialize, Serialize};

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum BillingPeriod {
    OneOff,
    Monthly,
    Quarterly,
    Yearly,
}

#[model]
pub struct Product {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub name: String,
    pub code: String,
    pub description: Option<String>,
    #[default]
    pub price_minor: i64,
    pub currency: String,
    pub billing_period: BillingPeriod,
    pub import_id: Option<Uuid>,
    pub archived_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

impl Product {
    pub fn is_active() -> Condition {
        Product::archived_at.is_null()
    }
}
