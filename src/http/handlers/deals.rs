use laravel::db::{self, Builder};
use laravel::http::Download;
use laravel::inertia::{self, Page, props};
use laravel::model::{create, update};
use laravel::numeric::Decimal;
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::civil::Date;
use laravel::validation::{Sometimes, invalid};
use serde::Serialize;

use crate::actions;
use crate::http::handlers::lookups::{self, Sorting, ensure_company, ensure_partner};
use crate::http::handlers::records;
use crate::http::handlers::transfer::{self as transfer_handlers, ExportQuery};
use crate::models::{
    Activity, Commission, Contact, Deal, DealProduct, DealStageChange, DealStatus, Entity, PipelineStage, Product,
    Quote, TransferKind,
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
    tag: Option<Uuid>,
    field: Option<Uuid>,
    #[validate(max_length(128))]
    value: Option<String>,
    #[default = 1]
    #[validate(min_value(1))]
    page: u32,
    sort: Option<String>,
    dir: Option<String>,
    per_page: Option<u64>,
}

const DEAL_SORTING: Sorting = Sorting {
    table: "deals",
    columns: &[
        ("title", "lower(deals.title)"),
        (
            "company",
            "(SELECT lower(o.name) FROM companies o WHERE o.workspace_id = deals.workspace_id AND o.id = deals.company_id)",
        ),
        (
            "stage",
            "(SELECT s.position FROM pipeline_stages s WHERE s.workspace_id = deals.workspace_id AND s.id = deals.pipeline_stage_id)",
        ),
        ("status", "deals.status"),
        (
            "owner",
            "(SELECT lower(u.name) FROM users u WHERE u.id = deals.owner_id)",
        ),
        ("close", "deals.expected_close_on"),
        ("value", "deals.base_value_minor"),
        ("updated", "deals.updated_at"),
        ("created", "deals.created_at"),
    ],
    fallback: "updated",
    desc: true,
};

#[laravel::input]
#[validate(authenticated)]
pub struct NewDeal {
    #[validate(required, max_length(256))]
    title: String,
    pipeline_stage_id: Uuid,
    company_id: Option<Uuid>,
    contact_id: Option<Uuid>,
    partner_id: Option<Uuid>,
    owner_id: Option<Uuid>,
    #[validate(min_value(0))]
    value: Option<Decimal>,
    #[transform(uppercase)]
    currency: Option<String>,
    expected_close_on: Option<Date>,
    #[validate(max_length(10000))]
    description: Option<String>,
    #[serde(default)]
    stay: bool,
}

#[laravel::input]
#[validate(anyone)]
pub struct ApiNewDeal {
    #[validate(required, max_length(256))]
    pub title: String,
    pub pipeline_stage_id: Uuid,
    pub company_id: Option<Uuid>,
    pub contact_id: Option<Uuid>,
    pub partner_id: Option<Uuid>,
    pub owner_id: Option<Uuid>,
    #[validate(min_value(0))]
    pub value: Option<Decimal>,
    #[transform(uppercase)]
    pub currency: Option<String>,
    pub expected_close_on: Option<Date>,
    #[validate(max_length(10000))]
    pub description: Option<String>,
    #[serde(default)]
    pub fields: std::collections::HashMap<String, Vec<String>>,
    #[serde(default)]
    pub tags: Option<Vec<String>>,
}

#[laravel::input]
#[validate(anyone)]
pub struct ApiDealDetails {
    #[validate(required, max_length(256))]
    pub title: String,
    pub company_id: Option<Uuid>,
    pub contact_id: Option<Uuid>,
    pub partner_id: Option<Uuid>,
    pub owner_id: Option<Uuid>,
    #[validate(min_value(0))]
    pub value: Option<Decimal>,
    #[transform(uppercase)]
    pub currency: Option<String>,
    pub expected_close_on: Option<Date>,
    #[validate(max_length(10000))]
    pub description: Option<String>,
    #[serde(default)]
    pub fields: std::collections::HashMap<String, Vec<String>>,
    #[serde(default)]
    pub tags: Option<Vec<String>>,
}

