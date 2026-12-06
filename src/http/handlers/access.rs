use std::collections::HashSet;
use std::net::IpAddr;
use std::time::Duration;

use base64::{Engine as _, engine::general_purpose::URL_SAFE_NO_PAD};
use laravel::axum::body::Bytes;
use laravel::cache;
use laravel::db;
use laravel::http::{StatusCode, client};
use laravel::inertia::{self, Page, props};
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::validation::invalid;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use url::Url;

use crate::actions::workspaces::hash_token;
use crate::models::{
    ApiToken, DeliveryStatus, Membership, OauthClient, OauthCode, Team, TeamMember, TokenAbility, Visibility,
    WebhookDelivery, WebhookEndpoint, Workspace,
};
use crate::tenancy::{self, Tenant};
use crate::webhooks;

pub const EVENT_TYPES: &[&str] = &[
    "call.ended",
    "call.missed",
    "deal.created",
    "deal.updated",
    "deal.stage_changed",
    "deal.won",
    "deal.lost",
    "deal.reopened",
    "deal.reassigned",
    "deal.deleted",
    "company.created",
    "company.updated",
    "company.deleted",
    "company.merged",
    "contact.created",
    "contact.updated",
    "contact.deleted",
    "contact.merged",
    "partner.created",
    "partner.updated",
    "partner.deleted",
    "activity.created",
    "activity.completed",
    "activity.deleted",
    "commission.accrued",
    "commission.approved",
    "commission.paid",
    "commission.void",
    "product.created",
    "product.updated",
    "product.archived",
    "quote.sent",
    "quote.accepted",
    "quote.declined",
    "message.received",
    "message.sent",
    "message.triaged",
];

#[derive(Serialize)]
struct WebhookView {
    #[serde(flatten)]
    endpoint: WebhookEndpoint,
    deliveries: Vec<WebhookDelivery>,
}

#[derive(Serialize)]
struct TeamView {
    id: Uuid,
    name: String,
    member_ids: Vec<Uuid>,
}

#[derive(Serialize)]
struct MemberView {
    id: Uuid,
    name: String,
}

pub async fn show(tenant: Tenant) -> laravel::Result<Page> {
    let can_manage = tenant.role.can_manage_workspace();
    let (teams, members, tokens, webhooks) = tenant
        .scope(async || {
            let workspace_id = tenant.workspace_id;
            let teams = Team::query()
                .filter(Team::workspace_id.eq(workspace_id) & Team::deleted_at.is_null())
                .with(Team::members)
                .order_by(Team::name)
                .order_by(Team::id)
                .get()
                .await?;
            let team_views: Vec<_> = teams
                .iter()
                .map(|team| TeamView {
                    id: team.id,
                    name: team.name.clone(),
                    member_ids: team.members.iter().map(|member| member.user_id).collect(),
                })
                .collect();

            let seats = Membership::query()
                .with(Membership::user)
                .filter(Membership::workspace_id.eq(workspace_id) & Membership::is_live())
                .get()
                .await?;
            let mut members: Vec<_> = seats
                .iter()
                .map(|seat| MemberView {
                    id: seat.user_id,
                    name: seat.user.name.clone(),
                })
                .collect();
            members.sort_by(|a, b| a.name.cmp(&b.name).then(a.id.cmp(&b.id)));
            let mut tokens = ApiToken::query()
                .with(ApiToken::user)
                .filter(ApiToken::workspace_id.eq(workspace_id) & ApiToken::is_live())
                .when(!can_manage, |query| query.filter(ApiToken::user_id.eq(tenant.user_id)))
                .order_by(ApiToken::created_at.desc())
                .get()
                .await?;
            for token in &mut tokens {
                token.token_hash.clear();
            }

            let mut webhooks = Vec::new();
            if can_manage {
                let endpoints = WebhookEndpoint::query()
                    .filter(WebhookEndpoint::workspace_id.eq(workspace_id) & WebhookEndpoint::is_live())
                    .order_by(WebhookEndpoint::created_at)
                    .get()
                    .await?;
                for endpoint in endpoints {
                    let mut deliveries = WebhookDelivery::query()
                        .filter(
                            WebhookDelivery::workspace_id.eq(workspace_id)
                                & WebhookDelivery::webhook_endpoint_id.eq(endpoint.id),
                        )
                        .order_by(WebhookDelivery::created_at.desc())
                        .order_by(WebhookDelivery::id.desc())
                        .limit(15)
                        .get()
                        .await?;
                    for delivery in &mut deliveries {
                        delivery.payload.clear();
                    }
                    webhooks.push(WebhookView { endpoint, deliveries });
                }
            }
            Ok((team_views, members, tokens, webhooks))
        })
        .await?;
    let visibility = tenant.visibility;
    let base_url = laravel::config().app.url.trim_end_matches('/').to_owned();
    let api_url = format!("{base_url}/api/v1");
    let mcp_url = Some(mcp_resource());
    let event_types = EVENT_TYPES;
    Ok(inertia::render(
        "settings/Access",
        props! { teams, members, tokens, visibility, can_manage, api_url, mcp_url, webhooks, event_types },
    ))
}

