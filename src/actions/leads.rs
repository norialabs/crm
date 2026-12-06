use laravel::db;
use laravel::model::{create, update};
use laravel::str::Uuid;
use serde::{Deserialize, Serialize};

use crate::actions::{deals, privacy};
use crate::events::{self, Source};
use crate::models::{
    Activity, ActivityKind, Assignment, Company, Contact, Deal, Entity, Form, FormField, FormSubmission, PipelineStage,
    STANDARD_FORM_FIELDS, Workspace, normalize_phone,
};

#[derive(Clone, Debug, Default)]
pub struct Lead {
    pub name: String,
    pub email: String,
    pub phone: String,
    pub company: String,
    pub message: String,
    pub details: Vec<String>,
    pub page_url: String,
    pub consented: bool,
}

pub struct Intake {
    pub contact: Contact,
    pub deal: Option<Deal>,
    pub assignee_id: Uuid,
}

pub async fn take_lead(form: &mut Form, lead: &Lead) -> laravel::Result<Intake> {
    events::as_actor(None, Source::Public, async || intake(form, lead).await).await
}

async fn intake(form: &mut Form, lead: &Lead) -> laravel::Result<Intake> {
    let workspace_id = form.workspace_id;
    let assignee = next_assignee(form).await?;
    let mut contact = lead_contact(workspace_id, assignee, lead).await?;
    let company_name = lead.company.trim();
    if !company_name.is_empty() && contact.company_id.is_none() {
        let company = lead_company(workspace_id, assignee, company_name).await?;
        update!(contact {
            company_id: Some(company.id)
        })
        .await?;
    }

    let mut deal = None;
    if form.creates_deal
        && let Some(stage_id) = form.pipeline_stage_id
    {
        let stage = PipelineStage::query()
            .filter(PipelineStage::workspace_id.eq(workspace_id) & PipelineStage::id.eq(stage_id))
            .filter(PipelineStage::is_active())
            .first()
            .await?;
        if let Some(stage) = stage {
            let workspace = Workspace::find_or_fail(workspace_id).await?;
            let named = if company_name.is_empty() {
                contact.full_name()
            } else {
                company_name.to_owned()
            };
            let title = format!("{} - {}", clip_text(&squash(&named), 200), form.title);
            let created = create!(Deal {
                workspace_id,
                pipeline_id: stage.pipeline_id,
                pipeline_stage_id: stage.id,
                title: clip_text(&title, 256),
                company_id: contact.company_id,
                contact_id: Some(contact.id),
                owner_id: assignee,
                currency: &workspace.currency,
                stage_entered_at: laravel::now(),
            })
            .await?;
            deals::record_opening(&created, assignee).await?;
            deal = Some(created);
        }
    }

    let mut body = lead.message.trim().to_owned();
    if !lead.details.is_empty() {
        body = format!("{body}\n\n{}", lead.details.join("\n")).trim().to_owned();
    }
    let phone = lead.phone.trim();
    if !phone.is_empty() {
        let normalized = normalize_phone(phone);
        if normalized.is_none() || contact.phone.as_deref() != normalized.as_deref() {
            body = format!("{body}\n\nPhone as typed: {}", clip_text(phone, 32))
                .trim()
                .to_owned();
        }
    }
    if !lead.page_url.is_empty() {
        body = format!("{body}\n\nSent from {}", clip_text(&lead.page_url, 512))
            .trim()
            .to_owned();
    }
    let deal_id = deal.as_ref().map(|deal| deal.id);
    create!(Activity {
        workspace_id,
        kind: ActivityKind::Note,
        subject: clip_text(&format!("Filled in {}", form.name), 256),
        body: (!body.is_empty()).then_some(body),
        creator_id: assignee,
        deal_id,
        contact_id: deal_id.is_none().then_some(contact.id),
        completed_at: Some(laravel::now()),
    })
    .await?;

    let email = lead_email(lead);
    if lead.consented
        && !email.is_empty()
        && contact
            .email
            .as_deref()
            .is_some_and(|stored| stored.eq_ignore_ascii_case(&email))
    {
        privacy::record_consent(privacy::ConsentEntry {
            workspace_id,
            contact_id: contact.id,
            channel: "email".into(),
            status: "granted".into(),
            basis: "consent".into(),
            source: clip_text(&format!("Form: {}", form.name), 64),
            ..Default::default()
        })
        .await?;
    }

    create!(FormSubmission {
        workspace_id,
        form_id: form.id,
        contact_id: Some(contact.id),
        deal_id,
        created_at: laravel::now(),
    })
    .await?;

    Ok(Intake {
        contact,
        deal,
        assignee_id: assignee,
    })
}

