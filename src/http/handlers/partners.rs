use laravel::db::{self, Builder};
use laravel::http::Download;
use laravel::inertia::{self, Page, props};
use laravel::model::{create, update};
use laravel::numeric::Decimal;
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::civil::Date;
use laravel::validation::invalid;
use serde::Serialize;

use crate::http::handlers::accounts::ensure_member;
use crate::http::handlers::lookups;
use crate::http::handlers::transfer::{self as transfer_handlers, ExportQuery};
use crate::models::{
    Activity, Commission, CommissionStatus, Contact, Deal, DealStatus, Partner, PartnerProduct, PartnerStatus, Product,
    TransferKind,
};
use crate::money::bps_from_percent;
use crate::notifications;
use crate::tenancy::Tenant;
use crate::transfer::{self, Exporter};

#[derive(serde::Deserialize)]
pub struct PartnerParams {
    partner: Uuid,
}

#[laravel::query]
#[derive(Serialize)]
pub struct PartnerFilters {
    #[validate(max_length(128))]
    q: Option<String>,
    status: Option<PartnerStatus>,
}

#[laravel::input]
#[validate(authenticated)]
pub struct PartnerForm {
    #[validate(required, max_length(256))]
    name: String,
    status: PartnerStatus,
    #[validate(required, min_value(0), max_value(100), label = "commission")]
    commission_percent: Decimal,
    #[validate(url, max_length(256))]
    website: Option<String>,
    #[transform(lowercase)]
    #[validate(email, max_length(256))]
    email: Option<String>,
    #[validate(max_length(16), regex(r"\A\+?[0-9 ]{6,16}\z"))]
    phone: Option<String>,
    #[validate(max_length(128))]
    city: Option<String>,
    #[transform(uppercase)]
    #[validate(regex(r"\A[A-Z]{2}\z"))]
    country: Option<String>,
    owner_id: Option<Uuid>,
    joined_on: Option<Date>,
    #[validate(max_length(10000))]
    notes: Option<String>,
}

#[derive(Serialize, Default)]
struct PartnerFigures {
    open_deals: u64,
    open_value_minor: i64,
    won_deals: u64,
    won_value_minor: i64,
    unpaid_commission_minor: i64,
    paid_commission_minor: i64,
}

#[derive(Serialize)]
struct PartnerRow {
    #[serde(flatten)]
    partner: Partner,
    figures: PartnerFigures,
}

pub fn listing(tenant: &Tenant, filters: &PartnerFilters) -> Builder<Partner> {
    Partner::query()
        .filter(Partner::workspace_id.eq(tenant.workspace_id) & Partner::is_live())
        .filter(
            filters
                .q
                .as_ref()
                .map(|q| Partner::name.contains(q) | Partner::city.contains(q)),
        )
        .filter(filters.status.map(|status| Partner::status.eq(status)))
        .order_by(Partner::name)
        .order_by(Partner::id)
}

pub async fn export(
    tenant: Tenant,
    Query(filters): Query<PartnerFilters>,
    Query(export): Query<ExportQuery>,
) -> laravel::Result<Download> {
    let records = tenant
        .scope(async || {
            listing(&tenant, &filters)
                .with(Partner::owner)
                .limit(transfer::MAX_EXPORT_ROWS)
                .get()
                .await
        })
        .await?;

    transfer_handlers::download(
        &tenant,
        TransferKind::Partners,
        export.format,
        Exporter::new(&tenant).partners(records),
    )
}

pub async fn index(tenant: Tenant, Query(filters): Query<PartnerFilters>) -> laravel::Result<Page> {
    let (partners, members) = tenant
        .scope(async || {
            let partners = listing(&tenant, &filters).with(Partner::owner).get().await?;

            let mut rows = Vec::with_capacity(partners.len());

            for partner in partners {
                let figures = figures(&tenant, partner.id).await?;
                rows.push(PartnerRow { partner, figures });
            }

            Ok((rows, lookups::members(&tenant).await?))
        })
        .await?;

    Ok(inertia::render("partners/Index", props! { partners, members, filters }))
}

