use std::collections::HashMap;
use std::sync::LazyLock;

use laravel::db;
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::queue::{self, Queueable, job};
use laravel::str::Uuid;
use laravel::time::Timestamp;
use laravel::validation::invalid;
use regex::Regex;

use crate::actions::{leads::clip_text, privacy};
use crate::events::{self, Source};
use crate::http::handlers::{accounts, messages::outbound};
use crate::models::{
    Activity, ActivityKind, Channel, Company, Contact, Deal, Entity, MessageStatus, Sequence, SequenceEnrollment,
    SequenceStep, User, Workspace,
};
use crate::tenancy::{self, Tenant};

pub mod rules;
pub use rules::SUPPORTED_ACTIONS;

pub async fn enroll(
    tenant: &Tenant,
    sequence_id: Uuid,
    contact_id: Uuid,
    deal_id: Option<Uuid>,
) -> laravel::Result<Option<SequenceEnrollment>> {
    let workspace_id = tenant.workspace_id;
    let sequence = Sequence::query()
        .filter(Sequence::workspace_id.eq(workspace_id) & Sequence::id.eq(sequence_id) & Sequence::is_live())
        .lock_for_update()
        .first_or_fail()
        .await?;
    if !sequence.active {
        invalid!(contact_id => "This sequence is paused.");
    }
    let Some(step) = sequence_steps(workspace_id, sequence.id).await?.into_iter().next() else {
        invalid!(contact_id => "This sequence has no steps.");
    };
    if SequenceEnrollment::query()
        .filter(SequenceEnrollment::workspace_id.eq(workspace_id) & SequenceEnrollment::sequence_id.eq(sequence_id))
        .filter(SequenceEnrollment::contact_id.eq(contact_id) & SequenceEnrollment::status.eq("active"))
        .exists()
        .await?
    {
        return Ok(None);
    }
    let enrollment = create!(SequenceEnrollment {
        workspace_id,
        sequence_id,
        contact_id,
        deal_id,
        enroller_id: tenant.user_id,
        next_run_at: laravel::now().plus(i64::from(step.wait_days).days()),
    })
    .await?;
    Ok(Some(enrollment))
}

pub async fn sequence_steps(workspace_id: Uuid, sequence_id: Uuid) -> laravel::Result<Vec<SequenceStep>> {
    SequenceStep::query()
        .filter(SequenceStep::workspace_id.eq(workspace_id) & SequenceStep::sequence_id.eq(sequence_id))
        .order_by(SequenceStep::position)
        .order_by(SequenceStep::id)
        .get()
        .await
}

