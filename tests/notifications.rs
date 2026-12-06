mod support;

use app::mail::{
    CommissionApprovalEmail, DealAssignedEmail, DealWonEmail, InvitationEmail, MemberJoinedEmail, NoticeEmail,
    PasswordChangedEmail, ResetPasswordEmail, TaskDigestEmail, WelcomeEmail,
};
use app::models::{Activity, ActivityKind, AlertTopic, Membership, Notification, Role, User, Workspace};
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
    let sold = deal(&workspace, &seller, "Licences", 50_000, Some(reseller.id)).await?;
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
    notifications::alert(&workspace, AlertTopic::Deals, message.clone()).await?;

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

    notifications::alert(&workspace, AlertTopic::Deals, TelegramMessage::titled("🏆", "Deal won")).await?;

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

async fn in_app_notices(workspace: &Workspace, user: &User) -> laravel::Result<Vec<Notification>> {
    let (workspace_id, user_id) = (workspace.id, user.id);
    reload(workspace, async || {
        Notification::query()
            .filter(Notification::workspace_id.eq(workspace_id) & Notification::user_id.eq(user_id))
            .order_by(Notification::created_at)
            .order_by(Notification::id)
            .get()
            .await
    })
    .await
}

async fn hand_over(
    app: &Application,
    owner: &User,
    workspace: &Workspace,
    to: &User,
    title: &str,
) -> laravel::Result<()> {
    let stage_id = stages(workspace).await?.remove(0).id.to_string();
    let to_id = to.id.to_string();
    app.post(path(workspace, "/deals"))
        .acting_as(owner)
        .form([
            ("title", title),
            ("pipeline_stage_id", stage_id.as_str()),
            ("owner_id", to_id.as_str()),
        ])
        .await
        .assert_redirect();
    Ok(())
}

async fn rename(user: &User, name: &str) -> laravel::Result<User> {
    let mut user = user.clone();
    update!(user { name: name }).await?;
    Ok(user)
}

#[laravel::test]
async fn a_handed_over_deal_arrives_in_the_app_and_opens_where_it_points(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let mail = mail::fake();

    hand_over(&app, &owner, &workspace, &member, "Fleet tracking").await?;
    mail.assert_queued_times::<DealAssignedEmail>(1);

    let notices = in_app_notices(&workspace, &member).await?;
    assert_eq!(notices.len(), 1);
    assert_eq!(notices[0].kind, "deal_assigned");
    assert!(notices[0].title.contains("Fleet tracking"));

    app.get("/tasks")
        .acting_as(&member)
        .await
        .assert_inertia()
        .equals("unread", 1);
    app.get("/notifications")
        .acting_as(&member)
        .await
        .assert_inertia()
        .component("notifications/Index")
        .has_count("notifications", 1);

    let reading = format!("/notifications/{}/reading", notices[0].id);
    app.post(&reading).acting_as(&owner).await.assert_not_found();
    app.post(&reading)
        .acting_as(&member)
        .header("X-Inertia", "true")
        .await
        .assert_status(409)
        .assert_header_contains(
            "X-Inertia-Location",
            &format!("/workspaces/{}/open?to=%2Fdeals%2F", workspace.id),
        );
    app.get("/tasks")
        .acting_as(&member)
        .await
        .assert_inertia()
        .equals("unread", 0);
    app.get("/notifications/latest")
        .acting_as(&member)
        .header("accept", "application/json")
        .await
        .assert_ok()
        .assert_json_count_at("notifications", 1);
    app.get("/notifications/latest")
        .acting_as(&owner)
        .header("accept", "application/json")
        .await
        .assert_ok()
        .assert_json_count_at("notifications", 0);

    app.delete(&reading).acting_as(&owner).await.assert_not_found();
    app.delete(&reading)
        .acting_as(&member)
        .from("/notifications")
        .await
        .assert_redirect_back();
    app.get("/tasks")
        .acting_as(&member)
        .await
        .assert_inertia()
        .equals("unread", 1);

    Ok(())
}

