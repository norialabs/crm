use laravel::inertia::{self, props};
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::validation::invalid;
use serde::Serialize;

use crate::actions;
use crate::models::{CloseOutcome, CloseReason, Deal, Pipeline, PipelineStage};
use crate::tenancy::Tenant;

#[derive(serde::Deserialize)]
pub struct PipelineParams {
    pipeline: Uuid,
}

#[derive(serde::Deserialize)]
pub struct StageParams {
    stage: Uuid,
}

#[laravel::input]
#[validate(authenticated)]
pub struct PipelineForm {
    #[validate(required, max_length(128))]
    name: String,
}

#[derive(Serialize)]
struct StageRow {
    #[serde(flatten)]
    stage: PipelineStage,
    open_deals: u64,
}

#[derive(Serialize)]
struct PipelineRow {
    id: Uuid,
    name: String,
    stages: Vec<StageRow>,
}

pub async fn index(tenant: Tenant, request: Request) -> laravel::Result<Response> {
    if request.header("X-Inertia").is_none()
        && request
            .header("Accept")
            .is_some_and(|accept| accept.contains("application/json"))
    {
        let pipelines = tenant
            .scope(async || crate::http::handlers::lookups::pipelines(&tenant).await)
            .await?;
        return Ok(Json(serde_json::json!({ "pipelines": pipelines })).into_response());
    }

    let pipelines = tenant
        .scope(async || {
            let mut rows = Vec::new();

            for pipeline in crate::http::handlers::lookups::pipelines(&tenant).await? {
                let mut stages = Vec::new();

                for stage in pipeline.stages {
                    let open_deals = Deal::query()
                        .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::pipeline_stage_id.eq(stage.id))
                        .filter(Deal::is_open())
                        .count()
                        .await?;

                    stages.push(StageRow { stage, open_deals });
                }

                rows.push(PipelineRow {
                    id: pipeline.id,
                    name: pipeline.name,
                    stages,
                });
            }

            Ok(rows)
        })
        .await?;

    let close_reasons = tenant
        .scope(async || CloseReason::for_workspace(tenant.workspace_id).await)
        .await?;
    Ok(inertia::render("settings/Pipelines", props! { pipelines, close_reasons }).into_response())
}

pub async fn store(tenant: Tenant, Valid(form): Valid<PipelineForm>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;

    tenant
        .scope(async || {
            let count = Pipeline::query()
                .filter(Pipeline::workspace_id.eq(tenant.workspace_id))
                .count()
                .await?;
            let mut pipeline = actions::workspaces::seed_default_pipeline(tenant.workspace_id).await?;

            update!(pipeline {
                name: &form.name,
                position: count as i32
            })
            .await
        })
        .await?;

    inertia::flash(
        "toast",
        format!("{} pipeline added with the default stages.", form.name),
    )?;

    Ok(Redirect::back())
}

pub async fn update(
    tenant: Tenant,
    Params(params): Params<PipelineParams>,
    Valid(form): Valid<PipelineForm>,
) -> laravel::Result<Redirect> {
    tenant.require_manager()?;

    tenant
        .scope(async || {
            let mut pipeline = find(&tenant, params.pipeline).await?;

            update!(pipeline { name: &form.name }).await
        })
        .await?;

    inertia::flash("toast", "Pipeline renamed.")?;

    Ok(Redirect::back())
}

pub async fn destroy(tenant: Tenant, Params(params): Params<PipelineParams>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;

    tenant
        .scope(async || {
            let mut pipeline = find(&tenant, params.pipeline).await?;

            let active = Pipeline::query()
                .filter(Pipeline::workspace_id.eq(tenant.workspace_id) & Pipeline::is_active())
                .count()
                .await?;

            if active == 1 {
                invalid!(pipeline => "A workspace needs at least one pipeline.");
            }

            let open = Deal::query()
                .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::pipeline_id.eq(pipeline.id))
                .filter(Deal::is_open())
                .count()
                .await?;

            if open > 0 {
                invalid!(pipeline => format!("Move or close the {open} open deals in this pipeline first."));
            }

            update!(pipeline {
                archived_at: laravel::now()
            })
            .await
        })
        .await?;

    inertia::flash("toast", "Pipeline archived.")?;

    Ok(Redirect::back())
}

