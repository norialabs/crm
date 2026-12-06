use std::collections::HashMap;
use std::sync::LazyLock;

use laravel::db;
use laravel::http::Download;
use laravel::inertia::{self, Page, props};
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::{Timestamp, civil};
use laravel::validation::{Sometimes, invalid};
use regex::Regex;
use serde::Serialize;

use crate::http::handlers::lookups::{self, Sorting, ensure_company, ensure_member, ensure_partner};
use crate::http::handlers::transfer::{self as transfer_handlers, ExportQuery};
use crate::models::{
    Activity, ActivityKind, CallDirection, CallOutcome, Contact, Deal, Entity, Membership, Object, TransferKind, User,
};
use crate::notifications;
use crate::tenancy::Tenant;
use crate::transfer::{self, Exporter};

#[derive(serde::Deserialize)]
pub struct ActivityParams {
    activity: Uuid,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, serde::Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum Whose {
    Mine,
    Everyone,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, serde::Deserialize, Enum)]
#[serde(rename_all = "snake_case")]
pub enum TaskStatus {
    Open,
    Overdue,
    Done,
    All,
}

#[laravel::query]
#[derive(Serialize)]
pub struct TaskFilters {
    whose: Option<Whose>,
    assignee: Option<Uuid>,
    #[validate(max_length(16))]
    view: Option<String>,
    #[validate(regex(r"\A\d{4}-\d{2}-\d{2}\z"))]
    week: Option<String>,
    #[validate(max_length(128))]
    q: Option<String>,
    kind: Option<ActivityKind>,
    status: Option<TaskStatus>,
    sort: Option<String>,
    dir: Option<String>,
    per_page: Option<u64>,
}

impl TaskFilters {
    fn shows(&self, view: &str) -> bool {
        self.view.as_deref() == Some(view)
    }

    fn whose(&self) -> Whose {
        self.whose.unwrap_or(Whose::Mine)
    }

    fn assignee(&self, tenant: &Tenant) -> Option<Uuid> {
        match self.whose() {
            Whose::Mine => Some(tenant.user_id),
            Whose::Everyone => self.assignee,
        }
    }
}

const TASK_SORTING: Sorting = Sorting {
    table: "activities",
    columns: &[
        ("subject", "lower(activities.subject)"),
        ("kind", "activities.kind"),
        ("due", "activities.due_at"),
        (
            "assignee",
            "(SELECT lower(u.name) FROM users u WHERE u.id = activities.assignee_id)",
        ),
        ("done", "activities.completed_at"),
        ("created", "activities.created_at"),
    ],
    fallback: "due",
    desc: false,
};

#[laravel::input]
#[validate(authenticated)]
pub struct ActivityForm {
    pub kind: ActivityKind,
    #[validate(required, max_length(256))]
    pub subject: String,
    #[validate(max_length(20000))]
    pub body: Option<String>,
    pub due_at: Option<civil::DateTime>,
    pub ends_at: Option<civil::DateTime>,
    #[serde(default)]
    pub invite_contact: bool,
    #[validate(label = "direction")]
    pub call_direction: Option<CallDirection>,
    #[validate(label = "outcome")]
    pub call_outcome: Option<CallOutcome>,
    #[validate(min_value(0), max_value(1440), label = "duration")]
    pub call_minutes: Sometimes<Option<i32>>,
    pub assignee_id: Option<Uuid>,
    pub deal_id: Option<Uuid>,
    pub company_id: Option<Uuid>,
    pub contact_id: Option<Uuid>,
    pub object_id: Option<Uuid>,
    pub partner_id: Option<Uuid>,
    #[serde(default)]
    pub done: bool,
}

struct CallDetails {
    direction: Option<CallDirection>,
    outcome: Option<CallOutcome>,
    seconds: Option<i32>,
}

