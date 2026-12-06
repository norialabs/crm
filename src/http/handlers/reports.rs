use laravel::db::{Builder, Json as JsonColumn};
use laravel::inertia::{self, Page, props};
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::validation::invalid;
use serde::Serialize;

use crate::http::handlers::lookups;
use crate::models::Report;
use crate::reports::{self as engine, ReportResult, Spec};
use crate::tenancy::Tenant;

#[derive(serde::Deserialize)]
pub struct ReportParams {
    report: Uuid,
}

#[laravel::input]
pub struct SpecInput {
    #[validate(max_length(32))]
    pub object: Option<String>,
    #[validate(max_length(32))]
    pub measure: Option<String>,
    #[validate(max_length(32))]
    pub group_by: Option<String>,
    #[validate(max_length(32))]
    pub date_field: Option<String>,
    #[validate(max_length(32))]
    pub period: Option<String>,
    #[validate(max_length(16))]
    pub status: Option<String>,
    #[validate(max_length(16))]
    pub chart: Option<String>,
    #[validate(max_length(64))]
    pub owner_id: Option<String>,
    #[validate(max_length(64))]
    pub pipeline_id: Option<String>,
}

impl From<&SpecInput> for Spec {
    fn from(input: &SpecInput) -> Self {
        let text = |value: &Option<String>| value.clone().unwrap_or_default();
        Spec {
            object: text(&input.object),
            measure: text(&input.measure),
            group_by: text(&input.group_by),
            date_field: text(&input.date_field),
            period: text(&input.period),
            status: text(&input.status),
            chart: text(&input.chart),
            owner_id: text(&input.owner_id),
            pipeline_id: text(&input.pipeline_id),
        }
    }
}

#[laravel::input]
#[validate(authenticated)]
pub struct SpecRequest {
    pub spec: Option<SpecInput>,
}

impl SpecRequest {
    fn spec(&self) -> Spec {
        self.spec.as_ref().map(Spec::from).unwrap_or_default()
    }
}

#[laravel::input]
#[validate(authenticated)]
pub struct ReportForm {
    #[validate(required, max_length(128))]
    pub name: String,
    pub spec: Option<SpecInput>,
    #[serde(default)]
    pub shared: bool,
    #[serde(default)]
    pub pinned: bool,
}

#[derive(Serialize)]
pub struct Pinned {
    pub id: Uuid,
    pub name: String,
    pub result: ReportResult,
}

pub async fn index(tenant: Tenant) -> laravel::Result<Page> {
    let page = tenant
        .scope(async || {
            let reports = visible(&tenant)
                .with(Report::creator)
                .order_by(Report::updated_at.desc())
                .order_by(Report::id.desc())
                .get()
                .await?;
            let members = lookups::members(&tenant).await?;
            let pipelines = lookups::pipelines(&tenant).await?;
            Ok(props! { reports, members, pipelines })
        })
        .await?;

    Ok(inertia::render("reports/Index", page))
}

pub async fn show(tenant: Tenant, Params(params): Params<ReportParams>) -> laravel::Result<Page> {
    let page = tenant
        .scope(async || {
            let report = find(&tenant, params.report).await?;
            let result = engine::run(&tenant, report.spec.0.clone()).await?;
            let members = lookups::members(&tenant).await?;
            let pipelines = lookups::pipelines(&tenant).await?;
            let editable = report.creator_id == tenant.user_id || tenant.role.can_manage_workspace();
            Ok(props! { report, result, members, pipelines, editable })
        })
        .await?;

    Ok(inertia::render("reports/Show", page))
}

pub async fn preview(tenant: Tenant, Valid(form): Valid<SpecRequest>) -> laravel::Result<Json<ReportResult>> {
    Ok(Json(engine::run(&tenant, form.spec()).await?))
}

#[laravel::input]
#[validate(authenticated)]
pub struct PlanQuestion {
    #[validate(required, max_length(1000))]
    question: String,
}

