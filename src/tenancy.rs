use laravel::auth::Authenticated;
use laravel::axum::extract::FromRequestParts;
use laravel::axum::http::request::Parts;
use laravel::context;
use laravel::db;
use laravel::http::{Json, Next, middleware};
use laravel::inertia;
use laravel::prelude::*;
use laravel::str::Uuid;
use serde::{Deserialize, Serialize};

use crate::events::{self, Source};
use crate::models::{Entity, Membership, Role, User, Visibility, Workspace};

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Tenant {
    pub workspace_id: Uuid,
    pub slug: String,
    pub name: String,
    pub currency: String,
    pub timezone: String,
    pub user_id: Uuid,
    pub role: Role,
    pub visibility: Visibility,
    pub partners: bool,
}

impl Tenant {
    pub fn current() -> laravel::Result<Tenant> {
        context::get_hidden("tenant").ok_or_else(|| laravel::abort(404))
    }

    pub async fn for_member(workspace_id: Uuid, user_id: Uuid) -> laravel::Result<Option<Tenant>> {
        let Some(workspace) = Workspace::find(workspace_id).await?.filter(Workspace::is_available) else {
            return Ok(None);
        };
        let membership = run(workspace_id, async || {
            Membership::query()
                .filter(Membership::workspace_id.eq(workspace_id) & Membership::user_id.eq(user_id))
                .filter(Membership::is_live())
                .first()
                .await
        })
        .await?;
        Ok(membership.map(|membership| Tenant {
            workspace_id,
            slug: workspace.slug,
            name: workspace.name,
            currency: workspace.currency,
            timezone: workspace.timezone,
            user_id,
            role: membership.role,
            visibility: workspace.member_visibility,
            partners: workspace.partners_enabled,
        }))
    }

    pub async fn scope<T>(&self, work: impl AsyncFnOnce() -> laravel::Result<T>) -> laravel::Result<T> {
        let workspace_id = self.workspace_id.to_string();
        let viewer_id = self.user_id.to_string();
        let viewer_scope = if self.role.can_manage_workspace() {
            Visibility::Everyone
        } else {
            self.visibility
        }
        .as_str();

        db::transaction(async |tx| {
            let (previous_workspace, previous_viewer, previous_scope) = db::query!(
                tx,
                "SELECT coalesce(current_setting('app.workspace_id', true), ''),
                    coalesce(current_setting('app.viewer_id', true), ''),
                    coalesce(current_setting('app.viewer_scope', true), '')"
            )
            .select_one_as::<(String, String, String)>()
            .await?
            .ok_or_else(|| laravel::abort(500))?;
            db::query!(
                tx,
                "SELECT set_config('app.workspace_id', {workspace_id}, true),
                    set_config('app.viewer_id', {viewer_id}, true),
                    set_config('app.viewer_scope', {viewer_scope}, true)"
            )
            .statement()
            .await?;

            let result = work().await?;

            db::query!(
                tx,
                "SELECT set_config('app.workspace_id', {previous_workspace}, true),
                    set_config('app.viewer_id', {previous_viewer}, true),
                    set_config('app.viewer_scope', {previous_scope}, true)"
            )
            .statement()
            .await?;
            Ok(result)
        })
        .await
    }

    pub fn view_scope(&self) -> Visibility {
        if self.role.can_manage_workspace() {
            Visibility::Everyone
        } else {
            self.visibility
        }
    }

    pub fn offers(&self, entity: Entity) -> bool {
        entity != Entity::Partner || self.partners
    }

    pub fn require_partners(&self) -> laravel::Result<()> {
        if self.partners {
            Ok(())
        } else {
            Err(laravel::abort(404))
        }
    }

    pub fn require_manager(&self) -> laravel::Result<()> {
        if self.role.can_manage_workspace() {
            Ok(())
        } else {
            Err(laravel::abort(403))
        }
    }

    pub(crate) async fn lock_actor(&self) -> laravel::Result<Membership> {
        let workspace_id = self.workspace_id;
        db::query!(
            "SELECT id FROM workspaces WHERE id = {workspace_id}
                AND suspended_at IS NULL AND deletion_requested_at IS NULL FOR UPDATE"
        )
        .scalar::<Uuid>()
        .await?
        .ok_or_else(|| laravel::abort(404))?;

        Membership::query()
            .filter(Membership::workspace_id.eq(workspace_id) & Membership::user_id.eq(self.user_id))
            .filter(Membership::is_live())
            .first_or_fail()
            .await
    }

    pub fn path(&self, rest: &str) -> String {
        rest.to_owned()
    }
}

impl<S: Send + Sync> FromRequestParts<S> for Tenant {
    type Rejection = laravel::Error;

    async fn from_request_parts(_parts: &mut Parts, _state: &S) -> Result<Self, Self::Rejection> {
        Tenant::current()
    }
}

#[middleware]
pub async fn require_partners(tenant: Tenant, request: Request, next: Next) -> laravel::Result<Response> {
    tenant.require_partners()?;
    Ok(next.run(request).await)
}

