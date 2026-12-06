use laravel::auth::Authenticated;
use laravel::db;
use laravel::http::{NoContent, UploadedFile};
use laravel::inertia::{self, Page, props};
use laravel::model::{create, update};
use laravel::numeric::Decimal;
use laravel::prelude::*;
use laravel::storage;
use laravel::str::Uuid;
use laravel::validation::{Sometimes, invalid};
use serde::{Deserialize, Serialize};

use crate::agents::explain;
use crate::ai::{self, AiError, KnowledgeJob, SetupPlan};
use crate::http::handlers::{accounts, activities, deals, partners, records};
use crate::models::{
    Activity, ActivityKind, AiProvider, Channel, Entity, FieldKind, KnowledgeSource, Pipeline, PipelineStage,
    RecordLink, User, Workspace,
};
use crate::money::Money;
use crate::tenancy::Tenant;

#[derive(Deserialize)]
pub struct RecordParams {
    entity: String,
    record: Uuid,
}

#[derive(Deserialize)]
pub struct DealParams {
    deal: Uuid,
}

#[derive(Deserialize)]
pub struct CompanyParams {
    company: Uuid,
}

#[derive(Deserialize)]
pub struct SourceParams {
    source: Uuid,
}

async fn resolve_subject(tenant: &Tenant, params: &RecordParams) -> laravel::Result<(Entity, Uuid)> {
    let Some(entity) = Entity::parse(&params.entity) else {
        laravel::abort!(404);
    };
    if !entity.is_linkable() || !tenant.offers(entity) {
        laravel::abort!(404);
    }
    tenant
        .scope(async || match entity {
            Entity::Deal => deals::api_find(tenant, params.record).await.map(|_| ()),
            Entity::Company => accounts::companies::find(tenant, params.record).await.map(|_| ()),
            Entity::Contact => accounts::contacts::find(tenant, params.record).await.map(|_| ()),
            Entity::Partner => partners::find(tenant, params.record).await.map(|_| ()),
            _ => laravel::abort!(404),
        })
        .await?;
    Ok((entity, params.record))
}

pub async fn summarize(tenant: Tenant, Params(params): Params<RecordParams>) -> laravel::Result<Redirect> {
    let (entity, id) = resolve_subject(&tenant, &params).await?;
    if entity == Entity::Deal {
        ai::score_deal(tenant.workspace_id, id).await?;
    }
    if let Err(err) = ai::summarize(&tenant, entity, id).await {
        return Err(explain(&err));
    }
    inertia::flash("toast", "Summary written.")?;
    Ok(Redirect::back())
}

pub async fn store_fit(tenant: Tenant, Params(params): Params<RecordParams>) -> laravel::Result<Redirect> {
    let (entity, id) = resolve_subject(&tenant, &params).await?;
    if entity != Entity::Contact && entity != Entity::Company {
        laravel::abort!(404);
    }
    match ai::judge_fit(&tenant, entity, id).await {
        Ok(fit) => {
            inertia::flash("toast", format!("Fit: {}.", fit.fit))?;
            Ok(Redirect::back())
        }
        Err(AiError::NoIdealCustomer) => invalid!(ai => "Describe a good customer under Settings, Forms first."),
        Err(err) => Err(explain(&err)),
    }
}

pub async fn assess_health(tenant: Tenant, Params(params): Params<DealParams>) -> laravel::Result<Redirect> {
    tenant
        .scope(async || deals::api_find(&tenant, params.deal).await)
        .await?;
    if let Err(err) = ai::assess_deal(&tenant, params.deal, Some(tenant.user_id)).await {
        return Err(explain(&err));
    }
    inertia::flash("toast", "Deal assessed.")?;
    Ok(Redirect::back())
}

#[laravel::input]
#[validate(authenticated)]
pub struct DraftRequest {
    channel: Channel,
    #[validate(max_length(2000))]
    instruction: Option<String>,
}

pub async fn draft(
    tenant: Tenant,
    Params(params): Params<RecordParams>,
    Valid(form): Valid<DraftRequest>,
) -> laravel::Result<Json<ai::Draft>> {
    let (entity, id) = resolve_subject(&tenant, &params).await?;
    let instruction = form.instruction.as_deref().unwrap_or("");
    match ai::draft_message(&tenant, entity, id, form.channel, instruction).await {
        Ok(draft) => Ok(Json(draft)),
        Err(err) => Err(explain(&err)),
    }
}