#[laravel::input]
#[validate(authenticated)]
pub struct NewToken {
    #[validate(required, max_length(64))]
    name: String,
    ability: TokenAbility,
    #[validate(min_value(1), max_value(730))]
    expires_in_days: Option<i32>,
}

pub async fn store_token(tenant: Tenant, Valid(form): Valid<NewToken>) -> laravel::Result<Redirect> {
    let name = form.name.trim();
    if name.is_empty() {
        invalid!(name => "Enter a token name.");
    }
    let plain = format!("noria_{}", laravel::str::random(48));
    let prefix = plain.chars().take(10).collect::<String>();
    let token_hash = crate::actions::workspaces::hash_token(&plain);
    tenant
        .scope(async || {
            let expires_at = form
                .expires_in_days
                .map(|days| laravel::now().plus((days as i64).days()));
            create!(ApiToken {
                workspace_id: tenant.workspace_id,
                user_id: tenant.user_id,
                name,
                prefix,
                token_hash,
                ability: form.ability,
                expires_at,
            })
            .await
        })
        .await?;
    inertia::flash("new_token", plain)?;
    inertia::flash("toast", "API token created. Copy it now; it won't be shown again.")?;
    Ok(Redirect::back())
}

#[derive(Deserialize)]
pub struct TokenParams {
    token: Uuid,
}

pub async fn destroy_token(tenant: Tenant, Params(params): Params<TokenParams>) -> laravel::Result<Redirect> {
    tenant
        .scope(async || {
            let mut token = ApiToken::query()
                .filter(ApiToken::workspace_id.eq(tenant.workspace_id) & ApiToken::id.eq(params.token))
                .filter(ApiToken::is_live())
                .first_or_fail()
                .await?;
            if token.user_id != tenant.user_id && !tenant.role.can_manage_workspace() {
                laravel::abort!(404);
            }
            update!(token {
                revoked_at: laravel::now()
            })
            .await
        })
        .await?;
    inertia::flash("toast", "Token revoked.")?;
    Ok(Redirect::back())
}

#[derive(Deserialize)]
pub struct WebhookParams {
    webhook: Uuid,
}

#[derive(Deserialize)]
pub struct DeliveryParams {
    delivery: Uuid,
}

#[laravel::input]
#[validate(authenticated)]
pub struct WebhookForm {
    #[validate(required, url, max_length(1024))]
    url: String,
    #[validate(max_length(256))]
    description: Option<String>,
    #[serde(default)]
    events: Vec<String>,
    active: Option<bool>,
}

pub async fn store_webhook(tenant: Tenant, Valid(form): Valid<WebhookForm>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    validate_webhook(&form)?;
    let secret = format!("whsec_{}", laravel::str::random(32));
    let events = form.events.join(",");
    tenant
        .scope(async || {
            ensure_locked_manager(&tenant).await?;
            create!(WebhookEndpoint {
                workspace_id: tenant.workspace_id,
                url: form.url.as_str(),
                description: form.description.as_deref(),
                events: events.as_str(),
                secret: secret.as_str(),
                creator_id: tenant.user_id,
            })
            .await
        })
        .await?;
    inertia::flash("webhook_secret", secret)?;
    Ok(Redirect::back())
}

pub async fn update_webhook(
    tenant: Tenant,
    Params(params): Params<WebhookParams>,
    Valid(form): Valid<WebhookForm>,
) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    validate_webhook(&form)?;
    let events = form.events.join(",");
    tenant
        .scope(async || {
            ensure_locked_manager(&tenant).await?;
            let mut endpoint = find_webhook(tenant.workspace_id, params.webhook).await?;
            let disabled_at = match form.active {
                Some(true) => None,
                Some(false) => Some(laravel::now().timestamp()),
                None => endpoint.disabled_at,
            };
            update!(endpoint {
                url: form.url.as_str(),
                description: form.description.as_deref(),
                events: events.as_str(),
                disabled_at,
            })
            .await
        })
        .await?;
    inertia::flash("toast", "Webhook saved.")?;
    Ok(Redirect::back())
}

pub async fn destroy_webhook(tenant: Tenant, Params(params): Params<WebhookParams>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            ensure_locked_manager(&tenant).await?;
            let mut endpoint = find_webhook(tenant.workspace_id, params.webhook).await?;
            let now = laravel::now().timestamp();
            update!(endpoint {
                deleted_at: Some(now),
                disabled_at: Some(now),
            })
            .await
        })
        .await?;
    inertia::flash("toast", "Webhook removed.")?;
    Ok(Redirect::back())
}

pub async fn retry_delivery(tenant: Tenant, Params(params): Params<DeliveryParams>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    let delivery_id = tenant
        .scope(async || {
            ensure_locked_manager(&tenant).await?;
            let mut delivery = WebhookDelivery::query()
                .filter(WebhookDelivery::workspace_id.eq(tenant.workspace_id) & WebhookDelivery::id.eq(params.delivery))
                .first_or_fail()
                .await?;
            if delivery.status == DeliveryStatus::Delivered {
                invalid!(delivery => "This event was already delivered.");
            }
            update!(delivery {
                status: DeliveryStatus::Pending,
                failed_at: None::<laravel::time::Timestamp>,
            })
            .await?;
            Ok(delivery.id)
        })
        .await?;
    webhooks::dispatch_delivery(tenant.workspace_id, delivery_id).await;
    inertia::flash("toast", "Delivery queued again.")?;
    Ok(Redirect::back())
}

