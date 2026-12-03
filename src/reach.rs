use std::fmt;
use std::time::{Duration, Instant};

use base64::Engine as _;
use laravel::crypt;
use laravel::http::client::{self, Response};
use laravel::mail::{Email, SentMessage, Transport};
use laravel::queue::{self, Attempt, Queueable, job};
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value, json};

use crate::config::services::Reach as ReachConfig;
use crate::telegram::TelegramMessage;

const IN_PROGRESS_WAIT: Duration = Duration::from_secs(2);

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Channel {
    Email,
    Sms,
    Telegram,
    Whatsapp,
}

impl Channel {
    fn name(self) -> &'static str {
        match self {
            Channel::Email => "email",
            Channel::Sms => "sms",
            Channel::Telegram => "telegram",
            Channel::Whatsapp => "whatsapp",
        }
    }

    fn sender(self, config: &ReachConfig) -> Option<&str> {
        match self {
            Channel::Email => config.email_sender.as_deref(),
            Channel::Sms => config.sms_sender.as_deref(),
            Channel::Telegram => config.telegram_sender.as_deref(),
            Channel::Whatsapp => config.whatsapp_sender.as_deref(),
        }
        .filter(|sender| !sender.trim().is_empty())
    }
}

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct Outgoing {
    pub channel: Channel,
    pub key: String,
    pub body: Map<String, Value>,
}

impl Outgoing {
    fn new(channel: Channel, key: &str, to: &str) -> Self {
        let config = settings();
        let mut body = Map::new();
        body.insert("channel".to_owned(), json!(channel.name()));
        body.insert("to".to_owned(), json!(to));
        if let Some(sender) = channel.sender(&config) {
            body.insert("sender_id".to_owned(), json!(sender));
        }

        Outgoing {
            channel,
            key: format!("{}:{}:{key}", config.key_prefix, channel.name()),
            body,
        }
    }

    fn set(mut self, field: &str, value: impl Into<Value>) -> Self {
        self.body.insert(field.to_owned(), value.into());
        self
    }

    pub fn sensitive(self) -> Self {
        self.set("sensitive", true)
    }

    pub fn reference(self, reference: &str) -> Self {
        self.set("reference", reference)
    }

    pub fn sms(to: &str, text: &str, key: &str) -> Self {
        Outgoing::new(Channel::Sms, key, to).set("text", text)
    }

    pub fn telegram(chat: &str, message: &TelegramMessage) -> Self {
        let key = if message.key().is_empty() {
            laravel::str::uuid7().to_string()
        } else {
            message.key().to_owned()
        };
        let buttons: Vec<Value> = message
            .link_buttons()
            .into_iter()
            .map(|button| json!({ "text": button.label, "url": button.url }))
            .collect();

        let outgoing = Outgoing::new(Channel::Telegram, &key, chat)
            .set("text", message.html())
            .set("parse_mode", "HTML")
            .set("disable_link_preview", true);

        if buttons.is_empty() {
            outgoing
        } else {
            outgoing.set("buttons", buttons)
        }
    }

    pub fn whatsapp_template(to: &str, template: &str, language: &str, parameters: &[&str], key: &str) -> Self {
        let mut definition = json!({ "name": template, "language": { "code": language } });
        if !parameters.is_empty() {
            let values: Vec<Value> = parameters
                .iter()
                .map(|text| json!({ "type": "text", "text": text }))
                .collect();
            definition["components"] = json!([{ "type": "body", "parameters": values }]);
        }

        Outgoing::new(Channel::Whatsapp, key, to).set("template", definition)
    }

    pub async fn emails(email: &Email) -> laravel::Result<Vec<Outgoing>> {
        let mut attachments = Vec::with_capacity(email.attachments().len());
        for attachment in email.attachments() {
            let mut file = json!({
                "filename": attachment.file_name(),
                "content_type": attachment.mime_type(),
                "content": base64::engine::general_purpose::STANDARD.encode(attachment.bytes().await?),
            });
            if let Some(content_id) = attachment.content_id() {
                file["content_id"] = json!(content_id);
            }
            attachments.push(file);
        }

        let headers: Map<String, Value> = email
            .headers()
            .iter()
            .filter(|(name, _)| allowed_header(name))
            .map(|(name, value)| (name.clone(), json!(value)))
            .collect();

        let recipients = email.to().iter().chain(email.cc()).chain(email.bcc());

        Ok(recipients
            .enumerate()
            .map(|(index, recipient)| {
                let mut outgoing = Outgoing::new(
                    Channel::Email,
                    &format!("{}:{index}", email.id()),
                    &recipient.email().to_lowercase(),
                )
                .set("subject", email.subject())
                .set("from", email.from().email().to_lowercase());

                if let Some(name) = email.from().name() {
                    outgoing = outgoing.set("from_name", name);
                }
                if let Some(reply_to) = email.reply_to().first() {
                    outgoing = outgoing.set("reply_to", reply_to.email().to_lowercase());
                }
                if let Some(text) = email.text() {
                    outgoing = outgoing.set("text", text);
                }
                if let Some(html) = email.html() {
                    outgoing = outgoing.set("html", html);
                }
                if !headers.is_empty() {
                    outgoing = outgoing.set("headers", headers.clone());
                }
                if !attachments.is_empty() {
                    outgoing = outgoing.set("attachments", attachments.clone());
                }
                outgoing
            })
            .collect())
    }