#[laravel::input]
#[validate(authenticated)]
pub struct NotesRequest {
    #[validate(max_length(400000))]
    transcript: Option<String>,
    #[validate(file, extensions("txt", "vtt", "srt", "md"), max_kilobytes(2048))]
    file: Option<UploadedFile>,
}

#[derive(Serialize)]
struct NoteResult {
    activity_id: Uuid,
    action_items: Vec<ai::Suggestion>,
    value: String,
    close_date: String,
}

pub async fn notes(
    tenant: Tenant,
    Params(params): Params<RecordParams>,
    Valid(form): Valid<NotesRequest>,
) -> laravel::Result<Redirect> {
    let (entity, id) = resolve_subject(&tenant, &params).await?;
    let transcript = if let Some(file) = form.file {
        let bytes = file.bytes().await?;
        String::from_utf8_lossy(&bytes).into_owned()
    } else {
        form.transcript.unwrap_or_default()
    };
    if transcript.trim().is_empty() {
        invalid!(transcript => "Paste a transcript or attach a text file.");
    }
    let notes = ai::meeting_notes(&tenant, entity, id, &transcript)
        .await
        .map_err(|err| explain(&err))?;

    let mut body = notes.summary.clone();
    if !notes.action_items.is_empty() {
        body.push_str("\n\nFollow-ups:");
        for item in &notes.action_items {
            body.push_str(&format!("\n- {}", item.subject));
        }
    }
    let link = RecordLink::to(entity, id);
    let now = laravel::now().timestamp();
    let activity = tenant
        .scope(async || {
            create!(Activity {
                workspace_id: tenant.workspace_id,
                kind: ActivityKind::Meeting,
                subject: "Meeting notes",
                body: Some(body.as_str()),
                completed_at: Some(now),
                creator_id: tenant.user_id,
                deal_id: link.deal_id,
                company_id: link.company_id,
                contact_id: link.contact_id,
                partner_id: link.partner_id,
                object_id: link.object_id,
            })
            .await
        })
        .await?;

    inertia::flash(
        "ai_notes",
        NoteResult {
            activity_id: activity.id,
            action_items: notes.action_items,
            value: notes.value,
            close_date: notes.close_date,
        },
    )?;
    inertia::flash("toast", "Notes saved to the timeline.")?;
    Ok(Redirect::back())
}

#[laravel::input]
#[validate(authenticated)]
pub struct Recording {
    #[validate(
        required,
        file,
        extensions("mp3", "wav", "m4a", "aac", "ogg", "flac", "webm", "mp4"),
        max_kilobytes(20480)
    )]
    file: UploadedFile,
    id: Option<Uuid>,
}

pub async fn store_recording(
    tenant: Tenant,
    Params(params): Params<RecordParams>,
    Valid(form): Valid<Recording>,
) -> laravel::Result<Redirect> {
    let (entity, id) = resolve_subject(&tenant, &params).await?;
    let ext = form.file.extension().unwrap_or("mp3").to_owned();
    let audio = form.file.bytes().await?;
    let transcript = ai::transcribe(tenant.workspace_id, Some(tenant.user_id), &audio, &ext)
        .await
        .map_err(|err| explain(&err))?;
    let notes = ai::meeting_notes(&tenant, entity, id, &transcript)
        .await
        .map_err(|err| explain(&err))?;

    let mut body = notes.summary.clone();
    if !notes.action_items.is_empty() {
        body.push_str("\n\nFollow-ups:");
        for item in &notes.action_items {
            body.push_str(&format!("\n- {}", item.subject));
        }
    }
    body.push_str("\n\nTranscript:\n");
    body.push_str(&transcript);

    let link = RecordLink::to(entity, id);
    let now = laravel::now().timestamp();
    tenant
        .scope(async || {
            create!(Activity {
                workspace_id: tenant.workspace_id,
                kind: ActivityKind::Call,
                subject: "Call recording",
                body: Some(body.as_str()),
                completed_at: Some(now),
                creator_id: tenant.user_id,
                deal_id: link.deal_id,
                company_id: link.company_id,
                contact_id: link.contact_id,
                partner_id: link.partner_id,
                object_id: link.object_id,
            })
            .await
        })
        .await?;

    inertia::flash(
        "ai_notes",
        NoteResult {
            activity_id: Uuid::nil(),
            action_items: notes.action_items,
            value: notes.value,
            close_date: notes.close_date,
        },
    )?;
    inertia::flash("toast", "Recording transcribed and saved to the timeline.")?;
    Ok(Redirect::back())
}

