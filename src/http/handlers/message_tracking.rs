use std::sync::LazyLock;

use base64::Engine as _;
use base64::engine::general_purpose::URL_SAFE_NO_PAD;
use laravel::axum::body::Bytes;
use laravel::model::update;
use laravel::prelude::*;
use laravel::str::Uuid;
use regex::Regex;
use serde::Deserialize;
use url::Url;

use crate::events::{self, Change, Source};
use crate::models::{Channel, Entity, Message};
use crate::{reach, tenancy};

const PIXEL: &[u8] = b"GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;";
static LINKS: LazyLock<Regex> = LazyLock::new(|| Regex::new(r#"https?://[^\s<>"')\]]+"#).expect("URL pattern"));

#[derive(Deserialize)]
pub struct Open {
    workspace: String,
    token: String,
}

#[derive(Deserialize)]
pub struct Click {
    workspace: String,
    token: String,
    signature: String,
    link: String,
}

pub struct EmailBody {
    pub plain: String,
    pub html: String,
}

pub fn email(message: &Message, body: &str) -> EmailBody {
    let base = message
        .tracking_token
        .as_ref()
        .map(|token| laravel::url::to(&format!("/t/{}/{token}", message.workspace_id)));
    let mut plain = String::new();
    let mut html = String::from("<div style=\"white-space: pre-wrap\">");
    let mut offset = 0;
    for found in LINKS.find_iter(body) {
        let text = &body[offset..found.start()];
        plain.push_str(text);
        escape(&mut html, text);
        let raw = found.as_str();
        let link = raw.trim_end_matches(['.', ',', ';', ':', '!', '?']);
        let trailing = &raw[link.len()..];
        if destination(link).is_some() {
            let tracked = base
                .as_deref()
                .zip(message.tracking_token.as_deref())
                .and_then(|(base, token)| {
                    let encoded = URL_SAFE_NO_PAD.encode(link);
                    signature(&format!("{}/{token}/{encoded}", message.workspace_id))
                        .map(|signature| format!("{base}/{signature}/{encoded}"))
                        .filter(|url| url.len() <= 4096)
                });
            plain.push_str(tracked.as_deref().unwrap_or(link));
            html.push_str("<a href=\"");
            escape(&mut html, tracked.as_deref().unwrap_or(link));
            html.push_str("\">");
            escape(&mut html, link);
            html.push_str("</a>");
        } else {
            plain.push_str(link);
            escape(&mut html, link);
        }
        plain.push_str(trailing);
        escape(&mut html, trailing);
        offset = found.end();
    }
    plain.push_str(&body[offset..]);
    escape(&mut html, &body[offset..]);
    html.push_str("</div>");
    if let Some(base) = base {
        html.push_str("<img width=\"1\" height=\"1\" alt=\"\" src=\"");
        escape(&mut html, &format!("{base}/open.gif"));
        html.push_str("\">");
    }
    EmailBody { plain, html }
}

pub async fn open(Params(params): Params<Open>) -> Response {
    if let Ok(workspace) = params.workspace.parse()
        && let Err(error) = count(workspace, &params.token, false).await
    {
        tracing::warn!(%error, "Could not record an email open");
    }
    (
        [("content-type", "image/gif"), ("cache-control", "no-store")],
        Bytes::from_static(PIXEL),
    )
        .into_response()
}

pub async fn click(Params(params): Params<Click>) -> laravel::Result<Response> {
    let workspace: Uuid = params.workspace.parse().map_err(|_| laravel::abort(404))?;
    if params.link.len() > 4096 || !valid_token(&params.token) {
        laravel::abort!(404);
    }
    let valid = signature(&format!("{workspace}/{}/{}", params.token, params.link))
        .is_some_and(|expected| reach::same_signature(&expected, &params.signature))
        || signature(&format!("{}/{}", params.token, params.link))
            .is_some_and(|legacy| reach::same_signature(&legacy, &params.signature));
    if !valid {
        laravel::abort!(404);
    }
    let decoded = URL_SAFE_NO_PAD.decode(&params.link).map_err(|_| laravel::abort(404))?;
    let link = std::str::from_utf8(&decoded)
        .ok()
        .and_then(destination)
        .ok_or_else(|| laravel::abort(404))?;
    if !count(workspace, &params.token, true).await? {
        laravel::abort!(404);
    }
    Ok((
        StatusCode::FOUND,
        [
            ("location", link.as_str()),
            ("cache-control", "no-store"),
            ("referrer-policy", "no-referrer"),
        ],
    )
        .into_response())
}

fn destination(link: &str) -> Option<Url> {
    let url = Url::parse(link).ok()?;
    (matches!(url.scheme(), "https" | "http")
        && url.host_str().is_some()
        && url.username().is_empty()
        && url.password().is_none())
    .then_some(url)
}

fn valid_token(token: &str) -> bool {
    token.len() == 32 && token.bytes().all(|byte| byte.is_ascii_alphanumeric())
}

fn signature(input: &str) -> Option<String> {
    let config = laravel::config();
    let secret = config.app.key.as_deref()?;
    Some(reach::hmac_hex(secret.as_bytes(), &[input.as_bytes()])[..16].to_owned())
}

async fn count(workspace_id: Uuid, token: &str, clicked: bool) -> laravel::Result<bool> {
    if !valid_token(token) {
        return Ok(false);
    }
    events::as_actor(None, Source::Public, async || {
        tenancy::run(workspace_id, async || {
            let Some(mut message) = Message::query()
                .filter(Message::workspace_id.eq(workspace_id) & Message::tracking_token.eq(token))
                .filter(Message::is_live() & Message::channel.eq(Channel::Email))
                .lock_for_update()
                .first()
                .await?
            else {
                return Ok(false);
            };
            let now = laravel::now().timestamp();
            if clicked {
                let first = message.clicked_at.is_none();
                update!(message {
                    clicks: message.clicks.saturating_add(1),
                    clicked_at: message.clicked_at.or(Some(now)),
                })
                .await?;
                if first && let Some(contact) = message.contact_id {
                    events::record(
                        workspace_id,
                        Entity::Contact,
                        contact,
                        "clicked",
                        vec![Change::new("email", None, message.subject.clone())],
                    )
                    .await?;
                }
            } else {
                update!(message {
                    opens: message.opens.saturating_add(1),
                    opened_at: message.opened_at.or(Some(now)),
                })
                .await?;
            }
            Ok(true)
        })
        .await
    })
    .await
}

fn escape(output: &mut String, text: &str) {
    for character in text.chars() {
        match character {
            '&' => output.push_str("&amp;"),
            '<' => output.push_str("&lt;"),
            '>' => output.push_str("&gt;"),
            '"' => output.push_str("&quot;"),
            '\'' => output.push_str("&#39;"),
            other => output.push(other),
        }
    }
}
