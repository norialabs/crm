use laravel::inertia::{self, props};
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::validation::invalid;
use serde::Deserialize;

use crate::models::{Channel, MessageTemplate};
use crate::tenancy::Tenant;

#[derive(Deserialize)]
pub struct TemplateParams {
    template: Uuid,
}

#[laravel::input]
#[validate(authenticated)]
pub struct TemplateForm {
    #[validate(required, max_length(128))]
    name: String,
    channel: Channel,
    #[validate(max_length(256))]
    subject: Option<String>,
    #[validate(required, max_length(20000))]
    body: String,
    #[serde(default)]
    shared: bool,
}

impl TemplateForm {
    fn subject(&self) -> Option<&str> {
        (self.channel == Channel::Email)
            .then_some(self.subject.as_deref())
            .flatten()
    }
}

pub async fn index(tenant: Tenant, request: Request) -> laravel::Result<Response> {
    let templates = tenant
        .scope(async || {
            visible(&tenant)
                .with(MessageTemplate::creator)
                .order_by(MessageTemplate::name)
                .order_by(MessageTemplate::id)
                .get()
                .await
        })
        .await?;
    if request.header("X-Inertia").is_none()
        && request
            .header("Accept")
            .is_some_and(|accept| accept.contains("application/json"))
    {
        return Ok(Json(serde_json::json!({"templates": templates})).into_response());
    }
    Ok(inertia::render("settings/Templates", props! { templates, channels => Channel::ALL }).into_response())
}

pub async fn store(tenant: Tenant, Valid(form): Valid<TemplateForm>) -> laravel::Result<Redirect> {
    if form.name.trim().is_empty() {
        invalid!(name => "Enter a template name.");
    }
    tenant
        .scope(async || {
            create!(MessageTemplate {
                workspace_id: tenant.workspace_id,
                creator_id: tenant.user_id,
                name: form.name.trim(),
                channel: form.channel,
                subject: form.subject(),
                body: &form.body,
                shared: form.shared,
            })
            .await
        })
        .await?;
    inertia::flash("toast", "Template saved.")?;
    Ok(Redirect::back())
}

pub async fn change(
    tenant: Tenant,
    Params(params): Params<TemplateParams>,
    Valid(form): Valid<TemplateForm>,
) -> laravel::Result<Redirect> {
    if form.name.trim().is_empty() {
        invalid!(name => "Enter a template name.");
    }
    tenant
        .scope(async || {
            let mut template = editable(&tenant, params.template).await?;
            update!(template {
                name: form.name.trim(),
                channel: form.channel,
                subject: form.subject(),
                body: &form.body,
                shared: form.shared,
            })
            .await
        })
        .await?;
    inertia::flash("toast", "Template saved.")?;
    Ok(Redirect::back())
}

pub async fn destroy(tenant: Tenant, Params(params): Params<TemplateParams>) -> laravel::Result<Redirect> {
    tenant
        .scope(async || {
            let mut template = editable(&tenant, params.template).await?;
            update!(template {
                deleted_at: laravel::now()
            })
            .await
        })
        .await?;
    inertia::flash("toast", "Template removed.")?;
    Ok(Redirect::back())
}

fn visible(tenant: &Tenant) -> laravel::db::Builder<MessageTemplate> {
    MessageTemplate::query()
        .filter(MessageTemplate::workspace_id.eq(tenant.workspace_id) & MessageTemplate::is_live())
        .filter(MessageTemplate::shared.eq(true) | MessageTemplate::creator_id.eq(tenant.user_id))
}

async fn editable(tenant: &Tenant, id: Uuid) -> laravel::Result<MessageTemplate> {
    let template = visible(tenant)
        .filter(MessageTemplate::id.eq(id))
        .lock_for_update()
        .first_or_fail()
        .await?;
    if template.creator_id != tenant.user_id {
        tenant.require_manager()?;
    }
    Ok(template)
}