#[laravel::test]
async fn each_person_chooses_how_they_hear_about_each_kind(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let mail = mail::fake();
    let choose = async |kind: &str, in_app: &str, email: &str| {
        app.put("/notification-preferences")
            .acting_as(&member)
            .from("/account")
            .form([("kind", kind), ("in_app", in_app), ("email", email)])
            .await
    };

    choose("deal_assigned", "1", "0").await.assert_redirect_back();
    hand_over(&app, &owner, &workspace, &member, "In the app only").await?;
    mail.assert_queued_times::<DealAssignedEmail>(0);
    assert_eq!(in_app_notices(&workspace, &member).await?.len(), 1);

    choose("deal_assigned", "0", "1").await.assert_redirect_back();
    hand_over(&app, &owner, &workspace, &member, "By email only").await?;
    mail.assert_queued_times::<DealAssignedEmail>(1);
    assert_eq!(in_app_notices(&workspace, &member).await?.len(), 1);

    choose("task_digest", "1", "0").await.assert_redirect_back();
    choose("gossip", "1", "1").await.assert_invalid(&["kind"]);
    app.get("/account").acting_as(&member).await.assert_inertia().satisfies(
        "notifications",
        |list: Vec<serde_json::Value>| {
            list.iter()
                .any(|entry| entry["kind"] == "task_digest" && entry["in_app"] == false && entry["email"] == false)
        },
    );
    app.get("/account")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .satisfies("notifications", |list: Vec<serde_json::Value>| list[0]["email"] == true);

    Ok(())
}

#[laravel::test]
async fn mentions_in_a_note_tell_the_person_once(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let achieng = rename(&member_of(&workspace, Role::Member).await?, "Achieng Odhiambo").await?;
    let baraka = rename(&member_of(&workspace, Role::Member).await?, "Baraka Otieno").await?;
    rename(&member_of(&workspace, Role::Member).await?, "Baraka Mwangi").await?;
    let paid = deal(&workspace, &owner, "Payroll", 1_000, None).await?;
    let deal_id = paid.id.to_string();
    let mail = mail::fake();

    app.post(path(&workspace, "/timeline"))
        .acting_as(&owner)
        .from(&format!("/deals/{deal_id}"))
        .form([
            ("kind", "note"),
            ("subject", "Pricing"),
            ("body", "@achieng can you call them? @baraka too."),
            ("deal_id", deal_id.as_str()),
        ])
        .await
        .assert_redirect_back_without_errors();

    let notices = in_app_notices(&workspace, &achieng).await?;
    assert_eq!(notices.len(), 1);
    assert_eq!(notices[0].kind, "mention");
    assert!(notices[0].title.contains(&owner.name));
    assert!(in_app_notices(&workspace, &baraka).await?.is_empty());
    mail.assert_queued_times::<NoticeEmail>(1);

    let activity = reload(&workspace, async || {
        Activity::query()
            .filter(Activity::workspace_id.eq(workspace.id) & Activity::subject.eq("Pricing"))
            .first_or_fail()
            .await
    })
    .await?;
    app.put(format!("/timeline/{}", activity.id))
        .acting_as(&owner)
        .from(&format!("/deals/{deal_id}"))
        .form([
            ("kind", "note"),
            ("subject", "Pricing"),
            ("body", "@achieng can you call them? Adding @baraka.otieno."),
            ("deal_id", deal_id.as_str()),
        ])
        .await
        .assert_redirect_back_without_errors();
    assert_eq!(in_app_notices(&workspace, &achieng).await?.len(), 1);
    assert_eq!(in_app_notices(&workspace, &baraka).await?.len(), 1);

    Ok(())
}

#[laravel::test]
async fn a_mention_handle_drops_punctuation_from_the_name(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let brian = rename(&member_of(&workspace, Role::Member).await?, "Brian O'Neill").await?;

    app.post(path(&workspace, "/timeline"))
        .acting_as(&owner)
        .from("/tasks")
        .form([
            ("kind", "note"),
            ("subject", "Renewal"),
            ("body", "Over to @brian.oneill for the renewal."),
        ])
        .await
        .assert_redirect_back_without_errors();

    let notices = in_app_notices(&workspace, &brian).await?;
    assert_eq!(notices.len(), 1);
    assert_eq!(notices[0].kind, "mention");

    Ok(())
}

#[laravel::test]
async fn read_notifications_are_pruned_after_ninety_days(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    reload(&workspace, async || {
        create!(Notification {
            workspace_id: workspace.id,
            user_id: owner.id,
            kind: "deal_won",
            title: "Read",
            url: "/",
            read_at: laravel::now().timestamp(),
        })
        .await?;
        create!(Notification {
            workspace_id: workspace.id,
            user_id: owner.id,
            kind: "deal_won",
            title: "Unread",
            url: "/",
        })
        .await
    })
    .await?;

    app.travel(91.days());
    notifications::prune_notifications().await?;

    let left = in_app_notices(&workspace, &owner).await?;
    assert_eq!(left.len(), 1);
    assert_eq!(left[0].title, "Unread");

    Ok(())
}

