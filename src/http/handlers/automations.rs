use laravel::str::Uuid;

use crate::models::{Sequence, SequenceEnrollment};
use crate::tenancy::Tenant;

pub async fn for_contact(
    tenant: &Tenant,
    contact_id: Uuid,
) -> laravel::Result<(Vec<Sequence>, Vec<SequenceEnrollment>)> {
    let sequences = Sequence::query()
        .filter(Sequence::workspace_id.eq(tenant.workspace_id) & Sequence::is_live())
        .filter(Sequence::active.eq(true))
        .order_by(Sequence::name)
        .get()
        .await?;

    let enrollments = SequenceEnrollment::query()
        .with(SequenceEnrollment::sequence)
        .filter(
            SequenceEnrollment::workspace_id.eq(tenant.workspace_id) & SequenceEnrollment::contact_id.eq(contact_id),
        )
        .order_by(SequenceEnrollment::created_at.desc())
        .get()
        .await?;

    Ok((sequences, enrollments))
}

use laravel::db::{self, FromRow};
use laravel::inertia::{self, Page, props};
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::time::Timestamp;
use laravel::validation::invalid;
use serde::{Deserialize, Serialize};

use crate::automations as engine;
use crate::http::handlers::{accounts, lookups, records};
use crate::models::{
    ACTION_KINDS, AUTOMATION_TRIGGERS, Automation, AutomationAction, AutomationCondition, AutomationRun,
    CONDITION_OPERATORS, Deal, Entity, PipelineStage, SequenceStep, Tag,
};

#[derive(Serialize, FromRow)]
struct Count {
    sequence_id: Uuid,
    status: String,
    total: i64,
}

pub async fn index(tenant: Tenant) -> laravel::Result<Page> {
    let data = tenant
        .scope(async || {
            let workspace_id = tenant.workspace_id;
            let automations = rules(&tenant)
                .with((
                    Automation::conditions.query(|query| query.order_by(AutomationCondition::position)),
                    Automation::actions.query(|query| query.order_by(AutomationAction::position)),
                ))
                .order_by(Automation::created_at)
                .get()
                .await?;
            let runs = AutomationRun::query()
                .filter(AutomationRun::workspace_id.eq(workspace_id))
                .order_by(AutomationRun::ran_at.desc())
                .order_by(AutomationRun::id.desc())
                .limit(50)
                .get()
                .await?;
            let sequences = sequences(&tenant)
                .with(Sequence::steps.query(|query| query.order_by(SequenceStep::position)))
                .order_by(Sequence::name)
                .get()
                .await?;
            let counts = db::query!(
                "SELECT sequence_id, status, count(*) AS total FROM sequence_enrollments
            WHERE workspace_id = {workspace_id} GROUP BY sequence_id, status"
            )
            .select_as::<Count>()
            .await?;
            let lookups = lookups::load(&tenant).await?;
            let tags = records::tags(&tenant).await?;
            let mut fields = Vec::new();
            for entity in Entity::LINKABLE.into_iter().filter(|entity| tenant.offers(*entity)) {
                fields.extend(records::active_fields(&tenant, entity, None).await?);
            }
            Ok(props! { automations, runs, sequences, counts, lookups, tags, fields,
                triggers => AUTOMATION_TRIGGERS, operators => CONDITION_OPERATORS,
                kinds => engine::SUPPORTED_ACTIONS, can_manage => tenant.role.can_manage_workspace(),
            })
        })
        .await?;
    Ok(inertia::render("automations/Index", data))
}

#[derive(Deserialize)]
pub struct RuleParams {
    automation: Uuid,
}

#[derive(Deserialize)]
pub struct SequenceParams {
    sequence: Uuid,
}

#[derive(Deserialize)]
pub struct EnrollmentParams {
    enrollment: Uuid,
}

#[laravel::input]
struct ConditionForm {
    field: String,
    operator: String,
    value: Option<String>,
}

#[laravel::input]
struct ActionForm {
    kind: String,
    #[serde(default)]
    delay_minutes: i32,
    subject: Option<String>,
    body: Option<String>,
    assignee_id: Option<Uuid>,
    stage_id: Option<Uuid>,
    tag_id: Option<Uuid>,
    sequence_id: Option<Uuid>,
    field: Option<String>,
    value: Option<String>,
    due_in_days: Option<i32>,
}