fn call_of(form: &ActivityForm, due_at: Option<Timestamp>, now: Timestamp, seconds: Option<i32>) -> CallDetails {
    if form.kind != ActivityKind::Call {
        return CallDetails {
            direction: None,
            outcome: None,
            seconds: None,
        };
    }
    let direction = Some(form.call_direction.unwrap_or(CallDirection::Outbound));
    if due_at.is_some_and(|due_at| due_at > now) {
        return CallDetails {
            direction,
            outcome: None,
            seconds: None,
        };
    }
    let seconds = match &form.call_minutes {
        Sometimes::Present(minutes) => minutes.map(|minutes| minutes * 60),
        Sometimes::Missing => seconds,
    };
    CallDetails {
        direction,
        outcome: form.call_outcome,
        seconds,
    }
}

#[derive(Serialize)]
struct Agenda {
    overdue: Vec<Activity>,
    today: Vec<Activity>,
    upcoming: Vec<Activity>,
    done: Vec<Activity>,
}

#[derive(Serialize)]
struct Calendar {
    start: String,
    activities: Vec<Activity>,
}

fn base(tenant: &Tenant, filters: &TaskFilters) -> db::Builder<Activity> {
    let query = Activity::query()
        .with((Activity::deal, Activity::company, Activity::contact, Activity::assignee))
        .filter(Activity::workspace_id.eq(tenant.workspace_id) & Activity::is_live())
        .filter(filters.assignee(tenant).map(|assignee| Activity::assignee_id.eq(assignee)))
        .filter(filters.kind.map(|kind| Activity::kind.eq(kind)))
        .filter(db::all(lookups::matching_every_word(
            filters.q.as_deref(),
            &[
                "activities.subject",
                "activities.body",
                "(SELECT d.title FROM deals d WHERE d.workspace_id = activities.workspace_id AND d.id = activities.deal_id)",
                "(SELECT o.name FROM companies o WHERE o.workspace_id = activities.workspace_id AND o.id = activities.company_id)",
                "(SELECT c.first_name || ' ' || coalesce(c.last_name, '') FROM contacts c WHERE c.workspace_id = activities.workspace_id AND c.id = activities.contact_id)",
            ],
        )));
    if tenant.partners {
        query.with(Activity::partner)
    } else {
        query
    }
}

pub async fn export(
    tenant: Tenant,
    Query(filters): Query<TaskFilters>,
    Query(export): Query<ExportQuery>,
) -> laravel::Result<Download> {
    let assignee = filters.assignee(&tenant);

    let records = tenant
        .scope(async || {
            let query = Activity::query()
                .with((Activity::deal, Activity::company, Activity::contact, Activity::assignee))
                .filter(Activity::workspace_id.eq(tenant.workspace_id) & Activity::is_live())
                .filter(assignee.map(|assignee| Activity::assignee_id.eq(assignee)));
            let query = if tenant.partners {
                query.with(Activity::partner)
            } else {
                query
            };
            query
                .order_by(Activity::created_at.desc())
                .order_by(Activity::id.desc())
                .limit(transfer::MAX_EXPORT_ROWS)
                .get()
                .await
        })
        .await?;

    transfer_handlers::download(
        &tenant,
        TransferKind::Activities,
        export.format,
        Exporter::new(&tenant).activities(records),
    )
}

