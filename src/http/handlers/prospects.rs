use std::collections::HashMap;

use laravel::auth::Authenticated;
use laravel::db;
use laravel::http::NoContent;
use laravel::inertia::{self, Page, props};
use laravel::model::update;
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::Timestamp;
use laravel::validation::invalid;
use serde::{Deserialize, Serialize};

use crate::config::services::Places as PlacesConfig;
use crate::http::handlers::messages;
use crate::models::{
    Activity, Channel, Company, Discovery, DiscoverySearch, DiscoveryStatus, Entity, OutreachEntry, SiteFilter, User,
    Workspace, normalize_phone,
};
use crate::prospecting::{self, Acceptance, DiscoveryJob, QueueInput, SearchInput};
use crate::tenancy::Tenant;

#[derive(Deserialize)]
pub struct CompanyParams {
    company: Uuid,
}

#[derive(Deserialize)]
pub struct DiscoveryParams {
    discovery: Uuid,
}

#[derive(Deserialize)]
pub struct SearchParams {
    search: Uuid,
}

#[derive(Deserialize)]
pub struct OutreachParams {
    outreach: Uuid,
}

#[laravel::query]
pub struct IndexQuery {
    company: Option<Uuid>,
}

#[derive(Serialize, db::FromRow)]
struct StageChoice {
    id: Uuid,
    label: String,
}

#[derive(Serialize, db::FromRow)]
struct ImportChoice {
    id: Uuid,
    file_name: String,
    created_at: Timestamp,
    tasks: i32,
}

pub async fn index(tenant: Tenant, Query(query): Query<IndexQuery>) -> laravel::Result<Page> {
    let workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
    let workspace_id = tenant.workspace_id;
    let user_id = tenant.user_id;

    let (ready, waiting, company, stages, imports, discoveries, searches) = tenant
        .scope(async || {
            let now = laravel::now().timestamp();
            let entries = OutreachEntry::query()
                .with(OutreachEntry::company)
                .filter(
                    OutreachEntry::workspace_id.eq(workspace_id)
                        & OutreachEntry::owner_id.eq(user_id)
                        & OutreachEntry::finished_at.is_null(),
                )
                .order_by(OutreachEntry::priority.desc())
                .order_by(OutreachEntry::due_at)
                .order_by(OutreachEntry::id)
                .get()
                .await?;

            let mut ready = Vec::new();
            let mut waiting = Vec::new();
            for entry in entries {
                if entry.company.outreach_opted_out_at.is_some() {
                    continue;
                }
                if entry.due_at <= now && entry.followed_up_at.is_none() {
                    ready.push(entry);
                } else {
                    waiting.push(entry);
                }
            }

            let selected = match query.company {
                Some(id) => Company::query()
                    .filter(Company::workspace_id.eq(workspace_id) & Company::id.eq(id) & Company::is_live())
                    .first()
                    .await?,
                None => None,
            };

            let stages = db::query!(
                "SELECT s.id, p.name || ' / ' || s.name AS label
                 FROM pipeline_stages s JOIN pipelines p ON p.workspace_id = s.workspace_id AND p.id = s.pipeline_id
                 WHERE s.workspace_id = {workspace_id} AND s.archived_at IS NULL AND p.archived_at IS NULL
                 ORDER BY p.position, s.position, s.id"
            )
            .select_as::<StageChoice>()
            .await?;

            let imports = db::query!(
                "SELECT i.id, i.file_name, i.created_at, count(*)::int AS tasks
                 FROM activities a JOIN imports i ON i.workspace_id = a.workspace_id AND i.id = a.import_id
                 WHERE a.workspace_id = {workspace_id} AND a.kind = 'task' AND a.company_id IS NOT NULL
                   AND a.completed_at IS NULL AND a.deleted_at IS NULL
                   AND (a.assignee_id = {user_id} OR a.assignee_id IS NULL) AND i.undone_at IS NULL
                   AND NOT EXISTS (SELECT 1 FROM outreach_entries e WHERE e.workspace_id = a.workspace_id AND e.company_id = a.company_id)
                 GROUP BY i.id, i.file_name, i.created_at ORDER BY i.created_at DESC, i.id"
            )
            .select_as::<ImportChoice>()
            .await?;

            let discoveries = Discovery::query()
                .filter(Discovery::workspace_id.eq(workspace_id) & Discovery::status.eq(DiscoveryStatus::New))
                .order_by(Discovery::created_at.desc())
                .order_by(Discovery::id)
                .get()
                .await?;

            let searches = DiscoverySearch::query()
                .filter(DiscoverySearch::workspace_id.eq(workspace_id) & DiscoverySearch::is_live())
                .order_by(DiscoverySearch::town)
                .order_by(DiscoverySearch::keyword)
                .order_by(DiscoverySearch::id)
                .get()
                .await?;

            Ok((ready, waiting, selected, stages, imports, discoveries, searches))
        })
        .await?;

    let month = laravel::now().timestamp().strftime("%Y-%m").to_string();
    let used = if workspace.places_month.as_deref() == Some(month.as_str()) {
        workspace.places_used
    } else {
        0
    };
    let places_configured = laravel::config()
        .section::<PlacesConfig>()
        .key
        .as_deref()
        .is_some_and(|k| !k.is_empty());

    let settings = serde_json::json!({
        "monthly_limit": workspace.places_monthly_limit,
        "used": used,
        "places_configured": places_configured,
        "follow_up_days": workspace.outreach_follow_up_days,
        "close_days": workspace.outreach_close_days,
        "lose_deals": workspace.outreach_lose_deals,
        "needs_consent": workspace.outreach_needs_consent,
        "opt_out_words": prospecting::opt_out_words(workspace.outreach_opt_out_words.as_deref()).join("\n"),
    });
    let can_manage = tenant.role.can_manage_workspace();

    Ok(inertia::render(
        "outreach/Index",
        props! { ready, waiting, company, stages, imports, discoveries, searches, settings, can_manage },
    ))
}