pub async fn plan(tenant: Tenant, Valid(form): Valid<PlanQuestion>) -> laravel::Result<Json<serde_json::Value>> {
    let schema = serde_json::json!({
        "type": "object",
        "additionalProperties": false,
        "required": ["object", "measure", "group_by", "period"],
        "properties": {
            "object": { "type": "string", "enum": ["deals", "contacts", "companies", "activities", "messages"] },
            "measure": { "type": "string", "enum": ["count", "value", "average_value", "weighted_value", "win_rate"] },
            "group_by": { "type": "string" },
            "period": { "type": "string" }
        }
    });
    let (spec, _): (Spec, String) = crate::ai::structured(
        crate::ai::Call {
            workspace_id: tenant.workspace_id,
            user_id: Some(tenant.user_id),
            feature: "report_plan".to_owned(),
            effort: "low",
            system: "Translate the question into a CRM report specification.".to_owned(),
            prompt: form.question,
            ..Default::default()
        },
        schema,
    )
    .await
    .map_err(|err| crate::agents::explain(&err))?;
    let result = engine::run(&tenant, spec).await?;
    let name = result.title.clone();
    Ok(Json(serde_json::json!({
        "spec": result.spec,
        "result": result,
        "name": name,
    })))
}

pub async fn store(tenant: Tenant, Valid(form): Valid<ReportForm>) -> laravel::Result<Redirect> {
    let spec = normalized(form.spec.as_ref().map(Spec::from).unwrap_or_default())?;

    let report = tenant
        .scope(async || {
            create!(Report {
                workspace_id: tenant.workspace_id,
                name: form.name.trim(),
                spec: JsonColumn(spec.clone()),
                creator_id: tenant.user_id,
                shared: form.shared,
                pinned: form.pinned,
            })
            .await
        })
        .await?;

    inertia::flash("toast", "Report saved.")?;

    Ok(Redirect::to(tenant.path(&format!("/reports/{}", report.id))))
}

pub async fn update(
    tenant: Tenant,
    Params(params): Params<ReportParams>,
    Valid(form): Valid<ReportForm>,
) -> laravel::Result<Redirect> {
    let spec = normalized(form.spec.as_ref().map(Spec::from).unwrap_or_default())?;

    tenant
        .scope(async || {
            let mut report = editable(&tenant, params.report).await?;
            update!(report {
                name: form.name.trim(),
                spec: JsonColumn(spec.clone()),
                shared: form.shared,
                pinned: form.pinned,
            })
            .await
        })
        .await?;

    inertia::flash("toast", "Report saved.")?;

    Ok(Redirect::back())
}

pub async fn destroy(tenant: Tenant, Params(params): Params<ReportParams>) -> laravel::Result<Redirect> {
    tenant
        .scope(async || {
            let mut report = editable(&tenant, params.report).await?;
            update!(report {
                deleted_at: laravel::now()
            })
            .await
        })
        .await?;

    inertia::flash("toast", "Report deleted.")?;

    Ok(Redirect::to(tenant.path("/reports")))
}

pub async fn pinned_for(tenant: &Tenant) -> laravel::Result<Vec<Pinned>> {
    let saved = tenant
        .scope(async || {
            Report::query()
                .filter(Report::workspace_id.eq(tenant.workspace_id) & Report::creator_id.eq(tenant.user_id))
                .filter(Report::pinned.eq(true) & Report::is_live())
                .order_by(Report::created_at)
                .order_by(Report::id)
                .limit(8)
                .get()
                .await
        })
        .await?;

    let mut pinned = Vec::with_capacity(saved.len());
    for report in saved {
        if let Ok(result) = engine::run(tenant, report.spec.0.clone()).await {
            pinned.push(Pinned {
                id: report.id,
                name: report.name,
                result,
            });
        }
    }
    Ok(pinned)
}

fn normalized(spec: Spec) -> laravel::Result<Spec> {
    match engine::normalize(spec) {
        Ok(spec) => Ok(spec),
        Err(message) => invalid!(spec => message),
    }
}

fn visible(tenant: &Tenant) -> Builder<Report> {
    Report::query()
        .filter(Report::workspace_id.eq(tenant.workspace_id) & Report::is_live())
        .filter(Report::creator_id.eq(tenant.user_id) | Report::shared.eq(true))
}

async fn find(tenant: &Tenant, id: Uuid) -> laravel::Result<Report> {
    visible(tenant)
        .with(Report::creator)
        .filter(Report::id.eq(id))
        .first_or_fail()
        .await
}

async fn editable(tenant: &Tenant, id: Uuid) -> laravel::Result<Report> {
    let report = find(tenant, id).await?;
    if report.creator_id != tenant.user_id && !tenant.role.can_manage_workspace() {
        laravel::abort!(403);
    }
    Ok(report)
}
