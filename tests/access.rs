mod support;

use app::models::{Deal, DeliveryStatus, Role, Team, WebhookDelivery, WebhookEndpoint};
use app::webhooks;
use laravel::http::client;
use laravel::model::create;
use laravel::testing::prelude::*;
use support::{deal, member_of, owner_with_workspace, path, reload};

#[laravel::test]
async fn visibility_limits_record_reads_and_writes_to_the_selected_scope(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let teammate = member_of(&workspace, Role::Member).await?;
    let (outsider, _) = owner_with_workspace("Outside").await?;
    let own = deal(&workspace, &member, "Own deal", 100, None).await?;
    let team_deal = deal(&workspace, &teammate, "Team deal", 200, None).await?;
    let hidden = deal(&workspace, &owner, "Private deal", 300, None).await?;
    let settings = path(&workspace, "/settings/access");
    let visibility = path(&workspace, "/visibility");
    let teams = path(&workspace, "/teams");
    let hidden_path = path(&workspace, &format!("/deals/{}", hidden.id));
    let team_path = path(&workspace, &format!("/deals/{}", team_deal.id));
    let own_path = path(&workspace, &format!("/deals/{}", own.id));

    app.put(&visibility)
        .acting_as(&member)
        .json(json!({"visibility": "own"}))
        .await
        .assert_forbidden();
    app.put(&visibility)
        .acting_as(&owner)
        .header("referer", &settings)
        .json(json!({"visibility": "own"}))
        .await
        .assert_redirect_to(&settings);
    app.get(&own_path).acting_as(&member).await.assert_ok();
    app.get(&team_path).acting_as(&member).await.assert_not_found();
    app.post(format!("{hidden_path}/outcome"))
        .acting_as(&member)
        .json(json!({"outcome": "won"}))
        .await
        .assert_not_found();
    app.get(&hidden_path).acting_as(&owner).await.assert_ok();

    app.post(&teams)
        .acting_as(&owner)
        .header("referer", &settings)
        .json(json!({"name": "Sales", "member_ids": [outsider.id]}))
        .await
        .assert_invalid(&["member_ids"]);
    app.post(&teams)
        .acting_as(&owner)
        .header("referer", &settings)
        .json(json!({"name": "Sales", "member_ids": [member.id, teammate.id]}))
        .await
        .assert_redirect_to(&settings);
    app.get(&settings)
        .acting_as(&owner)
        .await
        .assert_inertia()
        .component("settings/Access")
        .has_count("teams", 1);
    let team = reload(&workspace, async || Team::first_where(Team::name.eq("Sales")).await)
        .await?
        .expect("team");
    let change_team = format!("{teams}/{}", team.id);
    app.put(&visibility)
        .acting_as(&owner)
        .header("referer", &settings)
        .json(json!({"visibility": "team"}))
        .await
        .assert_redirect_to(&settings);
    app.get(&team_path).acting_as(&member).await.assert_ok();
    app.get(&hidden_path).acting_as(&member).await.assert_not_found();
    app.put(&change_team)
        .acting_as(&owner)
        .header("referer", &settings)
        .json(json!({"name": "Account team", "member_ids": [member.id, owner.id]}))
        .await
        .assert_redirect_to(&settings);
    app.get(&team_path).acting_as(&member).await.assert_not_found();
    app.get(&hidden_path).acting_as(&member).await.assert_ok();
    app.delete(&change_team)
        .acting_as(&owner)
        .header("referer", &settings)
        .await
        .assert_redirect_to(&settings);
    app.get(&hidden_path).acting_as(&member).await.assert_not_found();
    let hidden = reload(&workspace, async || Deal::find_or_fail(hidden.id).await).await?;
    assert!(hidden.closed_at.is_none());
    Ok(())
}

#[laravel::test]
async fn webhooks_deliver_signed_events_and_record_the_outcome(_app: Application) -> laravel::Result<()> {
    let http = client::fake()
        .with("hooks.example.com/ok", 200)
        .with("hooks.example.com/down", 500);
    let (owner, workspace) = owner_with_workspace("Acme").await?;

    let ok = reload(&workspace, async || {
        create!(WebhookEndpoint {
            workspace_id: workspace.id,
            url: "https://hooks.example.com/ok",
            events: "deal.*",
            secret: "whsec_test",
            creator_id: owner.id,
        })
        .await
    })
    .await?;
    let down = reload(&workspace, async || {
        create!(WebhookEndpoint {
            workspace_id: workspace.id,
            url: "https://hooks.example.com/down",
            events: "deal.created",
            secret: "whsec_test",
            creator_id: owner.id,
        })
        .await
    })
    .await?;
    reload(&workspace, async || {
        create!(WebhookEndpoint {
            workspace_id: workspace.id,
            url: "https://hooks.example.com/ok",
            events: "contact.created",
            secret: "whsec_test",
            creator_id: owner.id,
        })
        .await
    })
    .await?;

    let created = deal(&workspace, &owner, "Payroll", 5_000, None).await?;

    http.assert_sent(|req| {
        if req.url() != "https://hooks.example.com/ok" || req.header("noria-event-type") != Some("deal.created") {
            return false;
        }
        let Some(sig_header) = req.header("noria-signature") else {
            return false;
        };
        let Some((timestamp, signature)) = sig_header.strip_prefix("t=").and_then(|rest| rest.split_once(",v1="))
        else {
            return false;
        };
        let body = String::from_utf8_lossy(req.body());
        let Ok(payload) = serde_json::from_str::<serde_json::Value>(&body) else {
            return false;
        };
        signature == webhooks::sign("whsec_test", timestamp, &body)
            && payload["record_id"] == created.id.to_string()
            && payload["data"]["title"] == "Payroll"
    });

    let deliveries = reload(&workspace, async || {
        WebhookDelivery::query()
            .filter(WebhookDelivery::workspace_id.eq(workspace.id))
            .get()
            .await
    })
    .await?;
    assert_eq!(deliveries.len(), 2);
    for delivery in deliveries {
        if delivery.webhook_endpoint_id == ok.id {
            assert_eq!(delivery.status, DeliveryStatus::Delivered);
        } else if delivery.webhook_endpoint_id == down.id {
            assert_ne!(delivery.status, DeliveryStatus::Delivered);
            assert_eq!(delivery.response_status, Some(500));
        }
    }
    Ok(())
}

