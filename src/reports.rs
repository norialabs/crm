use laravel::db;
use laravel::str::Uuid;
use laravel::time::{Timestamp, ToSpan, civil};
use serde::{Deserialize, Serialize};

use crate::actions::records::sql;
use crate::tenancy::Tenant;

#[derive(Clone, Debug, Default, PartialEq, Serialize, Deserialize)]
#[serde(default)]
pub struct Spec {
    pub object: String,
    pub measure: String,
    pub group_by: String,
    pub date_field: String,
    pub period: String,
    pub status: String,
    pub chart: String,
    pub owner_id: String,
    pub pipeline_id: String,
}

#[derive(Clone, Debug, Serialize, Deserialize, db::FromRow)]
pub struct Row {
    pub key: String,
    pub label: String,
    pub value: f64,
}

#[derive(Clone, Debug, Serialize)]
pub struct ReportResult {
    pub spec: Spec,
    pub rows: Vec<Row>,
    pub total: f64,
    pub truncated: bool,
    pub unit: &'static str,
    pub currency: String,
    pub title: String,
}

struct Group {
    key: &'static str,
    label: &'static str,
    join: &'static str,
    order: &'static str,
}

struct Shape {
    table: &'static str,
    owner: &'static str,
    label: &'static str,
    dates: &'static [(&'static str, &'static str)],
    default_date: &'static str,
    measures: &'static [&'static str],
    groups: &'static [(&'static str, Group)],
}

const OWNER_JOIN: &str = "LEFT JOIN users u ON u.id = t.owner_id";
const COMPANY_JOIN: &str = "LEFT JOIN companies o ON o.workspace_id = t.workspace_id AND o.id = t.company_id";

const fn group(key: &'static str, label: &'static str) -> Group {
    Group {
        key,
        label,
        join: "",
        order: "",
    }
}

const fn joined(key: &'static str, label: &'static str, join: &'static str) -> Group {
    Group {
        key,
        label,
        join,
        order: "",
    }
}

const fn ordered(key: &'static str, label: &'static str, order: &'static str) -> Group {
    Group {
        key,
        label,
        join: "",
        order,
    }
}

