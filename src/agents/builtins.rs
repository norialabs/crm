use laravel::db;
use laravel::event::{Event, listener};
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::queue::{Queueable, job};
use laravel::str::Uuid;
use laravel::time::Timestamp;
use serde::Deserialize;
use serde_json::json;

use super::{Policy, apply, converse_for, propose};
use crate::actions::leads::clip_text;
use crate::ai::{self, Call};
use crate::events::{Happened, Source};
use crate::http::handlers::records;
use crate::models::{
    ActionStatus, Activity, ActivityKind, Agent, AgentKind, AgentRun, ApprovalMode, Contact, Entity, Membership,
    Message, RunStatus, User, Workspace,
};
use crate::notifications::{self, Kind, Notice};
use crate::tenancy::{self, Tenant};

pub async fn run(workspace: &Workspace, agent: &Agent) -> laravel::Result<()> {
    let started = laravel::now().timestamp();
    if let Err(err) = ai::ready(workspace.id).await {
        return report(
            agent,
            agent.owner_id,
            started,
            RunStatus::Skipped,
            "",
            Some(&err.to_string()),
            [0, 0],
        )
        .await;
    }
    match agent.kind {
        AgentKind::Brief => brief_members(workspace, agent).await,
        AgentKind::Hygiene => hygiene(workspace, agent).await,
        _ => Ok(()),
    }
}

#[derive(Deserialize)]
struct Brief {
    headline: String,
    items: Vec<BriefItem>,
}

#[derive(Deserialize)]
struct BriefItem {
    text: String,
    path: String,
}

async fn brief_members(workspace: &Workspace, agent: &Agent) -> laravel::Result<()> {
    let workspace_id = workspace.id;
    let members = tenancy::run(workspace_id, async || {
        Membership::query()
            .filter(Membership::workspace_id.eq(workspace_id) & Membership::is_live())
            .order_by(Membership::user_id)
            .pluck(Membership::user_id)
            .await
    })
    .await?;
    for id in members {
        let Some(tenant) = Tenant::for_member(workspace_id, id).await? else {
            continue;
        };
        let user = User::find_or_fail(id).await?;
        let started = laravel::now().timestamp();
        match brief_for(&tenant, &user, workspace, agent).await {
            Ok(Some(summary)) => report(agent, Some(id), started, RunStatus::Done, &summary, None, [0, 0]).await?,
            Ok(None) => {}
            Err(err @ ai::AiError::OverBudget) => {
                return report(
                    agent,
                    Some(id),
                    started,
                    RunStatus::Skipped,
                    "",
                    Some(&err.to_string()),
                    [0, 0],
                )
                .await;
            }
            Err(err) => {
                report(
                    agent,
                    Some(id),
                    started,
                    RunStatus::Failed,
                    "",
                    Some(&err.to_string()),
                    [0, 0],
                )
                .await?
            }
        }
    }
    Ok(())
}

