mod support;

use app::mail::{PortalCodeEmail, PortalInvitationEmail, RegistrationDecisionEmail};
use app::models::{Deal, DealRegistration, PortalUser, RegistrationStatus, Workspace};
use laravel::mail;
use laravel::testing::prelude::*;
use support::{deal, enable_partners, owner_with_workspace, partner, path, reload};

async fn portal_sign_in(
    app: &Application,
    mail: &laravel::mail::MailFake,
    workspace: &Workspace,
    email: &str,
) -> laravel::testing::TestResponse {
    let base = format!("/p/{}", workspace.slug);

    let sent = app.post(format!("{base}/login")).json(json!({ "email": email })).await;
    sent.assert_redirect_to(format!("{base}/login/code"));

    let code = mail
        .queued::<PortalCodeEmail>()
        .into_iter()
        .find(|queued| queued.has_to(email))
        .expect("portal code email queued")
        .mailable()
        .code
        .clone();
    assert_eq!(code.len(), 6);

    app.post(format!("{base}/login/code"))
        .with_cookies_from(&sent)
        .header("referer", format!("{base}/login/code"))
        .json(json!({ "code": "000000" }))
        .await
        .assert_invalid(&["code"]);

    let signed_in = app
        .post(format!("{base}/login/code"))
        .with_cookies_from(&sent)
        .header("referer", format!("{base}/login/code"))
        .json(json!({ "code": code }))
        .await;
    signed_in.assert_redirect_to(&base);
    signed_in
}

#[laravel::test]
async fn partners_sign_in_with_a_code_and_see_only_their_own_business(app: Application) -> laravel::Result<()> {
    let mail = mail::fake();
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    enable_partners(&workspace).await?;
    let savannah = partner(&workspace, "Savannah Systems", 1_000).await?;
    let lakeside = partner(&workspace, "Lakeside Tech", 1_000).await?;
    deal(&workspace, &owner, "Savannah's deal", 50_000, Some(savannah.id)).await?;
    deal(&workspace, &owner, "Lakeside's deal", 70_000, Some(lakeside.id)).await?;
    let won = deal(&workspace, &owner, "Savannah's win", 100_000, Some(savannah.id)).await?;

    let deal_page = path(&workspace, &format!("/deals/{}", won.id));
    app.post(format!("{deal_page}/outcome"))
        .acting_as(&owner)
        .header("referer", &deal_page)
        .json(json!({ "outcome": "won" }))
        .await
        .assert_redirect_to(&deal_page);

    let partner_page = path(&workspace, &format!("/partners/{}", savannah.id));
    app.post(format!("{partner_page}/portal-users"))
        .acting_as(&owner)
        .header("referer", &partner_page)
        .json(json!({
            "email": "wanjiku@savannah.co.ke",
            "name": "Wanjiku Mwangi",
        }))
        .await
        .assert_redirect_to(&partner_page);

    mail.assert_queued_where::<PortalInvitationEmail>(|queued| queued.has_to("wanjiku@savannah.co.ke"));

    app.get(format!("/p/{}", workspace.slug))
        .await
        .assert_redirect_to(format!("/p/{}/login", workspace.slug));
    app.post(format!("/p/{}/login", workspace.slug))
        .json(json!({ "email": "nobody@example.com" }))
        .await
        .assert_redirect_to(format!("/p/{}/login/code", workspace.slug));
    mail.assert_queued_times::<PortalCodeEmail>(0);

    let browser = portal_sign_in(&app, &mail, &workspace, "wanjiku@savannah.co.ke").await;
    app.get(format!("/p/{}", workspace.slug))
        .with_cookies_from(&browser)
        .await
        .assert_ok()
        .assert_inertia()
        .component("portal/Home")
        .has_count("deals", 2)
        .has_count("commissions", 1)
        .equals("totals.accrued", 10_000);

    let statement = app
        .get(format!("/p/{}/statement", workspace.slug))
        .with_cookies_from(&browser)
        .await;
    statement.assert_ok();
    let body = statement.text();
    assert!(body.contains("Savannah's win"), "statement = {body}");
    assert!(!body.contains("Lakeside"), "statement = {body}");

    let (_, other) = owner_with_workspace("Globex").await?;
    app.get(format!("/p/{}", other.slug))
        .with_cookies_from(&browser)
        .await
        .assert_not_found();
    enable_partners(&other).await?;
    app.get(format!("/p/{}", other.slug))
        .with_cookies_from(&browser)
        .await
        .assert_redirect_to(format!("/p/{}/login", other.slug));

    let signed_out = app
        .post(format!("/p/{}/logout", workspace.slug))
        .with_cookies_from(&browser)
        .await;
    signed_out.assert_redirect_to(format!("/p/{}/login", workspace.slug));
    app.get(format!("/p/{}", workspace.slug))
        .with_cookies_from(&signed_out)
        .await
        .assert_redirect_to(format!("/p/{}/login", workspace.slug));
    app.get(format!("/p/{}/statement", workspace.slug))
        .with_cookies_from(&signed_out)
        .await
        .assert_redirect_to(format!("/p/{}/login", workspace.slug));
    Ok(())
}

