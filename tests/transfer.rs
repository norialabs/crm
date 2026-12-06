mod support;

use app::models::{
    Activity, Commission, CommissionStatus, Company, Contact, Deal, DealStatus, Import, Object, ObjectType, Partner,
    Product, Role, User, Workspace,
};
use laravel::http::client::Attachment;
use laravel::testing::prelude::*;
use serde_json::Value;
use support::{company, deal, member_of, owner_with_workspace, partner, path, product, reload};

async fn upload(app: &Application, owner: &User, workspace: &Workspace, kind: &str, name: &str, body: &[u8]) -> String {
    let response = app
        .post(path(workspace, &format!("/import/{kind}")))
        .acting_as(owner)
        .attach("file", Attachment::from_data(body.to_vec(), name))
        .await;
    response.assert_redirect();

    response.header("location").expect("a review page").to_owned()
}

fn rows(cells: &[&[(&str, &str)]]) -> Value {
    Value::Array(
        cells
            .iter()
            .map(|row| {
                Value::Object(
                    row.iter()
                        .map(|(key, value)| ((*key).to_owned(), Value::from(*value)))
                        .collect(),
                )
            })
            .collect(),
    )
}

#[laravel::test]
async fn an_uploaded_csv_opens_a_review_with_its_columns_matched(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;

    let review = upload(
        &app,
        &owner,
        &workspace,
        "companies",
        "accounts.csv",
        b"Company,E-mail,Town,Favourite colour\nTumaini Academy,office@tumaini.ac.ke,Nairobi,Blue\n",
    )
    .await;

    app.get(&review)
        .acting_as(&owner)
        .await
        .assert_inertia()
        .component("imports/Review")
        .equals("file_name", "accounts.csv")
        .has_count("rows", 1)
        .equals("rows.0.0", "Tumaini Academy")
        .equals("mapping.name", 0)
        .equals("mapping.email", 1)
        .equals("mapping.city", 2)
        .equals("mapping.website", Value::Null);

    Ok(())
}

#[laravel::test]
async fn files_that_cannot_be_read_are_refused_at_upload(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;

    app.post(path(&workspace, "/import/companies"))
        .acting_as(&owner)
        .attach("file", Attachment::from_data(b"Name\n".to_vec(), "empty.csv"))
        .await
        .assert_invalid(&["file"]);

    app.post(path(&workspace, "/import/companies"))
        .acting_as(&owner)
        .attach("file", Attachment::from_data(b"%PDF-1.4".to_vec(), "accounts.pdf"))
        .await
        .assert_invalid(&["file"]);

    app.get(path(&workspace, "/import/commissions"))
        .acting_as(&owner)
        .await
        .assert_not_found();

    Ok(())
}

#[laravel::test]
async fn the_check_flags_bad_cells_and_says_what_each_row_will_do(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    company(&workspace, "Tumaini Academy").await?;
    let review = upload(&app, &owner, &workspace, "companies", "a.csv", b"Name\nx\ny\nz\nw\n").await;

    let body = json!({
        "mode": "update",
        "rows": rows(&[
            &[("name", "Tumaini Academy"), ("city", "Nakuru")],
            &[("name", "Globex"), ("email", "not-an-email"), ("owner", "nobody@example.com")],
            &[("name", "Initech"), ("country", "KE"), ("owner", owner.email.as_str())],
            &[("name", "Ignored"), ("_skip", "1")],
        ]),
    });

    app.post(format!("{review}/check"))
        .acting_as(&owner)
        .json(body)
        .await
        .assert_ok()
        .assert_json(json!({
            "counts": { "new": 1, "update": 1, "skip": 1, "issue": 1 },
            "rows": [
                { "outcome": "update" },
                { "outcome": "issue", "issues": {
                    "email": "Not a valid email address.",
                    "owner": "No member called nobody@example.com."
                } },
                { "outcome": "new", "issues": {} },
                { "outcome": "skip" },
            ],
        }));

    Ok(())
}

