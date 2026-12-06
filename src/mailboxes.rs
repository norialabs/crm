use std::sync::LazyLock;
use std::time::Duration;

use base64::Engine as _;
use base64::engine::general_purpose::{STANDARD, URL_SAFE, URL_SAFE_NO_PAD};
use laravel::cache;
use laravel::http::client::{self, Response};
use laravel::model::update;
use laravel::prelude::*;
use laravel::queue::{self, Attempt, Queueable, job};
use laravel::str::Uuid;
use laravel::stream::{self, StreamExt, TryStreamExt};
use laravel::time::{SignedDuration, Timestamp};
use regex::Regex;
use serde::Deserialize;
use serde::de::DeserializeOwned;
use serde_json::json;
use sha2::{Digest, Sha256};

use crate::actions::messages as recorded;
use crate::config::services::Mailboxes as MailboxConfig;
use crate::events::{self, Source};
use crate::models::{Activity, ActivityKind, Contact, MailboxConnection, Membership, Workspace};
use crate::reach::{hmac_hex, same_signature};
use crate::tenancy;

pub const GOOGLE: &str = "google";
const GMAIL: &str = "https://gmail.googleapis.com/gmail/v1/users/me";
const CALENDAR: &str = "https://www.googleapis.com/calendar/v3/calendars/primary/events";
const TOKEN_URL: &str = "https://oauth2.googleapis.com/token";
const MEETING_MINUTES: i64 = 30;
const TIMEOUT: Duration = Duration::from_secs(15);