#[laravel::input]
#[validate(authenticated)]
pub struct DealDetails {
    #[validate(required, max_length(256))]
    title: String,
    company_id: Option<Uuid>,
    contact_id: Option<Uuid>,
    partner_id: Option<Uuid>,
    owner_id: Uuid,
    #[validate(min_value(0))]
    value: Option<Decimal>,
    #[transform(uppercase)]
    currency: Option<String>,
    expected_close_on: Option<Date>,
    #[validate(max_length(10000))]
    description: Option<String>,
}

fn listing(tenant: &Tenant, filters: &DealFilters) -> Builder<Deal> {
    let query = Deal::query()
        .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::is_live())
        .filter(filters.owner.map(|owner| Deal::owner_id.eq(owner)))
        .filter(filters.partner.filter(|_| tenant.partners).map(|partner| Deal::partner_id.eq(partner)))
        .filter(db::all(lookups::matching_every_word(
            filters.q.as_deref(),
            &[
                "deals.title",
                "(SELECT o.name FROM companies o WHERE o.workspace_id = deals.workspace_id AND o.id = deals.company_id)",
                "(SELECT c.first_name || ' ' || coalesce(c.last_name, '') FROM contacts c WHERE c.workspace_id = deals.workspace_id AND c.id = deals.contact_id)",
            ],
        )))
        .filter(db::all(records::narrowed(
            Entity::Deal,
            tenant.workspace_id,
            filters.tag,
            filters.field,
            filters.value.as_deref(),
        )));
    if tenant.partners {
        query.with(Deal::partner)
    } else {
        query
    }
}

pub fn api_listing(tenant: &Tenant, q: Option<String>) -> Builder<Deal> {
    let filters = DealFilters {
        view: None,
        pipeline: None,
        owner: None,
        partner: None,
        status: None,
        q,
        tag: None,
        field: None,
        value: None,
        page: 1,
        sort: None,
        dir: None,
        per_page: None,
    };
    listing(tenant, &filters)
        .with((
            Deal::pipeline,
            Deal::pipeline_stage,
            Deal::company,
            Deal::contact,
            Deal::owner,
        ))
        .order_by(Deal::updated_at.desc())
        .order_by(Deal::id.desc())
}

pub fn api_hide_partner(tenant: &Tenant, deals: &mut [Deal]) {
    if !tenant.partners {
        for deal in deals {
            deal.partner_id = None;
        }
    }
}

pub async fn api_find(tenant: &Tenant, id: Uuid) -> laravel::Result<Deal> {
    let mut deal = find(tenant, id).await?;
    deal.load((
        Deal::pipeline,
        Deal::pipeline_stage,
        Deal::company,
        Deal::contact,
        Deal::owner,
    ))
    .await?;
    if tenant.partners {
        deal.load(Deal::partner).await?;
    } else {
        deal.partner_id = None;
    }
    Ok(deal)
}