#[laravel::input]
#[validate(authenticated)]
pub struct SettingsForm {
    #[validate(min_value(0), max_value(10000000))]
    monthly_limit: Option<i32>,
    #[validate(required, min_value(1), max_value(365))]
    follow_up_days: i32,
    #[validate(required, min_value(1), max_value(3650))]
    close_days: i32,
    #[serde(default)]
    lose_deals: bool,
    #[serde(default)]
    needs_consent: bool,
    #[validate(max_length(4000))]
    opt_out_words: Option<String>,
}

pub async fn settings(tenant: Tenant, Valid(form): Valid<SettingsForm>) -> laravel::Result<NoContent> {
    tenant.require_manager()?;
    let words = form
        .opt_out_words
        .as_deref()
        .map(|raw| prospecting::opt_out_words(Some(raw)).join("\n"));
    let mut workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
    update!(workspace {
        places_monthly_limit: form.monthly_limit,
        outreach_follow_up_days: form.follow_up_days,
        outreach_close_days: form.close_days,
        outreach_lose_deals: form.lose_deals,
        outreach_needs_consent: form.needs_consent,
        outreach_opt_out_words: words.as_deref(),
    })
    .await?;
    Ok(NoContent)
}

#[laravel::input]
#[validate(authenticated)]
pub struct SearchForm {
    #[validate(required, max_length(200))]
    query: String,
    #[serde(default)]
    #[validate(max_length(1024))]
    page: String,
}

pub async fn search_places(
    tenant: Tenant,
    Valid(form): Valid<SearchForm>,
) -> laravel::Result<Json<prospecting::PlacePage>> {
    match prospecting::search_places(&tenant, form.query.trim(), &form.page).await {
        Ok(found) => Ok(Json(found)),
        Err(error) => invalid!(query => error.to_string()),
    }
}

#[laravel::input]
#[validate(authenticated)]
pub struct DirectoryForm {
    #[validate(required, max_length(128))]
    town: String,
    #[validate(required, max_length(128))]
    keyword: String,
}