fn validate_webhook(form: &WebhookForm) -> laravel::Result<()> {
    check_webhook_target(&form.url)?;
    if form.events.is_empty() || form.events.len() > 64 {
        invalid!(events => "Choose between 1 and 64 event types.");
    }
    let mut seen = HashSet::new();
    for (index, event) in form.events.iter().enumerate() {
        let allowed = event == "*" || EVENT_TYPES.contains(&event.as_str());
        if !allowed {
            invalid!(format!("events.{index}") => "Choose a supported event type.");
        }
        if !seen.insert(event.as_str()) {
            invalid!(format!("events.{index}") => "Each event type can only be selected once.");
        }
    }
    Ok(())
}

fn check_webhook_target(target: &str) -> laravel::Result<()> {
    let Ok(parsed) = Url::parse(target) else {
        invalid!(url => "Enter a full web address.");
    };
    let production = laravel::config().app.env.is_production();
    if production && parsed.scheme() != "https" {
        invalid!(url => "Webhooks must use https.");
    }
    if !production {
        return Ok(());
    }
    let host = parsed.host_str().unwrap_or_default();
    if let Ok(ip) = host.parse::<IpAddr>()
        && !webhooks::is_public_ip(ip)
    {
        invalid!(url => "Webhooks can't point at a private address.");
    }
    if host.eq_ignore_ascii_case("localhost") || host.to_ascii_lowercase().ends_with(".internal") {
        invalid!(url => format!("Webhooks can't point at {host}."));
    }
    Ok(())
}

async fn find_webhook(workspace_id: Uuid, webhook_id: Uuid) -> laravel::Result<WebhookEndpoint> {
    WebhookEndpoint::query()
        .filter(
            WebhookEndpoint::workspace_id.eq(workspace_id)
                & WebhookEndpoint::id.eq(webhook_id)
                & WebhookEndpoint::is_live(),
        )
        .first_or_fail()
        .await
}

#[laravel::input]
#[validate(authenticated)]
pub struct VisibilityForm {
    visibility: Visibility,
}

pub async fn update_visibility(tenant: Tenant, Valid(form): Valid<VisibilityForm>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            ensure_locked_manager(&tenant).await?;
            let mut workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
            update!(workspace {
                member_visibility: form.visibility
            })
            .await
        })
        .await?;
    inertia::flash("toast", "Visibility saved.")?;
    Ok(Redirect::back())
}

#[derive(Deserialize)]
pub struct TeamParams {
    team: Uuid,
}

#[laravel::input]
#[validate(authenticated)]
pub struct TeamForm {
    #[validate(required, max_length(64))]
    name: String,
    #[serde(default)]
    member_ids: Vec<Uuid>,
}

pub async fn store_team(tenant: Tenant, Valid(form): Valid<TeamForm>) -> laravel::Result<Redirect> {
    save_team(&tenant, None, form).await?;
    inertia::flash("toast", "Team added.")?;
    Ok(Redirect::back())
}

pub async fn update_team(
    tenant: Tenant,
    Params(params): Params<TeamParams>,
    Valid(form): Valid<TeamForm>,
) -> laravel::Result<Redirect> {
    save_team(&tenant, Some(params.team), form).await?;
    inertia::flash("toast", "Team saved.")?;
    Ok(Redirect::back())
}

pub async fn destroy_team(tenant: Tenant, Params(params): Params<TeamParams>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            ensure_locked_manager(&tenant).await?;
            let mut team = find_team(tenant.workspace_id, params.team).await?;
            update!(team {
                deleted_at: laravel::now()
            })
            .await
        })
        .await?;
    inertia::flash("toast", "Team removed.")?;
    Ok(Redirect::back())
}

async fn save_team(tenant: &Tenant, team_id: Option<Uuid>, form: TeamForm) -> laravel::Result<()> {
    tenant.require_manager()?;
    let name = form.name.trim();
    if name.is_empty() {
        invalid!(name => "Enter a team name.");
    }
    let wanted: HashSet<_> = form.member_ids.iter().copied().collect();
    if wanted.len() != form.member_ids.len() || wanted.len() > 500 {
        invalid!(member_ids => "Select up to 500 distinct members.");
    }

    tenant
        .scope(async || {
            ensure_locked_manager(tenant).await?;
            let workspace_id = tenant.workspace_id;
            let existing = match team_id {
                Some(id) => Some(find_team(workspace_id, id).await?),
                None => None,
            };
            let taken = db::query!(
                "SELECT EXISTS (SELECT 1 FROM teams WHERE workspace_id = {workspace_id} AND deleted_at IS NULL
              AND lower(name) = lower({name}) AND id IS DISTINCT FROM {team_id})"
            )
            .scalar::<bool>()
            .await?;
            if taken == Some(true) {
                invalid!(name => "Another team already has this name.");
            }
            let eligible = Membership::query()
                .filter(
                    Membership::workspace_id.eq(workspace_id)
                        & Membership::is_live()
                        & Membership::user_id.is_in(form.member_ids),
                )
                .count()
                .await?;
            if eligible != wanted.len() as u64 {
                invalid!(member_ids => "Select active members of this workspace.");
            }
            let id = match existing {
                Some(mut team) => {
                    update!(team { name }).await?;
                    team.id
                }
                None => create!(Team { workspace_id, name }).await?.id,
            };
            sync_members(workspace_id, id, wanted).await
        })
        .await
}