async fn next_assignee(form: &mut Form) -> laravel::Result<Uuid> {
    let round_robin = form.assignment == Assignment::RoundRobin;
    if !round_robin && let Some(owner_id) = form.owner_id {
        return Ok(owner_id);
    }

    let workspace_id = form.workspace_id;
    let team_id = if round_robin { form.team_id } else { None };
    let mut pool = db::query!(
        "SELECT m.user_id FROM memberships m WHERE m.workspace_id = {workspace_id} AND m.deleted_at IS NULL
           AND ({team_id}::uuid IS NULL OR m.user_id IN (SELECT t.user_id FROM team_members t
               WHERE t.workspace_id = m.workspace_id AND t.team_id = {team_id}))
           AND ({round_robin} OR m.role = 'owner')
         ORDER BY m.user_id"
    )
    .select_as::<(Uuid,)>()
    .await?;
    if pool.is_empty() {
        pool = db::query!(
            "SELECT user_id FROM memberships WHERE workspace_id = {workspace_id} AND deleted_at IS NULL AND role = 'owner'
             ORDER BY user_id"
        )
        .select_as::<(Uuid,)>()
        .await?;
    }
    let pool: Vec<Uuid> = pool.into_iter().map(|(id,)| id).collect();
    let Some(&first) = pool.first() else {
        laravel::abort!(404);
    };

    let chosen = form
        .last_assignee_id
        .and_then(|last| pool.iter().position(|candidate| *candidate == last))
        .map_or(first, |index| pool[(index + 1) % pool.len()]);
    if round_robin {
        update!(form {
            last_assignee_id: Some(chosen)
        })
        .await?;
    }
    Ok(chosen)
}

fn lead_email(lead: &Lead) -> String {
    lead.email.trim().to_lowercase()
}

// An anonymous visitor proves neither address: a match never takes their phone onto the record, and a phone match never stands in for a different email.
async fn lead_contact(workspace_id: Uuid, owner_id: Uuid, lead: &Lead) -> laravel::Result<Contact> {
    let email = lead_email(lead);
    let phone = normalize_phone(&lead.phone).filter(|phone| !phone.is_empty());

    let found = if !email.is_empty() {
        db::query!(
            "SELECT id FROM contacts WHERE workspace_id = {workspace_id} AND deleted_at IS NULL AND lower(email) = {email}
             ORDER BY created_at, id LIMIT 1"
        )
        .scalar::<Uuid>()
        .await?
    } else if let Some(phone) = phone.as_deref() {
        db::query!(
            "SELECT id FROM contacts WHERE workspace_id = {workspace_id} AND deleted_at IS NULL AND phone = {phone}
             ORDER BY created_at, id LIMIT 1"
        )
        .scalar::<Uuid>()
        .await?
    } else {
        None
    };
    if let Some(id) = found {
        return Contact::query()
            .filter(Contact::workspace_id.eq(workspace_id) & Contact::id.eq(id))
            .first_or_fail()
            .await;
    }

    let name = lead.name.trim();
    let (mut first, last) = name.split_once(' ').unwrap_or((name, ""));
    if first.is_empty() {
        first = email.split('@').next().unwrap_or_default();
    }
    let first = if first.trim().is_empty() {
        "Unknown"
    } else {
        first.trim()
    };
    let last = clip_text(last.trim(), 128);
    create!(Contact {
        workspace_id,
        first_name: clip_text(first, 128),
        last_name: (!last.is_empty()).then_some(last),
        phone,
        owner_id: Some(owner_id),
        email: (!email.is_empty()).then_some(email.clone()),
    })
    .await
}