#[derive(Debug, thiserror::Error)]
pub enum MailboxError {
    #[error("this mailbox provider is not configured")]
    NotConfigured,
    #[error("the mailbox needs to be connected again")]
    Disconnected,
    #[error("the calendar refused the change; connect the mailbox again to allow calendar writes")]
    CalendarAccess,
    #[error("{0}")]
    Provider(String),
    #[error(transparent)]
    Http(#[from] client::Error),
    #[error("{0}")]
    App(laravel::Error),
}

impl From<laravel::Error> for MailboxError {
    fn from(error: laravel::Error) -> Self {
        MailboxError::App(error)
    }
}

pub type MailboxResult<T> = Result<T, MailboxError>;

pub struct Tokens {
    pub access_token: String,
    pub refresh_token: Option<String>,
    pub expires_at: Timestamp,
}

#[derive(Clone, Debug, Default)]
pub struct Address {
    pub name: String,
    pub email: String,
}

#[derive(Clone, Debug)]
pub struct MailMessage {
    pub external_id: String,
    pub thread_key: String,
    pub crm_message_id: Option<Uuid>,
    pub from: Address,
    pub to: Vec<Address>,
    pub cc: Vec<Address>,
    pub subject: String,
    pub body: String,
    pub snippet: String,
    pub sent_at: Timestamp,
}

impl MailMessage {
    pub fn participants(&self) -> Vec<String> {
        std::iter::once(&self.from)
            .chain(&self.to)
            .chain(&self.cc)
            .map(|address| address.email.to_lowercase())
            .collect()
    }
}

#[derive(Clone, Debug)]
pub struct Event {
    pub external_id: String,
    pub subject: String,
    pub description: String,
    pub start: Timestamp,
    pub end: Option<Timestamp>,
    pub attendees: Vec<String>,
    pub invite: Vec<Address>,
    pub cancelled: bool,
    pub organizer: bool,
    pub updated_at: Option<Timestamp>,
}

fn settings() -> MailboxConfig {
    laravel::config().section::<MailboxConfig>().clone()
}

fn filled(value: &Option<String>) -> Option<String> {
    value.clone().filter(|value| !value.trim().is_empty())
}

pub fn configured(provider: &str) -> bool {
    let config = settings();
    provider == GOOGLE && filled(&config.google_client_id).is_some() && filled(&config.google_client_secret).is_some()
}

pub fn authorization_url(provider: &str, redirect: &str, state: &str, verifier: &str) -> MailboxResult<String> {
    if !configured(provider) {
        return Err(MailboxError::NotConfigured);
    }
    let client_id = filled(&settings().google_client_id).unwrap_or_default();
    let scope = [
        "openid",
        "email",
        "https://www.googleapis.com/auth/gmail.readonly",
        "https://www.googleapis.com/auth/gmail.send",
        "https://www.googleapis.com/auth/calendar.events",
    ]
    .join(" ");
    let query = form_urlencoded::Serializer::new(String::new())
        .append_pair("access_type", "offline")
        .append_pair("client_id", &client_id)
        .append_pair("code_challenge", &URL_SAFE_NO_PAD.encode(Sha256::digest(verifier)))
        .append_pair("code_challenge_method", "S256")
        .append_pair("prompt", "consent")
        .append_pair("redirect_uri", redirect)
        .append_pair("response_type", "code")
        .append_pair("scope", &scope)
        .append_pair("state", state)
        .finish();
    Ok(format!("https://accounts.google.com/o/oauth2/v2/auth?{query}"))
}

pub async fn exchange(provider: &str, redirect: &str, code: &str, verifier: &str) -> MailboxResult<(Tokens, String)> {
    let tokens = token_request(
        provider,
        vec![
            ("grant_type", "authorization_code".to_owned()),
            ("code", code.to_owned()),
            ("code_verifier", verifier.to_owned()),
            ("redirect_uri", redirect.to_owned()),
        ],
    )
    .await?;
    let email = identify(&tokens.access_token).await?;
    Ok((tokens, email))
}

pub async fn refresh(provider: &str, refresh_token: &str) -> MailboxResult<Tokens> {
    let mut tokens = token_request(
        provider,
        vec![
            ("grant_type", "refresh_token".to_owned()),
            ("refresh_token", refresh_token.to_owned()),
        ],
    )
    .await?;
    if tokens.refresh_token.is_none() {
        tokens.refresh_token = Some(refresh_token.to_owned());
    }
    Ok(tokens)
}

async fn token_request(provider: &str, mut form: Vec<(&'static str, String)>) -> MailboxResult<Tokens> {
    if !configured(provider) {
        return Err(MailboxError::NotConfigured);
    }
    let config = settings();
    form.push(("client_id", filled(&config.google_client_id).unwrap_or_default()));
    form.push((
        "client_secret",
        filled(&config.google_client_secret).unwrap_or_default(),
    ));

    #[derive(Deserialize)]
    struct Answer {
        access_token: String,
        #[serde(default)]
        refresh_token: String,
        #[serde(default)]
        expires_in: i64,
    }

    let response = client::post(TOKEN_URL)
        .accept_json()
        .form(form)
        .timeout(TIMEOUT)
        .await?;
    if !response.successful() {
        return Err(MailboxError::Provider(format!(
            "{provider} refused the token request ({})",
            response.status().as_u16()
        )));
    }
    let answer: Answer = response.json()?;
    Ok(Tokens {
        access_token: answer.access_token,
        refresh_token: (!answer.refresh_token.is_empty()).then_some(answer.refresh_token),
        expires_at: laravel::now().timestamp() + SignedDuration::from_secs((answer.expires_in - 60).max(60)),
    })
}

fn answered<T: DeserializeOwned>(response: Response, what: &str) -> MailboxResult<T> {
    if !response.successful() {
        return Err(MailboxError::Provider(format!(
            "Google refused {what} ({})",
            response.status().as_u16()
        )));
    }
    Ok(response.json()?)
}

async fn identify(access_token: &str) -> MailboxResult<String> {
    #[derive(Deserialize)]
    struct Profile {
        #[serde(rename = "emailAddress", default)]
        email: String,
    }

    let response = client::get(format!("{GMAIL}/profile"))
        .token(access_token)
        .timeout(TIMEOUT)
        .await?;
    let profile: Profile = answered(response, "the profile")?;
    Ok(profile.email.to_lowercase())
}

#[derive(Default, Deserialize)]
#[serde(default)]
struct GmailHeader {
    name: String,
    value: String,
}

#[derive(Default, Deserialize)]
#[serde(default)]
struct GmailBody {
    data: String,
}

#[derive(Default, Deserialize)]
#[serde(default, rename_all = "camelCase")]
struct GmailPart {
    mime_type: String,
    headers: Vec<GmailHeader>,
    body: GmailBody,
    parts: Vec<GmailPart>,
}

#[derive(Default, Deserialize)]
#[serde(default, rename_all = "camelCase")]
struct GmailMessage {
    id: String,
    thread_id: String,
    snippet: String,
    internal_date: String,
    payload: GmailPart,
}

async fn messages(access_token: &str, since: Timestamp, until: Timestamp) -> MailboxResult<Vec<MailMessage>> {
    #[derive(Default, Deserialize)]
    #[serde(default)]
    struct Listed {
        id: String,
    }

    #[derive(Default, Deserialize)]
    #[serde(default, rename_all = "camelCase")]
    struct Listing {
        messages: Vec<Listed>,
        next_page_token: Option<String>,
    }

    let search = format!("after:{} before:{} -in:chats", since.as_second(), until.as_second());
    let mut found = Vec::new();
    let mut page = None;
    loop {
        let mut request = client::get(format!("{GMAIL}/messages"))
            .token(access_token)
            .query([("q", search.as_str()), ("maxResults", "500")]);
        if let Some(page) = page.as_deref() {
            request = request.query([("pageToken", page)]);
        }
        let listing: Listing = answered(request.timeout(TIMEOUT).await?, "the mail listing")?;
        let batch: Vec<Option<MailMessage>> = stream::iter(listing.messages)
            .map(|item| gmail_message(access_token, item.id))
            .buffered(10)
            .try_collect()
            .await?;
        found.extend(batch.into_iter().flatten());
        page = next_page(page, listing.next_page_token)?;
        if page.is_none() {
            break;
        }
    }
    Ok(found)
}

async fn gmail_message(access_token: &str, id: String) -> MailboxResult<Option<MailMessage>> {
    let response = client::get(format!("{GMAIL}/messages/{{id}}"))
        .url_parameters([("id", id.as_str())])
        .query([("format", "full")])
        .token(access_token)
        .timeout(TIMEOUT)
        .await?;
    if response.status().as_u16() == 404 {
        return Ok(None);
    }
    let full: GmailMessage = answered(response, "a message")?;
    let header = |name: &str| {
        full.payload
            .headers
            .iter()
            .find(|entry| entry.name.eq_ignore_ascii_case(name))
            .map(|entry| entry.value.clone())
            .unwrap_or_default()
    };
    let millis = full.internal_date.trim().parse::<i64>().unwrap_or_default();
    let crm_message_id = header("X-Noria-Message-Id").trim().parse().ok();
    Ok(Some(MailMessage {
        from: parse_addresses(&header("From")).into_iter().next().unwrap_or_default(),
        to: parse_addresses(&header("To")),
        cc: parse_addresses(&header("Cc")),
        subject: decode_header(&header("Subject")),
        snippet: unescape_html(&full.snippet),
        sent_at: Timestamp::from_millisecond(millis).unwrap_or(Timestamp::UNIX_EPOCH),
        body: gmail_body(&full.payload),
        external_id: full.id,
        thread_key: full.thread_id,
        crm_message_id,
    }))
}

fn gmail_body(part: &GmailPart) -> String {
    if part.mime_type == "text/plain" && !part.body.data.is_empty() {
        return decode_base64(&part.body.data);
    }
    for child in &part.parts {
        let body = gmail_body(child);
        if !body.is_empty() {
            return body;
        }
    }
    if part.mime_type == "text/html" && !part.body.data.is_empty() {
        return strip_html(&decode_base64(&part.body.data));
    }
    String::new()
}

pub fn is_email_address(address: &str) -> bool {
    let Some((local, host)) = address.split_once('@') else {
        return false;
    };
    !local.is_empty()
        && host.contains('.')
        && address
            .chars()
            .all(|character| !character.is_control() && !character.is_whitespace() && !",;<>".contains(character))
        && !host.contains('@')
}

pub async fn send(
    access_token: &str,
    from: &str,
    to: &str,
    subject: &str,
    body: &str,
    html: &str,
    message_id: Uuid,
) -> MailboxResult<String> {
    if !is_email_address(from) || !is_email_address(to) {
        return Err(MailboxError::Provider("an email address is invalid".to_owned()));
    }
    #[derive(Default, Deserialize)]
    #[serde(default)]
    struct Sent {
        id: String,
    }

    let boundary = format!("noria-{}", laravel::str::random(40));
    let encoded_part = |content_type: &str, text: &str| {
        let encoded = STANDARD.encode(text);
        let lines = encoded
            .as_bytes()
            .chunks(76)
            .map(|line| std::str::from_utf8(line).expect("base64 is ASCII"))
            .collect::<Vec<_>>()
            .join("\r\n");
        format!(
            "--{boundary}\r\nContent-Type: {content_type}; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n{lines}"
        )
    };
    let raw = [
        format!("From: {from}"),
        format!("To: {to}"),
        format!("X-Noria-Message-Id: {message_id}"),
        format!("Subject: {}", encode_header(subject)),
        "MIME-Version: 1.0".to_owned(),
        format!("Content-Type: multipart/alternative; boundary=\"{boundary}\""),
        String::new(),
        encoded_part("text/plain", body),
        encoded_part("text/html", html),
        format!("--{boundary}--"),
        String::new(),
    ]
    .join("\r\n");
    let response = client::post(format!("{GMAIL}/messages/send"))
        .token(access_token)
        .accept_json()
        .json(json!({ "raw": URL_SAFE_NO_PAD.encode(raw) }))
        .timeout(TIMEOUT)
        .await?;
    let sent: Sent = answered(response, "the email")?;
    if sent.id.is_empty() {
        return Err(MailboxError::Provider("Google did not return an email ID".to_owned()));
    }
    Ok(sent.id)
}

async fn save_event(access_token: &str, event: &Event, can_create: bool) -> MailboxResult<()> {
    let attendees: Vec<_> = event
        .invite
        .iter()
        .map(|guest| json!({ "email": guest.email, "displayName": guest.name }))
        .collect();
    let body = json!({
        "summary": event.subject,
        "description": event.description,
        "start": { "dateTime": rfc3339(event.start) },
        "end": { "dateTime": rfc3339(event.end.unwrap_or(event.start)) },
        "attendees": attendees,
    });
    let patch = || {
        client::patch(format!("{CALENDAR}/{{id}}"))
            .url_parameters([("id", event.external_id.as_str())])
            .token(access_token)
            .query([("sendUpdates", "all")])
            .json(&body)
            .timeout(TIMEOUT)
    };
    let mut response = patch().await?;
    if can_create && matches!(response.status().as_u16(), 404 | 410) {
        let mut create = body.clone();
        create["id"] = json!(event.external_id);
        response = client::post(CALENDAR)
            .token(access_token)
            .query([("sendUpdates", if event.invite.is_empty() { "none" } else { "all" })])
            .json(&create)
            .timeout(TIMEOUT)
            .await?;
        if response.status().as_u16() == 409 {
            response = patch().await?;
        }
    }
    match response.status().as_u16() {
        401 | 403 => Err(MailboxError::CalendarAccess),
        _ if response.successful() => Ok(()),
        status => Err(MailboxError::Provider(format!(
            "google refused the calendar event ({status})"
        ))),
    }
}

pub async fn delete_event(access_token: &str, external_id: &str, guests: bool) -> MailboxResult<()> {
    let response = client::delete(format!("{CALENDAR}/{{id}}"))
        .url_parameters([("id", external_id)])
        .token(access_token)
        .query([("sendUpdates", if guests { "all" } else { "none" })])
        .timeout(TIMEOUT)
        .await?;
    let status = response.status().as_u16();
    if status == 401 || status == 403 {
        return Err(MailboxError::CalendarAccess);
    }
    if !response.successful() && status != 404 && status != 410 {
        return Err(MailboxError::Provider(format!(
            "google refused to delete the calendar event ({status})"
        )));
    }
    Ok(())
}

pub async fn events(access_token: &str, from: Timestamp, until: Timestamp) -> MailboxResult<Vec<Event>> {
    #[derive(Default, Deserialize)]
    #[serde(default, rename_all = "camelCase")]
    struct Moment {
        date_time: String,
        date: String,
    }

    #[derive(Default, Deserialize)]
    #[serde(default)]
    struct Attendee {
        email: String,
    }

    #[derive(Default, Deserialize)]
    #[serde(default)]
    struct Organizer {
        #[serde(rename = "self")]
        own_calendar: bool,
    }

    #[derive(Default, Deserialize)]
    #[serde(default)]
    struct Item {
        id: String,
        status: String,
        summary: String,
        description: String,
        start: Moment,
        end: Moment,
        attendees: Vec<Attendee>,
        organizer: Organizer,
        updated: Option<Timestamp>,
    }

    #[derive(Default, Deserialize)]
    #[serde(default, rename_all = "camelCase")]
    struct Listing {
        items: Vec<Item>,
        next_page_token: Option<String>,
    }

    let moment = |value: &Moment| {
        if !value.date_time.is_empty() {
            value.date_time.parse::<Timestamp>().ok()
        } else {
            format!("{}T00:00:00Z", value.date).parse::<Timestamp>().ok()
        }
    };

    let from = rfc3339(from);
    let until = rfc3339(until);
    let mut events = Vec::new();
    let mut page = None;
    loop {
        let mut request = client::get(CALENDAR).token(access_token).query([
            ("timeMin", from.as_str()),
            ("timeMax", until.as_str()),
            ("singleEvents", "true"),
            ("showDeleted", "true"),
            ("maxResults", "250"),
        ]);
        if let Some(page) = page.as_deref() {
            request = request.query([("pageToken", page)]);
        }
        let listing: Listing = answered(request.timeout(TIMEOUT).await?, "the calendar")?;
        events.extend(listing.items.into_iter().filter_map(|item| {
            let cancelled = item.status == "cancelled";
            let start = moment(&item.start).or(cancelled.then_some(Timestamp::UNIX_EPOCH))?;
            Some(Event {
                start,
                end: moment(&item.end),
                attendees: item
                    .attendees
                    .iter()
                    .map(|attendee| attendee.email.to_lowercase())
                    .collect(),
                description: strip_html(&item.description),
                cancelled,
                organizer: item.organizer.own_calendar,
                updated_at: item.updated,
                subject: item.summary,
                external_id: item.id,
                invite: Vec::new(),
            })
        }));
        page = next_page(page, listing.next_page_token)?;
        if page.is_none() {
            return Ok(events);
        }
    }
}

fn next_page(current: Option<String>, next: Option<String>) -> MailboxResult<Option<String>> {
    let next = next.filter(|token| !token.is_empty());
    if next.is_some() && current == next {
        return Err(MailboxError::Provider(
            "the mailbox provider repeated a page token".to_owned(),
        ));
    }
    Ok(next)
}

fn rfc3339(at: Timestamp) -> String {
    at.strftime("%Y-%m-%dT%H:%M:%SZ").to_string()
}

pub fn parse_addresses(header: &str) -> Vec<Address> {
    let mut parts = Vec::new();
    let (mut current, mut quoted, mut bracketed) = (String::new(), false, false);
    for character in header.chars() {
        match character {
            '"' => quoted = !quoted,
            '<' if !quoted => bracketed = true,
            '>' if !quoted => bracketed = false,
            ',' if !quoted && !bracketed => {
                parts.push(std::mem::take(&mut current));
                continue;
            }
            _ => {}
        }
        current.push(character);
    }
    parts.push(current);

    parts
        .into_iter()
        .filter_map(|part| {
            let part = part.trim();
            let (name, email) = match (part.rfind('<'), part.rfind('>')) {
                (Some(open), Some(close)) if open < close => (part[..open].trim(), part[open + 1..close].trim()),
                _ => ("", part),
            };
            if !email.contains('@') {
                return None;
            }
            Some(Address {
                name: decode_header(name.trim_matches('"').trim()),
                email: email.to_lowercase(),
            })
        })
        .collect()
}

static ENCODED_WORD: LazyLock<Regex> =
    LazyLock::new(|| Regex::new(r"=\?([^?]+)\?([bBqQ])\?([^?]*)\?=").expect("the encoded word pattern compiles"));
static ADJACENT_WORDS: LazyLock<Regex> =
    LazyLock::new(|| Regex::new(r"\?=\s+=\?").expect("the adjacent word pattern compiles"));

pub fn decode_header(value: &str) -> String {
    let joined = ADJACENT_WORDS.replace_all(value, "?==?");
    ENCODED_WORD
        .replace_all(&joined, |captures: &regex::Captures| {
            let text = &captures[3];
            let bytes = if captures[2].eq_ignore_ascii_case("b") {
                STANDARD.decode(text).unwrap_or_default()
            } else {
                decode_quoted(text)
            };
            String::from_utf8_lossy(&bytes).into_owned()
        })
        .into_owned()
}

fn decode_quoted(text: &str) -> Vec<u8> {
    let bytes = text.as_bytes();
    let mut decoded = Vec::with_capacity(bytes.len());
    let mut index = 0;
    while index < bytes.len() {
        let escaped = (bytes[index] == b'=')
            .then(|| text.get(index + 1..index + 3))
            .flatten()
            .and_then(|pair| u8::from_str_radix(pair, 16).ok());
        match (escaped, bytes[index]) {
            (Some(byte), _) => {
                decoded.push(byte);
                index += 3;
                continue;
            }
            (None, b'_') => decoded.push(b' '),
            (None, byte) => decoded.push(byte),
        }
        index += 1;
    }
    decoded
}

fn encode_header(text: &str) -> String {
    if text
        .chars()
        .all(|character| character.is_ascii() && !character.is_ascii_control())
        && !text.contains("=?")
    {
        return text.to_owned();
    }
    format!("=?utf-8?b?{}?=", STANDARD.encode(text))
}

fn decode_base64(data: &str) -> String {
    URL_SAFE
        .decode(data)
        .or_else(|_| URL_SAFE_NO_PAD.decode(data.trim_end_matches('=')))
        .map(|raw| String::from_utf8_lossy(&raw).into_owned())
        .unwrap_or_default()
}

static SCRIPT_TAGS: LazyLock<Regex> = LazyLock::new(|| {
    Regex::new(r"(?is)<(script|style)[^>]*>.*?</(script|style)>").expect("the script pattern compiles")
});
static BREAK_TAGS: LazyLock<Regex> =
    LazyLock::new(|| Regex::new(r"(?i)<(br|/p|/div|/li|/tr|/h[1-6])[^>]*>").expect("the break pattern compiles"));
static ANY_TAG: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"<[^>]+>").expect("the tag pattern compiles"));
static BLANK_LINES: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"\n{3,}").expect("the blank line pattern compiles"));
static ENTITY: LazyLock<Regex> =
    LazyLock::new(|| Regex::new(r"&(#[0-9]+|#[xX][0-9a-fA-F]+|[a-zA-Z]+);").expect("the entity pattern compiles"));