async fn ensure_locked_manager(tenant: &Tenant) -> laravel::Result<()> {
    if !tenant.lock_actor().await?.role.can_manage_workspace() {
        laravel::abort!(403);
    }
    Ok(())
}

async fn find_team(workspace_id: Uuid, team_id: Uuid) -> laravel::Result<Team> {
    Team::query()
        .filter(Team::workspace_id.eq(workspace_id) & Team::id.eq(team_id) & Team::deleted_at.is_null())
        .first_or_fail()
        .await
}

async fn sync_members(workspace_id: Uuid, team_id: Uuid, wanted: HashSet<Uuid>) -> laravel::Result<()> {
    let members =
        TeamMember::query().filter(TeamMember::workspace_id.eq(workspace_id) & TeamMember::team_id.eq(team_id));
    let current: HashSet<Uuid> = members.clone().pluck(TeamMember::user_id).await?.into_iter().collect();
    let removed: Vec<_> = current.difference(&wanted).copied().collect();
    if !removed.is_empty() {
        members.filter(TeamMember::user_id.is_in(removed)).delete().await?;
    }
    for &user_id in wanted.difference(&current) {
        create!(TeamMember {
            workspace_id,
            team_id,
            user_id
        })
        .await?;
    }
    Ok(())
}

const ACCESS_LIFE_SECS: i64 = 3600;
const REFRESH_LIFE_SECS: i64 = 60 * 24 * 3600;
const CODE_LIFE_SECS: i64 = 300;
const OAUTH_SCOPES: &[&str] = &["crm:read", "crm:write"];

fn issuer() -> String {
    laravel::config().app.url.trim_end_matches('/').to_owned()
}

pub fn mcp_resource() -> String {
    format!("{}/mcp", issuer())
}

fn oauth_error(status: StatusCode, code: &str, description: &str) -> Response {
    Json(serde_json::json!({
        "error": code,
        "error_description": description,
    }))
    .with_status(status)
    .with_header("Cache-Control", "no-store")
    .into_response()
}

pub async fn protected_resource() -> Json<serde_json::Value> {
    Json(serde_json::json!({
        "resource": mcp_resource(),
        "resource_name": "Noria CRM",
        "authorization_servers": [issuer()],
        "scopes_supported": OAUTH_SCOPES,
        "bearer_methods_supported": ["header"],
    }))
}

pub async fn authorization_server() -> Json<serde_json::Value> {
    let base = issuer();
    Json(serde_json::json!({
        "issuer": base,
        "authorization_endpoint": format!("{base}/oauth/authorize"),
        "token_endpoint": format!("{base}/oauth/token"),
        "registration_endpoint": format!("{base}/oauth/register"),
        "response_types_supported": ["code"],
        "grant_types_supported": ["authorization_code", "refresh_token"],
        "code_challenge_methods_supported": ["S256"],
        "token_endpoint_auth_methods_supported": ["none"],
        "client_id_metadata_document_supported": true,
        "scopes_supported": OAUTH_SCOPES,
    }))
}

fn allowed_redirect(raw: &str) -> bool {
    let Ok(target) = Url::parse(raw) else {
        return false;
    };
    if target.fragment().is_some()
        || !target.username().is_empty()
        || target.password().is_some()
        || target.host_str().is_none()
        || raw.len() > 2048
    {
        return false;
    }
    if target.scheme() == "https" {
        return true;
    }
    let host = target.host_str().unwrap_or("");
    target.scheme() == "http" && matches!(host, "localhost" | "127.0.0.1" | "::1" | "[::1]")
}

#[derive(Deserialize)]
struct RegisterBody {
    #[serde(default)]
    redirect_uris: Vec<String>,
    #[serde(default)]
    client_name: String,
}

