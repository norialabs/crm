mod builtins;
pub mod chat;
pub(crate) mod followup;
mod triggers;

use std::sync::{Arc, Mutex};

use laravel::cache;
use laravel::db;
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::queue::{Queueable, job};
use laravel::str::Uuid;
use laravel::time::{Timestamp, ToSpan};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};

use crate::actions;
use crate::ai::{self, AiError, AiResult, Call, Tool, Turn};
use crate::events::{self, Source};
use crate::http::handlers::deals;
use crate::models::{
    ActionStatus, Activity, Agent, AgentAction, AgentKind, AgentRun, ApprovalMode, Cadence, Company, Contact, Deal,
    Entity, RunStatus, User, Workspace,
};
use crate::money;
use crate::notifications;
use crate::tenancy::{self, Tenant};
use crate::tools::{self, Effect};

#[derive(Debug, thiserror::Error)]
pub enum AgentError {
    #[error("This change was already dealt with.")]
    Decided,
    #[error("The record changed since the assistant's change, so undoing it would overwrite newer edits.")]
    Changed,
    #[error("{0}")]
    Message(String),
    #[error("{0}")]
    App(laravel::Error),
}

impl From<laravel::Error> for AgentError {
    fn from(error: laravel::Error) -> Self {
        AgentError::App(error)
    }
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct ActionView {
    pub id: Uuid,
    pub tool: String,
    pub summary: String,
    pub status: ActionStatus,
    pub model: Option<String>,
    pub entity: Option<Entity>,
    pub record_id: Option<Uuid>,
    pub error: Option<String>,
    pub undoable: bool,
    pub created_at: Timestamp,
    pub decided_at: Option<Timestamp>,
}

pub fn view(action: &AgentAction) -> ActionView {
    ActionView {
        id: action.id,
        tool: action.tool.clone(),
        summary: action.summary.clone(),
        status: action.status,
        model: action.model.clone(),
        entity: action.entity,
        record_id: action.record_id,
        error: action.error.clone(),
        undoable: action.status == ActionStatus::Applied
            && action.previous_value.is_some()
            && action.entity.is_some()
            && action.record_id.is_some(),
        created_at: action.created_at,
        decided_at: action.decided_at,
    }
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Reply {
    pub answer: String,
    pub model: String,
    pub actions: Vec<ActionView>,
}

#[derive(Clone, Copy)]
struct Policy {
    change: ApprovalMode,
    message: ApprovalMode,
}

impl Policy {
    fn for_workspace(workspace: &Workspace) -> Self {
        Self {
            change: if workspace.ai_applies_changes {
                ApprovalMode::Do
            } else {
                ApprovalMode::Ask
            },
            message: if workspace.ai_sends_messages {
                ApprovalMode::Do
            } else {
                ApprovalMode::Ask
            },
        }
    }

    fn mode(self, effect: Effect) -> ApprovalMode {
        match effect {
            Effect::Read => ApprovalMode::Do,
            Effect::Change => self.change,
            Effect::External => self.message,
        }
    }
}

pub async fn converse(tenant: &Tenant, user: &User, question: &str, history: &[Turn]) -> AiResult<Reply> {
    converse_for(tenant, user, question, history, None).await
}

pub async fn converse_for(
    tenant: &Tenant,
    user: &User,
    question: &str,
    history: &[Turn],
    agent_id: Option<Uuid>,
) -> AiResult<Reply> {
    let workspace = ai::ready(tenant.workspace_id).await?;
    let mut policy = Policy::for_workspace(&workspace);
    let mut budget = None;
    let mut capture = false;
    if let Some(id) = agent_id {
        let agent = tenant
            .scope(async || {
                Agent::query()
                    .filter(Agent::workspace_id.eq(tenant.workspace_id) & Agent::id.eq(id) & Agent::is_live())
                    .first_or_fail()
                    .await
            })
            .await?;
        policy.change = agent.change_mode.unwrap_or(policy.change);
        policy.message = agent.message_mode.unwrap_or(policy.message);
        capture = agent.kind == AgentKind::Capture;
        budget = Some((agent.budget_minor, agent.currency));
    }
    let taken = Arc::new(Mutex::new(Vec::<AgentAction>::new()));
    let toolbox = build_toolbox(tenant, policy, &taken, agent_id, capture);

    let system = format!(
        "You are Noria CRM's assistant for {} in workspace {}.\n\
         Use the tools to read or change CRM records. Never guess record IDs or facts.\n\
         When a tool queues a suggestion for approval, tell the user briefly what you proposed.",
        user.name, tenant.name
    );

    let reply = Box::pin(ai::converse(
        Call {
            workspace_id: tenant.workspace_id,
            user_id: Some(user.id),
            feature: "assistant".to_owned(),
            system,
            prompt: question.to_owned(),
            agent_id,
            agent_budget_minor: budget.as_ref().and_then(|(limit, _)| *limit),
            agent_budget_currency: budget.map_or_else(|| "USD".to_owned(), |(_, currency)| currency),
            ..Default::default()
        },
        history,
        &toolbox,
    ))
    .await?;

    let actions: Vec<ActionView> = taken.lock().unwrap().iter().map(view).collect();

    Ok(Reply {
        answer: reply.text,
        model: reply.model,
        actions,
    })
}

fn build_toolbox(
    tenant: &Tenant,
    policy: Policy,
    taken: &Arc<Mutex<Vec<AgentAction>>>,
    agent_id: Option<Uuid>,
    capture: bool,
) -> Vec<Tool> {
    tools::catalog(tenant)
        .into_iter()
        .filter(|entry| {
            !capture
                || matches!(
                    entry.name,
                    "search_crm"
                        | "get_record"
                        | "create_company"
                        | "create_contact"
                        | "create_deal"
                        | "create_task"
                        | "update_deal"
                        | "update_contact"
                        | "update_company"
                )
        })
        .map(|entry| {
            let tenant = tenant.clone();
            let taken = Arc::clone(taken);
            let name = entry.name;
            let effect = entry.effect;
            let title = entry.title;
            Tool {
                name: entry.name.to_owned(),
                description: entry.description.to_owned(),
                parameters: entry.input_schema.clone(),
                run: Arc::new(move |args: Value| {
                    let tenant = tenant.clone();
                    let taken = Arc::clone(&taken);
                    Box::pin(async move {
                        let mode = policy.mode(effect);
                        if effect == Effect::Read {
                            return tools::run(&tenant, name, args).await;
                        }
                        if mode == ApprovalMode::Suggest {
                            return Ok(json!({"suggested":true, "summary":title, "arguments":args}));
                        }
                        let action = propose(&tenant, name, &args, title, agent_id).await?;
                        let action = if mode == ApprovalMode::Do {
                            Box::pin(apply(&tenant, action)).await.map_err(|err| err.to_string())?
                        } else {
                            action
                        };
                        let result = json!({
                            "proposed": action.status == ActionStatus::Proposed,
                            "action_id": action.id,
                            "id": action.record_id,
                            "summary": action.summary,
                            "status": action.status,
                        });
                        taken.lock().unwrap().push(action);
                        Ok(result)
                    })
                }),
            }
        })
        .collect()
}

pub async fn propose(
    tenant: &Tenant,
    tool: &str,
    arguments: &Value,
    summary: &str,
    agent_id: Option<Uuid>,
) -> Result<AgentAction, String> {
    let (entity, record_id) = target_of(tool, arguments);
    let action = tenant
        .scope(async || {
            create!(AgentAction {
                workspace_id: tenant.workspace_id,
                requester_id: tenant.user_id,
                agent_id,
                tool,
                arguments: arguments.clone(),
                summary,
                entity,
                record_id,
                status: ActionStatus::Proposed,
            })
            .await
        })
        .await
        .map_err(|e| e.to_string())?;
    Ok(action)
}

fn target_of(tool: &str, args: &Value) -> (Option<Entity>, Option<Uuid>) {
    let parse_uuid = |k: &str| args.get(k).and_then(Value::as_str).and_then(|s| s.parse::<Uuid>().ok());
    if let Some(id) = parse_uuid("deal_id") {
        return (Some(Entity::Deal), Some(id));
    }
    if let Some(id) = parse_uuid("company_id") {
        return (Some(Entity::Company), Some(id));
    }
    if let Some(id) = parse_uuid("contact_id") {
        return (Some(Entity::Contact), Some(id));
    }
    let target_id = if tool == "merge_records" {
        parse_uuid("survivor_id")
    } else {
        None
    };
    if let Some(id) = target_id
        .or_else(|| parse_uuid("id"))
        .or_else(|| parse_uuid("record_id"))
        && let Some(entity) = args.get("entity").and_then(Value::as_str).and_then(Entity::parse)
    {
        return (Some(entity), Some(id));
    }
    (None, None)
}

async fn snapshot_before(tenant: &Tenant, action: &AgentAction) -> Option<String> {
    let id = action.record_id?;
    match action.tool.as_str() {
        "update_deal" => {
            let deal = tenant
                .scope(async || {
                    Deal::query()
                        .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::id.eq(id) & Deal::is_live())
                        .first()
                        .await
                })
                .await
                .ok()??;
            Some(
                json!({
                    "deal_id": deal.id,
                    "title": deal.title,
                    "value": money::major(deal.value_minor, &deal.currency),
                    "description": deal.description,
                })
                .to_string(),
            )
        }
        "move_deal" => {
            let deal = tenant
                .scope(async || {
                    Deal::query()
                        .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::id.eq(id) & Deal::is_live())
                        .first()
                        .await
                })
                .await
                .ok()??;
            Some(deal.pipeline_stage_id.to_string())
        }
        "update_company" => {
            let company = tenant
                .scope(async || {
                    Company::query()
                        .filter(Company::workspace_id.eq(tenant.workspace_id) & Company::id.eq(id) & Company::is_live())
                        .first()
                        .await
                })
                .await
                .ok()??;
            Some(
                json!({
                    "company_id": company.id,
                    "name": company.name,
                    "website": company.website,
                    "email": company.email,
                    "phone": company.phone,
                    "city": company.city,
                    "country": company.country,
                    "notes": company.notes,
                })
                .to_string(),
            )
        }
        "update_contact" => {
            let contact = tenant
                .scope(async || {
                    Contact::query()
                        .filter(Contact::workspace_id.eq(tenant.workspace_id) & Contact::id.eq(id) & Contact::is_live())
                        .first()
                        .await
                })
                .await
                .ok()??;
            Some(
                json!({
                    "contact_id": contact.id,
                    "first_name": contact.first_name,
                    "last_name": contact.last_name,
                    "job_title": contact.job_title,
                    "email": contact.email,
                    "phone": contact.phone,
                    "notes": contact.notes,
                })
                .to_string(),
            )
        }
        _ => None,
    }
}

