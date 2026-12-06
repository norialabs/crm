mod support;

use app::models::{Report, Role};
use laravel::testing::prelude::*;
use support::{deal, member_of, owner_with_workspace, path, reload};

async fn execute(workspace: &app::models::Workspace, statement: &str) -> laravel::Result<()> {
    let statement = statement.replace("{workspace}", &workspace.id.to_string());
    reload(workspace, async || {
        app::actions::records::sql(statement.clone())?.statement().await?;
        Ok(())
    })
    .await
}

#[laravel::test]
async fn reports_count_and_total_what_people_can_see(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let won = deal(&workspace, &owner, "Won one", 300_000, None).await?;
    let lost = deal(&workspace, &owner, "Lost one", 100_000, None).await?;
    deal(&workspace, &owner, "Open one", 200_000, None).await?;
    deal(&workspace, &member, "Member's", 50_000, None).await?;
    execute(
        &workspace,
        &format!(
            "UPDATE deals SET status = 'won', closed_at = now() WHERE workspace_id = '{{workspace}}' AND id = '{}'",
            won.id
        ),
    )
    .await?;
    execute(
        &workspace,
        &format!(
            "UPDATE deals SET status = 'lost', closed_at = now() WHERE workspace_id = '{{workspace}}' AND id = '{}'",
            lost.id
        ),
    )
    .await?;
    let preview = path(&workspace, "/reports/preview");

    let by_owner = app
        .post(&preview)
        .acting_as(&owner)
        .json(json!({ "spec": { "object": "deals", "measure": "value", "group_by": "owner", "status": "any" } }))
        .await;
    by_owner
        .assert_ok()
        .assert_json_path("unit", "money")
        .assert_json_count_at("rows", 2)
        .assert_json_path("rows.0.value", 600_000.0)
        .assert_json_path("total", 650_000.0)
        .assert_json_path("spec.chart", "bar");

    app.post(&preview)
        .acting_as(&owner)
        .json(json!({ "spec": { "object": "deals", "measure": "win_rate", "group_by": "none" } }))
        .await
        .assert_ok()
        .assert_json_path("unit", "percent")
        .assert_json_count_at("rows", 1)
        .assert_json_path("rows.0.value", 50.0)
        .assert_json_path("spec.chart", "number");
    app.post(&preview)
        .acting_as(&owner)
        .json(json!({ "spec": { "object": "contacts", "measure": "value" } }))
        .await
        .assert_invalid(&["spec"]);
    app.post(&preview)
        .acting_as(&owner)
        .json(json!({ "spec": { "object": "invoices" } }))
        .await
        .assert_invalid(&["spec"]);
    app.post(&preview)
        .acting_as(&owner)
        .json(json!({ "spec": { "object": "deals", "group_by": "month", "period": "this_year" } }))
        .await
        .assert_ok()
        .assert_json_count_at("rows", 1)
        .assert_json_path("rows.0.value", 4.0)
        .assert_json_path("spec.chart", "column");

    let workspace_id = workspace.id;
    laravel::db::query!("UPDATE workspaces SET member_visibility = 'own' WHERE id = {workspace_id}")
        .statement()
        .await?;
    app.post(&preview)
        .acting_as(&member)
        .json(json!({ "spec": { "object": "deals", "measure": "count", "status": "any" } }))
        .await
        .assert_ok()
        .assert_json_count_at("rows", 1)
        .assert_json_path("rows.0.value", 1.0);
    Ok(())
}

