mod support;

use app::mail::{PasswordChangedEmail, SignInCodeEmail};
use app::models::{User, UserIdentity};
use laravel::auth::social::{self, Provider};
use laravel::mail::{self, MailFake};
use laravel::model::update;
use laravel::testing::prelude::*;
use support::{owner_with_workspace, path};

fn with_google() -> Application {
    app::testing::configure()
        .with_envs([
            ("GOOGLE_CLIENT_ID", "client-id"),
            ("GOOGLE_CLIENT_SECRET", "client-secret"),
        ])
        .create()
}

async fn send_code(app: &Application, mail: &MailFake, email: &str) -> String {
    app.post("/login/code").form([("email", email)]).await.assert_redirect();

    mail.queued::<SignInCodeEmail>()
        .last()
        .expect("a sign-in code email")
        .mailable()
        .code
        .clone()
}

#[laravel::test]
async fn an_emailed_code_signs_a_person_in(app: Application) -> laravel::Result<()> {
    let user = User::factory().create().await?;
    let mail = mail::fake();

    let code = send_code(&app, &mail, &user.email.to_uppercase()).await;
    mail.assert_queued_where::<SignInCodeEmail>(|email| {
        email.has_to(user.email.as_str()) && email.subject() == format!("{code} is your Noria CRM sign-in code")
    });

    app.get(format!("/login/code?email={}", user.email))
        .await
        .assert_inertia()
        .component("auth/Code")
        .equals("email", user.email.as_str());

    app.post("/login/code/verify")
        .form([("email", user.email.as_str()), ("code", code.as_str())])
        .await
        .assert_redirect_to("/workspaces")
        .assert_authenticated_as(&user);

    Ok(())
}

#[laravel::test]
async fn a_code_works_once(app: Application) -> laravel::Result<()> {
    let user = User::factory().create().await?;
    let mail = mail::fake();
    let code = send_code(&app, &mail, &user.email).await;
    let attempt = [("email", user.email.as_str()), ("code", code.as_str())];

    app.post("/login/code/verify")
        .form(attempt)
        .await
        .assert_authenticated();

    app.post("/login/code/verify")
        .form(attempt)
        .await
        .assert_invalid(&["code"])
        .assert_guest();

    Ok(())
}

#[laravel::test]
async fn five_wrong_codes_lock_out_even_the_right_one(app: Application) -> laravel::Result<()> {
    let user = User::factory().create().await?;
    let mail = mail::fake();
    let code = send_code(&app, &mail, &user.email).await;
    let wrong = if code == "000000" { "111111" } else { "000000" };

    for _ in 0..5 {
        app.post("/login/code/verify")
            .form([("email", user.email.as_str()), ("code", wrong)])
            .await
            .assert_invalid(&["code"]);
    }

    app.post("/login/code/verify")
        .form([("email", user.email.as_str()), ("code", code.as_str())])
        .await
        .assert_invalid(&["code"])
        .assert_guest();

    Ok(())
}

#[laravel::test]
async fn codes_cannot_be_asked_for_endlessly(app: Application) -> laravel::Result<()> {
    let _mail = mail::fake();

    for _ in 0..3 {
        app.post("/login/code")
            .form([("email", "someone@example.com")])
            .await
            .assert_redirect();
    }

    app.post("/login/code")
        .form([("email", "someone@example.com")])
        .await
        .assert_invalid(&["email"]);

    Ok(())
}