pub async fn directory(tenant: Tenant, Valid(form): Valid<DirectoryForm>) -> laravel::Result<Json<serde_json::Value>> {
    match prospecting::discover(&tenant, &form.town, &form.keyword).await {
        Ok(found) => Ok(Json(serde_json::json!({ "found": found.len() }))),
        Err(error) => invalid!(keyword => error.to_string()),
    }
}

#[laravel::input]
#[validate(authenticated)]
pub struct AcceptForm {
    #[serde(default)]
    #[validate(max_length(4000))]
    draft: String,
    channel: Option<Channel>,
    #[serde(default)]
    needs_site_problem: bool,
    first_stage_id: Option<Uuid>,
    reply_stage_id: Option<Uuid>,
}

async fn load_discovery(tenant: &Tenant, id: Uuid) -> laravel::Result<Discovery> {
    tenant
        .scope(async || {
            Discovery::query()
                .filter(Discovery::workspace_id.eq(tenant.workspace_id) & Discovery::id.eq(id))
                .first_or_fail()
                .await
        })
        .await
}

pub async fn accept_found(
    tenant: Tenant,
    Params(params): Params<DiscoveryParams>,
    Valid(form): Valid<AcceptForm>,
) -> laravel::Result<Response> {
    let found = load_discovery(&tenant, params.discovery).await?;
    let channel = form.channel.unwrap_or(Channel::Whatsapp);
    if !matches!(channel, Channel::Whatsapp | Channel::Sms) {
        invalid!(channel => "Choose WhatsApp or SMS.");
    }
    let company = match prospecting::accept_discovery(
        &tenant,
        &found,
        Acceptance {
            draft: form.draft,
            channel,
            require_problem: form.needs_site_problem,
            first_stage_id: form.first_stage_id,
            reply_stage_id: form.reply_stage_id,
            queue_search_id: None,
        },
    )
    .await
    {
        Ok(company) => company,
        Err(error) => invalid!(draft => error.to_string()),
    };
    Ok(Json(serde_json::json!({ "id": company.id, "name": company.name }))
        .with_status(201)
        .into_response())
}

pub async fn dismiss_found(tenant: Tenant, Params(params): Params<DiscoveryParams>) -> laravel::Result<NoContent> {
    let found = load_discovery(&tenant, params.discovery).await?;
    prospecting::dismiss_discovery(&tenant, found.id).await?;
    Ok(NoContent)
}

#[laravel::input]
#[validate(authenticated)]
pub struct SearchScheduleForm {
    #[validate(required, max_length(128))]
    town: String,
    #[validate(required, max_length(128))]
    keyword: String,
    #[validate(required, min_value(1), max_value(365))]
    every_days: i32,
    site_filter: SiteFilter,
    #[serde(default)]
    auto_add: bool,
    #[serde(default)]
    auto_queue: bool,
    channel: Channel,
}

impl SearchScheduleForm {
    fn into_input(self) -> SearchInput {
        SearchInput {
            town: self.town,
            keyword: self.keyword,
            every_days: self.every_days,
            site_filter: self.site_filter,
            auto_add: self.auto_add,
            auto_queue: self.auto_queue,
            channel: self.channel,
        }
    }
}

async fn load_saved_search(tenant: &Tenant, id: Uuid) -> laravel::Result<DiscoverySearch> {
    let search = tenant
        .scope(async || {
            DiscoverySearch::query()
                .filter(
                    DiscoverySearch::workspace_id.eq(tenant.workspace_id)
                        & DiscoverySearch::id.eq(id)
                        & DiscoverySearch::is_live(),
                )
                .first_or_fail()
                .await
        })
        .await?;
    if search.owner_id != tenant.user_id && tenant.require_manager().is_err() {
        laravel::abort!(403);
    }
    Ok(search)
}