#[laravel::test]
async fn webhook_settings_are_for_managers_and_show_the_secret_once(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let settings = path(&workspace, "/settings/access");
    let webhooks_url = path(&workspace, "/webhooks");
    let form = json!({
        "url": "https://hooks.example.com/crm",
        "events": ["deal.won", "contact.created"],
    });

    app.post(&webhooks_url)
        .acting_as(&member)
        .json(&form)
        .await
        .assert_forbidden();
    app.post(&webhooks_url)
        .acting_as(&owner)
        .header("referer", &settings)
        .json(json!({"url": "https://x.example.com", "events": ["nope"]}))
        .await
        .assert_invalid(&["events.0"]);
    app.post(&webhooks_url)
        .acting_as(&owner)
        .header("referer", &settings)
        .json(&form)
        .await
        .assert_redirect_to(&settings);

    app.get(&settings)
        .acting_as(&owner)
        .await
        .assert_inertia()
        .component("settings/Access")
        .has_count("webhooks", 1)
        .equals("webhooks.0.events", "deal.won,contact.created")
        .missing("webhooks.0.secret");

    let hook = reload(&workspace, async || {
        WebhookEndpoint::query()
            .filter(WebhookEndpoint::workspace_id.eq(workspace.id))
            .first_or_fail()
            .await
    })
    .await?;
    let hook_url = format!("{webhooks_url}/{}", hook.id);
    app.put(&hook_url)
        .acting_as(&owner)
        .header("referer", &settings)
        .json(json!({
            "url": "https://hooks.example.com/crm-v2",
            "events": ["deal.won"],
            "active": false,
        }))
        .await
        .assert_redirect_to(&settings);
    let updated = reload(&workspace, async || WebhookEndpoint::find_or_fail(hook.id).await).await?;
    assert_eq!(updated.url, "https://hooks.example.com/crm-v2");
    assert!(updated.disabled_at.is_some());

    app.delete(&hook_url)
        .acting_as(&owner)
        .header("referer", &settings)
        .await
        .assert_redirect_to(&settings);
    app.get(&settings)
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("webhooks", 0);
    Ok(())
}

#[laravel::test]
async fn failed_webhook_delivery_is_retried_by_a_manager(app: Application) -> laravel::Result<()> {
    let http = client::fake().with("hooks.example.com/flaky", client::sequence().push(500).push(200));
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let (outsider, _) = owner_with_workspace("Other").await?;
    let settings = path(&workspace, "/settings/access");

    reload(&workspace, async || {
        create!(WebhookEndpoint {
            workspace_id: workspace.id,
            url: "https://hooks.example.com/flaky",
            events: "deal.created",
            secret: "whsec_test",
            creator_id: owner.id,
        })
        .await
    })
    .await?;

    deal(&workspace, &owner, "Payroll", 5_000, None).await?;
    let failed = reload(&workspace, async || {
        WebhookDelivery::query()
            .filter(WebhookDelivery::workspace_id.eq(workspace.id))
            .first_or_fail()
            .await
    })
    .await?;
    assert_ne!(failed.status, DeliveryStatus::Delivered);
    let retry = path(&workspace, &format!("/webhook-deliveries/{}/retry", failed.id));

    app.post(&retry).acting_as(&member).await.assert_forbidden();
    app.post(&retry).acting_as(&outsider).await.assert_not_found();
    app.post(&retry)
        .acting_as(&owner)
        .header("referer", &settings)
        .await
        .assert_redirect_to(&settings);

    let retried = reload(&workspace, async || WebhookDelivery::find_or_fail(failed.id).await).await?;
    assert_eq!(retried.status, DeliveryStatus::Delivered);
    http.assert_sent_count(2);

    app.post(&retry)
        .acting_as(&owner)
        .header("referer", &settings)
        .await
        .assert_invalid(&["delivery"]);
    http.assert_sent_count(2);
    Ok(())
}
