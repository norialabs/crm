use std::collections::BTreeMap;

use laravel::cache;
use laravel::db;
use laravel::event::{Event, listener};
use laravel::mail;
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::queue::{self, Attempt, Queueable, job};
use laravel::str::Uuid;

use super::{Subject, enroll};
use crate::actions::{deals, leads::clip_text};
use crate::events::{self, Change, Happened, Source};
use crate::http::handlers::{lookups, messages::outbound, records};
use crate::mail::NoticeEmail;
use crate::models::{
    AUTOMATION_TRIGGERS, Activity, ActivityKind, AlertTopic, Automation, AutomationAction, AutomationCondition,
    AutomationRun, Channel, Company, Contact, Deal, Entity, Message, MessageStatus, Partner, PipelineStage, User,
    Workspace,
};
use crate::notifications;
use crate::telegram::TelegramMessage;
use crate::tenancy::{self, Tenant};

pub const SUPPORTED_ACTIONS: [&str; 11] = [
    "create_task",
    "send_email",
    "send_whatsapp",
    "send_sms",
    "notify_owner",
    "notify_team",
    "assign_owner",
    "add_tag",
    "set_stage",
    "set_field",
    "enroll_sequence",
];

#[listener]
pub async fn dispatch(event: Event<Happened>) -> laravel::Result<()> {
    if event.source == Source::Automation || !AUTOMATION_TRIGGERS.contains(&event.kind.as_str()) {
        return Ok(());
    }
    let workspace_id = event.workspace_id;
    let rules = tenancy::run(workspace_id, async || {
        Automation::query()
            .filter(Automation::workspace_id.eq(workspace_id) & Automation::is_live())
            .filter(Automation::trigger.eq(&event.kind) & Automation::active.eq(true))
            .order_by(Automation::created_at)
            .get()
            .await
    })
    .await?;
    for rule in rules {
        queue::dispatch(RunRule {
            automation_id: rule.id,
            event: (*event).clone(),
        })
        .await?;
    }
    Ok(())
}

#[derive(Queueable)]
pub struct RunRule {
    pub automation_id: Uuid,
    pub event: Happened,
}

#[job(name = "automations.run", tries = 3, backoff = [30.seconds(), 5.minutes()], timeout = 4.minutes())]
impl RunRule {
    async fn handle(self, attempt: &Attempt) -> laravel::Result<()> {
        let key = format!("automation:{}:{}", self.automation_id, self.event.id);
        if cache::lock(&key, 5.minutes())?
            .get(async || Box::pin(self.evaluate()).await)
            .await?
            .is_none()
        {
            attempt.release(2.minutes());
        }
        Ok(())
    }
}