pub async fn store_search(tenant: Tenant, Valid(form): Valid<SearchScheduleForm>) -> laravel::Result<Response> {
    if !matches!(form.channel, Channel::Whatsapp | Channel::Sms) {
        invalid!(channel => "Choose WhatsApp or SMS.");
    }
    let search = match prospecting::save_search(&tenant, None, form.into_input()).await {
        Ok(search) => search,
        Err(error) => invalid!(town => error.to_string()),
    };
    let _ = DiscoveryJob {
        workspace_id: tenant.workspace_id,
        search_id: search.id,
    }
    .dispatch()
    .await;
    Ok(Json(search).with_status(201).into_response())
}

pub async fn update_search(
    tenant: Tenant,
    Params(params): Params<SearchParams>,
    Valid(form): Valid<SearchScheduleForm>,
) -> laravel::Result<NoContent> {
    if !matches!(form.channel, Channel::Whatsapp | Channel::Sms) {
        invalid!(channel => "Choose WhatsApp or SMS.");
    }
    let search = load_saved_search(&tenant, params.search).await?;
    if let Err(error) = prospecting::save_search(&tenant, Some(search.id), form.into_input()).await {
        invalid!(town => error.to_string());
    }
    let _ = DiscoveryJob {
        workspace_id: tenant.workspace_id,
        search_id: search.id,
    }
    .dispatch()
    .await;
    Ok(NoContent)
}

pub async fn run_search_now(tenant: Tenant, Params(params): Params<SearchParams>) -> laravel::Result<Response> {
    let search = load_saved_search(&tenant, params.search).await?;
    let _ = DiscoveryJob {
        workspace_id: tenant.workspace_id,
        search_id: search.id,
    }
    .dispatch()
    .await;
    Ok(NoContent.with_status(202).into_response())
}

pub async fn destroy_search(tenant: Tenant, Params(params): Params<SearchParams>) -> laravel::Result<NoContent> {
    let mut search = load_saved_search(&tenant, params.search).await?;
    tenant
        .scope(async || {
            update!(search {
                deleted_at: Some(laravel::now().timestamp()),
            })
            .await
        })
        .await?;
    Ok(NoContent)
}

pub async fn check_website(
    tenant: Tenant,
    Params(params): Params<CompanyParams>,
) -> laravel::Result<Json<prospecting::SiteCheck>> {
    let company = prospecting::company(&tenant, params.company).await?;
    let Some(site) = company.website.as_deref() else {
        invalid!(website => "Add a website to this company first.");
    };
    let result = match prospecting::check(site).await {
        Ok(result) => result,
        Err(error) => invalid!(website => error.to_string()),
    };
    if let Err(error) = prospecting::save_check(&tenant, company.id, &result).await {
        invalid!(website => error.to_string());
    }
    Ok(Json(result))
}

pub async fn archive_website(
    tenant: Tenant,
    Params(params): Params<CompanyParams>,
) -> laravel::Result<Json<prospecting::Archive>> {
    let company = prospecting::company(&tenant, params.company).await?;
    let Some(site) = company.website.as_deref() else {
        invalid!(website => "Add a website to this company first.");
    };
    match prospecting::archived(site).await {
        Ok(result) => Ok(Json(result)),
        Err(error) => invalid!(website => error.to_string()),
    }
}

#[laravel::input]
#[validate(authenticated)]
pub struct ArchiveContactForm {
    #[validate(required, max_length(16))]
    field: String,
    #[validate(required, max_length(256))]
    value: String,
}

pub async fn save_archive_contact(
    tenant: Tenant,
    Params(params): Params<CompanyParams>,
    Valid(form): Valid<ArchiveContactForm>,
) -> laravel::Result<NoContent> {
    if form.field != "email" && form.field != "phone" {
        invalid!(field => "Choose email or phone.");
    }
    let company = prospecting::company(&tenant, params.company).await?;
    if let Err(error) = prospecting::save_archived_contact(&tenant, &company, &form.field, &form.value).await {
        invalid!(value => error.to_string());
    }
    Ok(NoContent)
}

