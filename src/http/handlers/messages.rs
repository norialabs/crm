use laravel::db;
use laravel::inertia::{self, Page, props};
use laravel::prelude::*;
use serde::Serialize;

use crate::http::handlers::lookups::{self, Sorting};
use crate::models::{Channel, MailboxConnection, Message};
use crate::tenancy::Tenant;

#[laravel::query]
#[derive(Serialize)]
pub struct InboxFilters {
    channel: Option<String>,
    direction: Option<String>,
    #[validate(max_length(128))]
    q: Option<String>,
    #[default = 1]
    #[validate(min_value(1))]
    page: u32,
    sort: Option<String>,
    dir: Option<String>,
    per_page: Option<u64>,
}

const INBOX_SORTING: Sorting = Sorting {
    table: "messages",
    columns: &[("sent", "messages.sent_at")],
    fallback: "sent",
    desc: true,
};

pub async fn inbox(tenant: Tenant, Query(mut filters): Query<InboxFilters>) -> laravel::Result<Page> {
    let channel = Channel::ALL
        .into_iter()
        .find(|channel| Some(channel.as_str()) == filters.channel.as_deref());
    filters.channel = channel.map(|channel| channel.as_str().to_owned());
    filters.direction = filters
        .direction
        .filter(|direction| matches!(direction.as_str(), "inbound" | "outbound"));

    let page = tenant
        .scope(async || {
            let query = Message::query()
                .with((Message::contact, Message::deal, Message::user))
                .filter(Message::workspace_id.eq(tenant.workspace_id) & Message::is_live())
                .filter((!tenant.partners).then(Message::is_not_partner_only))
                .filter(channel.map(|channel| Message::channel.eq(channel)))
                .filter(filters.direction.as_deref().map(|direction| Message::direction.eq(direction)))
                .filter(db::all(lookups::matching_every_word(
                    filters.q.as_deref(),
                    &[
                        "messages.subject",
                        "messages.snippet",
                        "messages.from_name",
                        "messages.from_address",
                        "messages.to_addresses",
                        "(SELECT c.first_name || ' ' || coalesce(c.last_name, '') FROM contacts c WHERE c.workspace_id = messages.workspace_id AND c.id = messages.contact_id)",
                    ],
                )));
            let messages = INBOX_SORTING
                .apply(query, filters.sort.as_deref(), filters.dir.as_deref())
                .paginate(lookups::page_size(filters.per_page))
                .await?
                .appends(&filters)
                .map(|mut message| {
                    if !tenant.partners {
                        message.partner_id = None;
                        if let Some(deal) = message.deal.as_mut() {
                            deal.partner_id = None;
                        }
                        if let Some(contact) = message.contact.as_mut() {
                            contact.partner_id = None;
                        }
                    }
                    message
                });
            let mailboxes = MailboxConnection::query()
                .filter(MailboxConnection::workspace_id.eq(tenant.workspace_id))
                .filter(MailboxConnection::user_id.eq(tenant.user_id) & MailboxConnection::is_live())
                .order_by(MailboxConnection::created_at)
                .get()
                .await?;
            Ok(props! {
                messages,
                filters,
                mailboxes,
                mailbox_enabled => crate::mailboxes::configured(crate::mailboxes::GOOGLE),
            })
        })
        .await?;

    Ok(inertia::render("messages/Inbox", page))
}

pub mod connections {
    use laravel::auth::Authenticated;
    use laravel::model::{create, update};
    use laravel::queue;
    use laravel::str::{self, Uuid};
    use laravel::time::Timestamp;
    use serde::Deserialize;

    use super::*;
    use crate::mailboxes::{self, SyncMailbox};
    use crate::models::{Membership, User, Workspace};
    use crate::tenancy;

    const MAILBOX_STATE: &str = "mailbox_oauth";
    const CALLBACK: &str = "/mailboxes/callback";

    #[derive(Serialize, Deserialize)]
    struct Authorization {
        state: String,
        verifier: String,
        workspace_id: Uuid,
        user_id: Uuid,
        expires_at: Timestamp,
    }

    #[derive(Deserialize)]
    pub struct Provider {
        provider: String,
    }

    #[derive(Deserialize)]
    pub struct ConnectionParams {
        mailbox: Uuid,
    }

    #[laravel::query]
    pub struct Callback {
        state: Option<String>,
        code: Option<String>,
    }