impl RunRule {
    async fn evaluate(&self) -> laravel::Result<()> {
        let workspace = self.event.workspace_id;
        let rule = tenancy::run(workspace, async || {
            if self.recorded().await? {
                return Ok(None);
            }
            definition(workspace, self.automation_id).first().await
        })
        .await?;
        let Some(rule) = rule.filter(|rule| rule.trigger == self.event.kind) else {
            return Ok(());
        };
        let Some(actor) = Tenant::for_member(workspace, rule.creator_id).await? else {
            return self
                .record(
                    "failed",
                    Some("The automation creator is no longer a workspace member."),
                )
                .await;
        };
        let prepared = actor
            .scope(async || {
                let mut subject = match Subject::resolve(&actor, self.event.entity, self.event.record_id).await {
                    Ok(subject) => subject,
                    Err(error) if error.status() == StatusCode::NOT_FOUND => return Ok(Evaluation::Unavailable),
                    Err(error) => return Err(error),
                };
                if self.event.kind.starts_with("call.") {
                    for change in &self.event.changes {
                        if let Some(after) = &change.after {
                            subject.fields.insert(change.field.clone(), after.clone());
                        }
                    }
                }
                let conditions = AutomationCondition::query()
                    .filter(
                        AutomationCondition::workspace_id.eq(workspace)
                            & AutomationCondition::automation_id.eq(rule.id),
                    )
                    .order_by(AutomationCondition::position)
                    .get()
                    .await?;
                if let Some(reason) = mismatch(&subject, &self.event.changes, &conditions) {
                    return Ok(Evaluation::Skipped(reason));
                }
                let actions = AutomationAction::query()
                    .filter(AutomationAction::workspace_id.eq(workspace) & AutomationAction::automation_id.eq(rule.id))
                    .order_by(AutomationAction::position)
                    .order_by(AutomationAction::id)
                    .get()
                    .await?;
                Ok(Evaluation::Actions(actions))
            })
            .await?;
        let actions = match prepared {
            Evaluation::Unavailable => {
                return self
                    .record("skipped", Some("The triggering record is no longer visible."))
                    .await;
            }
            Evaluation::Skipped(ref reason) => return self.record("skipped", Some(reason)).await,
            Evaluation::Actions(actions) => actions,
        };
        let mut failures = Vec::new();
        for action in actions {
            let job = RunAction {
                workspace_id: workspace,
                automation_id: rule.id,
                action_id: action.id,
                event_id: self.event.id,
                entity: self.event.entity,
                record_id: self.event.record_id,
            };
            if action.delay_minutes > 0 {
                queue::dispatch(job)
                    .delay(i64::from(action.delay_minutes).minutes())
                    .await?;
            } else if let Err(error) = Box::pin(job.run()).await {
                failures.push(format!("{}: {error}", action.kind));
            }
        }
        if failures.is_empty() {
            self.record("succeeded", None).await
        } else {
            self.record("failed", Some(&failures.join(" · "))).await
        }
    }
}

enum Evaluation {
    Unavailable,
    Skipped(String),
    Actions(Vec<AutomationAction>),
}

impl RunRule {
    async fn recorded(&self) -> laravel::Result<bool> {
        AutomationRun::query()
            .filter(
                AutomationRun::workspace_id.eq(self.event.workspace_id)
                    & AutomationRun::automation_id.eq(self.automation_id),
            )
            .filter(AutomationRun::record_event_id.eq(self.event.id))
            .exists()
            .await
    }

    async fn record(&self, status: &str, detail: Option<&str>) -> laravel::Result<()> {
        let workspace_id = self.event.workspace_id;
        tenancy::run(workspace_id, async || {
            let mut rule = Automation::query()
                .filter(Automation::workspace_id.eq(workspace_id) & Automation::id.eq(self.automation_id))
                .lock_for_update()
                .first_or_fail()
                .await?;
            if self.recorded().await? {
                return Ok(());
            }
            create!(AutomationRun {
                workspace_id,
                automation_id: rule.id,
                record_event_id: self.event.id,
                entity: self.event.entity,
                record_id: self.event.record_id,
                status,
                detail: detail.map(|value| clip_text(value, 1024)),
                ran_at: laravel::now(),
            })
            .await?;
            if status != "skipped" {
                update!(rule {
                    run_count: rule.run_count.saturating_add(1),
                    last_run_at: laravel::now()
                })
                .await?;
            }
            Ok(())
        })
        .await
    }
}

#[derive(Queueable)]
pub struct RunAction {
    pub workspace_id: Uuid,
    pub automation_id: Uuid,
    pub action_id: Uuid,
    pub event_id: Uuid,
    pub entity: Entity,
    pub record_id: Uuid,
}

#[job(name = "automations.action", tries = 3, backoff = [1.minutes(), 10.minutes()])]
impl RunAction {
    async fn handle(self, attempt: &Attempt) -> laravel::Result<()> {
        match Box::pin(self.run()).await {
            Err(error) if error.status() == StatusCode::FAILED_DEPENDENCY => {
                attempt.fail(error);
                Ok(())
            }
            outcome => outcome,
        }
    }
}