#[laravel::test]
async fn notifications_from_every_workspace_reach_the_person_wherever_they_are(
    app: Application,
) -> laravel::Result<()> {
    let (owner, acme) = owner_with_workspace("Acme").await?;
    let (boss, globex) = owner_with_workspace("Globex").await?;
    reload(&globex, async || {
        create!(Membership {
            workspace_id: globex.id,
            user_id: owner.id,
            role: Role::Member,
        })
        .await
    })
    .await?;
    hand_over(&app, &boss, &globex, &owner, "Globex fleet").await?;
    app::tenancy::switch_to(owner.id, acme.id).await?;
    let owner = User::find_or_fail(owner.id).await?;

    app.get("/tasks")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("tenant.name", "Acme")
        .equals("unread", 1);
    app.get("/notifications")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("notifications", 1)
        .equals("notifications.0.workspace", "Globex")
        .equals("workspaces", 2);

    let notice = in_app_notices(&globex, &owner).await?.remove(0);
    app.post(format!("/notifications/{}/reading", notice.id))
        .acting_as(&owner)
        .header("X-Inertia", "true")
        .await
        .assert_status(409)
        .assert_header_contains("X-Inertia-Location", &format!("/workspaces/{}/open", globex.id));
    app.get("/tasks")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("unread", 0);

    hand_over(&app, &boss, &globex, &owner, "Globex trucks").await?;
    app.post("/notifications/reading")
        .acting_as(&owner)
        .from("/notifications")
        .await
        .assert_redirect_back();
    app.get("/tasks")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("unread", 0);

    Ok(())
}

#[laravel::test(app = with_reach)]
async fn workspace_alerts_go_to_the_topic_for_their_kind(_app: Application) -> laravel::Result<()> {
    let (_, workspace) = owner_with_workspace("Acme").await?;
    let mut workspace = connect_telegram(&workspace).await?;
    update!(workspace {
        telegram_deals_topic: 4,
        telegram_team_topic: 7,
    })
    .await?;
    let http = client::fake().with("reach.test/*", accepted());

    let won = TelegramMessage::titled("🏆", "Deal won");
    let automation = TelegramMessage::titled("⚙️", "Follow up");
    notifications::alert(&workspace, AlertTopic::Deals, won.clone()).await?;
    notifications::alert(&workspace, AlertTopic::Automations, automation.clone()).await?;

    http.assert_sent(|request| {
        request.has_header("idempotency-key", &format!("crm:telegram:{}", won.key()))
            && request.data()["thread_id"] == 4
    });
    http.assert_sent(|request| {
        request.has_header("idempotency-key", &format!("crm:telegram:{}", automation.key()))
            && request.data().get("thread_id").is_none()
    });

    Ok(())
}

#[laravel::test(app = with_telegram)]
async fn the_telegram_test_posts_to_the_saved_chat(app: Application) -> laravel::Result<()> {
    let http = client::fake().with(
        "api.telegram.org/*",
        client::sequence().push(serde_json::json!({ "ok": true })).push(
            client::response()
                .status(400)
                .json(serde_json::json!({ "ok": false, "description": "Bad Request: chat not found" })),
        ),
    );
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;

    app.post("/telegram-test").acting_as(&member).await.assert_forbidden();
    app.post("/telegram-test")
        .acting_as(&owner)
        .from("/settings/workspace")
        .await
        .assert_invalid(&["telegram_chat"]);
    http.assert_nothing_sent();

    connect_telegram(&workspace).await?;
    app.post("/telegram-test")
        .acting_as(&owner)
        .from("/settings/workspace")
        .await
        .assert_redirect_back_without_errors();
    http.assert_sent(|request| {
        request.url() == "https://api.telegram.org/bot123:secret-token/sendMessage"
            && request.data()["chat_id"] == "-1001234567890"
    });

    app.post("/telegram-test")
        .acting_as(&owner)
        .from("/settings/workspace")
        .await
        .assert_invalid(&["telegram_chat"]);

    Ok(())
}

#[laravel::test(app = with_telegram)]
async fn the_telegram_test_posts_into_general_and_every_mapped_topic(app: Application) -> laravel::Result<()> {
    let http = client::fake().with(
        "api.telegram.org/*",
        client::sequence()
            .push(serde_json::json!({ "ok": true }))
            .push(serde_json::json!({ "ok": true }))
            .push(serde_json::json!({ "ok": true }))
            .push(
                client::response()
                    .status(400)
                    .json(serde_json::json!({ "ok": false, "description": "Bad Request: message thread not found" })),
            ),
    );
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let mut workspace = connect_telegram(&workspace).await?;
    update!(workspace {
        telegram_deals_topic: 4
    })
    .await?;

    app.post("/telegram-test")
        .acting_as(&owner)
        .from("/settings/workspace")
        .await
        .assert_redirect_back_without_errors();
    let threads: Vec<String> = http
        .sent()
        .iter()
        .map(|request| {
            format!(
                "{}#{}",
                request.data()["chat_id"].as_str().unwrap_or_default(),
                request.data()["message_thread_id"]
            )
        })
        .collect();
    assert_eq!(threads, ["-1001234567890#null", "-1001234567890#4"]);

    app.post("/telegram-test")
        .acting_as(&owner)
        .from("/settings/workspace")
        .await
        .assert_invalid(&["telegram_deals_topic"]);

    Ok(())
}