pub fn strip_html(markup: &str) -> String {
    let text = SCRIPT_TAGS.replace_all(markup, "");
    let text = BREAK_TAGS.replace_all(&text, "\n");
    let text = ANY_TAG.replace_all(&text, "");
    let text = unescape_html(&text);
    let lines: Vec<&str> = text.split('\n').map(str::trim).collect();
    BLANK_LINES.replace_all(&lines.join("\n"), "\n\n").trim().to_owned()
}

pub fn unescape_html(text: &str) -> String {
    ENTITY
        .replace_all(text, |captures: &regex::Captures| {
            let name = &captures[1];
            let code = if let Some(hex) = name.strip_prefix("#x").or_else(|| name.strip_prefix("#X")) {
                u32::from_str_radix(hex, 16).ok()
            } else if let Some(decimal) = name.strip_prefix('#') {
                decimal.parse().ok()
            } else {
                match name {
                    "amp" => Some(38),
                    "lt" => Some(60),
                    "gt" => Some(62),
                    "quot" => Some(34),
                    "apos" => Some(39),
                    "nbsp" => Some(160),
                    _ => None,
                }
            };
            code.and_then(char::from_u32)
                .map_or_else(|| captures[0].to_owned(), String::from)
        })
        .into_owned()
}

pub async fn token(connection: &mut MailboxConnection) -> MailboxResult<String> {
    let soon = laravel::now().timestamp() + SignedDuration::from_mins(1);
    if connection.expires_at.is_none_or(|expires_at| expires_at > soon) {
        return Ok(connection.access_token.to_string());
    }
    let Some(refresh_token) = connection.refresh_token.as_ref().map(|token| token.to_string()) else {
        return Err(MailboxError::Disconnected);
    };

    let tokens = refresh(&connection.provider, &refresh_token).await?;
    let updated = tenancy::run(connection.workspace_id, async || {
        let Some(mut current) = unchanged_connection(connection).await? else {
            return Ok(false);
        };
        update!(current {
            access_token: tokens.access_token.as_str(),
            refresh_token: tokens.refresh_token.clone(),
            expires_at: Some(tokens.expires_at),
        })
        .await?;
        *connection = current;
        Ok(true)
    })
    .await?;
    if !updated {
        return Err(MailboxError::Disconnected);
    }
    Ok(tokens.access_token)
}