impl RunAction {
    async fn run(&self) -> laravel::Result<()> {
        let workspace_id = self.workspace_id;
        let Some(rule) = tenancy::run(workspace_id, async || {
            definition(workspace_id, self.automation_id).first().await
        })
        .await?
        else {
            return Ok(());
        };
        let Some(actor) = Tenant::for_member(workspace_id, rule.creator_id).await? else {
            return Err(laravel::abort_with(
                422,
                "The automation creator is no longer a workspace member.",
            ));
        };
        events::as_actor(Some(actor.user_id), Source::Automation, async || {
            let message = actor
                .scope(async || {
                    actor.lock_actor().await?;
                    let Some(rule) = definition(workspace_id, self.automation_id)
                        .lock_for_update()
                        .first()
                        .await?
                    else {
                        return Ok(None);
                    };
                    let Some(action) = AutomationAction::query()
                        .filter(
                            AutomationAction::workspace_id.eq(workspace_id)
                                & AutomationAction::automation_id.eq(rule.id),
                        )
                        .filter(AutomationAction::id.eq(self.action_id))
                        .first()
                        .await?
                    else {
                        return Ok(None);
                    };
                    let event_id = self.event_id;
                    let action_id = action.id;
                    let claim = db::query!(
                        "INSERT INTO automation_action_receipts (workspace_id, record_event_id, action_id)
                    VALUES ({workspace_id}, {event_id}, {action_id}) ON CONFLICT DO NOTHING RETURNING action_id"
                    )
                    .scalar::<Uuid>()
                    .await?;
                    if claim.is_none() {
                        return Ok(None);
                    }
                    let subject = Subject::resolve(&actor, self.entity, self.record_id).await?;
                    Box::pin(perform(&actor, &rule, &action, &subject)).await
                })
                .await?;
            if let Some((tenant, sender, message)) = message {
                let result = events::as_actor(Some(sender.id), Source::Automation, async || {
                    outbound::send_prepared(&tenant, &sender, message).await
                })
                .await?;
                if result.status == MessageStatus::Failed {
                    return Err(laravel::abort_with(
                        424,
                        "The provider could not deliver the automation message.",
                    ));
                }
            }
            Ok(())
        })
        .await
    }
}

fn definition(workspace_id: Uuid, id: Uuid) -> db::Builder<Automation> {
    Automation::query()
        .filter(Automation::workspace_id.eq(workspace_id) & Automation::id.eq(id))
        .filter(Automation::is_live() & Automation::active.eq(true))
}

fn mismatch(subject: &Subject, changes: &[Change], conditions: &[AutomationCondition]) -> Option<String> {
    for condition in conditions {
        let field = condition.field.trim();
        let actual = if field.contains('.') {
            subject.values.get(field)
        } else {
            subject.fields.get(field)
        };
        let actual = actual.map_or("", String::as_str);
        let expected = condition.value.as_deref().unwrap_or("").trim();
        let changed = changes.iter().find(|change| change.field == field);
        let same = |left: &str, right: &str| left.to_lowercase() == right.to_lowercase();
        let passed = match condition.operator.as_str() {
            "equals" => same(actual, expected),
            "not_equals" => !same(actual, expected),
            "contains" => actual.to_lowercase().contains(&expected.to_lowercase()),
            "greater_than" | "less_than" => actual
                .parse::<f64>()
                .ok()
                .zip(expected.parse::<f64>().ok())
                .is_some_and(|(left, right)| {
                    if condition.operator == "greater_than" {
                        left > right
                    } else {
                        left < right
                    }
                }),
            "is_set" => !actual.is_empty(),
            "is_not_set" => actual.is_empty(),
            "changed" => changed.is_some(),
            "changed_to" => changed.is_some_and(|change| same(change.after.as_deref().unwrap_or(""), expected)),
            _ => false,
        };
        if !passed {
            return Some(format!("{field} {} {expected} did not hold", condition.operator));
        }
    }
    None
}

fn problem(message: &str) -> laravel::Error {
    laravel::abort_with(422, message)
}

