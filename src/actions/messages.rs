use laravel::db;
use laravel::model::{create, update};
use laravel::str::Uuid;
use laravel::time::Timestamp;

use crate::actions::leads::clip_text;
use crate::actions::privacy;
use crate::events::{self, Source};
use crate::mailboxes::calcom::{self, BookingEvent, Person};
use crate::mailboxes::{Address, Event, MailMessage};
use crate::models::{
    Activity, ActivityKind, BookingConnection, Channel, Contact, Deal, Entity, MailboxConnection, Message,
    MessageStatus,
};

pub fn phone_key(phone: &str) -> String {
    let digits: String = phone.chars().filter(char::is_ascii_digit).collect();
    let skip = digits.len().saturating_sub(9);
    digits[skip..].to_owned()
}

#[derive(Clone, Copy, Debug, Default)]
pub struct Link {
    pub contact_id: Option<Uuid>,
    pub company_id: Option<Uuid>,
    pub deal_id: Option<Uuid>,
    pub partner_id: Option<Uuid>,
}

pub async fn link_contact(workspace_id: Uuid, contact: &Contact) -> laravel::Result<Link> {
    let company_id = contact.company_id;
    let deal = Deal::query()
        .filter(Deal::workspace_id.eq(workspace_id) & Deal::is_open())
        .filter(match company_id {
            Some(company_id) => Deal::contact_id.eq(contact.id) | Deal::company_id.eq(company_id),
            None => Deal::contact_id.eq(contact.id),
        })
        .order_by(Deal::updated_at.desc())
        .order_by(Deal::id.desc())
        .first()
        .await?;
    Ok(Link {
        contact_id: Some(contact.id),
        company_id,
        deal_id: deal.map(|deal| deal.id),
        partner_id: contact.partner_id,
    })
}

async fn contacts_by_email(workspace_id: Uuid, emails: &[String]) -> laravel::Result<Vec<Contact>> {
    if emails.is_empty() {
        return Ok(Vec::new());
    }
    Contact::query()
        .filter(Contact::workspace_id.eq(workspace_id) & Contact::is_live())
        .filter(db::raw!("lower(email) in ({...emails})"))
        .order_by(Contact::created_at)
        .order_by(Contact::id)
        .get()
        .await
}

#[derive(Clone, Debug)]
pub struct Draft {
    pub workspace_id: Uuid,
    pub channel: Channel,
    pub direction: &'static str,
    pub provider: String,
    pub external_id: Option<String>,
    pub thread_key: Option<String>,
    pub from_address: Option<String>,
    pub from_name: Option<String>,
    pub to_addresses: Option<String>,
    pub cc_addresses: Option<String>,
    pub subject: Option<String>,
    pub body_text: Option<String>,
    pub snippet: Option<String>,
    pub status: MessageStatus,
    pub sent_at: Timestamp,
    pub link: Link,
    pub mailbox_connection_id: Option<Uuid>,
    pub user_id: Option<Uuid>,
    pub tracking_token: Option<String>,
}

impl Draft {
    pub fn new(workspace_id: Uuid, channel: Channel, direction: &'static str, provider: &str) -> Self {
        Draft {
            workspace_id,
            channel,
            direction,
            provider: provider.to_owned(),
            external_id: None,
            thread_key: None,
            from_address: None,
            from_name: None,
            to_addresses: None,
            cc_addresses: None,
            subject: None,
            body_text: None,
            snippet: None,
            status: MessageStatus::Queued,
            sent_at: laravel::now().timestamp(),
            link: Link::default(),
            mailbox_connection_id: None,
            user_id: None,
            tracking_token: None,
        }
    }
}

