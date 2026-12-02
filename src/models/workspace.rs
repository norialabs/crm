use laravel::db::Condition;
use laravel::model::{BelongsTo, model};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::Timestamp;
use serde::{Deserialize, Serialize};

use crate::models::User;

#[model]
pub struct Workspace {
    pub id: Uuid,
    pub name: String,
    pub slug: String,
    pub currency: String,
    #[default]
    pub timezone: String,
    pub telegram_chat: Option<String>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum Role {
    Owner,
    Admin,
    Member,
}

impl Role {
    pub fn can_manage_workspace(self) -> bool {
        matches!(self, Role::Owner | Role::Admin)
    }

    pub fn can_grant(self, role: Role) -> bool {
        match self {
            Role::Owner => true,
            Role::Admin => role != Role::Owner,
            Role::Member => false,
        }
    }
}

#[model]
pub struct Membership {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub user_id: Uuid,
    pub role: Role,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to]
    pub user: BelongsTo<User>,
    #[belongs_to]
    pub workspace: BelongsTo<Workspace>,
}

impl Membership {
    pub fn is_live() -> Condition {
        Membership::deleted_at.is_null()
    }
}

#[model]
pub struct Invitation {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub email: String,
    pub role: Role,
    #[serde(skip)]
    pub token_hash: String,
    pub inviter_id: Uuid,
    pub expires_at: Timestamp,
    pub accepted_at: Option<Timestamp>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to(foreign_key = "inviter_id")]
    pub inviter: BelongsTo<User>,
    #[belongs_to]
    pub workspace: BelongsTo<Workspace>,
}

impl Invitation {
    pub fn is_pending() -> Condition {
        Invitation::deleted_at.is_null() & Invitation::accepted_at.is_null() & Invitation::expires_at.is_future()
    }
}