#[laravel::test]
async fn saved_reports_pin_to_the_dashboard_and_share_only_when_asked(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let (other_owner, _) = owner_with_workspace("Globex").await?;
    deal(&workspace, &owner, "Fleet tracking", 900_000, None).await?;
    let spec = json!({ "object": "deals", "measure": "value", "group_by": "stage" });

    app.post("/reports")
        .acting_as(&owner)
        .from("/reports")
        .json(json!({ "name": "", "spec": spec }))
        .await
        .assert_invalid(&["name"]);
    app.post("/reports")
        .acting_as(&owner)
        .json(json!({ "name": "Pipeline by stage", "spec": spec, "pinned": true }))
        .await;
    let report = reload(&workspace, async || {
        Report::query()
            .filter(Report::workspace_id.eq(workspace.id))
            .first_or_fail()
            .await
    })
    .await?;
    let page = format!("/reports/{}", report.id);

    app.get("/")
        .acting_as(&owner)
        .await
        .assert_ok()
        .assert_inertia()
        .has_count("reports", 1)
        .equals("reports.0.name", "Pipeline by stage")
        .equals("reports.0.result.rows.0.value", 900_000.0);
    app.get(&page).acting_as(&member).await.assert_not_found();
    app.get("/reports")
        .acting_as(&member)
        .await
        .assert_ok()
        .assert_inertia()
        .component("reports/Index")
        .has_count("reports", 0);

    app.put(&page)
        .acting_as(&owner)
        .from(&page)
        .json(json!({ "name": "Pipeline by stage", "spec": spec, "pinned": true, "shared": true }))
        .await
        .assert_redirect_to(&page);
    app.get(&page)
        .acting_as(&member)
        .await
        .assert_ok()
        .assert_inertia()
        .component("reports/Show")
        .equals("editable", false)
        .equals("result.unit", "money");
    app.get("/")
        .acting_as(&member)
        .await
        .assert_inertia()
        .has_count("reports", 0);
    app.put(&page)
        .acting_as(&member)
        .from(&page)
        .json(json!({ "name": "Mine now", "spec": spec }))
        .await
        .assert_forbidden();
    app.get(&page).acting_as(&other_owner).await.assert_not_found();

    app.delete(&page)
        .acting_as(&owner)
        .from(&page)
        .await
        .assert_redirect_to("/reports");
    app.get(&page).acting_as(&owner).await.assert_not_found();
    Ok(())
}

#[laravel::test]
async fn report_totals_cover_every_group_and_timelines_keep_the_latest_periods(
    app: Application,
) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let won = deal(&workspace, &owner, "Won one", 300_000, None).await?;
    let lost = deal(&workspace, &member, "Lost one", 100_000, None).await?;
    deal(&workspace, &owner, "Open one", 200_000, None).await?;
    execute(
        &workspace,
        &format!(
            "UPDATE deals SET status = 'won', closed_at = now() WHERE workspace_id = '{{workspace}}' AND id = '{}'",
            won.id
        ),
    )
    .await?;
    execute(
        &workspace,
        &format!(
            "UPDATE deals SET status = 'lost', closed_at = now() WHERE workspace_id = '{{workspace}}' AND id = '{}'",
            lost.id
        ),
    )
    .await?;
    execute(
        &workspace,
        "WITH made AS (INSERT INTO companies (id, workspace_id, name, created_at, updated_at)
        SELECT uuidv7(), '{workspace}', 'Account ' || g, now(), now() FROM generate_series(1, 30) g RETURNING id)
        INSERT INTO contacts (id, workspace_id, first_name, company_id, created_at, updated_at)
        SELECT uuidv7(), '{workspace}', 'Buyer', id, now(), now() FROM made",
    )
    .await?;
    execute(
        &workspace,
        "INSERT INTO contacts (id, workspace_id, first_name, created_at, updated_at)
        SELECT uuidv7(), '{workspace}', 'Lead', now() - g * interval '1 week', now() FROM generate_series(1, 70) g",
    )
    .await?;

    let run = async |spec: serde_json::Value| -> serde_json::Value {
        let response = app
            .post("/reports/preview")
            .acting_as(&owner)
            .json(json!({ "spec": spec }))
            .await;
        response.assert_ok();
        response.json()
    };

    let by_company = run(json!({ "object": "contacts", "group_by": "company" })).await;
    assert_eq!(by_company["rows"].as_array().map(Vec::len), Some(25));
    assert_eq!(by_company["truncated"], true);
    assert_eq!(by_company["total"], 100.0);

    let weekly = run(json!({ "object": "contacts", "group_by": "week" })).await;
    let rows = weekly["rows"].as_array().expect("rows");
    assert_eq!(rows.len(), 60);
    assert_eq!(weekly["truncated"], true);
    assert_eq!(weekly["total"], 100.0);
    assert_eq!(rows[59]["value"], 30.0);
    assert!(rows[0]["label"].as_str() < rows[59]["label"].as_str());

    let rate = run(json!({ "object": "deals", "measure": "win_rate", "group_by": "owner" })).await;
    let average =
        run(json!({ "object": "deals", "measure": "average_value", "group_by": "owner", "chart": "number" })).await;
    assert_eq!(rate["total"], 50.0);
    assert_eq!(rate["truncated"], false);
    assert_eq!(average["total"], 200_000.0);
    Ok(())
}