pub async fn store_voice_note(
    tenant: Tenant,
    Valid(form): Valid<Recording>,
) -> laravel::Result<Json<serde_json::Value>> {
    let Some(capture_id) = form.id else {
        invalid!(id => "Send the voice note's id.");
    };
    let ext = form.file.extension().unwrap_or("mp3").to_owned();
    let audio = form.file.bytes().await?;
    let transcript = ai::transcribe(tenant.workspace_id, Some(tenant.user_id), &audio, &ext)
        .await
        .map_err(|err| explain(&err))?;
    activities::captures::save(
        &tenant,
        &activities::captures::Captured {
            id: capture_id.to_string(),
            kind: ActivityKind::Note,
            text: format!("Voice note\n{transcript}"),
            due_at: None,
        },
    )
    .await?;
    Ok(Json(serde_json::json!({
        "saved": [capture_id],
        "transcript": transcript,
    })))
}

#[laravel::input]
#[validate(authenticated)]
pub struct SetupDescription {
    #[validate(required, max_length(2000))]
    description: String,
}

pub async fn store_plan(tenant: Tenant, Valid(form): Valid<SetupDescription>) -> laravel::Result<Json<SetupPlan>> {
    tenant.require_manager()?;
    match ai::plan_workspace(&tenant, &form.description).await {
        Ok(plan) => Ok(Json(plan)),
        Err(err) => Err(explain(&err)),
    }
}

#[laravel::input]
#[validate(authenticated)]
pub struct SetupForm {
    plan: SetupPlan,
}

pub async fn store_setup(tenant: Tenant, Valid(form): Valid<SetupForm>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    let pipelines = apply_pipelines(&tenant, &form.plan.pipelines).await?;
    let fields = apply_fields(&tenant, &form.plan.fields).await?;
    let mut tags = 0usize;
    for raw in &form.plan.tags {
        let name = raw.trim();
        if name.is_empty() || name.chars().count() > 64 || tags == 20 {
            continue;
        }
        tenant
            .scope(async || records::ensure_tag(&tenant, name, "#6366f1").await)
            .await?;
        tags += 1;
    }
    if pipelines + fields + tags == 0 {
        invalid!(plan => "Keep at least one pipeline, field or tag to set up.");
    }
    inertia::flash(
        "toast",
        format!(
            "Set up {pipelines} {}, {fields} {} and {tags} {}.",
            plural(pipelines, "pipeline"),
            plural(fields, "field"),
            plural(tags, "tag"),
        ),
    )?;
    Ok(Redirect::back())
}

async fn apply_pipelines(tenant: &Tenant, planned: &[ai::PlannedPipeline]) -> laravel::Result<usize> {
    let ws = tenant.workspace_id;
    tenant
        .scope(async || {
            let existing = Pipeline::query()
                .filter(Pipeline::workspace_id.eq(ws))
                .order_by(Pipeline::position)
                .order_by(Pipeline::id)
                .get()
                .await?;
            let dealt = db::query!("SELECT EXISTS (SELECT 1 FROM deals WHERE workspace_id = {ws})")
                .scalar::<bool>()
                .await?
                .unwrap_or(false);
            let mut made = 0usize;
            for plan in planned {
                let name = plan.name.trim();
                let stages: Vec<_> = plan
                    .stages
                    .iter()
                    .filter(|s| !s.name.trim().is_empty() && s.name.trim().chars().count() <= 64)
                    .take(10)
                    .collect();
                if name.is_empty() || name.chars().count() > 64 || stages.len() < 2 || made == 3 {
                    continue;
                }
                let pipeline = if made == 0 && existing.len() == 1 && !dealt {
                    let mut p = existing[0].clone();
                    let pid = p.id;
                    db::query!("DELETE FROM pipeline_stages WHERE workspace_id = {ws} AND pipeline_id = {pid}")
                        .statement()
                        .await?;
                    update!(p { name }).await?;
                    p
                } else {
                    create!(Pipeline {
                        workspace_id: ws,
                        name,
                        position: (existing.len() + made) as i32,
                    })
                    .await?
                };
                for (position, stage) in stages.iter().enumerate() {
                    create!(PipelineStage {
                        workspace_id: ws,
                        pipeline_id: pipeline.id,
                        name: stage.name.trim(),
                        position: position as i32,
                        probability: stage.probability.clamp(0, 100),
                        rot_days: (stage.rot_days > 0).then_some(stage.rot_days.min(365)),
                    })
                    .await?;
                }
                made += 1;
            }
            Ok(made)
        })
        .await
}