async fn lead_company(workspace_id: Uuid, owner_id: Uuid, name: &str) -> laravel::Result<Company> {
    let found = db::query!(
        "SELECT id FROM companies WHERE workspace_id = {workspace_id} AND deleted_at IS NULL AND lower(name) = lower({name})
         ORDER BY created_at, id LIMIT 1"
    )
    .scalar::<Uuid>()
    .await?;
    if let Some(id) = found {
        return Company::query()
            .filter(Company::workspace_id.eq(workspace_id) & Company::id.eq(id))
            .first_or_fail()
            .await;
    }
    create!(Company {
        workspace_id,
        name: clip_text(name, 256),
        owner_id: Some(owner_id),
    })
    .await
}

pub async fn default_form_fields(workspace_id: Uuid, form_id: Uuid) -> laravel::Result<()> {
    for (position, standard) in STANDARD_FORM_FIELDS.iter().enumerate() {
        create!(FormField {
            workspace_id,
            form_id,
            position: i32::try_from(position).unwrap_or(i32::MAX),
            kind: standard.kind,
            label: standard.label,
            placeholder: Some(standard.placeholder),
            required: standard.required,
        })
        .await?;
    }
    Ok(())
}

pub fn clip_text(text: &str, limit: usize) -> String {
    text.chars().take(limit).collect()
}

fn squash(text: &str) -> String {
    text.split_whitespace().collect::<Vec<_>>().join(" ")
}

#[derive(Clone, Debug, Serialize, Deserialize, db::FromRow)]
pub struct Score {
    pub id: Uuid,
    pub score: i16,
    pub reasons: String,
}

pub async fn score_of(workspace_id: Uuid, entity: Entity, id: Uuid) -> laravel::Result<Option<Score>> {
    let found = match entity {
        Entity::Contact => contact_scores(workspace_id, Some(id)).await?,
        Entity::Company => company_scores(workspace_id, Some(id)).await?,
        _ => return Ok(None),
    };

    Ok(found.into_iter().next())
}

pub async fn score_workspace(workspace_id: Uuid) -> laravel::Result<()> {
    let contacts = contact_scores(workspace_id, None).await?;
    for chunk in contacts.chunks(500) {
        let rows: Vec<_> = chunk.iter().map(clipped).collect();
        db::query!(
            "UPDATE contacts t SET score = v.score, score_reasons = nullif(v.reasons, '')
             FROM (VALUES {...rows(id, score, reasons)}) AS v(id, score, reasons)
             WHERE t.workspace_id = {workspace_id} AND t.id = v.id::uuid
               AND (t.score IS DISTINCT FROM v.score::smallint OR t.score_reasons IS DISTINCT FROM nullif(v.reasons, ''))"
        )
        .statement()
        .await?;
    }

    let companies = company_scores(workspace_id, None).await?;
    for chunk in companies.chunks(500) {
        let rows: Vec<_> = chunk.iter().map(clipped).collect();
        db::query!(
            "UPDATE companies t SET score = v.score, score_reasons = nullif(v.reasons, '')
             FROM (VALUES {...rows(id, score, reasons)}) AS v(id, score, reasons)
             WHERE t.workspace_id = {workspace_id} AND t.id = v.id::uuid
               AND (t.score IS DISTINCT FROM v.score::smallint OR t.score_reasons IS DISTINCT FROM nullif(v.reasons, ''))"
        )
        .statement()
        .await?;
    }

    Ok(())
}

pub async fn score_records() -> laravel::Result<()> {
    let workspaces = db::query!(
        "SELECT id FROM workspaces WHERE deletion_requested_at IS NULL AND suspended_at IS NULL ORDER BY id"
    )
    .select_as::<Uuid>()
    .await?;
    for workspace_id in workspaces {
        crate::tenancy::run(workspace_id, async || score_workspace(workspace_id).await).await?;
    }

    Ok(())
}

