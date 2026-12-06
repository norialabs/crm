mod support;

use app::http::handlers::quotes;
use app::mail::{QuoteAcceptedEmail, QuoteEmail};
use app::models::{Deal, DealStatus, Notification, Quote, QuoteLine, QuoteStatus, Role, User, Workspace};
use app::pdf;
use laravel::mail;
use laravel::model::update;
use laravel::str::Uuid;
use laravel::testing::prelude::*;
use support::{company, deal, events, member_of, owner_with_workspace, path, product, reload, set_visibility};

fn with_app_url() -> Application {
    app::testing::configure()
        .with_envs([("APP_URL", "https://crm.example.com")])
        .create()
}

async fn draft_quote(app: &Application, owner: &User, workspace: &Workspace, deal: &Deal) -> laravel::Result<Quote> {
    app.post(path(workspace, &format!("/deals/{}/quotes", deal.id)))
        .acting_as(owner)
        .await
        .assert_redirect();
    latest_quote(workspace).await
}

async fn latest_quote(workspace: &Workspace) -> laravel::Result<Quote> {
    let workspace_id = workspace.id;
    reload(workspace, async || {
        Quote::query()
            .with(Quote::lines.query(|lines| lines.order_by(QuoteLine::position).order_by(QuoteLine::id)))
            .filter(Quote::workspace_id.eq(workspace_id))
            .order_by(Quote::number.desc())
            .first_or_fail()
            .await
    })
    .await
}

async fn quote_by_id(workspace: &Workspace, id: Uuid) -> laravel::Result<Quote> {
    let workspace_id = workspace.id;
    reload(workspace, async || {
        Quote::query()
            .with(Quote::lines)
            .filter(Quote::workspace_id.eq(workspace_id) & Quote::id.eq(id))
            .first_or_fail()
            .await
    })
    .await
}

async fn notifications_of(workspace: &Workspace, user: &User, kind: &str) -> laravel::Result<Vec<Notification>> {
    let (workspace_id, user_id) = (workspace.id, user.id);
    reload(workspace, async || {
        Notification::query()
            .filter(Notification::workspace_id.eq(workspace_id) & Notification::user_id.eq(user_id))
            .filter(Notification::kind.eq(kind))
            .get()
            .await
    })
    .await
}

fn public_path(quote: &Quote) -> String {
    format!(
        "/q/{}",
        quote
            .public_token
            .as_ref()
            .map(|token| token.as_str())
            .unwrap_or_default()
    )
}

fn assert_well_formed_pdf(body: &[u8]) {
    let text = String::from_utf8_lossy(body);
    assert!(body.starts_with(b"%PDF-1.4") && body.ends_with(b"%%EOF\n"), "not a PDF");
    let marker = b"startxref\n";
    let at = body
        .windows(marker.len())
        .rposition(|window| window == marker)
        .expect("a startxref");
    let tail = std::str::from_utf8(&body[at + marker.len()..]).expect("an ASCII trailer");
    let xref: usize = tail
        .lines()
        .next()
        .and_then(|line| line.parse().ok())
        .expect("an xref offset");
    assert!(
        body[xref..].starts_with(b"xref\n"),
        "startxref does not point at the cross-reference table"
    );
    let table = std::str::from_utf8(&body[xref..]).expect("an ASCII cross-reference table");
    let lines: Vec<&str> = table.split('\n').collect();
    let count: usize = lines[1].trim_start_matches("0 ").parse().expect("an object count");
    for number in 1..count {
        let offset: usize = lines[2 + number][..10].parse().expect("an object offset");
        assert!(
            body[offset..].starts_with(format!("{number} 0 obj").as_bytes()),
            "object {number} is not at offset {offset} in {}",
            &text[..40.min(text.len())]
        );
    }
}

