mod support;

use app::mail::{
    CommissionApprovalEmail, DealAssignedEmail, DealWonEmail, InvitationEmail, MemberJoinedEmail, PasswordChangedEmail,
    ResetPasswordEmail, TaskDigestEmail, WelcomeEmail,
};
use app::models::{Activity, ActivityKind, Role, User, Workspace};
use app::notifications::{self, WorkspaceAlert};
use app::reach::{self, Failure, Outbox, Outgoing};
use app::telegram::{self, TelegramMessage};
use laravel::http::client;
use laravel::model::{create, update};
use laravel::testing::prelude::*;
use laravel::{mail, notification, queue};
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
        .with_session(json!({ "pending_sign_up": { "email": "wanjiku@example.com" } }))
        .form([
            ("name", "Wanjiku Kamau"),
            ("workspace", "Noria Technologies"),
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
            && email.mailable().value == "Ksh 50,000"
            && email.mailable().commission.as_deref() == Some("Ksh 5,000 at 10%")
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
        .figure("Value", "Ksh 54,000")
        .button("Open deal", "https://crm.noria.co.ke/w/acme/deals/1");

    telegram::deliver_direct("-1001234567890", &message).await?;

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

    let error = telegram::deliver_direct("-100999", &TelegramMessage::titled("🔔", "Test"))
        .await
        .expect_err("refused");
    let text = error.to_string();

    assert!(text.contains("chat not found"), "{text}");
    assert!(!text.contains("secret-token"), "{text}");

    let _offline = client::fake().with("api.telegram.org/*", client::failed_connection());
    let offline = telegram::deliver_direct("-100999", &TelegramMessage::titled("🔔", "Test"))
        .await
        .expect_err("offline");
    assert!(!offline.to_string().contains("secret-token"));

    Ok(())
}

fn with_reach() -> Application {
    app::testing::configure()
        .with_envs([
            ("MAIL_MAILER", "reach"),
            ("MAIL_FROM_ADDRESS", "hello@noria.co.ke"),
            ("MAIL_FROM_NAME", "Noria CRM"),
            ("REACH_URL", "https://reach.test/"),
            ("REACH_KEY", "reach_test_secret"),
            ("REACH_RETRY_WINDOW", "5"),
            ("REACH_TELEGRAM_SENDER", "11111111-2222-3333-4444-555555555555"),
        ])
        .create()
}

fn with_reach_and_a_fallback() -> Application {
    app::testing::configure()
        .with_envs([
            ("MAIL_MAILER", "reach"),
            ("MAIL_SIGNIN_FALLBACK", "log"),
            ("REACH_URL", "https://reach.test"),
            ("REACH_KEY", "reach_test_secret"),
            ("REACH_ATTEMPTS", "1"),
        ])
        .create()
}

fn accepted() -> serde_json::Value {
    serde_json::json!({ "id": "01a2-reach-message", "status": "queued" })
}

#[laravel::test(app = with_reach)]
async fn email_goes_to_reach_with_a_key_that_survives_retries(_app: Application) -> laravel::Result<()> {
    let user = User::factory().create().await?;
    let http = client::fake().with("reach.test/*", client::sequence().push(503).push(accepted()));

    let welcome = WelcomeEmail {
        name: "Wanjiku".into(),
        email: user.email.clone(),
        workspace: "Noria Technologies".into(),
        url: "https://crm.noria.co.ke/w/noria".into(),
    };
    mail::mailer("reach").to(&user).send(welcome).await?;

    http.assert_sent_count(2);
    let requests = http.sent();
    let keys: Vec<_> = requests
        .iter()
        .map(|request| request.header("idempotency-key").map(str::to_owned))
        .collect();
    assert_eq!(keys[0], keys[1]);
    assert!(
        keys[0]
            .as_deref()
            .is_some_and(|key| key.starts_with("crm:email:") && key.ends_with(":0"))
    );

    let body = requests[1].data();
    assert_eq!(requests[1].url(), "https://reach.test/v1/messages");
    assert!(requests[1].has_header("authorization", "Bearer reach_test_secret"));
    assert_eq!(body["channel"], "email");
    assert_eq!(body["to"], user.email.to_lowercase());
    assert_eq!(body["from"], "hello@noria.co.ke");
    assert_eq!(body["from_name"], "Noria CRM");
    assert_eq!(body["subject"], "Welcome to Noria CRM");
    assert!(body["html"].as_str().is_some_and(|html| html.contains("Wanjiku")));
    assert!(body["text"].is_string());
    assert!(body.get("sensitive").is_none());

    Ok(())
}

#[laravel::test(app = with_reach)]
async fn sign_in_codes_resets_and_invitations_are_sent_as_sensitive(app: Application) -> laravel::Result<()> {
    let http = client::fake().with("reach.test/*", accepted());

    app.post("/login/code")
        .form([("email", "amina@example.com")])
        .await
        .assert_redirect();

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    app.post(path(&workspace, "/invitations"))
        .acting_as(&owner)
        .form([("email", "baraka@example.com"), ("role", "member")])
        .await
        .assert_redirect();

    let sensitive: Vec<String> = http
        .sent()
        .iter()
        .filter(|request| request.data()["sensitive"] == true)
        .map(|request| request.data()["subject"].as_str().unwrap_or_default().to_owned())
        .collect();

    assert!(
        sensitive
            .iter()
            .any(|subject| subject.ends_with("is your Noria CRM sign-in code"))
    );
    assert!(sensitive.iter().any(|subject| subject.contains("invited you to Acme")));
    http.assert_not_sent(|request| {
        request.data()["subject"]
            .as_str()
            .is_some_and(|subject| subject.starts_with("Welcome"))
            && request.data()["sensitive"] == true
    });

    Ok(())
}

#[laravel::test(app = with_reach)]
async fn a_refusal_is_not_retried_and_says_why(_app: Application) -> laravel::Result<()> {
    let http = client::fake().with(
        "reach.test/*",
        client::response().status(422).json(serde_json::json!({
            "error": { "code": "validation_error", "message": "to must be one bare email address", "request_id": "req_1" }
        })),
    );

    let failure = reach::send(&Outgoing::sms("+254712345678", "Hi", "test-1"))
        .await
        .expect_err("refused");

    http.assert_sent_count(1);
    assert!(matches!(failure, Failure::Refused { status: 422, .. }));
    assert!(failure.to_string().contains("to must be one bare email address"));
    assert!(!failure.to_string().contains("reach_test_secret"));

    Ok(())
}

#[laravel::test(app = with_reach)]
async fn busy_and_unreachable_reach_is_retried_with_the_same_key(_app: Application) -> laravel::Result<()> {
    let http = client::fake().with(
        "reach.test/*",
        client::sequence()
            .push(client::failed_connection())
            .push(
                client::response()
                    .status(409)
                    .json(serde_json::json!({ "error": { "code": "request_in_progress", "message": "In progress" } })),
            )
            .push(accepted()),
    );

    let started = std::time::Instant::now();
    let sent = reach::send(&Outgoing::sms("+254712345678", "Your code is 4829", "code-7").sensitive())
        .await
        .expect("accepted on the third try");

    assert_eq!(sent.id.as_deref(), Some("01a2-reach-message"));
    http.assert_sent_count(3);
    assert!(
        http.sent()
            .iter()
            .all(|request| request.has_header("idempotency-key", "crm:sms:code-7"))
    );
    assert!(started.elapsed() < std::time::Duration::from_secs(5));

    Ok(())
}

#[laravel::test(app = with_reach)]
async fn when_reach_stays_down_the_message_waits_in_the_outbox(_app: Application) -> laravel::Result<()> {
    let _http = client::fake().with("reach.test/*", 503);
    let queue = queue::fake().only::<Outbox>();

    reach::deliver(Outgoing::sms("+254712345678", "Deal won", "alert-9")).await?;

    queue.assert_pushed_times::<Outbox>(1);

    Ok(())
}

#[laravel::test(app = with_reach)]
async fn the_outbox_sends_once_reach_is_back(_app: Application) -> laravel::Result<()> {
    let http = client::fake().with(
        "reach.test/*",
        client::sequence().push(503).push(503).push(503).push(accepted()),
    );

    reach::deliver(Outgoing::sms("+254712345678", "Deal won", "alert-10")).await?;

    http.assert_sent_count(4);
    assert!(
        http.sent()
            .iter()
            .all(|request| request.has_header("idempotency-key", "crm:sms:alert-10"))
    );

    Ok(())
}

#[laravel::test(app = with_reach)]
async fn workspace_alerts_go_to_reach_with_link_buttons(_app: Application) -> laravel::Result<()> {
    let (_, workspace) = owner_with_workspace("Acme").await?;
    let workspace = connect_telegram(&workspace).await?;
    let http = client::fake().with("reach.test/*", accepted());

    let message = TelegramMessage::titled("🏆", "Deal won")
        .headline("Tills & printers")
        .button("Open deal", "https://crm.noria.co.ke/w/acme/deals/1");
    notifications::alert(&workspace, message.clone()).await?;

    http.assert_sent(|request| {
        let body = request.data();
        request.has_header("idempotency-key", &format!("crm:telegram:{}", message.key()))
            && body["channel"] == "telegram"
            && body["to"] == "-1001234567890"
            && body["sender_id"] == "11111111-2222-3333-4444-555555555555"
            && body["parse_mode"] == "HTML"
            && body["disable_link_preview"] == true
            && body["text"]
                .as_str()
                .is_some_and(|text| text.contains("<b>Tills &amp; printers</b>"))
            && body["buttons"][0]["text"] == "Open deal"
            && body["buttons"][0]["url"] == "https://crm.noria.co.ke/w/acme/deals/1"
    });

    Ok(())
}

#[laravel::test]
async fn without_reach_workspace_alerts_are_logged_not_lost(_app: Application) -> laravel::Result<()> {
    let (_, workspace) = owner_with_workspace("Acme").await?;
    let workspace = connect_telegram(&workspace).await?;
    let http = client::fake();

    notifications::alert(&workspace, TelegramMessage::titled("🏆", "Deal won")).await?;

    http.assert_sent_count(0);

    Ok(())
}

#[laravel::test(app = with_reach_and_a_fallback)]
async fn a_sign_in_code_falls_back_when_reach_is_unreachable(app: Application) -> laravel::Result<()> {
    let http = client::fake().with("reach.test/*", client::failed_connection());
    let queue = queue::fake().only::<Outbox>();

    app.post("/login/code")
        .form([("email", "amina@example.com")])
        .await
        .assert_redirect();

    http.assert_sent_count(1);
    queue.assert_nothing_pushed();

    Ok(())
}

#[laravel::test(app = with_reach)]
async fn whatsapp_templates_carry_their_body_parameters(_app: Application) -> laravel::Result<()> {
    let http = client::fake().with("reach.test/*", accepted());

    reach::send(&Outgoing::whatsapp_template(
        "+254712345678",
        "deal_won",
        "en",
        &["Tills", "Ksh 54,000"],
        "deal-won-1",
    ))
    .await
    .expect("accepted");

    http.assert_sent(|request| {
        let body = request.data();
        request.has_header("idempotency-key", "crm:whatsapp:deal-won-1")
            && body["channel"] == "whatsapp"
            && body["template"]["name"] == "deal_won"
            && body["template"]["language"]["code"] == "en"
            && body["template"]["components"][0]["parameters"][1]["text"] == "Ksh 54,000"
    });

    Ok(())
}