pub async fn advance_sequences() -> laravel::Result<()> {
    for workspace in Workspace::all().await?.into_iter().filter(Workspace::is_available) {
        let workspace_id = workspace.id;
        let due = tenancy::run(workspace_id, async || {
            let cutoff = laravel::now().minus(15.minutes()).timestamp();
            db::query!("UPDATE sequence_enrollments SET status = 'stopped', stopped_reason = 'Delivery was interrupted. Check the timeline before enrolling again.', updated_at = now()
                WHERE workspace_id = {workspace_id} AND status = 'active' AND next_run_at IS NULL AND updated_at < {cutoff}
                    AND NOT EXISTS (SELECT 1 FROM agent_actions a WHERE a.workspace_id = sequence_enrollments.workspace_id
                       AND a.enrollment_id = sequence_enrollments.id AND a.step_position = sequence_enrollments.step_position
                       AND a.status = 'proposed')").statement().await?;
            SequenceEnrollment::query()
                .filter(SequenceEnrollment::workspace_id.eq(workspace_id) & SequenceEnrollment::status.eq("active"))
                .filter(SequenceEnrollment::next_run_at.le(laravel::now()))
                .order_by(SequenceEnrollment::next_run_at).order_by(SequenceEnrollment::id)
                .limit(200).get().await
        }).await?;
        for enrollment in due {
            queue::dispatch(AdvanceSequence {
                workspace_id,
                enrollment_id: enrollment.id,
                position: enrollment.step_position,
            })
            .await?;
        }
    }
    Ok(())
}

#[derive(Queueable)]
pub struct AdvanceSequence {
    pub workspace_id: Uuid,
    pub enrollment_id: Uuid,
    pub position: i32,
}

enum Progress {
    Stop(&'static str),
    Complete,
    Next(Timestamp),
}

#[job(name = "sequences.advance", tries = 3, backoff = [30.seconds(), 5.minutes()])]
impl AdvanceSequence {
    async fn handle(self) -> laravel::Result<()> {
        let initial = tenancy::run(self.workspace_id, async || {
            self.current()
                .filter(SequenceEnrollment::next_run_at.le(laravel::now()))
                .first()
                .await
        })
        .await?;
        let Some(initial) = initial else { return Ok(()) };
        let tenant = Tenant::for_member(self.workspace_id, initial.enroller_id).await?;
        let Some(tenant) = tenant else {
            return tenancy::run(self.workspace_id, async || {
                self.end(
                    Progress::Stop("The person who enrolled them left the workspace."),
                    false,
                )
                .await
            })
            .await;
        };
        let sender = User::find_or_fail(tenant.user_id).await?;
        events::as_actor(Some(tenant.user_id), Source::Automation, async || {
            let staged = tenant
                .scope(async || {
                    tenant.lock_actor().await?;
                    let sequence = Sequence::query()
                        .filter(Sequence::workspace_id.eq(self.workspace_id) & Sequence::id.eq(initial.sequence_id))
                        .lock_for_update()
                        .first_or_fail()
                        .await?;
                    let Some(mut enrollment) = self
                        .current()
                        .filter(SequenceEnrollment::next_run_at.le(laravel::now()))
                        .lock_for_update()
                        .first()
                        .await?
                    else {
                        return Ok(None);
                    };
                    if !sequence.active || sequence.deleted_at.is_some() {
                        self.end(Progress::Stop("The sequence was paused."), false).await?;
                        return Ok(None);
                    }
                    let steps = sequence_steps(self.workspace_id, sequence.id).await?;
                    let Some(step) = steps.get(self.position as usize) else {
                        self.end(Progress::Complete, false).await?;
                        return Ok(None);
                    };
                    match accounts::contacts::find(&tenant, enrollment.contact_id).await {
                        Ok(_) => {}
                        Err(error) if error.status() == StatusCode::NOT_FOUND => {
                            self.end(Progress::Stop("The contact is no longer accessible."), false)
                                .await?;
                            return Ok(None);
                        }
                        Err(error) => return Err(error),
                    }
                    let subject = Subject::resolve(&tenant, Entity::Contact, enrollment.contact_id).await?;
                    let next = steps
                        .get(self.position as usize + 1)
                        .map(|next| i64::from(next.wait_days));
                    if step.channel == "task" {
                        create!(Activity {
                            workspace_id: self.workspace_id,
                            kind: ActivityKind::Task,
                            subject: clip_text(&subject.fill(step.subject.as_deref().unwrap_or("Sequence step")), 256),
                            body: subject.fill(&step.body),
                            due_at: laravel::now(),
                            creator_id: tenant.user_id,
                            assignee_id: tenant.user_id,
                            contact_id: enrollment.contact_id,
                            company_id: subject.company_id,
                            deal_id: enrollment.deal_id,
                        })
                        .await?;
                        self.advance(next, false).await?;
                        return Ok(None);
                    }
                    let Some(channel) = Channel::ALL
                        .into_iter()
                        .find(|channel| channel.as_str() == step.channel)
                    else {
                        self.end(Progress::Stop("This step has an invalid channel."), false)
                            .await?;
                        return Ok(None);
                    };
                    if privacy::reachable(self.workspace_id, enrollment.contact_id, channel, true)
                        .await?
                        .is_err()
                    {
                        self.end(
                            Progress::Stop("The contact does not have consent for this channel."),
                            false,
                        )
                        .await?;
                        return Ok(None);
                    }
                    let form = if step.written_by_ai {
                        match crate::agents::followup::write_step(
                            &tenant,
                            &sender,
                            &enrollment,
                            &sequence,
                            step,
                            channel,
                        )
                        .await?
                        {
                            crate::agents::followup::Written::Send(form) => form,
                            crate::agents::followup::Written::Stop(reason) => {
                                self.end(Progress::Stop(reason), false).await?;
                                return Ok(None);
                            }
                            crate::agents::followup::Written::Proposed => {
                                update!(enrollment {
                                    next_run_at: Option::<Timestamp>::None
                                })
                                .await?;
                                return Ok(None);
                            }
                        }
                    } else {
                        outbound::Outgoing {
                            channel,
                            to: None,
                            subject: Some(subject.fill(step.subject.as_deref().unwrap_or(&sequence.name))),
                            body: subject.fill(&step.body),
                        }
                    };
                    let prepared = db::transaction(async |_| {
                        outbound::prepare(
                            &tenant,
                            &sender,
                            Entity::Contact,
                            enrollment.contact_id,
                            &form,
                            true,
                            enrollment.deal_id,
                        )
                        .await
                    })
                    .await;
                    let message = match prepared {
                        Ok(message) => message,
                        Err(error)
                            if error.status() == StatusCode::UNPROCESSABLE_ENTITY
                                || error.status() == StatusCode::NOT_FOUND =>
                        {
                            self.end(Progress::Stop("The sequence message could not be prepared."), false)
                                .await?;
                            return Ok(None);
                        }
                        Err(error) => return Err(error),
                    };
                    update!(enrollment {
                        next_run_at: Option::<Timestamp>::None
                    })
                    .await?;
                    Ok(Some((message, next)))
                })
                .await?;
            if let Some((mut message, next)) = staged {
                let ready = tenant
                    .scope(async || {
                        tenant.lock_actor().await?;
                        let claimed = self
                            .current()
                            .filter(SequenceEnrollment::next_run_at.is_null())
                            .first()
                            .await?;
                        let allowed = if let Some(enrollment) = claimed {
                            privacy::reachable(self.workspace_id, enrollment.contact_id, message.channel, true)
                                .await?
                                .is_ok()
                        } else {
                            false
                        };
                        if !allowed {
                            crate::actions::messages::settle_outbound(
                                &mut message,
                                Err("The sequence stopped before sending.".into()),
                            )
                            .await?;
                            self.end(Progress::Stop("The sequence stopped before sending."), true)
                                .await?;
                        }
                        Ok(allowed)
                    })
                    .await?;
                if !ready {
                    return Ok(());
                }
                let outcome = outbound::send_prepared(&tenant, &sender, message).await?;
                tenant
                    .scope(async || {
                        if outcome.status == MessageStatus::Failed {
                            self.end(Progress::Stop("This step failed to send."), true).await
                        } else {
                            self.advance(next, true).await
                        }
                    })
                    .await?;
            }
            Ok(())
        })
        .await
    }
}

impl AdvanceSequence {
    fn current(&self) -> db::Builder<SequenceEnrollment> {
        SequenceEnrollment::query()
            .filter(
                SequenceEnrollment::workspace_id.eq(self.workspace_id) & SequenceEnrollment::id.eq(self.enrollment_id),
            )
            .filter(SequenceEnrollment::status.eq("active") & SequenceEnrollment::step_position.eq(self.position))
    }

    async fn advance(&self, next: Option<i64>, claimed: bool) -> laravel::Result<()> {
        let outcome = next.map_or(Progress::Complete, |days| {
            Progress::Next(laravel::now().plus(days.days()).timestamp())
        });
        self.end(outcome, claimed).await
    }

    async fn end(&self, progress: Progress, claimed: bool) -> laravel::Result<()> {
        let query = self
            .current()
            .filter(claimed.then(|| SequenceEnrollment::next_run_at.is_null()));
        let Some(mut enrollment) = query.lock_for_update().first().await? else {
            return Ok(());
        };
        let (status, position, next, reason) = match progress {
            Progress::Stop(reason) => ("stopped", self.position, None, Some(reason)),
            Progress::Complete => ("completed", self.position + 1, None, None),
            Progress::Next(at) => ("active", self.position + 1, Some(at), None),
        };
        update!(enrollment {
            status,
            step_position: position,
            next_run_at: next,
            stopped_reason: reason
        })
        .await
    }
}

pub async fn stop_approved_step(action: &crate::models::AgentAction, reason: &'static str) -> laravel::Result<()> {
    let (Some(enrollment_id), Some(position)) = (action.enrollment_id, action.step_position) else {
        return Ok(());
    };
    AdvanceSequence {
        workspace_id: action.workspace_id,
        enrollment_id,
        position,
    }
    .end(Progress::Stop(reason), true)
    .await
}

pub async fn send_approved_step(
    decider: &Tenant,
    action: &crate::models::AgentAction,
) -> laravel::Result<serde_json::Value> {
    use crate::models::AgentAction;
    let (Some(enrollment_id), Some(position), Some(step_id)) =
        (action.enrollment_id, action.step_position, action.step_id)
    else {
        return Err(laravel::abort_with(409, "The sequence step changed."));
    };
    let workspace_id = decider.workspace_id;
    let Some(tenant) = Tenant::for_member(workspace_id, action.requester_id).await? else {
        return Err(laravel::abort_with(409, "The person who enrolled this contact left."));
    };
    let sender = User::find_or_fail(tenant.user_id).await?;
    let advance = AdvanceSequence {
        workspace_id,
        enrollment_id,
        position,
    };
    let prepared = tenant
        .scope(async || {
            tenant.lock_actor().await?;
            let enrollment = advance
                .current()
                .filter(SequenceEnrollment::next_run_at.is_null())
                .lock_for_update()
                .first_or_fail()
                .await?;
            let sequence = Sequence::query()
                .filter(
                    Sequence::workspace_id.eq(workspace_id)
                        & Sequence::id.eq(enrollment.sequence_id)
                        & Sequence::active.eq(true)
                        & Sequence::deleted_at.is_null(),
                )
                .first_or_fail()
                .await?;
            let steps = sequence_steps(workspace_id, sequence.id).await?;
            let Some(step) = steps
                .get(position as usize)
                .filter(|step| step.id == step_id && step.written_by_ai)
            else {
                return Err(laravel::abort_with(409, "The sequence step changed."));
            };
            let channel = Channel::ALL
                .into_iter()
                .find(|channel| channel.as_str() == step.channel)
                .ok_or_else(|| laravel::abort_with(409, "The sequence channel changed."))?;
            if action.arguments["channel"] != channel.as_str()
                || !AgentAction::query()
                    .filter(
                        AgentAction::workspace_id.eq(workspace_id)
                            & AgentAction::id.eq(action.id)
                            & AgentAction::status.eq(crate::models::ActionStatus::Applying),
                    )
                    .exists()
                    .await?
                || privacy::reachable(workspace_id, enrollment.contact_id, channel, true)
                    .await?
                    .is_err()
            {
                return Err(laravel::abort_with(
                    409,
                    "This follow-up is no longer approved to send.",
                ));
            }
            let form = outbound::Outgoing {
                channel,
                to: None,
                subject: action.arguments["subject"].as_str().map(str::to_owned),
                body: action.arguments["body"].as_str().unwrap_or_default().to_owned(),
            };
            let message = outbound::prepare(
                &tenant,
                &sender,
                Entity::Contact,
                enrollment.contact_id,
                &form,
                true,
                enrollment.deal_id,
            )
            .await?;
            Ok((
                message,
                steps.get(position as usize + 1).map(|step| i64::from(step.wait_days)),
            ))
        })
        .await;
    let result = async {
        let (message, next) = prepared?;
        let outcome = outbound::send_prepared(&tenant, &sender, message).await?;
        if outcome.status == MessageStatus::Failed {
            return Err(laravel::abort_with(502, "The sequence message failed to send."));
        }
        tenant.scope(async || advance.advance(next, true).await).await?;
        Ok(serde_json::json!({"id": outcome.id}))
    }
    .await;
    if result.is_err() {
        tenant
            .scope(async || stop_approved_step(action, "This step could not be sent.").await)
            .await?;
    }
    result
}

struct Subject {
    entity: Entity,
    id: Uuid,
    fields: HashMap<String, String>,
    values: HashMap<String, String>,
    deal_id: Option<Uuid>,
    company_id: Option<Uuid>,
    contact_id: Option<Uuid>,
    partner_id: Option<Uuid>,
    owner_id: Option<Uuid>,
}

impl Subject {
    async fn resolve(tenant: &Tenant, entity: Entity, id: Uuid) -> laravel::Result<Subject> {
        if !tenant.offers(entity)
            || !matches!(
                entity,
                Entity::Deal
                    | Entity::Company
                    | Entity::Contact
                    | Entity::Partner
                    | Entity::Activity
                    | Entity::Quote
                    | Entity::Message
            )
        {
            laravel::abort!(404);
        }
        let workspace_id = tenant.workspace_id;
        let table = entity.table();
        let row = crate::actions::records::sql(format!(
            "SELECT to_jsonb(t)::text FROM {table} t WHERE workspace_id = $1 AND id = $2 AND deleted_at IS NULL"
        ))?
        .bind(workspace_id)
        .bind(id)
        .scalar::<String>()
        .await?
        .ok_or_else(|| laravel::abort(404))?;
        let row: serde_json::Map<String, serde_json::Value> = serde_json::from_str(&row)?;
        let fields: HashMap<String, String> = row
            .into_iter()
            .filter_map(|(key, value)| {
                if matches!(
                    key.as_str(),
                    "tracking_token" | "public_token" | "access_token" | "external_id"
                ) || key.ends_with("_digest")
                    || key.ends_with("_hash")
                {
                    return None;
                }
                let text = match value {
                    serde_json::Value::String(text) => text,
                    serde_json::Value::Number(_) | serde_json::Value::Bool(_) => value.to_string(),
                    _ => return None,
                };
                Some((key, text))
            })
            .collect();
        let values = fields
            .iter()
            .map(|(key, value)| (format!("{}.{key}", entity.as_str()), value.clone()))
            .collect();
        let pick = |name: &str| fields.get(name).and_then(|value| value.parse::<Uuid>().ok());
        let mut subject = Subject {
            entity,
            id,
            values,
            deal_id: (entity == Entity::Deal).then_some(id).or_else(|| pick("deal_id")),
            company_id: (entity == Entity::Company).then_some(id).or_else(|| pick("company_id")),
            contact_id: (entity == Entity::Contact).then_some(id).or_else(|| pick("contact_id")),
            partner_id: (entity == Entity::Partner)
                .then_some(id)
                .or_else(|| pick("partner_id"))
                .filter(|_| tenant.partners),
            owner_id: pick("owner_id").or_else(|| pick("assignee_id")),
            fields,
        };
        if let Some(id) = subject.deal_id
            && entity != Entity::Deal
            && let Some(deal) = Deal::query()
                .filter(Deal::workspace_id.eq(workspace_id) & Deal::id.eq(id) & Deal::is_live())
                .first()
                .await?
        {
            subject.contact_id = subject.contact_id.or(deal.contact_id);
            subject.company_id = subject.company_id.or(deal.company_id);
            subject.owner_id = subject.owner_id.or(Some(deal.owner_id));
            subject.values.insert("deal.title".into(), deal.title);
        }
        if let Some(id) = subject.contact_id
            && let Some(contact) = Contact::query()
                .filter(Contact::workspace_id.eq(workspace_id) & Contact::id.eq(id) & Contact::is_live())
                .first()
                .await?
        {
            subject.values.insert("contact.name".into(), contact.full_name());
            subject.values.insert("contact.first_name".into(), contact.first_name);
            subject.owner_id = subject.owner_id.or(contact.owner_id);
        }
        if let Some(id) = subject.company_id
            && let Some(company) = Company::query()
                .filter(Company::workspace_id.eq(workspace_id) & Company::id.eq(id) & Company::is_live())
                .first()
                .await?
        {
            subject.values.insert("company.name".into(), company.name);
        }
        if let Some(id) = subject.owner_id
            && let Some(owner) = User::find(id).await?
        {
            subject.values.insert(
                "owner.first_name".into(),
                owner.name.split_whitespace().next().unwrap_or("").to_owned(),
            );
            subject.values.insert("owner.name".into(), owner.name);
        }
        Ok(subject)
    }

    fn fill(&self, text: &str) -> String {
        static FIELDS: LazyLock<Regex> =
            LazyLock::new(|| Regex::new(r"\{\{\s*([a-z_]+\.[a-z_]+)\s*\}\}").expect("automation merge fields"));
        FIELDS
            .replace_all(text, |captures: &regex::Captures<'_>| {
                self.values.get(&captures[1]).cloned().unwrap_or_default()
            })
            .into_owned()
    }
}