const SHAPES: &[(&str, Shape)] = &[
    (
        "deals",
        Shape {
            table: "deals",
            owner: "t.owner_id",
            label: "deals",
            dates: &[
                ("created", "t.created_at"),
                ("closed", "t.closed_at"),
                ("expected_close", "t.expected_close_on::timestamp"),
            ],
            default_date: "created",
            measures: &["count", "value", "average_value", "weighted_value", "win_rate"],
            groups: &[
                (
                    "stage",
                    ordered("s.id::text", "s.name", "min(p.position), min(s.position)"),
                ),
                ("pipeline", ordered("p.id::text", "p.name", "min(p.position)")),
                (
                    "owner",
                    joined("coalesce(u.id::text, '')", "coalesce(u.name, 'No owner')", OWNER_JOIN),
                ),
                ("status", group("t.status", "initcap(t.status)")),
                (
                    "company",
                    joined(
                        "coalesce(o.id::text, '')",
                        "coalesce(o.name, 'No company')",
                        COMPANY_JOIN,
                    ),
                ),
                (
                    "reason",
                    group(
                        "coalesce(t.won_reason, t.lost_reason, '')",
                        "coalesce(t.won_reason, t.lost_reason, 'No reason given')",
                    ),
                ),
                (
                    "forecast",
                    group(
                        "coalesce(t.forecast_category, '')",
                        "coalesce(initcap(replace(t.forecast_category, '_', ' ')), 'From the stage')",
                    ),
                ),
            ],
        },
    ),
    (
        "contacts",
        Shape {
            table: "contacts",
            owner: "t.owner_id",
            label: "contacts",
            dates: &[("created", "t.created_at")],
            default_date: "created",
            measures: &["count"],
            groups: &[
                (
                    "owner",
                    joined("coalesce(u.id::text, '')", "coalesce(u.name, 'No owner')", OWNER_JOIN),
                ),
                (
                    "company",
                    joined(
                        "coalesce(o.id::text, '')",
                        "coalesce(o.name, 'No company')",
                        COMPANY_JOIN,
                    ),
                ),
            ],
        },
    ),
    (
        "companies",
        Shape {
            table: "companies",
            owner: "t.owner_id",
            label: "companies",
            dates: &[("created", "t.created_at")],
            default_date: "created",
            measures: &["count"],
            groups: &[
                (
                    "owner",
                    joined("coalesce(u.id::text, '')", "coalesce(u.name, 'No owner')", OWNER_JOIN),
                ),
                (
                    "city",
                    group("coalesce(lower(t.city), '')", "coalesce(min(t.city), 'No city')"),
                ),
                (
                    "country",
                    group("coalesce(t.country, '')", "coalesce(t.country, 'No country')"),
                ),
                (
                    "website_status",
                    group(
                        "coalesce(t.website_status, '')",
                        "coalesce(initcap(replace(t.website_status, '_', ' ')), 'Unchecked')",
                    ),
                ),
            ],
        },
    ),
    (
        "activities",
        Shape {
            table: "activities",
            owner: "t.assignee_id",
            label: "activities",
            dates: &[
                ("created", "t.created_at"),
                ("due", "t.due_at"),
                ("completed", "t.completed_at"),
            ],
            default_date: "created",
            measures: &["count"],
            groups: &[
                (
                    "owner",
                    joined(
                        "coalesce(u.id::text, '')",
                        "coalesce(u.name, 'Nobody')",
                        "LEFT JOIN users u ON u.id = t.assignee_id",
                    ),
                ),
                ("kind", group("t.kind", "initcap(t.kind)")),
            ],
        },
    ),
    (
        "messages",
        Shape {
            table: "messages",
            owner: "t.user_id",
            label: "messages",
            dates: &[("sent", "t.sent_at")],
            default_date: "sent",
            measures: &["count"],
            groups: &[
                (
                    "owner",
                    joined(
                        "coalesce(u.id::text, '')",
                        "coalesce(u.name, 'Nobody')",
                        "LEFT JOIN users u ON u.id = t.user_id",
                    ),
                ),
                ("channel", group("t.channel", "initcap(t.channel)")),
                ("direction", group("t.direction", "initcap(t.direction)")),
            ],
        },
    ),
];

const PERIODS: [&str; 10] = [
    "all",
    "this_month",
    "last_month",
    "this_quarter",
    "last_quarter",
    "this_year",
    "last_year",
    "last_30_days",
    "last_90_days",
    "last_12_months",
];
const CHARTS: [&str; 4] = ["bar", "column", "number", "table"];

fn shape(object: &str) -> Option<&'static Shape> {
    SHAPES.iter().find(|(name, _)| *name == object).map(|(_, shape)| shape)
}

fn lookup<'a, T>(pairs: &'a [(&str, T)], key: &str) -> Option<&'a T> {
    pairs.iter().find(|(name, _)| *name == key).map(|(_, value)| value)
}

pub fn normalize(mut spec: Spec) -> Result<Spec, String> {
    let Some(object) = shape(&spec.object) else {
        return Err(format!(
            "reports cover deals, contacts, companies, activities and messages, not \"{}\"",
            spec.object
        ));
    };
    if spec.measure.is_empty() {
        spec.measure = "count".into();
    }
    if !object.measures.contains(&spec.measure.as_str()) {
        return Err(format!("{} can only be counted", object.label));
    }
    if spec.date_field.is_empty() {
        spec.date_field = object.default_date.into();
        if spec.object == "deals" && spec.measure == "win_rate" {
            spec.date_field = "closed".into();
        }
    }
    if lookup(object.dates, &spec.date_field).is_none() {
        return Err(format!(
            "{} have no {} date",
            object.label,
            spec.date_field.replace('_', " ")
        ));
    }
    if spec.group_by.is_empty() {
        spec.group_by = "none".into();
    }
    if lookup(object.groups, &spec.group_by).is_none() && !["none", "month", "week"].contains(&spec.group_by.as_str()) {
        return Err(format!("{} cannot be grouped by {}", object.label, spec.group_by));
    }
    if spec.period.is_empty() {
        spec.period = "all".into();
    }
    if !PERIODS.contains(&spec.period.as_str()) {
        return Err(format!("unknown period \"{}\"", spec.period));
    }
    if spec.status.is_empty() || spec.object != "deals" {
        spec.status = "any".into();
    }
    if !["any", "open", "won", "lost"].contains(&spec.status.as_str()) {
        return Err(format!("unknown deal status \"{}\"", spec.status));
    }
    if !CHARTS.contains(&spec.chart.as_str()) {
        spec.chart = match spec.group_by.as_str() {
            "none" => "number",
            "month" | "week" => "column",
            _ => "bar",
        }
        .into();
    }
    for id in [&spec.owner_id, &spec.pipeline_id] {
        if !id.is_empty() && id.parse::<Uuid>().is_err() {
            return Err("owner and pipeline must be ids".into());
        }
    }
    if spec.object != "deals" {
        spec.pipeline_id.clear();
    }
    Ok(spec)
}