#[laravel::test]
async fn a_new_email_confirmed_by_code_sets_up_a_workspace_without_a_password(app: Application) -> laravel::Result<()> {
    let mail = mail::fake();
    let code = send_code(&app, &mail, "wanjiku@example.com").await;

    let verified = app
        .post("/login/code/verify")
        .form([("email", "wanjiku@example.com"), ("code", code.as_str())])
        .await;
    verified.assert_redirect_to("/register").assert_guest();

    app.get("/register")
        .with_cookies_from(&verified)
        .await
        .assert_inertia()
        .component("auth/Register")
        .equals("email", "wanjiku@example.com");

    app.post("/register")
        .with_cookies_from(&verified)
        .form([
            ("name", "Wanjiku Kamau"),
            ("workspace", "Noria Technologies"),
            ("currency", "KES"),
        ])
        .await
        .assert_redirect_to("/w/noria-technologies")
        .assert_authenticated();

    let user = User::first_where(User::email.eq("wanjiku@example.com"))
        .await?
        .expect("user");
    assert!(user.password.is_none());
    assert!(user.email_verified_at.is_some());

    Ok(())
}

#[laravel::test]
async fn finishing_sign_up_needs_a_confirmed_email(app: Application) -> laravel::Result<()> {
    app.post("/register")
        .form([("name", "Mallory"), ("workspace", "Mallory Ltd"), ("currency", "KES")])
        .await
        .assert_redirect_to("/register")
        .assert_guest();

    assert_eq!(User::query().count().await?, 0);

    Ok(())
}

#[laravel::test]
async fn confirming_an_unverified_address_clears_the_password_someone_else_chose(
    app: Application,
) -> laravel::Result<()> {
    let mut squatted = User::factory().create().await?;
    update!(squatted {
        email_verified_at: None::<laravel::time::Timestamp>
    })
    .await?;
    let mail = mail::fake();
    let code = send_code(&app, &mail, &squatted.email).await;

    app.post("/login/code/verify")
        .form([("email", squatted.email.as_str()), ("code", code.as_str())])
        .await
        .assert_authenticated_as(&squatted);

    let owner = User::find_or_fail(squatted.id).await?;
    assert!(owner.password.is_none());
    assert!(owner.email_verified_at.is_some());

    Ok(())
}

#[laravel::test]
async fn the_sign_in_page_offers_only_the_providers_that_are_configured(_app: Application) -> laravel::Result<()> {
    app::testing::configure()
        .create()
        .get("/login")
        .await
        .assert_inertia()
        .component("auth/Login")
        .has_count("providers", 0);

    with_google()
        .get("/login")
        .await
        .assert_inertia()
        .has_count("providers", 1)
        .equals("providers.0.name", "google")
        .equals("providers.0.label", "Google");

    Ok(())
}

#[laravel::test(app = with_google)]
async fn google_signs_in_the_person_with_that_verified_email_and_links_them(app: Application) -> laravel::Result<()> {
    let user = User::factory().create().await?;
    let social = social::fake().with(
        Provider::GOOGLE,
        social::User::fake("google-123")
            .name("Wanjiku")
            .verified_email(user.email.clone()),
    );

    app.get("/auth/google/redirect").await.assert_redirect();
    social.assert_redirected(Provider::GOOGLE);

    app.get("/auth/google/callback")
        .await
        .assert_redirect_to("/workspaces")
        .assert_authenticated_as(&user);

    let identity = UserIdentity::first_where(UserIdentity::subject.eq("google-123"))
        .await?
        .expect("identity");
    assert_eq!(identity.user_id, user.id);
    assert_eq!(identity.provider, "google");

    app.get("/auth/google/callback").await.assert_authenticated_as(&user);
    assert_eq!(UserIdentity::query().count().await?, 1);

    Ok(())
}

#[laravel::test(app = with_google)]
async fn a_linked_google_account_signs_in_after_its_email_changes(app: Application) -> laravel::Result<()> {
    let user = User::factory().create().await?;
    let _social = social::fake().with(
        Provider::GOOGLE,
        social::User::fake("google-123").verified_email(user.email.clone()),
    );
    app.get("/auth/google/callback").await.assert_authenticated_as(&user);

    let _social = social::fake().with(
        Provider::GOOGLE,
        social::User::fake("google-123").verified_email("renamed@example.com"),
    );
    app.get("/auth/google/callback").await.assert_authenticated_as(&user);

    Ok(())
}

