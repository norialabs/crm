mod support;

use laravel::testing::prelude::*;
use support::{deal, owner_with_workspace, partner, path, product};

#[laravel::test]
async fn the_dashboard_adds_up_the_pipeline(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let reseller = partner(&workspace, "Reseller Ltd", 1_000).await?;
    deal(&workspace, &owner, "Open one", 10_000, None).await?;
    let won = deal(&workspace, &owner, "Won one", 30_000, Some(reseller.id)).await?;

    app.post(path(&workspace, &format!("/deals/{}/outcome", won.id)))
        .acting_as(&owner)
        .form([("outcome", "won")])
        .await
        .assert_redirect();

    app.get(path(&workspace, ""))
        .acting_as(&owner)
        .await
        .assert_ok()
        .assert_inertia()
        .component("Dashboard")
        .equals("pipeline.open_deals", 1)
        .equals("pipeline.open_value_minor", 10_000)
        .equals("pipeline.weighted_value_minor", 1_000)
        .equals("this_month.won_deals", 1)
        .equals("this_month.won_value_minor", 30_000)
        .equals("commission_owed", 3_000)
        .equals("partners.0.won_value_minor", 30_000)
        .has_count("months", 1)
        .has_count("stages", 5);

    Ok(())
}

#[laravel::test]
async fn every_screen_renders_for_a_fresh_workspace(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let reseller = partner(&workspace, "Reseller Ltd", 1_000).await?;
    product(&workspace, "PAY", 1_000).await?;
    let sold = deal(&workspace, &owner, "Payroll", 1_000, Some(reseller.id)).await?;

    let screens = [
        ("", "Dashboard"),
        ("/deals", "deals/Index"),
        ("/deals?view=list", "deals/Index"),
        (&format!("/deals/{}", sold.id), "deals/Show"),
        ("/companies", "companies/Index"),
        ("/contacts", "contacts/Index"),
        ("/partners", "partners/Index"),
        (&format!("/partners/{}", reseller.id), "partners/Show"),
        ("/commissions", "commissions/Index"),
        ("/products", "products/Index"),
        ("/tasks", "tasks/Index"),
        ("/settings/workspace", "settings/Workspace"),
        ("/settings/pipelines", "settings/Pipelines"),
    ];

    for (rest, component) in screens {
        app.get(path(&workspace, rest))
            .acting_as(&owner)
            .await
            .assert_ok()
            .assert_inertia()
            .component(component)
            .equals("tenant.slug", workspace.slug.as_str())
            .has_count("seats", 1);
    }

    Ok(())
}

#[laravel::test]
async fn the_dashboard_shows_the_months_forecast_deals_at_risk_and_who_awaits_a_reply(
    app: Application,
) -> laravel::Result<()> {
    use app::models::{Channel, Contact, Message, MessageStatus, Role};
    use laravel::model::{create, update};
    use support::{contact, member_of, reload, set_visibility};

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let month = laravel::time::today();

    let mut committed = deal(&workspace, &owner, "Committed", 10_000, None).await?;
    let mut shaky = deal(&workspace, &owner, "Shaky", 8_000, None).await?;
    let mut healthy = deal(&workspace, &owner, "Healthy", 3_000, None).await?;
    reload(&workspace, async || {
        update!(committed {
            expected_close_on: month
        })
        .await?;
        update!(shaky {
            health_score: 35_i16,
            health_reasons: "No reply in 3 weeks"
        })
        .await?;
        update!(healthy { health_score: 85_i16 }).await
    })
    .await?;
    let won = deal(&workspace, &owner, "Won", 7_000, None).await?;
    let page = format!("/deals/{}", won.id);
    app.post(format!("{page}/outcome"))
        .acting_as(&owner)
        .from(&page)
        .form([("outcome", "won")])
        .await
        .assert_redirect_back();
    app.put(format!("/deals/{}/forecast", committed.id))
        .acting_as(&owner)
        .from("/forecast")
        .form([("category", "commit")])
        .await
        .assert_redirect_back();
    let owner_id = owner.id.to_string();
    let month_text = month.strftime("%Y-%m").to_string();
    app.put("/quotas")
        .acting_as(&owner)
        .from("/forecast")
        .form([
            ("user_id", owner_id.as_str()),
            ("month", month_text.as_str()),
            ("amount", "50000"),
        ])
        .await
        .assert_redirect_back();

    let mut waiting = contact(&workspace, "Achieng", None).await?;
    let answered = contact(&workspace, "Baraka", None).await?;
    reload(&workspace, async || update!(waiting { owner_id: owner.id }).await).await?;
    let message = async |person: &Contact, direction: &str, intent: Option<&str>, hours_ago: i64| {
        reload(&workspace, async || {
            create!(Message {
                workspace_id: workspace.id,
                channel: Channel::Email,
                direction,
                provider: "test",
                subject: "About the proposal",
                status: MessageStatus::Delivered,
                sent_at: laravel::now().minus(hours_ago.hours()).timestamp(),
                contact_id: person.id,
                ai_intent: intent.map(str::to_owned),
            })
            .await
        })
        .await
    };
    message(&waiting, "inbound", Some("buying"), 2).await?;
    message(&answered, "inbound", None, 3).await?;
    message(&answered, "outbound", None, 1).await?;

    app.get("/")
        .acting_as(&owner)
        .await
        .assert_ok()
        .assert_inertia()
        .equals("forecast.quota_minor", 50_000)
        .equals("forecast.won_minor", 7_000)
        .equals("forecast.commit_minor", 10_000)
        .has_count("at_risk", 1)
        .equals("at_risk.0.title", "Shaky")
        .equals("at_risk.0.reasons", "No reply in 3 weeks")
        .equals("inbox.awaiting", 1)
        .equals("inbox.buying", 1)
        .equals("inbox.oldest.0.contact", "Achieng");

    set_visibility(&workspace, "own").await?;
    app.get("/")
        .acting_as(&member)
        .await
        .assert_ok()
        .assert_inertia()
        .has_count("at_risk", 0)
        .equals("inbox.awaiting", 0);
    Ok(())
}
