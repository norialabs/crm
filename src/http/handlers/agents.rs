use laravel::auth::Authenticated;
use laravel::cache;
use laravel::db;
use laravel::http::NoContent;
use laravel::inertia::{self, Page, props};
use laravel::model::{create, update};
use laravel::numeric::Decimal;
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::validation::invalid;
use serde::{Deserialize, Serialize};

use crate::agents::{self, ActionView, AgentError, RunJob};
use crate::ai::{self, Turn};
use crate::config::services::Reach as ReachConfig;
use crate::http::handlers::{auth, lookups};
use crate::models::{
    AGENT_EVENT_TRIGGERS, Agent, AgentAction, AgentKind, AgentRun, ApprovalMode, Cadence, User, Workspace,
};
use crate::money::Money;
use crate::tenancy::Tenant;

#[derive(Deserialize)]
pub struct ActionParams {
    action: Uuid,
}

#[derive(Deserialize)]
pub struct AgentParams {
    agent: Uuid,
}

#[laravel::input]
#[validate(authenticated)]
pub struct AskRequest {
    #[validate(required, max_length(4000))]
    question: String,
    #[serde(default)]
    history: Vec<Turn>,
}

pub async fn ask(
    tenant: Tenant,
    Authenticated(user): Authenticated<User>,
    Valid(form): Valid<AskRequest>,
) -> laravel::Result<Json<agents::Reply>> {
    if form.history.len() > 20 {
        invalid!(history => "Conversation history is too long.");
    }
    match Box::pin(agents::converse(&tenant, &user, &form.question, &form.history)).await {
        Ok(reply) => Ok(Json(reply)),
        Err(err) => Err(agents::explain(&err)),
    }
}

pub async fn index(tenant: Tenant) -> laravel::Result<Page> {
    let pending = agents::pending(&tenant).await?;
    let actions: Vec<ActionView> = pending.iter().map(agents::view).collect();
    Ok(inertia::render("suggestions/Index", props! { actions }))
}

pub async fn store_action(tenant: Tenant, Params(params): Params<ActionParams>) -> laravel::Result<Json<ActionView>> {
    decide(&tenant, params.action, |t, a| Box::pin(agents::apply(t, a))).await
}

pub async fn destroy_action(tenant: Tenant, Params(params): Params<ActionParams>) -> laravel::Result<Json<ActionView>> {
    decide(&tenant, params.action, |t, a| Box::pin(agents::dismiss(t, a))).await
}

pub async fn undo_action(tenant: Tenant, Params(params): Params<ActionParams>) -> laravel::Result<Json<ActionView>> {
    decide(&tenant, params.action, |t, a| Box::pin(agents::undo(t, a))).await
}

async fn decide<'a>(
    tenant: &'a Tenant,
    id: Uuid,
    decision: impl FnOnce(
        &'a Tenant,
        AgentAction,
    ) -> std::pin::Pin<
        Box<dyn std::future::Future<Output = Result<AgentAction, AgentError>> + Send + 'a>,
    >,
) -> laravel::Result<Json<ActionView>> {
    let action = agents::find(tenant, id).await?;
    match decision(tenant, action).await {
        Ok(done) => Ok(Json(agents::view(&done))),
        Err(AgentError::Decided) => invalid!(action => "This change was already dealt with."),
        Err(AgentError::Changed) => {
            invalid!(action => "The record changed since the assistant's change, so undoing it would overwrite newer edits.")
        }
        Err(AgentError::Message(msg)) => invalid!(action => msg),
        Err(AgentError::App(err)) => Err(err),
    }
}

fn built_in_info(kind: AgentKind) -> (&'static str, &'static str, Cadence, i16) {
    match kind {
        AgentKind::Capture => (
            "Capture",
            "Reads every new email, WhatsApp, SMS, meeting and note, and suggests the contacts, deals, tasks and updates they imply.",
            Cadence::Daily,
            0,
        ),
        AgentKind::Brief => (
            "Morning brief",
            "Each person's ranked list for the day, and a brief before each meeting.",
            Cadence::Weekdays,
            7,
        ),
        AgentKind::Hygiene => (
            "Data hygiene",
            "Finds duplicates, companies to fill in from their websites, and deals nobody has touched.",
            Cadence::Daily,
            2,
        ),
        AgentKind::FollowUp => (
            "Follow-up writer",
            "Writes the sequence steps marked for the assistant, per contact, and stops a sequence when someone replies.",
            Cadence::Daily,
            0,
        ),
        AgentKind::Custom => ("Custom", "", Cadence::Daily, 0),
    }
}

#[derive(Serialize)]
struct AgentView {
    #[serde(flatten)]
    agent: Agent,
    purpose: &'static str,
    spent: f64,
}