async fn store(draft: &Draft) -> laravel::Result<Message> {
    create!(Message {
        workspace_id: draft.workspace_id,
        channel: draft.channel,
        direction: draft.direction,
        provider: draft.provider.as_str(),
        external_id: draft.external_id.clone(),
        thread_key: draft.thread_key.clone(),
        from_address: draft.from_address.clone(),
        from_name: draft.from_name.clone(),
        to_addresses: draft.to_addresses.clone(),
        cc_addresses: draft.cc_addresses.clone(),
        subject: draft.subject.clone(),
        body_text: draft.body_text.clone(),
        snippet: draft.snippet.clone(),
        status: draft.status,
        sent_at: draft.sent_at,
        contact_id: draft.link.contact_id,
        company_id: draft.link.company_id,
        deal_id: draft.link.deal_id,
        partner_id: draft.link.partner_id,
        mailbox_connection_id: draft.mailbox_connection_id,
        user_id: draft.user_id,
        tracking_token: draft.tracking_token.clone(),
    })
    .await
}

pub async fn record_outbound(draft: &Draft) -> laravel::Result<Message> {
    let message = store(draft).await?;
    events::record(message.workspace_id, Entity::Message, message.id, "sent", Vec::new()).await?;
    Ok(message)
}

pub async fn settle_outbound(message: &mut Message, delivery: Result<Option<String>, String>) -> laravel::Result<()> {
    let mut current = Message::query()
        .filter(Message::workspace_id.eq(message.workspace_id) & Message::id.eq(message.id))
        .filter(Message::is_live())
        .lock_for_update()
        .first_or_fail()
        .await?;
    match delivery {
        Ok(external_id) => {
            let status = if current.status == MessageStatus::Queued {
                MessageStatus::Sent
            } else {
                current.status
            };
            let external_id = external_id.or(current.external_id.clone());
            update!(current { status, external_id }).await?;
        }
        Err(error) if current.status == MessageStatus::Queued => {
            update!(current {
                status: MessageStatus::Failed,
                error: Some(clip_text(&error, 1024))
            })
            .await?;
        }
        Err(_) => {}
    }
    *message = current;
    Ok(())
}

async fn insert_message(draft: &Draft) -> laravel::Result<Option<Message>> {
    if let Some(external_id) = &draft.external_id {
        let exists = Message::query()
            .filter(Message::workspace_id.eq(draft.workspace_id) & Message::provider.eq(&draft.provider))
            .filter(Message::external_id.eq(external_id))
            .exists()
            .await?;
        if exists {
            return Ok(None);
        }
    }

    let message = store(draft).await?;
    let kind = if message.direction == "outbound" {
        "sent"
    } else {
        if let Some(contact_id) = message.contact_id {
            stop_sequences_on_reply(message.workspace_id, contact_id).await?;
        }
        "received"
    };
    events::record(message.workspace_id, Entity::Message, message.id, kind, Vec::new()).await?;
    Ok(Some(message))
}

async fn stop_sequences_on_reply(workspace_id: Uuid, contact_id: Uuid) -> laravel::Result<()> {
    let now = laravel::now().timestamp();
    db::query!(
        "UPDATE sequence_enrollments e SET status = 'stopped', next_run_at = NULL,
            stopped_reason = CASE WHEN e.next_run_at IS NULL THEN 'They replied while a step was held.' ELSE 'They replied.' END,
            updated_at = {now}
         FROM sequences s
         WHERE e.workspace_id = {workspace_id} AND e.contact_id = {contact_id} AND e.status = 'active'
           AND s.workspace_id = e.workspace_id AND s.id = e.sequence_id AND s.stop_on_reply"
    )
    .update()
    .await?;
    Ok(())
}

fn optional(text: &str) -> Option<String> {
    (!text.trim().is_empty()).then(|| text.to_owned())
}

fn join_addresses(addresses: &[Address]) -> String {
    addresses
        .iter()
        .map(|address| address.email.as_str())
        .collect::<Vec<_>>()
        .join(", ")
}

