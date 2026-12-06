mod support;

use app::models::{
    Activity, ActivityKind, Consent, Contact, CustomField, CustomFieldOption, Deal, Entity, FieldKind, Form, FormField,
    FormSubmission, Notification, Role, Team, User, Workspace,
};
use laravel::db;
use laravel::http::client::Attachment as Upload;
use laravel::model::create;
use laravel::str::Uuid;
use laravel::testing::TestResponse;
use laravel::testing::prelude::*;
use serde_json::Value;
use support::{contact, member_of, owner_with_workspace, path, reload, stages};

async fn lead_form(app: &Application, owner: &User, workspace: &Workspace, settings: Value) -> laravel::Result<Form> {
    let page = path(workspace, "/settings/forms");
    let mut form = json!({"name": "Website enquiries", "title": "Get in touch", "assignment": "fixed",
        "owner_id": owner.id, "active": true});
    for (key, value) in settings.as_object().cloned().unwrap_or_default() {
        form[key] = value;
    }
    app.post(path(workspace, "/forms"))
        .acting_as(owner)
        .from(&page)
        .json(form)
        .await
        .assert_redirect_to(&page);
    latest_form(workspace).await
}

async fn latest_form(workspace: &Workspace) -> laravel::Result<Form> {
    let workspace_id = workspace.id;
    reload(workspace, async || {
        Form::query()
            .filter(Form::workspace_id.eq(workspace_id))
            .order_by(Form::created_at.desc())
            .order_by(Form::id.desc())
            .first_or_fail()
            .await
    })
    .await
}

async fn submit_lead(app: &Application, form: &Form, fields: Value) -> TestResponse {
    app.post(format!("/f/{}", form.token))
        .header("Accept", "application/json")
        .json(fields)
        .await
}

async fn contact_by_email(workspace: &Workspace, email: &str) -> laravel::Result<Contact> {
    let workspace_id = workspace.id;
    reload(workspace, async || {
        Contact::query()
            .filter(Contact::workspace_id.eq(workspace_id) & Contact::email.eq(email))
            .first_or_fail()
            .await
    })
    .await
}

async fn consents_of(workspace: &Workspace, contact_id: Uuid) -> laravel::Result<Vec<Consent>> {
    let workspace_id = workspace.id;
    reload(workspace, async || {
        Consent::query()
            .filter(Consent::workspace_id.eq(workspace_id) & Consent::contact_id.eq(contact_id))
            .get()
            .await
    })
    .await
}