async fn apply_fields(tenant: &Tenant, planned: &[ai::PlannedField]) -> laravel::Result<usize> {
    let ws = tenant.workspace_id;
    let mut made = 0usize;
    for plan in planned {
        let Some(entity) = Entity::parse(&plan.entity) else {
            continue;
        };
        if !matches!(entity, Entity::Deal | Entity::Contact | Entity::Company) {
            continue;
        }
        let Ok(kind) = serde_json::from_value::<FieldKind>(serde_json::json!(plan.kind)) else {
            continue;
        };
        let label = plan.label.trim();
        if label.is_empty() || label.chars().count() > 128 || made == 12 {
            continue;
        }
        let ent = entity.as_str();
        let taken = tenant
            .scope(async || {
                Ok(db::query!(
                    "SELECT EXISTS (SELECT 1 FROM custom_fields WHERE workspace_id = {ws} AND entity = {ent} AND lower(label) = lower({label}))"
                )
                .scalar::<bool>()
                .await?
                .unwrap_or(false))
            })
            .await?;
        if taken {
            continue;
        }
        if kind.has_options() && plan.options.is_empty() {
            continue;
        }
        let options = if kind.has_options() {
            plan.options.clone()
        } else {
            Vec::new()
        };
        records::create_field(
            tenant,
            records::NewField {
                entity,
                object_type_id: None,
                label: label.to_owned(),
                kind,
                options,
            },
        )
        .await?;
        made += 1;
    }
    Ok(made)
}

fn plural(count: usize, word: &str) -> String {
    if count == 1 {
        word.to_owned()
    } else {
        format!("{word}s")
    }
}

pub async fn knowledge(tenant: Tenant) -> laravel::Result<Page> {
    let sources = tenant
        .scope(async || {
            KnowledgeSource::query()
                .with(KnowledgeSource::creator)
                .filter(KnowledgeSource::workspace_id.eq(tenant.workspace_id) & KnowledgeSource::is_live())
                .order_by(KnowledgeSource::created_at.desc())
                .order_by(KnowledgeSource::id.desc())
                .get()
                .await
        })
        .await?;
    let ai_ready = ai::ready(tenant.workspace_id).await.is_ok();
    let legacy_formats = serde_json::json!({
        "doc": ai::legacy_format_message("doc"),
        "xls": ai::legacy_format_message("xls"),
        "ppt": ai::legacy_format_message("ppt"),
    });
    Ok(inertia::render(
        "settings/Knowledge",
        props! { sources, ai_ready, legacy_formats },
    ))
}

#[laravel::input]
#[validate(authenticated)]
pub struct KnowledgeForm {
    #[validate(required, max_length(256))]
    title: String,
    #[validate(required, max_length(16))]
    kind: String,
    #[validate(max_length(52428800))]
    text: Option<String>,
    #[validate(url, max_length(2048))]
    url: Option<String>,
    #[validate(file, max_kilobytes(51200))]
    file: Option<UploadedFile>,
    #[serde(default)]
    #[validate(min_value(0), max_value(365))]
    refresh_days: i32,
}