pub mod stages {
    use super::*;

    #[laravel::input]
    #[validate(authenticated)]
    pub struct StageForm {
        #[validate(required, max_length(64))]
        name: String,
        #[validate(required, min_value(0), max_value(100))]
        probability: i16,
        #[validate(min_value(1), max_value(365), label = "days before a deal goes stale")]
        rot_days: Option<i16>,
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct StageOrder {
        #[validate(min_items(1), max_items(64), distinct)]
        stage_ids: Vec<Uuid>,
    }

    pub async fn store(
        tenant: Tenant,
        Params(params): Params<PipelineParams>,
        Valid(form): Valid<StageForm>,
    ) -> laravel::Result<Redirect> {
        tenant.require_manager()?;

        tenant
            .scope(async || {
                let pipeline = find(&tenant, params.pipeline).await?;

                let position = PipelineStage::query()
                    .filter(PipelineStage::workspace_id.eq(tenant.workspace_id))
                    .filter(PipelineStage::pipeline_id.eq(pipeline.id))
                    .count()
                    .await?;

                create!(PipelineStage {
                    workspace_id: tenant.workspace_id,
                    pipeline_id: pipeline.id,
                    name: &form.name,
                    position: position as i32,
                    probability: form.probability,
                    rot_days: form.rot_days,
                })
                .await
            })
            .await?;

        inertia::flash("toast", format!("{} stage added.", form.name))?;

        Ok(Redirect::back())
    }

    pub async fn update(
        tenant: Tenant,
        Params(params): Params<StageParams>,
        Valid(form): Valid<StageForm>,
    ) -> laravel::Result<Redirect> {
        tenant.require_manager()?;

        tenant
            .scope(async || {
                let mut stage = find_stage(&tenant, params.stage).await?;

                update!(stage {
                    name: &form.name,
                    probability: form.probability,
                    rot_days: form.rot_days
                })
                .await
            })
            .await?;

        inertia::flash("toast", "Stage saved.")?;

        Ok(Redirect::back())
    }

    pub async fn destroy(tenant: Tenant, Params(params): Params<StageParams>) -> laravel::Result<Redirect> {
        tenant.require_manager()?;

        tenant
            .scope(async || {
                let mut stage = find_stage(&tenant, params.stage).await?;

                let siblings = PipelineStage::query()
                    .filter(PipelineStage::workspace_id.eq(tenant.workspace_id))
                    .filter(PipelineStage::pipeline_id.eq(stage.pipeline_id) & PipelineStage::is_active())
                    .count()
                    .await?;

                if siblings == 1 {
                    invalid!(stage => "A pipeline needs at least one stage.");
                }

                let deals = Deal::query()
                    .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::pipeline_stage_id.eq(stage.id))
                    .filter(Deal::is_open())
                    .count()
                    .await?;

                if deals > 0 {
                    invalid!(stage => format!("Move the {deals} open deals out of {} first.", stage.name));
                }

                update!(stage {
                    archived_at: laravel::now()
                })
                .await
            })
            .await?;

        inertia::flash("toast", "Stage removed.")?;

        Ok(Redirect::back())
    }