pub async fn register(body: Bytes) -> laravel::Result<Response> {
    if body.len() > (64 << 10) {
        return Ok(oauth_error(
            StatusCode::BAD_REQUEST,
            "invalid_client_metadata",
            "Send the client metadata as JSON.",
        ));
    }
    let Ok(doc) = serde_json::from_slice::<RegisterBody>(&body) else {
        return Ok(oauth_error(
            StatusCode::BAD_REQUEST,
            "invalid_client_metadata",
            "Send the client metadata as JSON.",
        ));
    };
    if doc.redirect_uris.is_empty() || doc.redirect_uris.len() > 10 {
        return Ok(oauth_error(
            StatusCode::BAD_REQUEST,
            "invalid_redirect_uri",
            "Register between one and ten redirect URIs.",
        ));
    }
    for redirect in &doc.redirect_uris {
        if !allowed_redirect(redirect) {
            return Ok(oauth_error(
                StatusCode::BAD_REQUEST,
                "invalid_redirect_uri",
                "Redirect URIs must use https, or http on localhost.",
            ));
        }
    }
    let trimmed = doc.client_name.trim();
    let name: String = if trimmed.is_empty() {
        "An MCP client".to_owned()
    } else {
        trimmed.chars().take(64).collect()
    };
    let client_id = format!("mcp_{}", laravel::str::random(24));
    let redirects = doc.redirect_uris.join("\n");
    create!(OauthClient {
        client_id: client_id.as_str(),
        name: name.as_str(),
        redirect_uris: redirects.as_str(),
    })
    .await?;

    Ok(Json(serde_json::json!({
        "client_id": client_id,
        "client_name": name,
        "redirect_uris": doc.redirect_uris,
        "token_endpoint_auth_method": "none",
        "grant_types": ["authorization_code", "refresh_token"],
        "response_types": ["code"],
    }))
    .with_status(StatusCode::CREATED)
    .into_response())
}

async fn find_client(client_id: &str, redirect: &str) -> Option<OauthClient> {
    let client = OauthClient::query()
        .filter(OauthClient::client_id.eq(client_id))
        .first()
        .await
        .ok()??;
    if redirect.is_empty() || client.redirect_uris.lines().any(|line| line == redirect) {
        Some(client)
    } else {
        None
    }
}

fn targets_mcp(resource: &str) -> bool {
    resource.trim_end_matches('/') == mcp_resource()
}

fn bound_target(resource: &str) -> bool {
    resource.is_empty() || targets_mcp(resource)
}

fn wants_write(scope: &str) -> bool {
    scope.split_whitespace().any(|part| part == "crm:write")
}

fn host_of(raw: &str) -> String {
    Url::parse(raw)
        .ok()
        .and_then(|u| u.host_str().map(str::to_owned))
        .unwrap_or_else(|| raw.to_owned())
}

fn redirect_with(redirect: &str, values: &[(&str, &str)]) -> String {
    if let Ok(mut target) = Url::parse(redirect) {
        {
            let mut pairs = target.query_pairs_mut();
            for (k, v) in values {
                if !v.is_empty() {
                    pairs.append_pair(k, v);
                }
            }
        }
        target.to_string()
    } else {
        redirect.to_owned()
    }
}

#[laravel::query]
#[derive(Clone, Debug, Serialize)]
pub struct AuthorizeQuery {
    #[serde(default)]
    response_type: String,
    #[serde(default)]
    client_id: String,
    #[serde(default)]
    redirect_uri: String,
    #[serde(default)]
    code_challenge: String,
    #[serde(default)]
    code_challenge_method: String,
    #[serde(default)]
    state: String,
    #[serde(default)]
    scope: String,
    #[serde(default)]
    resource: String,
}

#[derive(Deserialize)]
struct ClientMetadataDoc {
    client_id: String,
    client_name: String,
    redirect_uris: Vec<String>,
    #[serde(default)]
    token_endpoint_auth_method: String,
}

async fn load_client_metadata(client_id: &str, redirect: &str) -> Result<(), &'static str> {
    let Ok(target) = Url::parse(client_id) else {
        return Err("Invalid client metadata.");
    };
    if target.scheme() != "https"
        || target.host_str().is_none()
        || !target.username().is_empty()
        || target.password().is_some()
        || target.path().is_empty()
        || target.path() == "/"
        || target.fragment().is_some()
        || client_id.len() > 2048
        || target.port().is_some_and(|p| p != 443)
    {
        return Err("Invalid client metadata.");
    }
    let resp = client::get(client_id)
        .timeout(Duration::from_secs(8))
        .await
        .map_err(|_| "Invalid client metadata.")?;
    if !resp.successful() {
        return Err("Invalid client metadata.");
    }
    let body = resp.text();
    if body.len() > (32 << 10) {
        return Err("Invalid client metadata.");
    }
    let Ok(doc) = serde_json::from_str::<ClientMetadataDoc>(&body) else {
        return Err("Invalid client metadata.");
    };
    if doc.client_id != client_id
        || doc.redirect_uris.is_empty()
        || doc.redirect_uris.len() > 10
        || !doc.redirect_uris.iter().any(|u| u == redirect)
        || (!doc.token_endpoint_auth_method.is_empty() && doc.token_endpoint_auth_method != "none")
        || doc.redirect_uris.iter().any(|u| !allowed_redirect(u))
    {
        return Err("Invalid client metadata.");
    }
    let name: String = doc.client_name.trim().chars().take(64).collect();
    if name.is_empty() {
        return Err("Invalid client metadata.");
    }
    let redirects = doc.redirect_uris.join("\n");
    let id = laravel::str::uuid7();
    let now = laravel::now().timestamp();
    db::query!(
        "INSERT INTO oauth_clients (id, client_id, name, redirect_uris, created_at, updated_at)
         VALUES ({id}, {client_id}, {name}, {redirects}, {now}, {now})
         ON CONFLICT (client_id) DO UPDATE
         SET name = EXCLUDED.name, redirect_uris = EXCLUDED.redirect_uris, updated_at = EXCLUDED.updated_at"
    )
    .statement()
    .await
    .map_err(|_| "Invalid client metadata.")?;
    Ok(())
}