fn hide_partner(tenant: &Tenant, mut deal: Deal) -> Deal {
    if !tenant.partners {
        deal.partner_id = None;
    }
    deal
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
                    Deal::company,
                    Deal::contact,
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
    let records = records.into_iter().map(|deal| hide_partner(&tenant, deal)).collect();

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

            let base =
                || listing(&tenant, &filters).with((Deal::company, Deal::owner, Deal::pipeline_stage, Deal::contact));

            Ok(match view {
                DealView::Board => {
                    let deals = base()
                        .filter(Deal::status.eq(DealStatus::Open))
                        .filter(pipeline_id.map(|id| Deal::pipeline_id.eq(id)))
                        .order_by(Deal::stage_entered_at)
                        .order_by(Deal::id)
                        .get()
                        .await?;
                    let deals: Vec<Deal> = deals.into_iter().map(|deal| hide_partner(&tenant, deal)).collect();
                    let ids: Vec<Uuid> = deals.iter().map(|deal| deal.id).collect();
                    let next_tasks = next_tasks(&tenant, ids.clone()).await?;
                    let extras = records::load_list(&tenant, Entity::Deal, &ids).await?;

                    props! { view, pipeline_id, deals, next_tasks, lookups, filters, extras }
                }
                DealView::List => {
                    let query = base()
                        .filter(filters.status.map(|status| Deal::status.eq(status)))
                        .filter(filters.pipeline.map(|id| Deal::pipeline_id.eq(id)));
                    let deals = DEAL_SORTING
                        .apply(query, filters.sort.as_deref(), filters.dir.as_deref())
                        .paginate(lookups::page_size(filters.per_page))
                        .await?
                        .appends(&filters)
                        .map(|deal| hide_partner(&tenant, deal));
                    let ids: Vec<Uuid> = deals.items().iter().map(|deal| deal.id).collect();
                    let extras = records::load_list(&tenant, Entity::Deal, &ids).await?;

                    props! { view, pipeline_id, deals, lookups, filters, extras }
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
                Deal::company,
                Deal::contact,
                Deal::owner,
                Deal::pipeline,
                Deal::pipeline_stage,
            ))
            .await?;
            if tenant.partners {
                deal.load(Deal::partner).await?;
            } else {
                deal.partner_id = None;
            }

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

            let mut commissions = Vec::new();
            if tenant.partners {
                commissions = Commission::query()
                    .with(Commission::partner)
                    .filter(Commission::workspace_id.eq(workspace_id) & Commission::deal_id.eq(deal.id))
                    .order_by(Commission::created_at.desc())
                    .order_by(Commission::id.desc())
                    .get()
                    .await?;
            }

            let lookups = lookups::load(&tenant).await?;
            let extras = records::load(&tenant, Entity::Deal, deal.id).await?;
            let quotes = Quote::query()
                .filter(Quote::workspace_id.eq(workspace_id) & Quote::deal_id.eq(deal.id) & Quote::is_live())
                .order_by(Quote::number.desc())
                .get()
                .await?;

            Ok(props! { deal, extras, quotes, lines, history, stage_names, activities, commissions, lookups })
        })
        .await?;

    Ok(inertia::render("deals/Show", page))
}

pub async fn store(tenant: Tenant, Valid(form): Valid<NewDeal>) -> laravel::Result<Redirect> {
    let deal = create(&tenant, &form).await?;

    notifications::settle(notifications::deal_created(tenant.workspace_id, deal.id, tenant.user_id).await);

    inertia::flash("toast", format!("{} added to the pipeline.", deal.title))?;

    if form.stay {
        return Ok(Redirect::back());
    }

    Ok(Redirect::to(tenant.path(&format!("/deals/{}", deal.id))))
}