pub async fn draft(tenant: Tenant, Params(params): Params<CompanyParams>) -> laravel::Result<Json<serde_json::Value>> {
    let company = prospecting::company(&tenant, params.company).await?;
    match prospecting::draft(&tenant, &company, false).await {
        Ok(body) => Ok(Json(serde_json::json!({ "body": body }))),
        Err(error) => invalid!(draft => error.to_string()),
    }
}

#[laravel::input]
#[validate(authenticated)]
pub struct QueueForm {
    #[validate(required)]
    company_id: Uuid,
    channel: Channel,
    #[validate(required, max_length(4000))]
    draft: String,
    #[validate(max_length(64))]
    segment: Option<String>,
    #[serde(default)]
    #[validate(min_value(0), max_value(100))]
    priority: i32,
    first_stage_id: Option<Uuid>,
    reply_stage_id: Option<Uuid>,
    #[serde(default)]
    needs_site_problem: bool,
}

pub async fn store(tenant: Tenant, Valid(form): Valid<QueueForm>) -> laravel::Result<Response> {
    let input = QueueInput {
        company_id: form.company_id,
        channel: form.channel,
        draft: form.draft,
        segment: form.segment,
        priority: form.priority,
        first_stage_id: form.first_stage_id,
        reply_stage_id: form.reply_stage_id,
        needs_site_problem: form.needs_site_problem,
    };
    let entry = match prospecting::add(&tenant, &input, None, None).await {
        Ok(entry) => entry,
        Err(prospecting::ProspectError::App(err)) => return Err(err),
        Err(error) => invalid!(draft => error.to_string()),
    };
    Ok(Json(entry).with_status(201).into_response())
}

#[laravel::input]
#[validate(authenticated)]
pub struct ImportForm {
    #[validate(required)]
    import_id: Uuid,
    channel: Channel,
    #[serde(default)]
    needs_site_problem: bool,
    first_stage_id: Option<Uuid>,
    reply_stage_id: Option<Uuid>,
}

#[derive(Serialize)]
pub struct Adopted {
    added: usize,
    skipped: HashMap<String, usize>,
}

pub async fn adopt(tenant: Tenant, Valid(form): Valid<ImportForm>) -> laravel::Result<Json<Adopted>> {
    if !matches!(form.channel, Channel::Whatsapp | Channel::Sms) {
        invalid!(channel => "Choose WhatsApp or SMS.");
    }
    let workspace_id = tenant.workspace_id;
    let user_id = tenant.user_id;
    let import_id = form.import_id;
    let tasks: Vec<Uuid> = tenant
        .scope(async || {
            let ids = db::query!(
                "SELECT a.id
                 FROM activities a JOIN imports i ON i.workspace_id = a.workspace_id AND i.id = a.import_id
                 WHERE a.workspace_id = {workspace_id} AND a.kind = 'task' AND a.company_id IS NOT NULL
                   AND a.completed_at IS NULL AND a.deleted_at IS NULL
                   AND (a.assignee_id = {user_id} OR a.assignee_id IS NULL) AND i.undone_at IS NULL
                   AND NOT EXISTS (SELECT 1 FROM outreach_entries e WHERE e.workspace_id = a.workspace_id AND e.company_id = a.company_id)
                   AND i.id = {import_id}
                 ORDER BY a.due_at NULLS LAST, a.id"
            )
            .select_as::<(Uuid,)>()
            .await?
            .into_iter()
            .map(|(id,)| id)
            .collect();
            Ok(ids)
        })
        .await?;

    if tasks.is_empty() {
        invalid!(import_id => "This import has no open tasks left to add.");
    }

    let mut result = Adopted {
        added: 0,
        skipped: HashMap::new(),
    };
    for task_id in tasks {
        let task = tenant
            .scope(async || {
                Activity::query()
                    .filter(Activity::workspace_id.eq(workspace_id) & Activity::id.eq(task_id))
                    .first_or_fail()
                    .await
            })
            .await?;
        let Some(company_id) = task.company_id else {
            continue;
        };
        let company = tenant
            .scope(async || {
                Company::query()
                    .filter(Company::workspace_id.eq(workspace_id) & Company::id.eq(company_id) & Company::is_live())
                    .first()
                    .await
            })
            .await?;
        let Some(company) = company else {
            *result.skipped.entry("company_removed".to_owned()).or_insert(0) += 1;
            continue;
        };
        if company.outreach_opted_out_at.is_some() {
            *result.skipped.entry("opted_out".to_owned()).or_insert(0) += 1;
            continue;
        }
        let Some(phone) = company.phone.as_deref() else {
            *result.skipped.entry("no_phone".to_owned()).or_insert(0) += 1;
            continue;
        };
        let Some(body) = task.body.as_deref().map(str::trim).filter(|s| !s.is_empty()) else {
            *result.skipped.entry("no_message".to_owned()).or_insert(0) += 1;
            continue;
        };
        if normalize_phone(phone).is_none() {
            *result.skipped.entry("invalid_phone".to_owned()).or_insert(0) += 1;
            continue;
        }
        let input = QueueInput {
            company_id,
            channel: form.channel,
            draft: body.to_owned(),
            segment: None,
            priority: 0,
            first_stage_id: form.first_stage_id,
            reply_stage_id: form.reply_stage_id,
            needs_site_problem: form.needs_site_problem && company.website.is_some(),
        };
        if let Err(error) = prospecting::add(&tenant, &input, Some(task.id), task.due_at).await {
            invalid!(import_id => error.to_string());
        }
        result.added += 1;
    }

    Ok(Json(result))
}