fn with_text_alerts() -> Application {
    app::testing::configure()
        .with_envs([
            ("REACH_KEY", "reach_test_key"),
            ("REACH_URL", "https://reach.example.com"),
            ("REACH_WHATSAPP_ALERT_TEMPLATE", "crm_alert"),
        ])
        .create()
}

#[laravel::test(app = with_text_alerts)]
async fn text_alerts_stay_off_until_the_workspace_and_the_person_turn_them_on(app: Application) -> laravel::Result<()> {
    let sent = client::fake().with(
        "reach.example.com/v1/messages",
        client::response()
            .status(202)
            .json(serde_json::json!({ "id": "rm_1", "status": "queued" })),
    );
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let mut member = member_of(&workspace, Role::Member).await?;
    let silent = member_of(&workspace, Role::Member).await?;
    update!(member { phone: "+254729448449" }).await?;
    let texted = |channel: &'static str| {
        move |request: &client::Request| request.data()["channel"] == channel && request.data()["to"] == "+254729448449"
    };
    let choose = async |who: &User| {
        app.put("/notification-preferences")
            .acting_as(who)
            .from("/account")
            .form([
                ("kind", "deal_assigned"),
                ("in_app", "1"),
                ("email", "1"),
                ("sms", "1"),
                ("whatsapp", "1"),
            ])
            .await
            .assert_redirect_back();
    };

    hand_over(&app, &owner, &workspace, &member, "Nothing texted by default").await?;
    sent.assert_not_sent(texted("sms"));

    choose(&member).await;
    choose(&silent).await;
    hand_over(
        &app,
        &owner,
        &workspace,
        &member,
        "The workspace has not turned texts on",
    )
    .await?;
    sent.assert_not_sent(texted("sms"));
    app.get("/account")
        .acting_as(&member)
        .await
        .assert_inertia()
        .equals("text_channels.sms", false)
        .equals("text_channels.whatsapp", false);

    app.put("/text-alerts")
        .acting_as(&member)
        .json(serde_json::json!({ "sms": true }))
        .await
        .assert_forbidden();
    app.put("/text-alerts")
        .acting_as(&owner)
        .from("/settings/workspace")
        .form([("sms", "1"), ("whatsapp", "1")])
        .await
        .assert_redirect_to("/settings/workspace");
    let reloaded = Workspace::find_or_fail(workspace.id).await?;
    assert!(reloaded.sms_alerts && reloaded.whatsapp_alerts);

    hand_over(&app, &owner, &workspace, &member, "Fleet tracking").await?;
    let open = format!("/workspaces/{}/open", workspace.id);
    sent.assert_sent(|request| {
        let body = request.data();
        let text = body["text"].as_str().unwrap_or_default();
        body["channel"] == "sms"
            && body["to"] == "+254729448449"
            && text.starts_with("Acme: ")
            && text.contains("Fleet tracking")
            && text.contains(&open)
    });
    sent.assert_sent(|request| {
        let body = request.data();
        body["channel"] == "whatsapp" && body["to"] == "+254729448449" && body["template"]["name"] == "crm_alert"
    });
    app.get("/account")
        .acting_as(&member)
        .await
        .assert_inertia()
        .equals("text_channels.sms", true)
        .equals("text_channels.whatsapp", true);

    hand_over(&app, &owner, &workspace, &silent, "No phone, no text").await?;
    app.get("/account")
        .acting_as(&silent)
        .await
        .assert_inertia()
        .equals("text_channels.sms", false);

    app.put("/text-alerts")
        .acting_as(&owner)
        .from("/settings/workspace")
        .form([("sms", "0")])
        .await
        .assert_redirect_to("/settings/workspace");
    let reloaded = Workspace::find_or_fail(workspace.id).await?;
    assert!(!reloaded.sms_alerts && reloaded.whatsapp_alerts);

    Ok(())
}

#[laravel::test]
async fn whatsapp_alerts_wait_for_an_approved_template(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;

    app.put("/text-alerts")
        .acting_as(&owner)
        .from("/settings/workspace")
        .form([("whatsapp", "1")])
        .await
        .assert_invalid(&["whatsapp"]);
    assert!(!Workspace::find_or_fail(workspace.id).await?.whatsapp_alerts);
    app.get("/settings/workspace")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("messaging.whatsapp_ready", false)
        .equals("workspace.sms_alerts", false);

    Ok(())
}
