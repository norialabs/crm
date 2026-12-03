use laravel::auth::Authenticated;
use laravel::axum::extract::FromRequestParts;
use laravel::axum::http::request::Parts;
use laravel::context;
use laravel::db;
use laravel::http::{Next, middleware};
use laravel::prelude::*;
use laravel::str::Uuid;
use serde::{Deserialize, Serialize};

use crate::models::{Membership, Role, User, Workspace};

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Tenant {
    pub workspace_id: Uuid,
    pub slug: String,
    pub name: String,
    pub currency: String,
    pub timezone: String,
    pub user_id: Uuid,
    pub role: Role,
}

impl Tenant {
    pub fn current() -> laravel::Result<Tenant> {
        context::get_hidden("tenant").ok_or_else(|| laravel::abort(404))
    }

    pub async fn scope<T>(&self, work: impl AsyncFnOnce() -> laravel::Result<T>) -> laravel::Result<T> {
        run(self.workspace_id, work).await
    }

    pub fn require_manager(&self) -> laravel::Result<()> {
        if self.role.can_manage_workspace() {
            Ok(())
        } else {
            Err(laravel::abort(403))
        }
    }

    pub fn path(&self, rest: &str) -> String {
        format!("/w/{}{rest}", self.slug)
    }
}

impl<S: Send + Sync> FromRequestParts<S> for Tenant {
    type Rejection = laravel::Error;

    async fn from_request_parts(_parts: &mut Parts, _state: &S) -> Result<Self, Self::Rejection> {
        Tenant::current()
    }
}

#[middleware]
pub async fn resolve_workspace(
    workspace: Workspace,
    Authenticated(user): Authenticated<User>,
    request: Request,
    next: Next,
) -> laravel::Result<Response> {
    let membership = run(workspace.id, async || {
        Membership::query()
            .filter(Membership::workspace_id.eq(workspace.id) & Membership::user_id.eq(user.id))
            .filter(Membership::is_live())
            .first()
            .await
    })
    .await?;

    let Some(membership) = membership else {
        laravel::abort!(404);
    };

    context::add("workspace_id", workspace.id);
    context::add_hidden(
        "tenant",
        Tenant {
            workspace_id: workspace.id,
            slug: workspace.slug,
            name: workspace.name,
            currency: workspace.currency,
            timezone: workspace.timezone,
            user_id: user.id,
            role: membership.role,
        },
    );

    Ok(next.run(request).await)
}

pub async fn run<T>(workspace_id: Uuid, work: impl AsyncFnOnce() -> laravel::Result<T>) -> laravel::Result<T> {
    with_setting("app.workspace_id", workspace_id.to_string(), work).await
}

pub async fn as_user<T>(user_id: Uuid, work: impl AsyncFnOnce() -> laravel::Result<T>) -> laravel::Result<T> {
    with_setting("app.user_id", user_id.to_string(), work).await
}

pub async fn by_invitation_token<T>(
    token_hash: &str,
    work: impl AsyncFnOnce() -> laravel::Result<T>,
) -> laravel::Result<T> {
    with_setting("app.invitation_token", token_hash.to_owned(), work).await
}

async fn with_setting<T>(
    name: &'static str,
    value: String,
    work: impl AsyncFnOnce() -> laravel::Result<T>,
) -> laravel::Result<T> {
    db::transaction(async |tx| {
        let previous = db::query!(tx, "SELECT coalesce(current_setting({name}, true), '')")
            .scalar::<String>()
            .await?;

        db::query!(tx, "SELECT set_config({name}, {value}, true)")
            .scalar::<String>()
            .await?;

        let result = work().await?;

        db::query!("SELECT set_config({name}, {previous}, true)")
            .scalar::<String>()
            .await?;

        Ok(result)
    })
    .await
}