pub async fn show(tenant: Tenant, Params(params): Params<PartnerParams>) -> laravel::Result<Page> {
    let workspace_id = tenant.workspace_id;

    let page = tenant
        .scope(async || {
            let mut partner = find(&tenant, params.partner).await?;
            partner.load(Partner::owner).await?;

            let authorised = PartnerProduct::query()
                .with(PartnerProduct::product)
                .filter(PartnerProduct::workspace_id.eq(workspace_id) & PartnerProduct::partner_id.eq(partner.id))
                .filter(PartnerProduct::is_live())
                .order_by(PartnerProduct::created_at)
                .order_by(PartnerProduct::id)
                .get()
                .await?;

            let deals = Deal::query()
                .with((Deal::pipeline_stage, Deal::owner, Deal::organization))
                .filter(Deal::workspace_id.eq(workspace_id) & Deal::partner_id.eq(partner.id) & Deal::is_live())
                .order_by(Deal::created_at.desc())
                .order_by(Deal::id.desc())
                .get()
                .await?;

            let commissions = Commission::query()
                .with(Commission::deal)
                .filter(Commission::workspace_id.eq(workspace_id) & Commission::partner_id.eq(partner.id))
                .order_by(Commission::created_at.desc())
                .order_by(Commission::id.desc())
                .get()
                .await?;

            let contacts = Contact::query()
                .filter(Contact::workspace_id.eq(workspace_id) & Contact::partner_id.eq(partner.id))
                .filter(Contact::is_live())
                .order_by(Contact::first_name)
                .order_by(Contact::id)
                .get()
                .await?;

            let activities = Activity::query()
                .with((Activity::creator, Activity::assignee, Activity::deal))
                .filter(Activity::workspace_id.eq(workspace_id) & Activity::is_live())
                .filter(Activity::partner_id.eq(partner.id))
                .order_by(Activity::created_at.desc())
                .order_by(Activity::id.desc())
                .limit(100)
                .get()
                .await?;

            let figures = figures(&tenant, partner.id).await?;
            let lookups = lookups::load(&tenant).await?;

            Ok(props! { partner, figures, authorised, deals, commissions, contacts, activities, lookups })
        })
        .await?;

    Ok(inertia::render("partners/Show", page))
}

pub async fn store(tenant: Tenant, Valid(form): Valid<PartnerForm>) -> laravel::Result<Redirect> {
    let commission_bps = commission_bps(&form.commission_percent)?;

    let partner = tenant
        .scope(async || {
            ensure_member(&tenant, form.owner_id, "owner_id").await?;

            create!(Partner {
                workspace_id: tenant.workspace_id,
                name: &form.name,
                status: form.status,
                commission_bps,
                website: form.website.clone(),
                email: form.email.clone(),
                phone: form.phone.clone(),
                city: form.city.clone(),
                country: form.country.clone(),
                owner_id: form.owner_id,
                joined_on: form.joined_on,
                notes: form.notes.clone(),
            })
            .await
        })
        .await?;

    inertia::flash("toast", format!("{} added as a partner.", partner.name))?;

    Ok(Redirect::to(tenant.path(&format!("/partners/{}", partner.id))))
}

pub async fn update(
    tenant: Tenant,
    Params(params): Params<PartnerParams>,
    Valid(form): Valid<PartnerForm>,
) -> laravel::Result<Redirect> {
    let commission_bps = commission_bps(&form.commission_percent)?;

    tenant
        .scope(async || {
            ensure_member(&tenant, form.owner_id, "owner_id").await?;

            let mut partner = find(&tenant, params.partner).await?;

            update!(partner {
                name: &form.name,
                status: form.status,
                commission_bps,
                website: form.website.clone(),
                email: form.email.clone(),
                phone: form.phone.clone(),
                city: form.city.clone(),
                country: form.country.clone(),
                owner_id: form.owner_id,
                joined_on: form.joined_on,
                notes: form.notes.clone(),
            })
            .await
        })
        .await?;

    inertia::flash("toast", "Partner saved.")?;

    Ok(Redirect::back())
}

pub async fn destroy(tenant: Tenant, Params(params): Params<PartnerParams>) -> laravel::Result<Redirect> {
    tenant
        .scope(async || {
            let mut partner = find(&tenant, params.partner).await?;

            let open = Deal::query()
                .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::partner_id.eq(partner.id))
                .filter(Deal::is_open())
                .count()
                .await?;

            let unpaid = Commission::query()
                .filter(Commission::workspace_id.eq(tenant.workspace_id) & Commission::partner_id.eq(partner.id))
                .filter(Commission::is_unpaid())
                .count()
                .await?;

            if open > 0 || unpaid > 0 {
                invalid!(partner => "This partner still has open deals or unpaid commission. Set them to Ended instead.");
            }

            update!(partner { deleted_at: laravel::now() }).await
        })
        .await?;

    inertia::flash("toast", "Partner deleted.")?;

    Ok(Redirect::to(tenant.path("/partners")))
}

pub mod products {
    use super::*;