#[laravel::test]
async fn forecast_counts_wins_categories_and_quotas(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let today = laravel::now().in_tz(&workspace.timezone)?.date();
    let month = today.strftime("%Y-%m").to_string();
    let mut committed = deal(&workspace, &owner, "Committed", 10_000, None).await?;
    let mut pipeline = deal(&workspace, &owner, "Early", 4_000, None).await?;
    let won = deal(&workspace, &owner, "Won", 7_000, None).await?;
    reload(&workspace, async || {
        update!(&mut committed {
            expected_close_on: today
        })
        .await?;
        update!(&mut pipeline {
            expected_close_on: today
        })
        .await?;
        Ok(())
    })
    .await?;
    let forecast = path(&workspace, "/forecast");
    app.post(path(&workspace, &format!("/deals/{}/outcome", won.id)))
        .acting_as(&owner)
        .form([("outcome", "won")])
        .await
        .assert_redirect();
    let category = path(&workspace, &format!("/deals/{}/forecast", committed.id));
    app.put(&category)
        .acting_as(&owner)
        .header("referer", &forecast)
        .json(json!({"category": "commit"}))
        .await
        .assert_redirect_to(&forecast);

    let quota = path(&workspace, "/quotas");
    app.put(&quota)
        .acting_as(&member)
        .json(json!({"user_id": owner.id, "month": month, "amount": "50000"}))
        .await
        .assert_forbidden();
    app.put(&quota)
        .acting_as(&owner)
        .header("referer", &forecast)
        .json(json!({"user_id": owner.id, "month": month, "amount": "50000"}))
        .await
        .assert_redirect_to(&forecast);
    let url = format!("{forecast}?month={month}");
    let response = app.get(&url).acting_as(&owner).await;
    response
        .assert_ok()
        .assert_inertia()
        .component("forecast/Show")
        .has_count("deals", 2);
    let page = response.assert_inertia();
    let rows = page
        .prop("rows")
        .and_then(serde_json::Value::as_array)
        .expect("forecast rows");
    let owner_row = rows
        .iter()
        .find(|row| row["user_id"] == json!(owner.id))
        .expect("owner row");
    assert_eq!(owner_row["quota_minor"], 50_000);
    assert_eq!(owner_row["won_minor"], 7_000);
    assert_eq!(owner_row["commit_minor"], 10_000);
    assert_eq!(owner_row["pipeline_minor"], 4_000);
    assert_eq!(owner_row["weighted_minor"], 1_400);
    app.get(format!("{url}&span=quarter"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("period.span", "quarter");

    app.put(&category)
        .acting_as(&owner)
        .header("referer", &forecast)
        .json(json!({"category": null}))
        .await
        .assert_redirect_to(&forecast);
    assert!(
        reload(&workspace, async || app::models::Deal::find_or_fail(committed.id).await)
            .await?
            .forecast_category
            .is_none()
    );
    Ok(())
}

#[laravel::test]
async fn forecast_uses_stage_history_and_deal_health(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Noria").await?;
    let today = laravel::now().in_tz(&workspace.timezone)?.date();
    for number in 0..5 {
        let item = deal(&workspace, &owner, &format!("Closed {number}"), 1_000, None).await?;
        reload(&workspace, async || {
            if number == 4 {
                app::actions::deals::lose(item, None, owner.id).await?;
            } else {
                app::actions::deals::win(item, None, owner.id).await?;
            }
            Ok(())
        })
        .await?;
    }
    let mut healthy = deal(&workspace, &owner, "Healthy", 10_000, None).await?;
    let mut struggling = deal(&workspace, &owner, "Struggling", 10_000, None).await?;
    reload(&workspace, async || {
        update!(&mut healthy {
            expected_close_on: today
        })
        .await?;
        update!(&mut struggling {
            expected_close_on: today,
            health_score: 30_i16
        })
        .await?;
        Ok(())
    })
    .await?;
    let response = app.get(path(&workspace, "/forecast")).acting_as(&owner).await;
    response
        .assert_ok()
        .assert_inertia()
        .has_count("deals", 2)
        .equals("rows.0.predicted_minor", 7_000);
    let page = response.assert_inertia();
    let deals = page
        .prop("deals")
        .and_then(serde_json::Value::as_array)
        .expect("forecast deals");
    for (title, score) in [("Healthy", 45), ("Struggling", 25)] {
        let line = deals.iter().find(|line| line["title"] == title).expect("open deal");
        assert_eq!(line["predicted"], score);
        assert!(line["predicted_why"].as_str().unwrap().contains("closed won 4 of 5"));
    }
    assert_eq!(healthy.status, DealStatus::Open);
    Ok(())
}

#[laravel::test]
async fn exchange_rates_revalue_open_deals_and_preserve_closed_values(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let stage = support::stages(&workspace).await?.remove(0);
    let settings = path(&workspace, "/settings/workspace");
    let rate = path(&workspace, "/exchange-rates");
    let deals = path(&workspace, "/deals");
    let today = laravel::now().in_tz(&workspace.timezone)?.date();

    app.put(&rate)
        .acting_as(&member)
        .json(json!({"currency":"USD", "rate":"130"}))
        .await
        .assert_forbidden();
    app.post(&deals)
        .acting_as(&owner)
        .header("referer", &deals)
        .json(json!({"title":"Foreign", "pipeline_stage_id":stage.id, "currency":"USD", "value":"10.50"}))
        .await
        .assert_invalid(&["currency"]);
    app.put(&rate)
        .acting_as(&owner)
        .header("referer", &settings)
        .json(json!({"currency":"USD", "rate":"130"}))
        .await
        .assert_redirect_to(&settings);

    for (title, value) in [("Foreign", "10.50"), ("Closed", "20.00")] {
        app.post(&deals)
            .acting_as(&owner)
            .json(json!({
                "title":title, "pipeline_stage_id":stage.id, "currency":"USD", "value":value, "expected_close_on":today
            }))
            .await
            .assert_redirect();
    }
    let closed = reload(&workspace, async || {
        app::models::Deal::query()
            .filter(app::models::Deal::title.eq("Closed"))
            .first_or_fail()
            .await
    })
    .await?;
    app.post(path(&workspace, &format!("/deals/{}/outcome", closed.id)))
        .acting_as(&owner)
        .form([("outcome", "won")])
        .await
        .assert_redirect();
    app.put(&rate)
        .acting_as(&owner)
        .header("referer", &settings)
        .json(json!({"currency":"USD", "rate":"140"}))
        .await
        .assert_redirect_to(&settings);
    reload(&workspace, async || {
        let open = app::models::Deal::query()
            .filter(app::models::Deal::title.eq("Foreign"))
            .first_or_fail()
            .await?;
        assert_eq!(
            (open.currency.as_str(), open.value_minor, open.base_value_minor),
            ("USD", 1050, 1470)
        );
        assert_eq!(app::models::Deal::find_or_fail(closed.id).await?.base_value_minor, 2600);
        Ok(())
    })
    .await?;
    app.get(path(&workspace, "/forecast"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .satisfies("rows", |rows: Vec<serde_json::Value>| {
            rows.iter().any(|row| {
                row["user_id"] == json!(owner.id) && row["won_minor"] == 2600 && row["pipeline_minor"] == 1470
            })
        });
    app.delete(format!("{rate}/USD"))
        .acting_as(&owner)
        .header("referer", &settings)
        .await
        .assert_invalid(&["currency"]);
    Ok(())
}

#[laravel::test]
async fn a_quote_is_drafted_from_the_deals_products_and_totalled(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let payroll = deal(&workspace, &owner, "Payroll", 0, None).await?;
    let item = product(&workspace, "PAY", 10_000).await?;
    let page = format!("/deals/{}", payroll.id);
    let product_id = item.id.to_string();
    app.post(format!("{page}/products"))
        .acting_as(&owner)
        .from(&page)
        .form([
            ("product_id", product_id.as_str()),
            ("quantity", "3"),
            ("discount_percent", "10"),
        ])
        .await
        .assert_redirect_back();

    let quote = draft_quote(&app, &owner, &workspace, &payroll).await?;
    assert_eq!(quote.number, 1);
    assert_eq!(quote.lines.len(), 1);
    assert_eq!(quote.lines[0].total_minor, 27_000);
    assert_eq!(quote.subtotal_minor, 27_000);

    let editor = format!("/quotes/{}", quote.id);
    app.put(&editor)
        .acting_as(&owner)
        .from(&editor)
        .form([
            ("title", "Payroll for Acme"),
            ("valid_until", "2027-01-31"),
            ("tax_percent", "16"),
            ("discount", "2000"),
        ])
        .await
        .assert_redirect_back();
    app.post(format!("{editor}/lines"))
        .acting_as(&owner)
        .from(&editor)
        .form([("name", "Setup"), ("quantity", "1"), ("unit_price", "5000")])
        .await
        .assert_redirect_back();

    let quote = latest_quote(&workspace).await?;
    assert_eq!(
        (
            quote.subtotal_minor,
            quote.discount_minor,
            quote.tax_minor,
            quote.total_minor
        ),
        (32_000, 2_000, 4_800, 34_800)
    );

    let second = draft_quote(&app, &owner, &workspace, &payroll).await?;
    assert_eq!(second.number, 2);

    Ok(())
}

#[laravel::test(app = with_app_url)]
async fn a_sent_quote_is_answered_on_its_public_page(app: Application) -> laravel::Result<()> {
    let mail = mail::fake();
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let payroll = deal(&workspace, &owner, "Payroll", 15_000, None).await?;
    let quote = draft_quote(&app, &owner, &workspace, &payroll).await?;
    let editor = format!("/quotes/{}", quote.id);

    app.post(format!("{editor}/sending"))
        .acting_as(&owner)
        .from(&editor)
        .form([("email", "buyer@client.co.ke")])
        .await
        .assert_redirect_back();

    let sent = latest_quote(&workspace).await?;
    let link = format!("https://crm.example.com{}", public_path(&sent));
    mail.assert_queued_where::<QuoteEmail>(|email| {
        email.has_to("buyer@client.co.ke") && email.mailable().total == "Ksh 15,000" && email.mailable().url == link
    });
    let public = public_path(&sent);

    app.put(&editor)
        .acting_as(&owner)
        .from(&editor)
        .form([("title", "Changed"), ("valid_until", "2027-01-31")])
        .await
        .assert_invalid(&["quote"]);

    app.get(&public)
        .await
        .assert_ok()
        .assert_inertia()
        .component("quotes/Public")
        .equals("document.reference", "Q-0001")
        .equals("document.workspace", "Acme")
        .has_count("document.quote.lines", 1);
    app.get("/q/not-a-real-token").await.assert_not_found();

    app.post(&public)
        .from(&public)
        .form([("decision", "accept")])
        .await
        .assert_invalid(&["name"]);
    app.post(&public)
        .from(&public)
        .form([
            ("decision", "accept"),
            ("name", "Jane Buyer"),
            ("email", "jane@client.co.ke"),
        ])
        .await
        .assert_invalid(&["agree"]);
    app.post(&public)
        .from(&public)
        .form([
            ("decision", "accept"),
            ("name", "Jane Buyer"),
            ("email", "jane@client.co.ke"),
            ("agree", "1"),
        ])
        .await
        .assert_redirect_back();
    app.post(&public)
        .from(&public)
        .form([("decision", "decline")])
        .await
        .assert_invalid(&["decision"]);

    let accepted = latest_quote(&workspace).await?;
    assert_eq!(accepted.status, QuoteStatus::Accepted);
    assert_eq!(accepted.accepted_name.as_deref(), Some("Jane Buyer"));
    assert!(accepted.viewed_at.is_some());
    mail.assert_queued_where::<QuoteAcceptedEmail>(|email| {
        email.has_to(owner.email.as_str()) && email.mailable().signer == "Jane Buyer"
    });

    let history = events(&workspace, quote.id).await?;
    assert_eq!(history.last().map(|event| event.kind.as_str()), Some("quote.accepted"));

    Ok(())
}

#[laravel::test(app = with_app_url)]
async fn an_expired_quote_cannot_be_accepted(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let payroll = deal(&workspace, &owner, "Payroll", 15_000, None).await?;
    let quote = draft_quote(&app, &owner, &workspace, &payroll).await?;
    let editor = format!("/quotes/{}", quote.id);
    app.post(format!("{editor}/sending"))
        .acting_as(&owner)
        .from(&editor)
        .await
        .assert_redirect_back();

    let public = public_path(&latest_quote(&workspace).await?);
    app.travel(31.days());

    app.post(&public)
        .from(&public)
        .form([
            ("decision", "accept"),
            ("name", "Late"),
            ("email", "late@client.co.ke"),
            ("agree", "1"),
        ])
        .await
        .assert_invalid(&["decision"]);

    app.post(format!("{editor}/revision"))
        .acting_as(&owner)
        .await
        .assert_redirect();
    let revised = latest_quote(&workspace).await?;
    assert_eq!(revised.number, 2);
    assert_eq!(revised.status, QuoteStatus::Draft);
    assert_eq!(revised.lines.len(), 1);

    Ok(())
}

#[laravel::test(app = with_app_url)]
async fn only_one_buyer_answer_wins_and_only_it_notifies(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let payroll = deal(&workspace, &owner, "Payroll", 15_000, None).await?;
    let quote = draft_quote(&app, &owner, &workspace, &payroll).await?;
    let editor = format!("/quotes/{}", quote.id);
    app.post(format!("{editor}/sending"))
        .acting_as(&owner)
        .from(&editor)
        .await
        .assert_redirect_back();
    let public = public_path(&latest_quote(&workspace).await?);

    app.post(&public)
        .from(&public)
        .form([("decision", "decline"), ("reason", "Too dear")])
        .await
        .assert_redirect_back();
    app.post(&public)
        .from(&public)
        .form([
            ("decision", "accept"),
            ("name", "Jane"),
            ("email", "jane@client.co.ke"),
            ("agree", "1"),
        ])
        .await
        .assert_invalid(&["decision"]);
    app.post(&public)
        .from(&public)
        .form([("decision", "decline")])
        .await
        .assert_invalid(&["decision"]);

    let answered = latest_quote(&workspace).await?;
    assert_eq!(answered.status, QuoteStatus::Declined);
    assert!(answered.accepted_at.is_none() && answered.accepted_name.is_none());
    assert_eq!(notifications_of(&workspace, &owner, "quote_answered").await?.len(), 1);

    app.post(format!("{editor}/sending"))
        .acting_as(&owner)
        .from(&editor)
        .await
        .assert_invalid(&["quote"]);
    app.put(&editor)
        .acting_as(&owner)
        .from(&editor)
        .form([("title", "Changed"), ("valid_until", "2027-01-31")])
        .await
        .assert_invalid(&["quote"]);
    app.post(format!("{editor}/lines"))
        .acting_as(&owner)
        .from(&editor)
        .form([("name", "Extra"), ("quantity", "1"), ("unit_price", "1")])
        .await
        .assert_invalid(&["quote"]);
    let after = latest_quote(&workspace).await?;
    assert_eq!(after.total_minor, answered.total_minor);
    assert_eq!(after.lines.len(), answered.lines.len());

    Ok(())
}

#[laravel::test(app = with_app_url)]
async fn a_member_reaches_only_the_quotes_of_deals_they_can_see(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let theirs = deal(&workspace, &owner, "Theirs", 15_000, None).await?;
    let mine = deal(&workspace, &member, "Mine", 9_000, None).await?;
    let hidden = draft_quote(&app, &owner, &workspace, &theirs).await?;
    let editor = format!("/quotes/{}", hidden.id);
    app.post(format!("{editor}/sending"))
        .acting_as(&owner)
        .from(&editor)
        .await
        .assert_redirect_back();
    let visible = draft_quote(&app, &member, &workspace, &mine).await?;
    set_visibility(&workspace, "own").await?;

    app.get(&editor).acting_as(&member).await.assert_not_found();
    app.get(format!("{editor}/print"))
        .acting_as(&member)
        .await
        .assert_not_found();
    app.get(format!("{editor}/pdf"))
        .acting_as(&member)
        .await
        .assert_not_found();
    app.put(&editor)
        .acting_as(&member)
        .from(&editor)
        .form([("title", "Mine now"), ("valid_until", "2027-01-31")])
        .await
        .assert_not_found();
    app.post(format!("{editor}/lines"))
        .acting_as(&member)
        .from(&editor)
        .form([("name", "Extra"), ("quantity", "1"), ("unit_price", "1")])
        .await
        .assert_not_found();
    app.post(format!("{editor}/revision"))
        .acting_as(&member)
        .from(&editor)
        .await
        .assert_not_found();
    app.delete(&editor)
        .acting_as(&member)
        .from(&editor)
        .await
        .assert_not_found();
    app.get(format!("/quotes/{}/pdf", visible.id))
        .acting_as(&member)
        .await
        .assert_ok();

    let untouched = quote_by_id(&workspace, hidden.id).await?;
    assert_eq!(untouched.title, hidden.title);
    assert!(untouched.deleted_at.is_none());
    assert_eq!(untouched.lines.len(), hidden.lines.len());

    let public = public_path(&untouched);
    app.get(&public)
        .await
        .assert_ok()
        .assert_inertia()
        .equals("document.reference", hidden.reference().as_str())
        .has_count("document.quote.lines", hidden.lines.len());
    let download = app.get(format!("{public}/pdf")).await;
    download.assert_ok();
    assert!(download.text().starts_with("%PDF-1.4"));
    app.post(&public)
        .from(&public)
        .form([
            ("decision", "accept"),
            ("name", "Jane"),
            ("email", "jane@client.co.ke"),
            ("agree", "1"),
        ])
        .await
        .assert_redirect_back();
    assert_eq!(quote_by_id(&workspace, hidden.id).await?.status, QuoteStatus::Accepted);

    let latest = draft_quote(&app, &owner, &workspace, &theirs).await?;
    let member_draft = draft_quote(&app, &member, &workspace, &mine).await?;
    assert_eq!(member_draft.number, latest.number + 1);

    Ok(())
}

#[laravel::test(app = with_app_url)]
async fn a_quote_downloads_as_a_pdf_and_travels_with_its_email(app: Application) -> laravel::Result<()> {
    let mail = mail::fake();
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let kilimo = company(&workspace, "Café Kilimo").await?;
    let mut payroll = deal(&workspace, &owner, "Payroll", 0, None).await?;
    reload(&workspace, async || {
        update!(payroll {
            company_id: Some(kilimo.id)
        })
        .await
    })
    .await?;
    let quote = draft_quote(&app, &owner, &workspace, &payroll).await?;
    let editor = format!("/quotes/{}", quote.id);
    app.put(&editor)
        .acting_as(&owner)
        .from(&editor)
        .form([
            ("title", "Payroll for Café Kilimo, Пейролл «Привет»"),
            ("valid_until", "2027-01-31"),
            ("tax_percent", "16"),
            ("terms", "Paid within 30 days (net). 中文 falls back."),
        ])
        .await
        .assert_redirect_back();
    app.post(format!("{editor}/lines"))
        .acting_as(&owner)
        .from(&editor)
        .form([
            ("name", "Setup – onsite"),
            ("description", "Two days of configuration and training"),
            ("quantity", "2"),
            ("unit_price", "25000"),
        ])
        .await
        .assert_redirect_back();

    let download = app.get(format!("{editor}/pdf")).acting_as(&owner).await;
    download.assert_ok().assert_download("Q-0001.pdf");
    let (bytes, _) = quotes::document(workspace.id, quote.id).await?;
    assert_well_formed_pdf(&bytes);
    let text = pdf::text(download.text().as_bytes());
    for want in [
        "Quote Q-0001",
        "Ksh 58,000",
        "Setup – onsite",
        "Café Kilimo",
        "Пейролл «Привет»",
        "Paid within 30 days (net).",
        "Tax 16%",
        "?? falls back",
    ] {
        assert!(text.contains(want), "the PDF is missing {want:?} in:\n{text}");
    }
    app.get(format!("{editor}/print")).acting_as(&owner).await.assert_ok();

    app.post(format!("{editor}/sending"))
        .acting_as(&owner)
        .from(&editor)
        .form([("email", "buyer@client.co.ke")])
        .await
        .assert_redirect_back();
    mail.assert_queued_where::<QuoteEmail>(|email| {
        email.mailable().reference == "Q-0001"
            && email.attachments().iter().any(|file| file.file_name() == "Q-0001.pdf")
    });
    let (sent, _) = quotes::document(workspace.id, quote.id).await?;
    assert!(pdf::text(&sent).contains("Accept or decline online"));

    let public = public_path(&latest_quote(&workspace).await?);
    app.get(format!("{public}/pdf"))
        .await
        .assert_ok()
        .assert_download("Q-0001.pdf");
    app.get("/q/not-a-token/pdf").await.assert_not_found();

    let (_, other) = owner_with_workspace("Globex").await?;
    let stranger = member_of(&other, Role::Owner).await?;
    app.get(format!("{editor}/pdf"))
        .acting_as(&stranger)
        .await
        .assert_not_found();

    Ok(())
}

#[laravel::test]
async fn a_long_quote_runs_onto_more_pages(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let fleet = deal(&workspace, &owner, "Fleet", 0, None).await?;
    let quote = draft_quote(&app, &owner, &workspace, &fleet).await?;
    let editor = format!("/quotes/{}", quote.id);
    for index in 1..=60 {
        let name = format!("Vehicle tracker {index}");
        app.post(format!("{editor}/lines"))
            .acting_as(&owner)
            .from(&editor)
            .form([("name", name.as_str()), ("quantity", "1"), ("unit_price", "1000")])
            .await
            .assert_redirect_back();
    }

    let body = app
        .get(format!("{editor}/pdf"))
        .acting_as(&owner)
        .await
        .assert_ok()
        .text();
    let (bytes, _) = quotes::document(workspace.id, quote.id).await?;
    assert_well_formed_pdf(&bytes);
    assert!(body.contains("/Count 2") || body.contains("/Count 3"));
    let text = pdf::text(body.as_bytes());
    assert!(text.contains("Vehicle tracker 60") && text.contains("Ksh 60,000"));

    Ok(())
}

#[laravel::test]
async fn big_discounts_wait_for_a_managers_approval(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    app.put("/settings/workspace")
        .acting_as(&owner)
        .from("/settings/workspace")
        .json(serde_json::json!({ "name": "Acme", "timezone": "Africa/Nairobi", "quote_approval_percent": "150" }))
        .await
        .assert_invalid(&["quote_approval_percent"]);
    app.put("/settings/workspace")
        .acting_as(&owner)
        .from("/settings/workspace")
        .form([
            ("name", "Acme"),
            ("timezone", "Africa/Nairobi"),
            ("quote_approval_percent", "10"),
        ])
        .await
        .assert_redirect_to("/settings/workspace");

    let payroll = deal(&workspace, &member, "Payroll", 10_000, None).await?;
    let quote = draft_quote(&app, &member, &workspace, &payroll).await?;
    let editor = format!("/quotes/{}", quote.id);
    let discount = async |user: &User, amount: &str| {
        app.put(&editor)
            .acting_as(user)
            .from(&editor)
            .form([
                ("title", "Payroll"),
                ("valid_until", "2027-01-31"),
                ("discount", amount),
            ])
            .await
            .assert_redirect_to(&editor);
    };

    discount(&member, "500").await;
    app.get(&editor)
        .acting_as(&member)
        .await
        .assert_inertia()
        .equals("approval.needed", false)
        .equals("approval.discount_bps", 500);
    discount(&member, "2000").await;
    app.post(format!("{editor}/sending"))
        .acting_as(&member)
        .from(&editor)
        .await
        .assert_invalid(&["quote"]);
    app.post(format!("{editor}/approval"))
        .acting_as(&member)
        .from(&editor)
        .await
        .assert_forbidden();
    app.post(format!("{editor}/approval"))
        .acting_as(&owner)
        .from(&editor)
        .await
        .assert_invalid(&["quote"]);

    app.post(format!("{editor}/approval-request"))
        .acting_as(&member)
        .from(&editor)
        .await
        .assert_redirect_to(&editor);
    let asked = notifications_of(&workspace, &owner, "quote_approval").await?;
    assert_eq!(asked.len(), 1);
    assert!(asked[0].title.contains("needs your approval"));
    app.post(format!("{editor}/approval"))
        .acting_as(&owner)
        .from(&editor)
        .await
        .assert_redirect_to(&editor);
    let told = notifications_of(&workspace, &member, "quote_approval").await?;
    assert_eq!(told.len(), 1);
    assert!(told[0].title.contains("was approved"));

    discount(&member, "3000").await;
    app.get(&editor)
        .acting_as(&member)
        .await
        .assert_inertia()
        .equals("approval.needed", true)
        .equals("quote.approved_discount_bps", 2000);
    discount(&member, "2000").await;
    app.post(format!("{editor}/sending"))
        .acting_as(&member)
        .from(&editor)
        .await
        .assert_redirect_to(&editor);

    let other = draft_quote(&app, &member, &workspace, &payroll).await?;
    let other_editor = format!("/quotes/{}", other.id);
    app.put(&other_editor)
        .acting_as(&member)
        .from(&other_editor)
        .form([
            ("title", "Payroll"),
            ("valid_until", "2027-01-31"),
            ("discount", "4000"),
        ])
        .await
        .assert_redirect_to(&other_editor);
    app.post(format!("{other_editor}/sending"))
        .acting_as(&owner)
        .from(&other_editor)
        .await
        .assert_redirect_to(&other_editor);
    let sent = latest_quote(&workspace).await?;
    assert_eq!(sent.status, QuoteStatus::Sent);
    assert_eq!(sent.approver_id, Some(owner.id));
    assert_eq!(sent.approved_discount_bps, Some(4000));

    Ok(())
}