#[laravel::input]
#[validate(authenticated)]
pub struct RuleForm {
    #[validate(required, max_length(128))]
    name: String,
    #[validate(required, max_length(64))]
    trigger: String,
    active: bool,
    #[serde(default)]
    #[validate(max_items(20))]
    conditions: Vec<ConditionForm>,
    #[validate(min_items(1), max_items(20))]
    actions: Vec<ActionForm>,
}

#[laravel::input]
struct StepForm {
    #[serde(default)]
    wait_days: i32,
    channel: String,
    subject: Option<String>,
    body: String,
    #[serde(default)]
    written_by_ai: bool,
}

#[laravel::input]
#[validate(authenticated)]
pub struct SequenceForm {
    #[validate(required, max_length(128))]
    name: String,
    active: bool,
    stop_on_reply: bool,
    #[validate(min_items(1), max_items(30))]
    steps: Vec<StepForm>,
}

#[laravel::input]
#[validate(authenticated)]
pub struct EnrollForm {
    contact_id: Uuid,
    deal_id: Option<Uuid>,
}

fn rules(tenant: &Tenant) -> db::Builder<Automation> {
    Automation::query().filter(Automation::workspace_id.eq(tenant.workspace_id) & Automation::is_live())
}

fn sequences(tenant: &Tenant) -> db::Builder<Sequence> {
    Sequence::query().filter(Sequence::workspace_id.eq(tenant.workspace_id) & Sequence::is_live())
}

async fn manager(tenant: &Tenant) -> laravel::Result<()> {
    if !tenant.lock_actor().await?.role.can_manage_workspace() {
        laravel::abort!(403);
    }
    Ok(())
}

pub async fn store(tenant: Tenant, Valid(form): Valid<RuleForm>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            manager(&tenant).await?;
            validate_rule(&tenant, &form).await?;
            let rule = create!(Automation {
                workspace_id: tenant.workspace_id,
                creator_id: tenant.user_id,
                name: form.name.trim(),
                trigger: &form.trigger,
                active: form.active,
            })
            .await?;
            replace_rule(&rule, &form).await
        })
        .await?;
    inertia::flash("toast", "Automation saved.")?;
    Ok(Redirect::back())
}

pub async fn change(
    tenant: Tenant,
    Params(params): Params<RuleParams>,
    Valid(form): Valid<RuleForm>,
) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            manager(&tenant).await?;
            validate_rule(&tenant, &form).await?;
            let mut rule = rules(&tenant)
                .filter(Automation::id.eq(params.automation))
                .lock_for_update()
                .first_or_fail()
                .await?;
            update!(rule {
                name: form.name.trim(),
                trigger: &form.trigger,
                active: form.active
            })
            .await?;
            replace_rule(&rule, &form).await
        })
        .await?;
    inertia::flash("toast", "Automation saved.")?;
    Ok(Redirect::back())
}

pub async fn destroy(tenant: Tenant, Params(params): Params<RuleParams>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            manager(&tenant).await?;
            let mut rule = rules(&tenant)
                .filter(Automation::id.eq(params.automation))
                .lock_for_update()
                .first_or_fail()
                .await?;
            update!(rule {
                active: false,
                deleted_at: laravel::now()
            })
            .await
        })
        .await?;
    inertia::flash("toast", "Automation removed.")?;
    Ok(Redirect::back())
}

async fn validate_rule(tenant: &Tenant, form: &RuleForm) -> laravel::Result<()> {
    if form.name.trim().is_empty() {
        invalid!(name => "Enter an automation name.");
    }
    if !AUTOMATION_TRIGGERS.contains(&form.trigger.as_str()) {
        invalid!(trigger => "Choose an automation trigger.");
    }
    for item in &form.conditions {
        if item.field.trim().is_empty()
            || item.field.len() > 64
            || !CONDITION_OPERATORS.contains(&item.operator.as_str())
            || too_long(&item.value, 1024)
        {
            invalid!(conditions => "Enter valid condition fields, operators and values.");
        }
    }
    let workspace_id = tenant.workspace_id;
    for item in &form.actions {
        if !ACTION_KINDS.contains(&item.kind.as_str())
            || (form.active && !engine::SUPPORTED_ACTIONS.contains(&item.kind.as_str()))
            || !(0..=525600).contains(&item.delay_minutes)
            || item.due_in_days.is_some_and(|days| !(0..=365).contains(&days))
            || too_long(&item.subject, 256)
            || too_long(&item.body, 20_000)
            || too_long(&item.field, 64)
            || too_long(&item.value, 1024)
        {
            invalid!(actions => "Enter valid actions and delays.");
        }
        lookups::ensure_member(tenant, item.assignee_id, "actions").await?;
        if let Some(id) = item.stage_id
            && !PipelineStage::query()
                .filter(PipelineStage::workspace_id.eq(workspace_id) & PipelineStage::id.eq(id))
                .filter(PipelineStage::is_active())
                .exists()
                .await?
        {
            invalid!(actions => "Choose a stage in this workspace.");
        }
        if let Some(id) = item.tag_id
            && !Tag::query()
                .filter(Tag::workspace_id.eq(workspace_id) & Tag::id.eq(id))
                .filter(Tag::is_live())
                .exists()
                .await?
        {
            invalid!(actions => "Choose a tag in this workspace.");
        }
        if let Some(id) = item.sequence_id
            && !sequences(tenant).filter(Sequence::id.eq(id)).exists().await?
        {
            invalid!(actions => "Choose a sequence in this workspace.");
        }
    }
    Ok(())
}