    fn is_sensitive(&self) -> bool {
        self.body.get("sensitive").and_then(Value::as_bool).unwrap_or(false)
    }

    fn recipient(&self) -> &str {
        self.body.get("to").and_then(Value::as_str).unwrap_or_default()
    }
}

fn allowed_header(name: &str) -> bool {
    let name = name.to_ascii_lowercase();
    name == "list-unsubscribe" || name == "list-unsubscribe-post" || name.starts_with("x-")
}

#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Accepted {
    pub id: Option<String>,
    pub status: Option<String>,
    pub replayed: bool,
}

#[derive(Debug)]
pub enum Failure {
    Refused {
        status: u16,
        code: String,
        message: String,
        response: Option<Box<client::Error>>,
    },
    Unavailable {
        reason: String,
        retry_after: Option<Duration>,
    },
}

impl Failure {
    pub fn is_unavailable(&self) -> bool {
        matches!(self, Failure::Unavailable { .. })
    }

    fn retry_after(&self) -> Option<Duration> {
        match self {
            Failure::Unavailable { retry_after, .. } => *retry_after,
            Failure::Refused { .. } => None,
        }
    }
}

impl fmt::Display for Failure {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Failure::Refused {
                status, code, message, ..
            } => write!(f, "Reach refused the message ({status} {code}): {message}"),
            Failure::Unavailable { reason, .. } => write!(f, "Reach is unavailable: {reason}"),
        }
    }
}

impl std::error::Error for Failure {
    fn source(&self) -> Option<&(dyn std::error::Error + 'static)> {
        match self {
            Failure::Refused {
                response: Some(response),
                ..
            } => Some(response.as_ref()),
            _ => None,
        }
    }
}

fn settings() -> ReachConfig {
    laravel::config().section::<ReachConfig>().clone()
}

pub fn configured() -> bool {
    settings().key().is_some()
}

pub async fn send(outgoing: &Outgoing) -> Result<Accepted, Failure> {
    let config = settings();
    let Some(key) = config.key().map(str::to_owned) else {
        return Err(Failure::Refused {
            status: 0,
            code: "not_configured".to_owned(),
            message: "REACH_KEY is not set".to_owned(),
            response: None,
        });
    };

    let window = Duration::from(config.retry_window);
    let started = Instant::now();
    let attempts = config.attempts.max(1);

    for number in 1..=attempts {
        match post(&config, &key, outgoing).await {
            Ok(accepted) => return Ok(accepted),
            Err(failure) if failure.is_unavailable() && number < attempts => {
                let wait = failure
                    .retry_after()
                    .unwrap_or_else(|| Duration::from_millis(250 * 2_u64.pow(number - 1)));
                if started.elapsed() + wait > window {
                    return Err(failure);
                }
                tracing::warn!(target: "reach", channel = outgoing.channel.name(), attempt = number, %failure, "Retrying the Reach request");
                tokio::time::sleep(wait).await;
            }
            Err(failure) => return Err(failure),
        }
    }

    unreachable!("the last attempt always returns")
}

async fn post(config: &ReachConfig, token: &str, outgoing: &Outgoing) -> Result<Accepted, Failure> {
    let url = format!("{}/v1/messages", config.url.trim_end_matches('/'));

    let response = client::post(url)
        .token(token)
        .header("Idempotency-Key", &outgoing.key)
        .accept_json()
        .json(&outgoing.body)
        .timeout(Duration::from(config.timeout))
        .await
        .map_err(|error| Failure::Unavailable {
            reason: match &error {
                client::Error::Connection(connection) if connection.is_timeout() => "the request timed out".to_owned(),
                _ => "it could not be reached".to_owned(),
            },
            retry_after: None,
        })?;

    let status = response.status().as_u16();

    if response.status().is_success() {
        let body: Value = response.json().unwrap_or_default();
        return Ok(Accepted {
            id: body.get("id").and_then(Value::as_str).map(str::to_owned),
            status: body.get("status").and_then(Value::as_str).map(str::to_owned),
            replayed: body.get("replayed").and_then(Value::as_bool).unwrap_or(false),
        });
    }

    let retry_after = retry_after(&response);
    let body: Value = response.json().unwrap_or_default();
    let code = body["error"]["code"].as_str().unwrap_or("error").to_owned();
    let message = body["error"]["message"]
        .as_str()
        .map_or_else(|| format!("status {status}"), str::to_owned);

    match status {
        409 if code == "request_in_progress" => Err(Failure::Unavailable {
            reason: message,
            retry_after: Some(retry_after.unwrap_or(IN_PROGRESS_WAIT)),
        }),
        408 | 425 | 429 | 500..=599 => Err(Failure::Unavailable {
            reason: message,
            retry_after,
        }),
        _ => Err(Failure::Refused {
            status,
            code,
            message,
            response: Some(Box::new(client::Error::Status(Box::new(response)))),
        }),
    }
}