async fn brief_for(tenant: &Tenant, user: &User, workspace: &Workspace, agent: &Agent) -> ai::AiResult<Option<String>> {
    #[derive(db::FromRow, serde::Serialize)]
    struct Item {
        label: String,
        kind: String,
        path: String,
        details: Option<String>,
    }
    let workspace_id = tenant.workspace_id;
    let user_id = user.id;
    let local = laravel::now()
        .in_tz(&tenant.timezone)
        .map_err(|err| ai::AiError::Message(err.to_string()))?;
    let today = local.date();
    let end = local
        .tomorrow()
        .and_then(|date| date.start_of_day())
        .map_err(|err| ai::AiError::Message(err.to_string()))?
        .timestamp();
    let since = local.minus(30.days()).timestamp();
    let items = tenant.scope(async || db::query!(
        "SELECT label, kind, path, details FROM (
          SELECT a.subject label, a.kind, CASE WHEN a.deal_id IS NOT NULL THEN '/deals/'||a.deal_id
             WHEN a.contact_id IS NOT NULL THEN '/contacts/'||a.contact_id ELSE '/tasks' END path,
             a.due_at::text details
          FROM activities a WHERE a.workspace_id={workspace_id} AND a.assignee_id={user_id}
            AND a.deleted_at IS NULL AND a.completed_at IS NULL AND a.due_at < {end}
          UNION ALL
          SELECT d.title, 'at_risk', '/deals/'||d.id, d.health_reasons
          FROM deals d WHERE d.workspace_id={workspace_id} AND d.owner_id={user_id} AND d.deleted_at IS NULL
            AND d.status='open' AND (d.health_score < 60 OR d.expected_close_on < {today})
          UNION ALL
          SELECT c.first_name || coalesce(' ' || c.last_name, ''), 'waiting', '/contacts/'||c.id,
             coalesce(latest.subject,latest.snippet)
          FROM contacts c
          CROSS JOIN LATERAL (SELECT m.direction,m.subject,m.snippet FROM messages m
            WHERE m.workspace_id=c.workspace_id AND m.contact_id=c.id AND m.deleted_at IS NULL AND m.sent_at >= {since}
            ORDER BY m.sent_at DESC,m.id DESC LIMIT 1) latest
          WHERE c.workspace_id={workspace_id} AND c.owner_id={user_id} AND c.deleted_at IS NULL AND latest.direction='inbound'
         ) items LIMIT 60"
    ).select_as::<Item>().await).await?;
    if items.is_empty() {
        return Ok(None);
    }

    let (brief, _): (Brief, _) = ai::structured(Call {
        workspace_id, user_id: Some(user_id), feature: "brief".to_owned(),
        system: format!("Rank today's work: money at stake, customers waiting and promises due. Give at most six items. Copy paths exactly. {}", agent.instructions),
        prompt: json!({"person":user.name,"date":today,"items":items}).to_string(),
        agent_id: Some(agent.id), agent_budget_minor: agent.budget_minor, agent_budget_currency: agent.currency.clone(),
        ..Default::default()
    }, json!({"type":"object","additionalProperties":false,"required":["headline","items"],
        "properties":{"headline":{"type":"string"},"items":{"type":"array","items":{"type":"object","additionalProperties":false,
            "required":["text","path"],"properties":{"text":{"type":"string"},"path":{"type":"string"}}}}}})).await?;
    let path = brief
        .items
        .first()
        .filter(|first| items.iter().any(|item| item.path == first.path))
        .map_or("/", |item| item.path.as_str());
    let body = brief
        .items
        .iter()
        .take(6)
        .enumerate()
        .map(|(index, item)| format!("{}. {}", index + 1, item.text))
        .collect::<Vec<_>>()
        .join("\n");
    notifications::deliver(
        workspace,
        user,
        Kind::DailyBrief,
        Notice::new(clip_text(&format!("Today: {}", brief.headline), 256), &body, path),
    )
    .await?;
    Ok(Some(format!("{}\n{body}", brief.headline)))
}