enum Bind {
    Id(Uuid),
    Text(String),
    At(Timestamp),
}

pub async fn run(tenant: &Tenant, spec: Spec) -> laravel::Result<ReportResult> {
    let spec = match normalize(spec) {
        Ok(spec) => spec,
        Err(message) => laravel::validation::invalid!(spec => message),
    };
    let object = shape(&spec.object).expect("a normalized spec names a shape");
    let timezone = if laravel::now().in_tz(&tenant.timezone).is_ok() {
        tenant.timezone.as_str()
    } else {
        "UTC"
    };
    let date_column = *lookup(object.dates, &spec.date_field).expect("a normalized spec names a date");

    let mut joins: Vec<&str> = Vec::new();
    if spec.object == "deals" {
        joins.push("JOIN pipeline_stages s ON s.workspace_id = t.workspace_id AND s.id = t.pipeline_stage_id");
        joins.push("JOIN pipelines p ON p.workspace_id = s.workspace_id AND p.id = s.pipeline_id");
    }
    let mut binds = vec![Bind::Id(tenant.workspace_id)];
    let place = |bind: Bind, binds: &mut Vec<Bind>| {
        binds.push(bind);
        format!("${}", binds.len())
    };
    let mut filters = vec!["t.workspace_id = $1".to_owned(), "t.deleted_at IS NULL".to_owned()];
    if spec.status != "any" {
        filters.push(format!(
            "t.status = {}",
            place(Bind::Text(spec.status.clone()), &mut binds)
        ));
    }
    if let Ok(owner) = spec.owner_id.parse::<Uuid>() {
        filters.push(format!("{} = {}", object.owner, place(Bind::Id(owner), &mut binds)));
    }
    if let Ok(pipeline) = spec.pipeline_id.parse::<Uuid>() {
        filters.push(format!("p.id = {}", place(Bind::Id(pipeline), &mut binds)));
    }
    if let Some((from, to)) = window(laravel::now().in_tz(timezone)?.date(), &spec.period, timezone)? {
        let from = place(Bind::At(from), &mut binds);
        let to = place(Bind::At(to), &mut binds);
        filters.push(format!("{date_column} >= {from} AND {date_column} < {to}"));
    }

    let measure = match spec.measure.as_str() {
        "value" => "coalesce(sum(t.base_value_minor), 0)::float8",
        "average_value" => "coalesce(avg(t.base_value_minor), 0)::float8",
        "weighted_value" => "coalesce(sum(t.base_value_minor * s.probability / 100.0), 0)::float8",
        "win_rate" => {
            "coalesce(100.0 * count(*) FILTER (WHERE t.status = 'won') / nullif(count(*) FILTER (WHERE t.status IN ('won', 'lost')), 0), 0)::float8"
        }
        _ => "count(*)::float8",
    };

    let timeline = matches!(spec.group_by.as_str(), "month" | "week");
    let (key, label, order) = match spec.group_by.as_str() {
        "none" => ("''".to_owned(), "'All'".to_owned(), ""),
        "month" | "week" => {
            let bucket = format!(
                "date_trunc('{}', ({date_column}) AT TIME ZONE '{timezone}')",
                spec.group_by
            );
            filters.push(format!("{date_column} IS NOT NULL"));
            let text = format!("to_char({bucket}, 'YYYY-MM-DD')");
            (text.clone(), text, "")
        }
        name => {
            let chosen = lookup(object.groups, name).expect("a normalized spec names a group");
            if !chosen.join.is_empty() {
                joins.push(chosen.join);
            }
            (chosen.key.to_owned(), chosen.label.to_owned(), chosen.order)
        }
    };
    let (order, limit) = if timeline {
        ("key DESC", 60)
    } else if !order.is_empty() {
        (order, 25)
    } else {
        ("value DESC, key", 25)
    };
    let label = if label.starts_with("coalesce(min(") {
        label
    } else {
        format!("min({label})")
    };

    let from = format!("{} t {}", object.table, joins.join(" "));
    let filter = filters.join(" AND ");
    let grouped = format!(
        "SELECT {key} AS key, {label} AS label, {measure} AS value FROM {from} WHERE {filter} GROUP BY 1 ORDER BY {order} LIMIT {}",
        limit + 1
    );
    let whole = format!("SELECT {measure} FROM {from} WHERE {filter}");

    let (mut rows, total) = tenant
        .scope(async || {
            let rows = bound(sql(grouped.clone())?, &binds).select_as::<Row>().await?;
            let total = bound(sql(whole.clone())?, &binds).scalar::<f64>().await?.unwrap_or(0.0);
            Ok((rows, total))
        })
        .await?;
    let truncated = rows.len() > limit;
    rows.truncate(limit);
    if timeline {
        rows.reverse();
    }

    let unit = match spec.measure.as_str() {
        "value" | "average_value" | "weighted_value" => "money",
        "win_rate" => "percent",
        _ => "count",
    };

    Ok(ReportResult {
        title: describe(&spec),
        spec,
        rows,
        total,
        truncated,
        unit,
        currency: tenant.currency.clone(),
    })
}

