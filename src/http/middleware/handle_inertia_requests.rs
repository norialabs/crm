use laravel::inertia::{self, Props, props};
use laravel::prelude::*;
use serde::Serialize;
use serde_json::json;

use crate::models::{ActionStatus, AgentAction, ObjectType, User};
use crate::tenancy::{self, Tenant};

pub struct HandleInertiaRequests;

#[derive(Serialize)]
struct Seat {
    id: laravel::str::Uuid,
    slug: String,
    name: String,
    role: crate::models::Role,
}

impl inertia::Middleware for HandleInertiaRequests {
    async fn share(&self, request: &Request) -> laravel::Result<Props> {
        let user: Option<User> = request.user().await?;
        let user_id = user.as_ref().map(|user| user.id);

        Ok(props! {
            name => laravel::config().app.name.clone(),
            auth => json!({ "user": user }),
            tenant => inertia::lazy(async || Tenant::current().ok()),
            currencies => crate::money::currencies(),
            unread => inertia::lazy(async move || match (user_id, Tenant::current().is_ok()) {
                (Some(user_id), true) => crate::notifications::unread(user_id).await,
                _ => Ok(0),
            }),
            object_types => inertia::lazy(async || match Tenant::current() {
                Ok(tenant) => object_types(&tenant).await,
                Err(_) => Ok(Vec::new()),
            }),
            suggestions => inertia::lazy(async || match Tenant::current() {
                Ok(tenant) => suggestions(&tenant).await,
                Err(_) => Ok(0),
            }),
            seats => inertia::lazy(async move || match user_id {
                Some(user_id) => seats(user_id).await,
                None => Ok(Vec::new()),
            }),
        })
    }

    fn error_page(&self) -> Option<&str> {
        Some("Error")
    }

    fn configure(&self, config: inertia::Config) -> inertia::Config {
        config.encrypt_history(true)
    }
}

async fn seats(user_id: laravel::str::Uuid) -> laravel::Result<Vec<Seat>> {
    let memberships = tenancy::seats_for(user_id).await?;

    let mut seats: Vec<Seat> = memberships
        .into_iter()
        .filter(|membership| !membership.workspace.is_suspended())
        .map(|membership| Seat {
            id: membership.workspace_id,
            slug: membership.workspace.slug.clone(),
            name: membership.workspace.name.clone(),
            role: membership.role,
        })
        .collect();

    seats.sort_by_key(|seat| seat.name.to_lowercase());

    Ok(seats)
}

async fn object_types(tenant: &Tenant) -> laravel::Result<Vec<ObjectType>> {
    let workspace_id = tenant.workspace_id;
    tenancy::run(workspace_id, async || {
        ObjectType::query()
            .filter(ObjectType::workspace_id.eq(workspace_id) & ObjectType::is_active())
            .order_by(ObjectType::position)
            .order_by(ObjectType::id)
            .get()
            .await
    })
    .await
}

async fn suggestions(tenant: &Tenant) -> laravel::Result<u64> {
    let (workspace_id, user_id) = (tenant.workspace_id, tenant.user_id);
    tenancy::run(workspace_id, async || {
        AgentAction::query()
            .filter(AgentAction::workspace_id.eq(workspace_id) & AgentAction::requester_id.eq(user_id))
            .filter(AgentAction::status.eq(ActionStatus::Proposed))
            .count()
            .await
    })
    .await
}