async fn fail(connection: &mut MailboxConnection, cause: MailboxError) -> MailboxError {
    if matches!(cause, MailboxError::App(_)) {
        return cause;
    }
    let message: String = cause.to_string().chars().take(1024).collect();
    let recorded = tenancy::run(connection.workspace_id, async || {
        let Some(mut current) = unchanged_connection(connection).await? else {
            return Ok(());
        };
        update!(current {
            status: "error",
            last_error: Some(message.clone()),
        })
        .await
    })
    .await;
    if let Err(error) = recorded {
        tracing::warn!(target: "mailboxes", %error, "the mailbox failure could not be recorded");
    }
    cause
}

pub async fn sync_connection(mut connection: MailboxConnection) -> MailboxResult<()> {
    let token = match token(&mut connection).await {
        Ok(token) => token,
        Err(cause) => return Err(fail(&mut connection, cause).await),
    };

    let now = laravel::now();
    let since = connection.mail_synced_until.map_or_else(
        || now.saturating_sub(30.days()).timestamp(),
        |until| until - SignedDuration::from_mins(10),
    );
    let found = match messages(&token, since, now.timestamp()).await {
        Ok(found) => found,
        Err(cause) => return Err(fail(&mut connection, cause).await),
    };

    let advanced = tenancy::run(connection.workspace_id, async || {
        let Some(mut current) = unchanged_connection(&connection).await? else {
            return Ok(false);
        };
        for message in &found {
            recorded::record_email(&current, message).await?;
        }
        update!(current {
            mail_synced_until: Some(now.timestamp().max(current.mail_synced_until.unwrap_or(since)))
        })
        .await?;
        connection = current;
        Ok(true)
    })
    .await?;
    if !advanced {
        return Ok(());
    }

    let from = if connection.calendar_synced_at.is_some() {
        now.saturating_sub(7.days())
    } else {
        now.saturating_sub(30.days())
    };
    let meetings = match events(&token, from.timestamp(), now.saturating_add(60.days()).timestamp()).await {
        Ok(meetings) => meetings,
        Err(cause) => return Err(fail(&mut connection, cause).await),
    };

    tenancy::run(connection.workspace_id, async || {
        let Some(mut current) = unchanged_connection(&connection).await? else {
            return Ok(());
        };
        for meeting in &meetings {
            recorded::record_meeting(&current, meeting).await?;
        }
        update!(current {
            calendar_synced_at: Some(now.timestamp()),
            status: "active",
            last_error: Option::<String>::None,
        })
        .await
    })
    .await?;
    Ok(())
}