pub async fn list_agents(tenant: Tenant) -> laravel::Result<Page> {
    tenant.require_manager()?;
    let workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
    let (agents_list, runs, members) = tenant
        .scope(async || {
            let list = Agent::query()
                .with(Agent::owner)
                .filter(Agent::workspace_id.eq(tenant.workspace_id) & Agent::is_live())
                .order_by(Agent::created_at)
                .order_by(Agent::id)
                .get()
                .await?;
            let runs = AgentRun::query()
                .with(AgentRun::user)
                .filter(AgentRun::workspace_id.eq(tenant.workspace_id))
                .order_by(AgentRun::started_at.desc())
                .order_by(AgentRun::id.desc())
                .limit(40)
                .get()
                .await?;
            let members = lookups::members(&tenant).await?;
            Ok((list, runs, members))
        })
        .await?;

    let mut views = Vec::with_capacity(agents_list.len());
    for entry in &agents_list {
        let spent = ai::month_spend(&workspace, Some(entry.id)).await?;
        let (_, purpose, _, _) = built_in_info(entry.kind);
        views.push(AgentView {
            agent: entry.clone(),
            purpose,
            spent,
        });
    }
    let mut available = Vec::new();
    for kind in AgentKind::BUILT_IN {
        if !agents_list.iter().any(|a| a.kind == kind) {
            let (name, purpose, cadence, run_hour) = built_in_info(kind);
            available.push(serde_json::json!({
                "kind": kind,
                "name": name,
                "purpose": purpose,
                "cadence": cadence,
                "run_hour": run_hour,
            }));
        }
    }
    let spent = ai::month_spend(&workspace, None).await?;
    let ai_info = serde_json::json!({
        "enabled": workspace.ai_enabled,
        "configured": ai::connected(&workspace),
        "spent": spent,
        "budget_minor": workspace.ai_budget_minor,
        "currency": workspace.ai_budget_currency,
        "applies_changes": workspace.ai_applies_changes,
        "sends_messages": workspace.ai_sends_messages,
    });
    let cadences = Cadence::ALL;
    let event_triggers = AGENT_EVENT_TRIGGERS;

    Ok(inertia::render(
        "agents/Index",
        props! {
            agents => views,
            available,
            runs,
            members,
            cadences,
            event_triggers,
            ai => ai_info,
        },
    ))
}

#[laravel::input]
#[validate(authenticated)]
pub struct AgentForm {
    change_mode: Option<ApprovalMode>,
    message_mode: Option<ApprovalMode>,
    event_trigger: Option<String>,
    kind: AgentKind,
    #[validate(required, max_length(128))]
    name: String,
    #[serde(default)]
    #[validate(max_length(8000))]
    instructions: String,
    owner_id: Option<Uuid>,
    cadence: Cadence,
    #[serde(default)]
    #[validate(min_value(0), max_value(23))]
    run_hour: i16,
    #[validate(min_value(1), max_value(7))]
    run_weekday: Option<i16>,
    #[serde(default)]
    applies_changes: bool,
    #[serde(default)]
    enabled: bool,
    budget: Option<Decimal>,
}

fn validate_agent_form(form: &AgentForm) -> laravel::Result<Option<i64>> {
    if form.kind == AgentKind::Custom {
        if form.instructions.trim().is_empty() {
            invalid!(instructions => "Enter instructions for this agent.");
        }
        if form.owner_id.is_none() {
            invalid!(owner_id => "Pick an owner for this agent.");
        }
    }
    if let Some(trigger) = form.event_trigger.as_deref() {
        if form.kind != AgentKind::Custom {
            invalid!(event_trigger => "Choose event triggers for custom agents.");
        }
        if !AGENT_EVENT_TRIGGERS.contains(&trigger) {
            invalid!(event_trigger => "Choose a supported event trigger.");
        }
    }
    if matches!(form.kind, AgentKind::Hygiene | AgentKind::Capture) && form.owner_id.is_none() {
        invalid!(owner_id => "Pick who the agent works for; its suggestions wait for them.");
    }
    let budget_minor = match &form.budget {
        Some(dec) => {
            let Some(m) = Money::from_decimal(dec, "USD") else {
                invalid!(budget => "Enter a budget in dollars, with at most two decimal places.");
            };
            if m.minor < 0 || m.minor > i64::from(i32::MAX) * 1000 {
                invalid!(budget => "Enter a budget in dollars, with at most two decimal places.");
            }
            Some(m.minor)
        }
        None => None,
    };
    Ok(budget_minor)
}