    pub async fn connect(
        tenant: Tenant,
        session: Session,
        Params(Provider { provider }): Params<Provider>,
    ) -> laravel::Result<Response> {
        if provider != mailboxes::GOOGLE {
            laravel::abort!(404);
        }
        let authorization = Authorization {
            state: str::random(64),
            verifier: str::random(64),
            workspace_id: tenant.workspace_id,
            user_id: tenant.user_id,
            expires_at: laravel::now().plus(10.minutes()).timestamp(),
        };
        let url = match mailboxes::authorization_url(
            &provider,
            &laravel::url::to(CALLBACK),
            &authorization.state,
            &authorization.verifier,
        ) {
            Ok(url) => url,
            Err(mailboxes::MailboxError::NotConfigured) => {
                inertia::flash("toast", "Mailbox connections aren't set up on this server yet.")?;
                return Ok(Redirect::to("/account").into_response());
            }
            Err(error) => return Err(error.into()),
        };
        session.put(MAILBOX_STATE, &authorization);
        Ok(inertia::location(url).into_response())
    }

    pub async fn callback(
        Authenticated(user): Authenticated<User>,
        session: Session,
        Query(query): Query<Callback>,
    ) -> laravel::Result<Redirect> {
        let Some(saved) = session.pull::<Authorization>(MAILBOX_STATE) else {
            return Ok(Redirect::to("/workspaces"));
        };
        if saved.user_id != user.id
            || saved.expires_at <= laravel::now().timestamp()
            || query.state.as_deref() != Some(&saved.state)
        {
            return Ok(Redirect::to("/workspaces"));
        }
        let Some(code) = query.code.filter(|code| !code.is_empty()) else {
            inertia::flash("toast", "The mailbox wasn't connected.")?;
            return Ok(Redirect::to("/account"));
        };
        let workspace_id = saved.workspace_id;
        let workspace = Workspace::find_or_fail(workspace_id).await?;
        if !workspace.is_available() {
            laravel::abort!(404);
        }
        let membership = || {
            Membership::query()
                .filter(Membership::workspace_id.eq(workspace_id) & Membership::user_id.eq(user.id))
                .filter(Membership::is_live())
        };
        tenancy::run(workspace_id, async || membership().first_or_fail().await).await?;

        let provider = mailboxes::GOOGLE;
        let (tokens, email) =
            match mailboxes::exchange(provider, &laravel::url::to(CALLBACK), &code, &saved.verifier).await {
                Ok((tokens, email)) if !email.is_empty() && email.len() <= 256 => (tokens, email),
                _ => {
                    inertia::flash("toast", "The mailbox provider refused the connection.")?;
                    return Ok(Redirect::to("/account"));
                }
            };
        let connection = tenancy::run(workspace_id, async || {
            membership().lock_for_update().first_or_fail().await?;
            let existing = MailboxConnection::query()
                .filter(MailboxConnection::workspace_id.eq(workspace_id) & MailboxConnection::user_id.eq(user.id))
                .filter(MailboxConnection::provider.eq(provider))
                .filter(db::Expr::from(db::raw!("lower(email)")).eq(&email))
                .order_by(db::Expr::from(db::raw!("deleted_at IS NOT NULL")))
                .order_by(MailboxConnection::updated_at.desc())
                .lock_for_update()
                .first()
                .await?;
            if let Some(mut connection) = existing {
                let refresh_token = tokens
                    .refresh_token
                    .or_else(|| connection.refresh_token.as_ref().map(|token| token.to_string()));
                update!(connection {
                    access_token: tokens.access_token.as_str(),
                    refresh_token,
                    expires_at: tokens.expires_at,
                    status: "active",
                    last_error: Option::<String>::None,
                    deleted_at: Option::<Timestamp>::None,
                })
                .await?;
                return Ok(connection);
            }
            create!(MailboxConnection {
                workspace_id,
                user_id: user.id,
                provider,
                email: &email,
                access_token: tokens.access_token.as_str(),
                refresh_token: tokens.refresh_token,
                expires_at: tokens.expires_at,
            })
            .await
        })
        .await?;
        dispatch(workspace_id, connection.id).await?;
        inertia::flash(
            "toast",
            format!("{email} connected. Recent mail and meetings will sync shortly."),
        )?;
        Ok(Redirect::to("/account"))
    }

