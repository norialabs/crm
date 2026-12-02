#![allow(dead_code)]

use app::actions;
use app::models::{
    BillingPeriod, Deal, Membership, Organization, Partner, PartnerStatus, PipelineStage, Product, Role, User,
    Workspace,
};
use app::tenancy;
use laravel::model::create;
use laravel::str::Uuid;

pub async fn owner_with_workspace(name: &str) -> laravel::Result<(User, Workspace)> {
    let user = User::factory().create().await?;
    let workspace = actions::workspaces::create(&user, name, "KES").await?;

    Ok((user, workspace))
}

pub async fn member_of(workspace: &Workspace, role: Role) -> laravel::Result<User> {
    let user = User::factory().create().await?;

    tenancy::run(workspace.id, async || {
        create!(Membership {
            workspace_id: workspace.id,
            user_id: user.id,
            role
        })
        .await
    })
    .await?;

    Ok(user)
}

pub fn path(workspace: &Workspace, rest: &str) -> String {
    format!("/w/{}{rest}", workspace.slug)
}

pub async fn stages(workspace: &Workspace) -> laravel::Result<Vec<PipelineStage>> {
    tenancy::run(workspace.id, async || {
        PipelineStage::query()
            .filter(PipelineStage::workspace_id.eq(workspace.id))
            .order_by(PipelineStage::position)
            .order_by(PipelineStage::id)
            .get()
            .await
    })
    .await
}

pub async fn deal(
    workspace: &Workspace,
    owner: &User,
    title: &str,
    value_minor: i64,
    partner_id: Option<Uuid>,
) -> laravel::Result<Deal> {
    let stage = stages(workspace).await?.remove(0);

    tenancy::run(workspace.id, async || {
        let deal = create!(Deal {
            workspace_id: workspace.id,
            pipeline_id: stage.pipeline_id,
            pipeline_stage_id: stage.id,
            title,
            owner_id: owner.id,
            value_minor,
            currency: "KES",
            partner_id,
            stage_entered_at: laravel::now(),
        })
        .await?;

        actions::deals::record_opening(&deal, owner.id).await?;

        Ok(deal)
    })
    .await
}

pub async fn partner(workspace: &Workspace, name: &str, commission_bps: i32) -> laravel::Result<Partner> {
    tenancy::run(workspace.id, async || {
        create!(Partner {
            workspace_id: workspace.id,
            name,
            status: PartnerStatus::Active,
            commission_bps
        })
        .await
    })
    .await
}

pub async fn product(workspace: &Workspace, code: &str, price_minor: i64) -> laravel::Result<Product> {
    tenancy::run(workspace.id, async || {
        create!(Product {
            workspace_id: workspace.id,
            name: format!("Product {code}"),
            code,
            price_minor,
            currency: "KES",
            billing_period: BillingPeriod::Monthly,
        })
        .await
    })
    .await
}

pub async fn organization(workspace: &Workspace, name: &str) -> laravel::Result<Organization> {
    tenancy::run(workspace.id, async || {
        create!(Organization {
            workspace_id: workspace.id,
            name
        })
        .await
    })
    .await
}

pub async fn reload<T>(workspace: &Workspace, work: impl AsyncFnOnce() -> laravel::Result<T>) -> laravel::Result<T> {
    tenancy::run(workspace.id, work).await
}
