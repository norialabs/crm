mod support;

use app::models::{Commission, CommissionStatus, Deal, DealProduct, DealStageChange, DealStatus, PartnerProduct};
use laravel::model::create;
use laravel::testing::prelude::*;
use support::{deal, organization, owner_with_workspace, partner, path, product, reload, stages};

#[laravel::test]
async fn guests_are_sent_to_sign_in(app: Application) -> laravel::Result<()> {
    let (_, workspace) = owner_with_workspace("Acme").await?;

    app.get(path(&workspace, "/deals")).await.assert_redirect_to("/login");

    Ok(())
}

#[laravel::test]
async fn the_board_shows_open_deals_in_the_first_pipeline(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    deal(&workspace, &owner, "Payroll rollout", 12_000_000, None).await?;

    app.get(path(&workspace, "/deals"))
        .acting_as(&owner)
        .await
        .assert_ok()
        .assert_inertia()
        .component("deals/Index")
        .equals("view", "board")
        .has_count("deals", 1)
        .equals("deals.0.title", "Payroll rollout");

    Ok(())
}

#[laravel::test]
async fn creating_a_deal_records_where_it_opened(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let stage = stages(&workspace).await?.remove(1);
    let stage_id = stage.id.to_string();

    app.post(path(&workspace, "/deals"))
        .acting_as(&owner)
        .form([
            ("title", "Fleet tracking"),
            ("pipeline_stage_id", stage_id.as_str()),
            ("value", "1250.50"),
        ])
        .await
        .assert_redirect();

    let (deal, changes) = reload(&workspace, async || {
        let deal = Deal::first_where(Deal::title.eq("Fleet tracking"))
            .await?
            .expect("deal");
        let changes = DealStageChange::query()
            .filter(DealStageChange::deal_id.eq(deal.id))
            .get()
            .await?;
        Ok((deal, changes))
    })
    .await?;

    assert_eq!(deal.value_minor, 125_050);
    assert_eq!(deal.pipeline_stage_id, stage.id);
    assert_eq!(deal.owner_id, owner.id);
    assert_eq!(changes.len(), 1);
    assert_eq!(changes[0].from_stage_id, None);

    Ok(())
}

#[laravel::test]
async fn a_deal_cannot_point_at_another_workspaces_organization(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let (_, other) = owner_with_workspace("Globex").await?;
    let theirs = organization(&other, "Their customer").await?;
    let stage_id = stages(&workspace).await?.remove(0).id.to_string();
    let theirs_id = theirs.id.to_string();

    app.post(path(&workspace, "/deals"))
        .acting_as(&owner)
        .form([
            ("title", "Sneaky"),
            ("pipeline_stage_id", stage_id.as_str()),
            ("organization_id", theirs_id.as_str()),
        ])
        .await
        .assert_invalid(&["organization_id"]);

    let created = reload(&workspace, async || Deal::query().count().await).await?;
    assert_eq!(created, 0);

    Ok(())
}

#[laravel::test]
async fn another_workspaces_deal_is_not_found(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let (other_owner, other) = owner_with_workspace("Globex").await?;
    let theirs = deal(&other, &other_owner, "Their deal", 1_000, None).await?;

    app.get(path(&workspace, &format!("/deals/{}", theirs.id)))
        .acting_as(&owner)
        .await
        .assert_not_found();

    Ok(())
}

#[laravel::test]
async fn moving_a_deal_records_the_change(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let opened = deal(&workspace, &owner, "Payroll", 5_000, None).await?;
    let next = stages(&workspace).await?.remove(2);
    let next_id = next.id.to_string();

    app.put(path(&workspace, &format!("/deals/{}/stage", opened.id)))
        .acting_as(&owner)
        .form([("pipeline_stage_id", next_id.as_str())])
        .await
        .assert_redirect();

    let (moved, changes) = reload(&workspace, async || {
        let moved = Deal::find_or_fail(opened.id).await?;
        let changes = DealStageChange::query()
            .filter(DealStageChange::deal_id.eq(opened.id))
            .order_by(DealStageChange::id)
            .get()
            .await?;
        Ok((moved, changes))
    })
    .await?;

    assert_eq!(moved.pipeline_stage_id, next.id);
    assert_eq!(changes.len(), 2);
    assert_eq!(changes[1].from_stage_id, Some(opened.pipeline_stage_id));
    assert_eq!(changes[1].to_stage_id, next.id);

    Ok(())
}

