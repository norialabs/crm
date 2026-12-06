use std::collections::HashMap;

use laravel::db;
use laravel::inertia::{self, Page, props};
use laravel::model::update;
use laravel::numeric::Decimal;
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::civil::{self, Date};
use laravel::validation::invalid;
use serde::{Deserialize, Serialize};

use crate::http::handlers::lookups;
use crate::models::{Deal, ForecastCategory, Membership, PipelineStage};
use crate::money::Money;
use crate::tenancy::Tenant;

#[derive(Clone, Copy, Default, Deserialize, Serialize, Enum)]
#[serde(rename_all = "snake_case")]
enum ForecastSpan {
    #[default]
    Month,
    Quarter,
}

#[laravel::query]
pub struct ForecastQuery {
    month: Option<String>,
    #[default]
    span: ForecastSpan,
}

#[derive(Serialize)]
struct Period {
    start: Date,
    end: Date,
    month: String,
    span: ForecastSpan,
    label: String,
}

impl Period {
    fn new(month: Date, span: ForecastSpan) -> laravel::Result<Self> {
        let (start, months, label) = match span {
            ForecastSpan::Month => (month, 1, month.strftime("%B %Y").to_string()),
            ForecastSpan::Quarter => {
                let quarter = (month.month() - 1) / 3;
                (
                    civil::date(month.year(), quarter * 3 + 1, 1),
                    3,
                    format!("Q{} {}", quarter + 1, month.year()),
                )
            }
        };
        Ok(Self {
            start,
            end: start.checked_add(months.months())?.yesterday()?,
            month: month.strftime("%Y-%m").to_string(),
            span,
            label,
        })
    }
}

#[derive(Default, Serialize)]
struct Row {
    user_id: Uuid,
    name: String,
    quota_minor: i64,
    won_minor: i64,
    commit_minor: i64,
    best_case_minor: i64,
    pipeline_minor: i64,
    weighted_minor: i64,
    predicted_minor: i64,
    month_quota_minor: i64,
}

#[derive(Serialize)]
struct Line {
    id: Uuid,
    title: String,
    owner_id: Uuid,
    value_minor: i64,
    currency: String,
    expected_close_on: Option<Date>,
    stage: String,
    probability: i16,
    category: ForecastCategory,
    chosen: bool,
    predicted: i16,
    predicted_why: String,
}

pub async fn show(tenant: Tenant, Query(query): Query<ForecastQuery>) -> laravel::Result<Page> {
    let local_now = laravel::now().in_tz(&tenant.timezone)?;
    let today = local_now.date();
    let month = query
        .month
        .as_deref()
        .and_then(parse_month)
        .unwrap_or(local_now.first_of_month()?.date());
    let period = Period::new(month, query.span)?;
    let (rows, deals) = tenant
        .scope(async || build(&tenant, &period, month, today).await)
        .await?;
    let categories = ForecastCategory::ALL;
    let can_manage = tenant.role.can_manage_workspace();
    Ok(inertia::render(
        "forecast/Show",
        props! {period, rows, deals, categories, can_manage},
    ))
}

#[derive(Default, Serialize)]
pub struct Totals {
    pub label: String,
    pub quota_minor: i64,
    pub won_minor: i64,
    pub commit_minor: i64,
    pub best_case_minor: i64,
    pub pipeline_minor: i64,
}

pub async fn this_month(tenant: &Tenant) -> laravel::Result<Totals> {
    let local_now = laravel::now().in_tz(&tenant.timezone)?;
    let month = local_now.first_of_month()?.date();
    let period = Period::new(month, ForecastSpan::Month)?;
    let (rows, _) = build(tenant, &period, month, local_now.date()).await?;
    Ok(rows.iter().fold(
        Totals {
            label: period.label.clone(),
            ..Totals::default()
        },
        |mut totals, row| {
            totals.quota_minor += row.quota_minor;
            totals.won_minor += row.won_minor;
            totals.commit_minor += row.commit_minor;
            totals.best_case_minor += row.best_case_minor;
            totals.pipeline_minor += row.pipeline_minor;
            totals
        },
    ))
}

