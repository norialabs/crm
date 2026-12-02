use laravel::db;
use laravel::inertia::{self, Page, props};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::{Timestamp, civil};
use serde::Serialize;

use crate::models::{Activity, Deal};
use crate::tenancy::Tenant;

#[derive(Serialize, db::FromRow)]
struct Pipeline {
    open_deals: i64,
    open_value_minor: i64,
    weighted_value_minor: i64,
}

#[derive(Serialize, db::FromRow)]
struct Closed {
    won_deals: i64,
    won_value_minor: i64,
    lost_deals: i64,
}

#[derive(Serialize, db::FromRow)]
struct Cycle {
    won_deals: i64,
    lost_deals: i64,
    average_won_minor: i64,
    average_cycle_days: Option<f64>,
}

#[derive(Serialize, db::FromRow)]
struct MonthTotal {
    month: civil::Date,
    won_deals: i64,
    won_value_minor: i64,
}

#[derive(Serialize, db::FromRow)]
struct StageTotal {
    pipeline_id: Uuid,
    pipeline: String,
    stage_id: Uuid,
    stage: String,
    probability: i16,
    deals: i64,
    value_minor: i64,
}

#[derive(Serialize, db::FromRow)]
struct PartnerTotal {
    partner_id: Uuid,
    partner: String,
    won_deals: i64,
    won_value_minor: i64,
    open_value_minor: i64,
}

#[derive(Serialize)]
struct Periods {
    month_start: Timestamp,
    quarter_start: Timestamp,
    timezone: String,
}