#[laravel::test]
async fn a_web_form_turns_a_visitor_into_an_assigned_lead(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let stage = stages(&workspace).await?.remove(0);
    let page = path(&workspace, "/settings/forms");

    app.post(path(&workspace, "/forms"))
        .acting_as(&member)
        .from(&page)
        .json(json!({"name": "Sneaky", "title": "Hi", "assignment": "fixed", "owner_id": member.id}))
        .await
        .assert_forbidden();
    app.post(path(&workspace, "/forms"))
        .acting_as(&owner)
        .from(&page)
        .json(json!({"name": "No owner", "title": "Hi", "assignment": "fixed"}))
        .await
        .assert_invalid(&["owner_id"]);
    let form = lead_form(
        &app,
        &owner,
        &workspace,
        json!({"owner_id": member.id, "creates_deal": true, "pipeline_stage_id": stage.id,
            "consent_text": "Email me offers", "thanks": "Asante! We will call you."}),
    )
    .await?;

    app.get(format!("/f/{}", form.token))
        .await
        .assert_ok()
        .assert_inertia()
        .component("forms/Public")
        .equals("form.title", "Get in touch")
        .equals("form.workspace", "Acme")
        .missing("form.owner_id");
    app.get("/f/nonsense").await.assert_not_found();
    submit_lead(&app, &form, json!({"name": "Wanjiku"}))
        .await
        .assert_invalid(&["email"]);

    submit_lead(
        &app,
        &form,
        json!({"name": "Wanjiku Kamau", "email": "Wanjiku@Kilimo.co.ke", "phone": "+254 711 000 900",
            "company": "Kilimo Traders", "message": "We need 20 receipt printers.", "consented": true,
            "page_url": "https://kilimo.example/contact"}),
    )
    .await
    .assert_ok()
    .assert_json_path("message", "Asante! We will call you.");

    let lead = contact_by_email(&workspace, "wanjiku@kilimo.co.ke").await?;
    assert_eq!(lead.first_name, "Wanjiku");
    assert_eq!(lead.owner_id, Some(member.id));
    assert!(lead.company_id.is_some() && lead.phone.is_some(), "contact = {lead:?}");
    let workspace_id = workspace.id;
    let deal = reload(&workspace, async || {
        Deal::query()
            .filter(Deal::workspace_id.eq(workspace_id) & Deal::contact_id.eq(lead.id))
            .first_or_fail()
            .await
    })
    .await?;
    assert_eq!(deal.owner_id, member.id);
    assert_eq!(deal.pipeline_stage_id, stage.id);
    assert!(deal.title.contains("Kilimo Traders"), "deal = {}", deal.title);
    let notes = reload(&workspace, async || {
        Activity::query()
            .filter(Activity::workspace_id.eq(workspace_id) & Activity::deal_id.eq(deal.id))
            .get()
            .await
    })
    .await?;
    assert_eq!(notes.len(), 1);
    let body = notes[0].body.clone().unwrap_or_default();
    assert!(
        body.contains("20 receipt printers") && body.contains("kilimo.example"),
        "note = {body}"
    );
    let consents = consents_of(&workspace, lead.id).await?;
    assert_eq!(consents.len(), 1);
    assert_eq!(
        (consents[0].status.as_str(), consents[0].channel.as_str()),
        ("granted", "email")
    );
    let member_id = member.id;
    let leads = reload(&workspace, async || {
        Notification::query()
            .filter(Notification::workspace_id.eq(workspace_id) & Notification::user_id.eq(member_id))
            .filter(Notification::kind.eq("lead_received"))
            .get()
            .await
    })
    .await?;
    assert_eq!(leads.len(), 1);
    assert!(
        leads[0].url.contains(&deal.id.to_string()),
        "the assignee hears about the lead: {}",
        leads[0].url
    );

    submit_lead(
        &app,
        &form,
        json!({"name": "Wanjiku K", "email": "wanjiku@kilimo.co.ke", "message": "Following up"}),
    )
    .await
    .assert_ok();
    submit_lead(
        &app,
        &form,
        json!({"name": "Bot", "email": "bot@spam.example", "website": "https://spam.example"}),
    )
    .await
    .assert_ok();
    let (contacts, submissions) = reload(&workspace, async || {
        let contacts = Contact::query()
            .filter(Contact::workspace_id.eq(workspace_id))
            .count()
            .await?;
        let submissions = FormSubmission::query()
            .filter(FormSubmission::workspace_id.eq(workspace_id))
            .count()
            .await?;
        Ok((contacts, submissions))
    })
    .await?;
    assert_eq!(
        (contacts, submissions),
        (1, 2),
        "the returning visitor is matched and the bot ignored"
    );
    app.get(&page)
        .acting_as(&owner)
        .await
        .assert_ok()
        .assert_inertia()
        .component("settings/Forms")
        .has_count("forms", 1)
        .equals("forms.0.submissions", 2);

    app.delete(path(&workspace, &format!("/forms/{}", form.id)))
        .acting_as(&owner)
        .from(&page)
        .await
        .assert_redirect_to(&page);
    app.get(format!("/f/{}", form.token)).await.assert_not_found();
    Ok(())
}