#[laravel::test(app = with_google)]
async fn a_new_google_user_finishes_sign_up_with_their_name_filled_in(app: Application) -> laravel::Result<()> {
    let _social = social::fake().with(
        Provider::GOOGLE,
        social::User::fake("google-456")
            .name("Baraka Otieno")
            .verified_email("Baraka@Example.com"),
    );

    let back = app.get("/auth/google/callback").await;
    back.assert_redirect_to("/register").assert_guest();

    app.get("/register")
        .with_cookies_from(&back)
        .await
        .assert_inertia()
        .equals("email", "baraka@example.com")
        .equals("name", "Baraka Otieno")
        .equals("provider", "Google");

    app.post("/register")
        .with_cookies_from(&back)
        .form([
            ("name", "Baraka Otieno"),
            ("workspace", "Otieno Traders"),
            ("currency", "KES"),
        ])
        .await
        .assert_redirect_to("/w/otieno-traders");

    let user = User::first_where(User::email.eq("baraka@example.com"))
        .await?
        .expect("user");
    let identity = UserIdentity::first_where(UserIdentity::user_id.eq(user.id))
        .await?
        .expect("identity");
    assert_eq!(identity.subject, "google-456");

    Ok(())
}

#[laravel::test(app = with_google)]
async fn google_without_a_verified_email_is_sent_back_to_sign_in(app: Application) -> laravel::Result<()> {
    let user = User::factory().create().await?;
    let _social = social::fake().with(
        Provider::GOOGLE,
        social::User::fake("google-789").unverified_email(user.email.clone()),
    );

    app.get("/auth/google/callback")
        .await
        .assert_redirect_to("/login")
        .assert_guest();

    assert_eq!(UserIdentity::query().count().await?, 0);

    Ok(())
}

#[laravel::test(app = with_google)]
async fn cancelling_at_google_returns_to_sign_in(app: Application) -> laravel::Result<()> {
    let _social = social::fake().denied(Provider::GOOGLE);

    app.get("/auth/google/callback")
        .await
        .assert_redirect_to("/login")
        .assert_guest();

    Ok(())
}

#[laravel::test(app = with_google)]
async fn providers_outside_the_list_are_not_found(app: Application) -> laravel::Result<()> {
    app.get("/auth/github/redirect").await.assert_not_found();
    app.get("/auth/github/callback").await.assert_not_found();

    Ok(())
}

#[laravel::test(app = with_google)]
async fn a_signed_in_person_links_and_unlinks_google_from_their_account(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let account = path(&workspace, "/account");
    let _social = social::fake().with(
        Provider::GOOGLE,
        social::User::fake("google-321").verified_email("personal@gmail.com"),
    );

    let started = app
        .get(format!("/auth/google/redirect?to={account}"))
        .acting_as(&owner)
        .await;

    app.get("/auth/google/callback")
        .with_cookies_from(&started)
        .acting_as(&owner)
        .await
        .assert_redirect_to(&account);

    let page = app.get(&account).acting_as(&owner).await;
    page.assert_inertia()
        .component("account/Show")
        .has_count("identities", 1)
        .equals("identities.0.email", "personal@gmail.com")
        .equals("has_password", true);

    let identity = UserIdentity::first_where(UserIdentity::user_id.eq(owner.id))
        .await?
        .expect("identity");

    app.delete(format!("{account}/identities/{}", identity.id))
        .acting_as(&owner)
        .await
        .assert_redirect();

    assert_eq!(UserIdentity::query().count().await?, 0);

    Ok(())
}

