mod support;

use app::models::Product;
use laravel::testing::prelude::*;
use support::{owner_with_workspace, path, product, reload};

#[laravel::test]
async fn product_codes_are_unique_within_a_workspace(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let (other_owner, other) = owner_with_workspace("Globex").await?;
    product(&workspace, "PAY", 1_000).await?;

    app.post(path(&workspace, "/products"))
        .acting_as(&owner)
        .form([
            ("name", "Payroll again"),
            ("code", "pay"),
            ("price", "10"),
            ("billing_period", "monthly"),
        ])
        .await
        .assert_invalid(&["code"]);

    app.post(path(&other, "/products"))
        .acting_as(&other_owner)
        .form([
            ("name", "Payroll"),
            ("code", "pay"),
            ("price", "1500.75"),
            ("billing_period", "yearly"),
        ])
        .await
        .assert_redirect();

    let theirs = reload(&other, async || Product::first_where(Product::code.eq("PAY")).await)
        .await?
        .expect("product");
    assert_eq!(theirs.price_minor, 1_501);

    Ok(())
}

#[laravel::test]
async fn fractional_shillings_round_to_the_currency_unit(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;

    app.post(path(&workspace, "/products"))
        .acting_as(&owner)
        .form([
            ("name", "Payroll"),
            ("code", "PAY"),
            ("price", "10.005"),
            ("billing_period", "monthly"),
        ])
        .await
        .assert_redirect();
    let price = reload(&workspace, async || Product::first_where(Product::code.eq("PAY")).await).await?;
    assert_eq!(price.expect("product").price_minor, 10);

    Ok(())
}

#[laravel::test]
async fn archiving_toggles(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let item = product(&workspace, "PAY", 1_000).await?;
    let url = path(&workspace, &format!("/products/{}", item.id));

    app.delete(&url).acting_as(&owner).await.assert_redirect();
    let archived = reload(&workspace, async || Product::find_or_fail(item.id).await).await?;
    assert!(archived.archived_at.is_some());

    app.delete(&url).acting_as(&owner).await.assert_redirect();
    let restored = reload(&workspace, async || Product::find_or_fail(item.id).await).await?;
    assert!(restored.archived_at.is_none());

    Ok(())
}

#[laravel::test]
async fn shilling_prices_round_to_the_nearest_shilling(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;

    app.post(path(&workspace, "/products"))
        .acting_as(&owner)
        .from(&path(&workspace, "/products"))
        .form([
            ("name", "Payroll"),
            ("code", "PAY"),
            ("price", "2499.50"),
            ("billing_period", "monthly"),
        ])
        .await
        .assert_redirect_back_without_errors();

    let created = reload(&workspace, async || {
        app::models::Product::query()
            .filter(app::models::Product::code.eq("PAY"))
            .first_or_fail()
            .await
    })
    .await?;
    assert_eq!(created.price_minor, 2_500);
    Ok(())
}