    #[derive(serde::Deserialize)]
    pub struct AuthorisationParams {
        partner: Uuid,
        authorisation: Uuid,
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct Authorisation {
        product_id: Uuid,
        #[validate(min_value(0), max_value(100), label = "commission")]
        commission_percent: Option<Decimal>,
    }

    pub async fn store(
        tenant: Tenant,
        Params(params): Params<PartnerParams>,
        Valid(form): Valid<Authorisation>,
    ) -> laravel::Result<Redirect> {
        let override_bps = form.commission_percent.as_ref().map(commission_bps).transpose()?;

        let created = tenant
            .scope(async || {
                let partner = find(&tenant, params.partner).await?;

                let product_exists = Product::query()
                    .filter(Product::workspace_id.eq(tenant.workspace_id) & Product::id.eq(form.product_id))
                    .filter(Product::is_active())
                    .exists()
                    .await?;

                if !product_exists {
                    invalid!(product_id => "Pick a product from the catalogue.");
                }

                create!(PartnerProduct {
                    workspace_id: tenant.workspace_id,
                    partner_id: partner.id,
                    product_id: form.product_id,
                    commission_bps: override_bps,
                })
                .await
            })
            .await;

        if let Err(error) = &created
            && db::is_unique_violation(error)
        {
            invalid!(product_id => "This partner already resells that product.");
        }

        created?;

        inertia::flash("toast", "Product authorised for this partner.")?;

        Ok(Redirect::back())
    }

    pub async fn update(
        tenant: Tenant,
        Params(params): Params<AuthorisationParams>,
        Valid(form): Valid<Authorisation>,
    ) -> laravel::Result<Redirect> {
        let override_bps = form.commission_percent.as_ref().map(commission_bps).transpose()?;

        tenant
            .scope(async || {
                let mut authorisation = find_authorisation(&tenant, &params).await?;

                update!(authorisation {
                    commission_bps: override_bps
                })
                .await
            })
            .await?;

        inertia::flash("toast", "Commission override saved.")?;

        Ok(Redirect::back())
    }

    pub async fn destroy(tenant: Tenant, Params(params): Params<AuthorisationParams>) -> laravel::Result<Redirect> {
        tenant
            .scope(async || {
                let mut authorisation = find_authorisation(&tenant, &params).await?;

                update!(authorisation {
                    deleted_at: laravel::now()
                })
                .await
            })
            .await?;

        inertia::flash("toast", "Product removed from this partner.")?;

        Ok(Redirect::back())
    }

    async fn find_authorisation(tenant: &Tenant, params: &AuthorisationParams) -> laravel::Result<PartnerProduct> {
        PartnerProduct::query()
            .filter(PartnerProduct::workspace_id.eq(tenant.workspace_id))
            .filter(PartnerProduct::partner_id.eq(params.partner) & PartnerProduct::id.eq(params.authorisation))
            .filter(PartnerProduct::is_live())
            .first_or_fail()
            .await
    }
}

pub mod commissions {
    use super::*;

    #[derive(serde::Deserialize)]
    pub struct CommissionParams {
        commission: Uuid,
    }

    #[laravel::query]
    #[derive(Serialize)]
    pub struct CommissionFilters {
        status: Option<CommissionStatus>,
        partner: Option<Uuid>,
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct Transition {
        status: CommissionStatus,
        #[validate(max_length(128))]
        reference: Option<String>,
    }

    #[derive(Serialize)]
    struct Totals {
        accrued_minor: i64,
        approved_minor: i64,
        paid_minor: i64,
    }

    pub async fn export(
        tenant: Tenant,
        Query(filters): Query<CommissionFilters>,
        Query(export): Query<ExportQuery>,
    ) -> laravel::Result<Download> {
        let records = tenant
            .scope(async || {
                Commission::query()
                    .with((Commission::partner, Commission::deal))
                    .filter(Commission::workspace_id.eq(tenant.workspace_id))
                    .filter(filters.partner.map(|partner| Commission::partner_id.eq(partner)))
                    .filter(filters.status.map(|status| Commission::status.eq(status)))
                    .order_by(Commission::created_at.desc())
                    .order_by(Commission::id.desc())
                    .limit(transfer::MAX_EXPORT_ROWS)
                    .get()
                    .await
            })
            .await?;

        transfer_handlers::download(
            &tenant,
            TransferKind::Commissions,
            export.format,
            Exporter::new(&tenant).commissions(records),
        )
    }

