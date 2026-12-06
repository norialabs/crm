use laravel::cache;
use laravel::db::Builder;
use laravel::prelude::*;
use laravel::queue::{Queueable, job};
use laravel::str::Uuid;

use super::{AgentError, apply, converse, dismiss, find};
use crate::ai::{self, Turn};
use crate::models::{ActionStatus, User};
use crate::reach::{self, Outgoing};
use crate::tenancy::Tenant;

#[derive(Clone, Copy, serde::Deserialize, serde::Serialize)]
#[serde(rename_all = "snake_case")]
pub enum Channel {
    Telegram,
    Whatsapp,
}

impl Channel {
    pub fn users(self, address: &str) -> Builder<User> {
        let linked = match self {
            Self::Telegram => User::telegram_chat.eq(address),
            Self::Whatsapp => User::whatsapp_phone.eq(address),
        };
        User::query().filter(linked & User::retired_at.is_null())
    }

    fn name(self) -> &'static str {
        match self {
            Self::Telegram => "telegram",
            Self::Whatsapp => "whatsapp",
        }
    }
}

#[derive(Queueable)]
pub struct ChatJob {
    pub event_id: String,
    pub user_id: Uuid,
    pub channel: Channel,
    pub to: String,
    pub text: String,
    pub sender_id: String,
    pub media_id: String,
}

#[job(name = "agents.chat")]
impl ChatJob {
    async fn handle(self) -> laravel::Result<()> {
        let Some(user) = self.linked_user().await? else {
            return Ok(());
        };
        let Some(workspace_id) = user.current_workspace_id else {
            return self
                .respond("Open the CRM and pick a workspace, then send your message again.")
                .await;
        };
        let Some(tenant) = Tenant::for_member(workspace_id, user.id).await? else {
            return self.respond("Open the CRM and pick a workspace you belong to.").await;
        };

        let text = if self.media_id.is_empty() {
            self.text.clone()
        } else {
            if ai::ready(workspace_id).await.is_err() {
                return self
                    .respond("Turn on the assistant in this workspace to use voice notes.")
                    .await;
            }
            let (audio, format) = reach::download_whatsapp_audio(&self.sender_id, &self.media_id).await?;
            let transcript = ai::transcribe(workspace_id, Some(user.id), &audio, format)
                .await
                .map_err(|err| super::explain(&err))?;
            if self.linked_user().await?.and_then(|user| user.current_workspace_id) != Some(workspace_id) {
                return Ok(());
            }
            format!("Voice note: {transcript}")
        };

        let answer = match conversation(&tenant, &user, self.channel, &self.to, &text).await {
            Ok(answer) => answer,
            Err(err) => {
                tracing::warn!(workspace = %workspace_id, status = %err.status(), "Assistant chat failed");
                "I could not complete that request. Try again in the CRM.".to_owned()
            }
        };
        if self.linked_user().await?.and_then(|user| user.current_workspace_id) != Some(workspace_id) {
            return Ok(());
        }
        self.respond(&answer).await
    }
}

impl ChatJob {
    async fn linked_user(&self) -> laravel::Result<Option<User>> {
        self.channel
            .users(&self.to)
            .filter(User::id.eq(self.user_id))
            .first()
            .await
    }

    async fn respond(&self, text: &str) -> laravel::Result<()> {
        let text: String = text.chars().take(4000).collect();
        let key = format!("assistant:{}", self.event_id);
        let outgoing = match self.channel {
            Channel::Whatsapp => Outgoing::whatsapp_text(&self.to, &text, &key),
            Channel::Telegram => Outgoing::telegram_text(&self.to, &text, &key),
        };
        reach::queue(outgoing).await
    }
}

fn epoch_key(workspace_id: Uuid) -> String {
    format!("assistant:epoch:{workspace_id}")
}

pub async fn forget_workspace(workspace_id: Uuid) -> laravel::Result<()> {
    cache::put(&epoch_key(workspace_id), laravel::str::uuid7(), 25.hours()).await?;
    Ok(())
}

