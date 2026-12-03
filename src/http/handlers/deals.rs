use laravel::db::Builder;
use laravel::http::Download;
use laravel::inertia::{self, Page, props};
use laravel::model::{create, update};
use laravel::numeric::Decimal;
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::civil::Date;
use laravel::validation::invalid;
use serde::Serialize;

use crate::actions;
use crate::http::handlers::accounts::{ensure_member, ensure_organization, ensure_partner};
use crate::http::handlers::lookups;
use crate::http::handlers::transfer::{self as transfer_handlers, ExportQuery};
use crate::models::{
    Activity, Commission, Contact, Deal, DealProduct, DealStageChange, DealStatus, PipelineStage, Product, TransferKind,
};
use crate::money::Money;
use crate::notifications;
use crate::tenancy::Tenant;
use crate::transfer::{self, Exporter};

#[derive(serde::Deserialize)]
pub struct DealParams {
    deal: Uuid,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, serde::Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum DealView {
    Board,
    List,
}

#[laravel::query]
#[derive(Serialize)]
pub struct DealFilters {
    view: Option<DealView>,
    pipeline: Option<Uuid>,
    owner: Option<Uuid>,
    partner: Option<Uuid>,
    status: Option<DealStatus>,
    #[validate(max_length(128))]
    q: Option<String>,
    #[default = 1]
    #[validate(min_value(1))]
    page: u32,
}

#[laravel::input]
#[validate(authenticated)]
pub struct NewDeal {
    #[validate(required, max_length(256))]
    title: String,
    pipeline_stage_id: Uuid,
    organization_id: Option<Uuid>,
    contact_id: Option<Uuid>,
    partner_id: Option<Uuid>,
    owner_id: Option<Uuid>,
    #[validate(min_value(0))]
    value: Option<Decimal>,
    expected_close_on: Option<Date>,
    #[validate(max_length(10000))]
    description: Option<String>,
    #[serde(default)]
    stay: bool,
}

#[laravel::input]
#[validate(authenticated)]
pub struct DealDetails {
    #[validate(required, max_length(256))]
    title: String,
    organization_id: Option<Uuid>,
    contact_id: Option<Uuid>,
    partner_id: Option<Uuid>,
    owner_id: Uuid,
    #[validate(min_value(0))]
    value: Option<Decimal>,
    expected_close_on: Option<Date>,
    #[validate(max_length(10000))]
    description: Option<String>,
}

fn listing(tenant: &Tenant, filters: &DealFilters) -> Builder<Deal> {
    Deal::query()
        .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::is_live())
        .filter(filters.owner.map(|owner| Deal::owner_id.eq(owner)))
        .filter(filters.partner.map(|partner| Deal::partner_id.eq(partner)))
        .filter(filters.q.as_ref().map(|q| Deal::title.contains(q)))
}

pub async fn export(
    tenant: Tenant,
    Query(filters): Query<DealFilters>,
    Query(export): Query<ExportQuery>,
) -> laravel::Result<Download> {
    let records = tenant
        .scope(async || {
            listing(&tenant, &filters)
                .with((
                    Deal::pipeline,
                    Deal::pipeline_stage,
                    Deal::organization,
                    Deal::contact,
                    Deal::partner,
                    Deal::owner,
                ))
                .filter(filters.status.map(|status| Deal::status.eq(status)))
                .filter(filters.pipeline.map(|id| Deal::pipeline_id.eq(id)))
                .order_by(Deal::updated_at.desc())
                .order_by(Deal::id.desc())
                .limit(transfer::MAX_EXPORT_ROWS)
                .get()
                .await
        })
        .await?;

    transfer_handlers::download(
        &tenant,
        TransferKind::Deals,
        export.format,
        Exporter::new(&tenant).deals(records),
    )
}