async fn fingerprint(tenant: &Tenant, entity: Option<Entity>, id: Option<Uuid>) -> Option<String> {
    let (Some(entity), Some(id)) = (entity, id) else {
        return None;
    };
    let table = entity.table();
    let row = tenant
        .scope(async || {
            actions::records::sql(format!(
                "SELECT updated_at::text AS stamp FROM {table} WHERE workspace_id = $1 AND id = $2"
            ))?
            .bind(tenant.workspace_id)
            .bind(id)
            .scalar::<String>()
            .await
        })
        .await
        .ok()??;
    Some(row)
}

pub async fn find(tenant: &Tenant, id: Uuid) -> laravel::Result<AgentAction> {
    tenant
        .scope(async || {
            AgentAction::query()
                .filter(AgentAction::workspace_id.eq(tenant.workspace_id) & AgentAction::id.eq(id))
                .when(!tenant.role.can_manage_workspace(), |q| {
                    q.filter(AgentAction::requester_id.eq(tenant.user_id))
                })
                .first_or_fail()
                .await
        })
        .await
}

pub async fn pending(tenant: &Tenant) -> laravel::Result<Vec<AgentAction>> {
    tenant
        .scope(async || {
            AgentAction::query()
                .filter(
                    AgentAction::workspace_id.eq(tenant.workspace_id) & AgentAction::status.eq(ActionStatus::Proposed),
                )
                .when(!tenant.role.can_manage_workspace(), |q| {
                    q.filter(AgentAction::requester_id.eq(tenant.user_id))
                })
                .order_by(AgentAction::created_at.desc())
                .order_by(AgentAction::id.desc())
                .limit(100)
                .get()
                .await
        })
        .await
}

