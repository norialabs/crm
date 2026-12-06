mod support;

use app::models::{Commission, CommissionStatus, Partner, PartnerProduct, Role};
use laravel::model::update;
use laravel::testing::prelude::*;
use support::{deal, member_of, owner_with_workspace, partner, path, product, reload};

#[laravel::test]
async fn a_partner_rate_is_entered_as_a_percentage(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    support::enable_partners(&workspace).await?;

    app.post(path(&workspace, "/partners"))
        .acting_as(&owner)
        .form([
            ("name", "Reseller Ltd"),
            ("status", "active"),
            ("commission_percent", "12.5"),
        ])
        .await
        .assert_redirect();

    let created = reload(&workspace, async || {
        Partner::first_where(Partner::name.eq("Reseller Ltd")).await
    })
    .await?;
    assert_eq!(created.expect("partner").commission_bps, 1_250);

    app.post(path(&workspace, "/partners"))
        .acting_as(&owner)
        .form([("name", "Greedy"), ("status", "active"), ("commission_percent", "101")])
        .await
        .assert_invalid(&["commission_percent"]);

    Ok(())
}

#[laravel::test]
async fn the_partner_page_shows_what_they_brought_in(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let reseller = partner(&workspace, "Reseller Ltd", 1_000).await?;
    deal(&workspace, &owner, "Through the reseller", 40_000, Some(reseller.id)).await?;
    deal(&workspace, &owner, "Direct", 99_000, None).await?;

    app.get(path(&workspace, &format!("/partners/{}", reseller.id)))
        .acting_as(&owner)
        .await
        .assert_ok()
        .assert_inertia()
        .component("partners/Show")
        .has_count("deals", 1)
        .equals("figures.open_value_minor", 40_000)
        .equals("figures.open_deals", 1);

    app.get(path(&workspace, "/partners"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .component("partners/Index")
        .has_count("partners.data", 1)
        .equals("partners.data.0.figures.open_value_minor", 40_000);

    Ok(())
}

#[laravel::test]
async fn commissions_move_from_accrued_to_approved_to_paid(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let reseller = partner(&workspace, "Reseller Ltd", 1_000).await?;
    let sold = deal(&workspace, &owner, "Licences", 50_000, Some(reseller.id)).await?;

    app.post(path(&workspace, &format!("/deals/{}/outcome", sold.id)))
        .acting_as(&owner)
        .form([("outcome", "won")])
        .await
        .assert_redirect();

    let commission = reload(&workspace, async || {
        Commission::first_where(Commission::deal_id.eq(sold.id)).await
    })
    .await?
    .expect("commission");
    let url = path(&workspace, &format!("/commissions/{}", commission.id));

    app.put(&url)
        .acting_as(&owner)
        .form([("status", "approved")])
        .await
        .assert_redirect();
    app.put(&url)
        .acting_as(&owner)
        .form([("status", "paid"), ("reference", "MPESA-QX12")])
        .await
        .assert_redirect();
    app.put(&url)
        .acting_as(&owner)
        .form([("status", "void")])
        .await
        .assert_invalid(&["status"]);

    let paid = reload(&workspace, async || Commission::find_or_fail(commission.id).await).await?;
    assert_eq!(paid.status, CommissionStatus::Paid);
    assert_eq!(paid.reference.as_deref(), Some("MPESA-QX12"));
    assert!(paid.approved_at.is_some() && paid.paid_at.is_some());

    Ok(())
}

#[laravel::test]
async fn members_cannot_settle_commissions(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let seller = member_of(&workspace, Role::Member).await?;
    let reseller = partner(&workspace, "Reseller Ltd", 1_000).await?;
    let sold = deal(&workspace, &owner, "Licences", 50_000, Some(reseller.id)).await?;

    app.post(path(&workspace, &format!("/deals/{}/outcome", sold.id)))
        .acting_as(&seller)
        .form([("outcome", "won")])
        .await
        .assert_redirect();

    let commission = reload(&workspace, async || {
        Commission::first_where(Commission::deal_id.eq(sold.id)).await
    })
    .await?
    .expect("commission");

    app.put(path(&workspace, &format!("/commissions/{}", commission.id)))
        .acting_as(&seller)
        .form([("status", "paid")])
        .await
        .assert_forbidden();

    Ok(())
}

#[laravel::test]
async fn a_written_commission_amount_cannot_be_changed(_app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let reseller = partner(&workspace, "Reseller Ltd", 1_000).await?;
    let sold = deal(&workspace, &owner, "Licences", 50_000, Some(reseller.id)).await?;

    let attempt = reload(&workspace, async || {
        let commission = app::actions::deals::accrue_commission(&sold)
            .await?
            .expect("commission");
        let mut commission = commission;
        update!(commission { amount_minor: 1 }).await
    })
    .await;

    let error = attempt.expect_err("the trigger refuses the change").to_string();
    assert!(error.contains("commission amounts are immutable"), "{error}");

    Ok(())
}

#[laravel::test]
async fn a_partner_with_open_deals_cannot_be_deleted(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let reseller = partner(&workspace, "Reseller Ltd", 1_000).await?;
    deal(&workspace, &owner, "Licences", 50_000, Some(reseller.id)).await?;

    app.delete(path(&workspace, &format!("/partners/{}", reseller.id)))
        .acting_as(&owner)
        .await
        .assert_invalid(&["partner"]);

    Ok(())
}

#[laravel::test]
async fn a_product_is_authorized_once_per_partner(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let reseller = partner(&workspace, "Reseller Ltd", 1_000).await?;
    let item = product(&workspace, "PAY", 1_000).await?;
    let page = path(&workspace, &format!("/partners/{}", reseller.id));
    let products = format!("{page}/products");
    let item_id = item.id.to_string();

    app.post(&products)
        .acting_as(&owner)
        .from(&page)
        .form([("product_id", item_id.as_str()), ("commission_percent", "20")])
        .await
        .assert_redirect_back_without_errors();
    app.post(&products)
        .acting_as(&owner)
        .from(&page)
        .form([("product_id", item_id.as_str())])
        .await
        .assert_invalid(&["product_id"]);

    let authorized = reload(&workspace, async || PartnerProduct::query().get().await).await?;
    assert_eq!(authorized.len(), 1);
    assert_eq!(authorized[0].commission_bps, Some(2_000));
    Ok(())
}

#[laravel::test]
async fn a_removed_product_is_kept_and_can_be_authorized_again(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let reseller = partner(&workspace, "Reseller Ltd", 1_000).await?;
    let item = product(&workspace, "PAY", 1_000).await?;
    let page = path(&workspace, &format!("/partners/{}", reseller.id));
    let products = format!("{page}/products");
    let item_id = item.id.to_string();

    app.post(&products)
        .acting_as(&owner)
        .from(&page)
        .form([("product_id", item_id.as_str()), ("commission_percent", "20")])
        .await
        .assert_redirect_back_without_errors();
    let first = reload(&workspace, async || PartnerProduct::query().first_or_fail().await).await?;

    app.delete(format!("{products}/{}", first.id))
        .acting_as(&owner)
        .from(&page)
        .await
        .assert_redirect_back_without_errors();
    app.get(&page)
        .acting_as(&owner)
        .await
        .assert_inertia()
        .component("partners/Show")
        .has_count("authorized", 0);
    app.post(&products)
        .acting_as(&owner)
        .from(&page)
        .form([("product_id", item_id.as_str())])
        .await
        .assert_redirect_back_without_errors();

    let authorized = reload(&workspace, async || {
        PartnerProduct::query().order_by(PartnerProduct::id).get().await
    })
    .await?;
    assert_eq!(authorized.len(), 2);
    assert!(authorized[0].deleted_at.is_some());
    assert!(authorized[1].deleted_at.is_none());
    assert!(authorized[1].commission_bps.is_none());
    Ok(())
}
