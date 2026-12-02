mod support;

use app::models::Activity;
use laravel::testing::prelude::*;
use support::{deal, owner_with_workspace, path, reload};

#[laravel::test]
async fn a_task_needs_a_due_date(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;

    app.post(path(&workspace, "/activities"))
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

    app.post(path(&workspace, "/activities"))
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

    app.post(path(&workspace, "/activities"))
        .acting_as(&owner)
        .form([("kind", "call"), ("subject", "Intro call")])
        .await
        .assert_redirect();

    app.post(path(&workspace, "/activities"))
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

    app.get(path(&workspace, "/activities"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .component("activities/Index")
        .has_count("agenda.overdue", 1);

    app.post(path(&workspace, &format!("/activities/{}/completion", task.id)))
        .acting_as(&owner)
        .await
        .assert_redirect();

    app.get(path(&workspace, "/activities"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("agenda.overdue", 0)
        .has_count("agenda.done", 1);

    Ok(())
}