#[laravel::test(app = with_google)]
async fn a_google_account_linked_to_someone_else_is_not_moved(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let other = User::factory().create().await?;
    let _social = social::fake().with(
        Provider::GOOGLE,
        social::User::fake("google-999").verified_email(other.email.clone()),
    );
    app.get("/auth/google/callback").await.assert_authenticated_as(&other);

    app.get("/auth/google/callback")
        .acting_as(&owner)
        .await
        .assert_redirect_to("/workspaces");

    let identity = UserIdentity::first_where(UserIdentity::subject.eq("google-999"))
        .await?
        .expect("identity");
    assert_eq!(identity.user_id, other.id);

    app.get(path(&workspace, "/account"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("identities", 0);

    Ok(())
}

#[laravel::test]
async fn a_password_is_optional_and_can_be_set_changed_and_removed(app: Application) -> laravel::Result<()> {
    let mail = mail::fake();
    let (mut owner, workspace) = owner_with_workspace("Acme").await?;
    update!(owner {
        password: None::<laravel::hash::PasswordHash>
    })
    .await?;
    let password = path(&workspace, "/account/password");

    app.put(&password)
        .acting_as(&owner)
        .form([
            ("password", "first-long-passphrase"),
            ("password_confirmation", "first-long-passphrase"),
        ])
        .await
        .assert_redirect();
    mail.assert_queued_where::<PasswordChangedEmail>(|email| email.subject() == "Your Noria CRM password was set");

    app.post("/login")
        .form([("email", owner.email.as_str()), ("password", "first-long-passphrase")])
        .await
        .assert_authenticated_as(&owner);

    let owner = User::find_or_fail(owner.id).await?;

    app.put(&password)
        .acting_as(&owner)
        .form([
            ("password", "second-long-passphrase"),
            ("password_confirmation", "second-long-passphrase"),
        ])
        .await
        .assert_invalid(&["current_password"]);

    app.put(&password)
        .acting_as(&owner)
        .form([
            ("current_password", "first-long-passphrase"),
            ("password", "second-long-passphrase"),
            ("password_confirmation", "second-long-passphrase"),
        ])
        .await
        .assert_redirect();

    let owner = User::find_or_fail(owner.id).await?;

    app.delete(&password)
        .acting_as(&owner)
        .form([("current_password", "wrong-passphrase")])
        .await
        .assert_invalid(&["current_password"]);

    app.delete(&password)
        .acting_as(&owner)
        .form([("current_password", "second-long-passphrase")])
        .await
        .assert_redirect();
    mail.assert_queued_where::<PasswordChangedEmail>(|email| email.subject() == "Your Noria CRM password was removed");

    assert!(User::find_or_fail(owner.id).await?.password.is_none());

    app.post("/login")
        .form([("email", owner.email.as_str()), ("password", "second-long-passphrase")])
        .await
        .assert_guest();

    Ok(())
}

#[laravel::test]
async fn an_invited_person_joins_without_a_password(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let (_, token) =
        app::actions::workspaces::invite(workspace.id, owner.id, "amina@example.com", app::models::Role::Member)
            .await?;

    app.post(format!("/invitations/{token}"))
        .form([("name", "Amina")])
        .await
        .assert_redirect_to(path(&workspace, ""))
        .assert_authenticated();

    let joined = User::first_where(User::email.eq("amina@example.com"))
        .await?
        .expect("user");
    assert!(joined.password.is_none());

    Ok(())
}

#[laravel::test]
async fn opening_an_invitation_signed_out_returns_there_after_sign_in(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let invitee = User::factory().create().await?;
    let (_, token) =
        app::actions::workspaces::invite(workspace.id, owner.id, &invitee.email, app::models::Role::Member).await?;
    let mail = mail::fake();

    let opened = app.get(format!("/invitations/{token}")).await;

    app.post("/login/code")
        .with_cookies_from(&opened)
        .form([("email", invitee.email.as_str())])
        .await;
    let code = mail.queued::<SignInCodeEmail>()[0].mailable().code.clone();

    app.post("/login/code/verify")
        .with_cookies_from(&opened)
        .form([("email", invitee.email.as_str()), ("code", code.as_str())])
        .await
        .assert_redirect_to(laravel::url::to(&format!("/invitations/{token}")));

    Ok(())
}