    pub async fn index(tenant: &Tenant) -> laravel::Result<Vec<MailboxConnection>> {
        tenant
            .scope(async || {
                owned(tenant.workspace_id, tenant.user_id)
                    .order_by(MailboxConnection::created_at)
                    .get()
                    .await
            })
            .await
    }

    pub async fn sync(tenant: Tenant, Params(params): Params<ConnectionParams>) -> laravel::Result<Redirect> {
        let connection = tenant
            .scope(async || own_by_id(&tenant, params.mailbox).first_or_fail().await)
            .await?;
        dispatch(tenant.workspace_id, connection.id).await?;
        inertia::flash("toast", format!("Syncing {}.", connection.email))?;
        Ok(Redirect::to("/account"))
    }

    pub async fn disconnect(tenant: Tenant, Params(params): Params<ConnectionParams>) -> laravel::Result<Redirect> {
        let email = tenant
            .scope(async || {
                let mut connection = own_by_id(&tenant, params.mailbox)
                    .lock_for_update()
                    .first_or_fail()
                    .await?;
                update!(connection {
                    deleted_at: laravel::now().timestamp(),
                    access_token: "",
                    refresh_token: Option::<String>::None,
                    expires_at: Option::<Timestamp>::None,
                })
                .await?;
                Ok(connection.email)
            })
            .await?;
        inertia::flash("toast", format!("{email} disconnected. Synced messages were kept."))?;
        Ok(Redirect::to("/account"))
    }

    pub(super) fn owned(workspace_id: Uuid, user_id: Uuid) -> db::Builder<MailboxConnection> {
        MailboxConnection::query()
            .filter(MailboxConnection::workspace_id.eq(workspace_id))
            .filter(MailboxConnection::user_id.eq(user_id) & MailboxConnection::is_live())
    }

    fn own_by_id(tenant: &Tenant, id: Uuid) -> db::Builder<MailboxConnection> {
        owned(tenant.workspace_id, tenant.user_id).filter(MailboxConnection::id.eq(id))
    }

    async fn dispatch(workspace_id: Uuid, connection_id: Uuid) -> laravel::Result<()> {
        queue::dispatch(SyncMailbox {
            workspace_id,
            connection_id,
        })
        .await?;
        Ok(())
    }
}

pub mod reach_events {
    use laravel::axum::body::Bytes;
    use laravel::axum::http::HeaderMap;
    use laravel::model::update;
    use laravel::str::Uuid;
    use laravel::time::Timestamp;
    use serde::Deserialize;

    use super::*;
    use crate::actions::messages::{self, Inbound};
    use crate::models::{MessageStatus, Workspace};
    use crate::{reach, tenancy};

    #[laravel::input]
    #[validate(authenticated)]
    pub struct Settings {
        #[validate(max_length(256))]
        reach_signing_secret: Option<String>,
    }

    #[derive(Deserialize)]
    pub struct HookParams {
        workspace: Uuid,
    }

    #[derive(Deserialize)]
    struct Event {
        #[serde(rename = "type")]
        kind: String,
        data: Option<Details>,
    }

    #[derive(Deserialize)]
    struct Details {
        id: Option<String>,
        channel: Option<String>,
        #[serde(rename = "from")]
        sender: Option<String>,
        from_name: Option<String>,
        text: Option<String>,
        reference: Option<String>,
        conversation_id: Option<String>,
        error_message: Option<String>,
        created_at: Option<Timestamp>,
    }

    pub async fn update_settings(tenant: Tenant, Valid(settings): Valid<Settings>) -> laravel::Result<Redirect> {
        tenant.require_manager()?;
        let secret = settings
            .reach_signing_secret
            .as_deref()
            .map(str::trim)
            .filter(|secret| !secret.is_empty());
        tenant
            .scope(async || {
                if !tenant.lock_actor().await?.role.can_manage_workspace() {
                    laravel::abort!(403);
                }
                let mut workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
                update!(workspace {
                    reach_signing_secret: secret
                })
                .await
            })
            .await?;
        inertia::flash("toast", "Messaging saved.")?;
        Ok(Redirect::to("/settings/workspace"))
    }

