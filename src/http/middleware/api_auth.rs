use laravel::context;
use laravel::db;
use laravel::http::{Json, Next, middleware};
use laravel::prelude::*;
use serde_json::json;

use crate::actions::workspaces::hash_token;
use crate::events::{self, Source};
use crate::models::{ApiToken, TokenAbility, User};
use crate::tenancy::{self, Tenant};

#[middleware]
pub async fn authenticate(request: Request, next: Next) -> laravel::Result<Response> {
    run_auth(request, next, false).await
}

#[middleware]
pub async fn authenticate_mcp(request: Request, next: Next) -> laravel::Result<Response> {
    run_auth(request, next, true).await
}

async fn run_auth(request: Request, next: Next, mcp: bool) -> laravel::Result<Response> {
    let Some(plain) = request
        .header("authorization")
        .and_then(|value| value.strip_prefix("Bearer "))
        .filter(|value| !value.is_empty())
    else {
        return Ok(unauthorized(mcp));
    };
    let token_hash = hash_token(plain);
    let token = tenancy::by_token_hash(&token_hash, async || {
        ApiToken::query()
            .filter(ApiToken::token_hash.eq(&token_hash) & ApiToken::is_live())
            .first()
            .await
    })
    .await?;
    let Some(mut token) = token else {
        return Ok(unauthorized(mcp));
    };
    let now = laravel::now().timestamp();
    if token.expires_at.is_some_and(|expires_at| expires_at <= now) {
        return Ok(unauthorized(mcp));
    }
    if token.ability != TokenAbility::Read && token.ability != TokenAbility::Write {
        return Ok(unauthorized(mcp));
    }
    if !mcp && token.ability == TokenAbility::Read && !matches!(request.method().as_str(), "GET" | "HEAD" | "OPTIONS") {
        return Ok(
            Json(json!({ "message": "This API token does not allow this request." }))
                .with_status(403)
                .into_response(),
        );
    }
    let Some(tenant) = Tenant::for_member(token.workspace_id, token.user_id).await? else {
        return Ok(unauthorized(mcp));
    };
    let user = User::find_or_fail(token.user_id).await?;
    if token.last_used_at.is_none_or(|last| last < now.minus(1.minute())) {
        let workspace_id = token.workspace_id;
        let token_id = token.id;
        let last_used_at = now;
        let _ = tenancy::run(workspace_id, async || {
            db::query!(
                "UPDATE api_tokens SET last_used_at = {last_used_at}, updated_at = {last_used_at}
                 WHERE workspace_id = {workspace_id} AND id = {token_id}"
            )
            .statement()
            .await
        })
        .await;
        token.last_used_at = Some(last_used_at);
    }
    context::add("workspace_id", tenant.workspace_id);
    context::add_hidden("tenant", tenant);
    context::add_hidden("api_ability", token.ability);
    events::act_as(Some(user.id), if mcp { Source::Mcp } else { Source::Api });
    Ok(next.run(request).await)
}

fn unauthorized(mcp: bool) -> Response {
    let response = Json(json!({ "message": "Send a valid API token as a Bearer token." })).with_status(401);
    if mcp {
        let base = laravel::config().app.url.trim_end_matches('/').to_owned();
        return response
            .with_header(
                "WWW-Authenticate",
                format!("Bearer resource_metadata=\"{base}/.well-known/oauth-protected-resource\""),
            )
            .into_response();
    }
    response.into_response()
}
