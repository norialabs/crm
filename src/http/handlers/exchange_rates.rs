use laravel::db;
use laravel::inertia;
use laravel::numeric::Decimal;
use laravel::prelude::*;
use laravel::validation::invalid;
use serde::{Deserialize, Serialize};

use crate::models::{Deal, ExchangeRate};
use crate::money::exponent;
use crate::tenancy::Tenant;

#[derive(Serialize)]
pub struct RateView {
    currency: String,
    rate: String,
    deals: i64,
}

#[derive(db::FromRow)]
struct RateRow {
    currency: String,
    minor_rate: Decimal,
    deals: i64,
}

pub async fn list(tenant: &Tenant) -> laravel::Result<Vec<RateView>> {
    let workspace_id = tenant.workspace_id;
    let rows: Vec<RateRow> = db::query!(
        "SELECT r.currency, r.minor_rate,
            (SELECT count(*) FROM deals d WHERE d.workspace_id = r.workspace_id AND d.currency = r.currency)::bigint AS deals
         FROM exchange_rates r WHERE r.workspace_id = {workspace_id} ORDER BY r.currency"
    )
    .select_as()
    .await?;
    Ok(rows
        .into_iter()
        .map(|row| RateView {
            rate: trim_zeros(
                &scale(row.minor_rate, exponent(&row.currency), exponent(&tenant.currency))
                    .round(6)
                    .to_string(),
            ),
            currency: row.currency,
            deals: row.deals,
        })
        .collect())
}

fn scale(rate: Decimal, numerator: u32, denominator: u32) -> Decimal {
    match numerator.cmp(&denominator) {
        std::cmp::Ordering::Greater => rate * Decimal::from(10_i64.pow(numerator - denominator)),
        std::cmp::Ordering::Less => rate / Decimal::from(10_i64.pow(denominator - numerator)),
        std::cmp::Ordering::Equal => rate,
    }
}

fn trim_zeros(text: &str) -> String {
    if !text.contains('.') {
        return text.to_owned();
    }
    text.trim_end_matches('0').trim_end_matches('.').to_owned()
}

#[laravel::input]
#[validate(authenticated)]
pub struct RateForm {
    #[transform(uppercase)]
    #[validate(required)]
    currency: String,
    #[validate(required, between(0, 1_000_000_000), label = "Rate")]
    rate: Decimal,
}

pub async fn store(tenant: Tenant, Valid(form): Valid<RateForm>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    let currency = form.currency.as_str();
    if !crate::money::is_offered(currency) {
        invalid!(currency => "The selected currency is invalid.");
    }
    if currency == tenant.currency {
        invalid!(currency => format!("{currency} is this workspace's own currency."));
    }
    if form.rate.is_zero() {
        invalid!(rate => "Enter a rate above zero.");
    }
    let minor_rate = scale(form.rate, exponent(&tenant.currency), exponent(currency)).round(12);
    if minor_rate <= Decimal::from(0) {
        invalid!(rate => "Enter a rate above zero.");
    }
    tenant.scope(async || {
        if !tenant.lock_actor().await?.role.can_manage_workspace() { laravel::abort!(403); }
        let workspace_id = tenant.workspace_id;
        let now = laravel::now();
        db::query!(
            "INSERT INTO exchange_rates (workspace_id, currency, minor_rate, created_at, updated_at)
            VALUES ({workspace_id}, {currency}, {minor_rate}, {now}, {now})
            ON CONFLICT (workspace_id, currency) DO UPDATE SET minor_rate = EXCLUDED.minor_rate, updated_at = EXCLUDED.updated_at"
        ).statement().await?;
        db::query!(
            "UPDATE deals SET base_value_minor = deal_base_value(workspace_id, currency, value_minor)
             WHERE workspace_id = {workspace_id} AND currency = {currency} AND status = 'open'"
        ).statement().await?;
        Ok(())
    }).await?;
    inertia::flash(
        "toast",
        format!("Rate for {currency} saved. Open deals in it are re-totaled."),
    )?;
    Ok(Redirect::back())
}

#[derive(Deserialize)]
pub struct RateParams {
    currency: String,
}

pub async fn destroy(tenant: Tenant, Params(params): Params<RateParams>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    tenant
        .scope(async || {
            if !tenant.lock_actor().await?.role.can_manage_workspace() {
                laravel::abort!(403);
            }
            let currency = params.currency.to_ascii_uppercase();
            let workspace_id = tenant.workspace_id;
            let rate = ExchangeRate::query()
                .filter(ExchangeRate::workspace_id.eq(workspace_id) & ExchangeRate::currency.eq(&currency))
                .lock_for_update()
                .first_or_fail()
                .await?;
            if Deal::query()
                .filter(Deal::workspace_id.eq(workspace_id) & Deal::currency.eq(&currency))
                .exists()
                .await?
            {
                invalid!(currency => format!("Deals are priced in {currency}, so its rate has to stay."));
            }
            rate.delete().await?;
            Ok(())
        })
        .await?;
    Ok(Redirect::back())
}

pub async fn priceable<'a>(tenant: &'a Tenant, currency: &'a str) -> laravel::Result<&'a str> {
    if currency.is_empty() || currency == tenant.currency {
        return Ok(&tenant.currency);
    }
    let rate = ExchangeRate::query()
        .filter(ExchangeRate::workspace_id.eq(tenant.workspace_id) & ExchangeRate::currency.eq(currency))
        .shared_lock()
        .first()
        .await?;
    if rate.is_none() {
        invalid!(currency => format!("Add an exchange rate for {currency} before pricing deals in it."));
    }
    Ok(currency)
}