#[laravel::test]
async fn a_registered_deal_is_reviewed_and_becomes_a_deal(app: Application) -> laravel::Result<()> {
    let mail = mail::fake();
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let savannah = partner(&workspace, "Savannah Systems", 1_000).await?;
    let partner_page = path(&workspace, &format!("/partners/{}", savannah.id));

    app.post(format!("{partner_page}/portal-users"))
        .acting_as(&owner)
        .header("referer", &partner_page)
        .json(json!({
            "email": "wanjiku@savannah.co.ke",
            "name": "Wanjiku Mwangi",
        }))
        .await
        .assert_redirect_to(&partner_page);

    let browser = portal_sign_in(&app, &mail, &workspace, "wanjiku@savannah.co.ke").await;
    let home = format!("/p/{}", workspace.slug);
    app.post(format!("{home}/registrations"))
        .with_cookies_from(&browser)
        .header("referer", &home)
        .json(json!({
            "company_name": "Tumaini Academy",
            "contact_name": "Grace Atieno",
            "contact_email": "grace@tumaini.ac.ke",
            "estimated_value": "300000",
        }))
        .await
        .assert_redirect_to(&home);
    app.post(format!("{home}/registrations"))
        .with_cookies_from(&browser)
        .header("referer", &home)
        .json(json!({
            "company_name": "tumaini academy",
            "contact_name": "Again",
        }))
        .await
        .assert_invalid(&["company_name"]);

    let registration = reload(&workspace, async || {
        DealRegistration::query()
            .filter(DealRegistration::workspace_id.eq(workspace.id))
            .first_or_fail()
            .await
    })
    .await?;
    assert_eq!(registration.status, RegistrationStatus::Pending);
    assert_eq!(registration.estimated_value_minor, 300_000);

    app.get(&partner_page)
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("registrations", 1)
        .has_count("portal_users", 1);

    let decide_url = path(&workspace, &format!("/registrations/{}", registration.id));
    app.put(&decide_url)
        .acting_as(&owner)
        .header("referer", &partner_page)
        .json(json!({ "decision": "approve" }))
        .await
        .assert_redirect_to(&partner_page);
    app.put(&decide_url)
        .acting_as(&owner)
        .header("referer", &partner_page)
        .json(json!({ "decision": "reject" }))
        .await
        .assert_invalid(&["decision"]);

    let created = reload(&workspace, async || {
        Deal::query()
            .with((Deal::company, Deal::contact))
            .filter(Deal::workspace_id.eq(workspace.id) & Deal::title.eq("Tumaini Academy"))
            .first_or_fail()
            .await
    })
    .await?;
    assert_eq!(created.partner_id, Some(savannah.id));
    assert_eq!(created.value_minor, 300_000);
    assert_eq!(
        created.contact.as_ref().map(|contact| contact.first_name.as_str()),
        Some("Grace")
    );
    mail.assert_queued_where::<RegistrationDecisionEmail>(|queued| {
        queued.has_to("wanjiku@savannah.co.ke") && queued.subject().contains("approved")
    });
    Ok(())
}

#[laravel::test]
async fn revoked_portal_access_ends_the_session(app: Application) -> laravel::Result<()> {
    let mail = mail::fake();
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let savannah = partner(&workspace, "Savannah Systems", 1_000).await?;
    let partner_page = path(&workspace, &format!("/partners/{}", savannah.id));

    app.post(format!("{partner_page}/portal-users"))
        .acting_as(&owner)
        .header("referer", &partner_page)
        .json(json!({
            "email": "wanjiku@savannah.co.ke",
            "name": "Wanjiku Mwangi",
        }))
        .await
        .assert_redirect_to(&partner_page);

    let browser = portal_sign_in(&app, &mail, &workspace, "wanjiku@savannah.co.ke").await;

    let portal_user = reload(&workspace, async || {
        PortalUser::query()
            .filter(PortalUser::workspace_id.eq(workspace.id))
            .first_or_fail()
            .await
    })
    .await?;
    app.delete(path(&workspace, &format!("/portal-users/{}", portal_user.id)))
        .acting_as(&owner)
        .header("referer", &partner_page)
        .await
        .assert_redirect_to(&partner_page);

    app.get(format!("/p/{}", workspace.slug))
        .with_cookies_from(&browser)
        .await
        .assert_redirect_to(format!("/p/{}/login", workspace.slug));
    Ok(())
}