pub async fn apply(tenant: &Tenant, mut action: AgentAction) -> Result<AgentAction, AgentError> {
    if action.status != ActionStatus::Proposed {
        return Err(AgentError::Decided);
    }
    let claimed = tenant
        .scope(async || {
            let ws = tenant.workspace_id;
            let id = action.id;
            let now = laravel::now().timestamp();
            let rows = db::query!(
                "UPDATE agent_actions SET status = 'applying', updated_at = {now}
                 WHERE workspace_id = {ws} AND id = {id} AND status = 'proposed'"
            )
            .statement()
            .await?;
            Ok(rows.rows_affected() > 0)
        })
        .await?;
    if !claimed {
        return Err(AgentError::Decided);
    }

    let previous = snapshot_before(tenant, &action).await;
    let result = events::as_actor(Some(tenant.user_id), Source::Ai, async || {
        if action.enrollment_id.is_some() {
            return Box::pin(crate::automations::send_approved_step(tenant, &action)).await;
        }
        Box::pin(tools::run(tenant, &action.tool, action.arguments.clone()))
            .await
            .map_err(|e| laravel::abort_with(422, e))
    })
    .await;

    let now = laravel::now().timestamp();
    match result {
        Ok(val) => {
            let record_id = val
                .get("id")
                .and_then(Value::as_str)
                .and_then(|s| s.parse().ok())
                .or(action.record_id);
            let entity = action.entity.or_else(|| target_of(&action.tool, &action.arguments).0);
            let applied = fingerprint(tenant, entity, record_id).await;
            tenant
                .scope(async || {
                    update!(action {
                        status: ActionStatus::Applied,
                        entity,
                        record_id,
                        previous_value: previous.as_deref(),
                        applied_value: applied.as_deref(),
                        decider_id: Some(tenant.user_id),
                        decided_at: Some(now),
                    })
                    .await
                })
                .await?;
            Ok(action)
        }
        Err(err) => {
            let msg = err.to_string();
            tenant
                .scope(async || {
                    update!(action {
                        status: ActionStatus::Failed,
                        error: Some(msg.as_str()),
                        decider_id: Some(tenant.user_id),
                        decided_at: Some(now),
                    })
                    .await
                })
                .await?;
            Err(AgentError::Message(msg))
        }
    }
}

