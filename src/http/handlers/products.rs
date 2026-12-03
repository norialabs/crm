use laravel::db::{self, Builder};
use laravel::http::Download;
use laravel::inertia::{self, Page, props};
use laravel::model::{create, update};
use laravel::numeric::Decimal;
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::Timestamp;
use laravel::validation::invalid;

use crate::http::handlers::transfer::{self as transfer_handlers, ExportQuery};
use crate::models::{BillingPeriod, Product, TransferKind};
use crate::money::Money;
use crate::tenancy::Tenant;
use crate::transfer::{self, Exporter};

#[derive(serde::Deserialize)]
pub struct ProductParams {
    product: Uuid,
}

#[laravel::query]
pub struct ProductFilters {
    #[default]
    q: String,
    #[default]
    archived: bool,
}

#[laravel::input]
#[validate(authenticated)]
pub struct ProductForm {
    #[validate(required, max_length(128))]
    name: String,
    #[transform(uppercase)]
    #[validate(required, max_length(32), regex(r"\A[A-Z0-9][A-Z0-9._-]*\z"))]
    code: String,
    #[validate(max_length(4000))]
    description: Option<String>,
    #[validate(required, min_value(0))]
    price: Decimal,
    billing_period: BillingPeriod,
}

pub fn listing(tenant: &Tenant, filters: &ProductFilters) -> Builder<Product> {
    Product::query()
        .filter(Product::workspace_id.eq(tenant.workspace_id))
        .filter(if filters.archived {
            Product::archived_at.is_not_null()
        } else {
            Product::is_active()
        })
        .filter(
            (!filters.q.is_empty())
                .then(|| Product::name.contains(&filters.q) | Product::code.contains(filters.q.to_uppercase())),
        )
        .order_by(Product::name)
        .order_by(Product::id)
}

pub async fn export(
    tenant: Tenant,
    Query(filters): Query<ProductFilters>,
    Query(export): Query<ExportQuery>,
) -> laravel::Result<Download> {
    let records = tenant
        .scope(async || listing(&tenant, &filters).limit(transfer::MAX_EXPORT_ROWS).get().await)
        .await?;

    transfer_handlers::download(
        &tenant,
        TransferKind::Products,
        export.format,
        Exporter::new(&tenant).products(records),
    )
}

pub async fn index(tenant: Tenant, Query(filters): Query<ProductFilters>) -> laravel::Result<Page> {
    let products = tenant.scope(async || listing(&tenant, &filters).get().await).await?;

    Ok(inertia::render(
        "products/Index",
        props! { products, filters => serde_json::json!({ "q": filters.q, "archived": filters.archived }) },
    ))
}

pub async fn store(tenant: Tenant, Valid(form): Valid<ProductForm>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;

    let price = price(&form, &tenant)?;

    let created = tenant
        .scope(async || {
            create!(Product {
                workspace_id: tenant.workspace_id,
                name: &form.name,
                code: &form.code,
                description: form.description.clone(),
                price_minor: price.minor,
                currency: &price.currency,
                billing_period: form.billing_period,
            })
            .await
        })
        .await;

    reject_taken_code(created)?;

    inertia::flash("toast", format!("{} added to the catalogue.", form.name))?;

    Ok(Redirect::back())
}

pub async fn update(
    tenant: Tenant,
    Params(params): Params<ProductParams>,
    Valid(form): Valid<ProductForm>,
) -> laravel::Result<Redirect> {
    tenant.require_manager()?;

    let price = price(&form, &tenant)?;

    let updated = tenant
        .scope(async || {
            let mut product = find(&tenant, params.product).await?;

            update!(product {
                name: &form.name,
                code: &form.code,
                description: form.description.clone(),
                price_minor: price.minor,
                billing_period: form.billing_period,
            })
            .await?;

            Ok(product)
        })
        .await;

    reject_taken_code(updated)?;

    inertia::flash("toast", "Product saved.")?;

    Ok(Redirect::back())
}

pub async fn destroy(tenant: Tenant, Params(params): Params<ProductParams>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;

    let message = tenant
        .scope(async || {
            let mut product = find(&tenant, params.product).await?;

            if product.archived_at.is_some() {
                update!(product {
                    archived_at: None::<Timestamp>
                })
                .await?;
                Ok("Product restored to the catalogue.")
            } else {
                update!(product {
                    archived_at: laravel::now()
                })
                .await?;
                Ok("Product archived. Deals that sold it keep it.")
            }
        })
        .await?;

    inertia::flash("toast", message)?;

    Ok(Redirect::back())
}

async fn find(tenant: &Tenant, id: Uuid) -> laravel::Result<Product> {
    Product::query()
        .filter(Product::workspace_id.eq(tenant.workspace_id) & Product::id.eq(id))
        .first_or_fail()
        .await
}

fn price(form: &ProductForm, tenant: &Tenant) -> laravel::Result<Money> {
    match Money::from_decimal(&form.price, &tenant.currency) {
        Some(price) => Ok(price),
        None => invalid!(price => "Enter a price with at most two decimal places."),
    }
}

fn reject_taken_code(result: laravel::Result<Product>) -> laravel::Result<Product> {
    match result {
        Err(error) if db::is_unique_violation(&error) => invalid!(code => "Another product already uses this code."),
        result => result,
    }
}