pub(super) async fn create(tenant: &Tenant, form: &NewDeal) -> laravel::Result<Deal> {
    tenant
        .scope(async || {
            let currency =
                super::exchange_rates::priceable(tenant, form.currency.as_deref().unwrap_or(&tenant.currency)).await?;
            let value = value(form.value.as_ref(), currency)?;
            let stage = find_stage(tenant, form.pipeline_stage_id).await?;
            let owner_id = form.owner_id.unwrap_or(tenant.user_id);

            ensure_references(tenant, owner_id, form.company_id, form.contact_id, form.partner_id).await?;

            let deal = create!(Deal {
                workspace_id: tenant.workspace_id,
                pipeline_id: stage.pipeline_id,
                pipeline_stage_id: stage.id,
                title: &form.title,
                company_id: form.company_id,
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
        .await
}

pub async fn api_create(tenant: &Tenant, form: ApiNewDeal) -> laravel::Result<Deal> {
    create(
        tenant,
        &NewDeal {
            title: form.title,
            pipeline_stage_id: form.pipeline_stage_id,
            company_id: form.company_id,
            contact_id: form.contact_id,
            partner_id: form.partner_id,
            owner_id: form.owner_id,
            value: form.value,
            currency: form.currency,
            expected_close_on: form.expected_close_on,
            description: form.description,
            stay: true,
        },
    )
    .await
}

pub async fn api_edit(tenant: &Tenant, id: Uuid, form: ApiDealDetails) -> laravel::Result<Deal> {
    let owner_id = form.owner_id.unwrap_or(tenant.user_id);
    let partner_id = form.partner_id.filter(|_| tenant.partners);
    let reassigned = tenant
        .scope(async || {
            ensure_references(tenant, owner_id, form.company_id, form.contact_id, partner_id).await?;

            let mut deal = find(tenant, id).await?;
            let reassigned = deal.owner_id != owner_id;
            let currency = super::exchange_rates::priceable(
                tenant,
                form.currency.as_deref().unwrap_or(&deal.currency),
            )
            .await?;
            let changing_currency = currency != deal.currency;
            let has_lines = DealProduct::query()
                .filter(DealProduct::workspace_id.eq(tenant.workspace_id) & DealProduct::deal_id.eq(deal.id))
                .filter(DealProduct::is_live())
                .exists()
                .await?;
            if has_lines && changing_currency {
                invalid!(currency => "This deal's value comes from its products. Remove them to price it in another currency.");
            }
            let value = value(form.value.as_ref(), currency)?;
            let partner_id = if tenant.partners { form.partner_id } else { deal.partner_id };
            let mut change = deal
                .update()
                .title(&form.title)
                .company_id(form.company_id)
                .contact_id(form.contact_id)
                .partner_id(partner_id)
                .owner_id(owner_id)
                .expected_close_on(form.expected_close_on)
                .description(form.description.clone());
            if !has_lines {
                change = change.value_minor(value.minor).currency(value.currency);
            }
            change.await?;
            Ok(reassigned)
        })
        .await?;
    if reassigned {
        notifications::settle(notifications::deal_reassigned(tenant.workspace_id, id, tenant.user_id).await);
    }
    tenant.scope(async || api_find(tenant, id).await).await
}

pub async fn api_delete(tenant: &Tenant, id: Uuid) -> laravel::Result<()> {
    tenant
        .scope(async || {
            let mut deal = find(tenant, id).await?;
            actions::deals::void_unpaid_commissions(&deal, laravel::now().timestamp()).await?;
            update!(deal {
                deleted_at: laravel::now()
            })
            .await
        })
        .await
}

pub async fn api_move_stage(tenant: &Tenant, id: Uuid, stage_id: Uuid) -> laravel::Result<Deal> {
    let deal = tenant
        .scope(async || {
            let deal = find(tenant, id).await?;
            if deal.status != DealStatus::Open {
                invalid!(pipeline_stage_id => "Reopen the deal before moving it.");
            }
            let stage = find_stage(tenant, stage_id).await?;
            actions::deals::move_to_stage(deal, &stage, tenant.user_id).await
        })
        .await?;
    tenant.scope(async || api_find(tenant, deal.id).await).await
}

pub async fn api_set_outcome(
    tenant: &Tenant,
    id: Uuid,
    outcome: &str,
    lost_reason: Option<String>,
    won_reason: Option<String>,
) -> laravel::Result<Deal> {
    let deal = tenant
        .scope(async || {
            let deal = Deal::query()
                .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::id.eq(id) & Deal::is_live())
                .lock_for_update()
                .first_or_fail()
                .await?;
            match outcome {
                "open" => actions::deals::reopen(deal, tenant.user_id).await,
                "won" | "lost" if deal.status != DealStatus::Open => {
                    invalid!(outcome => "This deal is already closed.");
                }
                "won" => actions::deals::win(deal, won_reason, tenant.user_id).await,
                "lost" => actions::deals::lose(deal, lost_reason, tenant.user_id).await,
                _ => invalid!(outcome => "Choose won, lost, or open."),
            }
        })
        .await?;
    match deal.status {
        DealStatus::Won => {
            notifications::settle(notifications::deal_won(tenant.workspace_id, deal.id, tenant.user_id).await)
        }
        DealStatus::Lost => notifications::settle(notifications::deal_lost(tenant.workspace_id, deal.id).await),
        DealStatus::Open => {}
    }
    tenant.scope(async || api_find(tenant, deal.id).await).await
}

impl NewDeal {
    pub(super) fn for_record(
        title: String,
        stage_id: Uuid,
        company_id: Option<Uuid>,
        contact_id: Option<Uuid>,
    ) -> Self {
        Self {
            title,
            pipeline_stage_id: stage_id,
            company_id,
            contact_id,
            partner_id: None,
            owner_id: None,
            value: None,
            currency: None,
            expected_close_on: None,
            description: None,
            stay: true,
        }
    }
}

pub async fn update(
    tenant: Tenant,
    Params(params): Params<DealParams>,
    Valid(form): Valid<DealDetails>,
) -> laravel::Result<Redirect> {
    let reassigned = tenant
        .scope(async || {
            let partner_id = form.partner_id.filter(|_| tenant.partners);
            ensure_references(&tenant, form.owner_id, form.company_id, form.contact_id, partner_id).await?;

            let mut deal = find(&tenant, params.deal).await?;
            let reassigned = deal.owner_id != form.owner_id;
            let currency =
                super::exchange_rates::priceable(&tenant, form.currency.as_deref().unwrap_or(&deal.currency)).await?;
            let changing_currency = currency != deal.currency;

            let has_lines = DealProduct::query()
                .filter(DealProduct::workspace_id.eq(tenant.workspace_id) & DealProduct::deal_id.eq(deal.id))
                .filter(DealProduct::is_live())
                .exists()
                .await?;

            if has_lines && changing_currency {
                invalid!(currency => "This deal's value comes from its products. Remove them to price it in another currency.");
            }
            let value = value(form.value.as_ref(), currency)?;
            let partner_id = if tenant.partners { form.partner_id } else { deal.partner_id };
            let mut change = deal
                .update()
                .title(&form.title)
                .company_id(form.company_id)
                .contact_id(form.contact_id)
                .partner_id(partner_id)
                .owner_id(form.owner_id)
                .expected_close_on(form.expected_close_on)
                .description(form.description.clone());

            if !has_lines {
                change = change.value_minor(value.minor).currency(value.currency);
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

            let now = laravel::now().timestamp();
            actions::deals::void_unpaid_commissions(&deal, now).await?;

            update!(deal { deleted_at: now }).await
        })
        .await?;

    lookups::deleted(Entity::Deal, params.deal, "Deal deleted.")?;

    Ok(Redirect::to(tenant.path("/deals")))
}

#[laravel::input]
#[validate(authenticated)]
pub struct DealField {
    #[validate(min_value(0))]
    value: Sometimes<Option<Decimal>>,
    expected_close_on: Sometimes<Option<Date>>,
}

pub async fn patch(
    tenant: Tenant,
    Params(params): Params<DealParams>,
    Valid(form): Valid<DealField>,
) -> laravel::Result<Redirect> {
    tenant
        .scope(async || {
            let mut deal = find(&tenant, params.deal).await?;
            let close_on = form.expected_close_on.present();
            let value = match form.value.present() {
                None => None,
                Some(raw) => {
                    let has_lines = DealProduct::query()
                        .filter(DealProduct::workspace_id.eq(tenant.workspace_id) & DealProduct::deal_id.eq(deal.id))
                        .filter(DealProduct::is_live())
                        .exists()
                        .await?;
                    if has_lines {
                        invalid!(value => "This deal's value comes from its products.");
                    }
                    Some(value(raw.as_ref(), &deal.currency)?)
                }
            };
            if close_on.is_none() && value.is_none() {
                return Ok(());
            }
            let mut change = deal.update();
            if let Some(close_on) = close_on {
                change = change.expected_close_on(close_on);
            }
            if let Some(value) = value {
                change = change.value_minor(value.minor);
            }
            change.await
        })
        .await?;

    inertia::flash("toast", "Deal saved.")?;

    Ok(Redirect::back())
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

    use crate::models::CloseOutcome;

    #[laravel::input]
    #[validate(authenticated)]
    pub struct Closing {
        outcome: CloseOutcome,
        #[validate(max_length(256))]
        lost_reason: Option<String>,
        #[validate(max_length(256))]
        won_reason: Option<String>,
    }

    pub async fn store(
        tenant: Tenant,
        Params(params): Params<DealParams>,
        Valid(form): Valid<Closing>,
    ) -> laravel::Result<Redirect> {
        let deal = tenant
            .scope(async || {
                let deal = Deal::query()
                    .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::id.eq(params.deal) & Deal::is_live())
                    .lock_for_update()
                    .first_or_fail()
                    .await?;

                if deal.status != DealStatus::Open {
                    invalid!(outcome => "This deal is already closed.");
                }

                match form.outcome {
                    CloseOutcome::Won => actions::deals::win(deal, form.won_reason, tenant.user_id).await,
                    CloseOutcome::Lost => actions::deals::lose(deal, form.lost_reason, tenant.user_id).await,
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
                let deal = Deal::query()
                    .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::id.eq(params.deal) & Deal::is_live())
                    .lock_for_update()
                    .first_or_fail()
                    .await?;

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
        pub product_id: Uuid,
        #[validate(required, min_value(1), max_value(1000000))]
        pub quantity: i32,
        #[validate(min_value(0))]
        pub unit_price: Option<Decimal>,
        #[validate(min_value(0), max_value(100), label = "discount")]
        pub discount_percent: Option<Decimal>,
    }

    #[laravel::input]
    #[validate(anyone)]
    pub struct ApiLine {
        product_id: Uuid,
        #[validate(required, min_value(1), max_value(1000000))]
        quantity: i32,
        #[validate(min_value(0))]
        unit_price: Option<Decimal>,
        #[validate(min_value(0), max_value(100), label = "discount")]
        discount_percent: Option<Decimal>,
    }

    impl From<ApiLine> for Line {
        fn from(input: ApiLine) -> Self {
            Self {
                product_id: input.product_id,
                quantity: input.quantity,
                unit_price: input.unit_price,
                discount_percent: input.discount_percent,
            }
        }
    }

    pub async fn api_lines(tenant: &Tenant, deal_id: Uuid) -> laravel::Result<Vec<DealProduct>> {
        tenant
            .scope(async || {
                let deal = find(tenant, deal_id).await?;
                DealProduct::query()
                    .filter(DealProduct::workspace_id.eq(tenant.workspace_id) & DealProduct::deal_id.eq(deal.id))
                    .filter(DealProduct::is_live())
                    .order_by(DealProduct::created_at)
                    .order_by(DealProduct::id)
                    .get()
                    .await
            })
            .await
    }

    pub async fn api_add_line(tenant: &Tenant, deal_id: Uuid, form: Line) -> laravel::Result<DealProduct> {
        let discount_bps = discount(form.discount_percent.as_ref())?;
        tenant
            .scope(async || {
                let deal = find(tenant, deal_id).await?;
                let product = find_product(tenant, form.product_id).await?;
                let unit_price_minor = line_price(form.unit_price.as_ref(), &product, &deal.currency)?;
                let line = create!(DealProduct {
                    workspace_id: tenant.workspace_id,
                    deal_id: deal.id,
                    product_id: product.id,
                    quantity: form.quantity,
                    unit_price_minor,
                    currency: &deal.currency,
                    discount_bps,
                })
                .await?;
                actions::deals::sync_value(deal).await?;
                Ok(line)
            })
            .await
    }

    pub async fn api_update_line(
        tenant: &Tenant,
        deal_id: Uuid,
        line_id: Uuid,
        form: Line,
    ) -> laravel::Result<DealProduct> {
        let discount_bps = discount(form.discount_percent.as_ref())?;
        tenant
            .scope(async || {
                let deal = find(tenant, deal_id).await?;
                let params = LineParams {
                    deal: deal_id,
                    line: line_id,
                };
                let mut line = find_line(tenant, &params).await?;
                let product = find_product(tenant, form.product_id).await?;
                let unit_price_minor = line_price(form.unit_price.as_ref(), &product, &deal.currency)?;
                update!(line {
                    product_id: product.id,
                    quantity: form.quantity,
                    unit_price_minor,
                    discount_bps,
                })
                .await?;
                actions::deals::sync_value(deal).await?;
                Ok(line)
            })
            .await
    }

    pub async fn api_remove_line(tenant: &Tenant, deal_id: Uuid, line_id: Uuid) -> laravel::Result<()> {
        tenant
            .scope(async || {
                let deal = find(tenant, deal_id).await?;
                let params = LineParams {
                    deal: deal_id,
                    line: line_id,
                };
                let mut line = find_line(tenant, &params).await?;
                update!(line {
                    deleted_at: laravel::now()
                })
                .await?;
                actions::deals::sync_value(deal).await?;
                Ok(())
            })
            .await
    }

    pub async fn store(
        tenant: Tenant,
        Params(params): Params<DealParams>,
        Valid(form): Valid<Line>,
    ) -> laravel::Result<Redirect> {
        let discount_bps = discount(form.discount_percent.as_ref())?;
        tenant
            .scope(async || {
                let deal = find(&tenant, params.deal).await?;
                let product = find_product(&tenant, form.product_id).await?;
                let unit_price_minor = line_price(form.unit_price.as_ref(), &product, &deal.currency)?;

                create!(DealProduct {
                    workspace_id: tenant.workspace_id,
                    deal_id: deal.id,
                    product_id: product.id,
                    quantity: form.quantity,
                    unit_price_minor,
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
        tenant
            .scope(async || {
                let deal = find(&tenant, params.deal).await?;
                let mut line = find_line(&tenant, &params).await?;
                let product = find_product(&tenant, form.product_id).await?;
                let unit_price_minor = line_price(form.unit_price.as_ref(), &product, &deal.currency)?;

                update!(line {
                    product_id: product.id,
                    quantity: form.quantity,
                    unit_price_minor,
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
            None => invalid!(product_id => "Pick a product from the catalog."),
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
    company_id: Option<Uuid>,
    contact_id: Option<Uuid>,
    partner_id: Option<Uuid>,
) -> laravel::Result<()> {
    lookups::ensure_owner(tenant, Some(owner_id), "owner_id").await?;
    ensure_company(tenant, company_id).await?;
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

fn line_price(amount: Option<&Decimal>, product: &Product, currency: &str) -> laravel::Result<i64> {
    if let Some(amount) = amount {
        if let Some(parsed) = Money::from_decimal(amount, currency) {
            return Ok(parsed.minor);
        }
        invalid!(unit_price => format!(
            "Enter a price with at most {} decimal places.",
            crate::money::exponent(currency)
        ));
    }
    if product.currency != currency {
        invalid!(unit_price => format!("{} is priced in {}. Enter its price in {currency}.", product.name, product.currency));
    }
    Ok(product.price_minor)
}

fn value(amount: Option<&Decimal>, currency: &str) -> laravel::Result<Money> {
    let Some(amount) = amount else {
        return Ok(Money::new(0, currency));
    };

    match Money::from_decimal(amount, currency) {
        Some(money) => Ok(money),
        None => invalid!(value => "Enter an amount with at most two decimal places."),
    }
}
