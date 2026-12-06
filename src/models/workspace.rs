use laravel::crypt::Encrypted;
use laravel::db::Condition;
use laravel::model::{BelongsTo, HasMany, model};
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
    pub telegram_deals_topic: Option<i32>,
    pub telegram_partners_topic: Option<i32>,
    pub telegram_commissions_topic: Option<i32>,
    pub telegram_team_topic: Option<i32>,
    pub telegram_automations_topic: Option<i32>,
    #[default]
    pub member_visibility: Visibility,
    pub quote_terms: Option<String>,
    #[default]
    pub tax_bps: i32,
    #[serde(skip)]
    pub reach_signing_secret: Option<Encrypted<String>>,
    #[default]
    pub ai_enabled: bool,
    #[default]
    pub ai_provider: AiProvider,
    #[serde(skip)]
    pub ai_openrouter_key: Option<Encrypted<String>>,
    #[serde(skip)]
    pub ai_anthropic_key: Option<Encrypted<String>>,
    #[serde(skip)]
    pub ai_openai_key: Option<Encrypted<String>>,
    pub ai_model: Option<String>,
    pub ai_quick_model: Option<String>,
    #[default]
    pub ai_applies_changes: bool,
    #[default]
    pub ai_sends_messages: bool,
    pub ai_budget_minor: Option<i64>,
    #[default]
    pub ai_budget_currency: String,
    pub places_monthly_limit: Option<i32>,
    #[default]
    pub places_used: i32,
    pub places_month: Option<String>,
    pub ideal_customer: Option<String>,
    pub quote_approval_bps: Option<i32>,
    pub brand_color: Option<String>,
    #[serde(skip)]
    pub logo_path: Option<String>,
    pub message_retention_days: Option<i32>,
    #[default]
    pub outreach_needs_consent: bool,
    #[default]
    pub outreach_follow_up_days: i32,
    #[default]
    pub outreach_close_days: i32,
    #[default]
    pub outreach_lose_deals: bool,
    pub outreach_opt_out_words: Option<String>,
    #[default]
    pub partners_enabled: bool,
    #[default]
    pub sms_alerts: bool,
    #[default]
    pub whatsapp_alerts: bool,
    pub deletion_requested_at: Option<Timestamp>,
    pub suspended_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

impl Workspace {
    pub fn is_available(&self) -> bool {
        self.deletion_requested_at.is_none() && self.suspended_at.is_none()
    }

    pub fn is_closing(&self) -> bool {
        self.deletion_requested_at.is_some()
    }

    pub fn is_suspended(&self) -> bool {
        self.suspended_at.is_some()
    }

    pub fn telegram_route(&self) -> Option<&str> {
        self.telegram_chat
            .as_deref()
            .map(str::trim)
            .filter(|chat| !chat.is_empty())
    }

    pub fn telegram_thread(&self, topic: AlertTopic) -> Option<i64> {
        match topic {
            AlertTopic::Deals => self.telegram_deals_topic,
            AlertTopic::Partners => self.telegram_partners_topic,
            AlertTopic::Commissions => self.telegram_commissions_topic,
            AlertTopic::Team => self.telegram_team_topic,
            AlertTopic::Automations => self.telegram_automations_topic,
        }
        .map(i64::from)
    }

    pub fn brand(&self) -> Brand {
        let logo = self.logo_path.as_deref().map(|path| {
            let file = path.rsplit('/').next().unwrap_or(path);
            let stem = file.rsplit_once('.').map_or(file, |(stem, _)| stem);
            format!("/logos/{}?v={stem}", self.id)
        });
        Brand {
            name: self.name.clone(),
            color: self.brand_color.clone(),
            logo,
        }
    }
}

#[derive(Clone, Debug, Serialize)]
pub struct Brand {
    pub name: String,
    pub color: Option<String>,
    pub logo: Option<String>,
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum AiProvider {
    #[default]
    Openrouter,
    Anthropic,
    Openai,
}

impl AiProvider {
    pub const ALL: [AiProvider; 3] = [AiProvider::Openrouter, AiProvider::Anthropic, AiProvider::Openai];

