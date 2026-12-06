use laravel::crypt::Encrypted;
use laravel::db::Condition;
use laravel::model::{BelongsTo, model};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::Timestamp;
use serde::{Deserialize, Serialize};

use crate::models::{Contact, Deal, User};

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum Channel {
    Email,
    Whatsapp,
    Sms,
}

impl Channel {
    pub const ALL: [Channel; 3] = [Channel::Email, Channel::Whatsapp, Channel::Sms];

    pub fn as_str(self) -> &'static str {
        match self {
            Channel::Email => "email",
            Channel::Whatsapp => "whatsapp",
            Channel::Sms => "sms",
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum MessageStatus {
    Queued,
    Sent,
    Delivered,
    Read,
    Failed,
    Received,
}

#[model]
pub struct Message {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub channel: Channel,
    pub direction: String,
    pub provider: String,
    #[serde(skip)]
    pub external_id: Option<String>,
    pub thread_key: Option<String>,
    pub from_address: Option<String>,
    pub from_name: Option<String>,
    pub to_addresses: Option<String>,
    pub cc_addresses: Option<String>,
    pub subject: Option<String>,
    pub body_text: Option<String>,
    pub snippet: Option<String>,
    pub status: MessageStatus,
    pub error: Option<String>,
    pub sent_at: Timestamp,
    pub contact_id: Option<Uuid>,
    pub company_id: Option<Uuid>,
    pub deal_id: Option<Uuid>,
    pub partner_id: Option<Uuid>,
    pub mailbox_connection_id: Option<Uuid>,
    pub user_id: Option<Uuid>,
    pub ai_intent: Option<String>,
    #[serde(skip)]
    pub tracking_token: Option<String>,
    #[default]
    pub opens: i32,
    #[default]
    pub clicks: i32,
    pub opened_at: Option<Timestamp>,
    pub clicked_at: Option<Timestamp>,
    pub ai_sentiment: Option<String>,
    pub ai_summary: Option<String>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to]
    pub contact: BelongsTo<Option<Contact>>,
    #[belongs_to]
    pub deal: BelongsTo<Option<Deal>>,
    #[belongs_to]
    pub user: BelongsTo<Option<User>>,
}

impl Message {
    pub fn is_live() -> Condition {
        Message::deleted_at.is_null()
    }

    pub fn is_not_partner_only() -> Condition {
        Message::partner_id.is_null()
            | Message::deal_id.is_not_null()
            | Message::contact_id.is_not_null()
            | Message::company_id.is_not_null()
    }
}

#[model]
pub struct MailboxConnection {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub user_id: Uuid,
    pub provider: String,
    pub email: String,
    #[serde(skip)]
    pub access_token: Encrypted<String>,
    #[serde(skip)]
    pub refresh_token: Option<Encrypted<String>>,
    #[serde(skip)]
    pub expires_at: Option<Timestamp>,
    pub mail_synced_until: Option<Timestamp>,
    pub calendar_synced_at: Option<Timestamp>,
    #[default]
    pub status: String,
    pub last_error: Option<String>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

impl MailboxConnection {
    pub fn is_live() -> Condition {
        MailboxConnection::deleted_at.is_null()
    }
}

#[model]
pub struct BookingConnection {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub user_id: Uuid,
    pub provider: String,
    pub base_url: String,
    #[serde(skip)]
    pub api_key: Encrypted<String>,
    pub username: Option<String>,
    #[serde(skip)]
    pub webhook_id: Option<String>,
    #[serde(skip)]
    pub webhook_secret: Encrypted<String>,
    #[default]
    pub status: String,
    pub last_error: Option<String>,
    pub last_booking_at: Option<Timestamp>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

impl BookingConnection {
    pub fn is_live() -> Condition {
        BookingConnection::deleted_at.is_null()
    }
}

#[model]
pub struct MessageTemplate {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub name: String,
    pub channel: Channel,
    pub subject: Option<String>,
    pub body: String,
    pub creator_id: Uuid,
    #[default]
    pub shared: bool,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to(foreign_key = "creator_id")]
    pub creator: BelongsTo<User>,
}

impl MessageTemplate {
    pub fn is_live() -> Condition {
        MessageTemplate::deleted_at.is_null()
    }
}