fn clipped(score: &Score) -> Score {
    Score {
        reasons: score.reasons.chars().take(256).collect(),
        ..score.clone()
    }
}

async fn contact_scores(workspace_id: Uuid, only: Option<Uuid>) -> laravel::Result<Vec<Score>> {
    let now = laravel::now().timestamp();
    db::query!(
        "SELECT c.id,
            least(100, least(s.replies, 4) * 5 + least(s.meetings, 2) * 10
                + CASE WHEN s.last_touch >= {now}::timestamptz - interval '7 days' THEN 20
                       WHEN s.last_touch >= {now}::timestamptz - interval '30 days' THEN 10 ELSE 0 END
                + ((c.email IS NOT NULL)::int + (c.phone IS NOT NULL)::int + (c.job_title IS NOT NULL)::int
                   + (c.company_id IS NOT NULL)::int) * 5
                + s.open_deal::int * 10 + s.won::int * 10 + s.clicked::int * 5)::smallint AS score,
            concat_ws(', ',
                CASE WHEN s.replies > 0 THEN s.replies || CASE WHEN s.replies = 1 THEN ' reply' ELSE ' replies' END || ' this month' END,
                CASE WHEN s.meetings > 0 THEN s.meetings || CASE WHEN s.meetings = 1 THEN ' call or meeting' ELSE ' calls or meetings' END || ' lately' END,
                CASE WHEN s.clicked THEN 'clicked an email link' END,
                CASE WHEN s.last_touch >= {now}::timestamptz - interval '7 days' THEN 'in touch this week'
                     WHEN s.last_touch IS NULL THEN 'no contact yet' END,
                CASE WHEN s.open_deal THEN 'an open deal' END,
                CASE WHEN s.won THEN 'bought before' END) AS reasons
        FROM contacts c
        CROSS JOIN LATERAL (SELECT
            (SELECT count(*) FROM messages m WHERE m.workspace_id = c.workspace_id AND m.contact_id = c.id AND m.deleted_at IS NULL
                AND m.direction = 'inbound' AND m.sent_at >= {now}::timestamptz - interval '30 days') AS replies,
            (SELECT count(*) FROM activities a WHERE a.workspace_id = c.workspace_id AND a.contact_id = c.id AND a.deleted_at IS NULL
                AND a.kind IN ('call', 'meeting')
                AND coalesce(a.completed_at, a.due_at, a.created_at) BETWEEN {now}::timestamptz - interval '60 days' AND {now}) AS meetings,
            greatest(
                (SELECT max(m.sent_at) FROM messages m WHERE m.workspace_id = c.workspace_id AND m.contact_id = c.id AND m.deleted_at IS NULL),
                (SELECT max(coalesce(a.completed_at, a.created_at)) FROM activities a WHERE a.workspace_id = c.workspace_id
                    AND a.contact_id = c.id AND a.deleted_at IS NULL AND a.kind <> 'task')) AS last_touch,
            EXISTS (SELECT 1 FROM deals d WHERE d.workspace_id = c.workspace_id AND d.contact_id = c.id
                AND d.deleted_at IS NULL AND d.status = 'open') AS open_deal,
            EXISTS (SELECT 1 FROM deals d WHERE d.workspace_id = c.workspace_id AND d.contact_id = c.id
                AND d.deleted_at IS NULL AND d.status = 'won') AS won,
            EXISTS (SELECT 1 FROM messages m WHERE m.workspace_id = c.workspace_id AND m.contact_id = c.id AND m.deleted_at IS NULL
                AND m.direction = 'outbound' AND m.clicked_at >= {now}::timestamptz - interval '30 days') AS clicked
        ) s
        WHERE c.workspace_id = {workspace_id} AND c.deleted_at IS NULL AND ({only}::uuid IS NULL OR c.id = {only})"
    )
    .select_as::<Score>()
    .await
}

