use laravel::db;
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::queue::{self, Queueable, job};
use laravel::str::Uuid;

use crate::actions::{messages, privacy};
use crate::events::{self, Change, Source};
use crate::models::{
    Activity, ActivityKind, CallDirection, CallOutcome, CallSettings, Channel, Contact, Entity, Membership, Message,
    Role, Workspace, normalize_phone,
};
use crate::reach::{self, Outgoing};
use crate::tenancy;

pub struct Call {
    pub source: String,
    pub external_id: String,
    pub direction: CallDirection,
    pub outcome: CallOutcome,
    pub phone: String,
    pub seconds: i32,
}

pub async fn record(workspace_id: Uuid, call: Call) -> laravel::Result<Option<Uuid>> {
    if call.source.is_empty()
        || call.source.chars().count() > 32
        || call.external_id.is_empty()
        || call.external_id.chars().count() > 128
    {
        return Err(laravel::abort_with(
            422,
            "A call needs its provider name and provider call ID.",
        ));
    }
    if !Workspace::find(workspace_id)
        .await?
        .is_some_and(|workspace| workspace.is_available())
    {
        return Ok(None);
    }
    let phone = normalize_phone(&call.phone);
    let duration = call.seconds.max(0);
    events::as_actor(None, Source::Sync, async || {
        tenancy::run(workspace_id, async || {
            let lock = format!("calls:{workspace_id}");
            db::query!("SELECT pg_advisory_xact_lock(hashtextextended({lock}, 0))")
                .statement()
                .await?;
            if let Some(existing) = lookup(workspace_id, &call.source, &call.external_id).await? {
                return Ok(Some(existing.id));
            }
            let settings = settings(workspace_id).await?;
            let configured = settings.as_ref().and_then(|settings| settings.assignee_id);
            let members = Membership::query().filter(Membership::workspace_id.eq(workspace_id) & Membership::is_live());
            let assignee = match configured {
                Some(id) if members.clone().filter(Membership::user_id.eq(id)).exists().await? => id,
                _ => {
                    members
                        .filter(Membership::role.eq(Role::Owner))
                        .order_by(Membership::id)
                        .first_or_fail()
                        .await?
                        .user_id
                }
            };
            let (contact, caller_new, body) = match phone.as_deref() {
                Some(phone) => match_contact(workspace_id, phone, assignee).await?,
                None => (None, false, None),
            };
            let contact_id = contact.as_ref().map(|contact| contact.id);
            let company_id = contact.as_ref().and_then(|contact| contact.company_id);
            let assignee_id = contact.and_then(|contact| contact.owner_id).unwrap_or(assignee);
            let missed = call.direction == CallDirection::Inbound && call.outcome != CallOutcome::Connected;
            let subject = match (call.direction, missed) {
                (CallDirection::Outbound, _) => "Outbound call",
                (_, true) => "Missed call",
                _ => "Inbound call",
            };
            let now = laravel::now().timestamp();
            let activity = create!(Activity {
                workspace_id,
                kind: ActivityKind::Call,
                subject,
                body: body.clone(),
                completed_at: now,
                creator_id: assignee,
                assignee_id,
                contact_id,
                company_id,
                call_direction: call.direction,
                call_outcome: call.outcome,
                duration_seconds: duration,
                source: call.source.as_str(),
                external_id: call.external_id.as_str(),
            })
            .await?;
            let changes = vec![
                Change::new("direction", None, Some(enum_name(call.direction)?)),
                Change::new("outcome", None, Some(enum_name(call.outcome)?)),
                Change::new("minutes", None, Some(format!("{:.2}", f64::from(duration) / 60.0))),
                Change::new("caller_new", None, Some(caller_new.to_string())),
            ];
            events::record_type(
                workspace_id,
                Entity::Activity,
                activity.id,
                "call.ended",
                changes.clone(),
            )
            .await?;
            if missed {
                events::record_type(workspace_id, Entity::Activity, activity.id, "call.missed", changes).await?;
                if settings.as_ref().is_none_or(|settings| settings.callback_tasks) {
                    let minutes = settings.as_ref().map_or(15, |settings| settings.callback_minutes);
                    let due_at = now.checked_add(i64::from(minutes).minutes())?;
                    create!(Activity {
                        workspace_id,
                        kind: ActivityKind::Task,
                        subject: "Return the missed call",
                        body,
                        due_at,
                        creator_id: assignee,
                        assignee_id,
                        contact_id,
                        company_id,
                    })
                    .await?;
                }
            }
            if call.direction == CallDirection::Inbound
                && contact_id.is_some()
                && settings
                    .as_ref()
                    .and_then(|settings| template(settings, missed))
                    .is_some()
            {
                FollowUpCall {
                    workspace_id,
                    activity_id: activity.id,
                    missed,
                }
                .dispatch()
                .await?;
            }
            Ok(Some(activity.id))
        })
        .await
    })
    .await
}

