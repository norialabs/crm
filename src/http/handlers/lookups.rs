use laravel::prelude::*;
use laravel::str::Uuid;
use serde::Serialize;

use crate::models::{Contact, Membership, Organization, Partner, Pipeline, PipelineStage, Product};
use crate::tenancy::Tenant;

#[derive(Serialize)]
pub struct Choice {
    pub id: Uuid,
    pub label: String,
    pub hint: Option<String>,
    pub parent_id: Option<Uuid>,
}

#[derive(Serialize)]
pub struct ProductChoice {
    pub id: Uuid,
    pub label: String,
    pub code: String,
    pub price_minor: i64,
    pub currency: String,
}

#[derive(Serialize)]
pub struct PipelineChoice {
    pub id: Uuid,
    pub name: String,
    pub stages: Vec<PipelineStage>,
}

#[derive(Serialize)]
pub struct Lookups {
    pub members: Vec<Choice>,
    pub organizations: Vec<Choice>,
    pub contacts: Vec<Choice>,
    pub partners: Vec<Choice>,
    pub products: Vec<ProductChoice>,
    pub pipelines: Vec<PipelineChoice>,
}

pub async fn load(tenant: &Tenant) -> laravel::Result<Lookups> {
    let workspace_id = tenant.workspace_id;

    Ok(Lookups {
        members: members(tenant).await?,
        organizations: Organization::query()
            .filter(Organization::workspace_id.eq(workspace_id) & Organization::is_live())
            .order_by(Organization::name)
            .get()
            .await?
            .into_iter()
            .map(|organization| Choice {
                id: organization.id,
                label: organization.name,
                hint: organization.city,
                parent_id: None,
            })
            .collect(),
        contacts: Contact::query()
            .filter(Contact::workspace_id.eq(workspace_id) & Contact::is_live())
            .order_by(Contact::first_name)
            .get()
            .await?
            .into_iter()
            .map(|contact| Choice {
                id: contact.id,
                label: contact.full_name(),
                hint: contact.job_title.clone(),
                parent_id: contact.organization_id,
            })
            .collect(),
        partners: Partner::query()
            .filter(Partner::workspace_id.eq(workspace_id) & Partner::is_live())
            .order_by(Partner::name)
            .get()
            .await?
            .into_iter()
            .map(|partner| Choice {
                id: partner.id,
                label: partner.name,
                hint: None,
                parent_id: None,
            })
            .collect(),
        products: Product::query()
            .filter(Product::workspace_id.eq(workspace_id) & Product::is_active())
            .order_by(Product::name)
            .get()
            .await?
            .into_iter()
            .map(|product| ProductChoice {
                id: product.id,
                label: product.name,
                code: product.code,
                price_minor: product.price_minor,
                currency: product.currency,
            })
            .collect(),
        pipelines: pipelines(tenant).await?,
    })
}

pub async fn members(tenant: &Tenant) -> laravel::Result<Vec<Choice>> {
    let mut members: Vec<Choice> = Membership::query()
        .with(Membership::user)
        .filter(Membership::workspace_id.eq(tenant.workspace_id) & Membership::is_live())
        .get()
        .await?
        .into_iter()
        .map(|membership| Choice {
            id: membership.user_id,
            label: membership.user.name.clone(),
            hint: Some(membership.user.email.clone()),
            parent_id: None,
        })
        .collect();

    members.sort_by_key(|member| member.label.to_lowercase());

    Ok(members)
}

pub async fn pipelines(tenant: &Tenant) -> laravel::Result<Vec<PipelineChoice>> {
    let pipelines = Pipeline::query()
        .with(Pipeline::stages.query(|stages| {
            stages
                .filter(PipelineStage::is_active())
                .order_by(PipelineStage::position)
                .order_by(PipelineStage::id)
        }))
        .filter(Pipeline::workspace_id.eq(tenant.workspace_id) & Pipeline::is_active())
        .order_by(Pipeline::position)
        .order_by(Pipeline::id)
        .get()
        .await?;

    Ok(pipelines
        .into_iter()
        .map(|pipeline| PipelineChoice {
            id: pipeline.id,
            name: pipeline.name.clone(),
            stages: pipeline.stages.to_vec(),
        })
        .collect())
}