    pub fn as_str(self) -> &'static str {
        match self {
            AiProvider::Openrouter => "openrouter",
            AiProvider::Anthropic => "anthropic",
            AiProvider::Openai => "openai",
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum AlertTopic {
    Deals,
    Partners,
    Commissions,
    Team,
    Automations,
}

impl AlertTopic {
    pub const ALL: [AlertTopic; 5] = [
        AlertTopic::Deals,
        AlertTopic::Partners,
        AlertTopic::Commissions,
        AlertTopic::Team,
        AlertTopic::Automations,
    ];

    pub fn as_str(self) -> &'static str {
        match self {
            AlertTopic::Deals => "deals",
            AlertTopic::Partners => "partners",
            AlertTopic::Commissions => "commissions",
            AlertTopic::Team => "team",
            AlertTopic::Automations => "automations",
        }
    }

    pub fn column(self) -> String {
        format!("telegram_{}_topic", self.as_str())
    }

    pub fn is_for_partners(self) -> bool {
        matches!(self, AlertTopic::Partners | AlertTopic::Commissions)
    }

    pub fn describe(self) -> &'static str {
        match self {
            AlertTopic::Deals => "New deals, deals won and lost, and accepted quotes",
            AlertTopic::Partners => "Deal registrations from partners",
            AlertTopic::Commissions => "Commission accrued and paid",
            AlertTopic::Team => "New team members",
            AlertTopic::Automations => "Automation alerts",
        }
    }
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum Visibility {
    #[default]
    Everyone,
    Own,
    Team,
}

impl Visibility {
    pub const ALL: [Visibility; 3] = [Visibility::Everyone, Visibility::Team, Visibility::Own];

    pub fn as_str(self) -> &'static str {
        match self {
            Self::Everyone => "everyone",
            Self::Own => "own",
            Self::Team => "team",
        }
    }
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

#[model]
pub struct Team {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub name: String,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[has_many]
    pub members: HasMany<TeamMember>,
}

impl Team {
    pub fn is_live() -> Condition {
        Team::deleted_at.is_null()
    }
}

#[model]
pub struct TeamMember {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub team_id: Uuid,
    pub user_id: Uuid,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to]
    pub user: BelongsTo<User>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum TokenAbility {
    Read,
    Write,
}

#[model(table = "api_tokens")]
pub struct ApiToken {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub user_id: Uuid,
    pub name: String,
    pub prefix: String,
    #[serde(skip)]
    pub token_hash: String,
    pub ability: TokenAbility,
    pub last_used_at: Option<Timestamp>,
    pub expires_at: Option<Timestamp>,
    pub revoked_at: Option<Timestamp>,
    pub oauth_client_id: Option<Uuid>,
    #[serde(skip)]
    pub oauth_resource: Option<String>,
    #[serde(skip)]
    pub refresh_hash: Option<String>,
    #[serde(skip)]
    pub refresh_expires_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,

    #[belongs_to]
    pub user: BelongsTo<User>,
}

impl ApiToken {
    pub fn is_live() -> Condition {
        ApiToken::revoked_at.is_null()
    }
}

#[model(table = "oauth_clients")]
pub struct OauthClient {
    pub id: Uuid,
    pub client_id: String,
    pub name: String,
    #[serde(skip)]
    pub redirect_uris: String,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

#[model(table = "oauth_codes")]
pub struct OauthCode {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub user_id: Uuid,
    pub oauth_client_id: Uuid,
    #[serde(skip)]
    pub code_hash: String,
    pub redirect_uri: String,
    #[serde(skip)]
    pub code_challenge: String,
    pub ability: TokenAbility,
    pub resource: Option<String>,
    pub expires_at: Timestamp,
    pub used_at: Option<Timestamp>,
    pub created_at: Timestamp,
}

#[model]
pub struct WebhookEndpoint {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub url: String,
    pub description: Option<String>,
    pub events: String,
    #[serde(skip)]
    pub secret: Encrypted<String>,
    pub creator_id: Uuid,
    pub disabled_at: Option<Timestamp>,
    pub deleted_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

impl WebhookEndpoint {
    pub fn is_live() -> Condition {
        WebhookEndpoint::deleted_at.is_null()
    }

    pub fn wants(&self, event_type: &str) -> bool {
        self.events.split(',').map(str::trim).any(|wanted| {
            wanted == "*"
                || wanted == event_type
                || wanted.strip_suffix(".*").is_some_and(|prefix| {
                    event_type
                        .strip_prefix(prefix)
                        .is_some_and(|rest| rest.starts_with('.'))
                })
        })
    }
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum DeliveryStatus {
    #[default]
    Pending,
    Delivered,
    Failed,
}

#[model(table = "webhook_deliveries")]
pub struct WebhookDelivery {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub webhook_endpoint_id: Uuid,
    pub record_event_id: Uuid,
    pub event_type: String,
    pub payload: String,
    #[default]
    pub status: DeliveryStatus,
    #[default]
    pub attempts: i32,
    pub response_status: Option<i32>,
    pub last_error: Option<String>,
    pub delivered_at: Option<Timestamp>,
    pub failed_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}