fn enum_name(value: impl serde::Serialize) -> laravel::Result<String> {
    match serde_json::to_value(value)? {
        serde_json::Value::String(name) => Ok(name),
        _ => Err(laravel::abort_with(500, "The call event could not be recorded.")),
    }
}

async fn lookup(workspace_id: Uuid, source: &str, external_id: &str) -> laravel::Result<Option<Activity>> {
    Activity::query()
        .filter(
            Activity::workspace_id.eq(workspace_id)
                & Activity::kind.eq(ActivityKind::Call)
                & Activity::source.eq(source)
                & Activity::external_id.eq(external_id),
        )
        .first()
        .await
}

async fn match_contact(
    workspace_id: Uuid,
    phone: &str,
    owner: Uuid,
) -> laravel::Result<(Option<Contact>, bool, Option<String>)> {
    let digits = phone.trim_start_matches('+');
    let mut contacts = Contact::query()
        .filter(Contact::workspace_id.eq(workspace_id) & Contact::is_live())
        .filter(db::raw!("regexp_replace(phone, '[^0-9]', '', 'g') = {digits}"))
        .limit(2)
        .get()
        .await?;
    match contacts.len() {
        0 => {
            let contact = create!(Contact {
                workspace_id,
                first_name: phone,
                phone,
                owner_id: owner
            })
            .await?;
            Ok((Some(contact), true, None))
        }
        1 => Ok((contacts.pop(), false, None)),
        _ => Ok((
            None,
            false,
            Some(format!(
                "Several contacts use {phone}. Match the call before following up."
            )),
        )),
    }
}

async fn settings(workspace_id: Uuid) -> laravel::Result<Option<CallSettings>> {
    CallSettings::query()
        .filter(CallSettings::workspace_id.eq(workspace_id))
        .first()
        .await
}

fn template(settings: &CallSettings, missed: bool) -> Option<&str> {
    let selected = if missed {
        &settings.missed_template
    } else {
        &settings.answered_template
    };
    selected.as_deref().filter(|name| !name.is_empty())
}

#[derive(Queueable)]
pub struct FollowUpCall {
    pub workspace_id: Uuid,
    pub activity_id: Uuid,
    pub missed: bool,
}

#[job(name = "calls.follow_up")]
impl FollowUpCall {
    async fn handle(self) -> laravel::Result<()> {
        let Some(workspace) = Workspace::find(self.workspace_id)
            .await?
            .filter(Workspace::is_available)
        else {
            return Ok(());
        };
        if laravel::config()
            .section::<crate::config::services::Reach>()
            .whatsapp_sender
            .as_ref()
            .is_none_or(String::is_empty)
        {
            return Ok(());
        }
        let Some(settings) = tenancy::run(self.workspace_id, async || settings(self.workspace_id).await).await? else {
            return Ok(());
        };
        let Some(template) = template(&settings, self.missed) else {
            return Ok(());
        };
        let local = laravel::now().in_tz(&workspace.timezone)?;
        let hour = i16::from(local.hour());
        if hour < settings.start_hour || hour >= settings.end_hour {
            let day = if hour >= settings.end_hour {
                local.date().tomorrow()?
            } else {
                local.date()
            };
            let opens = day
                .at(settings.start_hour as i8, 0, 0, 0)
                .in_tz(&workspace.timezone)?
                .timestamp();
            let delay = (opens.as_second() - local.timestamp().as_second()).max(1);
            queue::dispatch(self).delay(delay.seconds()).await?;
            return Ok(());
        }

        let workspace_id = self.workspace_id;
        tenancy::run(workspace_id, async || {
            let Some(activity) = Activity::query()
                .filter(
                    Activity::workspace_id.eq(workspace_id)
                        & Activity::id.eq(self.activity_id)
                        & Activity::is_live()
                        & Activity::completed_at.gt(laravel::now().minus(24.hours())),
                )
                .lock_for_update()
                .first()
                .await?
            else {
                return Ok(());
            };
            let Some(id) = activity.contact_id else {
                return Ok(());
            };
            let key = format!("call:{}", activity.id);
            if Message::query()
                .filter(
                    Message::workspace_id.eq(workspace_id)
                        & Message::provider.eq("reach")
                        & Message::thread_key.eq(&key),
                )
                .exists()
                .await?
            {
                return Ok(());
            }
            let Some(contact) = Contact::query()
                .filter(Contact::workspace_id.eq(workspace_id) & Contact::id.eq(id) & Contact::is_live())
                .first()
                .await?
            else {
                return Ok(());
            };
            let Some(phone) = contact.phone.as_deref().and_then(normalize_phone) else {
                return Ok(());
            };
            if privacy::reachable(workspace_id, id, Channel::Whatsapp, true)
                .await?
                .is_err()
            {
                return Ok(());
            }
            let accepted = reach::send(&Outgoing::whatsapp_template(
                &phone,
                template,
                &settings.template_language,
                &[],
                &key,
            ))
            .await
            .map_err(|err| laravel::abort_with(502, err.to_string()))?;
            let mut message = messages::Draft::new(workspace_id, Channel::Whatsapp, "outbound", "reach");
            message.link = messages::link_contact(workspace_id, &contact).await?;
            message.thread_key = Some(key);
            message.external_id = accepted.id;
            message.to_addresses = Some(phone);
            message.body_text = Some(format!("WhatsApp template: {template}"));
            message.snippet.clone_from(&message.body_text);
            messages::record_outbound(&message).await?;
            Ok(())
        })
        .await
    }
}