#[laravel::test]
async fn importing_creates_new_records_and_updates_or_skips_matches(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let existing = company(&workspace, "Tumaini Academy").await?;
    let review = upload(&app, &owner, &workspace, "companies", "a.csv", b"Name\nx\ny\n").await;
    let cells = rows(&[
        &[
            ("name", "tumaini academy"),
            ("city", "Nakuru"),
            ("website", "tumaini.ac.ke"),
        ],
        &[
            ("name", "Globex"),
            ("phone", "+254 (712) 345-678"),
            ("owner", owner.name.as_str()),
        ],
    ]);

    app.post(&review)
        .acting_as(&owner)
        .json(json!({ "mode": "skip", "rows": cells.clone() }))
        .await
        .assert_redirect_to(path(&workspace, "/companies"));

    let (skipped, globex, import) = reload(&workspace, async || {
        Ok((
            Company::find_or_fail(existing.id).await?,
            Company::first_where(Company::name.eq("Globex")).await?.expect("globex"),
            Import::query().first_or_fail().await?,
        ))
    })
    .await?;
    assert_eq!(skipped.city, None);
    assert_eq!(globex.phone.as_deref(), Some("+254 712 345678"));
    assert_eq!(globex.owner_id, Some(owner.id));
    assert_eq!(globex.import_id, Some(import.id));
    assert_eq!(
        (import.created_count, import.updated_count, import.skipped_count),
        (1, 0, 1)
    );

    let review = upload(&app, &owner, &workspace, "companies", "b.csv", b"Name\nx\n").await;
    app.post(&review)
        .acting_as(&owner)
        .json(json!({ "mode": "update", "rows": rows(&[&[("name", "TUMAINI ACADEMY"), ("city", "Nakuru"), ("website", "tumaini.ac.ke")]]) }))
        .await
        .assert_redirect();

    let updated = reload(&workspace, async || Company::find_or_fail(existing.id).await).await?;
    assert_eq!(updated.name, "Tumaini Academy");
    assert_eq!(updated.city.as_deref(), Some("Nakuru"));
    assert_eq!(updated.website.as_deref(), Some("https://tumaini.ac.ke"));
    assert_eq!(updated.import_id, None);

    Ok(())
}

#[laravel::test]
async fn an_import_with_flagged_rows_saves_nothing(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let review = upload(&app, &owner, &workspace, "companies", "a.csv", b"Name\nx\ny\n").await;

    app.post(&review)
        .acting_as(&owner)
        .json(json!({ "rows": rows(&[&[("name", "Globex")], &[("name", "")]]) }))
        .await
        .assert_invalid(&["rows"]);

    assert_eq!(reload(&workspace, async || Company::query().count().await).await?, 0);
    assert_eq!(reload(&workspace, async || Import::query().count().await).await?, 0);

    Ok(())
}

#[laravel::test]
async fn the_same_record_twice_in_one_file_is_flagged(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let review = upload(&app, &owner, &workspace, "products", "p.csv", b"Code\nx\ny\n").await;

    app.post(format!("{review}/check"))
        .acting_as(&owner)
        .json(json!({ "rows": rows(&[
            &[("name", "Tills"), ("code", "till")],
            &[("name", "Tills again"), ("code", "TILL")],
        ]) }))
        .await
        .assert_json_path("rows.1.issues.code", "Same as row 1. Keep one of them.");

    Ok(())
}

#[laravel::test]
async fn contacts_and_deals_link_to_existing_records_by_name(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let school = company(&workspace, "Tumaini Academy").await?;
    let reseller = partner(&workspace, "Lakeside Tech", 1_000).await?;

    let review = upload(&app, &owner, &workspace, "contacts", "c.csv", b"First\nx\ny\n").await;
    app.post(&review)
        .acting_as(&owner)
        .json(json!({ "rows": rows(&[
            &[("first_name", "Amina"), ("last_name", "Wekesa"), ("email", "Amina@Tumaini.ac.ke"), ("company", "tumaini academy")],
            &[("first_name", "Otieno"), ("partner", "Lakeside Tech")],
        ]) }))
        .await
        .assert_redirect();

    let amina = reload(&workspace, async || {
        Contact::first_where(Contact::first_name.eq("Amina")).await
    })
    .await?
    .expect("amina");
    assert_eq!(amina.email.as_deref(), Some("amina@tumaini.ac.ke"));
    assert_eq!(amina.company_id, Some(school.id));

    let review = upload(&app, &owner, &workspace, "deals", "d.csv", b"Title\nx\ny\n").await;
    app.post(&review)
        .acting_as(&owner)
        .json(json!({ "rows": rows(&[
            &[("title", "Second campus"), ("stage", "Proposal"), ("value", "Ksh 120,000"), ("company", "Tumaini Academy"),
              ("contact", "amina@tumaini.ac.ke"), ("expected_close_on", "30/06/2026")],
            &[("title", "Old licence"), ("status", "Won"), ("closed_on", "2026-01-15"), ("value", "50000"), ("partner", "Lakeside Tech")],
        ]) }))
        .await
        .assert_redirect_to(path(&workspace, "/deals?view=list"));

    let (open, won, commission) = reload(&workspace, async || {
        Ok((
            Deal::first_where(Deal::title.eq("Second campus")).await?.expect("open"),
            Deal::first_where(Deal::title.eq("Old licence")).await?.expect("won"),
            Commission::first_where(Commission::partner_id.eq(reseller.id)).await?,
        ))
    })
    .await?;
    assert_eq!(open.value_minor, 120_000);
    assert_eq!(open.contact_id, Some(amina.id));
    assert_eq!(open.owner_id, owner.id);
    assert_eq!(
        open.expected_close_on.map(|date| date.to_string()).as_deref(),
        Some("2026-06-30")
    );
    assert_eq!(won.status, DealStatus::Won);
    assert_eq!(
        won.closed_at
            .map(|at| at.in_tz("Africa/Nairobi").unwrap().date().to_string())
            .as_deref(),
        Some("2026-01-15")
    );
    let commission = commission.expect("commission accrued for the partner's won deal");
    assert_eq!(commission.amount_minor, 5_000);

    Ok(())
}