    pub async fn receive(
        Params(params): Params<HookParams>,
        headers: HeaderMap,
        body: Bytes,
    ) -> laravel::Result<StatusCode> {
        let workspace = Workspace::find_or_fail(params.workspace).await?;
        let Some(secret) = workspace
            .reach_signing_secret
            .as_ref()
            .filter(|_| workspace.is_available())
        else {
            laravel::abort!(404);
        };
        let now = laravel::now().timestamp();
        let signature = headers
            .get("reach-signature")
            .and_then(|value| value.to_str().ok())
            .unwrap_or_default();
        if !reach::valid_signature(secret, signature, &body, now.as_second()) {
            laravel::abort!(401);
        }

        let event: Event = serde_json::from_slice(&body).map_err(|_| laravel::abort(400))?;
        let Some(details) = event.data else {
            return Ok(StatusCode::NO_CONTENT);
        };
        match event.kind.as_str() {
            "message.received" => {
                let channel = match details.channel.as_deref() {
                    Some("sms") => Channel::Sms,
                    Some("whatsapp") => Channel::Whatsapp,
                    _ => return Ok(StatusCode::NO_CONTENT),
                };
                let external_id = details
                    .id
                    .filter(|id| !id.trim().is_empty() && id.len() <= 512)
                    .ok_or_else(|| laravel::abort(400))?;
                let from = details
                    .sender
                    .filter(|from| from.len() <= 256 && messages::phone_key(from).len() >= 7)
                    .ok_or_else(|| laravel::abort(400))?;
                let inbound = Inbound {
                    channel,
                    from,
                    external_id,
                    from_name: details.from_name.unwrap_or_default().chars().take(256).collect(),
                    text: details.text.unwrap_or_default(),
                    thread_key: details.conversation_id.filter(|id| id.len() <= 512).unwrap_or_default(),
                    sent_at: details.created_at.unwrap_or(now),
                };
                tenancy::run(workspace.id, async || {
                    messages::record_inbound(workspace.id, &inbound).await
                })
                .await?;
            }
            event => {
                let status = match event {
                    "message.sent" => MessageStatus::Sent,
                    "message.delivered" => MessageStatus::Delivered,
                    "message.read" => MessageStatus::Read,
                    "message.failed" => MessageStatus::Failed,
                    _ => return Ok(StatusCode::NO_CONTENT),
                };
                if let Some(reference) = details
                    .reference
                    .filter(|reference| !reference.trim().is_empty())
                    .or(details.id)
                {
                    tenancy::run(workspace.id, async || {
                        messages::update_delivery(workspace.id, &reference, status, details.error_message).await
                    })
                    .await?;
                }
            }
        }
        Ok(StatusCode::NO_CONTENT)
    }
}

pub mod outbound {
    use laravel::auth::Authenticated;
    use laravel::mail;
    use laravel::str::Uuid;
    use laravel::validation::invalid;
    use regex::Regex;
    use serde::Deserialize;
    use std::collections::HashMap;
    use std::sync::LazyLock;

    use super::*;
    use crate::actions::leads::clip_text;
    use crate::actions::messages::{self, Draft, Link};
    use crate::actions::privacy;
    use crate::http::handlers::{accounts, activities, deals, message_tracking};
    use crate::mail::CrmMessageEmail;
    use crate::models::{Deal, Entity, MessageStatus, Partner, PipelineStage, User};
    use crate::{mailboxes, reach};