pub async fn save_recording(
    workspace_id: Uuid,
    source: &str,
    external_id: &str,
    format: &str,
    audio: &[u8],
) -> laravel::Result<()> {
    if audio.is_empty() || audio.len() > 128 << 20 || !crate::ai::AUDIO_FORMATS.contains(&format) {
        return Err(laravel::abort_with(
            422,
            "Provide a supported recording of up to 128 MiB.",
        ));
    }
    let file = format!("recordings/{workspace_id}/{}.{format}", laravel::str::uuid7());
    laravel::storage::put(&file, audio).await?;
    let result = TranscribeCall {
        workspace_id,
        source: source.to_owned(),
        external_id: external_id.to_owned(),
        format: format.to_owned(),
        file: file.clone(),
    }
    .dispatch()
    .await;
    if let Err(err) = result {
        let _ = laravel::storage::delete(&file).await;
        return Err(err);
    }
    Ok(())
}

#[derive(Queueable)]
struct TranscribeCall {
    workspace_id: Uuid,
    source: String,
    external_id: String,
    format: String,
    file: String,
}

#[job(name = "calls.transcribe", tries = 3, timeout = 30.minutes(), backoff = [1.minutes(), 5.minutes()])]
impl TranscribeCall {
    async fn handle(self) -> laravel::Result<()> {
        let activity = tenancy::run(self.workspace_id, async || {
            lookup(self.workspace_id, &self.source, &self.external_id).await
        })
        .await?;
        if let Some(activity) = activity.filter(|a| a.deleted_at.is_none() && !has_transcript(a))
            && crate::ai::ready(self.workspace_id).await.is_ok()
        {
            let audio = laravel::storage::get_with_limit(&self.file, 128 << 20).await?;
            let parts = if self.format == "mp3" {
                split_mp3(&audio, 8 << 20)
            } else {
                vec![audio.as_ref()]
            };
            let mut transcript = Vec::with_capacity(parts.len());
            for part in parts {
                let text = crate::ai::transcribe(self.workspace_id, Some(activity.creator_id), part, &self.format)
                    .await
                    .map_err(|err| crate::agents::explain(&err))?;
                transcript.push(text);
            }
            tenancy::run(self.workspace_id, async || {
                let mut current = Activity::query()
                    .filter(
                        Activity::workspace_id.eq(self.workspace_id)
                            & Activity::id.eq(activity.id)
                            & Activity::is_live(),
                    )
                    .lock_for_update()
                    .first_or_fail()
                    .await?;
                if !has_transcript(&current) {
                    let prefix = current
                        .body
                        .take()
                        .map(|body| format!("{body}\n\n"))
                        .unwrap_or_default();
                    let body = format!("{prefix}Transcript\n{}", transcript.join("\n\n"));
                    update!(current { body }).await?;
                    events::record(
                        self.workspace_id,
                        Entity::Activity,
                        activity.id,
                        "transcribed",
                        Vec::new(),
                    )
                    .await?;
                }
                Ok(())
            })
            .await?;
        }
        laravel::storage::delete(&self.file).await?;
        Ok(())
    }
}

fn has_transcript(activity: &Activity) -> bool {
    activity
        .body
        .as_deref()
        .is_some_and(|body| body.contains("Transcript\n"))
}

pub fn split_mp3(mut bytes: &[u8], limit: usize) -> Vec<&[u8]> {
    let mut parts = Vec::new();
    while bytes.len() > limit.max(1) {
        let start = limit.max(1);
        let Some(offset) = bytes[start..].windows(4).position(|frame| {
            frame[0] == 0xff
                && frame[1] & 0xe0 == 0xe0
                && frame[1] >> 3 & 3 != 1
                && frame[1] >> 1 & 3 != 0
                && !matches!(frame[2] >> 4, 0 | 15)
                && frame[2] >> 2 & 3 != 3
        }) else {
            break;
        };
        let (part, rest) = bytes.split_at(start + offset);
        parts.push(part);
        bytes = rest;
    }
    parts.push(bytes);
    parts
}