pub(crate) async fn tool_summary(tenant: &Tenant, month: Option<&str>) -> laravel::Result<serde_json::Value> {
    let now = laravel::now().in_tz(&tenant.timezone)?;
    let month = month.and_then(parse_month).unwrap_or(now.first_of_month()?.date());
    let period = Period::new(month, ForecastSpan::Month)?;
    let (rows, _) = tenant
        .scope(async || build(tenant, &period, month, now.date()).await)
        .await?;
    let people: Vec<_> = rows
        .into_iter()
        .map(|row| {
            serde_json::json!({
                "person": row.name, "quota": crate::money::display(row.quota_minor, &tenant.currency),
                "won": crate::money::display(row.won_minor, &tenant.currency),
                "commit": crate::money::display(row.commit_minor, &tenant.currency),
                "best_case": crate::money::display(row.best_case_minor, &tenant.currency),
                "pipeline": crate::money::display(row.pipeline_minor, &tenant.currency),
            })
        })
        .collect();
    Ok(serde_json::json!({"period": period.label, "people": people}))
}

async fn build(tenant: &Tenant, period: &Period, month: Date, today: Date) -> laravel::Result<(Vec<Row>, Vec<Line>)> {
    let workspace_id = tenant.workspace_id;
    let start = period.start;
    let end = period.end;
    let from = start.at(0, 0, 0, 0).in_tz(&tenant.timezone)?.timestamp();
    let until = end.tomorrow()?.at(0, 0, 0, 0).in_tz(&tenant.timezone)?.timestamp();
    let mut rows: Vec<_> = lookups::members(tenant)
        .await?
        .into_iter()
        .map(|member| Row {
            user_id: member.id,
            name: member.label,
            ..Row::default()
        })
        .collect();
    let index: HashMap<_, _> = rows
        .iter()
        .enumerate()
        .map(|(position, row)| (row.user_id, position))
        .collect();

    let quotas = db::query!(
        "SELECT user_id, period_on, amount_minor FROM quotas
         WHERE workspace_id = {workspace_id} AND period_on BETWEEN {start} AND {end}"
    )
    .select_as::<(Uuid, Date, i64)>()
    .await?;
    for (user_id, period_on, amount) in quotas {
        if let Some(&position) = index.get(&user_id) {
            let row = &mut rows[position];
            row.quota_minor += amount;
            if period_on == month {
                row.month_quota_minor = amount;
            }
        }
    }

    let wins = db::query!(
        "SELECT owner_id, coalesce(sum(base_value_minor), 0)::bigint FROM deals
         WHERE workspace_id = {workspace_id} AND deleted_at IS NULL AND status = 'won'
           AND closed_at >= {from} AND closed_at < {until} GROUP BY owner_id"
    )
    .select_as::<(Uuid, i64)>()
    .await?;
    for (owner_id, amount) in wins {
        if let Some(&position) = index.get(&owner_id) {
            rows[position].won_minor = amount;
        }
    }

    let history: HashMap<_, _> = db::query!(
        "SELECT c.to_stage_id, count(DISTINCT d.id) FILTER (WHERE d.status = 'won'), count(DISTINCT d.id)
         FROM deal_stage_changes c JOIN deals d ON d.workspace_id = c.workspace_id AND d.id = c.deal_id
         WHERE c.workspace_id = {workspace_id} AND d.deleted_at IS NULL AND d.status IN ('won', 'lost')
         GROUP BY c.to_stage_id"
    )
    .select_as::<(Uuid, i64, i64)>()
    .await?
    .into_iter()
    .map(|(stage, won, closed)| (stage, (won, closed)))
    .collect();
    let deals = Deal::query()
        .filter(
            Deal::workspace_id.eq(workspace_id)
                & Deal::is_open()
                & Deal::expected_close_on.ge(start)
                & Deal::expected_close_on.le(end),
        )
        .with(Deal::pipeline_stage)
        .order_by(Deal::expected_close_on)
        .order_by(Deal::id)
        .get()
        .await?;

    let mut lines = Vec::with_capacity(deals.len());
    for deal in deals {
        let stage = &*deal.pipeline_stage;
        let category = deal
            .forecast_category
            .unwrap_or_else(|| ForecastCategory::by_probability(stage.probability));
        let (predicted, predicted_why) =
            predict(&deal, stage, history.get(&stage.id).copied().unwrap_or_default(), today);
        if let Some(&position) = index.get(&deal.owner_id)
            && category != ForecastCategory::Omitted
        {
            let row = &mut rows[position];
            let value = deal.base_value_minor;
            match category {
                ForecastCategory::Commit => row.commit_minor += value,
                ForecastCategory::BestCase => row.best_case_minor += value,
                ForecastCategory::Pipeline => row.pipeline_minor += value,
                ForecastCategory::Omitted => {}
            }
            row.weighted_minor += weighted(value, stage.probability);
            row.predicted_minor += weighted(value, predicted);
        }
        lines.push(Line {
            id: deal.id,
            title: deal.title,
            owner_id: deal.owner_id,
            value_minor: deal.value_minor,
            currency: deal.currency,
            expected_close_on: deal.expected_close_on,
            stage: stage.name.clone(),
            probability: stage.probability,
            category,
            chosen: deal.forecast_category.is_some(),
            predicted,
            predicted_why,
        });
    }
    Ok((rows, lines))
}