pub async fn index(tenant: Tenant, Query(filters): Query<DealFilters>) -> laravel::Result<Page> {
    let view = filters.view.unwrap_or(DealView::Board);

    let page = tenant
        .scope(async || {
            let lookups = lookups::load(&tenant).await?;
            let pipeline_id = filters
                .pipeline
                .filter(|id| lookups.pipelines.iter().any(|pipeline| pipeline.id == *id))
                .or_else(|| lookups.pipelines.first().map(|pipeline| pipeline.id));

            let base = || {
                listing(&tenant, &filters).with((
                    Deal::organization,
                    Deal::owner,
                    Deal::partner,
                    Deal::pipeline_stage,
                    Deal::contact,
                ))
            };

            Ok(match view {
                DealView::Board => {
                    let deals = base()
                        .filter(Deal::status.eq(DealStatus::Open))
                        .filter(pipeline_id.map(|id| Deal::pipeline_id.eq(id)))
                        .order_by(Deal::stage_entered_at)
                        .order_by(Deal::id)
                        .get()
                        .await?;

                    let next_tasks = next_tasks(&tenant, deals.iter().map(|deal| deal.id).collect()).await?;

                    props! { view, pipeline_id, deals, next_tasks, lookups, filters }
                }
                DealView::List => {
                    let deals = base()
                        .filter(filters.status.map(|status| Deal::status.eq(status)))
                        .filter(filters.pipeline.map(|id| Deal::pipeline_id.eq(id)))
                        .order_by(Deal::updated_at.desc())
                        .order_by(Deal::id.desc())
                        .paginate(50)
                        .await?
                        .appends(&filters);

                    props! { view, pipeline_id, deals, lookups, filters }
                }
            })
        })
        .await?;

    Ok(inertia::render("deals/Index", page))
}

pub async fn show(tenant: Tenant, Params(params): Params<DealParams>) -> laravel::Result<Page> {
    let workspace_id = tenant.workspace_id;

    let page = tenant
        .scope(async || {
            let mut deal = find(&tenant, params.deal).await?;
            deal.load((
                Deal::organization,
                Deal::contact,
                Deal::partner,
                Deal::owner,
                Deal::pipeline,
                Deal::pipeline_stage,
            ))
            .await?;

            let lines = DealProduct::query()
                .with(DealProduct::product)
                .filter(DealProduct::workspace_id.eq(workspace_id) & DealProduct::deal_id.eq(deal.id))
                .filter(DealProduct::is_live())
                .order_by(DealProduct::created_at)
                .order_by(DealProduct::id)
                .get()
                .await?;

            let history = DealStageChange::query()
                .with(DealStageChange::changer)
                .filter(DealStageChange::workspace_id.eq(workspace_id) & DealStageChange::deal_id.eq(deal.id))
                .order_by(DealStageChange::changed_at.desc())
                .order_by(DealStageChange::id.desc())
                .get()
                .await?;

            let stage_ids: Vec<Uuid> = history
                .iter()
                .flat_map(|change| [Some(change.to_stage_id), change.from_stage_id])
                .flatten()
                .collect();

            let stage_names: std::collections::HashMap<String, String> = PipelineStage::query()
                .filter(PipelineStage::workspace_id.eq(workspace_id) & PipelineStage::id.is_in(stage_ids))
                .get()
                .await?
                .into_iter()
                .map(|stage| (stage.id.to_string(), stage.name))
                .collect();

            let activities = Activity::query()
                .with((Activity::creator, Activity::assignee))
                .filter(Activity::workspace_id.eq(workspace_id) & Activity::deal_id.eq(deal.id) & Activity::is_live())
                .order_by(Activity::created_at.desc())
                .order_by(Activity::id.desc())
                .get()
                .await?;

            let commissions = Commission::query()
                .with(Commission::partner)
                .filter(Commission::workspace_id.eq(workspace_id) & Commission::deal_id.eq(deal.id))
                .order_by(Commission::created_at.desc())
                .order_by(Commission::id.desc())
                .get()
                .await?;

            let lookups = lookups::load(&tenant).await?;

            Ok(props! { deal, lines, history, stage_names, activities, commissions, lookups })
        })
        .await?;

    Ok(inertia::render("deals/Show", page))
}