pub async fn index(tenant: Tenant, Query(filters): Query<TaskFilters>) -> laravel::Result<Page> {
    let whose = filters.whose();

    let page = tenant
        .scope(async || {
            let local_now = laravel::now().in_tz(&tenant.timezone)?;
            let start_of_today = local_now.start_of_day()?.timestamp();
            let start_of_tomorrow = local_now.tomorrow()?.start_of_day()?.timestamp();

            let mut table = None;
            if filters.shows("table") {
                let scheduled = base(&tenant, &filters).filter(Activity::due_at.is_not_null());
                let scheduled = match filters.status.unwrap_or(TaskStatus::Open) {
                    TaskStatus::Open => scheduled.filter(Activity::completed_at.is_null()),
                    TaskStatus::Overdue => {
                        scheduled.filter(Activity::completed_at.is_null() & Activity::due_at.lt(start_of_today))
                    }
                    TaskStatus::Done => scheduled.filter(Activity::completed_at.is_not_null()),
                    TaskStatus::All => scheduled,
                };
                table = Some(
                    TASK_SORTING
                        .apply(scheduled, filters.sort.as_deref(), filters.dir.as_deref())
                        .paginate(lookups::page_size(filters.per_page))
                        .await?
                        .appends(&filters),
                );
            }

            let open = || {
                base(&tenant, &filters)
                    .filter(Activity::is_open_task())
                    .order_by(Activity::due_at)
                    .order_by(Activity::id)
            };

            let mut calendar = None;
            if filters.shows("week") {
                let anchor = filters
                    .week
                    .as_deref()
                    .and_then(|week| week.parse::<civil::Date>().ok())
                    .unwrap_or_else(|| local_now.date());
                let offset = i64::from(anchor.weekday().to_monday_zero_offset());
                let monday = anchor.checked_sub(offset.days())?;
                let start = monday.at(0, 0, 0, 0).in_tz(&tenant.timezone)?;
                let end = monday.checked_add(7.days())?.at(0, 0, 0, 0).in_tz(&tenant.timezone)?;
                let activities = base(&tenant, &filters)
                    .filter(Activity::due_at.ge(start.timestamp()) & Activity::due_at.lt(end.timestamp()))
                    .order_by(Activity::due_at)
                    .order_by(Activity::id)
                    .get()
                    .await?;
                calendar = Some(Calendar {
                    start: monday.to_string(),
                    activities,
                });
            }

            let agenda = Agenda {
                overdue: open().filter(Activity::due_at.lt(start_of_today)).get().await?,
                today: open()
                    .filter(Activity::due_at.ge(start_of_today) & Activity::due_at.lt(start_of_tomorrow))
                    .get()
                    .await?,
                upcoming: open()
                    .filter(Activity::due_at.ge(start_of_tomorrow))
                    .limit(100)
                    .get()
                    .await?,
                done: base(&tenant, &filters)
                    .filter(Activity::completed_at.is_not_null() & Activity::due_at.is_not_null())
                    .order_by(Activity::completed_at.desc())
                    .order_by(Activity::id.desc())
                    .limit(20)
                    .get()
                    .await?,
            };

            let lookups = lookups::load(&tenant).await?;

            Ok(props! { agenda, calendar, table, lookups, whose, filters })
        })
        .await?;

    Ok(inertia::render("tasks/Index", page))
}

pub async fn store(tenant: Tenant, Valid(form): Valid<ActivityForm>) -> laravel::Result<Redirect> {
    let activity = create_activity(&tenant, &form, None).await?;
    let message = if activity.due_at.is_some() {
        "Task scheduled."
    } else {
        "Logged."
    };
    inertia::flash("toast", message)?;
    Ok(Redirect::back())
}

pub async fn create_activity(
    tenant: &Tenant,
    form: &ActivityForm,
    capture_id: Option<&str>,
) -> laravel::Result<Activity> {
    let due_at = due_at_of(form, tenant)?;
    let ends_at = ends_at_of(form, tenant, due_at)?;
    let is_task = form.kind == ActivityKind::Task || due_at.is_some();

    let activity = tenant
        .scope(async || {
            ensure_links(tenant, form).await?;

            let now = laravel::now().timestamp();
            let assignee_id = if is_task {
                Some(form.assignee_id.unwrap_or(tenant.user_id))
            } else {
                form.assignee_id
            };
            let mut completed_at = (!is_task || form.done).then_some(now);
            if form.kind != ActivityKind::Task
                && completed_at.is_none()
                && let Some(due_at) = due_at
            {
                let finish = ends_at.unwrap_or(due_at);
                if finish <= now {
                    completed_at = Some(finish);
                }
            }
            let call = call_of(form, due_at, now, None);

            create!(Activity {
                workspace_id: tenant.workspace_id,
                kind: form.kind,
                subject: &form.subject,
                body: form.body.clone(),
                due_at,
                ends_at,
                invite_contact: form.invite_contact && form.kind == ActivityKind::Meeting,
                call_direction: call.direction,
                call_outcome: call.outcome,
                duration_seconds: call.seconds,
                completed_at,
                assignee_id,
                creator_id: tenant.user_id,
                deal_id: form.deal_id,
                company_id: form.company_id,
                contact_id: form.contact_id,
                partner_id: form.partner_id,
                object_id: form.object_id,
                source: capture_id.map(|_| "capture"),
                external_id: capture_id,
            })
            .await
        })
        .await?;

    announce_mentions(tenant, &activity, None).await;
    Ok(activity)
}

