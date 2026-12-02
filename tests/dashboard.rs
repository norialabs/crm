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
        ("/organizations", "organizations/Index"),
        ("/contacts", "contacts/Index"),
        ("/partners", "partners/Index"),
        (&format!("/partners/{}", reseller.id), "partners/Show"),
        ("/commissions", "commissions/Index"),
        ("/products", "products/Index"),
        ("/activities", "activities/Index"),
        ("/settings", "settings/Workspace"),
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
