use std::collections::HashMap;
use std::sync::Mutex;
use std::time::{Duration, Instant};

use laravel::http::client;
use laravel::notification::{self, Receives};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};

use crate::config::services::Telegram as TelegramConfig;
use crate::models::Workspace;
use crate::reach::{self, Outgoing};

pub const MAX_LENGTH: usize = 4096;
const BUTTON_LIMIT: usize = 10;
const BUTTON_LABEL_LIMIT: usize = 64;

#[derive(Clone, Copy)]
pub struct Telegram;

#[derive(Clone, Debug, PartialEq, Serialize, Deserialize)]
pub struct Button {
    pub label: String,
    pub url: String,
}

#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
pub struct TelegramMessage {
    #[serde(default)]
    key: String,
    lines: Vec<String>,
    buttons: Vec<Button>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    thread: Option<i64>,
}

impl TelegramMessage {
    pub fn titled(icon: &str, title: &str) -> Self {
        Self {
            key: laravel::str::uuid7().to_string(),
            lines: vec![format!("{icon} <b>{}</b>", escape(title))],
            buttons: Vec::new(),
            thread: None,
        }
    }

    pub fn in_topic(mut self, thread: Option<i64>) -> Self {
        self.thread = thread.filter(|thread| *thread > 0);
        self
    }

    pub fn thread(&self) -> Option<i64> {
        self.thread
    }

    pub fn key(&self) -> &str {
        &self.key
    }

    pub fn headline(mut self, text: &str) -> Self {
        self.lines.push(String::new());
        self.lines.push(format!("<b>{}</b>", escape(text)));
        self
    }

    pub fn line(mut self, text: &str) -> Self {
        self.lines.push(escape(text));
        self
    }

    pub fn muted(mut self, text: &str) -> Self {
        self.lines.push(format!("<i>{}</i>", escape(text)));
        self
    }

    pub fn gap(mut self) -> Self {
        self.lines.push(String::new());
        self
    }

    pub fn field(mut self, label: &str, value: &str) -> Self {
        self.lines.push(format!("{}: {}", escape(label), escape(value)));
        self
    }

    pub fn figure(mut self, label: &str, value: &str) -> Self {
        self.lines
            .push(format!("{}: <code>{}</code>", escape(label), escape(value)));
        self
    }

    pub fn preformatted(mut self, text: &str) -> Self {
        self.lines.push(format!("<pre>{}</pre>", escape(text)));
        self
    }

    pub fn button(mut self, label: &str, url: &str) -> Self {
        self.buttons.push(Button {
            label: label.to_owned(),
            url: url.to_owned(),
        });
        self
    }

    pub fn html(&self) -> String {
        let mut text = self.lines.join("\n");
        let (_, inline_links) = self.split_buttons();

        if !inline_links.is_empty() {
            text.push('\n');
            for button in inline_links {
                text.push_str(&format!(
                    "\n<a href=\"{}\">{}</a>",
                    escape(&button.url),
                    escape(&button.label)
                ));
            }
        }

        text
    }

    pub fn link_buttons(&self) -> Vec<&Button> {
        self.split_buttons().0
    }

    pub fn keyboard(&self) -> Option<Value> {
        let rows: Vec<Value> = self
            .link_buttons()
            .into_iter()
            .map(|button| json!([{ "text": button.label, "url": button.url }]))
            .collect();

        (!rows.is_empty()).then(|| json!({ "inline_keyboard": rows }))
    }

    fn split_buttons(&self) -> (Vec<&Button>, Vec<&Button>) {
        let mut buttons = Vec::new();
        let mut links = Vec::new();

        for button in &self.buttons {
            let fits = buttons.len() < BUTTON_LIMIT
                && accepts_button(&button.url)
                && !button.label.contains('\n')
                && button.label.chars().count() <= BUTTON_LABEL_LIMIT;

            if fits {
                buttons.push(button);
            } else {
                links.push(button);
            }
        }

        (buttons, links)
    }
}

#[notification::channel(name = "telegram")]
impl Telegram {
    async fn send(chat: String, message: TelegramMessage) -> laravel::Result<()> {
        reach::deliver(Outgoing::telegram(&chat, &message)).await
    }

    fn check(message: &TelegramMessage) -> laravel::Result<()> {
        if message.html().chars().count() > MAX_LENGTH {
            return Err(laravel::abort_with(
                500,
                "a Telegram message holds at most 4,096 characters",
            ));
        }

        Ok(())
    }
}