pub async fn store_agent(tenant: Tenant, Valid(form): Valid<AgentForm>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    let budget_minor = validate_agent_form(&form)?;
    let name = form.name.trim().to_owned();
    let res = tenant
        .scope(async || {
            lookups::ensure_member(&tenant, form.owner_id, "owner_id").await?;
            create!(Agent {
                workspace_id: tenant.workspace_id,
                kind: form.kind,
                name: name.as_str(),
                instructions: form.instructions.as_str(),
                owner_id: form.owner_id,
                cadence: form.cadence,
                run_hour: form.run_hour,
                run_weekday: form.run_weekday,
                applies_changes: form.applies_changes,
                change_mode: form.change_mode,
                message_mode: form.message_mode,
                event_trigger: form.event_trigger.as_deref(),
                enabled: form.enabled,
                budget_minor,
                currency: "USD",
            })
            .await
        })
        .await;
    match res {
        Err(err) if db::is_unique_violation(&err) => invalid!(kind => "This workspace already has that agent."),
        Err(err) => return Err(err),
        Ok(_) => {}
    }
    inertia::flash("toast", format!("{name} saved."))?;
    Ok(Redirect::back())
}

pub async fn update_agent(
    tenant: Tenant,
    Params(params): Params<AgentParams>,
    Valid(form): Valid<AgentForm>,
) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    let budget_minor = validate_agent_form(&form)?;
    let name = form.name.trim().to_owned();
    tenant
        .scope(async || {
            lookups::ensure_member(&tenant, form.owner_id, "owner_id").await?;
            let mut found = Agent::query()
                .filter(Agent::workspace_id.eq(tenant.workspace_id) & Agent::id.eq(params.agent) & Agent::is_live())
                .first_or_fail()
                .await?;
            if form.kind != found.kind {
                invalid!(kind => "An agent's kind cannot change.");
            }
            update!(found {
                name: name.as_str(),
                instructions: form.instructions.as_str(),
                owner_id: form.owner_id,
                cadence: form.cadence,
                run_hour: form.run_hour,
                run_weekday: form.run_weekday,
                applies_changes: form.applies_changes,
                change_mode: form.change_mode,
                message_mode: form.message_mode,
                event_trigger: form.event_trigger.as_deref(),
                enabled: form.enabled,
                budget_minor,
            })
            .await
        })
        .await?;
    inertia::flash("toast", format!("{name} saved."))?;
    Ok(Redirect::back())
}

pub async fn destroy_agent(tenant: Tenant, Params(params): Params<AgentParams>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            let mut found = Agent::query()
                .filter(Agent::workspace_id.eq(tenant.workspace_id) & Agent::id.eq(params.agent) & Agent::is_live())
                .first_or_fail()
                .await?;
            update!(found {
                deleted_at: Some(laravel::now().timestamp()),
                enabled: false,
            })
            .await
        })
        .await?;
    inertia::flash("toast", "Agent removed.")?;
    Ok(Redirect::back())
}

pub async fn store_run(tenant: Tenant, Params(params): Params<AgentParams>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    if let Err(err) = ai::ready(tenant.workspace_id).await {
        return Err(agents::explain(&err));
    }
    let found = tenant
        .scope(async || {
            Agent::query()
                .filter(Agent::workspace_id.eq(tenant.workspace_id) & Agent::id.eq(params.agent) & Agent::is_live())
                .first_or_fail()
                .await
        })
        .await?;
    if !found.kind.is_scheduled() {
        invalid!(agent => format!("{} works as things happen; it has nothing to run on its own.", found.name));
    }
    let _ = (RunJob {
        workspace_id: tenant.workspace_id,
        agent_id: found.id,
    })
    .dispatch()
    .await;
    inertia::flash(
        "toast",
        format!("{} is running. Its report lands in notifications.", found.name),
    )?;
    Ok(Redirect::back())
}

#[derive(Deserialize)]
struct AssistantEvent {
    #[serde(default)]
    id: String,
    #[serde(default, rename = "type")]
    kind: String,
    #[serde(default)]
    data: AssistantEventData,
}

#[derive(Default, Deserialize)]
struct AssistantEventData {
    #[serde(default)]
    channel: String,
    #[serde(default)]
    from: String,
    #[serde(default)]
    text: String,
    #[serde(default)]
    chat_id: String,
    #[serde(default)]
    start_param: String,
    #[serde(default)]
    sender_id: String,
    #[serde(default)]
    kind: String,
    #[serde(default)]
    content: AssistantContent,
}

#[derive(Default, Deserialize)]
struct AssistantContent {
    audio: Option<AssistantAudio>,
}

#[derive(Deserialize)]
struct AssistantAudio {
    id: String,
}