pub async fn dismiss(tenant: &Tenant, mut action: AgentAction) -> Result<AgentAction, AgentError> {
    if action.status != ActionStatus::Proposed {
        return Err(AgentError::Decided);
    }
    let now = laravel::now().timestamp();
    let claimed = tenant
        .scope(async || {
            let id = action.id;
            let workspace_id = tenant.workspace_id;
            let decider = tenant.user_id;
            let result = db::query!(
                "UPDATE agent_actions SET status = 'dismissed', decider_id = {decider},
            decided_at = {now}, updated_at = {now}
            WHERE id = {id} AND workspace_id = {workspace_id} AND status = 'proposed'"
            )
            .statement()
            .await?;
            if result.rows_affected() == 0 {
                return Ok(false);
            }
            crate::automations::stop_approved_step(&action, "The follow-up draft was dismissed.").await?;
            Ok(true)
        })
        .await?;
    if !claimed {
        return Err(AgentError::Decided);
    }
    action.status = ActionStatus::Dismissed;
    action.decider_id = Some(tenant.user_id);
    action.decided_at = Some(now);
    Ok(action)
}

pub async fn undo(tenant: &Tenant, mut action: AgentAction) -> Result<AgentAction, AgentError> {
    if action.status != ActionStatus::Applied
        || action.previous_value.is_none()
        || action.entity.is_none()
        || action.record_id.is_none()
    {
        return Err(AgentError::Decided);
    }
    let current = fingerprint(tenant, action.entity, action.record_id).await;
    if current.is_none() || current != action.applied_value {
        return Err(AgentError::Message(
            "This record changed after the assistant edited it.".to_owned(),
        ));
    }
    let previous = action.previous_value.as_deref().unwrap_or_default();
    let id = action.record_id.expect("record id");
    events::as_actor(Some(tenant.user_id), Source::Ai, async || match action.tool.as_str() {
        "move_deal" => {
            let stage_id: Uuid = previous
                .parse()
                .map_err(|_| laravel::abort_with(422, "Invalid previous stage."))?;
            deals::api_move_stage(tenant, id, stage_id).await.map(|_| ())
        }
        "update_deal" | "update_company" | "update_contact" => {
            let args: Value =
                serde_json::from_str(previous).map_err(|_| laravel::abort_with(422, "Invalid previous snapshot."))?;
            Box::pin(tools::run(tenant, &action.tool, args))
                .await
                .map(|_| ())
                .map_err(|e| laravel::abort_with(422, e))
        }
        _ => Err(laravel::abort_with(422, "This change cannot be undone.")),
    })
    .await?;

    let now = laravel::now().timestamp();
    tenant
        .scope(async || {
            update!(action {
                status: ActionStatus::Undone,
                decider_id: Some(tenant.user_id),
                decided_at: Some(now),
            })
            .await
        })
        .await?;
    Ok(action)
}