async fn unchanged_connection(connection: &MailboxConnection) -> laravel::Result<Option<MailboxConnection>> {
    MailboxConnection::query()
        .filter(MailboxConnection::workspace_id.eq(connection.workspace_id))
        .filter(MailboxConnection::id.eq(connection.id) & MailboxConnection::is_live())
        .filter(MailboxConnection::updated_at.eq(connection.updated_at))
        .lock_for_update()
        .first()
        .await
}

fn settle_failure(attempt: &Attempt, result: MailboxResult<()>) -> laravel::Result<()> {
    match result {
        Ok(()) => Ok(()),
        Err(MailboxError::App(error)) => Err(error),
        Err(cause @ (MailboxError::NotConfigured | MailboxError::Disconnected | MailboxError::CalendarAccess)) => {
            attempt.fail(laravel::Error::from(cause));
            Ok(())
        }
        Err(cause) => Err(cause.into()),
    }
}

#[derive(Queueable)]
pub struct SyncMailbox {
    pub workspace_id: Uuid,
    pub connection_id: Uuid,
}

#[job(
    name = "mailboxes.sync",
    tries = 3,
    backoff = [1.minutes(), 5.minutes()],
    timeout = 5.minutes(),
)]
impl SyncMailbox {
    async fn handle(self, attempt: &Attempt) -> laravel::Result<()> {
        cache::lock(&format!("mailboxes:sync:{}", self.connection_id), 6.minutes())?
            .get(async || {
                let workspace = Workspace::find(self.workspace_id).await?;
                if !workspace.is_some_and(|workspace| workspace.is_available()) {
                    attempt.delete();
                    return Ok(());
                }
                let connection = tenancy::run(self.workspace_id, async || {
                    let connection = MailboxConnection::query()
                        .filter(MailboxConnection::workspace_id.eq(self.workspace_id))
                        .filter(MailboxConnection::id.eq(self.connection_id) & MailboxConnection::is_live())
                        .first()
                        .await?;
                    let Some(connection) = connection else {
                        return Ok(None);
                    };
                    let member = Membership::query()
                        .filter(Membership::workspace_id.eq(self.workspace_id))
                        .filter(Membership::user_id.eq(connection.user_id) & Membership::is_live())
                        .exists()
                        .await?;
                    Ok(member.then_some(connection))
                })
                .await?;
                let Some(connection) = connection else {
                    attempt.delete();
                    return Ok(());
                };
                settle_failure(attempt, sync_connection(connection).await)
            })
            .await?;
        Ok(())
    }
}

