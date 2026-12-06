mod support;

use app::models::Activity;
use laravel::testing::prelude::*;
use support::{deal, owner_with_workspace, path, reload};

#[laravel::test]
async fn a_task_needs_a_due_date(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;

    app.post(path(&workspace, "/timeline"))
        .acting_as(&owner)
        .form([("kind", "task"), ("subject", "Send the proposal")])
        .await
        .assert_invalid(&["due_at"]);

    Ok(())
}

#[laravel::test]
async fn due_times_are_read_in_the_workspace_timezone(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let sold = deal(&workspace, &owner, "Payroll", 1_000, None).await?;
    let deal_id = sold.id.to_string();

    app.post(path(&workspace, "/timeline"))
        .acting_as(&owner)
        .form([
            ("kind", "task"),
            ("subject", "Call the finance lead"),
            ("due_at", "2026-12-10T09:00"),
            ("deal_id", deal_id.as_str()),
        ])
        .await
        .assert_redirect();

    let task = reload(&workspace, async || {
        Activity::first_where(Activity::subject.eq("Call the finance lead")).await
    })
    .await?
    .expect("task");

    assert_eq!(task.due_at.expect("due").to_string(), "2026-12-10T06:00:00Z");
    assert_eq!(task.assignee_id, Some(owner.id));
    assert!(task.completed_at.is_none());

    Ok(())
}