async fn perform(
    actor: &Tenant,
    rule: &Automation,
    action: &AutomationAction,
    subject: &Subject,
) -> laravel::Result<Option<(Tenant, User, Message)>> {
    let workspace_id = actor.workspace_id;
    let title = subject.fill(action.subject.as_deref().unwrap_or(""));
    let body = subject.fill(action.body.as_deref().unwrap_or(""));
    let field_value = subject.fill(action.value.as_deref().unwrap_or(""));
    match action.kind.as_str() {
        "create_task" => {
            let assignee = action.assignee_id.or(subject.owner_id);
            lookups::ensure_member(actor, assignee, "assignee").await?;
            create!(Activity {
                workspace_id,
                kind: ActivityKind::Task,
                subject: if title.trim().is_empty() {
                    "Follow up".to_owned()
                } else {
                    clip_text(&title, 256)
                },
                body,
                due_at: laravel::now().plus(i64::from(action.due_in_days.unwrap_or(1)).days()),
                assignee_id: assignee,
                creator_id: actor.user_id,
                deal_id: subject.deal_id,
                contact_id: subject.contact_id,
                company_id: subject.company_id,
                partner_id: subject.partner_id,
            })
            .await?;
        }
        "send_email" | "send_whatsapp" | "send_sms" => {
            let id = subject
                .contact_id
                .ok_or_else(|| problem("The record has no contact."))?;
            let channel = match action.kind.as_str() {
                "send_email" => Channel::Email,
                "send_whatsapp" => Channel::Whatsapp,
                _ => Channel::Sms,
            };
            let form = outbound::Outgoing {
                channel,
                to: None,
                subject: Some(title),
                body,
            };
            let sender_id = subject.owner_id.unwrap_or(actor.user_id);
            let tenant = Tenant::for_member(workspace_id, sender_id)
                .await?
                .ok_or_else(|| problem("The message sender is no longer a workspace member."))?;
            let sender = User::find_or_fail(sender_id).await?;
            let message = events::as_actor(Some(sender_id), Source::Automation, async || {
                tenant
                    .scope(async || {
                        outbound::prepare(&tenant, &sender, Entity::Contact, id, &form, true, subject.deal_id).await
                    })
                    .await
            })
            .await?;
            return Ok(Some((tenant, sender, message)));
        }
        "notify_owner" => {
            let owner_id = subject.owner_id.ok_or_else(|| problem("The record has no owner."))?;
            lookups::ensure_member(actor, Some(owner_id), "owner").await?;
            let owner = User::find_or_fail(owner_id).await?;
            mail::to(&owner)
                .queue(NoticeEmail {
                    name: owner.name.clone(),
                    title: if title.is_empty() {
                        rule.name.clone()
                    } else {
                        clip_text(&title, 200)
                    },
                    body,
                    workspace: actor.name.clone(),
                    url: laravel::url::to(&format!("/{}/{}", subject.entity.path(), subject.id)),
                })
                .await?;
        }
        "notify_team" => {
            let workspace = Workspace::find_or_fail(workspace_id).await?;
            notifications::alert(
                &workspace,
                AlertTopic::Automations,
                TelegramMessage::titled("⚙️", &rule.name).line(&title).line(&body),
            )
            .await?;
        }
        "assign_owner" => {
            let id = action.assignee_id.ok_or_else(|| problem("Choose an assignee."))?;
            lookups::ensure_member(actor, Some(id), "assignee").await?;
            assign(workspace_id, subject, id).await?;
        }
        "add_tag" => {
            let id = action
                .tag_id
                .filter(|_| subject.entity.is_linkable())
                .ok_or_else(|| problem("Choose a tag for a CRM record."))?;
            let mut wanted: Vec<_> = records::record_tags(actor, subject.entity, subject.id)
                .await?
                .into_iter()
                .map(|tag| tag.id)
                .collect();
            if !wanted.contains(&id) {
                wanted.push(id);
                records::set_tags(actor, subject.entity, subject.id, &wanted).await?;
            }
        }
        "set_stage" => {
            let id = subject.deal_id.ok_or_else(|| problem("Choose a deal."))?;
            let stage_id = action.stage_id.ok_or_else(|| problem("Choose a stage."))?;
            let Some(deal) = Deal::query()
                .filter(Deal::workspace_id.eq(workspace_id) & Deal::id.eq(id) & Deal::is_open())
                .lock_for_update()
                .first()
                .await?
            else {
                return Ok(None);
            };
            let stage = PipelineStage::query()
                .filter(PipelineStage::workspace_id.eq(workspace_id) & PipelineStage::id.eq(stage_id))
                .filter(PipelineStage::is_active())
                .first_or_fail()
                .await?;
            deals::move_to_stage(deal, &stage, actor.user_id).await?;
        }
        "set_field" => {
            let key = action
                .field
                .as_deref()
                .filter(|_| subject.entity.is_linkable())
                .ok_or_else(|| problem("Choose a field for a CRM record."))?;
            let field = records::active_fields(actor, subject.entity, None)
                .await?
                .into_iter()
                .find(|field| field.key == key)
                .ok_or_else(|| problem("The selected field is no longer active."))?;
            let values = BTreeMap::from([(field.id.to_string(), vec![field_value])]);
            records::save_values(actor, subject.entity, subject.id, &values).await?;
        }
        "enroll_sequence" => {
            let contact = subject
                .contact_id
                .ok_or_else(|| problem("The record has no contact."))?;
            let sequence = action.sequence_id.ok_or_else(|| problem("Choose a sequence."))?;
            enroll(actor, sequence, contact, subject.deal_id).await?;
        }
        _ => return Err(problem("This action requires an unavailable runtime.")),
    }
    Ok(None)
}