#[derive(Queueable)]
pub struct RunJob {
    pub workspace_id: Uuid,
    pub agent_id: Uuid,
}

#[job(name = "agents.run")]
impl RunJob {
    async fn handle(self) -> laravel::Result<()> {
        run_agent(self.workspace_id, self.agent_id).await
    }
}

pub async fn run_agent(workspace_id: Uuid, agent_id: Uuid) -> laravel::Result<()> {
    let Some(workspace) = Workspace::find(workspace_id).await? else {
        return Ok(());
    };
    if !workspace.is_available() {
        return Ok(());
    }
    let Some(mut agent) = tenancy::run(workspace_id, async || {
        Agent::query()
            .filter(Agent::workspace_id.eq(workspace_id) & Agent::id.eq(agent_id) & Agent::is_live())
            .first()
            .await
    })
    .await?
    else {
        return Ok(());
    };
    if !agent.enabled || !agent.kind.is_scheduled() || agent.event_trigger.is_some() {
        return Ok(());
    }
    if !matches!(agent.kind, AgentKind::Custom) {
        return builtins::run(&workspace, &agent).await;
    }

    let started = laravel::now().timestamp();
    let owner_id = agent.owner_id;
    let outcome = match owner_id {
        Some(uid) => match Tenant::for_member(workspace_id, uid).await? {
            Some(tenant) => {
                let user = User::find_or_fail(uid).await?;
                match converse_for(&tenant, &user, &agent.instructions, &[], Some(agent.id)).await {
                    Ok(reply) => {
                        let counts = action_counts(&reply.actions);
                        let notice = notifications::Notice::new(
                            format!("{} reports back", agent.name),
                            &reply.answer,
                            if counts[0] == 0 {
                                "/settings/agents"
                            } else {
                                "/suggestions"
                            },
                        );
                        notifications::settle(
                            notifications::deliver(&workspace, &user, notifications::Kind::AgentReport, notice).await,
                        );
                        Ok((reply.answer, counts))
                    }
                    Err(err) => Err(err.to_string()),
                }
            }
            None => Err("Agent owner is no longer a member.".to_owned()),
        },
        None => Err("This agent has no owner to act as.".to_owned()),
    };

    let finished = laravel::now().timestamp();
    tenancy::run(workspace_id, async || {
        let (status, summary, error, [proposed, applied]) = match &outcome {
            Ok((text, counts)) => (RunStatus::Done, Some(text.as_str()), None, *counts),
            Err(err) => (RunStatus::Failed, None, Some(err.as_str()), [0, 0]),
        };
        create!(AgentRun {
            workspace_id,
            agent_id: agent.id,
            user_id: owner_id,
            status,
            summary,
            error,
            proposed,
            applied,
            started_at: started,
            finished_at: finished,
        })
        .await?;
        update!(agent { last_run_at: finished }).await
    })
    .await
}

fn action_counts(actions: &[ActionView]) -> [i32; 2] {
    let proposed = actions
        .iter()
        .filter(|action| action.status == ActionStatus::Proposed)
        .count() as i32;
    let applied = actions
        .iter()
        .filter(|action| action.status == ActionStatus::Applied)
        .count() as i32;
    [proposed, applied]
}

