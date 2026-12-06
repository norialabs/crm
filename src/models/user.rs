use laravel::auth::{Authenticatable, RememberToken};
use laravel::crypt::Encrypted;
use laravel::db::Condition;
use laravel::hash::PasswordHash;
use laravel::mail::Address;
use laravel::model::{Faker, IntoCreate, create, factory, model};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::Timestamp;
use serde::{Deserialize, Serialize};

#[model]
#[derive(Authenticatable)]
pub struct User {
    pub id: Uuid,
    pub name: String,
    pub email: String,
    pub email_verified_at: Option<Timestamp>,
    pub phone: Option<String>,
    #[serde(skip)]
    pub telegram_chat: Option<String>,
    #[serde(skip)]
    pub whatsapp_phone: Option<String>,
    #[serde(rename = "avatar")]
    pub avatar_path: Option<String>,
    #[serde(skip)]
    pub current_workspace_id: Option<Uuid>,
    #[serde(skip)]
    pub password: Option<PasswordHash>,
    #[serde(skip)]
    pub remember_token: Option<RememberToken>,
    #[serde(skip)]
    pub two_factor_secret: Option<Encrypted<String>>,
    #[serde(skip)]
    pub two_factor_recovery_codes: Option<Encrypted<Vec<String>>>,
    pub two_factor_confirmed_at: Option<Timestamp>,
    #[serde(skip)]
    pub two_factor_last_step: Option<i64>,
    pub platform_role: Option<PlatformRole>,
    #[serde(skip)]
    pub retired_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

impl User {
    pub fn is_platform_owner(&self) -> bool {
        self.platform_role == Some(PlatformRole::Owner) && self.retired_at.is_none()
    }

    pub fn has_two_factor(&self) -> bool {
        self.two_factor_confirmed_at.is_some() && self.two_factor_secret.is_some()
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum PlatformRole {
    Owner,
}

pub fn normalize_phone(raw: &str) -> Option<String> {
    let mut phone: String = raw
        .trim()
        .chars()
        .filter(|c| !matches!(c, ' ' | '-' | '.' | '(' | ')'))
        .collect();
    if let Some(rest) = phone.strip_prefix("00") {
        phone = format!("+{rest}");
    }
    let digits = phone.strip_prefix('+')?;
    let valid =
        (8..=15).contains(&digits.len()) && digits.chars().all(|c| c.is_ascii_digit()) && !digits.starts_with('0');

    valid.then_some(phone)
}

#[model]
pub struct UserIdentity {
    pub id: Uuid,
    pub user_id: Uuid,
    pub provider: String,
    #[serde(skip)]
    pub subject: String,
    pub email: Option<String>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

impl From<&User> for Address {
    fn from(user: &User) -> Self {
        Address::new(&user.email).with_name(&user.name)
    }
}

#[factory(User)]
pub struct UserFactory;

impl UserFactory {
    fn definition(fake: &mut Faker) -> impl IntoCreate<User> {
        create!(User {
            name: fake.name(),
            email: fake.unique().email(),
            email_verified_at: laravel::now(),
            password: "password",
        })
    }
}

#[model]
pub struct Passkey {
    pub id: Uuid,
    pub user_id: Uuid,
    pub name: String,
    #[serde(skip)]
    pub credential_id: String,
    #[serde(skip)]
    pub public_key: String,
    pub algorithm: i32,
    #[serde(skip)]
    #[default]
    pub sign_count: i64,
    pub last_used_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

#[model]
pub struct Notification {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub user_id: Uuid,
    pub kind: String,
    pub title: String,
    pub body: Option<String>,
    pub url: String,
    pub read_at: Option<Timestamp>,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}

impl Notification {
    pub fn is_unread() -> Condition {
        Notification::read_at.is_null()
    }
}

#[model]
pub struct NotificationPreference {
    pub id: Uuid,
    pub workspace_id: Uuid,
    pub user_id: Uuid,
    pub kind: String,
    pub in_app: bool,
    pub email: bool,
    #[default]
    pub sms: bool,
    #[default]
    pub whatsapp: bool,
    #[default]
    pub telegram: bool,
    pub created_at: Timestamp,
    pub updated_at: Timestamp,
}
