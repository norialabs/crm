use laravel::auth::Authenticated;
use laravel::db;
use laravel::inertia::{self, HttpResponse, Page, props};
use laravel::model::update;
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::validation::{Sometimes, invalid};
use serde::{Deserialize, Serialize};

use crate::models::{Notification, User, Workspace};
use crate::notifications::{self as alerts, Choice, Kind};
use crate::tenancy::{self, Tenant};

const LISTED: u64 = 200;

#[derive(Deserialize)]
pub struct NotificationParams {
    notification: Uuid,
}

#[derive(Serialize)]
pub struct Entry {
    #[serde(flatten)]
    notification: Notification,
    workspace: String,
}

struct Seat {
    workspace_id: Uuid,
    name: String,
}

async fn seats(user_id: Uuid) -> laravel::Result<Vec<Seat>> {
    Ok(tenancy::seats_for(user_id)
        .await?
        .into_iter()
        .filter(|membership| membership.workspace.is_available())
        .map(|membership| Seat {
            workspace_id: membership.workspace_id,
            name: membership.workspace.name.clone(),
        })
        .collect())
}

async fn latest(user_id: Uuid, limit: u64) -> laravel::Result<(Vec<Entry>, usize)> {
    let seats = seats(user_id).await?;
    let mut list = Vec::new();
    for seat in &seats {
        let workspace_id = seat.workspace_id;
        let found = tenancy::run(workspace_id, async || {
            Notification::query()
                .filter(Notification::workspace_id.eq(workspace_id) & Notification::user_id.eq(user_id))
                .order_by(Notification::created_at.desc())
                .order_by(Notification::id.desc())
                .limit(limit)
                .get()
                .await
        })
        .await?;
        list.extend(found.into_iter().map(|notification| Entry {
            notification,
            workspace: seat.name.clone(),
        }));
    }
    list.sort_by(|a, b| {
        b.notification
            .created_at
            .cmp(&a.notification.created_at)
            .then_with(|| b.notification.id.to_string().cmp(&a.notification.id.to_string()))
    });
    list.truncate(limit as usize);
    Ok((list, seats.len()))
}

pub async fn index(Authenticated(user): Authenticated<User>) -> laravel::Result<Page> {
    let (notifications, workspaces) = latest(user.id, LISTED).await?;
    Ok(inertia::render(
        "notifications/Index",
        props! { notifications, workspaces },
    ))
}

pub async fn recent(Authenticated(user): Authenticated<User>) -> laravel::Result<Json<serde_json::Value>> {
    let (notifications, workspaces) = latest(user.id, 8).await?;
    Ok(Json(
        serde_json::json!({ "notifications": notifications, "workspaces": workspaces }),
    ))
}

async fn mark(user_id: Uuid, id: Uuid, read: bool) -> laravel::Result<Notification> {
    for seat in seats(user_id).await? {
        let workspace_id = seat.workspace_id;
        let marked = tenancy::run(workspace_id, async || {
            let found = Notification::query()
                .filter(Notification::workspace_id.eq(workspace_id) & Notification::user_id.eq(user_id))
                .filter(Notification::id.eq(id))
                .first()
                .await?;
            let Some(mut notice) = found else {
                return Ok(None);
            };
            let read_at = read.then(|| laravel::now().timestamp());
            update!(notice { read_at: read_at }).await?;
            Ok(Some(notice))
        })
        .await?;
        if let Some(notice) = marked {
            return Ok(notice);
        }
    }
    laravel::abort!(404)
}

pub async fn read(
    Authenticated(user): Authenticated<User>,
    Params(params): Params<NotificationParams>,
) -> laravel::Result<HttpResponse> {
    let notice = mark(user.id, params.notification, true).await?;
    inertia::location(&notice.url)
}

pub async fn unread(
    Authenticated(user): Authenticated<User>,
    Params(params): Params<NotificationParams>,
) -> laravel::Result<Redirect> {
    mark(user.id, params.notification, false).await?;
    Ok(Redirect::back())
}

pub async fn read_all(Authenticated(user): Authenticated<User>) -> laravel::Result<Redirect> {
    let user_id = user.id;
    let now = laravel::now().timestamp();
    for seat in seats(user_id).await? {
        let workspace_id = seat.workspace_id;
        tenancy::run(workspace_id, async || {
            db::query!(
                "UPDATE notifications SET read_at = {now}, updated_at = {now} WHERE workspace_id = {workspace_id} AND user_id = {user_id} AND read_at IS NULL"
            )
            .statement()
            .await?;
            Ok(())
        })
        .await?;
    }
    Ok(Redirect::back())
}

#[laravel::input]
#[validate(authenticated)]
pub struct PreferenceChange {
    kind: Kind,
    #[serde(default)]
    in_app: bool,
    #[serde(default)]
    email: bool,
    #[serde(default)]
    sms: bool,
    #[serde(default)]
    whatsapp: bool,
    #[serde(default)]
    telegram: bool,
}

pub async fn update_preference(tenant: Tenant, Valid(form): Valid<PreferenceChange>) -> laravel::Result<Redirect> {
    let choice = Choice {
        in_app: form.in_app,
        email: form.email,
        sms: form.sms,
        whatsapp: form.whatsapp,
        telegram: form.telegram,
    };
    alerts::save_preference(tenant.workspace_id, tenant.user_id, form.kind, choice).await?;
    Ok(Redirect::back())
}

#[laravel::input]
#[validate(authenticated)]
pub struct TextAlerts {
    sms: Sometimes<Option<bool>>,
    whatsapp: Sometimes<Option<bool>>,
}

pub async fn update_text_alerts(tenant: Tenant, Valid(form): Valid<TextAlerts>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    let sms = form.sms.present().copied().flatten();
    let whatsapp = form.whatsapp.present().copied().flatten();
    if whatsapp == Some(true) && !alerts::whatsapp_ready() {
        invalid!(whatsapp => "WhatsApp alerts need an approved template set as REACH_WHATSAPP_ALERT_TEMPLATE first.");
    }
    if sms.is_none() && whatsapp.is_none() {
        return Ok(Redirect::back());
    }

    tenant
        .scope(async || {
            let mut workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
            update!(workspace {
                sms_alerts: sms.unwrap_or(workspace.sms_alerts),
                whatsapp_alerts: whatsapp.unwrap_or(workspace.whatsapp_alerts),
            })
            .await
        })
        .await?;

    Ok(Redirect::back())
}