impl Receives<Telegram> for Workspace {
    fn route(&self) -> Option<String> {
        self.telegram_chat.clone().filter(|chat| !chat.trim().is_empty())
    }
}

pub async fn send_now(chat: &str, message: &TelegramMessage) -> laravel::Result<()> {
    if !reach::configured() {
        return deliver_direct(chat, message).await;
    }

    reach::send(&Outgoing::telegram(chat, message))
        .await
        .map(drop)
        .map_err(|failure| laravel::abort_with(502, failure.to_string()))
}

pub async fn deliver_direct(chat: &str, message: &TelegramMessage) -> laravel::Result<()> {
    let config = laravel::config().section::<TelegramConfig>().clone();

    let Some(token) = config.bot_token.as_deref().filter(|token| !token.is_empty()) else {
        tracing::info!(target: "telegram", chat, text = %message.html(), "Telegram is not configured, so the message was logged");
        return Ok(());
    };

    let mut payload = json!({
        "chat_id": chat,
        "text": message.html(),
        "parse_mode": "HTML",
        "link_preview_options": { "is_disabled": true },
    });

    if let Some(keyboard) = message.keyboard() {
        payload["reply_markup"] = keyboard;
    }
    if let Some(thread) = message.thread() {
        payload["message_thread_id"] = json!(thread);
    }

    let url = format!("{}/bot{token}/sendMessage", config.api_url.trim_end_matches('/'));

    let response = client::post(url)
        .json(&payload)
        .timeout(Duration::from_secs(10))
        .await
        .map_err(|_| laravel::abort_with(502, "Telegram could not be reached"))?;

    if response.status().is_success() {
        return Ok(());
    }

    let reason = response
        .json::<Value>()
        .ok()
        .and_then(|body| body.get("description").and_then(Value::as_str).map(str::to_owned))
        .unwrap_or_else(|| format!("status {}", response.status()));

    Err(laravel::abort_with(
        502,
        format!("Telegram refused the message: {reason}"),
    ))
}

pub fn report_failure(error: &laravel::Error) {
    let config = laravel::config().section::<TelegramConfig>().clone();

    let Some(chat) = config.ops_chat.clone().filter(|chat| !chat.is_empty()) else {
        return;
    };

    let location = error
        .location()
        .map(|location| location.to_string())
        .unwrap_or_default();
    let chain: Vec<String> = error.chain().map(|cause| cause.to_string()).collect();
    let summary = chain.first().cloned().unwrap_or_else(|| "Unknown failure".to_owned());

    if !should_alert(&format!("{location}|{summary}")) {
        return;
    }

    let environment = format!("{:?}", laravel::config().app.env).to_lowercase();
    let mut message = TelegramMessage::titled("🚨", &format!("{} failed", laravel::config().app.name))
        .in_topic(config.ops_topic)
        .field("Environment", &environment)
        .field("Status", error.status().as_str());

    let path = laravel::context::get::<Value>("request")
        .and_then(|request| request.get("path").and_then(Value::as_str).map(str::to_owned));

    if let Some(path) = path {
        message = message.field("Path", &path);
    }

    if !location.is_empty() {
        message = message.field("Where", &location);
    }

    let detail: String = chain.join("\n caused by: ").chars().take(1500).collect();
    message = message.preformatted(&detail);

    laravel::task::spawn(async move {
        if let Err(failure) = deliver_direct(&chat, &message).await {
            tracing::warn!(target: "telegram", %failure, "The failure alert did not reach Telegram");
        }
    });
}

const ALERT_COOLDOWN: Duration = Duration::from_secs(300);
const ALERTS_PER_MINUTE: usize = 20;

static ALERTS: Mutex<Option<Alerts>> = Mutex::new(None);

#[derive(Default)]
struct Alerts {
    last_sent: HashMap<String, Instant>,
    recent: Vec<Instant>,
}

fn should_alert(key: &str) -> bool {
    let now = Instant::now();
    let mut guard = ALERTS.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
    let alerts = guard.get_or_insert_with(Alerts::default);

    alerts
        .recent
        .retain(|sent| now.duration_since(*sent) < Duration::from_secs(60));
    alerts
        .last_sent
        .retain(|_, sent| now.duration_since(*sent) < ALERT_COOLDOWN);

    if alerts.recent.len() >= ALERTS_PER_MINUTE || alerts.last_sent.contains_key(key) {
        return false;
    }

    alerts.recent.push(now);
    alerts.last_sent.insert(key.to_owned(), now);

    true
}