#[laravel::test]
async fn logged_calls_are_complete_and_tasks_can_be_ticked_off(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;

    app.post(path(&workspace, "/timeline"))
        .acting_as(&owner)
        .form([("kind", "call"), ("subject", "Intro call")])
        .await
        .assert_redirect();

    app.post(path(&workspace, "/timeline"))
        .acting_as(&owner)
        .form([
            ("kind", "task"),
            ("subject", "Follow up"),
            ("due_at", "2020-01-01T09:00"),
        ])
        .await
        .assert_redirect();

    let (call, task) = reload(&workspace, async || {
        let call = Activity::first_where(Activity::subject.eq("Intro call"))
            .await?
            .expect("call");
        let task = Activity::first_where(Activity::subject.eq("Follow up"))
            .await?
            .expect("task");
        Ok((call, task))
    })
    .await?;

    assert!(call.completed_at.is_some());

    app.get(path(&workspace, "/tasks"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .component("tasks/Index")
        .has_count("agenda.overdue", 1);

    app.post(path(&workspace, &format!("/timeline/{}/completion", task.id)))
        .acting_as(&owner)
        .await
        .assert_redirect();

    app.get(path(&workspace, "/tasks"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("agenda.overdue", 0)
        .has_count("agenda.done", 1);

    Ok(())
}

fn nairobi(year: i16, month: i8, day: i8, hour: i8, minute: i8) -> laravel::time::Timestamp {
    laravel::time::civil::date(year, month, day)
        .at(hour, minute, 0, 0)
        .in_tz("Africa/Nairobi")
        .expect("Nairobi is a timezone")
        .timestamp()
}

async fn plan(
    workspace: &app::models::Workspace,
    owner: &app::models::User,
    subject: &str,
    kind: app::models::ActivityKind,
    due: laravel::time::Timestamp,
    done: bool,
    deal_id: Option<laravel::str::Uuid>,
) -> laravel::Result<Activity> {
    reload(workspace, async || {
        laravel::model::create!(Activity {
            workspace_id: workspace.id,
            kind,
            subject,
            due_at: due,
            completed_at: done.then_some(due),
            assignee_id: owner.id,
            creator_id: owner.id,
            deal_id,
        })
        .await
    })
    .await
}

async fn find(workspace: &app::models::Workspace, subject: &str) -> laravel::Result<Activity> {
    reload(workspace, async || {
        Activity::query()
            .filter(Activity::workspace_id.eq(workspace.id) & Activity::subject.eq(subject))
            .first_or_fail()
            .await
    })
    .await
}

#[laravel::test]
async fn offline_captures_sync_once_as_notes_and_tasks(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let (other, _) = owner_with_workspace("Globex").await?;
    let batch = json!({ "items": [
        { "id": "01938a6e-0000-7000-8000-000000000001", "kind": "note", "text": "Met Amina at the expo\nWants a demo next week" },
        { "id": "01938a6e-0000-7000-8000-000000000002", "kind": "task", "text": "Send the price list" },
    ]});

    app.post(path(&workspace, "/captures"))
        .acting_as(&owner)
        .json(batch.clone())
        .await
        .assert_ok()
        .assert_json_path("saved.1", "01938a6e-0000-7000-8000-000000000002");
    app.post(path(&workspace, "/captures"))
        .acting_as(&owner)
        .json(batch.clone())
        .await
        .assert_ok();
    app.post("/captures")
        .acting_as(&other)
        .header("X-Workspace", workspace.id.to_string())
        .json(batch)
        .await
        .assert_status(409);
    app.post(path(&workspace, "/captures"))
        .acting_as(&owner)
        .json(json!({ "items": [{ "id": "nope", "kind": "call", "text": "" }] }))
        .await
        .assert_status(422);

    let captured = reload(&workspace, async || {
        Activity::query()
            .filter(Activity::workspace_id.eq(workspace.id) & Activity::source.eq("capture"))
            .order_by(Activity::external_id)
            .get()
            .await
    })
    .await?;
    assert_eq!(captured.len(), 2);
    assert_eq!(captured[0].subject, "Met Amina at the expo");
    assert_eq!(captured[0].body.as_deref(), Some("Wants a demo next week"));
    assert!(captured[0].completed_at.is_some());
    assert_eq!(captured[1].kind, app::models::ActivityKind::Task);
    assert!(captured[1].due_at.is_some());
    assert!(captured[1].completed_at.is_none());
    assert!(captured[1].assignee_id.is_some());
    Ok(())
}

#[laravel::test]
async fn the_week_shows_every_task_due_in_it_without_a_cap(app: Application) -> laravel::Result<()> {
    use app::models::ActivityKind::Task;
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    app.travel_to(nairobi(2026, 12, 2, 10, 0));

    let thursday = nairobi(2026, 12, 3, 9, 0);
    for index in 0..105 {
        plan(
            &workspace,
            &owner,
            "Call back",
            Task,
            thursday.plus(index.minutes()),
            false,
            None,
        )
        .await?;
    }
    plan(
        &workspace,
        &owner,
        "Sent the proposal",
        Task,
        nairobi(2026, 12, 6, 23, 30),
        true,
        None,
    )
    .await?;
    plan(
        &workspace,
        &owner,
        "Next week",
        Task,
        nairobi(2026, 12, 7, 0, 30),
        false,
        None,
    )
    .await?;

    app.get("/tasks?view=week")
        .acting_as(&owner)
        .await
        .assert_ok()
        .assert_inertia()
        .equals("calendar.start", "2026-11-30")
        .has_count("calendar.activities", 106);
    app.get("/tasks?view=week&week=2026-12-09")
        .acting_as(&owner)
        .await
        .assert_ok()
        .assert_inertia()
        .equals("calendar.start", "2026-12-07")
        .has_count("calendar.activities", 1);
    app.get("/tasks")
        .acting_as(&owner)
        .await
        .assert_ok()
        .assert_inertia()
        .equals("calendar", serde_json::Value::Null);
    app.get("/tasks?view=month")
        .acting_as(&owner)
        .await
        .assert_ok()
        .assert_inertia()
        .equals("calendar", serde_json::Value::Null);
    Ok(())
}

#[laravel::test]
async fn the_task_table_filters_sorts_and_pages(app: Application) -> laravel::Result<()> {
    use app::models::ActivityKind::{Call, Task};
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    app.travel_to(nairobi(2026, 12, 2, 10, 0));
    let laptops = deal(&workspace, &owner, "Branch laptops", 50_000, None).await?;

    let yesterday = nairobi(2026, 12, 1, 9, 0);
    let tomorrow = nairobi(2026, 12, 3, 9, 0);
    plan(&workspace, &owner, "Chase the invoice", Task, yesterday, false, None).await?;
    plan(
        &workspace,
        &owner,
        "Send the proposal",
        Task,
        tomorrow,
        false,
        Some(laptops.id),
    )
    .await?;
    plan(
        &workspace,
        &owner,
        "Demo call",
        Call,
        tomorrow.plus(1.hour()),
        false,
        Some(laptops.id),
    )
    .await?;
    plan(&workspace, &owner, "Signed contract", Task, yesterday, true, None).await?;

    let table = async |query: &str| {
        app.get(format!("/tasks?view=table&{query}"))
            .acting_as(&owner)
            .await
            .assert_ok()
            .assert_inertia()
    };
    table("")
        .await
        .has_count("table.data", 3)
        .equals("table.data.0.subject", "Chase the invoice");
    table("status=overdue")
        .await
        .has_count("table.data", 1)
        .equals("table.data.0.subject", "Chase the invoice");
    table("status=done").await.has_count("table.data", 1);
    table("status=all&sort=subject&dir=desc")
        .await
        .has_count("table.data", 4)
        .equals("table.data.0.subject", "Signed contract");
    table("kind=call").await.has_count("table.data", 1);
    table("q=laptops+proposal")
        .await
        .has_count("table.data", 1)
        .equals("table.data.0.subject", "Send the proposal");
    table("per_page=10&sort=assignee&dir=desc")
        .await
        .has_count("table.data", 3);
    for column in ["subject", "kind", "due", "assignee", "done", "created"] {
        app.get(format!("/tasks?view=table&status=all&sort={column}"))
            .acting_as(&owner)
            .await
            .assert_ok();
    }
    app.get("/tasks?q=invoice")
        .acting_as(&owner)
        .await
        .assert_ok()
        .assert_inertia()
        .has_count("agenda.overdue", 1)
        .has_count("agenda.upcoming", 0)
        .equals("table", serde_json::Value::Null);
    Ok(())
}

#[laravel::test]
async fn a_task_can_be_rescheduled_and_reassigned(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let colleague = support::member_of(&workspace, app::models::Role::Member).await?;
    let task = plan(
        &workspace,
        &owner,
        "Chase the invoice",
        app::models::ActivityKind::Task,
        laravel::now().minus(1.hour()).timestamp(),
        false,
        None,
    )
    .await?;
    let colleague_id = colleague.id.to_string();

    app.put(format!("/timeline/{}", task.id))
        .acting_as(&owner)
        .from("/tasks")
        .form([
            ("kind", "task"),
            ("subject", "Chase the invoice again"),
            ("due_at", "2027-01-04T09:00"),
            ("assignee_id", colleague_id.as_str()),
        ])
        .await
        .assert_redirect_to("/tasks");

    let moved = find(&workspace, "Chase the invoice again").await?;
    assert_eq!(moved.assignee_id, Some(colleague.id));
    assert_eq!(
        moved.due_at.map(|due| due.in_tz("UTC").expect("UTC").year()),
        Some(2027)
    );
    Ok(())
}

#[laravel::test]
async fn a_call_is_logged_with_its_outcome_or_scheduled_for_later(app: Application) -> laravel::Result<()> {
    use app::models::{CallDirection, CallOutcome};
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    app.travel_to(nairobi(2026, 12, 2, 10, 0));
    let laptops = deal(&workspace, &owner, "Branch laptops", 50_000, None).await?;
    let deal_id = laptops.id.to_string();
    let page = format!("/deals/{}", laptops.id);
    let log = async |values: &[(&str, &str)]| {
        let mut values = values.to_vec();
        values.push(("deal_id", deal_id.as_str()));
        app.post("/timeline").acting_as(&owner).from(&page).form(values).await
    };

    log(&[
        ("kind", "call"),
        ("subject", "Pricing questions"),
        ("call_outcome", "connected"),
        ("call_minutes", "12"),
    ])
    .await
    .assert_redirect_back();
    let logged = find(&workspace, "Pricing questions").await?;
    assert!(logged.completed_at.is_some());
    assert_eq!(logged.call_outcome, Some(CallOutcome::Connected));
    assert_eq!(logged.call_direction, Some(CallDirection::Outbound));
    assert_eq!(logged.duration_seconds, Some(720));

    log(&[
        ("kind", "call"),
        ("subject", "Returned their call"),
        ("call_direction", "inbound"),
        ("call_outcome", "left_voicemail"),
        ("due_at", "2026-12-01T16:30"),
    ])
    .await
    .assert_redirect_back();
    let earlier = find(&workspace, "Returned their call").await?;
    assert_eq!(earlier.completed_at, Some(nairobi(2026, 12, 1, 16, 30)));
    assert_eq!(earlier.call_direction, Some(CallDirection::Inbound));

    log(&[
        ("kind", "call"),
        ("subject", "Call to close"),
        ("call_outcome", "connected"),
        ("call_minutes", "5"),
        ("due_at", "2026-12-03T09:00"),
    ])
    .await
    .assert_redirect_back();
    let later = find(&workspace, "Call to close").await?;
    assert!(later.completed_at.is_none());
    assert!(later.call_outcome.is_none());
    assert!(later.duration_seconds.is_none());
    assert!(later.due_at.is_some());
    app.get("/tasks")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("agenda.upcoming", 1)
        .equals("agenda.upcoming.0.subject", "Call to close");

    log(&[("kind", "call"), ("subject", "Bad"), ("call_outcome", "hung_up")])
        .await
        .assert_invalid(&["call_outcome"]);
    log(&[("kind", "call"), ("subject", "Bad"), ("call_minutes", "5000")])
        .await
        .assert_invalid(&["call_minutes"]);
    log(&[
        ("kind", "note"),
        ("subject", "Just a note"),
        ("call_outcome", "connected"),
    ])
    .await
    .assert_redirect_back();
    let note = find(&workspace, "Just a note").await?;
    assert!(note.call_outcome.is_none());
    assert!(note.call_direction.is_none());
    Ok(())
}