    pub async fn index(tenant: Tenant, Query(filters): Query<CommissionFilters>) -> laravel::Result<Page> {
        let (commissions, totals, partners) = tenant
            .scope(async || {
                let scoped = || {
                    Commission::query()
                        .filter(Commission::workspace_id.eq(tenant.workspace_id))
                        .filter(filters.partner.map(|partner| Commission::partner_id.eq(partner)))
                };

                let commissions = scoped()
                    .with((Commission::partner, Commission::deal))
                    .filter(filters.status.map(|status| Commission::status.eq(status)))
                    .order_by(Commission::created_at.desc())
                    .order_by(Commission::id.desc())
                    .limit(500)
                    .get()
                    .await?;

                let sum = async |status: CommissionStatus| -> laravel::Result<i64> {
                    Ok(scoped()
                        .filter(Commission::status.eq(status))
                        .sum(Commission::amount_minor)
                        .await?
                        .unwrap_or(0))
                };

                let totals = Totals {
                    accrued_minor: sum(CommissionStatus::Accrued).await?,
                    approved_minor: sum(CommissionStatus::Approved).await?,
                    paid_minor: sum(CommissionStatus::Paid).await?,
                };

                let partners = lookups::load(&tenant).await?.partners;

                Ok((commissions, totals, partners))
            })
            .await?;

        Ok(inertia::render(
            "commissions/Index",
            props! { commissions, totals, partners, filters },
        ))
    }

    pub async fn update(
        tenant: Tenant,
        Params(params): Params<CommissionParams>,
        Valid(form): Valid<Transition>,
    ) -> laravel::Result<Redirect> {
        tenant.require_manager()?;

        tenant
            .scope(async || {
                let mut commission = Commission::query()
                    .filter(Commission::workspace_id.eq(tenant.workspace_id) & Commission::id.eq(params.commission))
                    .first_or_fail()
                    .await?;

                let allowed = matches!(
                    (commission.status, form.status),
                    (CommissionStatus::Accrued, CommissionStatus::Approved)
                        | (
                            CommissionStatus::Accrued | CommissionStatus::Approved,
                            CommissionStatus::Paid
                        )
                        | (
                            CommissionStatus::Accrued | CommissionStatus::Approved,
                            CommissionStatus::Void
                        )
                );

                if !allowed {
                    invalid!(status => "That change is not allowed for this commission.");
                }

                let mut change = commission.update().status(form.status);

                change = match form.status {
                    CommissionStatus::Approved => change.approved_at(laravel::now()),
                    CommissionStatus::Paid => change.paid_at(laravel::now()).reference(form.reference.clone()),
                    CommissionStatus::Void => change.voided_at(laravel::now()),
                    CommissionStatus::Accrued => change,
                };

                change.await
            })
            .await?;

        if form.status == CommissionStatus::Paid {
            notifications::settle(notifications::commission_paid(tenant.workspace_id, params.commission).await);
        }

        inertia::flash("toast", "Commission updated.")?;

        Ok(Redirect::back())
    }
}

async fn figures(tenant: &Tenant, partner_id: Uuid) -> laravel::Result<PartnerFigures> {
    let deals = || {
        Deal::query()
            .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::partner_id.eq(partner_id) & Deal::is_live())
    };
    let commissions = || {
        Commission::query()
            .filter(Commission::workspace_id.eq(tenant.workspace_id) & Commission::partner_id.eq(partner_id))
    };

    Ok(PartnerFigures {
        open_deals: deals().filter(Deal::status.eq(DealStatus::Open)).count().await?,
        open_value_minor: deals()
            .filter(Deal::status.eq(DealStatus::Open))
            .sum(Deal::value_minor)
            .await?
            .unwrap_or(0),
        won_deals: deals().filter(Deal::status.eq(DealStatus::Won)).count().await?,
        won_value_minor: deals()
            .filter(Deal::status.eq(DealStatus::Won))
            .sum(Deal::value_minor)
            .await?
            .unwrap_or(0),
        unpaid_commission_minor: commissions()
            .filter(Commission::is_unpaid())
            .sum(Commission::amount_minor)
            .await?
            .unwrap_or(0),
        paid_commission_minor: commissions()
            .filter(Commission::status.eq(CommissionStatus::Paid))
            .sum(Commission::amount_minor)
            .await?
            .unwrap_or(0),
    })
}

async fn find(tenant: &Tenant, id: Uuid) -> laravel::Result<Partner> {
    Partner::query()
        .filter(Partner::workspace_id.eq(tenant.workspace_id) & Partner::id.eq(id) & Partner::is_live())
        .first_or_fail()
        .await
}

fn commission_bps(percent: &Decimal) -> laravel::Result<i32> {
    match bps_from_percent(percent) {
        Some(bps) => Ok(bps),
        None => invalid!(commission_percent => "Enter a percentage between 0 and 100 with at most two decimals."),
    }
}
