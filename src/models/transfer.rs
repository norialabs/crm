use laravel::model::{BelongsTo, model};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::Timestamp;
use serde::{Deserialize, Serialize};

use crate::models::User;

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum TransferKind {
    Organizations,
    Contacts,
    Partners,
    Products,
    Deals,
    Activities,
    Commissions,
}

impl TransferKind {
    pub fn importable(self) -> bool {
        self != TransferKind::Commissions
    }

    pub fn label(self) -> &'static str {
        match self {
            TransferKind::Organizations => "organizations",
            TransferKind::Contacts => "contacts",
            TransferKind::Partners => "partners",
            TransferKind::Products => "products",
            TransferKind::Deals => "deals",
            TransferKind::Activities => "activities",
            TransferKind::Commissions => "commissions",
        }
    }
}

#[model]
pub struct Import {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub kind: TransferKind,
    pub file_name: String,
    pub importer_id: Uuid,
    #[default]
    pub created_count: i32,
    #[default]
    pub updated_count: i32,
    #[default]
    pub skipped_count: i32,
    pub undone_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to(foreign_key = "importer_id")]
    pub importer: BelongsTo<User>,
}