pub async fn store_knowledge(tenant: Tenant, Valid(form): Valid<KnowledgeForm>) -> laravel::Result<Redirect> {
    let kind = form.kind.as_str();
    if !matches!(kind, "text" | "url" | "file") {
        invalid!(kind => "Choose text, url, or file.");
    }
    let source_id = laravel::str::uuid7();
    let mut url_val = None;
    let mut refresh_days = 0;
    let mut next_refresh_at = None;
    let mut job = KnowledgeJob {
        workspace_id: tenant.workspace_id,
        source_id,
        text: String::new(),
        file: String::new(),
        extension: String::new(),
    };

    match kind {
        "text" => {
            let Some(text) = form.text.filter(|t| !t.trim().is_empty()) else {
                invalid!(text => "Enter some text to learn from.");
            };
            job.text = text;
        }
        "url" => {
            let Some(u) = form.url.filter(|u| !u.trim().is_empty()) else {
                invalid!(url => "Enter a URL to read.");
            };
            url_val = Some(u);
            refresh_days = form.refresh_days;
            next_refresh_at = ai::schedule_knowledge(form.refresh_days);
        }
        "file" => {
            let Some(file) = form.file else {
                invalid!(file => "Choose a file to upload.");
            };
            let ext = file.extension().unwrap_or_default().to_ascii_lowercase();
            if let Some(msg) = ai::legacy_format_message(&ext) {
                invalid!(file => msg);
            }
            if !ai::KNOWLEDGE_EXTENSIONS.contains(&ext.as_str()) {
                invalid!(file => "Choose a supported document format.");
            }
            let path = file
                .store_as(
                    format!("knowledge/{}", tenant.workspace_id),
                    format!("{source_id}.{ext}"),
                )
                .await?;
            job.extension = ext;
            job.file = path;
        }
        _ => {}
    }

    let title = form.title.trim().to_owned();
    let stored_file = job.file.clone();
    let created = tenant
        .scope(async || {
            create!(KnowledgeSource {
                id: source_id,
                workspace_id: tenant.workspace_id,
                title: title.as_str(),
                kind,
                url: url_val.as_deref(),
                refresh_days,
                next_refresh_at,
                creator_id: tenant.user_id,
            })
            .await
        })
        .await;
    if let Err(err) = created {
        if !stored_file.is_empty() {
            let _ = storage::delete(&stored_file).await;
        }
        return Err(err);
    }
    let _ = job.dispatch().await;
    inertia::flash("toast", format!("{title} added. The assistant can use it in a moment."))?;
    Ok(Redirect::back())
}

#[laravel::input]
#[validate(authenticated)]
pub struct KnowledgeRefreshForm {
    #[serde(default)]
    #[validate(min_value(0), max_value(365))]
    days: i32,
    #[serde(default)]
    now: bool,
}

pub async fn schedule_knowledge(
    tenant: Tenant,
    Params(params): Params<SourceParams>,
    Valid(form): Valid<KnowledgeRefreshForm>,
) -> laravel::Result<NoContent> {
    let can_manage = tenant.role.can_manage_workspace();
    tenant
        .scope(async || {
            let mut source = KnowledgeSource::query()
                .filter(
                    KnowledgeSource::workspace_id.eq(tenant.workspace_id)
                        & KnowledgeSource::id.eq(params.source)
                        & KnowledgeSource::kind.eq("url")
                        & KnowledgeSource::is_live(),
                )
                .lock_for_update()
                .first_or_fail()
                .await?;
            if source.creator_id != tenant.user_id && !can_manage {
                laravel::abort!(403);
            }
            let next = ai::schedule_knowledge(form.days);
            let status = if form.now && source.chunks == 0 {
                "pending".to_owned()
            } else {
                source.status.clone()
            };
            let err_val = if form.now && source.chunks == 0 {
                None
            } else {
                source.error.clone()
            };
            update!(source {
                refresh_days: form.days,
                next_refresh_at: next,
                status: status.as_str(),
                error: err_val.as_deref(),
            })
            .await?;
            Ok(source.id)
        })
        .await?;
    if form.now {
        let _ = (KnowledgeJob {
            workspace_id: tenant.workspace_id,
            source_id: params.source,
            text: String::new(),
            file: String::new(),
            extension: String::new(),
        })
        .dispatch()
        .await;
    }
    Ok(NoContent)
}