async fn assign(workspace: Uuid, subject: &Subject, owner: Uuid) -> laravel::Result<()> {
    macro_rules! assign {
        ($model:ident, $column:ident) => {{
            let mut row = $model::query()
                .filter($model::workspace_id.eq(workspace) & $model::id.eq(subject.id))
                .filter($model::is_live())
                .lock_for_update()
                .first_or_fail()
                .await?;
            update!(row { $column: owner }).await
        }};
    }
    match subject.entity {
        Entity::Deal => assign!(Deal, owner_id),
        Entity::Contact => assign!(Contact, owner_id),
        Entity::Company => assign!(Company, owner_id),
        Entity::Partner => assign!(Partner, owner_id),
        Entity::Activity => assign!(Activity, assignee_id),
        _ => Err(problem("This type of record cannot be assigned.")),
    }
}

pub async fn detect_stalled() -> laravel::Result<()> {
    for workspace in Workspace::all().await?.into_iter().filter(Workspace::is_available) {
        let workspace_id = workspace.id;
        let now = laravel::now().timestamp();
        tenancy::run(workspace_id, async || {
            let deals = db::query!(
                "UPDATE deals SET rot_alerted_at = {now}
                WHERE (workspace_id, id) IN (SELECT d.workspace_id, d.id FROM deals d
                    JOIN pipeline_stages s ON s.workspace_id = d.workspace_id AND s.id = d.pipeline_stage_id
                    WHERE d.workspace_id = {workspace_id} AND d.deleted_at IS NULL AND d.status = 'open'
                        AND d.rot_alerted_at IS NULL AND d.stage_entered_at + make_interval(days => s.rot_days) < {now}
                    ORDER BY d.stage_entered_at LIMIT 500 FOR UPDATE OF d SKIP LOCKED)
                RETURNING id"
            )
            .select_as::<(Uuid,)>()
            .await?;
            for (id,) in deals {
                events::record(workspace_id, Entity::Deal, id, "rotting", Vec::new()).await?;
            }
            let tasks = db::query!(
                "UPDATE activities SET overdue_alerted_at = {now}
                WHERE (workspace_id, id) IN (SELECT workspace_id, id FROM activities
                    WHERE workspace_id = {workspace_id} AND deleted_at IS NULL AND completed_at IS NULL
                        AND due_at < {now} AND overdue_alerted_at IS NULL
                    ORDER BY due_at LIMIT 500 FOR UPDATE SKIP LOCKED)
                RETURNING id"
            )
            .select_as::<(Uuid,)>()
            .await?;
            for (id,) in tasks {
                events::record(workspace_id, Entity::Activity, id, "overdue", Vec::new()).await?;
            }
            Ok(())
        })
        .await?;
    }
    Ok(())
}

#[listener]
pub async fn notify_stalled(event: Event<Happened>) -> laravel::Result<()> {
    match event.kind.as_str() {
        "deal.rotting" => notifications::deal_stalled(event.workspace_id, event.record_id).await,
        "activity.overdue" => notifications::task_overdue(event.workspace_id, event.record_id).await,
        _ => Ok(()),
    }
}