pub async fn store(tenant: Tenant, Valid(form): Valid<NewDeal>) -> laravel::Result<Redirect> {
    let value = value(form.value.as_ref(), &tenant)?;

    let deal = tenant
        .scope(async || {
            let stage = find_stage(&tenant, form.pipeline_stage_id).await?;
            let owner_id = form.owner_id.unwrap_or(tenant.user_id);

            ensure_references(
                &tenant,
                owner_id,
                form.organization_id,
                form.contact_id,
                form.partner_id,
            )
            .await?;

            let deal = create!(Deal {
                workspace_id: tenant.workspace_id,
                pipeline_id: stage.pipeline_id,
                pipeline_stage_id: stage.id,
                title: &form.title,
                organization_id: form.organization_id,
                contact_id: form.contact_id,
                partner_id: form.partner_id,
                owner_id,
                value_minor: value.minor,
                currency: &value.currency,
                expected_close_on: form.expected_close_on,
                stage_entered_at: laravel::now(),
                description: form.description.clone(),
            })
            .await?;

            actions::deals::record_opening(&deal, tenant.user_id).await?;

            Ok(deal)
        })
        .await?;

    notifications::settle(notifications::deal_created(tenant.workspace_id, deal.id, tenant.user_id).await);

    inertia::flash("toast", format!("{} added to the pipeline.", deal.title))?;

    if form.stay {
        return Ok(Redirect::back());
    }

    Ok(Redirect::to(tenant.path(&format!("/deals/{}", deal.id))))
}

pub async fn update(
    tenant: Tenant,
    Params(params): Params<DealParams>,
    Valid(form): Valid<DealDetails>,
) -> laravel::Result<Redirect> {
    let value = value(form.value.as_ref(), &tenant)?;

    let reassigned = tenant
        .scope(async || {
            ensure_references(
                &tenant,
                form.owner_id,
                form.organization_id,
                form.contact_id,
                form.partner_id,
            )
            .await?;

            let mut deal = find(&tenant, params.deal).await?;
            let reassigned = deal.owner_id != form.owner_id;

            let has_lines = DealProduct::query()
                .filter(DealProduct::workspace_id.eq(tenant.workspace_id) & DealProduct::deal_id.eq(deal.id))
                .filter(DealProduct::is_live())
                .exists()
                .await?;

            let mut change = deal
                .update()
                .title(&form.title)
                .organization_id(form.organization_id)
                .contact_id(form.contact_id)
                .partner_id(form.partner_id)
                .owner_id(form.owner_id)
                .expected_close_on(form.expected_close_on)
                .description(form.description.clone());

            if !has_lines {
                change = change.value_minor(value.minor);
            }

            change.await?;

            Ok(reassigned)
        })
        .await?;

    if reassigned {
        notifications::settle(notifications::deal_reassigned(tenant.workspace_id, params.deal, tenant.user_id).await);
    }

    inertia::flash("toast", "Deal saved.")?;

    Ok(Redirect::back())
}

pub async fn destroy(tenant: Tenant, Params(params): Params<DealParams>) -> laravel::Result<Redirect> {
    tenant
        .scope(async || {
            let mut deal = find(&tenant, params.deal).await?;

            actions::deals::void_unpaid_commissions(&deal).await?;

            update!(deal {
                deleted_at: laravel::now()
            })
            .await
        })
        .await?;

    inertia::flash("toast", "Deal deleted.")?;

    Ok(Redirect::to(tenant.path("/deals")))
}

pub mod stage {
    use super::*;

    #[laravel::input]
    #[validate(authenticated)]
    pub struct StageMove {
        pipeline_stage_id: Uuid,
    }

    pub async fn update(
        tenant: Tenant,
        Params(params): Params<DealParams>,
        Valid(form): Valid<StageMove>,
    ) -> laravel::Result<Redirect> {
        tenant
            .scope(async || {
                let deal = find(&tenant, params.deal).await?;

                if deal.status != DealStatus::Open {
                    invalid!(pipeline_stage_id => "Reopen the deal before moving it.");
                }

                let stage = find_stage(&tenant, form.pipeline_stage_id).await?;

                actions::deals::move_to_stage(deal, &stage, tenant.user_id).await
            })
            .await?;

        Ok(Redirect::back())
    }
}

