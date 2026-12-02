mod support;

use app::mail::{
    CommissionApprovalEmail, DealAssignedEmail, DealWonEmail, InvitationEmail, MemberJoinedEmail, PasswordChangedEmail,
    ResetPasswordEmail, TaskDigestEmail, WelcomeEmail,
};
use app::models::{Activity, ActivityKind, Role, User, Workspace};
use app::notifications::{self, WorkspaceAlert};
use app::telegram::{self, TelegramMessage};
use laravel::http::client;
use laravel::model::{create, update};
use laravel::testing::prelude::*;
use laravel::{mail, notification};
use support::{deal, member_of, owner_with_workspace, partner, path, reload, stages};

fn with_telegram() -> Application {
    app::testing::configure()
        .with_envs([
            ("TELEGRAM_BOT_TOKEN", "123:secret-token"),
            ("TELEGRAM_API_URL", "https://api.telegram.org"),
        ])
        .create()
}

async fn connect_telegram(workspace: &Workspace) -> laravel::Result<Workspace> {
    let mut workspace = workspace.clone();
    update!(workspace {
        telegram_chat: "-1001234567890"
    })
    .await?;
    Ok(workspace)
}

#[laravel::test]
async fn registering_sends_a_welcome(app: Application) -> laravel::Result<()> {
    let mail = mail::fake();

    app.post("/register")
        .form([
            ("name", "Wanjiku Kamau"),
            ("email", "wanjiku@example.com"),
            ("password", "correct-horse-battery"),
            ("password_confirmation", "correct-horse-battery"),
            ("workspace", "Noria Labs"),
            ("currency", "KES"),
        ])
        .await
        .assert_redirect();

    mail.assert_queued_where::<WelcomeEmail>(|email| {
        email.has_to("wanjiku@example.com")
            && email.subject() == "Welcome to Noria CRM"
            && email
                .html()
                .unwrap_or_default()
                .contains("Welcome to Noria CRM, Wanjiku")
            && email.text().unwrap_or_default().contains("Add your products")
    });

    Ok(())
}

#[laravel::test]
async fn an_invitation_is_emailed_with_its_link(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let mail = mail::fake();

    app.post(path(&workspace, "/invitations"))
        .acting_as(&owner)
        .form([("email", "baraka@example.com"), ("role", "admin")])
        .await
        .assert_redirect();

    mail.assert_queued_where::<InvitationEmail>(|email| {
        email.has_to("baraka@example.com")
            && email.subject() == format!("{} invited you to Acme on Noria CRM", owner.name)
            && email.mailable().url.contains("/invitations/")
            && email
                .html()
                .unwrap_or_default()
                .contains("as an <strong>admin</strong>")
    });

    Ok(())
}

#[laravel::test]
async fn the_inviter_hears_when_someone_joins(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let (_, token) =
        app::actions::workspaces::invite(workspace.id, owner.id, "baraka@example.com", Role::Member).await?;
    let mail = mail::fake();

    app.post(format!("/invitations/{token}"))
        .form([
            ("name", "Baraka"),
            ("password", "a-long-passphrase"),
            ("password_confirmation", "a-long-passphrase"),
        ])
        .await
        .assert_redirect();

    mail.assert_queued_where::<MemberJoinedEmail>(|email| {
        email.has_to(owner.email.as_str()) && email.subject() == "Baraka joined Acme"
    });

    Ok(())
}

#[laravel::test]
async fn a_forgotten_password_can_be_reset_from_the_email(app: Application) -> laravel::Result<()> {
    let user = User::factory().create().await?;
    let mail = mail::fake();

    app.post("/forgot-password")
        .form([("email", user.email.as_str())])
        .await
        .assert_redirect();

    let queued = mail.queued::<ResetPasswordEmail>();
    assert_eq!(queued.len(), 1);
    let url = queued[0].mailable().url.clone();
    let token = url
        .split("/reset-password/")
        .nth(1)
        .and_then(|rest| rest.split('?').next())
        .expect("token")
        .to_owned();

    app.get(format!(
        "/reset-password/{token}?email={}",
        user.email.replace('@', "%40")
    ))
    .await
    .assert_inertia()
    .component("auth/ResetPassword")
    .equals("expired", false);

    app.post("/reset-password")
        .form([
            ("token", token.as_str()),
            ("email", user.email.as_str()),
            ("password", "a-brand-new-passphrase"),
            ("password_confirmation", "a-brand-new-passphrase"),
        ])
        .await
        .assert_redirect()
        .assert_authenticated_as(&user);

    mail.assert_queued_where::<PasswordChangedEmail>(|email| email.has_to(user.email.as_str()));

    app.post("/forgot-password")
        .form([("email", "nobody@example.com")])
        .await
        .assert_redirect();
    mail.assert_queued_times::<ResetPasswordEmail>(1);

    Ok(())
}

