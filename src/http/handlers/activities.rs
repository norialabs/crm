use laravel::http::Download;
use laravel::inertia::{self, Page, props};
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::{Timestamp, civil};
use laravel::validation::invalid;
use serde::Serialize;

use crate::http::handlers::accounts::{ensure_member, ensure_organization, ensure_partner};
use crate::http::handlers::lookups;
use crate::http::handlers::transfer::{self as transfer_handlers, ExportQuery};
use crate::models::{Activity, ActivityKind, Contact, Deal, TransferKind};
use crate::tenancy::Tenant;
use crate::transfer::{self, Exporter};

#[derive(serde::Deserialize)]
pub struct ActivityParams {
    activity: Uuid,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, serde::Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum Whose {
    Mine,
    Everyone,
}

#[laravel::query]
#[derive(Serialize)]
pub struct TaskFilters {
    whose: Option<Whose>,
    assignee: Option<Uuid>,
}

#[laravel::input]
#[validate(authenticated)]
pub struct ActivityForm {
    kind: ActivityKind,
    #[validate(required, max_length(256))]
    subject: String,
    #[validate(max_length(20000))]
    body: Option<String>,
    due_at: Option<civil::DateTime>,
    assignee_id: Option<Uuid>,
    deal_id: Option<Uuid>,
    organization_id: Option<Uuid>,
    contact_id: Option<Uuid>,
    partner_id: Option<Uuid>,
    #[serde(default)]
    done: bool,
}

#[derive(Serialize)]
struct Agenda {
    overdue: Vec<Activity>,
    today: Vec<Activity>,
    upcoming: Vec<Activity>,
    done: Vec<Activity>,
}

pub async fn export(
    tenant: Tenant,
    Query(filters): Query<TaskFilters>,
    Query(export): Query<ExportQuery>,
) -> laravel::Result<Download> {
    let assignee = match filters.whose.unwrap_or(Whose::Mine) {
        Whose::Mine => Some(tenant.user_id),
        Whose::Everyone => filters.assignee,
    };

    let records = tenant
        .scope(async || {
            Activity::query()
                .with((
                    Activity::deal,
                    Activity::organization,
                    Activity::contact,
                    Activity::partner,
                    Activity::assignee,
                ))
                .filter(Activity::workspace_id.eq(tenant.workspace_id) & Activity::is_live())
                .filter(assignee.map(|assignee| Activity::assignee_id.eq(assignee)))
                .order_by(Activity::created_at.desc())
                .order_by(Activity::id.desc())
                .limit(transfer::MAX_EXPORT_ROWS)
                .get()
                .await
        })
        .await?;

    transfer_handlers::download(
        &tenant,
        TransferKind::Activities,
        export.format,
        Exporter::new(&tenant).activities(records),
    )
}

pub async fn index(tenant: Tenant, Query(filters): Query<TaskFilters>) -> laravel::Result<Page> {
    let whose = filters.whose.unwrap_or(Whose::Mine);
    let assignee = match whose {
        Whose::Mine => Some(tenant.user_id),
        Whose::Everyone => filters.assignee,
    };

    let (agenda, lookups) = tenant
        .scope(async || {
            let start_of_today = laravel::now().in_tz(&tenant.timezone)?.start_of_day()?.timestamp();
            let start_of_tomorrow = laravel::now()
                .in_tz(&tenant.timezone)?
                .tomorrow()?
                .start_of_day()?
                .timestamp();

            let tasks = || {
                Activity::query()
                    .with((
                        Activity::deal,
                        Activity::organization,
                        Activity::contact,
                        Activity::partner,
                        Activity::assignee,
                    ))
                    .filter(Activity::workspace_id.eq(tenant.workspace_id) & Activity::is_live())
                    .filter(assignee.map(|assignee| Activity::assignee_id.eq(assignee)))
            };

            let open = || {
                tasks()
                    .filter(Activity::is_open_task())
                    .order_by(Activity::due_at)
                    .order_by(Activity::id)
            };

            let agenda = Agenda {
                overdue: open().filter(Activity::due_at.lt(start_of_today)).get().await?,
                today: open()
                    .filter(Activity::due_at.ge(start_of_today) & Activity::due_at.lt(start_of_tomorrow))
                    .get()
                    .await?,
                upcoming: open()
                    .filter(Activity::due_at.ge(start_of_tomorrow))
                    .limit(100)
                    .get()
                    .await?,
                done: tasks()
                    .filter(Activity::completed_at.is_not_null() & Activity::due_at.is_not_null())
                    .order_by(Activity::completed_at.desc())
                    .order_by(Activity::id.desc())
                    .limit(20)
                    .get()
                    .await?,
            };

            Ok((agenda, lookups::load(&tenant).await?))
        })
        .await?;

    Ok(inertia::render(
        "activities/Index",
        props! { agenda, lookups, whose, filters },
    ))
}

pub async fn store(tenant: Tenant, Valid(form): Valid<ActivityForm>) -> laravel::Result<Redirect> {
    let due_at = due_at(&form, &tenant)?;

    tenant
        .scope(async || {
            ensure_links(&tenant, &form).await?;

            let is_task = form.kind == ActivityKind::Task || due_at.is_some();
            let assignee_id = if is_task {
                Some(form.assignee_id.unwrap_or(tenant.user_id))
            } else {
                form.assignee_id
            };
            let completed_at = (!is_task || form.done).then(laravel::now);

            create!(Activity {
                workspace_id: tenant.workspace_id,
                kind: form.kind,
                subject: &form.subject,
                body: form.body.clone(),
                due_at,
                completed_at,
                assignee_id,
                creator_id: tenant.user_id,
                deal_id: form.deal_id,
                organization_id: form.organization_id,
                contact_id: form.contact_id,
                partner_id: form.partner_id,
            })
            .await
        })
        .await?;

    let message = match (form.kind, due_at) {
        (ActivityKind::Task, _) | (_, Some(_)) => "Task scheduled.",
        _ => "Logged.",
    };
    inertia::flash("toast", message)?;

    Ok(Redirect::back())
}

pub async fn update(
    tenant: Tenant,
    Params(params): Params<ActivityParams>,
    Valid(form): Valid<ActivityForm>,
) -> laravel::Result<Redirect> {
    let due_at = due_at(&form, &tenant)?;

    tenant
        .scope(async || {
            ensure_links(&tenant, &form).await?;

            let mut activity = find(&tenant, params.activity).await?;

            update!(activity {
                kind: form.kind,
                subject: &form.subject,
                body: form.body.clone(),
                due_at,
                assignee_id: form.assignee_id,
                deal_id: form.deal_id,
                organization_id: form.organization_id,
                contact_id: form.contact_id,
                partner_id: form.partner_id,
            })
            .await
        })
        .await?;

    inertia::flash("toast", "Saved.")?;

    Ok(Redirect::back())
}

pub async fn destroy(tenant: Tenant, Params(params): Params<ActivityParams>) -> laravel::Result<Redirect> {
    tenant
        .scope(async || {
            let mut activity = find(&tenant, params.activity).await?;

            update!(activity {
                deleted_at: laravel::now()
            })
            .await
        })
        .await?;

    inertia::flash("toast", "Deleted.")?;

    Ok(Redirect::back())
}

pub mod completion {
    use super::*;