pub async fn record_email(connection: &MailboxConnection, message: &MailMessage) -> laravel::Result<bool> {
    let own = connection.email.to_lowercase();
    let outbound = message.from.email.eq_ignore_ascii_case(&own);
    if outbound && let Some(id) = message.crm_message_id {
        let matching = Message::query()
            .filter(Message::workspace_id.eq(connection.workspace_id) & Message::id.eq(id))
            .filter(Message::mailbox_connection_id.eq(connection.id) & Message::direction.eq("outbound"))
            .filter(Message::provider.eq(&connection.provider) & Message::is_live())
            .lock_for_update()
            .first()
            .await?;
        if let Some(mut existing) = matching
            && (existing.external_id.is_none() || existing.external_id.as_deref() == Some(&message.external_id))
        {
            update!(existing {
                external_id: optional(&message.external_id),
                thread_key: optional(&message.thread_key),
                status: MessageStatus::Sent,
                error: Option::<String>::None,
            })
            .await?;
            return Ok(true);
        }
    }
    let others: Vec<String> = message
        .participants()
        .into_iter()
        .filter(|participant| !participant.is_empty() && *participant != own)
        .collect();

    let contacts = contacts_by_email(connection.workspace_id, &others).await?;
    let Some(mut chosen) = contacts.first() else {
        return Ok(false);
    };
    if !outbound
        && let Some(sender) = contacts.iter().rev().find(|contact| {
            contact
                .email
                .as_deref()
                .is_some_and(|email| email.eq_ignore_ascii_case(&message.from.email))
        })
    {
        chosen = sender;
    }
    let link = link_contact(connection.workspace_id, chosen).await?;

    let snippet = if message.snippet.is_empty() {
        message.body.split_whitespace().collect::<Vec<_>>().join(" ")
    } else {
        message.snippet.clone()
    };
    let draft = Draft {
        external_id: optional(&message.external_id),
        thread_key: optional(&message.thread_key),
        from_address: optional(&message.from.email),
        from_name: optional(&message.from.name),
        to_addresses: optional(&join_addresses(&message.to)),
        cc_addresses: optional(&join_addresses(&message.cc)),
        subject: optional(&clip_text(&message.subject, 1024)),
        body_text: optional(&clip_text(&message.body, 200_000)),
        snippet: optional(&clip_text(&snippet, 512)),
        status: if outbound {
            MessageStatus::Sent
        } else {
            MessageStatus::Received
        },
        sent_at: message.sent_at,
        link,
        mailbox_connection_id: Some(connection.id),
        user_id: outbound.then_some(connection.user_id),
        ..Draft::new(
            connection.workspace_id,
            Channel::Email,
            if outbound { "outbound" } else { "inbound" },
            &connection.provider,
        )
    };

    let inserted = events::as_actor(None, Source::Sync, async || insert_message(&draft).await).await?;
    Ok(inserted.is_some())
}

pub async fn record_meeting(connection: &MailboxConnection, event: &Event) -> laravel::Result<bool> {
    events::as_actor(None, Source::Sync, async || {
        let source = format!("{}_calendar", connection.provider);
        let existing = Activity::query()
            .filter(Activity::workspace_id.eq(connection.workspace_id) & Activity::source.eq(&source))
            .filter(Activity::external_id.eq(&event.external_id))
            .first()
            .await?;

        if existing
            .as_ref()
            .and_then(|activity| activity.calendar_mailbox_id)
            .is_some_and(|id| id != connection.id)
        {
            return Ok(false);
        }

        if existing
            .as_ref()
            .is_some_and(|activity| event.updated_at.is_some_and(|updated| updated < activity.updated_at))
        {
            return Ok(false);
        }

        if event.cancelled {
            return match existing {
                Some(mut existing) if existing.deleted_at.is_none() => {
                    update!(existing {
                        deleted_at: Some(laravel::now())
                    })
                    .await?;
                    Ok(true)
                }
                _ => Ok(false),
            };
        }

        let own = connection.email.to_lowercase();
        let attendees: Vec<String> = event
            .attendees
            .iter()
            .filter(|email| !email.is_empty() && email.to_lowercase() != own)
            .map(|email| email.to_lowercase())
            .collect();
        let contacts = contacts_by_email(connection.workspace_id, &attendees).await?;
        let Some(contact) = contacts.first() else {
            return Ok(false);
        };
        let link = link_contact(connection.workspace_id, contact).await?;

        let now = laravel::now().timestamp();
        let completed_at = event.end.filter(|end| *end < now);
        let ends_at = event.end.filter(|end| *end > event.start);
        let subject = match clip_text(event.subject.trim(), 256) {
            subject if subject.is_empty() => "Meeting".to_owned(),
            subject => subject,
        };
        let body = optional(&clip_text(&event.description, 10_000));

        if let Some(mut existing) = existing {
            let body = if event.external_id == crate::mailboxes::calendar_event_id(existing.id) {
                existing.body.clone()
            } else {
                body
            };
            update!(existing {
                subject: subject,
                body: body,
                due_at: Some(event.start),
                ends_at: ends_at,
                completed_at: completed_at,
                calendar_mailbox_id: existing
                    .calendar_mailbox_id
                    .or(event.organizer.then_some(connection.id)),
                deleted_at: Option::<Timestamp>::None,
            })
            .await?;
            return Ok(true);
        }

        create!(Activity {
            workspace_id: connection.workspace_id,
            kind: ActivityKind::Meeting,
            subject: subject,
            body: body,
            due_at: Some(event.start),
            ends_at: ends_at,
            completed_at: completed_at,
            assignee_id: Some(connection.user_id),
            creator_id: connection.user_id,
            deal_id: link.deal_id,
            company_id: link.company_id,
            contact_id: link.contact_id,
            source: Some(source),
            calendar_mailbox_id: event.organizer.then_some(connection.id),
            external_id: Some(event.external_id.clone()),
        })
        .await?;
        Ok(true)
    })
    .await
}