#[middleware]
pub async fn resolve_current_workspace(
    Authenticated(user): Authenticated<User>,
    request: Request,
    next: Next,
) -> laravel::Result<Response> {
    let Some(seat) = current_seat(&user).await? else {
        return Ok(Redirect::to("/workspaces").into_response());
    };
    let workspace = &*seat.workspace;
    if Some(workspace.id) != user.current_workspace_id {
        switch_to(user.id, workspace.id).await?;
    }

    if let Some(expected) = request.header("X-Workspace").filter(|header| !header.is_empty())
        && expected.parse::<Uuid>().ok() != Some(workspace.id)
    {
        let message = format!(
            "You switched to {} in another tab, so nothing was saved here.",
            workspace.name
        );
        if request.header("X-Inertia").is_some() {
            inertia::flash("toast", message)?;
            return Ok(inertia::location("/")?.into_response());
        }
        return Ok(Json(serde_json::json!({ "message": message })).with_status(409));
    }

    share_workspace(workspace, &seat);
    Ok(next.run(request).await)
}

fn share_workspace(workspace: &Workspace, membership: &Membership) {
    context::add("workspace_id", workspace.id);
    events::act_as(Some(membership.user_id), Source::Web);
    context::add_hidden(
        "tenant",
        Tenant {
            workspace_id: workspace.id,
            slug: workspace.slug.clone(),
            name: workspace.name.clone(),
            currency: workspace.currency.clone(),
            timezone: workspace.timezone.clone(),
            user_id: membership.user_id,
            role: membership.role,
            visibility: workspace.member_visibility,
            partners: workspace.partners_enabled,
        },
    );
}

async fn current_seat(user: &User) -> laravel::Result<Option<Membership>> {
    let user_id = user.id;
    let selected = user.current_workspace_id;
    as_user(user_id, async || {
        let seat_id = db::query!(
            "SELECT m.id FROM memberships AS m JOIN workspaces AS w ON w.id = m.workspace_id
                WHERE m.user_id = {user_id} AND m.deleted_at IS NULL
                    AND w.suspended_at IS NULL AND w.deletion_requested_at IS NULL
                ORDER BY (m.workspace_id = {selected}) DESC NULLS LAST, m.created_at, m.id LIMIT 1"
        )
        .scalar::<Uuid>()
        .await?;

        match seat_id {
            Some(id) => {
                Membership::query()
                    .with(Membership::workspace)
                    .filter(Membership::id.eq(id) & Membership::is_live())
                    .first()
                    .await
            }
            None => Ok(None),
        }
    })
    .await
}

pub fn link(workspace_id: Uuid, rest: &str) -> String {
    format!(
        "/workspaces/{workspace_id}/open?to={}",
        form_urlencoded::byte_serialize(rest.as_bytes()).collect::<String>()
    )
}

pub async fn seats_for(user_id: Uuid) -> laravel::Result<Vec<Membership>> {
    as_user(user_id, async || {
        Membership::query()
            .with(Membership::workspace)
            .filter(Membership::user_id.eq(user_id) & Membership::is_live())
            .order_by(Membership::created_at)
            .order_by(Membership::id)
            .get()
            .await
    })
    .await
}

pub async fn switch_to(user_id: Uuid, workspace_id: Uuid) -> laravel::Result<()> {
    as_user(user_id, async || {
        let now = laravel::now();
        let switched = db::query!(
            "WITH chosen AS (
                UPDATE users AS u
                SET current_workspace_id = w.id, updated_at = {now}
                FROM workspaces AS w
                WHERE u.id = {user_id} AND w.id = {workspace_id}
                    AND w.deletion_requested_at IS NULL AND w.suspended_at IS NULL
                    AND EXISTS (
                        SELECT 1 FROM memberships AS m
                        WHERE m.workspace_id = w.id AND m.user_id = u.id AND m.deleted_at IS NULL
                    )
                RETURNING 1
            ) SELECT EXISTS (SELECT 1 FROM chosen)"
        )
        .scalar::<bool>()
        .await?;
        if switched != Some(true) {
            laravel::abort!(404);
        }
        Ok(())
    })
    .await
}

pub async fn run<T>(workspace_id: Uuid, work: impl AsyncFnOnce() -> laravel::Result<T>) -> laravel::Result<T> {
    with_setting("app.workspace_id", workspace_id.to_string(), work).await
}

pub async fn as_user<T>(user_id: Uuid, work: impl AsyncFnOnce() -> laravel::Result<T>) -> laravel::Result<T> {
    with_setting("app.user_id", user_id.to_string(), work).await
}

pub async fn platform_scope<T>(user_id: Uuid, work: impl AsyncFnOnce() -> laravel::Result<T>) -> laravel::Result<T> {
    with_setting("app.platform_user_id", user_id.to_string(), work).await
}

pub async fn by_invitation_token<T>(
    token_hash: &str,
    work: impl AsyncFnOnce() -> laravel::Result<T>,
) -> laravel::Result<T> {
    with_setting("app.invitation_token", token_hash.to_owned(), work).await
}

pub async fn by_token_hash<T>(token_hash: &str, work: impl AsyncFnOnce() -> laravel::Result<T>) -> laravel::Result<T> {
    with_setting("app.token_hash", token_hash.to_owned(), work).await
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
