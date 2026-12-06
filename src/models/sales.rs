use laravel::crypt::Encrypted;
use laravel::db::Condition;
use laravel::model::{BelongsTo, HasMany, model};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::{Timestamp, civil::Date};
use serde::{Deserialize, Serialize};

use crate::models::{Deal, DealProduct, User};

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum QuoteStatus {
    Draft,
    Sent,
    Accepted,
    Declined,
}

impl QuoteStatus {
    pub fn as_str(self) -> &'static str {
        match self {
            QuoteStatus::Draft => "draft",
            QuoteStatus::Sent => "sent",
            QuoteStatus::Accepted => "accepted",
            QuoteStatus::Declined => "declined",
        }
    }
}

#[model]
pub struct Quote {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub deal_id: Uuid,
    pub number: i32,
    pub title: String,
    #[default]
    pub status: QuoteStatus,
    pub currency: String,
    #[default]
    pub subtotal_minor: i64,
    #[default]
    pub discount_minor: i64,
    #[default]
    pub tax_bps: i32,
    #[default]
    pub tax_minor: i64,
    #[default]
    pub total_minor: i64,
    pub valid_until: Date,
    pub notes: Option<String>,
    pub terms: Option<String>,
    #[serde(skip)]
    pub public_token: Option<Encrypted<String>>,
    #[serde(skip)]
    pub token_hash: Option<String>,
    pub creator_id: Uuid,
    pub sent_at: Option<Timestamp>,
    pub viewed_at: Option<Timestamp>,
    pub accepted_at: Option<Timestamp>,
    pub accepted_name: Option<String>,
    pub accepted_email: Option<String>,
    #[serde(skip)]
    pub accepted_ip: Option<String>,
    pub declined_at: Option<Timestamp>,
    pub declined_reason: Option<String>,
    pub approval_requested_at: Option<Timestamp>,
    pub approval_requester_id: Option<Uuid>,
    pub approved_at: Option<Timestamp>,
    pub approver_id: Option<Uuid>,
    pub approved_discount_bps: Option<i32>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to]
    pub deal: BelongsTo<Deal>,
    #[belongs_to(foreign_key = "creator_id")]
    pub creator: BelongsTo<User>,
    #[has_many]
    pub lines: HasMany<QuoteLine>,
}

impl Quote {
    pub fn is_live() -> Condition {
        Quote::deleted_at.is_null()
    }

    pub fn reference(&self) -> String {
        format!("Q-{:04}", self.number)
    }

    pub fn is_expired(&self, today: Date) -> bool {
        self.status == QuoteStatus::Sent && today > self.valid_until
    }
}

#[model]
pub struct QuoteLine {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub quote_id: Uuid,
    pub product_id: Option<Uuid>,
    pub name: String,
    pub description: Option<String>,
    #[default]
    pub quantity: i32,
    pub unit_price_minor: i64,
    pub currency: String,
    #[default]
    pub discount_bps: i32,
    pub total_minor: i64,
    #[default]
    pub position: i32,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

pub fn line_total(quantity: i32, unit_price_minor: i64, discount_bps: i32) -> i64 {
    DealProduct::line_total(quantity, unit_price_minor, discount_bps)
}

#[model]
pub struct Quota {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub user_id: Uuid,
    pub period_on: Date,
    pub amount_minor: i64,
    pub currency: String,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}
