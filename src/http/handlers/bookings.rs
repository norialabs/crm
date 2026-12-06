use laravel::axum::body::Bytes;
use laravel::axum::http::HeaderMap;
use laravel::cache;
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::str::{self, Uuid};
use laravel::validation::invalid;
use serde::Deserialize;
use serde_json::{Value, json};

use crate::actions::messages;
use crate::mailboxes::calcom;
use crate::models::{BookingConnection, Membership, Workspace};
use crate::notifications;
use crate::tenancy::{self, Tenant};

#[laravel::input]
#[validate(authenticated)]
pub struct Setup {
    #[validate(required, max_length(256))]
    api_key: String,
    #[validate(max_length(256))]
    base_url: Option<String>,
}

#[derive(Deserialize)]
pub struct HookParams {
    workspace: String,
    connection: String,
}

pub async fn current(tenant: &Tenant) -> laravel::Result<Option<BookingConnection>> {
    tenant.scope(async || owned(tenant).first().await).await
}

pub async fn connect(tenant: Tenant, Valid(form): Valid<Setup>) -> laravel::Result<Redirect> {
    let base = form
        .base_url
        .as_deref()
        .map(str::trim)
        .filter(|url| !url.is_empty())
        .unwrap_or(calcom::CLOUD_URL);
    let Some(base) = calcom::allowed_base(base) else {
        invalid!(base_url => "Enter the Cal.com API address configured for this server.");
    };
    let key = form.api_key.trim();
    if key.is_empty() {
        invalid!(api_key => "Enter a Cal.com API key.");
    }
    cache::lock(&configuration_lock(&tenant), 1.minutes())?
        .get(async || {
            if current(&tenant).await?.is_some() {
                invalid!(api_key => "Disconnect your existing Cal.com account first.");
            }
            let profile = match calcom::me(&base, key).await {
                Ok(profile) if !profile.username.is_empty() && profile.username.len() <= 128 => profile,
                _ => invalid!(api_key => "Cal.com could not verify this API key."),
            };
            let secret = str::random(64);
            let mut connection = tenant
                .scope(async || {
                    tenant.lock_actor().await?;
                    create!(BookingConnection {
                        workspace_id: tenant.workspace_id,
                        user_id: tenant.user_id,
                        provider: calcom::SOURCE,
                        base_url: &base,
                        api_key: key,
                        username: &profile.username,
                        webhook_secret: &secret,
                        status: "pending",
                    })
                    .await
                })
                .await?;
            let subscriber = laravel::url::to(&format!("/hooks/calcom/{}/{}", tenant.workspace_id, connection.id));
            let result = calcom::create_webhook(&base, key, &subscriber, &secret).await;
            tenant
                .scope(async || match result {
                    Ok(ref id) => {
                        update!(connection {
                            webhook_id: id,
                            status: "active"
                        })
                        .await
                    }
                    Err(_) => {
                        update!(connection {
                            status: "error",
                            last_error: "Cal.com could not register the booking webhook."
                        })
                        .await
                    }
                })
                .await?;
            laravel::inertia::flash(
                "toast",
                if result.is_ok() {
                    "Cal.com connected."
                } else {
                    "Cal.com connected, but its booking webhook needs attention."
                },
            )?;
            Ok(Redirect::to("/account"))
        })
        .await?
        .ok_or_else(|| laravel::abort(409))
}

pub async fn disconnect(tenant: Tenant) -> laravel::Result<Redirect> {
    cache::lock(&configuration_lock(&tenant), 1.minutes())?
        .get(async || {
            let previous = tenant
                .scope(async || {
                    let mut connection = owned(&tenant).lock_for_update().first_or_fail().await?;
                    let remote = connection
                        .webhook_id
                        .as_ref()
                        .map(|id| (connection.base_url.clone(), connection.api_key.to_string(), id.clone()));
                    update!(connection {
                        deleted_at: laravel::now(),
                        api_key: "",
                        webhook_secret: "",
                        webhook_id: Option::<String>::None,
                    })
                    .await?;
                    Ok(remote)
                })
                .await?;
            if let Some((base, key, id)) = previous
                && let Err(error) = calcom::delete_webhook(&base, &key, &id).await
            {
                tracing::warn!(connection = %id, %error, "Cal.com webhook cleanup failed");
            }
            laravel::inertia::flash("toast", "Cal.com disconnected. Existing meetings were kept.")?;
            Ok(Redirect::to("/account"))
        })
        .await?
        .ok_or_else(|| laravel::abort(409))
}