fn bound(mut query: db::AnyQuery<'static>, binds: &[Bind]) -> db::AnyQuery<'static> {
    for bind in binds {
        query = match bind {
            Bind::Id(id) => query.bind(*id),
            Bind::Text(text) => query.bind(text.clone()),
            Bind::At(at) => query.bind(*at),
        };
    }
    query
}

pub fn describe(spec: &Spec) -> String {
    let mut title = match spec.measure.as_str() {
        "value" => "Value of deals".to_owned(),
        "average_value" => "Average deal value".to_owned(),
        "weighted_value" => "Weighted value of deals".to_owned(),
        "win_rate" => "Win rate".to_owned(),
        _ => format!("Number of {}", spec.object),
    };
    if spec.status != "any" && spec.object == "deals" {
        title += &format!(", {}", spec.status);
    }
    if spec.group_by != "none" {
        title += &format!(" by {}", spec.group_by);
    }
    if spec.period != "all" {
        title += &format!(", {}", spec.period.replace('_', " "));
    }
    title
}

fn window(today: civil::Date, period: &str, timezone: &str) -> laravel::Result<Option<(Timestamp, Timestamp)>> {
    let month = today.first_of_month();
    let quarter = civil::date(today.year(), (today.month() - 1) / 3 * 3 + 1, 1);
    let year = civil::date(today.year(), 1, 1);
    let (from, to) = match period {
        "this_month" => (month, month.checked_add(1.month())?),
        "last_month" => (month.checked_sub(1.month())?, month),
        "this_quarter" => (quarter, quarter.checked_add(3.months())?),
        "last_quarter" => (quarter.checked_sub(3.months())?, quarter),
        "this_year" => (year, year.checked_add(1.year())?),
        "last_year" => (year.checked_sub(1.year())?, year),
        "last_30_days" => (today.checked_sub(29.days())?, today.checked_add(1.day())?),
        "last_90_days" => (today.checked_sub(89.days())?, today.checked_add(1.day())?),
        "last_12_months" => (month.checked_sub(11.months())?, month.checked_add(1.month())?),
        _ => return Ok(None),
    };
    let start =
        |day: civil::Date| -> laravel::Result<Timestamp> { Ok(day.at(0, 0, 0, 0).in_tz(timezone)?.timestamp()) };
    Ok(Some((start(from)?, start(to)?)))
}