fn retry_after(response: &Response) -> Option<Duration> {
    response
        .header("retry-after")
        .and_then(|value| value.trim().parse::<u64>().ok())
        .map(Duration::from_secs)
}

pub async fn deliver(outgoing: Outgoing) -> laravel::Result<()> {
    if !configured() {
        log_unsent(&outgoing);
        return Ok(());
    }

    match send(&outgoing).await {
        Ok(_) => Ok(()),
        Err(failure) if failure.is_unavailable() => hold(outgoing, &failure).await,
        Err(failure) => Err(failure.into()),
    }
}

pub async fn queue(outgoing: Outgoing) -> laravel::Result<()> {
    if !configured() {
        log_unsent(&outgoing);
        return Ok(());
    }

    queue::dispatch(Outbox {
        sealed: crypt::encrypt(&outgoing)?,
    })
    .await?;

    Ok(())
}

async fn hold(outgoing: Outgoing, failure: &Failure) -> laravel::Result<()> {
    tracing::warn!(target: "reach", channel = outgoing.channel.name(), %failure, "Reach is unavailable, so the message waits in the outbox");

    let delay = failure.retry_after().unwrap_or(Duration::from_secs(30));
    queue::dispatch(Outbox {
        sealed: crypt::encrypt(&outgoing)?,
    })
    .delay(delay)
    .await?;

    Ok(())
}

fn log_unsent(outgoing: &Outgoing) {
    if outgoing.is_sensitive() {
        tracing::info!(target: "reach", channel = outgoing.channel.name(), to = outgoing.recipient(), "Reach is not configured, so the sensitive message was not sent");
    } else {
        tracing::info!(target: "reach", channel = outgoing.channel.name(), to = outgoing.recipient(), body = %serde_json::Value::Object(outgoing.body.clone()), "Reach is not configured, so the message was logged");
    }
}

#[derive(Queueable)]
pub struct Outbox {
    sealed: String,
}

#[job(
    name = "reach.outbox",
    retry_for = 24.hours(),
    backoff = [30.seconds(), 2.minutes(), 10.minutes(), 30.minutes(), 1.hours()],
)]
impl Outbox {
    async fn handle(self, attempt: &Attempt) -> laravel::Result<()> {
        let outgoing: Outgoing = crypt::decrypt(&self.sealed)?;

        match send(&outgoing).await {
            Ok(_) => Ok(()),
            Err(failure @ Failure::Refused { .. }) => {
                attempt.fail(laravel::Error::from(failure));
                Ok(())
            }
            Err(failure) => match failure.retry_after() {
                Some(delay) => {
                    attempt.release(delay);
                    Ok(())
                }
                None => Err(failure.into()),
            },
        }
    }
}

#[derive(Clone, Copy, Debug, Default)]
pub struct MailMode {
    pub sensitive: bool,
    pub immediate: bool,
}

pub struct ReachMail {
    pub mode: MailMode,
}

impl Transport for ReachMail {
    async fn send(&self, email: &Email) -> laravel::Result<SentMessage> {
        if !configured() {
            return Err(laravel::Error::msg("MAIL_MAILER is reach, but REACH_KEY is not set"));
        }

        let mut first = None;

        for mut outgoing in Outgoing::emails(email).await? {
            if self.mode.sensitive {
                outgoing = outgoing.sensitive();
            }

            match send(&outgoing).await {
                Ok(accepted) => first = first.or(accepted.id),
                Err(failure) if failure.is_unavailable() && !self.mode.immediate => {
                    hold(outgoing, &failure).await?;
                }
                Err(failure) => return Err(failure.into()),
            }
        }

        Ok(first.map(SentMessage::new).unwrap_or_default())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn only_headers_that_cannot_add_recipients_pass() {
        assert!(allowed_header("List-Unsubscribe"));
        assert!(allowed_header("list-unsubscribe-post"));
        assert!(allowed_header("X-Workspace"));
        assert!(!allowed_header("Bcc"));
        assert!(!allowed_header("Reply-To"));
    }
}