    #[derive(Deserialize)]
    pub struct RecordParams {
        entity: String,
        record: Uuid,
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct Outgoing {
        pub(crate) channel: Channel,
        #[validate(max_length(256))]
        pub(crate) to: Option<String>,
        #[validate(max_length(998))]
        pub(crate) subject: Option<String>,
        #[validate(required, max_length(50000))]
        pub(crate) body: String,
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct PhoneMessage {
        pub channel: Channel,
        #[validate(max_length(256))]
        pub to: Option<String>,
        #[validate(required, max_length(50000))]
        pub body: String,
        pub task_id: Option<Uuid>,
        pub stage_id: Option<Uuid>,
    }

    #[derive(Default)]
    struct Target {
        link: Link,
        email: Option<String>,
        phone: Option<String>,
        fields: HashMap<&'static str, String>,
    }

    #[allow(clippy::too_many_arguments)]
    pub async fn send(
        tenant: &Tenant,
        sender: &User,
        entity: Entity,
        record_id: Uuid,
        channel: Channel,
        to: Option<&str>,
        subject: Option<&str>,
        body: &str,
    ) -> laravel::Result<Message> {
        let form = Outgoing {
            channel,
            to: to.map(str::to_owned),
            subject: subject.map(str::to_owned),
            body: body.to_owned(),
        };
        let message = tenant
            .scope(async || prepare(tenant, sender, entity, record_id, &form, false, None).await)
            .await?;
        send_prepared(tenant, sender, message).await
    }

    pub async fn store(
        tenant: Tenant,
        Authenticated(sender): Authenticated<User>,
        Params(params): Params<RecordParams>,
        Valid(form): Valid<Outgoing>,
    ) -> laravel::Result<Redirect> {
        let entity = params.entity(&tenant)?;
        let message = tenant
            .scope(async || prepare(&tenant, &sender, entity, params.record, &form, false, None).await)
            .await?;
        let message = send_prepared(&tenant, &sender, message).await?;
        inertia::flash(
            "toast",
            if message.status == MessageStatus::Failed {
                "The message could not be sent."
            } else {
                "Message sent."
            },
        )?;
        Ok(Redirect::back())
    }

    pub(crate) async fn prepare(
        tenant: &Tenant,
        sender: &User,
        entity: Entity,
        record_id: Uuid,
        form: &Outgoing,
        outreach: bool,
        deal_id: Option<Uuid>,
    ) -> laravel::Result<Message> {
        let target = resolve(tenant, sender, entity, record_id).await?;
        let mut draft = draft(tenant, sender, &target, form.channel, form.to.as_deref(), &form.body).await?;

        if outreach {
            let contact = draft
                .link
                .contact_id
                .ok_or_else(|| laravel::abort_with(422, "This message needs a contact."))?;
            if let Err(reason) = privacy::reachable(tenant.workspace_id, contact, form.channel, true).await? {
                invalid!(channel => reason);
            }
        }
        if let Some(deal) = deal_id {
            Deal::query()
                .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::id.eq(deal) & Deal::is_live())
                .first_or_fail()
                .await?;
            draft.link.deal_id = Some(deal);
        }
        if form.channel == Channel::Email {
            if !draft.to_addresses.as_deref().is_some_and(mailboxes::is_email_address) {
                invalid!(to => "Enter one valid email address.");
            }
            let subject = form
                .subject
                .as_deref()
                .map(|subject| merge(subject, &target.fields))
                .unwrap_or_default();
            if subject.trim().is_empty() {
                invalid!(subject => "Enter an email subject.");
            }
            if subject.chars().any(char::is_control) {
                invalid!(subject => "Enter the subject on one line.");
            }
            draft.subject = Some(clip_text(&subject, 998));
            draft.tracking_token = Some(laravel::str::random(32));
            draft.provider = "mailer".to_owned();
            if let Some(connection) = connections::owned(tenant.workspace_id, sender.id)
                .filter(MailboxConnection::status.eq("active"))
                .order_by(MailboxConnection::created_at)
                .order_by(MailboxConnection::id)
                .first()
                .await?
            {
                draft.provider = connection.provider;
                draft.from_address = Some(connection.email);
                draft.mailbox_connection_id = Some(connection.id);
            }
        }
        messages::record_outbound(&draft).await
    }

    pub(crate) async fn send_prepared(
        tenant: &Tenant,
        sender: &User,
        mut message: Message,
    ) -> laravel::Result<Message> {
        let delivery = deliver(tenant, sender, &message).await;
        tenant
            .scope(async || messages::settle_outbound(&mut message, delivery).await)
            .await?;
        Ok(message)
    }

    pub async fn log_from_phone_in_scope(
        tenant: &Tenant,
        sender: &User,
        entity: Entity,
        record: Uuid,
        form: &PhoneMessage,
    ) -> laravel::Result<(Message, Option<Uuid>)> {
        let target = resolve(tenant, sender, entity, record).await?;
        let mut draft = draft(tenant, sender, &target, form.channel, form.to.as_deref(), &form.body).await?;
        draft.provider = "phone".to_owned();
        draft.status = MessageStatus::Sent;
        let mut opened = None;
        if let Some(stage) = form.stage_id
            && draft.link.deal_id.is_none()
            && let Some(rec) = draft.link.company_id.or(draft.link.contact_id)
        {
            let (deal, created) = open_deal(tenant, &target, stage, rec).await?;
            draft.link.deal_id = Some(deal);
            opened = created.then_some(deal);
        }
        let message = messages::record_outbound(&draft).await?;
        if let Some(task) = form.task_id {
            activities::completion::complete(tenant, task).await?;
        }
        Ok((message, opened))
    }