pub mod outcome {
    use super::*;

    #[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, serde::Deserialize, Enum)]
    #[serde(rename_all = "snake_case")]
    pub enum Outcome {
        Won,
        Lost,
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct Closing {
        outcome: Outcome,
        #[validate(max_length(256))]
        lost_reason: Option<String>,
    }

    pub async fn store(
        tenant: Tenant,
        Params(params): Params<DealParams>,
        Valid(form): Valid<Closing>,
    ) -> laravel::Result<Redirect> {
        let deal = tenant
            .scope(async || {
                let deal = find(&tenant, params.deal).await?;

                if deal.status != DealStatus::Open {
                    invalid!(outcome => "This deal is already closed.");
                }

                match form.outcome {
                    Outcome::Won => actions::deals::win(deal, tenant.user_id).await,
                    Outcome::Lost => actions::deals::lose(deal, form.lost_reason.clone(), tenant.user_id).await,
                }
            })
            .await?;

        let message = match deal.status {
            DealStatus::Won => {
                notifications::settle(notifications::deal_won(tenant.workspace_id, deal.id, tenant.user_id).await);
                format!("{} won.", deal.title)
            }
            _ => {
                notifications::settle(notifications::deal_lost(tenant.workspace_id, deal.id).await);
                format!("{} marked lost.", deal.title)
            }
        };
        inertia::flash("toast", message)?;

        Ok(Redirect::back())
    }

    pub async fn destroy(tenant: Tenant, Params(params): Params<DealParams>) -> laravel::Result<Redirect> {
        tenant
            .scope(async || {
                let deal = find(&tenant, params.deal).await?;

                if deal.status == DealStatus::Open {
                    return Ok(deal);
                }

                actions::deals::reopen(deal, tenant.user_id).await
            })
            .await?;

        inertia::flash("toast", "Deal reopened.")?;

        Ok(Redirect::back())
    }
}

pub mod products {
    use super::*;

    #[derive(serde::Deserialize)]
    pub struct LineParams {
        deal: Uuid,
        line: Uuid,
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct Line {
        product_id: Uuid,
        #[validate(required, min_value(1), max_value(1000000))]
        quantity: i32,
        #[validate(min_value(0))]
        unit_price: Option<Decimal>,
        #[validate(min_value(0), max_value(100), label = "discount")]
        discount_percent: Option<Decimal>,
    }

    pub async fn store(
        tenant: Tenant,
        Params(params): Params<DealParams>,
        Valid(form): Valid<Line>,
    ) -> laravel::Result<Redirect> {
        let discount_bps = discount(form.discount_percent.as_ref())?;
        let unit_price = form
            .unit_price
            .as_ref()
            .map(|price| value(Some(price), &tenant))
            .transpose()?;

        tenant
            .scope(async || {
                let deal = find(&tenant, params.deal).await?;
                let product = find_product(&tenant, form.product_id).await?;

                create!(DealProduct {
                    workspace_id: tenant.workspace_id,
                    deal_id: deal.id,
                    product_id: product.id,
                    quantity: form.quantity,
                    unit_price_minor: unit_price.as_ref().map_or(product.price_minor, |price| price.minor),
                    currency: &deal.currency,
                    discount_bps,
                })
                .await?;

                actions::deals::sync_value(deal).await
            })
            .await?;

        inertia::flash("toast", "Line added.")?;

        Ok(Redirect::back())
    }

    pub async fn update(
        tenant: Tenant,
        Params(params): Params<LineParams>,
        Valid(form): Valid<Line>,
    ) -> laravel::Result<Redirect> {
        let discount_bps = discount(form.discount_percent.as_ref())?;
        let unit_price = form
            .unit_price
            .as_ref()
            .map(|price| value(Some(price), &tenant))
            .transpose()?;

        tenant
            .scope(async || {
                let deal = find(&tenant, params.deal).await?;
                let mut line = find_line(&tenant, &params).await?;
                let product = find_product(&tenant, form.product_id).await?;

                update!(line {
                    product_id: product.id,
                    quantity: form.quantity,
                    unit_price_minor: unit_price.as_ref().map_or(product.price_minor, |price| price.minor),
                    discount_bps,
                })
                .await?;

                actions::deals::sync_value(deal).await
            })
            .await?;

        inertia::flash("toast", "Line saved.")?;

        Ok(Redirect::back())
    }