fn next_run_for(agent: &Agent, timezone: &str) -> laravel::Result<Timestamp> {
    let local = laravel::now().in_tz(timezone)?;
    if agent.cadence == Cadence::Hourly {
        return Ok(local
            .date()
            .at(local.hour(), 0, 0, 0)
            .in_tz(timezone)?
            .plus(1.hours())
            .timestamp());
    }
    for offset in 0..=7 {
        let date = local.date().checked_add(offset.days())?;
        let weekday = i16::from(date.weekday().to_sunday_zero_offset());
        let allowed = match agent.cadence {
            Cadence::Weekdays => (1..=5).contains(&weekday),
            Cadence::Weekly => weekday == agent.run_weekday.unwrap_or(1) % 7,
            _ => true,
        };
        let at = date.at(agent.run_hour as i8, 0, 0, 0).in_tz(timezone)?.timestamp();
        if allowed && at > local.timestamp() {
            return Ok(at);
        }
    }
    Err(laravel::abort_with(
        422,
        "Set the hours and days when this agent should run.",
    ))
}

pub async fn run_due() -> laravel::Result<()> {
    let now = laravel::now().timestamp();
    for workspace in Workspace::all().await? {
        if !workspace.is_available() || !workspace.ai_enabled {
            continue;
        }
        let due = tenancy::run(workspace.id, async || {
            let mut agents = Agent::query()
                .filter(
                    Agent::workspace_id.eq(workspace.id)
                        & Agent::enabled.eq(true)
                        & Agent::is_live()
                        & Agent::event_trigger.is_null()
                        & (Agent::next_run_at.is_null() | Agent::next_run_at.le(now)),
                )
                .order_by(Agent::id)
                .lock_for_update()
                .get()
                .await?;
            let mut ready = Vec::new();
            for agent in agents.iter_mut().filter(|agent| agent.kind.is_scheduled()) {
                if agent.next_run_at.is_some() {
                    ready.push(agent.id);
                }
                let next = next_run_for(agent, &workspace.timezone)?;
                update!(agent { next_run_at: next }).await?;
            }
            Ok(ready)
        })
        .await?;
        for agent_id in due {
            RunJob {
                workspace_id: workspace.id,
                agent_id,
            }
            .dispatch()
            .await?;
        }
    }
    Ok(())
}

#[derive(Queueable)]
pub struct PrepJob {
    pub workspace_id: Uuid,
    pub agent_id: Uuid,
    pub activity_id: Uuid,
}

#[job(name = "agents.prep")]
impl PrepJob {
    async fn handle(self) -> laravel::Result<()> {
        prepare_meeting(self.workspace_id, self.agent_id, self.activity_id).await
    }
}

pub async fn prepare_meetings() -> laravel::Result<()> {
    let from = laravel::now().plus(20.minutes()).timestamp();
    let until = laravel::now().plus(40.minutes()).timestamp();
    for workspace in Workspace::all().await? {
        if !workspace.is_available() || !workspace.ai_enabled {
            continue;
        }
        let ws = workspace.id;
        let found: Option<(Uuid, Vec<Uuid>)> = tenancy::run(ws, async || {
            let Some(agent) = Agent::query()
                .filter(
                    Agent::workspace_id.eq(ws)
                        & Agent::kind.eq(AgentKind::Brief)
                        & Agent::enabled.eq(true)
                        & Agent::is_live(),
                )
                .first()
                .await?
            else {
                return Ok(None);
            };
            let meetings: Vec<Uuid> = db::query!(
                "SELECT id FROM activities
                 WHERE workspace_id = {ws} AND kind = 'meeting' AND deleted_at IS NULL
                   AND completed_at IS NULL AND assignee_id IS NOT NULL
                   AND due_at >= {from} AND due_at < {until}
                 ORDER BY due_at, id"
            )
            .select_as::<Uuid>()
            .await?;
            Ok(Some((agent.id, meetings)))
        })
        .await?;

        let Some((agent_id, meetings)) = found else {
            continue;
        };
        for activity_id in meetings {
            if !cache::add(&format!("agents:prep:{activity_id}"), true, 3.hours()).await? {
                continue;
            }
            let _ = (PrepJob {
                workspace_id: ws,
                agent_id,
                activity_id,
            })
            .dispatch()
            .await;
        }
    }
    Ok(())
}

#[derive(Deserialize)]
struct MeetingPrep {
    summary: String,
    #[serde(default)]
    points: Vec<String>,
    #[serde(default)]
    watch_out: Vec<String>,
}