fn weighted(value: i64, probability: i16) -> i64 {
    (value * i64::from(probability) + 50) / 100
}

fn predict(deal: &Deal, stage: &PipelineStage, (won, closed): (i64, i64), today: Date) -> (i16, String) {
    let mut rate = (won as f64 + 5.0 * f64::from(stage.probability) / 100.0) / (closed as f64 + 5.0);
    let mut why = if closed == 0 {
        format!(
            "No closed deals have reached {} yet. The stage probability is {}%",
            stage.name, stage.probability
        )
    } else {
        format!("Deals that reached {} closed won {won} of {closed}", stage.name)
    };
    if let Some(score) = deal.health_score.filter(|score| *score < 70) {
        rate *= if score < 40 { 0.55 } else { 0.8 };
        why.push_str(&format!(". Deal health is {score}"));
    }
    if deal.expected_close_on.is_some_and(|date| date < today) {
        rate *= 0.75;
        why.push_str(". The expected close date has passed");
    }
    ((rate * 100.0).round().clamp(1.0, 99.0) as i16, why)
}

#[derive(Deserialize)]
pub struct DealParams {
    deal: Uuid,
}

#[laravel::input]
#[validate(authenticated)]
pub struct CategoryForm {
    category: Option<ForecastCategory>,
}

pub async fn update_category(
    tenant: Tenant,
    Params(params): Params<DealParams>,
    Valid(form): Valid<CategoryForm>,
) -> laravel::Result<Redirect> {
    tenant
        .scope(async || {
            let mut deal = Deal::query()
                .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::id.eq(params.deal) & Deal::is_live())
                .first_or_fail()
                .await?;
            update!(deal {
                forecast_category: form.category
            })
            .await
        })
        .await?;
    Ok(Redirect::back())
}

#[laravel::input]
#[validate(authenticated)]
pub struct QuotaForm {
    user_id: Uuid,
    month: String,
    amount: Decimal,
}

pub async fn update_quota(tenant: Tenant, Valid(form): Valid<QuotaForm>) -> laravel::Result<Redirect> {
    tenant.require_manager()?;
    let Some(period_on) = parse_month(&form.month) else {
        invalid!(month => "Pick a month.");
    };
    let Some(amount) = Money::from_decimal(&form.amount, &tenant.currency) else {
        invalid!(amount => "Enter a valid amount.");
    };
    let workspace_id = tenant.workspace_id;
    let user_id = form.user_id;
    let amount_minor = amount.minor;
    let currency = &tenant.currency;
    tenant
        .scope(async || {
            if !tenant.lock_actor().await?.role.can_manage_workspace() {
                laravel::abort!(403);
            }
            let member = Membership::query()
                .filter(
                    Membership::workspace_id.eq(workspace_id) & Membership::user_id.eq(user_id) & Membership::is_live(),
                )
                .exists()
                .await?;
            if !member {
                invalid!(user_id => "Select a workspace member.");
            }
            let now = laravel::now();
            db::query!(
                "INSERT INTO quotas (workspace_id, user_id, period_on, amount_minor, currency, created_at, updated_at)
             VALUES ({workspace_id}, {user_id}, {period_on}, {amount_minor}, {currency}, {now}, {now})
             ON CONFLICT (workspace_id, user_id, period_on) DO UPDATE SET
             amount_minor = EXCLUDED.amount_minor, currency = EXCLUDED.currency, updated_at = EXCLUDED.updated_at"
            )
            .statement()
            .await?;
            Ok(())
        })
        .await?;
    inertia::flash("toast", "Quota saved.")?;
    Ok(Redirect::back())
}

fn parse_month(month: &str) -> Option<Date> {
    if month.len() != 7 {
        return None;
    }
    format!("{month}-01").parse().ok()
}