#[laravel::test]
async fn tasks_need_a_due_date_and_get_an_assignee(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let review = upload(&app, &owner, &workspace, "timeline", "t.csv", b"Type\nx\ny\n").await;

    app.post(format!("{review}/check"))
        .acting_as(&owner)
        .json(json!({ "rows": rows(&[&[("kind", "Task"), ("subject", "Call back")]]) }))
        .await
        .assert_json_path("rows.0.issues.due_at", "Tasks need a due date.");

    app.post(&review)
        .acting_as(&owner)
        .json(json!({ "rows": rows(&[
            &[("kind", "task"), ("subject", "Call back"), ("due_at", "2026-06-02 10:00")],
            &[("kind", "Note"), ("subject", "Met at the expo")],
        ]) }))
        .await
        .assert_redirect();

    let (task, note) = reload(&workspace, async || {
        Ok((
            Activity::first_where(Activity::subject.eq("Call back"))
                .await?
                .expect("task"),
            Activity::first_where(Activity::subject.eq("Met at the expo"))
                .await?
                .expect("note"),
        ))
    })
    .await?;
    assert_eq!(task.assignee_id, Some(owner.id));
    assert!(task.completed_at.is_none());
    assert_eq!(
        task.due_at
            .unwrap()
            .in_tz("Africa/Nairobi")
            .unwrap()
            .strftime("%Y-%m-%d %H:%M")
            .to_string(),
        "2026-06-02 10:00"
    );
    assert!(note.completed_at.is_some());

    Ok(())
}

#[laravel::test]
async fn excel_and_json_files_import_like_csv(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;

    let workbook = app::transfer::write(
        app::transfer::Format::Xlsx,
        &["Product", "SKU", "List price", "Billing"],
        vec![vec![
            json!("SchoolTrack"),
            json!("school"),
            json!(120000),
            json!("Yearly"),
        ]],
    )?;
    let review = upload(&app, &owner, &workspace, "products", "catalogue.xlsx", &workbook).await;
    app.get(&review)
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("rows.0.2", "120000")
        .equals("mapping.price", 2)
        .equals("mapping.billing_period", 3);

    let review = upload(
        &app,
        &owner,
        &workspace,
        "partners",
        "partners.json",
        br#"{"partners": [{"name": "Lakeside Tech", "commission rate": 12.5, "status": "active"}]}"#,
    )
    .await;
    app.get(&review)
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("rows.0.1", "12.5")
        .equals("mapping.commission", 1)
        .equals("mapping.status", 2);

    Ok(())
}

#[laravel::test]
async fn a_draft_belongs_to_its_workspace(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let (stranger, elsewhere) = owner_with_workspace("Globex").await?;
    let review = upload(&app, &owner, &workspace, "companies", "a.csv", b"Name\nx\n").await;
    let draft = review.rsplit('/').next().unwrap();

    app.get(path(&elsewhere, &format!("/import/companies/{draft}")))
        .acting_as(&stranger)
        .await
        .assert_not_found();

    app.get(path(&workspace, &format!("/import/contacts/{draft}")))
        .acting_as(&owner)
        .await
        .assert_not_found();

    Ok(())
}