async fn entry_locked(tenant: &Tenant, id: Uuid) -> laravel::Result<OutreachEntry> {
    OutreachEntry::query()
        .filter(
            OutreachEntry::workspace_id.eq(tenant.workspace_id)
                & OutreachEntry::id.eq(id)
                & OutreachEntry::owner_id.eq(tenant.user_id),
        )
        .lock_for_update()
        .first_or_fail()
        .await
}

pub async fn prepare(
    tenant: Tenant,
    Params(params): Params<OutreachParams>,
) -> laravel::Result<Json<serde_json::Value>> {
    let entry = tenant
        .scope(async || entry_locked(&tenant, params.outreach).await)
        .await?;
    if entry.finished_at.is_some() || entry.followed_up_at.is_some() || entry.due_at > laravel::now().timestamp() {
        invalid!(body => "This outreach step is no longer due.");
    }
    let company = prospecting::company(&tenant, entry.company_id).await?;
    let phone = match prospecting::allow_phone(&tenant, &company, entry.channel).await {
        Ok(phone) => phone,
        Err(error) => invalid!(body => error.to_string()),
    };
    if entry.needs_site_problem {
        let Some(site) = company.website.as_deref() else {
            invalid!(body => "Add the company website before sending.");
        };
        let result = match prospecting::check(site).await {
            Ok(result) => result,
            Err(error) => invalid!(body => error.to_string()),
        };
        if let Err(error) = prospecting::save_check(&tenant, company.id, &result).await {
            invalid!(body => error.to_string());
        }
        if result.status == "working" {
            invalid!(body => "The company website now works. Cancel the opener if it no longer applies.");
        }
    }
    Ok(Json(serde_json::json!({ "phone": phone })))
}

#[laravel::input]
#[validate(authenticated)]
pub struct SentForm {
    #[validate(required, max_length(4000))]
    body: String,
    #[serde(default)]
    follow_up: bool,
}

