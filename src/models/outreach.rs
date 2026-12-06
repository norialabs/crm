use laravel::db::Condition;
use laravel::model::{BelongsTo, model};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::Timestamp;
use serde::{Deserialize, Serialize};

use crate::models::{Channel, Company};

#[model]
pub struct OutreachEntry {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub company_id: Uuid,
    pub owner_id: Uuid,
    pub task_id: Option<Uuid>,
    pub deal_id: Option<Uuid>,
    pub first_stage_id: Option<Uuid>,
    pub reply_stage_id: Option<Uuid>,
    pub channel: Channel,
    #[serde(skip)]
    pub recipient_phone: Option<String>,
    pub draft: String,
    pub segment: Option<String>,
    #[default]
    pub priority: i32,
    #[default]
    pub needs_site_problem: bool,
    pub due_at: Timestamp,
    pub sent_at: Option<Timestamp>,
    pub followed_up_at: Option<Timestamp>,
    pub replied_at: Option<Timestamp>,
    pub finished_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to]
    pub company: BelongsTo<Company>,
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum SiteFilter {
    #[default]
    Any,
    Missing,
    Broken,
    MissingOrBroken,
}

impl SiteFilter {
    pub const ALL: [SiteFilter; 4] = [
        SiteFilter::Any,
        SiteFilter::Missing,
        SiteFilter::Broken,
        SiteFilter::MissingOrBroken,
    ];

    pub fn allows(self, has_website: bool, status: &str) -> bool {
        let broken = has_website && !status.is_empty() && status != "working";
        match self {
            SiteFilter::Missing => !has_website,
            SiteFilter::Broken => broken,
            SiteFilter::MissingOrBroken => !has_website || broken,
            SiteFilter::Any => true,
        }
    }
}

#[model]
pub struct DiscoverySearch {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub owner_id: Uuid,
    pub town: String,
    pub keyword: String,
    #[default]
    pub every_days: i32,
    #[default]
    pub site_filter: SiteFilter,
    #[default]
    pub auto_add: bool,
    #[default]
    pub auto_queue: bool,
    #[default]
    pub channel: Channel,
    pub next_run_at: Timestamp,
    pub last_run_at: Option<Timestamp>,
    #[default]
    pub last_found: i32,
    pub last_error: Option<String>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

impl DiscoverySearch {
    pub fn is_live() -> Condition {
        DiscoverySearch::deleted_at.is_null()
    }
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum DiscoveryStatus {
    #[default]
    New,
    Added,
    Dismissed,
}

#[model]
pub struct Discovery {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub search_id: Option<Uuid>,
    pub source_url: String,
    pub name: String,
    pub category: Option<String>,
    pub website: Option<String>,
    pub website_status: Option<String>,
    pub phone: Option<String>,
    pub city: Option<String>,
    #[default]
    pub status: DiscoveryStatus,
    pub company_id: Option<Uuid>,
    #[serde(skip)]
    #[default]
    pub outreach_pending: bool,
    pub decided_by: Option<Uuid>,
    pub decided_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}