pub async fn queue_mailbox_syncs() -> laravel::Result<()> {
    for workspace in Workspace::all().await? {
        if !workspace.is_available() {
            continue;
        }
        let connections = tenancy::run(workspace.id, async || {
            MailboxConnection::query()
                .filter(MailboxConnection::workspace_id.eq(workspace.id) & MailboxConnection::is_live())
                .get()
                .await
        })
        .await?;
        for connection in connections {
            queue::dispatch(SyncMailbox {
                workspace_id: workspace.id,
                connection_id: connection.id,
            })
            .await?;
        }
    }
    Ok(())
}

#[derive(Queueable)]
pub struct PushMeeting {
    pub workspace_id: Uuid,
    pub activity_id: Uuid,
}

#[job(
    name = "calendar.push",
    tries = 4,
    backoff = [1.minutes(), 5.minutes()],
    timeout = 1.minutes(),
)]
impl PushMeeting {
    async fn handle(self, attempt: &Attempt) -> laravel::Result<()> {
        let pushed = cache::lock(&format!("calendar:push:{}", self.activity_id), 2.minutes())?
            .get(async || settle_failure(attempt, push_meeting(self.workspace_id, self.activity_id).await))
            .await?;
        if pushed.is_none() {
            attempt.release(45.seconds());
        }
        Ok(())
    }
}

const GOOGLE_CALENDAR: &str = "google_calendar";

