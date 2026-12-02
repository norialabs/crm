use laravel::inertia::{self, Page, props};
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::validation::invalid;
use serde::Serialize;

use crate::actions;
use crate::models::{Deal, Pipeline, PipelineStage};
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

pub async fn index(tenant: Tenant) -> laravel::Result<Page> {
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

    Ok(inertia::render("settings/Pipelines", props! { pipelines }))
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
