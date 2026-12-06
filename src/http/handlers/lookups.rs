use laravel::db::sqlx::AssertSqlSafe;
use laravel::db::{self, Builder, Condition, Expr};
use laravel::inertia;
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::validation::invalid;
use serde::Serialize;

use crate::models::{
    CloseReason, Company, Contact, Entity, ExchangeRate, Membership, Partner, Pipeline, PipelineStage, Product,
    Visibility,
};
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
    pub companies: Vec<Choice>,
    pub contacts: Vec<Choice>,
    pub partners: Vec<Choice>,
    pub products: Vec<ProductChoice>,
    pub pipelines: Vec<PipelineChoice>,
    pub close_reasons: Vec<CloseReason>,
    pub currencies: Vec<String>,
}

pub async fn load(tenant: &Tenant) -> laravel::Result<Lookups> {
    let workspace_id = tenant.workspace_id;

    let mut currencies = vec![tenant.currency.clone()];
    currencies.extend(
        ExchangeRate::query()
            .filter(ExchangeRate::workspace_id.eq(workspace_id))
            .order_by(ExchangeRate::currency)
            .pluck(ExchangeRate::currency)
            .await?,
    );

    let mut partners = Vec::new();
    if tenant.partners {
        partners = Partner::query()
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
            .collect();
    }

    Ok(Lookups {
        members: members(tenant).await?,
        companies: Company::query()
            .filter(Company::workspace_id.eq(workspace_id) & Company::is_live())
            .order_by(Company::name)
            .get()
            .await?
            .into_iter()
            .map(|company| Choice {
                id: company.id,
                label: company.name,
                hint: company.city,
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
                parent_id: contact.company_id,
            })
            .collect(),
        partners,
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
        close_reasons: close_reasons(tenant).await?,
        currencies,
    })
}

pub async fn close_reasons(tenant: &Tenant) -> laravel::Result<Vec<CloseReason>> {
    CloseReason::query()
        .filter(CloseReason::workspace_id.eq(tenant.workspace_id))
        .order_by(CloseReason::outcome)
        .order_by(CloseReason::position)
        .order_by(CloseReason::label)
        .get()
        .await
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

pub fn containing(text: &str) -> String {
    let escaped = text.replace('\\', "\\\\").replace('%', "\\%").replace('_', "\\_");
    format!("%{escaped}%")
}

pub fn search_words(text: &str) -> Vec<String> {
    text.split_whitespace().take(8).map(containing).collect()
}

pub fn matching_every_word(text: Option<&str>, columns: &[&str]) -> Vec<Condition> {
    let Some(text) = text else {
        return Vec::new();
    };
    search_words(text)
        .into_iter()
        .map(|pattern| {
            let matches = columns
                .iter()
                .map(|column| Expr::from(db::raw!(AssertSqlSafe(column.to_string()))).like(pattern.clone()));
            db::any(matches)
        })
        .collect()
}

pub async fn ensure_member(tenant: &Tenant, user_id: Option<Uuid>, field: &str) -> laravel::Result<()> {
    let Some(user_id) = user_id else {
        return Ok(());
    };
    let seated = Membership::query()
        .filter(Membership::workspace_id.eq(tenant.workspace_id) & Membership::user_id.eq(user_id))
        .filter(Membership::is_live())
        .exists()
        .await?;
    if !seated {
        invalid!(field.to_owned() => "Pick someone in this workspace.");
    }
    Ok(())
}

pub async fn ensure_owner(tenant: &Tenant, user_id: Option<Uuid>, field: &str) -> laravel::Result<()> {
    ensure_member(tenant, user_id, field).await?;
    let Some(user_id) = user_id.filter(|user_id| *user_id != tenant.user_id) else {
        return Ok(());
    };
    match tenant.view_scope() {
        Visibility::Own => invalid!(field.to_owned() => "In this workspace you can only own records yourself."),
        Visibility::Team => {
            let (workspace_id, me) = (tenant.workspace_id, tenant.user_id);
            let shared = db::query!(
                "SELECT EXISTS (SELECT 1 FROM team_members mine JOIN team_members theirs
                    ON theirs.workspace_id = mine.workspace_id AND theirs.team_id = mine.team_id
                    JOIN teams t ON t.workspace_id = mine.workspace_id AND t.id = mine.team_id AND t.deleted_at IS NULL
                    WHERE mine.workspace_id = {workspace_id} AND mine.user_id = {me} AND theirs.user_id = {user_id})"
            )
            .scalar::<bool>()
            .await?
            .unwrap_or(false);
            if !shared {
                invalid!(field.to_owned() => "Pick yourself or someone on your team.");
            }
            Ok(())
        }
        Visibility::Everyone => Ok(()),
    }
}

pub async fn ensure_company(tenant: &Tenant, id: Option<Uuid>) -> laravel::Result<()> {
    let Some(id) = id else {
        return Ok(());
    };
    let found = Company::query()
        .filter(Company::workspace_id.eq(tenant.workspace_id) & Company::id.eq(id) & Company::is_live())
        .exists()
        .await?;
    if !found {
        invalid!(company_id => "Pick a company in this workspace.");
    }
    Ok(())
}

pub async fn ensure_partner(tenant: &Tenant, id: Option<Uuid>) -> laravel::Result<()> {
    let Some(id) = id else {
        return Ok(());
    };
    if !tenant.partners {
        invalid!(partner_id => "Partners are turned off in this workspace.");
    }
    let found = Partner::query()
        .filter(Partner::workspace_id.eq(tenant.workspace_id) & Partner::id.eq(id) & Partner::is_live())
        .exists()
        .await?;
    if !found {
        invalid!(partner_id => "Pick a partner in this workspace.");
    }
    Ok(())
}

pub fn deleted(entity: Entity, id: Uuid, toast: &str) -> laravel::Result<()> {
    inertia::flash("toast", toast)?;
    inertia::flash("undo", format!("/records/{}/{id}/restoration", entity.as_str()))?;
    Ok(())
}

pub const PAGE_SIZES: [u64; 4] = [10, 25, 50, 100];
pub const DEFAULT_PAGE_SIZE: u64 = 25;

pub fn page_size(per_page: Option<u64>) -> u64 {
    per_page
        .filter(|size| PAGE_SIZES.contains(size))
        .unwrap_or(DEFAULT_PAGE_SIZE)
}

pub struct Sorting {
    pub table: &'static str,
    pub columns: &'static [(&'static str, &'static str)],
    pub fallback: &'static str,
    pub desc: bool,
}

impl Sorting {
    pub fn apply<M>(&self, query: Builder<M>, sort: Option<&str>, dir: Option<&str>) -> Builder<M> {
        let chosen = sort.and_then(|sort| self.columns.iter().find(|(key, _)| *key == sort));
        let ((_, expression), desc) = match chosen {
            Some(column) => (column, dir == Some("desc")),
            None => (
                self.columns
                    .iter()
                    .find(|(key, _)| *key == self.fallback)
                    .expect("the fallback is a column"),
                self.desc,
            ),
        };
        let column = db::raw!(AssertSqlSafe(expression.to_string()));
        let id = db::raw!(AssertSqlSafe(format!("{}.id", self.table)));
        query
            .unordered()
            .order_by(db::raw!(AssertSqlSafe(format!("({expression}) IS NULL"))))
            .order_by(if desc { column.desc() } else { column.asc() })
            .order_by(if desc { id.desc() } else { id.asc() })
    }
}