fn too_long(value: &Option<String>, limit: usize) -> bool {
    value.as_ref().is_some_and(|value| value.chars().count() > limit)
}

async fn replace_rule(rule: &Automation, form: &RuleForm) -> laravel::Result<()> {
    AutomationCondition::query()
        .filter(
            AutomationCondition::workspace_id.eq(rule.workspace_id) & AutomationCondition::automation_id.eq(rule.id),
        )
        .delete()
        .await?;
    AutomationAction::query()
        .filter(AutomationAction::workspace_id.eq(rule.workspace_id) & AutomationAction::automation_id.eq(rule.id))
        .delete()
        .await?;
    for (position, condition) in form.conditions.iter().enumerate() {
        create!(AutomationCondition {
            workspace_id: rule.workspace_id,
            automation_id: rule.id,
            position: position as i32,
            field: condition.field.trim(),
            operator: &condition.operator,
            value: condition.value.as_deref(),
        })
        .await?;
    }
    for (position, action) in form.actions.iter().enumerate() {
        create!(AutomationAction {
            workspace_id: rule.workspace_id,
            automation_id: rule.id,
            position: position as i32,
            kind: &action.kind,
            delay_minutes: action.delay_minutes,
            subject: action.subject.as_deref(),
            body: action.body.as_deref(),
            assignee_id: action.assignee_id,
            stage_id: action.stage_id,
            tag_id: action.tag_id,
            sequence_id: action.sequence_id,
            field: action.field.as_deref(),
            value: action.value.as_deref(),
            due_in_days: action.due_in_days,
        })
        .await?;
    }
    Ok(())
}

pub async fn store_sequence(tenant: Tenant, Valid(form): Valid<SequenceForm>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    validate_sequence(&form)?;
    tenant
        .scope(async || {
            manager(&tenant).await?;
            let sequence = create!(Sequence {
                workspace_id: tenant.workspace_id,
                creator_id: tenant.user_id,
                name: form.name.trim(),
                active: form.active,
                stop_on_reply: form.stop_on_reply,
            })
            .await?;
            replace_steps(&sequence, &form.steps).await
        })
        .await?;
    inertia::flash("toast", "Sequence saved.")?;
    Ok(Redirect::back())
}

pub async fn change_sequence(
    tenant: Tenant,
    Params(params): Params<SequenceParams>,
    Valid(form): Valid<SequenceForm>,
) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    validate_sequence(&form)?;
    tenant
        .scope(async || {
            manager(&tenant).await?;
            let mut sequence = sequences(&tenant)
                .filter(Sequence::id.eq(params.sequence))
                .lock_for_update()
                .first_or_fail()
                .await?;
            let steps = engine::sequence_steps(tenant.workspace_id, sequence.id).await?;
            let changed = steps.len() != form.steps.len()
                || steps.iter().zip(&form.steps).any(|(old, new)| {
                    old.wait_days != new.wait_days
                        || old.channel != new.channel
                        || old.subject != new.subject
                        || old.body != new.body
                        || old.written_by_ai != (new.written_by_ai && new.channel != "task")
                });
            update!(sequence {
                name: form.name.trim(),
                active: form.active,
                stop_on_reply: form.stop_on_reply
            })
            .await?;
            if changed || !form.active {
                let reason = if form.active {
                    "The sequence changed while this step was held."
                } else {
                    "The sequence was paused."
                };
                stop_enrollments(&sequence, reason, true).await?;
            }
            if changed {
                replace_steps(&sequence, &form.steps).await?;
            }
            Ok(())
        })
        .await?;
    inertia::flash("toast", "Sequence saved.")?;
    Ok(Redirect::back())
}