    pub async fn store(tenant: Tenant, Params(params): Params<ActivityParams>) -> laravel::Result<Redirect> {
        tenant
            .scope(async || {
                let mut activity = find(&tenant, params.activity).await?;

                if activity.completed_at.is_none() {
                    update!(activity {
                        completed_at: laravel::now()
                    })
                    .await?;
                }

                Ok(())
            })
            .await?;

        Ok(Redirect::back())
    }

    pub async fn destroy(tenant: Tenant, Params(params): Params<ActivityParams>) -> laravel::Result<Redirect> {
        tenant
            .scope(async || {
                let mut activity = find(&tenant, params.activity).await?;

                update!(activity {
                    completed_at: None::<Timestamp>
                })
                .await
            })
            .await?;

        Ok(Redirect::back())
    }
}

async fn ensure_links(tenant: &Tenant, form: &ActivityForm) -> laravel::Result<()> {
    ensure_member(tenant, form.assignee_id, "assignee_id").await?;
    ensure_organization(tenant, form.organization_id).await?;
    ensure_partner(tenant, form.partner_id).await?;

    if let Some(deal_id) = form.deal_id {
        let found = Deal::query()
            .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::id.eq(deal_id) & Deal::is_live())
            .exists()
            .await?;

        if !found {
            invalid!(deal_id => "Pick a deal in this workspace.");
        }
    }

    if let Some(contact_id) = form.contact_id {
        let found = Contact::query()
            .filter(Contact::workspace_id.eq(tenant.workspace_id) & Contact::id.eq(contact_id) & Contact::is_live())
            .exists()
            .await?;

        if !found {
            invalid!(contact_id => "Pick a contact in this workspace.");
        }
    }

    Ok(())
}

fn due_at(form: &ActivityForm, tenant: &Tenant) -> laravel::Result<Option<Timestamp>> {
    let Some(local) = form.due_at else {
        if form.kind == ActivityKind::Task {
            invalid!(due_at => "Give the task a due date.");
        }

        return Ok(None);
    };

    Ok(Some(local.in_tz(&tenant.timezone)?.timestamp()))
}

async fn find(tenant: &Tenant, id: Uuid) -> laravel::Result<Activity> {
    Activity::query()
        .filter(Activity::workspace_id.eq(tenant.workspace_id) & Activity::id.eq(id) & Activity::is_live())
        .first_or_fail()
        .await
}