#[derive(Clone, Debug)]
pub struct Inbound {
    pub channel: Channel,
    pub from: String,
    pub from_name: String,
    pub text: String,
    pub external_id: String,
    pub thread_key: String,
    pub sent_at: Timestamp,
}

pub async fn record_inbound(workspace_id: Uuid, inbound: &Inbound) -> laravel::Result<Option<Message>> {
    events::as_actor(None, Source::Sync, async || {
        let event_lock = format!("reach:message:{workspace_id}:{}", inbound.external_id);
        db::query!("SELECT pg_advisory_xact_lock(hashtextextended({event_lock}, 0))")
            .statement()
            .await?;
        let already_received = Message::query()
            .filter(Message::workspace_id.eq(workspace_id) & Message::provider.eq("reach"))
            .filter(Message::external_id.eq(&inbound.external_id))
            .exists()
            .await?;
        if already_received {
            return Ok(None);
        }

        let key = phone_key(&inbound.from);
        let contact_lock = format!("reach:phone:{workspace_id}:{key}");
        db::query!("SELECT pg_advisory_xact_lock(hashtextextended({contact_lock}, 0))")
            .statement()
            .await?;
        let found = Contact::query()
            .filter(Contact::workspace_id.eq(workspace_id) & Contact::is_live())
            .filter(db::raw!(
                "right(regexp_replace(coalesce(phone, ''), '\\D', '', 'g'), 9) = {key}"
            ))
            .order_by(Contact::created_at)
            .first()
            .await?;
        let contact = match found {
            Some(contact) => contact,
            None => {
                let name = match inbound.from_name.trim() {
                    "" => inbound.from.as_str(),
                    name => name,
                };
                create!(Contact {
                    workspace_id,
                    first_name: clip_text(name, 128),
                    phone: Some(clip_text(&inbound.from, 16)),
                })
                .await?
            }
        };
        let link = link_contact(workspace_id, &contact).await?;

        let draft = Draft {
            external_id: optional(&inbound.external_id),
            thread_key: optional(&inbound.thread_key),
            from_address: optional(&inbound.from),
            from_name: optional(&inbound.from_name),
            body_text: optional(&clip_text(&inbound.text, 200_000)),
            snippet: optional(&clip_text(&inbound.text, 512)),
            status: MessageStatus::Received,
            sent_at: inbound.sent_at,
            link,
            ..Draft::new(workspace_id, inbound.channel, "inbound", "reach")
        };
        let Some(message) = insert_message(&draft).await? else {
            return Ok(None);
        };
        privacy::consent_from_reply(workspace_id, contact.id, inbound.channel, &inbound.text).await?;
        Ok(Some(message))
    })
    .await
}