async fn hygiene(workspace: &Workspace, agent: &Agent) -> laravel::Result<()> {
    let started = laravel::now().timestamp();
    let Some(owner) = agent.owner_id else {
        return Ok(());
    };
    let Some(tenant) = Tenant::for_member(workspace.id, owner).await? else {
        return Ok(());
    };
    let profile = User::find_or_fail(owner).await?;
    let mode = agent.change_mode.unwrap_or(Policy::for_workspace(workspace).change);
    let mut proposed = 0;
    let mut applied = 0;
    let mut candidates = Vec::new();
    for entity in [Entity::Company, Entity::Contact] {
        let matches = tenant
            .scope(async || records::duplicates(&tenant, entity).await)
            .await?;
        for pair in matches {
            candidates.push((
                "merge_records",
                format!("Review duplicate {}", pair.duplicate_name),
                json!({"entity":entity,"survivor_id":pair.survivor_id,"duplicate_id":pair.duplicate_id}),
            ));
        }
    }
    let workspace_id = workspace.id;
    let since = laravel::now().minus(45.days()).timestamp();
    let day = laravel::now().in_tz(&tenant.timezone)?.date().tomorrow()?;
    let due = format!("{day}T09:00");
    let enrich = tenant.scope(async || db::query!(
        "SELECT id FROM companies o WHERE workspace_id={workspace_id} AND deleted_at IS NULL AND nullif(website,'') IS NOT NULL
         AND (city IS NULL OR country IS NULL OR notes IS NULL OR notes NOT LIKE '%About: %')
         AND NOT EXISTS (SELECT 1 FROM agent_actions a WHERE a.workspace_id=o.workspace_id AND a.tool='enrich_company'
            AND a.arguments @> jsonb_build_object('company_id',o.id::text))
         ORDER BY created_at DESC,id LIMIT 5"
    ).select_as::<Uuid>().await).await?;
    for id in enrich {
        candidates.push((
            "enrich_company",
            "Fill in company details".to_owned(),
            json!({"company_id":id}),
        ));
    }
    let quiet = tenant.scope(async || db::query!(
        "SELECT id,title FROM deals d WHERE workspace_id={workspace_id} AND deleted_at IS NULL AND status='open' AND updated_at < {since}
         AND NOT EXISTS(SELECT 1 FROM activities a WHERE a.workspace_id=d.workspace_id AND a.deal_id=d.id AND a.deleted_at IS NULL
            AND (a.created_at >= {since} OR (a.completed_at IS NULL AND a.due_at >= now())))
         AND NOT EXISTS(SELECT 1 FROM messages m WHERE m.workspace_id=d.workspace_id AND m.deal_id=d.id AND m.sent_at >= {since})
         ORDER BY base_value_minor DESC,id LIMIT 10"
    ).select_as::<(Uuid,String)>().await).await?;
    for (id, title) in quiet {
        let title = clip_text(&format!("Check in on {title}, or close it"), 256);
        candidates.push((
            "create_task",
            title.clone(),
            json!({"entity":"deal","id":id,"subject":title,"due":due}),
        ));
    }
    let bounced = laravel::now().minus(90.days()).timestamp();
    let delivery = tenant.scope(async || db::query!(
        "SELECT 'contact'::text, id, 'invalid phone'::text FROM contacts WHERE workspace_id={workspace_id} AND deleted_at IS NULL
           AND phone IS NOT NULL AND regexp_replace(phone,'[ ().-]','','g') !~ '^(\\+[1-9]|00[1-9])[0-9]{{7,14}}$'
         UNION ALL
         SELECT 'company', id, 'invalid phone' FROM companies WHERE workspace_id={workspace_id} AND deleted_at IS NULL
           AND phone IS NOT NULL AND regexp_replace(phone,'[ ().-]','','g') !~ '^(\\+[1-9]|00[1-9])[0-9]{{7,14}}$'
         UNION ALL
         SELECT 'contact', c.id, 'bounced email' FROM contacts c
           WHERE c.workspace_id={workspace_id} AND c.deleted_at IS NULL AND EXISTS (
             SELECT 1 FROM messages m WHERE m.workspace_id=c.workspace_id AND m.contact_id=c.id AND m.channel='email'
             AND m.direction='outbound' AND m.status='failed' AND m.deleted_at IS NULL AND m.sent_at>={bounced}
             AND lower(m.to_addresses)=lower(c.email) AND (m.error ILIKE '%bounce%' OR m.error ILIKE '%mailbox not found%'))"
    ).select_as::<(String,Uuid,String)>().await).await?;
    for (entity, id, problem) in delivery {
        let title = format!("Check {problem}");
        candidates.push((
            "create_task",
            title.clone(),
            json!({"entity":entity,"id":id,"subject":title,"due":due}),
        ));
    }

    let mut found = 0;
    for (tool, subject, args) in candidates {
        let mut match_args = args.clone();
        if let Some(object) = match_args.as_object_mut() {
            object.remove("due");
        }
        let duplicate = tenant
            .scope(async || {
                db::query!(
                    "SELECT EXISTS (SELECT 1 FROM agent_actions WHERE workspace_id={workspace_id} AND tool={tool}
                AND arguments @> {match_args}::jsonb)"
                )
                .scalar::<bool>()
                .await
            })
            .await?
            .unwrap_or(false);
        if duplicate {
            continue;
        }
        found += 1;
        if mode == ApprovalMode::Suggest {
            continue;
        }
        let action = propose(&tenant, tool, &args, &subject, Some(agent.id))
            .await
            .map_err(|err| laravel::abort_with(422, err))?;
        if mode == ApprovalMode::Do && tool != "merge_records" {
            let action = apply(&tenant, action)
                .await
                .map_err(|err| laravel::abort_with(422, err.to_string()))?;
            applied += i32::from(action.status == ActionStatus::Applied);
        } else {
            proposed += 1;
        }
    }
    let summary = format!("Found {found} new duplicate, enrichment, follow-up or delivery issues.");
    report(
        agent,
        Some(owner),
        started,
        RunStatus::Done,
        &summary,
        None,
        [proposed, applied],
    )
    .await?;
    if proposed > 0 {
        notifications::deliver(
            workspace,
            &profile,
            Kind::AgentReport,
            Notice::new("Data hygiene suggestions", &summary, "/suggestions"),
        )
        .await?;
    }
    Ok(())
}