pub async fn update(
    tenant: Tenant,
    Params(params): Params<ActivityParams>,
    Valid(form): Valid<ActivityForm>,
) -> laravel::Result<Redirect> {
    edit_activity(&tenant, params.activity, &form).await?;
    inertia::flash("toast", "Saved.")?;
    Ok(Redirect::back())
}

pub async fn edit_activity(tenant: &Tenant, id: Uuid, form: &ActivityForm) -> laravel::Result<Activity> {
    let due_at = due_at_of(form, tenant)?;
    let ends_at = ends_at_of(form, tenant, due_at)?;

    let (activity, before) = tenant
        .scope(async || {
            ensure_links(tenant, form).await?;

            let mut activity = find(tenant, id).await?;
            let before = activity.body.clone();
            let overdue_alerted_at = activity.overdue_alerted_at.filter(|_| activity.due_at == due_at);
            let call = call_of(form, due_at, laravel::now().timestamp(), activity.duration_seconds);

            update!(activity {
                call_direction: call.direction,
                call_outcome: call.outcome,
                duration_seconds: call.seconds,
                kind: form.kind,
                subject: &form.subject,
                body: form.body.clone(),
                due_at,
                overdue_alerted_at,
                ends_at,
                invite_contact: form.invite_contact && form.kind == ActivityKind::Meeting,
                assignee_id: form.assignee_id,
                deal_id: form.deal_id,
                company_id: form.company_id,
                contact_id: form.contact_id,
                partner_id: form.partner_id,
                object_id: form.object_id,
            })
            .await?;

            Ok((activity, before))
        })
        .await?;

    announce_mentions(tenant, &activity, before.as_deref()).await;
    Ok(activity)
}

static MENTION_TOKEN: LazyLock<Regex> =
    LazyLock::new(|| Regex::new(r"@([\p{L}\p{N}][\p{L}\p{N}._-]*)").expect("valid mention pattern"));
static OUTSIDE_HANDLE: LazyLock<Regex> =
    LazyLock::new(|| Regex::new(r"[^\p{L}\p{N}._-]").expect("valid handle pattern"));

fn handle_parts(name: &str) -> Vec<String> {
    name.to_lowercase()
        .split_whitespace()
        .map(|part| OUTSIDE_HANDLE.replace_all(part, "").into_owned())
        .filter(|part| !part.is_empty())
        .collect()
}

fn mentioned_in(text: Option<&str>, members: &[Membership], author: Uuid) -> Vec<Uuid> {
    let Some(text) = text else {
        return Vec::new();
    };
    let mut handles: HashMap<String, Vec<Uuid>> = HashMap::new();
    for member in members.iter().filter(|member| member.user_id != author) {
        let names = handle_parts(&member.user.name);
        let email = member.user.email.to_lowercase();
        let local = email.split('@').next().unwrap_or_default().to_owned();
        let first = names.first().cloned().unwrap_or_default();
        for handle in [names.join("."), names.concat(), local, first] {
            let people = handles.entry(handle).or_default();
            if !people.contains(&member.user_id) {
                people.push(member.user_id);
            }
        }
    }
    handles.remove("");

    let mut found = Vec::new();
    for capture in MENTION_TOKEN.captures_iter(text) {
        let handle = capture[1].to_lowercase();
        let handle = handle.trim_end_matches(['.', '-', '_']);
        if let Some([person]) = handles.get(handle).map(Vec::as_slice)
            && !found.contains(person)
        {
            found.push(*person);
        }
    }
    found
}