    pub async fn reorder(
        tenant: Tenant,
        Params(params): Params<PipelineParams>,
        Valid(form): Valid<StageOrder>,
    ) -> laravel::Result<Redirect> {
        tenant.require_manager()?;

        tenant
            .scope(async || {
                let pipeline = find(&tenant, params.pipeline).await?;

                let stages = PipelineStage::query()
                    .filter(PipelineStage::workspace_id.eq(tenant.workspace_id))
                    .filter(PipelineStage::pipeline_id.eq(pipeline.id) & PipelineStage::is_active())
                    .get()
                    .await?;

                let mut submitted = form.stage_ids.clone();
                let mut existing: Vec<Uuid> = stages.iter().map(|stage| stage.id).collect();
                submitted.sort();
                existing.sort();

                if submitted != existing {
                    invalid!(stage_ids => "The stage list is out of date. Reload and try again.");
                }

                for mut stage in stages {
                    let position = form.stage_ids.iter().position(|id| *id == stage.id).unwrap_or_default();

                    update!(stage {
                        position: position as i32
                    })
                    .await?;
                }

                Ok(())
            })
            .await?;

        Ok(Redirect::back())
    }

    async fn find_stage(tenant: &Tenant, id: Uuid) -> laravel::Result<PipelineStage> {
        PipelineStage::query()
            .filter(PipelineStage::workspace_id.eq(tenant.workspace_id) & PipelineStage::id.eq(id))
            .filter(PipelineStage::is_active())
            .first_or_fail()
            .await
    }
}

async fn find(tenant: &Tenant, id: Uuid) -> laravel::Result<Pipeline> {
    Pipeline::query()
        .filter(Pipeline::workspace_id.eq(tenant.workspace_id) & Pipeline::id.eq(id) & Pipeline::is_active())
        .first_or_fail()
        .await
}

#[derive(serde::Deserialize)]
pub struct ReasonParams {
    reason: Uuid,
}

#[laravel::input]
#[validate(authenticated)]
pub struct ReasonForm {
    outcome: CloseOutcome,
    #[validate(required, max_length(128))]
    label: String,
}

pub async fn store_reason(tenant: Tenant, Valid(form): Valid<ReasonForm>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    let label = form.label.trim();
    if label.is_empty() {
        invalid!(label => "Enter a reason.");
    }

    let saved = tenant
        .scope(async || {
            if !tenant.lock_actor().await?.role.can_manage_workspace() {
                laravel::abort!(403);
            }
            let workspace_id = tenant.workspace_id;
            let outcome = form.outcome;
            let now = laravel::now();
            laravel::db::query!(
                "WITH new_reason AS (
                INSERT INTO close_reasons (workspace_id, outcome, label, position, created_at, updated_at)
                SELECT {workspace_id}, {outcome}, {label}, COALESCE(max(position) + 1, 0), {now}, {now}
                FROM close_reasons WHERE workspace_id = {workspace_id} AND outcome = {outcome}
                HAVING NOT EXISTS (
                    SELECT 1 FROM close_reasons WHERE workspace_id = {workspace_id}
                        AND outcome = {outcome} AND lower(label) = lower({label})
                )
                ON CONFLICT (workspace_id, outcome, label) DO NOTHING RETURNING id
            ) SELECT EXISTS (SELECT 1 FROM new_reason)"
            )
            .scalar::<bool>()
            .await
        })
        .await?;
    if saved != Some(true) {
        invalid!(label => "That reason is already on the list.");
    }
    Ok(Redirect::back())
}

pub async fn restore_usual_reasons(tenant: Tenant) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            if !tenant.lock_actor().await?.role.can_manage_workspace() {
                laravel::abort!(403);
            }
            let workspace_id = tenant.workspace_id;
            if !CloseReason::query()
                .filter(CloseReason::workspace_id.eq(workspace_id))
                .exists()
                .await?
            {
                actions::workspaces::seed_close_reasons(workspace_id).await?;
            }
            Ok(())
        })
        .await?;
    Ok(Redirect::back())
}

pub async fn destroy_reason(tenant: Tenant, Params(params): Params<ReasonParams>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            if !tenant.lock_actor().await?.role.can_manage_workspace() {
                laravel::abort!(403);
            }
            let reason = CloseReason::query()
                .filter(CloseReason::workspace_id.eq(tenant.workspace_id) & CloseReason::id.eq(params.reason))
                .first_or_fail()
                .await?;
            reason.delete().await?;
            Ok(())
        })
        .await?;
    Ok(Redirect::back())
}
