mod support;

use app::models::{Contact, Organization, Role};
use laravel::testing::prelude::*;
use support::{deal, member_of, organization, owner_with_workspace, path, reload};

#[laravel::test]
async fn organizations_are_listed_and_searched(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    organization(&workspace, "Kilimo Traders").await?;
    organization(&workspace, "Bahari Logistics").await?;

    app.get(path(&workspace, "/organizations?q=kilimo"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .component("organizations/Index")
        .has_count("organizations.data", 1)
        .equals("organizations.data.0.name", "Kilimo Traders");

    Ok(())
}

#[laravel::test]
async fn an_organization_page_shows_its_people_and_deals(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let customer = organization(&workspace, "Kilimo Traders").await?;
    let customer_id = customer.id.to_string();

    app.post(path(&workspace, "/contacts"))
        .acting_as(&owner)
        .form([
            ("first_name", "Amina"),
            ("last_name", "Otieno"),
            ("organization_id", customer_id.as_str()),
        ])
        .await
        .assert_redirect();

    app.get(path(&workspace, &format!("/organizations/{}", customer.id)))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .component("organizations/Show")
        .has_count("contacts", 1)
        .equals("contacts.0.first_name", "Amina")
        .has_count("deals", 0);

    Ok(())
}

#[laravel::test]
async fn owners_must_be_members_of_the_workspace(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let (stranger, _) = owner_with_workspace("Globex").await?;
    let stranger_id = stranger.id.to_string();

    app.post(path(&workspace, "/organizations"))
        .acting_as(&owner)
        .form([("name", "Kilimo Traders"), ("owner_id", stranger_id.as_str())])
        .await
        .assert_invalid(&["owner_id"]);

    let colleague = member_of(&workspace, Role::Member).await?;
    let colleague_id = colleague.id.to_string();

    app.post(path(&workspace, "/organizations"))
        .acting_as(&owner)
        .form([
            ("name", "Kilimo Traders"),
            ("owner_id", colleague_id.as_str()),
            ("country", "ke"),
        ])
        .await
        .assert_redirect();

    let created = reload(&workspace, async || {
        Organization::first_where(Organization::name.eq("Kilimo Traders")).await
    })
    .await?
    .expect("organization");
    assert_eq!(created.owner_id, Some(colleague.id));
    assert_eq!(created.country.as_deref(), Some("KE"));

    Ok(())
}

#[laravel::test]
async fn deleting_is_refused_while_open_deals_depend_on_it(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let customer = organization(&workspace, "Kilimo Traders").await?;
    let mut sold = deal(&workspace, &owner, "Payroll", 1_000, None).await?;

    reload(&workspace, async || {
        laravel::model::update!(sold {
            organization_id: customer.id
        })
        .await
    })
    .await?;

    app.delete(path(&workspace, &format!("/organizations/{}", customer.id)))
        .acting_as(&owner)
        .await
        .assert_invalid(&["organization"]);

    Ok(())
}

#[laravel::test]
async fn deleted_contacts_disappear_from_lists(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;

    app.post(path(&workspace, "/contacts"))
        .acting_as(&owner)
        .form([("first_name", "Amina"), ("email", "Amina@Example.com")])
        .await
        .assert_redirect();

    let contact = reload(&workspace, async || {
        Contact::first_where(Contact::first_name.eq("Amina")).await
    })
    .await?
    .expect("contact");
    assert_eq!(contact.email.as_deref(), Some("amina@example.com"));

    app.delete(path(&workspace, &format!("/contacts/{}", contact.id)))
        .acting_as(&owner)
        .await
        .assert_redirect();

    app.get(path(&workspace, "/contacts"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .component("contacts/Index")
        .has_count("contacts.data", 0);

    app.get(path(&workspace, &format!("/contacts/{}", contact.id)))
        .acting_as(&owner)
        .await
        .assert_not_found();

    Ok(())
}