pub async fn links(tenant: Tenant) -> laravel::Result<Json<Value>> {
    let Some(connection) = current(&tenant).await? else {
        return Ok(Json(json!({"connected":false, "links": []})));
    };
    let Some(username) = connection.username.as_deref() else {
        return Ok(Json(json!({"connected":false, "links": []})));
    };
    match calcom::event_types(&connection.base_url, &connection.api_key, username).await {
        Ok(events) => {
            let links: Vec<_> = events
                .into_iter()
                .filter(|event| {
                    !event.hidden
                        && url::Url::parse(&event.booking_url).is_ok_and(|url| {
                            url.scheme() == "https"
                                && url.host_str().is_some()
                                && url.username().is_empty()
                                && url.password().is_none()
                        })
                })
                .map(
                    |event| json!({"title": event.title, "minutes": event.length_in_minutes, "url": event.booking_url}),
                )
                .collect();
            Ok(Json(json!({"connected":true, "links":links})))
        }
        Err(_) => Ok(Json(
            json!({"connected":true, "links":[], "error": "Cal.com booking links are unavailable."}),
        )),
    }
}

pub async fn receive(
    Params(params): Params<HookParams>,
    headers: HeaderMap,
    body: Bytes,
) -> laravel::Result<Json<Value>> {
    let workspace_id: Uuid = params.workspace.parse().map_err(|_| laravel::abort(404))?;
    let connection_id: Uuid = params.connection.parse().map_err(|_| laravel::abort(404))?;
    let workspace = Workspace::find_or_fail(workspace_id).await?;
    if !workspace.is_available() {
        laravel::abort!(404);
    }
    let signature = headers
        .get("x-cal-signature-256")
        .and_then(|value| value.to_str().ok())
        .unwrap_or_default();
    let (user_id, outcome, guest) = tenancy::run(workspace_id, async || {
        let mut connection = BookingConnection::query()
            .filter(BookingConnection::workspace_id.eq(workspace_id) & BookingConnection::id.eq(connection_id))
            .filter(BookingConnection::provider.eq(calcom::SOURCE) & BookingConnection::is_live())
            .lock_for_update()
            .first_or_fail()
            .await?;
        if !calcom::valid_signature(&connection.webhook_secret, signature, &body) {
            laravel::abort!(401);
        }
        let event: calcom::BookingEvent = serde_json::from_slice(&body).map_err(|_| laravel::abort(400))?;
        let member = Membership::query()
            .filter(Membership::workspace_id.eq(workspace_id) & Membership::user_id.eq(connection.user_id))
            .filter(Membership::is_live())
            .exists()
            .await?;
        if !member {
            return Ok((connection.user_id, None, String::new()));
        }
        let guest = event
            .payload
            .guest()
            .map(|guest| {
                if guest.name.trim().is_empty() {
                    guest.email.clone()
                } else {
                    guest.name.clone()
                }
            })
            .unwrap_or_default();
        let outcome = messages::record_booking(&connection, &event).await?;
        if calcom::TRIGGERS.contains(&event.trigger.as_str()) {
            update!(connection {
                last_booking_at: laravel::now(),
                status: "active",
                last_error: Option::<String>::None
            })
            .await?;
        }
        Ok((connection.user_id, outcome, guest))
    })
    .await?;
    if let Some(outcome) = outcome {
        notifications::settle(
            notifications::booking(workspace_id, user_id, &outcome.activity, &guest, outcome.kind).await,
        );
    }
    Ok(Json(json!({"received": true})))
}

fn owned(tenant: &Tenant) -> laravel::db::Builder<BookingConnection> {
    BookingConnection::query()
        .filter(BookingConnection::workspace_id.eq(tenant.workspace_id) & BookingConnection::user_id.eq(tenant.user_id))
        .filter(BookingConnection::provider.eq(calcom::SOURCE) & BookingConnection::is_live())
}

fn configuration_lock(tenant: &Tenant) -> String {
    format!("calcom:connection:{}:{}", tenant.workspace_id, tenant.user_id)
}
