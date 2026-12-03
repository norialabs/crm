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
    #[env("MAIL_SIGNIN_FALLBACK")]
    pub signin_fallback: Option<String>,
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