pub async fn mark_sent(
    tenant: Tenant,
    Authenticated(sender): Authenticated<User>,
    Params(params): Params<OutreachParams>,
    Valid(form): Valid<SentForm>,
) -> laravel::Result<NoContent> {
    let opened = tenant
        .scope(async || {
            let mut entry = entry_locked(&tenant, params.outreach).await?;
            if (entry.sent_at.is_some() && !form.follow_up) || entry.followed_up_at.is_some() {
                return Ok(None);
            }
            let now = laravel::now().timestamp();
            if entry.finished_at.is_some() || entry.due_at > now || (form.follow_up && entry.sent_at.is_none()) {
                invalid!(body => "This outreach step is no longer due.");
            }
            let company = Company::query()
                .filter(
                    Company::workspace_id.eq(tenant.workspace_id)
                        & Company::id.eq(entry.company_id)
                        & Company::is_live(),
                )
                .first_or_fail()
                .await?;
            if company.outreach_opted_out_at.is_some() {
                invalid!(body => "This company opted out of outreach.");
            }
            if entry.needs_site_problem {
                let stale = laravel::now().minus(30.minutes()).timestamp();
                let (Some(site), Some(checked_at), Some(status), Some(checked_url)) = (
                    company.website.as_deref(),
                    company.website_checked_at,
                    company.website_status.as_deref(),
                    company.website_checked_url.as_deref(),
                ) else {
                    invalid!(body => "Recheck the website before reaching out.");
                };
                if checked_at < stale {
                    invalid!(body => "Recheck the website before reaching out.");
                }
                match prospecting::website(site) {
                    Ok(parsed) if parsed.as_str() == checked_url && status != "working" => {}
                    _ => invalid!(body => "The current website needs to show a problem before reaching out."),
                }
            }
            let phone = match prospecting::allow_phone(&tenant, &company, entry.channel).await {
                Ok(phone) => phone,
                Err(error) => invalid!(body => error.to_string()),
            };
            let log = messages::outbound::PhoneMessage {
                channel: entry.channel,
                to: Some(phone.clone()),
                body: form.body.clone(),
                stage_id: (!form.follow_up).then_some(entry.first_stage_id).flatten(),
                task_id: (!form.follow_up).then_some(entry.task_id).flatten(),
            };
            let (message, opened) =
                messages::outbound::log_from_phone_in_scope(&tenant, &sender, Entity::Company, company.id, &log)
                    .await?;
            if !form.follow_up {
                let workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
                let next_due = laravel::now()
                    .plus((i64::from(workspace.outreach_follow_up_days) * 24).hours())
                    .timestamp();
                update!(entry {
                    sent_at: Some(now),
                    due_at: next_due,
                    draft: form.body.as_str(),
                    deal_id: message.deal_id,
                    recipient_phone: Some(phone.as_str()),
                })
                .await?;
            } else {
                update!(entry {
                    followed_up_at: Some(now),
                    recipient_phone: Some(phone.as_str()),
                })
                .await?;
            }
            Ok(opened)
        })
        .await?;

    if let Some(deal) = opened {
        crate::notifications::settle(crate::notifications::deal_created(tenant.workspace_id, deal, sender.id).await);
    }
    Ok(NoContent)
}

#[laravel::input]
#[validate(authenticated)]
pub struct ReplyForm {
    #[validate(required, max_length(8000))]
    body: String,
    #[serde(default)]
    opted_out: bool,
}

pub async fn record_reply(
    tenant: Tenant,
    Params(params): Params<OutreachParams>,
    Valid(form): Valid<ReplyForm>,
) -> laravel::Result<NoContent> {
    tenant
        .scope(async || {
            let entry = entry_locked(&tenant, params.outreach).await?;
            if entry.replied_at.is_some() {
                return Ok(());
            }
            if entry.sent_at.is_none() {
                invalid!(body => "Log the first message before adding its reply.");
            }
            let body = form.body.trim();
            let stopped = prospecting::is_opt_out(tenant.workspace_id, body).await?;
            prospecting::apply_reply(&tenant, entry, body, form.opted_out || stopped).await
        })
        .await?;
    Ok(NoContent)
}

pub async fn dismiss(tenant: Tenant, Params(params): Params<OutreachParams>) -> laravel::Result<NoContent> {
    tenant
        .scope(async || {
            let mut entry = entry_locked(&tenant, params.outreach).await?;
            if entry.finished_at.is_some() {
                return Ok(());
            }
            update!(entry {
                finished_at: Some(laravel::now().timestamp()),
            })
            .await
        })
        .await?;
    Ok(NoContent)
}