#[laravel::test]
async fn undo_removes_what_an_import_created_but_keeps_records_now_in_use(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let existing = company(&workspace, "Tumaini Academy").await?;

    let review = upload(&app, &owner, &workspace, "companies", "a.csv", b"Name\nx\ny\nz\n").await;
    app.post(&review)
        .acting_as(&owner)
        .json(json!({ "rows": rows(&[
            &[("name", "Globex")],
            &[("name", "Initech")],
            &[("name", "Tumaini Academy"), ("city", "Nakuru")],
        ]) }))
        .await
        .assert_redirect();

    let review = upload(&app, &owner, &workspace, "products", "p.csv", b"Code\nx\n").await;
    app.post(&review)
        .acting_as(&owner)
        .json(json!({ "rows": rows(&[&[("name", "Tills"), ("code", "TILL"), ("price", "2500")]]) }))
        .await
        .assert_redirect();

    let (initech, companies_import, products_import) = reload(&workspace, async || {
        Ok((
            Company::first_where(Company::name.eq("Initech"))
                .await?
                .expect("initech"),
            Import::first_where(Import::file_name.eq("a.csv"))
                .await?
                .expect("import"),
            Import::first_where(Import::file_name.eq("p.csv"))
                .await?
                .expect("import"),
        ))
    })
    .await?;
    let in_use = deal(&workspace, &owner, "Initech rollout", 1_000, None).await?;
    reload(&workspace, async || {
        let mut in_use = in_use.clone();
        laravel::model::update!(in_use { company_id: initech.id }).await
    })
    .await?;

    app.get(path(&workspace, "/settings/imports"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .component("settings/Imports")
        .has_count("imports", 2)
        .equals("imports.1.can_undo", true);

    app.delete(path(&workspace, &format!("/imports/{}", companies_import.id)))
        .acting_as(&owner)
        .await
        .assert_redirect();
    app.delete(path(&workspace, &format!("/imports/{}", products_import.id)))
        .acting_as(&owner)
        .await
        .assert_redirect();

    let (live, kept, untouched, tills, undone) = reload(&workspace, async || {
        Ok((
            Company::query().filter(Company::is_live()).count().await?,
            Company::find_or_fail(initech.id).await?,
            Company::find_or_fail(existing.id).await?,
            Product::first_where(Product::code.eq("TILL")).await?.expect("tills"),
            Import::find_or_fail(companies_import.id).await?,
        ))
    })
    .await?;
    assert_eq!(live, 2);
    assert!(kept.deleted_at.is_none());
    assert_eq!(untouched.city.as_deref(), Some("Nakuru"));
    assert!(untouched.deleted_at.is_none());
    assert!(tills.archived_at.is_some());
    assert!(undone.undone_at.is_some());

    Ok(())
}

#[laravel::test]
async fn only_the_importer_or_a_manager_can_undo(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let seller = member_of(&workspace, Role::Member).await?;
    let colleague = member_of(&workspace, Role::Member).await?;

    let review = upload(&app, &seller, &workspace, "companies", "a.csv", b"Name\nx\n").await;
    app.post(&review)
        .acting_as(&seller)
        .json(json!({ "rows": rows(&[&[("name", "Globex")]]) }))
        .await
        .assert_redirect();
    let import = reload(&workspace, async || Import::query().first_or_fail().await).await?;
    let undo = path(&workspace, &format!("/imports/{}", import.id));

    app.delete(&undo).acting_as(&colleague).await.assert_forbidden();
    app.delete(&undo).acting_as(&owner).await.assert_redirect();

    Ok(())
}

#[laravel::test]
async fn an_undone_won_deal_voids_its_unpaid_commission(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    partner(&workspace, "Lakeside Tech", 1_000).await?;
    let review = upload(&app, &owner, &workspace, "deals", "d.csv", b"Title\nx\n").await;
    app.post(&review)
        .acting_as(&owner)
        .json(json!({ "rows": rows(&[&[("title", "Licence"), ("status", "won"), ("value", "1000"), ("partner", "Lakeside Tech")]]) }))
        .await
        .assert_redirect();
    let import = reload(&workspace, async || Import::query().first_or_fail().await).await?;

    app.delete(path(&workspace, &format!("/imports/{}", import.id)))
        .acting_as(&owner)
        .await
        .assert_redirect();

    let (deals, commission) = reload(&workspace, async || {
        Ok((
            Deal::query().filter(Deal::is_live()).count().await?,
            Commission::query().first_or_fail().await?,
        ))
    })
    .await?;
    assert_eq!(deals, 0);
    assert_eq!(commission.status, CommissionStatus::Void);

    Ok(())
}

#[laravel::test]
async fn lists_export_as_csv_excel_or_json_with_their_filters(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    support::enable_partners(&workspace).await?;
    company(&workspace, "Tumaini Academy").await?;
    company(&workspace, "Globex").await?;

    let csv = app
        .get(path(&workspace, "/companies/export?format=csv&q=tumaini"))
        .acting_as(&owner)
        .await;
    csv.assert_ok()
        .assert_header_contains("content-disposition", "acme-companies-");
    let text = csv.text();
    assert!(text.starts_with("ID,Name,Website,Email,Phone,City,Country,Owner,Notes,Created"));
    assert!(text.contains("Tumaini Academy"));
    assert!(!text.contains("Globex"));

    let json = app
        .get(path(&workspace, "/companies/export?format=json"))
        .acting_as(&owner)
        .await;
    json.assert_ok();
    assert_eq!(json.json().as_array().map(Vec::len), Some(2));
    assert_eq!(json.json()[0]["Name"], "Globex");

    let xlsx = app
        .get(path(&workspace, "/deals/export?format=xlsx"))
        .acting_as(&owner)
        .await;
    xlsx.assert_ok()
        .assert_header_contains("content-disposition", "acme-deals-");
    assert!(xlsx.text().starts_with("PK"));

    for list in ["contacts", "partners", "products", "tasks", "commissions"] {
        app.get(path(&workspace, &format!("/{list}/export?format=csv")))
            .acting_as(&owner)
            .await
            .assert_ok();
    }

    Ok(())
}

#[laravel::test]
async fn an_export_imports_back_as_matches(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    product(&workspace, "TILL", 250_000).await?;
    product(&workspace, "POS", 100_000).await?;

    let exported = app
        .get(path(&workspace, "/products/export?format=csv"))
        .acting_as(&owner)
        .await
        .text();
    let review = upload(
        &app,
        &owner,
        &workspace,
        "products",
        "products.csv",
        exported.as_bytes(),
    )
    .await;
    let page = app.get(&review).acting_as(&owner).await;
    page.assert_inertia()
        .equals("mapping.name", 1)
        .equals("mapping.code", 2)
        .equals("mapping.price", 4)
        .equals("mapping.billing_period", 6);

    Ok(())
}

#[laravel::test]
async fn templates_download_with_every_field(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;

    let template = app
        .get(path(&workspace, "/import/deals/template?format=csv"))
        .acting_as(&owner)
        .await;
    template.assert_ok().assert_download("acme-deals-template.csv");
    assert!(
        template
            .text()
            .starts_with("Title,Pipeline,Stage,Value,Expected close,Status")
    );

    app.get(path(&workspace, "/import/deals/template?format=xlsx"))
        .acting_as(&owner)
        .await
        .assert_ok();

    let partners = reload(&workspace, async || Partner::query().count().await).await?;
    assert_eq!(partners, 0);

    Ok(())
}

#[laravel::test]
async fn importing_products_is_for_managers_like_editing_them(app: Application) -> laravel::Result<()> {
    let (_, workspace) = owner_with_workspace("Acme").await?;
    let seller = member_of(&workspace, Role::Member).await?;

    app.get(path(&workspace, "/import/products"))
        .acting_as(&seller)
        .await
        .assert_forbidden();
    app.post(path(&workspace, "/import/products"))
        .acting_as(&seller)
        .attach(
            "file",
            Attachment::from_data(b"Name,Code\nTills,TILL\n".to_vec(), "p.csv"),
        )
        .await
        .assert_forbidden();
    app.get(path(&workspace, "/import/deals"))
        .acting_as(&seller)
        .await
        .assert_ok();

    Ok(())
}

#[laravel::test]
async fn a_file_at_the_row_limit_checks_and_imports_in_one_request(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let mut file = String::from("Name,City\n");
    for index in 0..app::transfer::MAX_ROWS {
        file.push_str(&format!("Company {index},Nairobi\n"));
    }
    let review = upload(&app, &owner, &workspace, "companies", "big.csv", file.as_bytes()).await;
    let cells: Vec<Value> = (0..app::transfer::MAX_ROWS)
        .map(|index| json!({ "name": format!("Company {index}"), "city": "Nairobi" }))
        .collect();

    app.post(format!("{review}/check"))
        .acting_as(&owner)
        .json(json!({ "rows": cells.clone() }))
        .await
        .assert_ok()
        .assert_json_path("counts.new", app::transfer::MAX_ROWS);

    app.post(&review)
        .acting_as(&owner)
        .json(json!({ "rows": cells }))
        .await
        .assert_redirect();

    let imported = reload(&workspace, async || Company::query().count().await).await?;
    assert_eq!(imported, app::transfer::MAX_ROWS as u64);

    Ok(())
}

#[laravel::test]
async fn custom_records_import_with_their_fields_and_undo_spares_the_used_ones(
    app: Application,
) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let settings = "/settings/records";
    app.post("/record-types")
        .acting_as(&owner)
        .from(settings)
        .json(json!({"singular": "Vehicle", "plural": "Vehicles"}))
        .await
        .assert_redirect_to(settings);
    let workspace_id = workspace.id;
    let vehicles = reload(&workspace, async || {
        ObjectType::query()
            .filter(ObjectType::workspace_id.eq(workspace_id))
            .first_or_fail()
            .await
    })
    .await?;
    app.post("/fields")
        .acting_as(&owner)
        .from(settings)
        .json(
            json!({"entity": "object", "object_type_id": vehicles.id, "label": "Fuel", "kind": "choice",
            "options": ["Petrol", "Diesel"]}),
        )
        .await
        .assert_redirect_to(settings);

    app.get("/import/timeline").acting_as(&owner).await.assert_ok();
    app.get("/import/activities").acting_as(&owner).await.assert_not_found();
    app.get("/import/records")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .component("imports/New")
        .equals("kind", "objects");

    let review = upload(
        &app,
        &owner,
        &workspace,
        "records",
        "fleet.csv",
        b"Record type,Name\nVehicles,Truck\nVehicles,Pickup\nVehicles,Bus\n",
    )
    .await;
    let bad = rows(&[
        &[("type", "Boats"), ("name", "Dhow")],
        &[
            ("type", "Vehicles"),
            ("name", "Van"),
            ("fields", r#"{"colour":["Red"]}"#),
        ],
        &[
            ("type", "Vehicles"),
            ("name", "Bus"),
            ("fields", r#"{"fuel":["Coal"]}"#),
        ],
    ]);
    app.post(format!("{review}/check"))
        .acting_as(&owner)
        .json(json!({"rows": bad}))
        .await
        .assert_ok()
        .assert_json_path("counts.issue", 3)
        .assert_json_path("rows.0.issues.type", "No record type called Boats.");

    let good = rows(&[
        &[
            ("type", "Vehicles"),
            ("name", "Truck"),
            ("fields", r#"{"fuel":["Diesel"]}"#),
        ],
        &[("type", "vehicle"), ("name", "Pickup")],
    ]);
    app.post(format!("{review}/check"))
        .acting_as(&owner)
        .json(json!({"rows": good}))
        .await
        .assert_ok()
        .assert_json_path("counts.new", 2);
    app.post(&review)
        .acting_as(&owner)
        .json(json!({"rows": good}))
        .await
        .assert_redirect_to("/settings/imports");

    let objects = reload(&workspace, async || {
        Object::query()
            .filter(Object::workspace_id.eq(workspace_id))
            .order_by(Object::name)
            .get()
            .await
    })
    .await?;
    assert_eq!(objects.len(), 2);
    let (pickup, truck) = (&objects[0], &objects[1]);
    assert_eq!(truck.object_type_id, vehicles.id);
    assert!(truck.import_id.is_some(), "the imported record remembers its import");
    assert_eq!(truck.owner_id, Some(owner.id));
    app.get(format!("/records/{}", truck.id))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("extras.fields.0.display", "Diesel");

    app.post("/timeline")
        .acting_as(&owner)
        .from("/tasks")
        .json(json!({"kind": "note", "subject": "Serviced", "object_id": truck.id}))
        .await
        .assert_redirect();
    let import = reload(&workspace, async || {
        Import::query()
            .filter(Import::workspace_id.eq(workspace_id))
            .first_or_fail()
            .await
    })
    .await?;
    app.delete(format!("/imports/{}", import.id))
        .acting_as(&owner)
        .from("/settings/imports")
        .await
        .assert_redirect_to("/settings/imports");
    let (pickup_id, truck_id) = (pickup.id, truck.id);
    let (pickup, truck) = reload(&workspace, async || {
        Ok((
            Object::find_or_fail(pickup_id).await?,
            Object::find_or_fail(truck_id).await?,
        ))
    })
    .await?;
    assert!(pickup.deleted_at.is_some(), "an untouched record goes with the import");
    assert!(truck.deleted_at.is_none(), "a record with history stays");
    Ok(())
}