pub async fn prepare_meeting(workspace_id: Uuid, agent_id: Uuid, activity_id: Uuid) -> laravel::Result<()> {
    let Some(workspace) = Workspace::find(workspace_id).await? else {
        return Ok(());
    };
    let loaded: Option<(Agent, Activity)> = tenancy::run(workspace_id, async || {
        let Some(agent) = Agent::query()
            .filter(Agent::workspace_id.eq(workspace_id) & Agent::id.eq(agent_id) & Agent::is_live())
            .first()
            .await?
        else {
            return Ok(None);
        };
        let Some(activity) = Activity::query()
            .filter(Activity::workspace_id.eq(workspace_id) & Activity::id.eq(activity_id) & Activity::is_live())
            .first()
            .await?
        else {
            return Ok(None);
        };
        Ok(Some((agent, activity)))
    })
    .await?;

    let Some((agent, activity)) = loaded else {
        return Ok(());
    };
    let Some(assignee_id) = activity.assignee_id else {
        return Ok(());
    };
    let Some(tenant) = Tenant::for_member(workspace_id, assignee_id).await? else {
        return Ok(());
    };
    let user = User::find_or_fail(assignee_id).await?;

    let target = activity
        .deal_id
        .map(|id| (Entity::Deal, id))
        .or_else(|| activity.contact_id.map(|id| (Entity::Contact, id)))
        .or_else(|| activity.company_id.map(|id| (Entity::Company, id)))
        .or_else(|| activity.partner_id.map(|id| (Entity::Partner, id)));

    let (about, path) = match target {
        Some((entity, id)) => {
            let brief = match ai::brief(&tenant, entity, id).await {
                Ok(text) => text,
                Err(_) => return Ok(()),
            };
            (brief, format!("/{}/{id}", entity.path()))
        }
        None => ("No record is linked to this meeting.".to_owned(), "/tasks".to_owned()),
    };

    let notes = activity.body.as_deref().unwrap_or("");
    let schema = json!({
        "type": "object",
        "additionalProperties": false,
        "required": ["summary", "points", "watch_out"],
        "properties": {
            "summary": { "type": "string" },
            "points": { "type": "array", "items": { "type": "string" } },
            "watch_out": { "type": "array", "items": { "type": "string" } }
        }
    });

    let call = Call {
        workspace_id,
        user_id: Some(user.id),
        feature: "meeting_prep".to_owned(),
        system: format!(
            "Prepare {} for a meeting that starts in about half an hour. Use only the data given.",
            user.name
        ),
        prompt: format!("Meeting: {}\nNotes: {notes}\n\n{about}", activity.subject),
        agent_id: Some(agent.id),
        agent_budget_minor: agent.budget_minor,
        agent_budget_currency: agent.currency.clone(),
        ..Default::default()
    };

    let prep: MeetingPrep = match ai::structured(call, schema).await {
        Ok((value, _)) => value,
        Err(AiError::OverBudget | AiError::Disabled | AiError::NotConfigured) => return Ok(()),
        Err(err) => return Err(explain(&err)),
    };

    let mut body = prep.summary;
    for point in prep.points {
        body.push_str("\n- ");
        body.push_str(&point);
    }
    for risk in prep.watch_out {
        body.push_str("\n! ");
        body.push_str(&risk);
    }

    let title: String = format!("Soon: {}", activity.subject).chars().take(256).collect();
    notifications::deliver(
        &workspace,
        &user,
        notifications::Kind::MeetingPrep,
        notifications::Notice::new(title, body, &path),
    )
    .await
}

pub fn explain(err: &AiError) -> laravel::Error {
    match err {
        AiError::NotConfigured
        | AiError::Disabled
        | AiError::OverBudget
        | AiError::Unpriced
        | AiError::NoEmbeddings => laravel::abort_with(422, err.to_string()),
        AiError::Refused => laravel::abort_with(422, err.to_string()),
        AiError::NoIdealCustomer | AiError::NoListener | AiError::Message(_) => {
            laravel::abort_with(422, err.to_string())
        }
        AiError::Provider { message, .. } => laravel::abort_with(502, message.clone()),
        AiError::App(inner) => laravel::abort_with(500, inner.to_string()),
    }
}