#[laravel::test]
async fn a_closed_deal_must_be_reopened_before_it_moves(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let opened = deal(&workspace, &owner, "Payroll", 5_000, None).await?;
    let next_id = stages(&workspace).await?.remove(1).id.to_string();

    app.post(path(&workspace, &format!("/deals/{}/outcome", opened.id)))
        .acting_as(&owner)
        .form([("outcome", "lost"), ("lost_reason", "Price")])
        .await
        .assert_redirect();

    app.put(path(&workspace, &format!("/deals/{}/stage", opened.id)))
        .acting_as(&owner)
        .form([("pipeline_stage_id", next_id.as_str())])
        .await
        .assert_invalid(&["pipeline_stage_id"]);

    let lost = reload(&workspace, async || Deal::find_or_fail(opened.id).await).await?;
    assert_eq!(lost.status, DealStatus::Lost);
    assert_eq!(lost.lost_reason.as_deref(), Some("Price"));
    assert!(lost.closed_at.is_some());

    Ok(())
}

#[laravel::test]
async fn winning_a_partner_deal_accrues_commission_at_the_partner_rates(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let reseller = partner(&workspace, "Reseller Ltd", 1_000).await?;
    let payroll = product(&workspace, "PAY", 1_000_000).await?;
    let tracking = product(&workspace, "TRK", 500_000).await?;
    let sold = deal(&workspace, &owner, "Bundle", 0, Some(reseller.id)).await?;

    reload(&workspace, async || {
        create!(PartnerProduct {
            workspace_id: workspace.id,
            partner_id: reseller.id,
            product_id: tracking.id,
            commission_bps: 2_000,
        })
        .await
    })
    .await?;

    let payroll_id = payroll.id.to_string();
    let tracking_id = tracking.id.to_string();

    app.post(path(&workspace, &format!("/deals/{}/products", sold.id)))
        .acting_as(&owner)
        .form([("product_id", payroll_id.as_str()), ("quantity", "2")])
        .await
        .assert_redirect();

    app.post(path(&workspace, &format!("/deals/{}/products", sold.id)))
        .acting_as(&owner)
        .form([
            ("product_id", tracking_id.as_str()),
            ("quantity", "1"),
            ("discount_percent", "10"),
        ])
        .await
        .assert_redirect();

    app.post(path(&workspace, &format!("/deals/{}/outcome", sold.id)))
        .acting_as(&owner)
        .form([("outcome", "won")])
        .await
        .assert_redirect();

    let (won, commissions) = reload(&workspace, async || {
        let won = Deal::find_or_fail(sold.id).await?;
        let commissions = Commission::query()
            .filter(Commission::deal_id.eq(sold.id))
            .get()
            .await?;
        Ok((won, commissions))
    })
    .await?;

    assert_eq!(won.status, DealStatus::Won);
    assert_eq!(won.value_minor, 2_000_000 + 450_000);
    assert_eq!(commissions.len(), 1);
    assert_eq!(commissions[0].amount_minor, 200_000 + 90_000);
    assert_eq!(commissions[0].base_minor, won.value_minor);
    assert_eq!(commissions[0].status, CommissionStatus::Accrued);

    Ok(())
}

#[laravel::test]
async fn reopening_voids_unpaid_commission_and_winning_again_accrues_afresh(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let reseller = partner(&workspace, "Reseller Ltd", 1_500).await?;
    let sold = deal(&workspace, &owner, "Licences", 100_000, Some(reseller.id)).await?;
    let outcome = path(&workspace, &format!("/deals/{}/outcome", sold.id));

    app.post(&outcome)
        .acting_as(&owner)
        .form([("outcome", "won")])
        .await
        .assert_redirect();
    app.delete(&outcome).acting_as(&owner).await.assert_redirect();
    app.post(&outcome)
        .acting_as(&owner)
        .form([("outcome", "won")])
        .await
        .assert_redirect();

    let commissions = reload(&workspace, async || {
        Commission::query()
            .filter(Commission::deal_id.eq(sold.id))
            .order_by(Commission::id)
            .get()
            .await
    })
    .await?;

    assert_eq!(commissions.len(), 2);
    assert_eq!(commissions[0].status, CommissionStatus::Void);
    assert_eq!(commissions[1].status, CommissionStatus::Accrued);
    assert_eq!(commissions[1].amount_minor, 15_000);

    Ok(())
}