async fn company_scores(workspace_id: Uuid, only: Option<Uuid>) -> laravel::Result<Vec<Score>> {
    let now = laravel::now().timestamp();
    db::query!(
        "SELECT o.id,
            least(100, least(s.replies, 4) * 5 + least(s.meetings, 2) * 10
                + CASE WHEN s.last_touch >= {now}::timestamptz - interval '7 days' THEN 20
                       WHEN s.last_touch >= {now}::timestamptz - interval '30 days' THEN 10 ELSE 0 END
                + ((o.website IS NOT NULL)::int + (o.email IS NOT NULL)::int + (o.phone IS NOT NULL)::int
                   + (o.city IS NOT NULL)::int) * 5
                + s.open_deal::int * 10 + s.won::int * 10)::smallint AS score,
            concat_ws(', ',
                CASE WHEN s.replies > 0 THEN s.replies || CASE WHEN s.replies = 1 THEN ' reply' ELSE ' replies' END || ' this month' END,
                CASE WHEN s.meetings > 0 THEN s.meetings || CASE WHEN s.meetings = 1 THEN ' call or meeting' ELSE ' calls or meetings' END || ' lately' END,
                CASE WHEN s.last_touch >= {now}::timestamptz - interval '7 days' THEN 'in touch this week'
                     WHEN s.last_touch IS NULL THEN 'no contact yet' END,
                CASE WHEN s.open_deal THEN 'an open deal' END,
                CASE WHEN s.won THEN 'bought before' END) AS reasons
        FROM companies o
        CROSS JOIN LATERAL (SELECT
            (SELECT count(*) FROM messages m WHERE m.workspace_id = o.workspace_id AND m.deleted_at IS NULL AND m.direction = 'inbound'
                AND m.sent_at >= {now}::timestamptz - interval '30 days'
                AND (m.company_id = o.id OR m.contact_id IN (SELECT c.id FROM contacts c WHERE c.workspace_id = o.workspace_id
                    AND c.company_id = o.id))) AS replies,
            (SELECT count(*) FROM activities a WHERE a.workspace_id = o.workspace_id AND a.deleted_at IS NULL
                AND a.kind IN ('call', 'meeting')
                AND coalesce(a.completed_at, a.due_at, a.created_at) BETWEEN {now}::timestamptz - interval '60 days' AND {now}
                AND (a.company_id = o.id OR a.contact_id IN (SELECT c.id FROM contacts c WHERE c.workspace_id = o.workspace_id
                    AND c.company_id = o.id))) AS meetings,
            greatest(
                (SELECT max(m.sent_at) FROM messages m WHERE m.workspace_id = o.workspace_id AND m.deleted_at IS NULL
                    AND (m.company_id = o.id OR m.contact_id IN (SELECT c.id FROM contacts c WHERE c.workspace_id = o.workspace_id
                        AND c.company_id = o.id))),
                (SELECT max(coalesce(a.completed_at, a.created_at)) FROM activities a WHERE a.workspace_id = o.workspace_id
                    AND a.deleted_at IS NULL AND a.kind <> 'task'
                    AND (a.company_id = o.id OR a.contact_id IN (SELECT c.id FROM contacts c WHERE c.workspace_id = o.workspace_id
                        AND c.company_id = o.id)))) AS last_touch,
            EXISTS (SELECT 1 FROM deals d WHERE d.workspace_id = o.workspace_id AND d.company_id = o.id
                AND d.deleted_at IS NULL AND d.status = 'open') AS open_deal,
            EXISTS (SELECT 1 FROM deals d WHERE d.workspace_id = o.workspace_id AND d.company_id = o.id
                AND d.deleted_at IS NULL AND d.status = 'won') AS won
        ) s
        WHERE o.workspace_id = {workspace_id} AND o.deleted_at IS NULL AND ({only}::uuid IS NULL OR o.id = {only})"
    )
    .select_as::<Score>()
    .await
}