async fn report(
    agent: &Agent,
    user_id: Option<Uuid>,
    started_at: Timestamp,
    status: RunStatus,
    summary: &str,
    error: Option<&str>,
    [proposed, applied]: [i32; 2],
) -> laravel::Result<()> {
    tenancy::run(agent.workspace_id, async || {
        let finished_at = laravel::now().timestamp();
        create!(AgentRun {
            workspace_id: agent.workspace_id,
            agent_id: agent.id,
            user_id,
            status,
            summary: (!summary.is_empty()).then(|| clip_text(summary, 4000)),
            error: error.map(|err| clip_text(err, 1024)),
            proposed,
            applied,
            started_at,
            finished_at,
        })
        .await?;
        let mut agent = agent.clone();
        update!(agent {
            last_run_at: finished_at
        })
        .await
    })
    .await
}

#[listener]
pub async fn queue_capture(event: Event<Happened>) -> laravel::Result<()> {
    if !matches!(
        event.kind.as_str(),
        "message.received" | "message.sent" | "activity.created" | "activity.transcribed"
    ) || matches!(event.source, Source::Ai | Source::Automation | Source::Import)
    {
        return Ok(());
    }
    if capture_agent(event.workspace_id).await?.is_some() {
        Capture {
            workspace_id: event.workspace_id,
            entity: event.entity,
            id: event.record_id,
        }
        .dispatch()
        .await?;
    }
    Ok(())
}

async fn capture_agent(workspace_id: Uuid) -> laravel::Result<Option<Agent>> {
    tenancy::run(workspace_id, async || {
        Agent::query()
            .filter(
                Agent::workspace_id.eq(workspace_id)
                    & Agent::kind.eq(AgentKind::Capture)
                    & Agent::enabled.eq(true)
                    & Agent::is_live(),
            )
            .first()
            .await
    })
    .await
}

#[derive(Queueable)]
struct Capture {
    workspace_id: Uuid,
    entity: Entity,
    id: Uuid,
}

struct Captured {
    text: String,
    actor_id: Option<Uuid>,
    link: Option<(Entity, Uuid)>,
}