async fn push_meeting(workspace_id: Uuid, activity_id: Uuid) -> MailboxResult<()> {
    if !Workspace::find(workspace_id)
        .await?
        .is_some_and(|workspace| workspace.is_available())
    {
        return Ok(());
    }
    let provider_id = calendar_event_id(activity_id);
    let target = events::as_actor(None, Source::Sync, async || {
        tenancy::run(workspace_id, async || {
            let Some(mut activity) = Activity::query()
                .with(Activity::contact)
                .filter(Activity::workspace_id.eq(workspace_id) & Activity::id.eq(activity_id))
                .lock_for_update()
                .first()
                .await?
            else {
                return Ok(None);
            };
            let gone =
                activity.deleted_at.is_some() || activity.kind != ActivityKind::Meeting || activity.due_at.is_none();
            let mut connection = MailboxConnection::query()
                .filter(MailboxConnection::workspace_id.eq(workspace_id) & MailboxConnection::is_live())
                .filter(MailboxConnection::provider.eq(GOOGLE));
            if let Some(id) = activity.calendar_mailbox_id {
                connection = connection.filter(MailboxConnection::id.eq(id));
            } else if !gone && activity.source.is_none() {
                connection = connection
                    .filter(MailboxConnection::user_id.eq(activity.assignee_id.unwrap_or(activity.creator_id)))
                    .filter(MailboxConnection::status.eq("active"))
                    .order_by(MailboxConnection::created_at)
                    .order_by(MailboxConnection::id);
            } else {
                return Ok(None);
            }
            let Some(connection) = connection.first().await? else {
                return Ok(None);
            };
            let active_owner = Membership::query()
                .filter(Membership::workspace_id.eq(workspace_id))
                .filter(Membership::user_id.eq(connection.user_id) & Membership::is_live())
                .exists()
                .await?;
            if !active_owner {
                return Ok(None);
            }
            if activity.calendar_mailbox_id.is_none() {
                update!(activity {
                    calendar_mailbox_id: connection.id,
                    source: GOOGLE_CALENDAR,
                    external_id: provider_id.as_str(),
                })
                .await?;
            }
            Ok(Some((activity, connection, gone)))
        })
        .await
    })
    .await?;
    let Some((activity, mut connection, gone)) = target else {
        return Ok(());
    };
    let token = match token(&mut connection).await {
        Ok(token) => token,
        Err(cause) => return Err(fail(&mut connection, cause).await),
    };
    let event = meeting_event(&activity);
    let result = if gone {
        delete_event(&token, &event.external_id, true).await
    } else {
        save_event(&token, &event, event.external_id == provider_id).await
    };
    match result {
        Err(cause @ MailboxError::CalendarAccess) => Err(fail(&mut connection, cause).await),
        result => result,
    }
}

pub fn calendar_event_id(activity_id: Uuid) -> String {
    format!("crm{}", activity_id.to_string().replace('-', ""))
}

fn meeting_event(activity: &Activity) -> Event {
    let contact: Option<&Contact> = (*activity.contact).as_ref();
    let mut lines = Vec::new();
    if let Some(body) = activity.body.as_deref().filter(|body| !body.trim().is_empty()) {
        lines.push(body.to_owned());
    }
    let mut invite = Vec::new();
    if let Some(contact) = contact {
        let name = contact.full_name();
        let with = match contact.email.as_deref() {
            Some(email) => format!("{name} <{email}>"),
            None => name.clone(),
        };
        lines.push(format!("With {with}"));
        if activity.invite_contact
            && let Some(email) = contact.email.clone()
        {
            invite.push(Address { name, email });
        }
    }

    let start = activity.due_at.unwrap_or_else(|| laravel::now().timestamp());
    Event {
        external_id: activity.external_id.clone().unwrap_or_default(),
        subject: activity.subject.clone(),
        description: lines.join("\n\n"),
        start,
        end: Some(
            activity
                .ends_at
                .unwrap_or_else(|| start + SignedDuration::from_mins(MEETING_MINUTES)),
        ),
        attendees: Vec::new(),
        invite,
        cancelled: false,
        organizer: true,
        updated_at: None,
    }
}

pub mod calcom {
    use super::*;

    static HTTP: LazyLock<client::Client> = LazyLock::new(|| {
        client::Client::new()
            .configure_transport(|transport| transport.redirect(client::reqwest::redirect::Policy::none()))
    });

    pub const CLOUD_URL: &str = "https://api.cal.com";
    pub const SOURCE: &str = "calcom";
    const WEBHOOK_VERSION: &str = "2021-10-20";
    const EVENT_TYPE_VERSION: &str = "2026-06-12";
    pub const TRIGGERS: [&str; 5] = [
        "BOOKING_CREATED",
        "BOOKING_RESCHEDULED",
        "BOOKING_CANCELLED",
        "BOOKING_REJECTED",
        "BOOKING_NO_SHOW_UPDATED",
    ];

    #[derive(Debug, thiserror::Error)]
    pub enum CalcomError {
        #[error("This Cal.com API address is not configured")]
        UnknownBase,
        #[error("Cal.com refused the API key")]
        Refused,
        #[error("Cal.com answered {status}: {message}")]
        Api { status: u16, message: String },
        #[error(transparent)]
        Http(#[from] client::Error),
    }

    #[derive(Clone, Debug, Default, Deserialize)]
    #[serde(default, rename_all = "camelCase")]
    pub struct Profile {
        pub username: String,
        pub email: String,
        pub name: String,
        pub time_zone: String,
    }

    #[derive(Clone, Debug, Default, Deserialize)]
    #[serde(default, rename_all = "camelCase")]
    pub struct EventType {
        pub title: String,
        pub slug: String,
        pub length_in_minutes: i64,
        pub hidden: bool,
        pub booking_url: String,
    }

    #[derive(Clone, Debug, Default, Deserialize)]
    #[serde(default, rename_all = "camelCase")]
    pub struct Person {
        pub name: String,
        pub email: String,
        pub time_zone: String,
    }