    pub async fn log_phone(
        tenant: Tenant,
        Authenticated(sender): Authenticated<User>,
        Params(params): Params<RecordParams>,
        Valid(form): Valid<PhoneMessage>,
    ) -> laravel::Result<Redirect> {
        let entity = params.entity(&tenant)?;
        if form.channel == Channel::Email {
            invalid!(channel => "Pick SMS or WhatsApp.");
        }
        let opened = tenant
            .scope(async || {
                let (_, opened) = log_from_phone_in_scope(&tenant, &sender, entity, params.record, &form).await?;
                Ok(opened)
            })
            .await?;
        if let Some(deal) = opened {
            crate::notifications::settle(
                crate::notifications::deal_created(tenant.workspace_id, deal, sender.id).await,
            );
        }
        inertia::flash("toast", "Logged as sent from your phone.")?;
        Ok(Redirect::back())
    }

    impl RecordParams {
        fn entity(&self, tenant: &Tenant) -> laravel::Result<Entity> {
            Entity::parse(&self.entity)
                .filter(|entity| entity.is_linkable() && tenant.offers(*entity))
                .ok_or_else(|| laravel::abort(404))
        }
    }

    async fn draft(
        tenant: &Tenant,
        sender: &User,
        target: &Target,
        channel: Channel,
        to: Option<&str>,
        body: &str,
    ) -> laravel::Result<Draft> {
        if let Some(contact) = target.link.contact_id
            && let Err(reason) = privacy::reachable(tenant.workspace_id, contact, channel, false).await?
        {
            invalid!(channel => reason);
        }
        let address = match channel {
            Channel::Email => target.email.as_deref(),
            Channel::Sms | Channel::Whatsapp => target.phone.as_deref(),
        };
        let destination = to
            .map(str::trim)
            .filter(|to| !to.is_empty())
            .or(address)
            .map(str::trim)
            .filter(|to| !to.is_empty());
        let Some(to) = destination else {
            invalid!(to => "Add a recipient for this message.");
        };
        let body = merge(body, &target.fields);
        if body.trim().is_empty() {
            invalid!(body => "Enter a message.");
        }
        let mut draft = Draft::new(tenant.workspace_id, channel, "outbound", "reach");
        draft.to_addresses = Some(to.to_owned());
        draft.body_text = Some(clip_text(&body, 50_000));
        draft.snippet = Some(clip_text(&body.split_whitespace().collect::<Vec<_>>().join(" "), 512));
        draft.link = target.link;
        draft.user_id = Some(sender.id);
        Ok(draft)
    }

    async fn open_deal(
        tenant: &Tenant,
        target: &Target,
        stage_id: Uuid,
        record_id: Uuid,
    ) -> laravel::Result<(Uuid, bool)> {
        let stage = PipelineStage::query()
            .filter(PipelineStage::workspace_id.eq(tenant.workspace_id) & PipelineStage::id.eq(stage_id))
            .filter(PipelineStage::is_active())
            .first()
            .await?;
        let Some(stage) = stage else {
            invalid!(stage_id => "Pick a stage that still exists.");
        };
        let key = format!("phone:deal:{}:{}:{record_id}", tenant.workspace_id, stage.pipeline_id);
        db::query!("SELECT pg_advisory_xact_lock(hashtextextended({key}, 0))")
            .statement()
            .await?;
        let existing = Deal::query()
            .filter(
                Deal::workspace_id.eq(tenant.workspace_id) & Deal::pipeline_id.eq(stage.pipeline_id) & Deal::is_open(),
            )
            .filter(match target.link.company_id {
                Some(company) => Deal::company_id.eq(company),
                None => Deal::contact_id.eq(record_id),
            })
            .order_by(Deal::created_at)
            .order_by(Deal::id)
            .first()
            .await?;
        if let Some(deal) = existing {
            return Ok((deal.id, false));
        }
        let title = target
            .fields
            .get("company")
            .or_else(|| target.fields.get("full_name"))
            .cloned()
            .unwrap_or_default();
        let form = deals::NewDeal::for_record(title, stage.id, target.link.company_id, target.link.contact_id);
        let deal = deals::create(tenant, &form).await?;
        Ok((deal.id, true))
    }