#[job(name = "agents.capture")]
impl Capture {
    async fn handle(self) -> laravel::Result<()> {
        let workspace_id = self.workspace_id;
        let Some(agent) = capture_agent(workspace_id).await? else {
            return Ok(());
        };
        if ai::ready(workspace_id).await.is_err() {
            return Ok(());
        }
        let Some(item) = tenancy::run(workspace_id, async || self.item().await).await? else {
            return Ok(());
        };
        let Some(id) = item.actor_id.or(agent.owner_id) else {
            return Ok(());
        };
        let tenant = match Tenant::for_member(workspace_id, id).await? {
            Some(tenant) => tenant,
            None => match agent.owner_id {
                Some(id) => match Tenant::for_member(workspace_id, id).await? {
                    Some(tenant) => tenant,
                    None => return Ok(()),
                },
                None => return Ok(()),
            },
        };
        if !laravel::cache::add(&format!("agents:capture:{workspace_id}:{}", self.id), true, 1.days()).await? {
            return Ok(());
        }
        let user = User::find_or_fail(tenant.user_id).await?;
        let started = laravel::now().timestamp();
        let known = match item.link {
            Some((entity, id)) if tenant.offers(entity) => tenant
                .scope(async || ai::brief(&tenant, entity, id).await)
                .await
                .unwrap_or_default(),
            _ => String::new(),
        };
        let prompt = format!(
            "Capture clear changes from this item. Search first to avoid duplicates. Use tasks for promises, deals for buying intent, and update existing records when supported. Never send anything or invent details. {}\n\n<item>\n{}\n</item>\n\nExisting record:\n{}",
            agent.instructions,
            clip_text(&item.text, 12000),
            known
        );
        match converse_for(&tenant, &user, &prompt, &[], Some(agent.id)).await {
            Ok(reply) if !reply.actions.is_empty() => {
                report(
                    &agent,
                    Some(user.id),
                    started,
                    RunStatus::Done,
                    &reply.answer,
                    None,
                    super::action_counts(&reply.actions),
                )
                .await
            }
            Ok(_) => Ok(()),
            Err(err) => {
                report(
                    &agent,
                    Some(user.id),
                    started,
                    RunStatus::Failed,
                    "",
                    Some(&err.to_string()),
                    [0, 0],
                )
                .await
            }
        }
    }
}

impl Capture {
    async fn item(&self) -> laravel::Result<Option<Captured>> {
        let workspace_id = self.workspace_id;
        if self.entity == Entity::Message {
            let Some(message) = Message::query()
                .filter(Message::workspace_id.eq(workspace_id) & Message::id.eq(self.id) & Message::is_live())
                .first()
                .await?
            else {
                return Ok(None);
            };
            let from = message.from_address.as_deref().unwrap_or_default().to_ascii_lowercase();
            if message.ai_intent.as_deref() == Some("spam")
                || [
                    "noreply",
                    "no-reply",
                    "donotreply",
                    "do-not-reply",
                    "mailer-daemon",
                    "postmaster",
                    "notifications@",
                    "bounce",
                ]
                .iter()
                .any(|word| from.contains(word))
            {
                return Ok(None);
            }
            let subject = message.subject.as_deref().unwrap_or_default();
            let body = message
                .body_text
                .as_deref()
                .or(message.snippet.as_deref())
                .unwrap_or_default();
            if subject.trim().chars().count() + body.trim().chars().count() < 20 {
                return Ok(None);
            }
            let owner = match message.contact_id {
                Some(id) if message.user_id.is_none() => Contact::query()
                    .filter(Contact::workspace_id.eq(workspace_id) & Contact::id.eq(id) & Contact::is_live())
                    .first()
                    .await?
                    .and_then(|contact| contact.owner_id),
                _ => None,
            };
            let link = message
                .deal_id
                .map(|id| (Entity::Deal, id))
                .or_else(|| message.contact_id.map(|id| (Entity::Contact, id)));
            return Ok(Some(Captured {
                text: format!(
                    "{} {} from {}\nSubject: {subject}\n\n{body}",
                    message.direction,
                    message.channel.as_str(),
                    from
                ),
                actor_id: message.user_id.or(owner),
                link,
            }));
        }
        let Some(activity) = Activity::query()
            .filter(
                Activity::workspace_id.eq(workspace_id)
                    & Activity::id.eq(self.id)
                    & Activity::is_live()
                    & Activity::kind.ne(ActivityKind::Task),
            )
            .first()
            .await?
        else {
            return Ok(None);
        };
        let body = activity.body.as_deref().unwrap_or_default();
        if activity.subject.trim().chars().count() + body.trim().chars().count() < 20 {
            return Ok(None);
        }
        let link = activity
            .deal_id
            .map(|id| (Entity::Deal, id))
            .or_else(|| activity.contact_id.map(|id| (Entity::Contact, id)))
            .or_else(|| activity.company_id.map(|id| (Entity::Company, id)));
        Ok(Some(Captured {
            text: format!("{}\n\n{body}", activity.subject),
            actor_id: Some(activity.creator_id),
            link,
        }))
    }
}
