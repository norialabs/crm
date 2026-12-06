use std::fmt;

use laravel::config::Section;
use laravel::time::ExactDuration;

#[derive(Debug, Clone, Section)]
pub struct Sentry {
    #[env("SENTRY_DSN")]
    pub dsn: Option<String>,
}

#[derive(Debug, Clone, Section)]
pub struct Telegram {
    #[env("TELEGRAM_BOT_TOKEN")]
    pub bot_token: Option<String>,
    #[env("TELEGRAM_OPS_CHAT")]
    pub ops_chat: Option<String>,
    #[env("TELEGRAM_OPS_TOPIC")]
    pub ops_topic: Option<i64>,
    #[env("TELEGRAM_API_URL", default = "https://api.telegram.org")]
    pub api_url: String,
}

#[derive(Debug, Clone, Section)]
pub struct Proxies {
    #[env("TRUSTED_PROXIES", separator = ",")]
    pub trusted: Vec<String>,
}

#[derive(Clone, Section)]
pub struct Reach {
    #[env("REACH_URL", default = "https://reach.noria.co.ke")]
    pub url: String,
    #[env("REACH_KEY")]
    pub key: Option<String>,
    #[env("REACH_KEY_PREFIX", default = "crm")]
    pub key_prefix: String,
    #[env("REACH_TIMEOUT", seconds, default = 10)]
    pub timeout: ExactDuration,
    #[env("REACH_ATTEMPTS", default = 3)]
    pub attempts: u32,
    #[env("REACH_RETRY_WINDOW", seconds, default = 20)]
    pub retry_window: ExactDuration,
    #[env("REACH_EMAIL_SENDER")]
    pub email_sender: Option<String>,
    #[env("REACH_SMS_SENDER")]
    pub sms_sender: Option<String>,
    #[env("REACH_TELEGRAM_SENDER")]
    pub telegram_sender: Option<String>,
    #[env("REACH_WHATSAPP_SENDER")]
    pub whatsapp_sender: Option<String>,
    #[env("REACH_WHATSAPP_ALERT_TEMPLATE")]
    pub alert_template: Option<String>,
    #[env("REACH_WHATSAPP_ALERT_LANGUAGE", default = "en")]
    pub alert_language: String,
    #[env("MAIL_SIGNIN_FALLBACK")]
    pub signin_fallback: Option<String>,
    #[env("REACH_ASSISTANT_SECRET")]
    pub hook_secret: Option<String>,
    #[env("REACH_TELEGRAM_BOT")]
    pub telegram_bot: Option<String>,
    #[env("REACH_WHATSAPP_NUMBER")]
    pub whatsapp_number: Option<String>,
}

impl Reach {
    pub fn key(&self) -> Option<&str> {
        self.key.as_deref().filter(|key| !key.trim().is_empty())
    }
}

impl fmt::Debug for Reach {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("Reach")
            .field("url", &self.url)
            .field("key", &self.key().map(|_| "[redacted]"))
            .field("key_prefix", &self.key_prefix)
            .field("timeout", &self.timeout)
            .field("attempts", &self.attempts)
            .field("retry_window", &self.retry_window)
            .field("signin_fallback", &self.signin_fallback)
            .finish_non_exhaustive()
    }
}

#[derive(Clone, Section)]
pub struct Ai {
    #[env("OPENROUTER_API_KEY")]
    pub api_key: Option<String>,
    #[env("OPENROUTER_BASE_URL", default = "https://openrouter.ai/api/v1")]
    pub base_url: String,
    #[env("ANTHROPIC_API_KEY")]
    pub anthropic_key: Option<String>,
    #[env("ANTHROPIC_BASE_URL", default = "https://api.anthropic.com")]
    pub anthropic_base_url: String,
    #[env("OPENAI_API_KEY")]
    pub openai_key: Option<String>,
    #[env("OPENAI_BASE_URL", default = "https://api.openai.com/v1")]
    pub openai_base_url: String,
}

impl fmt::Debug for Ai {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("Ai")
            .field("base_url", &self.base_url)
            .field("anthropic_base_url", &self.anthropic_base_url)
            .field("openai_base_url", &self.openai_base_url)
            .finish_non_exhaustive()
    }
}

#[derive(Clone, Section)]
pub struct Places {
    #[env("GOOGLE_MAPS_API_KEY")]
    pub key: Option<String>,
}

impl fmt::Debug for Places {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("Places").finish_non_exhaustive()
    }
}

#[derive(Clone, Section)]
pub struct Mailboxes {
    #[env("GOOGLE_CLIENT_ID")]
    pub google_client_id: Option<String>,
    #[env("GOOGLE_CLIENT_SECRET")]
    pub google_client_secret: Option<String>,
    #[env("CALCOM_ALLOWED_BASE_URLS", separator = ",")]
    pub calcom_allowed_base_urls: Vec<String>,
}

impl fmt::Debug for Mailboxes {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("Mailboxes")
            .field("google_client_id", &self.google_client_id)
            .finish_non_exhaustive()
    }
}
