use laravel::model::create;
use laravel::str::Uuid;

use crate::events::{self, Change};
use crate::models::{Channel, Consent, Entity, Workspace};

#[derive(Clone, Debug, Default)]
pub struct ConsentEntry {
    pub workspace_id: Uuid,
    pub contact_id: Uuid,
    pub channel: String,
    pub status: String,
    pub basis: String,
    pub source: String,
    pub note: Option<String>,
    pub recorder_id: Option<Uuid>,
}

pub async fn record_consent(entry: ConsentEntry) -> laravel::Result<Consent> {
    let consent = create!(Consent {
        workspace_id: entry.workspace_id,
        contact_id: entry.contact_id,
        channel: entry.channel,
        status: entry.status,
        basis: entry.basis,
        source: entry.source,
        note: entry.note,
        recorder_id: entry.recorder_id,
        recorded_at: laravel::now(),
    })
    .await?;
    let summary = format!("{} {}", consent.channel, consent.status);
    events::record(
        consent.workspace_id,
        Entity::Contact,
        consent.contact_id,
        "consent_changed",
        vec![Change::new("consent", None, Some(summary))],
    )
    .await?;
    Ok(consent)
}

pub async fn latest_consent(workspace_id: Uuid, contact_id: Uuid, channel: &str) -> laravel::Result<Option<Consent>> {
    Consent::query()
        .filter(Consent::workspace_id.eq(workspace_id) & Consent::contact_id.eq(contact_id))
        .filter(Consent::channel.eq(channel))
        .order_by(Consent::recorded_at.desc())
        .order_by(Consent::id.desc())
        .first()
        .await
}

pub fn channel_name(channel: Channel) -> &'static str {
    match channel {
        Channel::Whatsapp => "WhatsApp",
        Channel::Sms => "SMS",
        Channel::Email => "email",
    }
}

pub async fn reachable(
    workspace_id: Uuid,
    contact_id: Uuid,
    channel: Channel,
    outreach: bool,
) -> laravel::Result<Result<(), String>> {
    let latest = latest_consent(workspace_id, contact_id, channel.as_str()).await?;
    if let Some(latest) = latest.as_ref().filter(|latest| latest.status == "withdrawn") {
        return Ok(Err(format!(
            "They opted out of {} on {}.",
            channel_name(channel),
            latest.recorded_at.strftime("%-d %B %Y")
        )));
    }
    if !outreach || latest.is_some_and(|latest| latest.status == "granted") {
        return Ok(Ok(()));
    }
    if Workspace::find_or_fail(workspace_id).await?.outreach_needs_consent {
        return Ok(Err(format!(
            "There is no recorded consent for {} outreach.",
            channel_name(channel)
        )));
    }
    Ok(Ok(()))
}

const OPT_OUT_WORDS: [&str; 5] = ["stop", "acha", "unsubscribe", "stop all", "cancel"];
const OPT_IN_WORDS: [&str; 3] = ["start", "anza", "subscribe"];

pub async fn consent_from_reply(
    workspace_id: Uuid,
    contact_id: Uuid,
    channel: Channel,
    text: &str,
) -> laravel::Result<()> {
    let word = text.trim_matches(['.', '!']).trim().to_lowercase();
    let status = if OPT_OUT_WORDS.contains(&word.as_str()) {
        "withdrawn"
    } else if OPT_IN_WORDS.contains(&word.as_str()) {
        "granted"
    } else {
        return Ok(());
    };
    record_consent(ConsentEntry {
        workspace_id,
        contact_id,
        channel: channel.as_str().to_owned(),
        status: status.to_owned(),
        basis: "consent".to_owned(),
        source: format!("Replied {}", word.to_uppercase()),
        ..ConsentEntry::default()
    })
    .await?;
    Ok(())
}