#[laravel::test]
async fn round_robin_forms_take_turns_within_their_team(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let first = member_of(&workspace, Role::Member).await?;
    let second = member_of(&workspace, Role::Member).await?;
    let workspace_id = workspace.id;
    let team = reload(&workspace, async || {
        let team = create!(Team {
            workspace_id,
            name: "Inside sales",
        })
        .await?;
        for user_id in [first.id, second.id] {
            let team_id = team.id;
            db::query!(
                "INSERT INTO team_members (workspace_id, team_id, user_id, created_at, updated_at)
                 VALUES ({workspace_id}, {team_id}, {user_id}, now(), now())"
            )
            .statement()
            .await?;
        }
        Ok(team)
    })
    .await?;
    let form = lead_form(
        &app,
        &owner,
        &workspace,
        json!({"assignment": "round_robin", "team_id": team.id, "owner_id": null}),
    )
    .await?;

    let mut owners = Vec::new();
    for index in 0..3 {
        let email = format!("lead{index}@school.example");
        submit_lead(
            &app,
            &form,
            json!({"name": format!("Lead {index}"), "email": email, "message": "We have 900 pupils."}),
        )
        .await
        .assert_ok();
        owners.push(contact_by_email(&workspace, &email).await?.owner_id.expect("an owner"));
    }
    assert_ne!(owners[0], owners[1], "owners = {owners:?}");
    assert_eq!(owners[0], owners[2], "owners = {owners:?}");
    assert!([first.id, second.id].contains(&owners[0]), "only the team takes turns");
    Ok(())
}

#[laravel::test]
async fn a_workspace_brands_its_public_forms(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let form = lead_form(&app, &owner, &workspace, json!({"name": "Site", "title": "Talk to us"})).await?;
    let public = format!("/f/{}", form.token);

    app.get(&public)
        .await
        .assert_inertia()
        .component("forms/Public")
        .equals("form.brand.name", "Acme")
        .equals("form.brand.color", Value::Null)
        .equals("form.brand.logo", Value::Null);

    let settings = "/settings/workspace";
    let logo = || Upload::fake_image("logo.png", 8, 8);
    app.post("/settings/brand")
        .acting_as(&member)
        .from(settings)
        .form([("brand_color", "#C2410C")])
        .attach("logo", logo())
        .await
        .assert_forbidden();
    app.post("/settings/brand")
        .acting_as(&owner)
        .from(settings)
        .form([("brand_color", "orange")])
        .attach("logo", logo())
        .await
        .assert_invalid(&["brand_color"]);
    app.post("/settings/brand")
        .acting_as(&owner)
        .from(settings)
        .form([("brand_color", "#C2410C")])
        .attach("logo", Upload::from_data(b"<svg/>".to_vec(), "logo.svg"))
        .await
        .assert_invalid(&["logo"]);
    app.post("/settings/brand")
        .acting_as(&owner)
        .from(settings)
        .form([("brand_color", "#C2410C")])
        .attach("logo", logo())
        .await
        .assert_redirect_to(settings);

    let branded = app.get(&public).await;
    let page = branded.assert_inertia();
    page.equals("form.brand.color", "#c2410c");
    let logo_url = page
        .prop("form.brand.logo")
        .and_then(Value::as_str)
        .expect("a logo")
        .to_owned();
    assert!(
        logo_url.starts_with(&format!("/logos/{}?v=", workspace.id)),
        "logo = {logo_url}"
    );
    app.get(&logo_url).await.assert_ok();

    app.post("/settings/brand")
        .acting_as(&owner)
        .from(settings)
        .form([("brand_color", ""), ("remove_logo", "1")])
        .await
        .assert_redirect_to(settings);
    app.get(&logo_url).await.assert_not_found();
    app.get(&public)
        .await
        .assert_inertia()
        .equals("form.brand.color", Value::Null)
        .equals("form.brand.logo", Value::Null);
    Ok(())
}