async fn announce_mentions(tenant: &Tenant, activity: &Activity, before: Option<&str>) {
    let Some(body) = activity.body.as_deref().filter(|body| body.contains('@')) else {
        return;
    };
    let announced = async {
        let members = tenant
            .scope(async || {
                Membership::query()
                    .with(Membership::user)
                    .filter(Membership::workspace_id.eq(tenant.workspace_id) & Membership::is_live())
                    .get()
                    .await
            })
            .await?;
        let already = mentioned_in(before, &members, tenant.user_id);
        let fresh: Vec<Uuid> = mentioned_in(Some(body), &members, tenant.user_id)
            .into_iter()
            .filter(|id| !already.contains(id))
            .collect();
        if fresh.is_empty() {
            return Ok(());
        }
        let author = User::find_or_fail(tenant.user_id).await?;
        notifications::mentioned(tenant.workspace_id, activity, &author, &fresh).await
    };
    notifications::settle(announced.await);
}

pub async fn destroy(tenant: Tenant, Params(params): Params<ActivityParams>) -> laravel::Result<Redirect> {
    remove_activity(&tenant, params.activity).await?;
    lookups::deleted(Entity::Activity, params.activity, "Task deleted.")?;
    Ok(Redirect::back())
}

pub async fn remove_activity(tenant: &Tenant, id: Uuid) -> laravel::Result<()> {
    tenant
        .scope(async || {
            let mut activity = find(tenant, id).await?;
            update!(activity {
                deleted_at: laravel::now()
            })
            .await
        })
        .await
}

pub mod completion {
    use super::*;

    pub async fn store(tenant: Tenant, Params(params): Params<ActivityParams>) -> laravel::Result<Redirect> {
        complete(&tenant, params.activity).await?;
        Ok(Redirect::back())
    }

    pub async fn complete(tenant: &Tenant, id: Uuid) -> laravel::Result<Activity> {
        tenant
            .scope(async || {
                let mut activity = find(tenant, id).await?;
                if activity.completed_at.is_none() {
                    update!(activity {
                        completed_at: laravel::now()
                    })
                    .await?;
                }
                Ok(activity)
            })
            .await
    }

    pub async fn destroy(tenant: Tenant, Params(params): Params<ActivityParams>) -> laravel::Result<Redirect> {
        tenant
            .scope(async || {
                let mut activity = find(&tenant, params.activity).await?;
                update!(activity {
                    completed_at: None::<Timestamp>
                })
                .await
            })
            .await?;

        Ok(Redirect::back())
    }
}

pub mod captures {
    use super::*;

    #[laravel::input]
    pub struct Captured {
        #[validate(required, uuid)]
        pub id: String,
        pub kind: ActivityKind,
        #[validate(required, max_length(20000))]
        pub text: String,
        pub due_at: Option<civil::DateTime>,
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct CaptureBatch {
        #[validate(required, max_items(50))]
        pub items: Vec<Captured>,
    }

    pub async fn store(tenant: Tenant, Valid(batch): Valid<CaptureBatch>) -> laravel::Result<Json<serde_json::Value>> {
        let mut saved = Vec::with_capacity(batch.items.len());
        for item in &batch.items {
            if !matches!(item.kind, ActivityKind::Note | ActivityKind::Task) {
                invalid!(kind => "Capture only notes and tasks.");
            }
            save(&tenant, item).await?;
            saved.push(item.id.clone());
        }
        Ok(Json(serde_json::json!({ "saved": saved })))
    }