#[laravel::test]
async fn removing_the_last_line_keeps_the_value_it_had(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let item = product(&workspace, "PAY", 3_000).await?;
    let sold = deal(&workspace, &owner, "Payroll", 0, None).await?;
    let item_id = item.id.to_string();

    app.post(path(&workspace, &format!("/deals/{}/products", sold.id)))
        .acting_as(&owner)
        .form([
            ("product_id", item_id.as_str()),
            ("quantity", "3"),
            ("unit_price", "25"),
        ])
        .await
        .assert_redirect();

    let line = reload(&workspace, async || {
        DealProduct::first_where(DealProduct::deal_id.eq(sold.id)).await
    })
    .await?
    .expect("line");
    assert_eq!(line.unit_price_minor, 2_500);

    let valued = reload(&workspace, async || Deal::find_or_fail(sold.id).await).await?;
    assert_eq!(valued.value_minor, 7_500);

    app.delete(path(&workspace, &format!("/deals/{}/products/{}", sold.id, line.id)))
        .acting_as(&owner)
        .await
        .assert_redirect();

    let after = reload(&workspace, async || Deal::find_or_fail(sold.id).await).await?;
    assert_eq!(after.value_minor, 7_500);

    Ok(())
}

#[laravel::test]
async fn a_removed_line_is_kept_but_no_longer_counts_toward_the_value(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let payroll = product(&workspace, "PAY", 3_000).await?;
    let tracking = product(&workspace, "TRK", 1_000).await?;
    let sold = deal(&workspace, &owner, "Bundle", 0, None).await?;
    let lines = path(&workspace, &format!("/deals/{}/products", sold.id));

    for item in [&payroll, &tracking] {
        let item_id = item.id.to_string();

        app.post(&lines)
            .acting_as(&owner)
            .form([("product_id", item_id.as_str()), ("quantity", "1")])
            .await
            .assert_redirect();
    }

    let removed = reload(&workspace, async || {
        DealProduct::first_where(DealProduct::deal_id.eq(sold.id) & DealProduct::product_id.eq(tracking.id)).await
    })
    .await?
    .expect("line");

    app.delete(format!("{lines}/{}", removed.id))
        .acting_as(&owner)
        .await
        .assert_redirect();

    let (valued, kept) = reload(&workspace, async || {
        Ok((
            Deal::find_or_fail(sold.id).await?,
            DealProduct::find_or_fail(removed.id).await?,
        ))
    })
    .await?;
    assert_eq!(valued.value_minor, 3_000);
    assert!(kept.deleted_at.is_some());

    app.delete(format!("{lines}/{}", removed.id))
        .acting_as(&owner)
        .await
        .assert_not_found();

    Ok(())
}

#[laravel::test]
async fn deleting_a_won_deal_keeps_it_won_and_voids_unpaid_commission(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let reseller = partner(&workspace, "Reseller Ltd", 1_000).await?;
    let sold = deal(&workspace, &owner, "Licences", 100_000, Some(reseller.id)).await?;

    app.post(path(&workspace, &format!("/deals/{}/outcome", sold.id)))
        .acting_as(&owner)
        .form([("outcome", "won")])
        .await
        .assert_redirect();

    app.delete(path(&workspace, &format!("/deals/{}", sold.id)))
        .acting_as(&owner)
        .await
        .assert_redirect();

    let (deleted, commission) = reload(&workspace, async || {
        let deleted = Deal::find_or_fail(sold.id).await?;
        let commission = Commission::first_where(Commission::deal_id.eq(sold.id))
            .await?
            .expect("commission");
        Ok((deleted, commission))
    })
    .await?;

    assert_eq!(deleted.status, DealStatus::Won);
    assert!(deleted.deleted_at.is_some());
    assert_eq!(commission.status, CommissionStatus::Void);

    Ok(())
}
