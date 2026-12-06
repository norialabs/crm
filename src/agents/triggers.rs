use laravel::cache;
use laravel::event::{Event, listener};
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::queue::{Queueable, job};
use laravel::str::Uuid;

use super::converse_for;
use crate::events::{Happened, Source};
use crate::models::{AGENT_EVENT_TRIGGERS, Agent, AgentKind, AgentRun, RunStatus, User, Workspace};
use crate::tenancy::{self, Tenant};

#[listener]
pub async fn queue_event(event: Event<Happened>) -> laravel::Result<()> {
    if matches!(event.source, Source::Ai | Source::Automation) || !AGENT_EVENT_TRIGGERS.contains(&event.kind.as_str()) {
        return Ok(());
    }

    let workspace_id = event.workspace_id;
    let event = Happened {
        changes: Vec::new(),
        ..(*event).clone()
    };
    let agents = tenancy::run(workspace_id, async || {
        Agent::query()
            .filter(
                Agent::workspace_id.eq(workspace_id)
                    & Agent::kind.eq(AgentKind::Custom)
                    & Agent::event_trigger.eq(event.kind.as_str())
                    & Agent::enabled.eq(true)
                    & Agent::is_live(),
            )
            .order_by(Agent::id)
            .pluck(Agent::id)
            .await
    })
    .await?;
    for agent_id in agents {
        EventJob {
            agent_id,
            event: event.clone(),
        }
        .dispatch()
        .await?;
    }
    Ok(())
}

#[derive(Queueable)]
pub struct EventJob {
    agent_id: Uuid,
    event: Happened,
}

#[job(name = "agents.event")]
impl EventJob {
    async fn handle(self) -> laravel::Result<()> {
        let workspace_id = self.event.workspace_id;
        let Some(mut agent) = tenancy::run(workspace_id, async || {
            Agent::query()
                .filter(
                    Agent::workspace_id.eq(workspace_id)
                        & Agent::id.eq(self.agent_id)
                        & Agent::kind.eq(AgentKind::Custom)
                        & Agent::event_trigger.eq(self.event.kind.as_str())
                        & Agent::enabled.eq(true)
                        & Agent::is_live(),
                )
                .first()
                .await
        })
        .await?
        else {
            return Ok(());
        };
        let Some(user_id) = agent.owner_id else {
            return Ok(());
        };
        let Some(tenant) = Tenant::for_member(workspace_id, user_id).await? else {
            return Ok(());
        };
        let user = User::find_or_fail(user_id).await?;
        let key = format!("agent:event:{workspace_id}:{}:{}", agent.id, self.event.id);
        if !cache::add(&key, true, 7.days()).await? {
            return Ok(());
        }

        let started_at = laravel::now().timestamp();
        let visible = tenant.offers(self.event.entity)
            && tenant
                .scope(async || {
                    let table = self.event.entity.table();
                    let record_id = self.event.record_id;
                    crate::actions::records::sql(format!(
                    "SELECT EXISTS (SELECT 1 FROM {table} WHERE workspace_id = $1 AND id = $2 AND deleted_at IS NULL)"
                ))?.bind(workspace_id).bind(record_id).scalar::<bool>().await.map(|found| found.unwrap_or(false))
                })
                .await?;
        let (status, summary, error, [proposed, applied]) = if visible {
            let question = format!(
                "{}\n\nCRM event: {}. Record kind: {}. Record ID: {}.",
                agent.instructions,
                self.event.kind,
                self.event.entity.as_str(),
                self.event.record_id
            );
            match converse_for(&tenant, &user, &question, &[], Some(agent.id)).await {
                Ok(reply) => (
                    RunStatus::Done,
                    Some(reply.answer),
                    None,
                    super::action_counts(&reply.actions),
                ),
                Err(
                    err @ (crate::ai::AiError::OverBudget
                    | crate::ai::AiError::Disabled
                    | crate::ai::AiError::NotConfigured),
                ) => (RunStatus::Skipped, None, Some(err.to_string()), [0, 0]),
                Err(err) => (RunStatus::Failed, None, Some(err.to_string()), [0, 0]),
            }
        } else {
            (
                RunStatus::Skipped,
                Some("The triggering record is unavailable to this agent.".to_owned()),
                None,
                [0, 0],
            )
        };
        if status == RunStatus::Done {
            let workspace = Workspace::find_or_fail(workspace_id).await?;
            crate::notifications::settle(
                crate::notifications::deliver(
                    &workspace,
                    &user,
                    crate::notifications::Kind::AgentReport,
                    crate::notifications::Notice::new(
                        format!("{} reports back", agent.name),
                        summary.as_deref().unwrap_or(""),
                        if proposed == 0 {
                            "/settings/agents"
                        } else {
                            "/suggestions"
                        },
                    ),
                )
                .await,
            );
        }
        let finished_at = laravel::now().timestamp();
        tenancy::run(workspace_id, async || {
            create!(AgentRun {
                workspace_id,
                agent_id: agent.id,
                user_id,
                status,
                summary,
                error,
                proposed,
                applied,
                started_at,
                finished_at,
            })
            .await?;
            update!(agent {
                last_run_at: finished_at
            })
            .await
        })
        .await
    }
}