async fn client_for_authorization(q: &AuthorizeQuery) -> Option<OauthClient> {
    if !q.client_id.starts_with("https://") {
        return find_client(&q.client_id, &q.redirect_uri).await;
    }
    if !allowed_redirect(&q.redirect_uri)
        || q.response_type != "code"
        || q.code_challenge_method != "S256"
        || q.code_challenge.len() < 43
        || q.code_challenge.len() > 128
        || !targets_mcp(&q.resource)
    {
        return None;
    }
    if load_client_metadata(&q.client_id, &q.redirect_uri).await.is_err() {
        return None;
    }
    find_client(&q.client_id, &q.redirect_uri).await
}

#[derive(Serialize, Deserialize)]
struct ConsentRequest {
    query: AuthorizeQuery,
    expires_at: i64,
}

pub async fn authorize(
    laravel::auth::Authenticated(user): laravel::auth::Authenticated<crate::models::User>,
    session: Session,
    Query(mut q): Query<AuthorizeQuery>,
) -> laravel::Result<Response> {
    let Some(client) = client_for_authorization(&q).await else {
        return Ok(inertia::render(
            "oauth/Authorize",
            props! {
                problem => "This app is not registered with Noria CRM, or it asked to return somewhere it did not register. Add the connector again from the app."
            },
        )
        .into_response());
    };
    if q.redirect_uri.is_empty() {
        return Ok(inertia::render(
            "oauth/Authorize",
            props! {
                problem => "This app is not registered with Noria CRM, or it asked to return somewhere it did not register. Add the connector again from the app."
            },
        )
        .into_response());
    }

    let iss = issuer();
    if q.response_type != "code" {
        return Ok(Redirect::to(redirect_with(
            &q.redirect_uri,
            &[
                ("error", "unsupported_response_type"),
                ("error_description", "Only the code flow is supported."),
                ("state", &q.state),
                ("iss", &iss),
            ],
        ))
        .into_response());
    }
    if q.code_challenge_method != "S256" || q.code_challenge.len() < 43 || q.code_challenge.len() > 128 {
        return Ok(Redirect::to(redirect_with(
            &q.redirect_uri,
            &[
                ("error", "invalid_request"),
                ("error_description", "A PKCE S256 code challenge is required."),
                ("state", &q.state),
                ("iss", &iss),
            ],
        ))
        .into_response());
    }
    if !targets_mcp(&q.resource) {
        let desc = format!("This server only issues tokens for {}.", mcp_resource());
        return Ok(Redirect::to(redirect_with(
            &q.redirect_uri,
            &[
                ("error", "invalid_target"),
                ("error_description", &desc),
                ("state", &q.state),
                ("iss", &iss),
            ],
        ))
        .into_response());
    }

    let memberships = tenancy::as_user(user.id, async || {
        Membership::query()
            .with(Membership::workspace)
            .filter(Membership::user_id.eq(user.id) & Membership::is_live())
            .get()
            .await
    })
    .await?;

    #[derive(Serialize)]
    struct WorkspaceChoice {
        id: Uuid,
        name: String,
    }
    let choices: Vec<WorkspaceChoice> = memberships
        .into_iter()
        .filter(|m| m.workspace.is_available())
        .map(|m| WorkspaceChoice {
            id: m.workspace_id,
            name: m.workspace.name.clone(),
        })
        .collect();
    let current = choices.first().map(|c| c.id.to_string()).unwrap_or_default();

    q.resource = mcp_resource();
    let request_id = laravel::str::uuid7().to_string();
    session.put(
        &format!("oauth:request:{request_id}"),
        &ConsentRequest {
            query: q.clone(),
            expires_at: laravel::now().plus(10.minutes()).timestamp().as_second(),
        },
    );

    #[derive(Serialize)]
    struct ClientInfo {
        name: String,
        host: String,
    }
    let client_info = ClientInfo {
        name: client.name,
        host: host_of(&q.redirect_uri),
    };
    let write = wants_write(&q.scope);
    Ok(inertia::render(
        "oauth/Authorize",
        props! {
            client => client_info,
            request_id,
            workspaces => choices,
            current,
            write,
        },
    )
    .into_response())
}

#[laravel::input]
#[validate(authenticated)]
pub struct ConsentForm {
    request_id: Uuid,
    workspace_id: Uuid,
    ability: TokenAbility,
    #[serde(default)]
    allow: bool,
}

