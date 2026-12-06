use laravel::model::{BelongsTo, model};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::Timestamp;
use serde::{Deserialize, Serialize};

use crate::models::User;

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum TransferKind {
    Companies,
    Contacts,
    Partners,
    Products,
    Deals,
    Activities,
    Objects,
    Commissions,
}

impl TransferKind {
    pub fn importable(self) -> bool {
        self != TransferKind::Commissions
    }

    pub fn label(self) -> &'static str {
        match self {
            TransferKind::Companies => "companies",
            TransferKind::Contacts => "contacts",
            TransferKind::Partners => "partners",
            TransferKind::Products => "products",
            TransferKind::Deals => "deals",
            TransferKind::Activities => "timeline",
            TransferKind::Objects => "records",
            TransferKind::Commissions => "commissions",
        }
    }

    pub const ALL: [TransferKind; 8] = [
        TransferKind::Companies,
        TransferKind::Contacts,
        TransferKind::Partners,
        TransferKind::Products,
        TransferKind::Deals,
        TransferKind::Activities,
        TransferKind::Objects,
        TransferKind::Commissions,
    ];

    pub fn labelled(label: &str) -> Option<TransferKind> {
        TransferKind::ALL.into_iter().find(|kind| kind.label() == label)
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
