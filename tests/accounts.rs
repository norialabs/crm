mod support;

use app::models::{Company, Contact, Role};
use laravel::testing::prelude::*;
use support::{company, contact, deal, member_of, owner_with_workspace, path, reload};

#[laravel::test]
async fn company_links_open_the_same_workspace_record(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let customer = company(&workspace, "Customer").await?;
    let (outsider, _) = owner_with_workspace("Outside").await?;
    app.get(format!("/companies/{}", customer.id))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .component("companies/Show")
        .equals("company.name", "Customer");
    app.get(format!("/companies/{}", customer.id))
        .acting_as(&outsider)
        .await
        .assert_not_found();
    Ok(())
}

#[laravel::test]
async fn companies_are_listed_and_searched(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    company(&workspace, "Kilimo Traders").await?;
    company(&workspace, "Bahari Logistics").await?;

    app.get(path(&workspace, "/companies?q=kilimo"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .component("companies/Index")
        .has_count("companies.data", 1)
        .equals("companies.data.0.name", "Kilimo Traders");

    Ok(())
}

#[laravel::test]
async fn an_company_page_shows_its_people_and_deals(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let customer = company(&workspace, "Kilimo Traders").await?;
    let customer_id = customer.id.to_string();

    app.post(path(&workspace, "/contacts"))
        .acting_as(&owner)
        .form([
            ("first_name", "Amina"),
            ("last_name", "Otieno"),
            ("company_id", customer_id.as_str()),
        ])
        .await
        .assert_redirect();

    app.get(path(&workspace, &format!("/companies/{}", customer.id)))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .component("companies/Show")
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

    app.post(path(&workspace, "/companies"))
        .acting_as(&owner)
        .form([("name", "Kilimo Traders"), ("owner_id", stranger_id.as_str())])
        .await
        .assert_invalid(&["owner_id"]);

    let colleague = member_of(&workspace, Role::Member).await?;
    let colleague_id = colleague.id.to_string();

    app.post(path(&workspace, "/companies"))
        .acting_as(&owner)
        .form([
            ("name", "Kilimo Traders"),
            ("owner_id", colleague_id.as_str()),
            ("country", "ke"),
        ])
        .await
        .assert_redirect();

    let created = reload(&workspace, async || {
        Company::first_where(Company::name.eq("Kilimo Traders")).await
    })
    .await?
    .expect("company");
    assert_eq!(created.owner_id, Some(colleague.id));
    assert_eq!(created.country.as_deref(), Some("KE"));

    Ok(())
}

#[laravel::test]
async fn deleting_is_refused_while_open_deals_depend_on_it(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let customer = company(&workspace, "Kilimo Traders").await?;
    let mut sold = deal(&workspace, &owner, "Payroll", 1_000, None).await?;

    reload(&workspace, async || {
        laravel::model::update!(sold {
            company_id: customer.id
        })
        .await
    })
    .await?;

    app.delete(path(&workspace, &format!("/companies/{}", customer.id)))
        .acting_as(&owner)
        .await
        .assert_invalid(&["company"]);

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

#[laravel::test]
async fn lists_sort_page_and_remember_their_size_in_their_links(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    for name in [
        "Bahari Logistics",
        "Kilimo Traders",
        "Amani Foods",
        "Zuri Hotels",
        "Mwanga Solar",
    ] {
        company(&workspace, name).await?;
    }

    app.get(path(&workspace, "/companies?sort=name&dir=desc&per_page=10"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("companies.data", 5)
        .equals("companies.data.0.name", "Zuri Hotels")
        .equals("companies.data.4.name", "Amani Foods")
        .equals("filters.sort", "name")
        .equals("filters.per_page", 10);

    app.get(path(&workspace, "/companies?sort=name&per_page=10&page=1"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("companies.data.0.name", "Amani Foods");

    app.get(path(&workspace, "/companies?sort=dropped_table&per_page=7"))
        .acting_as(&owner)
        .await
        .assert_ok()
        .assert_inertia()
        .has_count("companies.data", 5)
        .equals("companies.data.0.name", "Amani Foods");

    Ok(())
}

#[laravel::test]
async fn search_matches_every_word_across_columns(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let kilimo = company(&workspace, "Kilimo Traders").await?;
    let mut grace = contact(&workspace, "Grace", Some("grace@kilimo.co.ke")).await?;
    contact(&workspace, "Grace", None).await?;
    reload(&workspace, async || {
        laravel::model::update!(grace { company_id: kilimo.id }).await
    })
    .await?;

    app.get(path(&workspace, "/contacts?q=grace+kilimo"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("contacts.data", 1)
        .equals("contacts.data.0.id", grace.id.to_string());

    Ok(())
}

#[laravel::test]
async fn companies_with_no_deal_yet_can_be_listed_on_their_own(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let with_deal = company(&workspace, "Bahari Logistics").await?;
    company(&workspace, "Kilimo Traders").await?;
    let dropped = company(&workspace, "Amani Foods").await?;
    let mut sold = deal(&workspace, &owner, "Fleet tracking", 10_000, None).await?;
    let mut gone = deal(&workspace, &owner, "Old pitch", 5_000, None).await?;
    reload(&workspace, async || {
        laravel::model::update!(sold {
            company_id: with_deal.id
        })
        .await?;
        laravel::model::update!(gone {
            company_id: dropped.id,
            deleted_at: laravel::now()
        })
        .await
    })
    .await?;

    app.get(path(&workspace, "/companies?no_deal=true"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("companies.data", 2)
        .equals("companies.data.0.name", "Amani Foods")
        .equals("companies.data.1.name", "Kilimo Traders")
        .equals("filters.no_deal", true);

    Ok(())
}