pub async fn destroy_knowledge(tenant: Tenant, Params(params): Params<SourceParams>) -> laravel::Result<Redirect> {
    let can_manage = tenant.role.can_manage_workspace();
    tenant
        .scope(async || {
            let mut source = KnowledgeSource::query()
                .filter(
                    KnowledgeSource::workspace_id.eq(tenant.workspace_id)
                        & KnowledgeSource::id.eq(params.source)
                        & KnowledgeSource::is_live(),
                )
                .first_or_fail()
                .await?;
            if source.creator_id != tenant.user_id && !can_manage {
                laravel::abort!(403);
            }
            let ws = tenant.workspace_id;
            let sid = source.id;
            db::query!(
                "DELETE FROM embeddings WHERE workspace_id = {ws} AND entity = 'knowledge'
                 AND record_id IN (SELECT id FROM knowledge_chunks WHERE workspace_id = {ws} AND source_id = {sid})"
            )
            .statement()
            .await?;
            update!(source {
                deleted_at: Some(laravel::now().timestamp()),
            })
            .await
        })
        .await?;
    inertia::flash("toast", "Removed. The assistant no longer uses it.")?;
    Ok(Redirect::back())
}

pub async fn enrich(tenant: Tenant, Params(params): Params<CompanyParams>) -> laravel::Result<Redirect> {
    let filled = enrich_company(&tenant, params.company).await?;
    if filled == 0 {
        inertia::flash("toast", "No empty fields could be filled from their website.")?;
    } else {
        inertia::flash("toast", format!("Filled in {filled} {}.", plural(filled, "field")))?;
    }
    Ok(Redirect::back())
}

pub async fn enrich_company(tenant: &Tenant, id: Uuid) -> laravel::Result<usize> {
    let company = tenant
        .scope(async || accounts::companies::find(tenant, id).await)
        .await?;
    let profile = ai::enrich(tenant, &company).await.map_err(|err| explain(&err))?;

    let mut filled = 0usize;
    tenant
        .scope(async || {
            let mut company = accounts::companies::find(tenant, id).await?;
            let city = if company.city.as_deref().is_none_or(str::is_empty) && !profile.city.trim().is_empty() {
                filled += 1;
                Some(profile.city.trim().chars().take(128).collect::<String>())
            } else {
                company.city.clone()
            };
            let phone = if company.phone.as_deref().is_none_or(str::is_empty) && !profile.phone.trim().is_empty() {
                filled += 1;
                Some(profile.phone.replace(' ', "").chars().take(16).collect::<String>())
            } else {
                company.phone.clone()
            };
            let email = if company.email.as_deref().is_none_or(str::is_empty) && !profile.email.trim().is_empty() {
                filled += 1;
                Some(
                    profile
                        .email
                        .trim()
                        .to_ascii_lowercase()
                        .chars()
                        .take(256)
                        .collect::<String>(),
                )
            } else {
                company.email.clone()
            };
            let country = if company.country.as_deref().is_none_or(str::is_empty) && profile.country.trim().len() == 2 {
                filled += 1;
                Some(profile.country.trim().to_ascii_uppercase())
            } else {
                company.country.clone()
            };
            let notes = if !profile.description.trim().is_empty()
                && !company.notes.as_deref().is_some_and(|n| n.contains("About: "))
            {
                filled += 1;
                let mut about = format!("About: {}", profile.description.trim());
                if !profile.size.trim().is_empty() {
                    about.push_str(&format!(" Size: {}.", profile.size.trim()));
                }
                if let Some(existing) = company.notes.as_deref().filter(|n| !n.is_empty()) {
                    Some(format!("{about}\n\n{existing}"))
                } else {
                    Some(about)
                }
            } else {
                company.notes.clone()
            };
            update!(company {
                city: city.as_deref(),
                phone: phone.as_deref(),
                email: email.as_deref(),
                country: country.as_deref(),
                notes: notes.as_deref(),
            })
            .await
        })
        .await?;
    Ok(filled)
}

#[laravel::input]
#[validate(authenticated)]
pub struct AiSettings {
    enabled: Option<bool>,
    provider: Option<AiProvider>,
    #[validate(max_length(512))]
    openrouter_key: Sometimes<Option<String>>,
    #[validate(max_length(512))]
    anthropic_key: Sometimes<Option<String>>,
    #[validate(max_length(512))]
    openai_key: Sometimes<Option<String>>,
    #[validate(max_length(64))]
    model: Sometimes<Option<String>>,
    #[validate(max_length(64))]
    quick_model: Sometimes<Option<String>>,
    applies_changes: Option<bool>,
    sends_messages: Option<bool>,
    budget: Sometimes<Option<String>>,
    #[validate(max_length(2000))]
    ideal_customer: Sometimes<Option<String>>,
}