pub async fn show(tenant: Tenant) -> laravel::Result<Page> {
    let workspace_id = tenant.workspace_id;
    let timezone = tenant.timezone.clone();

    let local = laravel::now().in_tz(&timezone)?;
    let month_start = local.first_of_month()?.start_of_day()?.timestamp();
    let quarter_month = (local.month() - 1) / 3 * 3 + 1;
    let quarter_start = civil::date(local.year(), quarter_month, 1)
        .at(0, 0, 0, 0)
        .in_tz(&timezone)?
        .timestamp();
    let ninety_days_ago = laravel::now().minus(90.days()).timestamp();
    let six_months_ago = local.first_of_month()?.minus(5.months()).start_of_day()?.timestamp();
    let today_end = local.tomorrow()?.start_of_day()?.timestamp();
    let fortnight = laravel::now().plus(14.days()).in_tz(&timezone)?.date();

    let page = tenant
        .scope(async || {
            let pipeline: Pipeline = db::query!(
                "SELECT count(*)::bigint AS open_deals,
                        coalesce(sum(d.value_minor), 0)::bigint AS open_value_minor,
                        coalesce(sum(d.value_minor * s.probability / 100), 0)::bigint AS weighted_value_minor
                 FROM deals d
                 JOIN pipeline_stages s ON s.workspace_id = d.workspace_id AND s.id = d.pipeline_stage_id
                 WHERE d.workspace_id = {workspace_id} AND d.deleted_at IS NULL AND d.status = 'open'"
            )
            .select_one_as()
            .await?
            .expect("aggregate row");

            let this_month: Closed = db::query!(
                "SELECT count(*) FILTER (WHERE status = 'won')::bigint AS won_deals,
                        coalesce(sum(value_minor) FILTER (WHERE status = 'won'), 0)::bigint AS won_value_minor,
                        count(*) FILTER (WHERE status = 'lost')::bigint AS lost_deals
                 FROM deals
                 WHERE workspace_id = {workspace_id} AND deleted_at IS NULL AND closed_at >= {month_start}"
            )
            .select_one_as()
            .await?
            .expect("aggregate row");

            let this_quarter: Closed = db::query!(
                "SELECT count(*) FILTER (WHERE status = 'won')::bigint AS won_deals,
                        coalesce(sum(value_minor) FILTER (WHERE status = 'won'), 0)::bigint AS won_value_minor,
                        count(*) FILTER (WHERE status = 'lost')::bigint AS lost_deals
                 FROM deals
                 WHERE workspace_id = {workspace_id} AND deleted_at IS NULL AND closed_at >= {quarter_start}"
            )
            .select_one_as()
            .await?
            .expect("aggregate row");

            let cycle: Cycle = db::query!(
                "SELECT count(*) FILTER (WHERE status = 'won')::bigint AS won_deals,
                        count(*) FILTER (WHERE status = 'lost')::bigint AS lost_deals,
                        coalesce(avg(value_minor) FILTER (WHERE status = 'won'), 0)::bigint AS average_won_minor,
                        (avg(extract(epoch FROM closed_at - created_at)) FILTER (WHERE status = 'won') / 86400)::float8
                            AS average_cycle_days
                 FROM deals
                 WHERE workspace_id = {workspace_id} AND deleted_at IS NULL AND closed_at >= {ninety_days_ago}"
            )
            .select_one_as()
            .await?
            .expect("aggregate row");

            let months: Vec<MonthTotal> = db::query!(
                "SELECT date_trunc('month', closed_at AT TIME ZONE {timezone})::date AS month,
                        count(*)::bigint AS won_deals,
                        coalesce(sum(value_minor), 0)::bigint AS won_value_minor
                 FROM deals
                 WHERE workspace_id = {workspace_id} AND deleted_at IS NULL AND status = 'won'
                   AND closed_at >= {six_months_ago}
                 GROUP BY 1
                 ORDER BY 1"
            )
            .select_as()
            .await?;

            let stages: Vec<StageTotal> = db::query!(
                "SELECT p.id AS pipeline_id, p.name AS pipeline, s.id AS stage_id, s.name AS stage, s.probability,
                        count(d.id)::bigint AS deals,
                        coalesce(sum(d.value_minor), 0)::bigint AS value_minor
                 FROM pipeline_stages s
                 JOIN pipelines p ON p.workspace_id = s.workspace_id AND p.id = s.pipeline_id
                 LEFT JOIN deals d ON d.workspace_id = s.workspace_id AND d.pipeline_stage_id = s.id
                      AND d.deleted_at IS NULL AND d.status = 'open'
                 WHERE s.workspace_id = {workspace_id} AND s.archived_at IS NULL AND p.archived_at IS NULL
                 GROUP BY p.id, p.name, p.position, s.id, s.name, s.probability, s.position
                 ORDER BY p.position, p.id, s.position, s.id"
            )
            .select_as()
            .await?;

            let partners: Vec<PartnerTotal> = db::query!(
                "SELECT pa.id AS partner_id, pa.name AS partner,
                        count(d.id) FILTER (WHERE d.status = 'won' AND d.closed_at >= {quarter_start})::bigint
                            AS won_deals,
                        coalesce(sum(d.value_minor) FILTER (WHERE d.status = 'won' AND d.closed_at >= {quarter_start}), 0)
                            ::bigint AS won_value_minor,
                        coalesce(sum(d.value_minor) FILTER (WHERE d.status = 'open'), 0)::bigint AS open_value_minor
                 FROM partners pa
                 LEFT JOIN deals d ON d.workspace_id = pa.workspace_id AND d.partner_id = pa.id AND d.deleted_at IS NULL
                 WHERE pa.workspace_id = {workspace_id} AND pa.deleted_at IS NULL
                 GROUP BY pa.id, pa.name
                 HAVING count(d.id) > 0
                 ORDER BY won_value_minor DESC, open_value_minor DESC, pa.id
                 LIMIT 6"
            )
            .select_as()
            .await?;

            let commission_owed = db::query!(
                "SELECT coalesce(sum(amount_minor), 0)::bigint FROM commissions
                 WHERE workspace_id = {workspace_id} AND status IN ('accrued', 'approved')"
            )
            .scalar::<i64>()
            .await?
            .unwrap_or(0);

            let my_tasks = Activity::query()
                .with((Activity::deal, Activity::organization, Activity::contact, Activity::partner))
                .filter(Activity::workspace_id.eq(workspace_id) & Activity::is_open_task())
                .filter(Activity::assignee_id.eq(tenant.user_id) & Activity::due_at.lt(today_end))
                .order_by(Activity::due_at)
                .order_by(Activity::id)
                .limit(10)
                .get()
                .await?;

            let stale_ids: Vec<Uuid> = db::query!(
                "SELECT d.id FROM deals d
                 JOIN pipeline_stages s ON s.workspace_id = d.workspace_id AND s.id = d.pipeline_stage_id
                 WHERE d.workspace_id = {workspace_id} AND d.deleted_at IS NULL AND d.status = 'open'
                   AND s.rot_days IS NOT NULL AND d.stage_entered_at < now() - make_interval(days => s.rot_days)
                 ORDER BY d.stage_entered_at, d.id
                 LIMIT 8"
            )
            .select_as()
            .await?;

            let stale = Deal::query()
                .with((Deal::pipeline_stage, Deal::organization, Deal::owner))
                .filter(Deal::workspace_id.eq(workspace_id) & Deal::id.is_in(stale_ids))
                .order_by(Deal::stage_entered_at)
                .order_by(Deal::id)
                .get()
                .await?;

            let closing = Deal::query()
                .with((Deal::pipeline_stage, Deal::organization, Deal::owner))
                .filter(Deal::workspace_id.eq(workspace_id) & Deal::is_open())
                .filter(Deal::expected_close_on.le(fortnight))
                .order_by(Deal::expected_close_on)
                .order_by(Deal::id)
                .limit(8)
                .get()
                .await?;

            let periods = Periods { month_start, quarter_start, timezone: timezone.clone() };

            Ok(props! {
                pipeline, this_month, this_quarter, cycle, months, stages, partners, commission_owed,
                my_tasks, stale, closing, periods,
            })
        })
        .await?;

    Ok(inertia::render("Dashboard", page))
}