    #[derive(Clone, Debug, Default, Deserialize)]
    #[serde(default, rename_all = "camelCase")]
    pub struct Metadata {
        pub video_call_url: String,
    }

    #[derive(Clone, Debug, Default, Deserialize)]
    #[serde(default, rename_all = "camelCase")]
    pub struct Booking {
        pub uid: String,
        pub title: String,
        pub description: String,
        pub additional_notes: String,
        pub start_time: Option<Timestamp>,
        pub end_time: Option<Timestamp>,
        pub location: String,
        pub status: String,
        pub organizer: Person,
        pub attendees: Vec<Person>,
        pub reschedule_uid: String,
        pub cancellation_reason: String,
        pub metadata: Metadata,
    }

    impl Booking {
        pub fn guest(&self) -> Option<&Person> {
            self.attendees.iter().find(|attendee| {
                !attendee.email.is_empty() && !attendee.email.eq_ignore_ascii_case(&self.organizer.email)
            })
        }
    }

    #[derive(Clone, Debug, Default, Deserialize)]
    #[serde(default)]
    pub struct BookingEvent {
        #[serde(rename = "triggerEvent")]
        pub trigger: String,
        pub payload: Booking,
    }

    fn failure(response: &Response) -> CalcomError {
        let status = response.status().as_u16();
        if status == 401 || status == 403 {
            return CalcomError::Refused;
        }
        let body: serde_json::Value = response.json().unwrap_or_default();
        let message = [&body["error"]["message"], &body["message"]]
            .into_iter()
            .filter_map(serde_json::Value::as_str)
            .find(|message| !message.trim().is_empty())
            .map_or_else(
                || response.status().canonical_reason().unwrap_or("error").to_owned(),
                str::to_owned,
            );
        CalcomError::Api { status, message }
    }

    pub fn allowed_base(url: &str) -> Option<String> {
        let url = url::Url::parse(url.trim()).ok()?;
        if url.scheme() != "https"
            || url.host_str().is_none()
            || !url.username().is_empty()
            || url.password().is_some()
            || url.query().is_some()
            || url.fragment().is_some()
        {
            return None;
        }
        let base = url.as_str().trim_end_matches('/');
        (base == CLOUD_URL
            || settings()
                .calcom_allowed_base_urls
                .iter()
                .any(|configured| configured.trim().trim_end_matches('/') == base))
        .then(|| base.to_owned())
    }

    fn base(url: &str) -> Result<String, CalcomError> {
        allowed_base(url).ok_or(CalcomError::UnknownBase)
    }

    pub async fn me(url: &str, key: &str) -> Result<Profile, CalcomError> {
        #[derive(Default, Deserialize)]
        #[serde(default)]
        struct Answer {
            data: Profile,
        }

        let response = HTTP
            .get(format!("{}/v2/me", base(url)?))
            .token(key)
            .accept_json()
            .timeout(TIMEOUT)
            .await?;
        if !response.successful() {
            return Err(failure(&response));
        }
        Ok(response.json::<Answer>()?.data)
    }

    pub async fn event_types(url: &str, key: &str, username: &str) -> Result<Vec<EventType>, CalcomError> {
        #[derive(Default, Deserialize)]
        #[serde(default)]
        struct Answer {
            data: Vec<EventType>,
        }

        let response = HTTP
            .get(format!("{}/v2/event-types", base(url)?))
            .token(key)
            .accept_json()
            .header("cal-api-version", EVENT_TYPE_VERSION)
            .query([("username", username)])
            .timeout(TIMEOUT)
            .await?;
        if !response.successful() {
            return Err(failure(&response));
        }
        Ok(response.json::<Answer>()?.data)
    }

    pub async fn create_webhook(url: &str, key: &str, subscriber: &str, secret: &str) -> Result<String, CalcomError> {
        let response = HTTP
            .post(format!("{}/v2/webhooks", base(url)?))
            .token(key)
            .accept_json()
            .json(json!({
                "subscriberUrl": subscriber,
                "triggers": TRIGGERS,
                "active": true,
                "secret": secret,
                "version": WEBHOOK_VERSION,
            }))
            .timeout(TIMEOUT)
            .await?;
        if !response.successful() {
            return Err(failure(&response));
        }
        let body: serde_json::Value = response.json()?;
        let id = match &body["data"]["id"] {
            serde_json::Value::String(id) => id.clone(),
            serde_json::Value::Null => String::new(),
            other => other.to_string(),
        };
        if id.is_empty() || id.len() > 64 {
            return Err(CalcomError::Api {
                status: response.status().as_u16(),
                message: "missing webhook ID".to_owned(),
            });
        }
        Ok(id)
    }

    pub async fn delete_webhook(url: &str, key: &str, id: &str) -> Result<(), CalcomError> {
        let response = HTTP
            .delete(format!("{}/v2/webhooks/{{id}}", base(url)?))
            .url_parameters([("id", id)])
            .token(key)
            .accept_json()
            .timeout(TIMEOUT)
            .await?;
        if !response.successful() && response.status().as_u16() != 404 {
            return Err(failure(&response));
        }
        Ok(())
    }

    pub fn valid_signature(secret: &str, header: &str, body: &[u8]) -> bool {
        let header = header.trim();
        same_signature(
            &hmac_hex(secret.as_bytes(), &[body]),
            header.strip_prefix("sha256=").unwrap_or(header),
        )
    }
}