pub async fn consent(
    laravel::auth::Authenticated(user): laravel::auth::Authenticated<crate::models::User>,
    session: Session,
    Valid(form): Valid<ConsentForm>,
) -> laravel::Result<Response> {
    let key = format!("oauth:request:{}", form.request_id);
    let Some(saved) = session.get::<ConsentRequest>(&key) else {
        invalid!(request_id => "This authorization expired. Reconnect the app.");
    };
    if saved.expires_at <= laravel::now().timestamp().as_second() {
        invalid!(request_id => "This authorization expired. Reconnect the app.");
    }
    let req = saved.query;
    let Some(client) = find_client(&req.client_id, &req.redirect_uri).await else {
        laravel::abort!(400);
    };
    let iss = issuer();
    if !targets_mcp(&req.resource) {
        return Ok(inertia::location(redirect_with(
            &req.redirect_uri,
            &[("error", "invalid_target"), ("state", &req.state), ("iss", &iss)],
        ))?
        .into_response());
    }
    if form.allow && Tenant::for_member(form.workspace_id, user.id).await?.is_none() {
        invalid!(workspace_id => "Pick one of your workspaces.");
    }
    if !cache::add(&format!("{key}:used"), true, 10.minutes()).await? {
        invalid!(request_id => "This authorization was already used. Reconnect the app.");
    }
    session.forget(&key);
    if !form.allow {
        return Ok(inertia::location(redirect_with(
            &req.redirect_uri,
            &[("error", "access_denied"), ("state", &req.state), ("iss", &iss)],
        ))?
        .into_response());
    }

    let ability = if wants_write(&req.scope) {
        form.ability
    } else {
        TokenAbility::Read
    };
    let code = laravel::str::random(43);
    let code_hash = hash_token(&code);
    let expires_at = laravel::now().plus(CODE_LIFE_SECS.seconds()).timestamp();
    tenancy::run(form.workspace_id, async || {
        create!(OauthCode {
            workspace_id: form.workspace_id,
            user_id: user.id,
            oauth_client_id: client.id,
            code_hash: code_hash.as_str(),
            redirect_uri: req.redirect_uri.as_str(),
            code_challenge: req.code_challenge.as_str(),
            ability,
            resource: Some(req.resource.as_str()),
            expires_at,
        })
        .await
    })
    .await?;

    Ok(inertia::location(redirect_with(
        &req.redirect_uri,
        &[("code", &code), ("state", &req.state), ("iss", &iss)],
    ))?
    .into_response())
}

pub async fn issue_oauth_token(body: Bytes) -> laravel::Result<Response> {
    let params: std::collections::HashMap<String, String> = url::form_urlencoded::parse(&body)
        .map(|(k, v)| (k.into_owned(), v.into_owned()))
        .collect();
    let get = |k: &str| params.get(k).map(String::as_str).unwrap_or("");
    match get("grant_type") {
        "authorization_code" => exchange_code(&params).await,
        "refresh_token" => refresh_oauth_token(&params).await,
        _ => Ok(oauth_error(
            StatusCode::BAD_REQUEST,
            "unsupported_grant_type",
            "Use authorization_code or refresh_token.",
        )),
    }
}

fn token_response(access: &str, refresh: &str, ability: TokenAbility) -> Response {
    let scope = if ability == TokenAbility::Write {
        "crm:read crm:write"
    } else {
        "crm:read"
    };
    Json(serde_json::json!({
        "access_token": access,
        "token_type": "Bearer",
        "expires_in": ACCESS_LIFE_SECS,
        "refresh_token": refresh,
        "scope": scope,
    }))
    .with_header("Cache-Control", "no-store")
    .into_response()
}

