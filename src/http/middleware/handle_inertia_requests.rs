use laravel::inertia::{self, Props, props};
use laravel::prelude::*;
use serde::Serialize;
use serde_json::json;

use crate::models::{Membership, User};
use crate::tenancy::{self, Tenant};

pub struct HandleInertiaRequests;

#[derive(Serialize)]
struct Seat {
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
    let memberships = tenancy::as_user(user_id, async || {
        Membership::query()
            .with(Membership::workspace)
            .filter(Membership::user_id.eq(user_id) & Membership::is_live())
            .get()
            .await
    })
    .await?;

    let mut seats: Vec<Seat> = memberships
        .into_iter()
        .map(|membership| Seat {
            slug: membership.workspace.slug.clone(),
            name: membership.workspace.name.clone(),
            role: membership.role,
        })
        .collect();

    seats.sort_by_key(|seat| seat.name.to_lowercase());

    Ok(seats)
}