    pub async fn destroy(tenant: Tenant, Params(params): Params<LineParams>) -> laravel::Result<Redirect> {
        tenant
            .scope(async || {
                let deal = find(&tenant, params.deal).await?;
                let mut line = find_line(&tenant, &params).await?;

                update!(line {
                    deleted_at: laravel::now()
                })
                .await?;

                actions::deals::sync_value(deal).await
            })
            .await?;

        inertia::flash("toast", "Line removed.")?;

        Ok(Redirect::back())
    }

    async fn find_line(tenant: &Tenant, params: &LineParams) -> laravel::Result<DealProduct> {
        DealProduct::query()
            .filter(DealProduct::workspace_id.eq(tenant.workspace_id))
            .filter(DealProduct::deal_id.eq(params.deal) & DealProduct::id.eq(params.line))
            .filter(DealProduct::is_live())
            .first_or_fail()
            .await
    }

    async fn find_product(tenant: &Tenant, id: Uuid) -> laravel::Result<Product> {
        let product = Product::query()
            .filter(Product::workspace_id.eq(tenant.workspace_id) & Product::id.eq(id))
            .first()
            .await?;

        match product {
            Some(product) => Ok(product),
            None => invalid!(product_id => "Pick a product from the catalogue."),
        }
    }

    fn discount(percent: Option<&Decimal>) -> laravel::Result<i32> {
        match percent.map(crate::money::bps_from_percent) {
            None => Ok(0),
            Some(Some(bps)) => Ok(bps),
            Some(None) => invalid!(discount_percent => "Enter a discount between 0 and 100."),
        }
    }
}

async fn next_tasks(
    tenant: &Tenant,
    deal_ids: Vec<Uuid>,
) -> laravel::Result<std::collections::HashMap<String, Activity>> {
    let tasks = Activity::query()
        .filter(Activity::workspace_id.eq(tenant.workspace_id) & Activity::is_open_task())
        .filter(Activity::deal_id.is_in(deal_ids))
        .order_by(Activity::due_at)
        .order_by(Activity::id)
        .get()
        .await?;

    let mut next = std::collections::HashMap::new();

    for task in tasks {
        if let Some(deal_id) = task.deal_id {
            next.entry(deal_id.to_string()).or_insert(task);
        }
    }

    Ok(next)
}

async fn ensure_references(
    tenant: &Tenant,
    owner_id: Uuid,
    organization_id: Option<Uuid>,
    contact_id: Option<Uuid>,
    partner_id: Option<Uuid>,
) -> laravel::Result<()> {
    ensure_member(tenant, Some(owner_id), "owner_id").await?;
    ensure_organization(tenant, organization_id).await?;
    ensure_partner(tenant, partner_id).await?;

    if let Some(contact_id) = contact_id {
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

async fn find(tenant: &Tenant, id: Uuid) -> laravel::Result<Deal> {
    Deal::query()
        .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::id.eq(id) & Deal::is_live())
        .first_or_fail()
        .await
}

async fn find_stage(tenant: &Tenant, id: Uuid) -> laravel::Result<PipelineStage> {
    let stage = PipelineStage::query()
        .filter(PipelineStage::workspace_id.eq(tenant.workspace_id) & PipelineStage::id.eq(id))
        .filter(PipelineStage::is_active())
        .first()
        .await?;

    match stage {
        Some(stage) => Ok(stage),
        None => invalid!(pipeline_stage_id => "Pick a stage in this workspace."),
    }
}

fn value(amount: Option<&Decimal>, tenant: &Tenant) -> laravel::Result<Money> {
    let Some(amount) = amount else {
        return Ok(Money::new(0, &tenant.currency));
    };

    match Money::from_decimal(amount, &tenant.currency) {
        Some(money) => Ok(money),
        None => invalid!(value => "Enter an amount with at most two decimal places."),
    }
}