#[laravel::test]
async fn each_form_asks_its_own_questions_and_files_the_answers(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let stage = stages(&workspace).await?.remove(0);
    let workspace_id = workspace.id;
    let (budget, branches, timeline, options) = reload(&workspace, async || {
        let field = async |entity: Entity, key: &str, label: &str, kind: FieldKind| {
            create!(CustomField {
                workspace_id,
                entity,
                key,
                label,
                kind,
            })
            .await
        };
        let budget = field(Entity::Contact, "budget", "Budget", FieldKind::Number).await?;
        let branches = field(Entity::Company, "branches", "Branches", FieldKind::Choice).await?;
        let timeline = field(Entity::Deal, "timeline", "Timeline", FieldKind::Text).await?;
        let mut options = Vec::new();
        for (position, label) in ["One", "2 to 10", "Over 10"].into_iter().enumerate() {
            options.push(
                create!(CustomFieldOption {
                    workspace_id,
                    custom_field_id: branches.id,
                    label,
                    position: i32::try_from(position).unwrap_or_default(),
                })
                .await?,
            );
        }
        Ok((budget, branches, timeline, options))
    })
    .await?;
    let page = path(&workspace, "/settings/forms");
    let questions = vec![
        json!({"kind": "name", "label": "Full name", "placeholder": "Jane Doe"}),
        json!({"kind": "email", "label": "Work email"}),
        json!({"kind": "custom", "custom_field_id": branches.id, "label": "How many branches?", "required": true}),
        json!({"kind": "phone", "label": "Mobile", "required": true}),
        json!({"kind": "company", "label": "Business name"}),
        json!({"kind": "custom", "custom_field_id": budget.id, "label": "Rough budget", "placeholder": "In shillings"}),
        json!({"kind": "custom", "custom_field_id": timeline.id, "label": "When do you need it?"}),
        json!({"kind": "message", "label": "What are you looking for?"}),
    ];
    let with = |changes: Value| {
        let mut out = json!({"name": "Site", "title": "Let's talk", "assignment": "fixed", "owner_id": owner.id,
            "active": true, "submit_label": "Request a call"});
        for (key, value) in changes.as_object().cloned().unwrap_or_default() {
            out[key] = value;
        }
        out
    };
    let store = async |body: Value| {
        app.post(path(&workspace, "/forms"))
            .acting_as(&owner)
            .from(&page)
            .json(body)
            .await
    };
    store(with(json!({"fields": questions})))
        .await
        .assert_invalid(&["fields"]);
    store(with(
        json!({"fields": questions[1..], "creates_deal": true, "pipeline_stage_id": stage.id}),
    ))
    .await
    .assert_invalid(&["fields"]);
    let mut twice = questions.clone();
    twice.push(questions[2].clone());
    store(with(
        json!({"fields": twice, "creates_deal": true, "pipeline_stage_id": stage.id}),
    ))
    .await
    .assert_invalid(&["fields"]);
    store(with(
        json!({"fields": questions, "creates_deal": true, "pipeline_stage_id": stage.id}),
    ))
    .await
    .assert_redirect_to(&page);
    let form = latest_form(&workspace).await?;

    app.get(format!("/f/{}", form.token))
        .await
        .assert_inertia()
        .equals("form.submit_label", "Request a call")
        .has_count("form.fields", 8)
        .equals("form.fields.0.label", "Full name")
        .equals("form.fields.0.required", true)
        .equals("form.fields.1.required", true)
        .equals("form.fields.2.input", "choice")
        .equals("form.fields.2.options.1.label", "2 to 10")
        .equals("form.fields.5.input", "number")
        .equals("form.fields.5.placeholder", "In shillings");
    let form_id = form.id;
    let ids: Vec<String> = reload(&workspace, async || {
        FormField::query()
            .filter(FormField::workspace_id.eq(workspace_id) & FormField::form_id.eq(form_id))
            .order_by(FormField::position)
            .get()
            .await
    })
    .await?
    .into_iter()
    .map(|field| field.id.to_string())
    .collect();

    let missing = submit_lead(&app, &form, json!({"name": "Amina", "email": "amina@kilimo.co.ke"})).await;
    missing
        .assert_unprocessable()
        .assert_invalid(&["phone", &format!("answers.{}", ids[2])]);
    assert!(missing.text().contains("Please fill this in."), "{}", missing.text());
    submit_lead(
        &app,
        &form,
        json!({"name": "Amina", "email": "amina@kilimo.co.ke", "phone": "+254712000111",
            "answers": {ids[2].clone(): ["Not an option"]}}),
    )
    .await
    .assert_unprocessable();
    submit_lead(
        &app,
        &form,
        json!({"name": "Amina", "email": "amina@kilimo.co.ke", "phone": "+254712000111",
            "answers": {ids[2].clone(): [options[1].id], ids[5].clone(): ["lots"]}}),
    )
    .await
    .assert_unprocessable();
    submit_lead(
        &app,
        &form,
        json!({"name": "Amina", "email": "amina@kilimo.co.ke", "phone": "+254712000111", "company": "Kilimo Ltd",
            "message": "Printers for every branch",
            "answers": {ids[2].clone(): [options[1].id], ids[5].clone(): ["250000"], ids[6].clone(): ["Before March"]}}),
    )
    .await
    .assert_ok();

    let values = reload(&workspace, async || {
        db::query!(
            "SELECT f.label, coalesce(o.label, v.text_value, v.number_value::text, '') AS value,
                CASE WHEN v.contact_id IS NOT NULL THEN 'contact' WHEN v.company_id IS NOT NULL THEN 'company' ELSE 'deal' END AS owner
             FROM custom_field_values v JOIN custom_fields f ON f.workspace_id = v.workspace_id AND f.id = v.custom_field_id
             LEFT JOIN custom_field_options o ON o.workspace_id = v.workspace_id AND o.id = v.option_id
             WHERE v.workspace_id = {workspace_id} ORDER BY f.label"
        )
        .select_as::<(String, String, String)>()
        .await
    })
    .await?;
    assert_eq!(values.len(), 3, "answers were filed as {values:?}");
    assert_eq!(values[0].0, "Branches");
    assert_eq!((values[0].1.as_str(), values[0].2.as_str()), ("2 to 10", "company"));
    assert_eq!(values[1].0, "Budget");
    assert!(values[1].1.starts_with("250000"), "budget = {}", values[1].1);
    assert_eq!(
        (values[2].0.as_str(), values[2].1.as_str(), values[2].2.as_str()),
        ("Timeline", "Before March", "deal")
    );
    let note = reload(&workspace, async || {
        Activity::query()
            .filter(Activity::workspace_id.eq(workspace_id) & Activity::kind.eq(ActivityKind::Note))
            .first_or_fail()
            .await
    })
    .await?;
    let body = note.body.unwrap_or_default();
    assert!(
        body.contains("How many branches?: 2 to 10") && body.contains("Printers for every branch"),
        "note = {body}"
    );
    Ok(())
}