async fn conversation(tenant: &Tenant, user: &User, channel: Channel, to: &str, text: &str) -> laravel::Result<String> {
    let epoch = cache::get::<Uuid>(&epoch_key(tenant.workspace_id))
        .await?
        .unwrap_or_default();
    let key = format!(
        "assistant:{}:{}:{}:{to}:{epoch}",
        tenant.workspace_id,
        user.id,
        channel.name()
    );
    let decision = text.trim().trim_matches(['.', '!']).to_ascii_lowercase();
    let (word, code) = decision.split_once(' ').unwrap_or((&decision, ""));
    if matches!(word, "yes" | "no") {
        let code = code.trim();
        if code.len() != 12 || !code.bytes().all(|byte| byte.is_ascii_hexdigit()) {
            return Ok("Include the confirmation code shown with the changes.".to_owned());
        }
        return decide(tenant, &format!("{key}:pending:{code}"), word == "yes").await;
    }

    let history_key = format!("{key}:history");
    let mut history = cache::get::<Vec<Turn>>(&history_key).await?.unwrap_or_default();
    let reply = crate::events::as_actor(Some(user.id), crate::events::Source::Ai, async || {
        converse(tenant, user, text, &history)
            .await
            .map_err(|err| super::explain(&err))
    })
    .await?;
    let mut answer = reply.answer;
    let pending: Vec<_> = reply
        .actions
        .iter()
        .filter(|action| action.status == ActionStatus::Proposed)
        .take(10)
        .collect();
    if let Some(first) = pending.first() {
        let code = first.id.to_string()[24..].to_owned();
        let ids: Vec<_> = pending.iter().map(|action| action.id).collect();
        cache::put(&format!("{key}:pending:{code}"), ids, 1.hours()).await?;
        let changes = pending
            .iter()
            .enumerate()
            .map(|(index, action)| {
                format!(
                    "{}. {}",
                    index + 1,
                    action.summary.chars().take(160).collect::<String>()
                )
            })
            .collect::<Vec<_>>()
            .join("\n");
        answer = format!(
            "Reply YES {code} to confirm or NO {code} to dismiss these changes.\n\n{changes}\n\n{}",
            answer.chars().take(1200).collect::<String>()
        );
    }
    history.extend([
        Turn {
            role: "user".to_owned(),
            content: text.to_owned(),
        },
        Turn {
            role: "assistant".to_owned(),
            content: answer.clone(),
        },
    ]);
    history.drain(..history.len().saturating_sub(12));
    cache::put(&history_key, history, 24.hours()).await?;
    Ok(answer)
}

async fn decide(tenant: &Tenant, key: &str, confirm: bool) -> laravel::Result<String> {
    let Some(ids) = cache::get::<Vec<Uuid>>(key).await? else {
        return Ok("That confirmation code is no longer active in this conversation.".to_owned());
    };
    if !cache::add(&format!("{key}:used"), true, 1.hours()).await? {
        return Ok("That confirmation code is no longer active in this conversation.".to_owned());
    }
    let mut results = Vec::new();
    for id in ids {
        let action = find(tenant, id).await?;
        let result = if confirm {
            apply(tenant, action).await
        } else {
            dismiss(tenant, action).await
        };
        match result {
            Ok(action) if action.status == ActionStatus::Applied => results.push(format!("Done: {}", action.summary)),
            Ok(action) if action.status == ActionStatus::Dismissed => {
                results.push(format!("Dismissed: {}", action.summary))
            }
            Ok(action) => results.push(format!("Could not: {}", action.summary)),
            Err(AgentError::Decided) => {}
            Err(error) => return Err(laravel::abort_with(409, error.to_string())),
        }
    }
    Ok(if results.is_empty() {
        "Those changes have already been dealt with.".to_owned()
    } else {
        results.join("\n")
    })
}