async fn exchange_code(params: &std::collections::HashMap<String, String>) -> laravel::Result<Response> {
    let get = |k: &str| params.get(k).map(String::as_str).unwrap_or("");
    let client_id = get("client_id");
    let redirect_uri = get("redirect_uri");
    let Some(client) = find_client(client_id, redirect_uri).await else {
        return Ok(oauth_error(
            StatusCode::UNAUTHORIZED,
            "invalid_client",
            "This client is not registered.",
        ));
    };
    let code_hash = hash_token(get("code"));
    let grant = tenancy::by_token_hash(&code_hash, async || {
        OauthCode::query()
            .filter(OauthCode::code_hash.eq(&code_hash))
            .first()
            .await
    })
    .await?;
    let now = laravel::now().timestamp();
    let Some(grant) = grant.filter(|g| {
        g.used_at.is_none() && g.oauth_client_id == client.id && g.redirect_uri == redirect_uri && g.expires_at > now
    }) else {
        return Ok(oauth_error(
            StatusCode::BAD_REQUEST,
            "invalid_grant",
            "The code is wrong, used or expired.",
        ));
    };
    let verifier_digest = Sha256::digest(get("code_verifier").as_bytes());
    if URL_SAFE_NO_PAD.encode(verifier_digest) != grant.code_challenge {
        return Ok(oauth_error(
            StatusCode::BAD_REQUEST,
            "invalid_grant",
            "The code verifier does not match.",
        ));
    }
    let mcp = mcp_resource();
    if grant.resource.as_deref() != Some(mcp.as_str()) || !bound_target(get("resource")) {
        return Ok(oauth_error(
            StatusCode::BAD_REQUEST,
            "invalid_target",
            &format!("This server only issues tokens for {mcp}."),
        ));
    }
    if Tenant::for_member(grant.workspace_id, grant.user_id).await?.is_none() {
        return Ok(oauth_error(
            StatusCode::BAD_REQUEST,
            "invalid_grant",
            "The person who approved this is no longer in the workspace.",
        ));
    }

    let plain = format!("noria_{}", laravel::str::random(48));
    let prefix: String = plain.chars().take(10).collect();
    let token_hash = hash_token(&plain);
    let refresh_token = format!("noria_rt_{}", laravel::str::random(43));
    let refresh_hash = hash_token(&refresh_token);
    let access_exp = laravel::now().plus(ACCESS_LIFE_SECS.seconds()).timestamp();
    let refresh_exp = laravel::now().plus(REFRESH_LIFE_SECS.seconds()).timestamp();

    let claimed = tenancy::run(grant.workspace_id, async || {
        let ws = grant.workspace_id;
        let gid = grant.id;
        let rows = db::query!(
            "UPDATE oauth_codes SET used_at = {now} WHERE workspace_id = {ws} AND id = {gid} AND used_at IS NULL"
        )
        .statement()
        .await?;
        if rows.rows_affected() == 0 {
            return Ok(false);
        }
        create!(ApiToken {
            workspace_id: grant.workspace_id,
            user_id: grant.user_id,
            name: client.name.as_str(),
            prefix: prefix.as_str(),
            token_hash: token_hash.as_str(),
            ability: grant.ability,
            expires_at: Some(access_exp),
            oauth_client_id: Some(client.id),
            oauth_resource: Some(mcp.as_str()),
            refresh_hash: Some(refresh_hash.as_str()),
            refresh_expires_at: Some(refresh_exp),
        })
        .await?;
        Ok(true)
    })
    .await?;

    if !claimed {
        return Ok(oauth_error(
            StatusCode::BAD_REQUEST,
            "invalid_grant",
            "The code is wrong, used or expired.",
        ));
    }

    Ok(token_response(&plain, &refresh_token, grant.ability))
}

async fn refresh_oauth_token(params: &std::collections::HashMap<String, String>) -> laravel::Result<Response> {
    let get = |k: &str| params.get(k).map(String::as_str).unwrap_or("");
    let Some(client) = find_client(get("client_id"), "").await else {
        return Ok(oauth_error(
            StatusCode::UNAUTHORIZED,
            "invalid_client",
            "This client is not registered.",
        ));
    };
    let old_hash = hash_token(get("refresh_token"));
    let token = tenancy::by_token_hash(&old_hash, async || {
        ApiToken::query()
            .filter(ApiToken::refresh_hash.eq(&old_hash))
            .first()
            .await
    })
    .await?;
    let now = laravel::now().timestamp();
    let Some(token) = token.filter(|t| {
        t.revoked_at.is_none()
            && t.oauth_client_id == Some(client.id)
            && t.refresh_expires_at.is_some_and(|exp| exp > now)
    }) else {
        return Ok(oauth_error(
            StatusCode::BAD_REQUEST,
            "invalid_grant",
            "The refresh token is wrong, revoked or expired.",
        ));
    };
    let mcp = mcp_resource();
    if !bound_target(get("resource")) || token.oauth_resource.as_deref().is_some_and(|r| r != mcp.as_str()) {
        return Ok(oauth_error(
            StatusCode::BAD_REQUEST,
            "invalid_target",
            &format!("This server only issues tokens for {mcp}."),
        ));
    }
    if Tenant::for_member(token.workspace_id, token.user_id).await?.is_none() {
        return Ok(oauth_error(
            StatusCode::BAD_REQUEST,
            "invalid_grant",
            "The person who approved this is no longer in the workspace.",
        ));
    }

    let plain = format!("noria_{}", laravel::str::random(48));
    let prefix: String = plain.chars().take(10).collect();
    let new_hash = hash_token(&plain);
    let new_refresh = format!("noria_rt_{}", laravel::str::random(43));
    let new_refresh_hash = hash_token(&new_refresh);
    let access_exp = laravel::now().plus(ACCESS_LIFE_SECS.seconds()).timestamp();
    let refresh_exp = laravel::now().plus(REFRESH_LIFE_SECS.seconds()).timestamp();

    let rotated = tenancy::run(token.workspace_id, async || {
        let ws = token.workspace_id;
        let tid = token.id;
        let rows = db::query!(
            "UPDATE api_tokens
             SET token_hash = {new_hash}, prefix = {prefix}, refresh_hash = {new_refresh_hash},
                 expires_at = {access_exp}, refresh_expires_at = {refresh_exp},
                 updated_at = {now}, oauth_resource = {mcp}
             WHERE workspace_id = {ws} AND id = {tid} AND refresh_hash = {old_hash} AND revoked_at IS NULL"
        )
        .statement()
        .await?;
        Ok(rows.rows_affected() > 0)
    })
    .await?;

    if !rotated {
        return Ok(oauth_error(
            StatusCode::BAD_REQUEST,
            "invalid_grant",
            "The refresh token was already used.",
        ));
    }

    Ok(token_response(&plain, &new_refresh, token.ability))
}