pub fn escape(text: &str) -> String {
    text.replace('&', "&amp;")
        .replace('<', "&lt;")
        .replace('>', "&gt;")
        .replace('"', "&quot;")
}

fn accepts_button(url: &str) -> bool {
    let host = url
        .split("://")
        .nth(1)
        .unwrap_or_default()
        .split(['/', ':', '?'])
        .next()
        .unwrap_or_default();

    url.starts_with("https://")
        && !host.is_empty()
        && host != "localhost"
        && !host.ends_with(".test")
        && host.contains('.')
}

pub fn is_group(chat: &str) -> bool {
    let chat = chat.trim();
    chat.starts_with('-') || chat.starts_with('@')
}

pub fn topic_from(raw: &str, chat: &str) -> Result<Option<i32>, &'static str> {
    let value = raw.trim();
    if value.is_empty() {
        return Ok(None);
    }
    if let Ok(thread) = value.parse::<i64>() {
        return general_or(thread);
    }
    let link = value.trim_start_matches("https://").trim_start_matches("http://");
    let Some(path) = link.strip_prefix("t.me/") else {
        return Err("Paste a topic link from Telegram, or the topic's number.");
    };
    let path = path.split('?').next().unwrap_or_default();
    let parts: Vec<&str> = path.trim_matches('/').split('/').collect();
    let (group, thread) = match parts.as_slice() {
        ["c", id, thread, ..] => (format!("-100{id}"), *thread),
        [name, thread, _] => (format!("@{name}"), *thread),
        _ => return Err("Paste a link to a message inside the topic, or the topic's number."),
    };
    let chat = chat.trim();
    if group.starts_with("-100") && chat != group
        || group.starts_with('@') && chat.starts_with('@') && !chat.eq_ignore_ascii_case(&group)
    {
        return Err("This link is from a different Telegram group than the one saved above.");
    }
    let Ok(number) = thread.parse::<i64>() else {
        return Err("Paste a link to a message inside the topic, or the topic's number.");
    };
    general_or(number)
}

fn general_or(thread: i64) -> Result<Option<i32>, &'static str> {
    match thread {
        1 => Ok(None),
        thread if thread < 1 || thread > i64::from(i32::MAX) => Err("That is not a Telegram topic number."),
        thread => Ok(Some(thread as i32)),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn user_text_is_escaped_and_structure_is_kept() {
        let message = TelegramMessage::titled("🏆", "Deal won")
            .headline("Tills <& printers>")
            .figure("Value", "Ksh 54,000")
            .field("Partner", "Savannah \"Systems\"");

        assert_eq!(
            message.html(),
            "🏆 <b>Deal won</b>\n\n<b>Tills &lt;&amp; printers&gt;</b>\nValue: <code>Ksh 54,000</code>\nPartner: Savannah &quot;Systems&quot;"
        );
    }

    #[test]
    fn local_links_become_text_because_telegram_refuses_them_as_buttons() {
        let local =
            TelegramMessage::titled("🏆", "Deal won").button("Open deal", "http://localhost:8600/w/acme/deals/1");
        let public =
            TelegramMessage::titled("🏆", "Deal won").button("Open deal", "https://crm.noria.co.ke/w/acme/deals/1");

        assert!(local.keyboard().is_none());
        assert!(
            local
                .html()
                .ends_with("<a href=\"http://localhost:8600/w/acme/deals/1\">Open deal</a>")
        );
        assert_eq!(
            public.keyboard(),
            Some(
                json!({ "inline_keyboard": [[{ "text": "Open deal", "url": "https://crm.noria.co.ke/w/acme/deals/1" }]] })
            )
        );
        assert!(!public.html().contains("<a href"));
    }

    #[test]
    fn only_the_buttons_reach_accepts_stay_buttons() {
        let mut message =
            TelegramMessage::titled("🔔", "Many links").button(&"x".repeat(65), "https://crm.noria.co.ke/a");
        for index in 0..11 {
            message = message.button(&format!("Link {index}"), "https://crm.noria.co.ke/b");
        }

        assert_eq!(message.link_buttons().len(), BUTTON_LIMIT);
        assert!(message.html().contains(&"x".repeat(65)));
        assert!(message.html().contains(">Link 10</a>"));
        assert!(!message.key().is_empty());
    }

    #[test]
    fn the_same_failure_alerts_once_per_cooldown() {
        let key = format!("test|{:?}", Instant::now());

        assert!(should_alert(&key));
        assert!(!should_alert(&key));
    }
}