#[laravel::test]
async fn an_anonymous_submission_never_speaks_for_an_address_it_did_not_type(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let form = lead_form(&app, &owner, &workspace, json!({"consent_text": "Email me offers"})).await?;
    let workspace_id = workspace.id;
    let known = reload(&workspace, async || {
        create!(Contact {
            workspace_id,
            first_name: "Achieng",
            email: Some("achieng@client.co.ke"),
            phone: Some("+254711000333"),
        })
        .await
    })
    .await?;
    let phoneless = contact(&workspace, "Baraka", Some("baraka@client.co.ke")).await?;

    submit_lead(
        &app,
        &form,
        json!({"name": "Someone", "email": "someone@else.example", "phone": "0711 000 333", "consented": true}),
    )
    .await
    .assert_ok();
    submit_lead(
        &app,
        &form,
        json!({"name": "Baraka", "email": "baraka@client.co.ke", "phone": "0722 000 444", "message": "Call me"}),
    )
    .await
    .assert_ok();

    assert!(
        consents_of(&workspace, known.id).await?.is_empty(),
        "consent typed against another email reached the stored one"
    );
    let submitted = contact_by_email(&workspace, "someone@else.example").await?;
    assert_ne!(submitted.id, known.id, "the typed email gets its own contact");
    assert_eq!(consents_of(&workspace, submitted.id).await?.len(), 1);

    let unchanged = reload(&workspace, async || Contact::find_or_fail(phoneless.id).await).await?;
    assert!(
        unchanged.phone.is_none(),
        "an unverified phone was written onto the contact"
    );
    let phoneless_id = phoneless.id;
    let notes = reload(&workspace, async || {
        Activity::query()
            .filter(Activity::workspace_id.eq(workspace_id) & Activity::contact_id.eq(phoneless_id))
            .get()
            .await
    })
    .await?;
    assert_eq!(notes.len(), 1);
    let body = notes[0].body.clone().unwrap_or_default();
    assert!(
        body.contains("Phone as typed: 0722 000 444"),
        "the typed phone stays on the intake note for staff: {body}"
    );
    Ok(())
}