    pub async fn save(tenant: &Tenant, item: &Captured) -> laravel::Result<()> {
        let exists = tenant
            .scope(async || {
                Activity::query()
                    .filter(Activity::workspace_id.eq(tenant.workspace_id))
                    .filter(Activity::source.eq("capture") & Activity::external_id.eq(&item.id))
                    .exists()
                    .await
            })
            .await?;
        if exists {
            return Ok(());
        }

        let (subject, body) = split(&item.text);
        let mut due_at = item.due_at;
        if item.kind == ActivityKind::Task && due_at.is_none() {
            due_at = Some(laravel::now().in_tz(&tenant.timezone)?.date().at(23, 59, 0, 0));
        }
        let form = ActivityForm {
            kind: item.kind,
            subject,
            body,
            due_at,
            ends_at: None,
            invite_contact: false,
            call_direction: None,
            call_outcome: None,
            call_minutes: Sometimes::Missing,
            assignee_id: None,
            deal_id: None,
            company_id: None,
            contact_id: None,
            object_id: None,
            partner_id: None,
            done: false,
        };
        create_activity(tenant, &form, Some(&item.id)).await?;
        Ok(())
    }

    fn split(text: &str) -> (String, Option<String>) {
        let text = text.trim();
        let (first, rest) = text.split_once('\n').unwrap_or((text, ""));
        let mut subject = first.trim().to_owned();
        let mut rest = rest;
        if subject.chars().count() > 120 {
            subject = subject.chars().take(117).collect::<String>() + "...";
            rest = text;
        }
        let rest = rest.trim();
        (subject, (!rest.is_empty()).then(|| rest.to_owned()))
    }
}

async fn ensure_links(tenant: &Tenant, form: &ActivityForm) -> laravel::Result<()> {
    ensure_member(tenant, form.assignee_id, "assignee_id").await?;
    ensure_company(tenant, form.company_id).await?;
    ensure_partner(tenant, form.partner_id).await?;

    if let Some(object_id) = form.object_id {
        let found = Object::query()
            .filter(Object::workspace_id.eq(tenant.workspace_id) & Object::id.eq(object_id) & Object::is_live())
            .exists()
            .await?;
        if !found {
            invalid!(object_id => "Pick a record in this workspace.");
        }
    }

    if let Some(deal_id) = form.deal_id {
        let found = Deal::query()
            .filter(Deal::workspace_id.eq(tenant.workspace_id) & Deal::id.eq(deal_id) & Deal::is_live())
            .exists()
            .await?;
        if !found {
            invalid!(deal_id => "Pick a deal in this workspace.");
        }
    }

    if let Some(contact_id) = form.contact_id {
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

fn ends_at_of(form: &ActivityForm, tenant: &Tenant, due_at: Option<Timestamp>) -> laravel::Result<Option<Timestamp>> {
    let Some(local) = form.ends_at.filter(|_| form.kind == ActivityKind::Meeting) else {
        return Ok(None);
    };
    let Some(due_at) = due_at else {
        invalid!(due_at => "Give the meeting a start time.");
    };
    let ends_at = local.in_tz(&tenant.timezone)?.timestamp();
    if ends_at <= due_at {
        invalid!(ends_at => "End the meeting after it starts.");
    }
    Ok(Some(ends_at))
}

fn due_at_of(form: &ActivityForm, tenant: &Tenant) -> laravel::Result<Option<Timestamp>> {
    let Some(local) = form.due_at else {
        if form.kind == ActivityKind::Task {
            invalid!(due_at => "Give the task a due date.");
        }
        return Ok(None);
    };
    Ok(Some(local.in_tz(&tenant.timezone)?.timestamp()))
}

pub async fn find(tenant: &Tenant, id: Uuid) -> laravel::Result<Activity> {
    Activity::query()
        .filter(Activity::workspace_id.eq(tenant.workspace_id) & Activity::id.eq(id) & Activity::is_live())
        .first_or_fail()
        .await
}