pub async fn update_settings(
    tenant: Tenant,
    Authenticated(_user): Authenticated<User>,
    Valid(form): Valid<AiSettings>,
) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            let mut workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
            let provider = form.provider.unwrap_or(workspace.ai_provider);
            let mut model = workspace.ai_model.clone();
            let mut quick_model = workspace.ai_quick_model.clone();
            if form.provider.is_some() {
                if model.as_deref().is_some_and(|m| !ai::offers_for(provider, m)) {
                    model = None;
                }
                if quick_model.as_deref().is_some_and(|m| !ai::offers_for(provider, m)) {
                    quick_model = None;
                }
            }
            match &form.model {
                Sometimes::Missing => {}
                Sometimes::Present(None) => model = None,
                Sometimes::Present(Some(m)) if m.is_empty() => model = None,
                Sometimes::Present(Some(m)) if ai::offers_for(provider, m) => model = Some(m.clone()),
                _ => invalid!(model => "Pick one of the offered models."),
            }
            match &form.quick_model {
                Sometimes::Missing => {}
                Sometimes::Present(None) => quick_model = None,
                Sometimes::Present(Some(m)) if m.is_empty() => quick_model = None,
                Sometimes::Present(Some(m)) if ai::offers_for(provider, m) => quick_model = Some(m.clone()),
                _ => invalid!(quick_model => "Pick one of the offered models."),
            }
            let budget_minor = match &form.budget {
                Sometimes::Missing => workspace.ai_budget_minor,
                Sometimes::Present(None) => None,
                Sometimes::Present(Some(raw)) if raw.trim().is_empty() => None,
                Sometimes::Present(Some(raw)) => {
                    let clean = raw.trim().replace(',', "");
                    let Ok(dec) = clean.parse::<Decimal>() else {
                        invalid!(budget => "Enter a monthly budget in dollars, such as 25.");
                    };
                    let Some(m) = Money::from_decimal(&dec, &workspace.ai_budget_currency) else {
                        invalid!(budget => "Enter a monthly budget in dollars, such as 25.");
                    };
                    if m.minor < 0 {
                        invalid!(budget => "Enter a monthly budget in dollars, such as 25.");
                    }
                    Some(m.minor)
                }
            };
            let resolve_key = |incoming: &Sometimes<Option<String>>, current: Option<String>| match incoming {
                Sometimes::Missing => current,
                Sometimes::Present(None) => None,
                Sometimes::Present(Some(s)) => {
                    let t = s.trim();
                    if t.is_empty() { None } else { Some(t.to_owned()) }
                }
            };
            let or_key = resolve_key(
                &form.openrouter_key,
                workspace.ai_openrouter_key.as_ref().map(|e| e.as_str().to_owned()),
            );
            let ant_key = resolve_key(
                &form.anthropic_key,
                workspace.ai_anthropic_key.as_ref().map(|e| e.as_str().to_owned()),
            );
            let oai_key = resolve_key(
                &form.openai_key,
                workspace.ai_openai_key.as_ref().map(|e| e.as_str().to_owned()),
            );
            let ideal_customer = match &form.ideal_customer {
                Sometimes::Missing => workspace.ideal_customer.clone(),
                Sometimes::Present(val) => val.clone(),
            };
            update!(workspace {
                ai_enabled: form.enabled.unwrap_or(workspace.ai_enabled),
                ai_provider: provider,
                ai_openrouter_key: or_key.as_deref(),
                ai_anthropic_key: ant_key.as_deref(),
                ai_openai_key: oai_key.as_deref(),
                ai_model: model.as_deref(),
                ai_quick_model: quick_model.as_deref(),
                ai_applies_changes: form.applies_changes.unwrap_or(workspace.ai_applies_changes),
                ai_sends_messages: form.sends_messages.unwrap_or(workspace.ai_sends_messages),
                ai_budget_minor: budget_minor,
                ideal_customer: ideal_customer.as_deref(),
            })
            .await
        })
        .await?;
    inertia::flash("toast", "Assistant settings saved.")?;
    Ok(Redirect::back())
}