pub async fn assistant_hook(
    headers: laravel::http::HeaderMap,
    body: laravel::axum::body::Bytes,
) -> laravel::Result<NoContent> {
    let reach = laravel::config().section::<ReachConfig>().clone();
    let secret = reach.hook_secret.as_deref().unwrap_or("");
    if secret.is_empty() {
        laravel::abort!(404);
    }
    let sig = headers
        .get("reach-signature")
        .and_then(|v| v.to_str().ok())
        .unwrap_or("")
        .to_owned();
    if !crate::reach::valid_signature(secret, &sig, &body, laravel::now().timestamp().as_second()) {
        laravel::abort!(401);
    }
    let Ok(event) = serde_json::from_slice::<AssistantEvent>(&body) else {
        laravel::abort!(400);
    };
    if event.id.is_empty() {
        laravel::abort!(400);
    }
    let key = format!("assistant:event:{}", event.id);
    if !cache::add(&key, true, 24.hours()).await? {
        return Ok(NoContent);
    }

    if let Err(err) = receive_assistant_event(event).await {
        let _ = cache::forget(&key).await;
        return Err(err);
    }
    Ok(NoContent)
}

async fn receive_assistant_event(event: AssistantEvent) -> laravel::Result<()> {
    use crate::agents::chat::{Channel, ChatJob};
    let data = event.data;
    let address = if data.chat_id.is_empty() {
        &data.from
    } else {
        &data.chat_id
    };
    if address.is_empty() {
        return Ok(());
    }
    if event.kind == "telegram.chat_linked" {
        let code = data.start_param.strip_prefix("LINK-").unwrap_or(&data.start_param);
        return redeem_link(&event.id, "telegram", address, code).await;
    }
    if event.kind != "message.received" {
        return Ok(());
    }
    let channel = match data.channel.as_str() {
        "telegram" => {
            if let Some(code) = data.text.strip_prefix("/start LINK-") {
                return redeem_link(&event.id, "telegram", address, code).await;
            }
            Channel::Telegram
        }
        "whatsapp" => {
            let text = data.text.trim();
            if text.get(..5).is_some_and(|prefix| prefix.eq_ignore_ascii_case("LINK ")) {
                return redeem_link(&event.id, "whatsapp", address, text[5..].trim()).await;
            }
            Channel::Whatsapp
        }
        _ => return Ok(()),
    };
    let media_id = if data.channel == "whatsapp" && data.kind == "audio" {
        let Some(audio) = data.content.audio.filter(|audio| !audio.id.is_empty()) else {
            return Ok(());
        };
        audio.id
    } else {
        String::new()
    };
    if media_id.is_empty() && data.text.trim().is_empty() {
        return Ok(());
    }
    let Some(user) = channel.users(address).first().await? else {
        return Ok(());
    };
    ChatJob {
        event_id: event.id,
        user_id: user.id,
        channel,
        to: address.to_owned(),
        text: data.text,
        sender_id: data.sender_id,
        media_id,
    }
    .dispatch()
    .await?;
    Ok(())
}

async fn redeem_link(event_id: &str, channel: &str, address: &str, code: &str) -> laravel::Result<()> {
    let send = async |text: &str| {
        if address.is_empty() {
            return Ok(());
        }
        let key = format!("assistant-link:{event_id}");
        let outgoing = if channel == "telegram" {
            crate::reach::Outgoing::telegram_text(address, text, &key)
        } else {
            crate::reach::Outgoing::whatsapp_text(address, text, &key)
        };
        crate::reach::queue(outgoing).await
    };
    let Some(user_id) = auth::assistant_links::redeem_link_code(code, channel).await? else {
        let _ = send("That link code has expired. Make a new one under Your account in the CRM.").await;
        return Ok(());
    };
    if address.is_empty() {
        return Ok(());
    }
    let now = laravel::now().timestamp();
    if channel == "telegram" {
        db::query!("UPDATE users SET telegram_chat = NULL, updated_at = {now} WHERE telegram_chat = {address}")
            .statement()
            .await?;
        db::query!("UPDATE users SET telegram_chat = {address}, updated_at = {now} WHERE id = {user_id}")
            .statement()
            .await?;
    } else {
        db::query!("UPDATE users SET whatsapp_phone = NULL, updated_at = {now} WHERE whatsapp_phone = {address}")
            .statement()
            .await?;
        db::query!("UPDATE users SET whatsapp_phone = {address}, updated_at = {now} WHERE id = {user_id}")
            .statement()
            .await?;
    }
    let _ = send(
        "Linked. Ask me about your pipeline, or tell me what to change, such as: met Wanjiku at Acme, they want 40 units, call back Friday.",
    )
    .await;
    Ok(())
}