#[laravel::test]
async fn winning_a_partner_deal_tells_the_managers_and_the_group(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let workspace = connect_telegram(&workspace).await?;
    let admin = member_of(&workspace, Role::Admin).await?;
    let seller = member_of(&workspace, Role::Member).await?;
    let reseller = partner(&workspace, "Reseller Ltd", 1_000).await?;
    let sold = deal(&workspace, &seller, "Licences", 5_000_000, Some(reseller.id)).await?;
    let mail = mail::fake();
    let notifications = notification::fake();

    app.post(path(&workspace, &format!("/deals/{}/outcome", sold.id)))
        .acting_as(&seller)
        .form([("outcome", "won")])
        .await
        .assert_redirect();

    mail.assert_queued_times::<DealWonEmail>(2);
    mail.assert_queued_where::<DealWonEmail>(|email| email.has_to(owner.email.as_str()));
    mail.assert_queued_where::<DealWonEmail>(|email| {
        email.has_to(admin.email.as_str())
            && email.mailable().value == "KES 50,000"
            && email.mailable().commission.as_deref() == Some("KES 5,000 at 10%")
    });
    mail.assert_queued_times::<CommissionApprovalEmail>(2);

    notifications.assert_sent_times::<WorkspaceAlert>(2);
    notifications.assert_sent_to_where::<WorkspaceAlert>(&workspace, |sent| {
        sent.notification().message.html().contains("Deal won")
    });

    Ok(())
}

#[laravel::test]
async fn nothing_goes_to_telegram_without_a_group(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let sold = deal(&workspace, &owner, "Licences", 5_000, None).await?;
    let notifications = notification::fake();

    app.post(path(&workspace, &format!("/deals/{}/outcome", sold.id)))
        .acting_as(&owner)
        .form([("outcome", "lost"), ("lost_reason", "Price")])
        .await
        .assert_redirect();

    notifications.assert_nothing_sent();

    Ok(())
}

#[laravel::test]
async fn handing_a_deal_to_someone_emails_them(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let seller = member_of(&workspace, Role::Member).await?;
    let stage_id = stages(&workspace).await?.remove(0).id.to_string();
    let seller_id = seller.id.to_string();
    let mail = mail::fake();

    app.post(path(&workspace, "/deals"))
        .acting_as(&owner)
        .form([
            ("title", "Fleet tracking"),
            ("pipeline_stage_id", stage_id.as_str()),
            ("owner_id", seller_id.as_str()),
        ])
        .await
        .assert_redirect();

    mail.assert_queued_where::<DealAssignedEmail>(|email| {
        email.has_to(seller.email.as_str()) && email.subject() == "You now own Fleet tracking"
    });

    app.post(path(&workspace, "/deals"))
        .acting_as(&owner)
        .form([("title", "My own deal"), ("pipeline_stage_id", stage_id.as_str())])
        .await
        .assert_redirect();

    mail.assert_queued_times::<DealAssignedEmail>(1);

    Ok(())
}

#[laravel::test]
async fn the_digest_lists_overdue_and_today_for_each_assignee(_app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let mail = mail::fake();

    reload(&workspace, async || {
        for (subject, due) in [
            ("Overdue call", laravel::now().minus(30.hours())),
            (
                "Today's demo",
                laravel::now()
                    .in_tz(&workspace.timezone)?
                    .start_of_day()?
                    .plus(23.hours()),
            ),
            ("Next week", laravel::now().plus(7.days())),
        ] {
            create!(Activity {
                workspace_id: workspace.id,
                kind: ActivityKind::Task,
                subject,
                due_at: due.timestamp(),
                assignee_id: owner.id,
                creator_id: owner.id,
            })
            .await?;
        }
        Ok(())
    })
    .await?;

    assert_eq!(notifications::task_digests(&workspace).await?, 1);

    mail.assert_queued_where::<TaskDigestEmail>(|email| {
        let digest = email.mailable();
        email.has_to(owner.email.as_str())
            && digest.overdue.len() == 1
            && digest.today.iter().any(|task| task.subject == "Today's demo")
            && !digest.today.iter().any(|task| task.subject == "Next week")
    });

    Ok(())
}

#[laravel::test(app = with_telegram)]
async fn telegram_messages_are_sent_as_html_with_link_buttons(_app: Application) -> laravel::Result<()> {
    let http = client::fake().with("api.telegram.org/*", serde_json::json!({ "ok": true }));

    let message = TelegramMessage::titled("🏆", "Deal won")
        .headline("Tills & printers")
        .figure("Value", "KES 54,000")
        .button("Open deal", "https://crm.noria.co.ke/w/acme/deals/1");

    telegram::deliver("-1001234567890", &message).await?;

    http.assert_sent(|request| {
        let body = request.data();
        request.url() == "https://api.telegram.org/bot123:secret-token/sendMessage"
            && body["chat_id"] == "-1001234567890"
            && body["parse_mode"] == "HTML"
            && body["text"]
                .as_str()
                .is_some_and(|text| text.contains("<b>Tills &amp; printers</b>"))
            && body["reply_markup"]["inline_keyboard"][0][0]["text"] == "Open deal"
    });

    Ok(())
}

#[laravel::test(app = with_telegram)]
async fn a_refusal_names_telegrams_reason_and_never_the_token(_app: Application) -> laravel::Result<()> {
    let _http = client::fake().with(
        "api.telegram.org/*",
        client::response()
            .status(400)
            .json(serde_json::json!({ "ok": false, "description": "Bad Request: chat not found" })),
    );

    let error = telegram::deliver("-100999", &TelegramMessage::titled("🔔", "Test"))
        .await
        .expect_err("refused");
    let text = error.to_string();

    assert!(text.contains("chat not found"), "{text}");
    assert!(!text.contains("secret-token"), "{text}");

    let _offline = client::fake().with("api.telegram.org/*", client::failed_connection());
    let offline = telegram::deliver("-100999", &TelegramMessage::titled("🔔", "Test"))
        .await
        .expect_err("offline");
    assert!(!offline.to_string().contains("secret-token"));

    Ok(())
}