    fn merge(text: &str, values: &HashMap<&str, String>) -> String {
        static FIELD: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"\{\{\s*([a-z_]+)\s*\}\}").expect("merge field"));
        FIELD
            .replace_all(text, |captures: &regex::Captures<'_>| {
                values.get(&captures[1]).cloned().unwrap_or_default()
            })
            .into_owned()
    }

    async fn resolve(tenant: &Tenant, sender: &User, entity: Entity, id: Uuid) -> laravel::Result<Target> {
        let mut target = Target::default();
        target.fields.insert("my_name", sender.name.clone());
        target.fields.insert("workspace", tenant.name.clone());
        let contact_id = match entity {
            Entity::Contact => Some(id),
            Entity::Deal => {
                let deal = Deal::query()
                    .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::id.eq(id) & Deal::is_live())
                    .first_or_fail()
                    .await?;
                target.link.deal_id = Some(deal.id);
                target.link.company_id = deal.company_id;
                target.link.partner_id = deal.partner_id.filter(|_| tenant.partners);
                target.fields.insert("deal", deal.title);
                deal.contact_id
            }
            Entity::Company => {
                let company = accounts::companies::find(tenant, id).await?;
                target.link.company_id = Some(company.id);
                target.email = company.email;
                target.phone = company.phone;
                target.fields.insert("company", company.name);
                None
            }
            Entity::Partner => {
                let partner = Partner::query()
                    .filter(Partner::workspace_id.eq(tenant.workspace_id) & Partner::id.eq(id) & Partner::is_live())
                    .first_or_fail()
                    .await?;
                target.link.partner_id = Some(partner.id);
                target.email = partner.email;
                target.phone = partner.phone;
                None
            }
            _ => laravel::abort!(404),
        };
        if let Some(contact_id) = contact_id {
            let contact = accounts::contacts::find(tenant, contact_id).await?;
            target.link.contact_id = Some(contact.id);
            target.link.company_id = target.link.company_id.or(contact.company_id);
            target.fields.insert("full_name", contact.full_name());
            target.fields.insert("first_name", contact.first_name);
            target.fields.insert("last_name", contact.last_name.unwrap_or_default());
            target.email = contact.email;
            target.phone = contact.phone;
        }
        if let Some(company_id) = target.link.company_id
            && !target.fields.contains_key("company")
            && let Ok(company) = accounts::companies::find(tenant, company_id).await
        {
            target.fields.insert("company", company.name);
        }
        Ok(target)
    }

    async fn deliver(tenant: &Tenant, sender: &User, message: &Message) -> Result<Option<String>, String> {
        let to = message.to_addresses.as_deref().unwrap_or_default();
        let subject = message.subject.as_deref().unwrap_or_default();
        let body = message.body_text.as_deref().unwrap_or_default();
        match message.channel {
            Channel::Email => {
                let email = message_tracking::email(message, body);
                if let Some(id) = message.mailbox_connection_id {
                    let mut connection = tenant
                        .scope(async || {
                            connections::owned(tenant.workspace_id, sender.id)
                                .filter(MailboxConnection::id.eq(id))
                                .first_or_fail()
                                .await
                        })
                        .await
                        .map_err(|error| error.to_string())?;
                    let token = mailboxes::token(&mut connection)
                        .await
                        .map_err(|error| error.to_string())?;
                    let external = mailboxes::send(
                        &token,
                        &connection.email,
                        to,
                        subject,
                        &email.plain,
                        &email.html,
                        message.id,
                    )
                    .await
                    .map_err(|error| error.to_string())?;
                    return Ok(Some(external));
                }
                mail::to(to)
                    .send(CrmMessageEmail {
                        reply_to: mail::Address::new(&sender.email).with_name(&sender.name),
                        subject: subject.to_owned(),
                        body: email.plain,
                        html: email.html,
                    })
                    .await
                    .map_err(|error| error.to_string())?;
                Ok(None)
            }
            Channel::Sms | Channel::Whatsapp => {
                let reference = message.id.to_string();
                let key = format!("message-{reference}");
                let outgoing = match message.channel {
                    Channel::Sms => reach::Outgoing::sms(to, body, &key),
                    _ => reach::Outgoing::whatsapp_text(to, body, &key),
                };
                reach::send(&outgoing.reference(&reference))
                    .await
                    .map(|result| result.id)
                    .map_err(|error| error.to_string())
            }
        }
    }
}