pub async fn destroy_sequence(tenant: Tenant, Params(params): Params<SequenceParams>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            manager(&tenant).await?;
            let mut sequence = sequences(&tenant)
                .filter(Sequence::id.eq(params.sequence))
                .lock_for_update()
                .first_or_fail()
                .await?;
            update!(sequence {
                active: false,
                deleted_at: laravel::now()
            })
            .await?;
            stop_enrollments(&sequence, "The sequence was removed.", false).await
        })
        .await?;
    inertia::flash("toast", "Sequence removed.")?;
    Ok(Redirect::back())
}

fn validate_sequence(form: &SequenceForm) -> laravel::Result<()> {
    if form.name.trim().is_empty() {
        invalid!(name => "Enter a sequence name.");
    }
    for step in &form.steps {
        if !(0..=365).contains(&step.wait_days)
            || !["email", "sms", "whatsapp", "task"].contains(&step.channel.as_str())
            || step.body.trim().is_empty()
            || step.body.chars().count() > 20_000
            || too_long(&step.subject, 256)
            || (step.channel == "email"
                && !step.written_by_ai
                && step.subject.as_deref().is_none_or(|value| value.trim().is_empty()))
        {
            invalid!(steps => "Check step channels, delays, subjects and message text.");
        }
    }
    Ok(())
}

async fn replace_steps(sequence: &Sequence, steps: &[StepForm]) -> laravel::Result<()> {
    SequenceStep::query()
        .filter(SequenceStep::workspace_id.eq(sequence.workspace_id) & SequenceStep::sequence_id.eq(sequence.id))
        .delete()
        .await?;
    for (position, step) in steps.iter().enumerate() {
        create!(SequenceStep {
            workspace_id: sequence.workspace_id,
            sequence_id: sequence.id,
            position: position as i32,
            wait_days: step.wait_days,
            channel: &step.channel,
            subject: step.subject.as_deref(),
            body: &step.body,
            written_by_ai: step.written_by_ai && step.channel != "task",
        })
        .await?;
    }
    Ok(())
}

async fn stop_enrollments(sequence: &Sequence, reason: &str, held_only: bool) -> laravel::Result<()> {
    let workspace_id = sequence.workspace_id;
    let id = sequence.id;
    db::query!("UPDATE sequence_enrollments SET status = 'stopped', next_run_at = NULL, stopped_reason = {reason}, updated_at = now()
        WHERE workspace_id = {workspace_id} AND sequence_id = {id} AND status = 'active' AND (NOT {held_only} OR next_run_at IS NULL)").statement().await?;
    Ok(())
}

pub async fn enroll(
    tenant: Tenant,
    Params(params): Params<SequenceParams>,
    Valid(form): Valid<EnrollForm>,
) -> laravel::Result<Redirect> {
    tenant
        .scope(async || {
            tenant.lock_actor().await?;
            accounts::contacts::find(&tenant, form.contact_id).await?;
            if let Some(id) = form.deal_id {
                Deal::query()
                    .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::id.eq(id) & Deal::is_live())
                    .first_or_fail()
                    .await?;
            }
            if engine::enroll(&tenant, params.sequence, form.contact_id, form.deal_id)
                .await?
                .is_none()
            {
                invalid!(contact_id => "They are already in this sequence.");
            }
            Ok(())
        })
        .await?;
    inertia::flash("toast", "Enrolled in the sequence.")?;
    Ok(Redirect::back())
}

pub async fn stop(tenant: Tenant, Params(params): Params<EnrollmentParams>) -> laravel::Result<Redirect> {
    tenant
        .scope(async || {
            let mut enrollment = SequenceEnrollment::query()
                .filter(
                    SequenceEnrollment::workspace_id.eq(tenant.workspace_id)
                        & SequenceEnrollment::id.eq(params.enrollment),
                )
                .lock_for_update()
                .first_or_fail()
                .await?;
            accounts::contacts::find(&tenant, enrollment.contact_id).await?;
            if enrollment.status == "active" {
                update!(enrollment {
                    status: "stopped",
                    next_run_at: Option::<Timestamp>::None,
                    stopped_reason: "Stopped by hand."
                })
                .await?;
            }
            Ok(())
        })
        .await?;
    inertia::flash("toast", "Sequence stopped.")?;
    Ok(Redirect::back())
}