fn status_rank(status: MessageStatus) -> u8 {
    match status {
        MessageStatus::Queued | MessageStatus::Received => 0,
        MessageStatus::Sent => 1,
        MessageStatus::Failed => 2,
        MessageStatus::Delivered => 3,
        MessageStatus::Read => 4,
    }
}

pub async fn update_delivery(
    workspace_id: Uuid,
    reference: &str,
    status: MessageStatus,
    failure: Option<String>,
) -> laravel::Result<()> {
    let external = Message::external_id.eq(reference);
    let query = Message::query()
        .filter(Message::workspace_id.eq(workspace_id) & Message::is_live())
        .filter(Message::provider.eq("reach") & Message::direction.eq("outbound"))
        .filter(match reference.parse::<Uuid>() {
            Ok(id) => Message::id.eq(id) | external,
            Err(_) => external,
        });
    let Some(mut message) = query.lock_for_update().first().await? else {
        return Ok(());
    };
    if status_rank(status) <= status_rank(message.status) {
        return Ok(());
    }
    update!(message {
        status: status,
        error: failure.map(|failure| clip_text(&failure, 1024)),
    })
    .await
}

pub struct BookingOutcome {
    pub activity: Activity,
    pub kind: &'static str,
}

fn append_line(text: Option<&str>, line: &str) -> String {
    match text.filter(|text| !text.trim().is_empty()) {
        Some(text) => format!("{text}\n\n{line}"),
        None => line.to_owned(),
    }
}

async fn booked(workspace_id: Uuid, uid: &str) -> laravel::Result<Option<Activity>> {
    if uid.is_empty() {
        return Ok(None);
    }
    Activity::query()
        .filter(Activity::workspace_id.eq(workspace_id) & Activity::source.eq(calcom::SOURCE))
        .filter(db::raw!(
            "(external_id = {uid} OR id = (SELECT activity_id FROM booking_activity_references
            WHERE workspace_id = {workspace_id} AND booking_uid = {uid}))"
        ))
        .first()
        .await
}

pub async fn record_booking(
    connection: &BookingConnection,
    event: &BookingEvent,
) -> laravel::Result<Option<BookingOutcome>> {
    events::as_actor(None, Source::Sync, async || {
        let booking = &event.payload;
        if booking.uid.is_empty() || booking.uid.len() > 512 {
            return Ok(None);
        }
        let workspace_id = connection.workspace_id;
        let lock = format!("calcom:reconcile:{workspace_id}");
        db::query!("SELECT pg_advisory_xact_lock(hashtextextended({lock}, 0))")
            .statement()
            .await?;
        let mut existing = booked(workspace_id, &booking.uid).await?;
        if existing
            .as_ref()
            .is_some_and(|activity| activity.external_id.as_deref() != Some(&booking.uid))
        {
            return Ok(None);
        }
        if existing.is_none() && event.trigger == "BOOKING_RESCHEDULED" {
            existing = booked(workspace_id, &booking.reschedule_uid).await?;
            if existing
                .as_ref()
                .is_some_and(|activity| activity.external_id.as_deref() != Some(&booking.reschedule_uid))
            {
                return Ok(None);
            }
        }

        match event.trigger.as_str() {
            "BOOKING_CANCELLED" | "BOOKING_REJECTED" => {
                let Some(mut existing) = existing.filter(|existing| existing.deleted_at.is_none()) else {
                    return Ok(None);
                };
                let note = match booking.cancellation_reason.as_str() {
                    "" => "Canceled in Cal.com.".to_owned(),
                    reason => format!("Canceled in Cal.com: {reason}"),
                };
                let body = clip_text(&append_line(existing.body.as_deref(), &note), 10_000);
                update!(existing {
                    body: Some(body),
                    deleted_at: Some(laravel::now()),
                })
                .await?;
                return Ok(Some(BookingOutcome {
                    activity: existing,
                    kind: "cancelled",
                }));
            }
            "BOOKING_NO_SHOW_UPDATED" => {
                if let Some(mut existing) = existing {
                    let note = "Marked as a no-show in Cal.com.";
                    if !existing
                        .body
                        .as_deref()
                        .is_some_and(|body| body.lines().any(|line| line == note))
                    {
                        let body = append_line(existing.body.as_deref(), note);
                        update!(existing { body: Some(body) }).await?;
                    }
                }
                return Ok(None);
            }
            "BOOKING_CREATED" | "BOOKING_RESCHEDULED" => {}
            _ => return Ok(None),
        }

        if event.trigger == "BOOKING_CREATED" && existing.is_some() {
            return Ok(None);
        }
        let Some(guest) = booking.guest().filter(|guest| guest.email.len() <= 256) else {
            return Ok(None);
        };
        let (Some(start), Some(end)) = (booking.start_time, booking.end_time) else {
            return Ok(None);
        };
        let contact = booking_contact(connection, guest).await?;
        let link = link_contact(workspace_id, &contact).await?;

        let completed_at = (end < laravel::now().timestamp()).then_some(end);
        let ends_at = (end > start).then_some(end);
        let subject = match clip_text(booking.title.trim(), 256) {
            subject if subject.is_empty() => "Booked meeting".to_owned(),
            subject => subject,
        };
        let mut lines: Vec<String> = [&booking.description, &booking.additional_notes]
            .into_iter()
            .map(|line| line.trim())
            .filter(|line| !line.is_empty())
            .map(str::to_owned)
            .collect();
        let place = [&booking.metadata.video_call_url, &booking.location]
            .into_iter()
            .map(|place| place.trim())
            .find(|place| !place.is_empty());
        if let Some(place) = place {
            lines.push(format!("Where: {place}"));
        }
        let body = optional(&clip_text(&lines.join("\n\n"), 10_000));

        if let Some(mut existing) = existing {
            if existing.external_id.as_deref() == Some(&booking.uid)
                && existing.due_at == Some(start)
                && existing.ends_at == ends_at
            {
                return Ok(None);
            }
            if let Some(old_uid) = existing
                .external_id
                .as_deref()
                .filter(|old_uid| *old_uid != booking.uid)
            {
                let activity_id = existing.id;
                db::query!(
                    "INSERT INTO booking_activity_references (workspace_id, booking_uid, activity_id)
                    VALUES ({workspace_id}, {old_uid}, {activity_id}) ON CONFLICT DO NOTHING"
                )
                .statement()
                .await?;
            }
            update!(existing {
                subject: subject,
                body: body,
                due_at: Some(start),
                ends_at: ends_at,
                completed_at: completed_at,
                external_id: Some(booking.uid.clone()),
                deleted_at: Option::<Timestamp>::None,
            })
            .await?;
            return Ok(Some(BookingOutcome {
                activity: existing,
                kind: "rescheduled",
            }));
        }

        let activity = create!(Activity {
            workspace_id,
            kind: ActivityKind::Meeting,
            subject: subject,
            body: body,
            due_at: Some(start),
            ends_at: ends_at,
            completed_at: completed_at,
            assignee_id: Some(connection.user_id),
            creator_id: connection.user_id,
            deal_id: link.deal_id,
            company_id: link.company_id,
            contact_id: link.contact_id,
            partner_id: link.partner_id,
            source: Some(calcom::SOURCE.to_owned()),
            external_id: Some(booking.uid.clone()),
        })
        .await?;
        Ok(Some(BookingOutcome {
            activity,
            kind: "booked",
        }))
    })
    .await
}

async fn booking_contact(connection: &BookingConnection, guest: &Person) -> laravel::Result<Contact> {
    let email = guest.email.trim().to_lowercase();
    if let Some(found) = contacts_by_email(connection.workspace_id, std::slice::from_ref(&email))
        .await?
        .into_iter()
        .next()
    {
        return Ok(found);
    }

    let name = guest.name.trim();
    let (first, last) = name.split_once(' ').unwrap_or((name, ""));
    let first = if first.is_empty() {
        email.split('@').next().unwrap_or_default()
    } else {
        first
    };
    let last = clip_text(last.trim(), 128);
    create!(Contact {
        workspace_id: connection.workspace_id,
        first_name: clip_text(first, 128),
        last_name: (!last.is_empty()).then_some(last),
        email: Some(email.clone()),
        owner_id: Some(connection.user_id),
    })
    .await
}
