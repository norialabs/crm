mod support;

use app::models::{Channel, Deal, MailboxConnection, Message, MessageStatus, Role};
use laravel::model::{create, update};
use laravel::testing::prelude::*;
use support::{deal, member_of, owner_with_workspace, reload};

async fn message(deal: &Deal, channel: Channel, direction: &str, subject: &str) -> laravel::Result<Message> {
    app::tenancy::run(deal.workspace_id, async || {
        create!(Message {
            workspace_id: deal.workspace_id,
            deal_id: deal.id,
            channel,
            direction,
            provider: "test",
            subject,
            status: MessageStatus::Delivered,
            sent_at: laravel::now().timestamp(),
        })
        .await
    })
    .await
}

#[laravel::test]
async fn inbox_respects_record_visibility_and_filters(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let mine = deal(&workspace, &member, "Mine", 100, None).await?;
    let private = deal(&workspace, &owner, "Private", 100, None).await?;
    let (outsider, outside) = owner_with_workspace("Outside").await?;
    let outside_deal = deal(&outside, &outsider, "Other workspace", 100, None).await?;
    message(&mine, Channel::Email, "inbound", "Renewal pricing").await?;
    message(&private, Channel::Whatsapp, "inbound", "Board approval").await?;
    message(&private, Channel::Email, "outbound", "Proposal attached").await?;
    message(&outside_deal, Channel::Email, "inbound", "Outside renewal").await?;
    let mut deleted = message(&mine, Channel::Email, "inbound", "Deleted renewal").await?;
    reload(&workspace, async || {
        update!(deleted {
            deleted_at: laravel::now().timestamp()
        })
        .await
    })
    .await?;

    app.put("/visibility")
        .acting_as(&owner)
        .header("referer", "/settings/access")
        .json(json!({"visibility": "own"}))
        .await
        .assert_redirect_to("/settings/access");
    app.get("/inbox")
        .acting_as(&member)
        .await
        .assert_ok()
        .assert_inertia()
        .component("messages/Inbox")
        .has_count("messages.data", 1)
        .equals("messages.data.0.subject", "Renewal pricing");
    for (query, subject) in [
        ("channel=whatsapp", "Board approval"),
        ("direction=outbound", "Proposal attached"),
        ("q=renewal+pricing", "Renewal pricing"),
    ] {
        app.get(format!("/inbox?{query}"))
            .acting_as(&owner)
            .await
            .assert_ok()
            .assert_inertia()
            .has_count("messages.data", 1)
            .equals("messages.data.0.subject", subject);
    }
    app.get("/inbox?channel=pigeon&direction=sideways")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("messages.data", 3)
        .equals("filters.channel", serde_json::Value::Null)
        .equals("filters.direction", serde_json::Value::Null);
    Ok(())
}

#[laravel::test]
async fn inbox_returns_only_the_viewers_mailboxes_without_tokens(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    reload(&workspace, async || {
        for (user, email) in [(&owner, "owner@example.com"), (&member, "member@example.com")] {
            create!(MailboxConnection {
                workspace_id: workspace.id,
                user_id: user.id,
                provider: "google",
                email,
                access_token: "secret",
                refresh_token: Some("refresh"),
            })
            .await?;
        }
        Ok(())
    })
    .await?;

    app.get("/inbox")
        .acting_as(&member)
        .await
        .assert_ok()
        .assert_inertia()
        .has_count("mailboxes", 1)
        .equals("mailboxes.0.email", "member@example.com")
        .missing("mailboxes.0.access_token")
        .missing("mailboxes.0.refresh_token");
    Ok(())
}

fn with_google_mailboxes() -> Application {
    app::testing::configure()
        .with_envs([
            ("GOOGLE_CLIENT_ID", "mailbox-client"),
            ("GOOGLE_CLIENT_SECRET", "mailbox-secret"),
        ])
        .create()
}

#[laravel::test(app = with_google_mailboxes)]
async fn google_connection_consumes_state_and_is_only_manageable_by_its_owner(app: Application) -> laravel::Result<()> {
    use app::mailboxes::SyncMailbox;
    use laravel::http::client;
    use laravel::queue;

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let teammate = member_of(&workspace, Role::Member).await?;
    let jobs = queue::fake();
    let http = client::fake()
        .with(
            "oauth2.googleapis.com/token",
            json!({"access_token": "access", "refresh_token": "refresh", "expires_in": 3600}),
        )
        .with(
            "gmail.googleapis.com/gmail/v1/users/me/profile",
            json!({"emailAddress": "OWNER@example.com"}),
        );

    let started = app.get("/mailboxes/google/connect").acting_as(&owner).await;
    started.assert_redirect();
    let location = started.header("location").expect("Google authorization URL");
    assert!(location.starts_with("https://accounts.google.com/"));
    let query: std::collections::HashMap<_, _> =
        form_urlencoded::parse(location.split_once('?').unwrap().1.as_bytes()).collect();
    assert_eq!(query["code_challenge_method"], "S256");
    assert!(query["code_challenge"].len() >= 43);
    let callback = format!("/mailboxes/callback?code=google-code&state={}", query["state"]);

    let rejected = app
        .get("/mailboxes/callback?code=google-code&state=wrong")
        .acting_as(&owner)
        .with_cookies_from(&started)
        .await;
    rejected.assert_redirect_to("/workspaces");
    http.assert_sent_count(0);
    app.get(&callback)
        .acting_as(&owner)
        .with_cookies_from(&rejected)
        .await
        .assert_redirect_to("/workspaces");

    let started = app.get("/mailboxes/google/connect").acting_as(&owner).await;
    let location = started.header("location").expect("Google authorization URL");
    let query: std::collections::HashMap<_, _> =
        form_urlencoded::parse(location.split_once('?').unwrap().1.as_bytes()).collect();
    let callback = format!("/mailboxes/callback?code=google-code&state={}", query["state"]);
    let connected = app.get(&callback).acting_as(&owner).with_cookies_from(&started).await;
    connected.assert_redirect_to("/account");
    app.get(&callback)
        .acting_as(&owner)
        .with_cookies_from(&connected)
        .await
        .assert_redirect_to("/workspaces");
    http.assert_sent_count(2);
    let mailbox = reload(&workspace, async || MailboxConnection::query().first_or_fail().await).await?;
    assert_eq!(mailbox.email, "owner@example.com");
    assert_eq!(
        mailbox.refresh_token.as_ref().map(|token| token.as_str()),
        Some("refresh")
    );
    jobs.assert_pushed_where::<SyncMailbox>(|job| job.connection_id == mailbox.id && job.workspace_id == workspace.id);
    app.get("/account")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("mailboxes", 1)
        .equals("mailbox_providers.google", true)
        .missing("mailboxes.0.refresh_token");

    let mailbox_path = format!("/mailboxes/{}", mailbox.id);
    app.post(format!("{mailbox_path}/sync"))
        .acting_as(&teammate)
        .await
        .assert_not_found();
    app.delete(&mailbox_path).acting_as(&teammate).await.assert_not_found();
    app.post(format!("{mailbox_path}/sync"))
        .acting_as(&owner)
        .await
        .assert_redirect_to("/account");
    app.delete(&mailbox_path)
        .acting_as(&owner)
        .await
        .assert_redirect_to("/account");
    app.get("/account")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("mailboxes", 0);
    let deleted = reload(&workspace, async || MailboxConnection::find_or_fail(mailbox.id).await).await?;
    assert!(deleted.deleted_at.is_some());
    assert!(deleted.access_token.is_empty());
    assert!(deleted.refresh_token.is_none());
    jobs.assert_pushed_times::<SyncMailbox>(2);
    Ok(())
}

#[laravel::test]
async fn mailbox_sync_pages_through_email_and_calendar_and_can_run_again(app: Application) -> laravel::Result<()> {
    use app::mailboxes::SyncMailbox;
    use app::models::Activity;
    use laravel::http::client;

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    support::contact(&workspace, "Customer", Some("customer@example.com")).await?;
    let mailbox = reload(&workspace, async || {
        create!(MailboxConnection {
            workspace_id: workspace.id,
            user_id: owner.id,
            provider: "google",
            email: "owner@example.com",
            access_token: "access",
        })
        .await
    })
    .await?;
    let http = client::fake()
        .with(
            "gmail.googleapis.com/gmail/v1/users/me/messages?*",
            |request: &client::Request| {
                if request.url().contains("pageToken=older") {
                    json!({"messages":[{"id":"old"}]})
                } else {
                    json!({"messages":[{"id":"new"}, {"id":"gone"}], "nextPageToken":"older"})
                }
            },
        )
        .with(
            "gmail.googleapis.com/gmail/v1/users/me/messages/gone?*",
            client::response().status(404),
        )
        .with(
            "gmail.googleapis.com/gmail/v1/users/me/messages/*",
            |request: &client::Request| {
                let id = if request.url().contains("/old?") { "old" } else { "new" };
                json!({
                    "id": id, "threadId": "thread-1", "internalDate": "1700000000000",
                    "payload": {"headers": [
                        {"name": "From", "value": "Customer <customer@example.com>"},
                        {"name": "To", "value": "owner@example.com"},
                        {"name": "Subject", "value": id}
                    ]}
                })
            },
        )
        .with(
            "www.googleapis.com/calendar/v3/calendars/primary/events?*",
            |request: &client::Request| {
                if request.url().contains("pageToken=remaining") {
                    json!({"items":[{"id":"meeting-1","status":"cancelled"}]})
                } else {
                    json!({"items":[{
                    "id":"meeting-1", "summary":"Demo",
                    "start":{"dateTime":"2026-12-07T09:00:00Z"},
                    "attendees":[{"email":"customer@example.com"}]
                }], "nextPageToken":"remaining"})
                }
            },
        );
    for _ in 0..2 {
        app.job(SyncMailbox {
            workspace_id: workspace.id,
            connection_id: mailbox.id,
        })
        .await
        .assert_succeeded();
    }
    http.assert_sent(|request| request.url().contains("pageToken=older"));
    http.assert_sent(|request| request.url().contains("pageToken=remaining"));
    reload(&workspace, async || {
        assert_eq!(Message::query().count().await?, 2);
        let meeting = Activity::first_where(Activity::external_id.eq("meeting-1"))
            .await?
            .expect("synced meeting");
        assert!(meeting.deleted_at.is_some());
        let mailbox = MailboxConnection::find_or_fail(mailbox.id).await?;
        assert!(mailbox.mail_synced_until.is_some());
        assert!(mailbox.calendar_synced_at.is_some());
        Ok(())
    })
    .await
}

#[laravel::test]
async fn a_failed_gmail_page_keeps_the_existing_cursor(app: Application) -> laravel::Result<()> {
    use app::mailboxes::SyncMailbox;
    use laravel::http::client;

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let cursor = laravel::now().minus(1.hours()).timestamp();
    let mailbox = reload(&workspace, async || {
        create!(MailboxConnection {
            workspace_id: workspace.id,
            user_id: owner.id,
            provider: "google",
            email: "owner@example.com",
            access_token: "access",
            mail_synced_until: cursor,
        })
        .await
    })
    .await?;
    let http = client::fake().with(
        "gmail.googleapis.com/gmail/v1/users/me/messages?*",
        client::sequence()
            .push(json!({"nextPageToken":"page-2"}))
            .push(client::response().status(503)),
    );
    app.job(SyncMailbox {
        workspace_id: workspace.id,
        connection_id: mailbox.id,
    })
    .await
    .assert_failed();
    http.assert_sent_count(2);
    reload(&workspace, async || {
        let current = MailboxConnection::find_or_fail(mailbox.id).await?;
        assert_eq!(current.mail_synced_until, mailbox.mail_synced_until);
        assert!(current.calendar_synced_at.is_none());
        assert_eq!(current.status, "error");
        Ok(())
    })
    .await
}

#[laravel::test]
async fn reach_webhook_verifies_signatures_and_imports_replies_once(app: Application) -> laravel::Result<()> {
    use app::models::{Consent, Contact};

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let secret = "whsec_crm_test";
    let hook = format!("/hooks/reach/{}", workspace.id);
    let sms = json!({
        "id":"event-1", "object":"event", "type":"message.received",
        "data":{
            "id":"018e2485-cd49-7276-b55e-b0ba6c659581", "channel":"sms", "direction":"inbound",
            "from":"+254712345678", "text":"STOP", "from_name":null, "conversation_id":null
        }
    })
    .to_string();
    app.post(&hook).body(sms.clone()).await.assert_not_found();
    app.put("/messaging")
        .acting_as(&member)
        .json(json!({"reach_signing_secret":secret}))
        .await
        .assert_forbidden();
    app.put("/messaging")
        .acting_as(&owner)
        .json(json!({"reach_signing_secret":secret}))
        .await
        .assert_redirect_to("/settings/workspace");
    app.get("/settings/workspace")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("messaging.has_reach_secret", true)
        .missing("workspace.reach_signing_secret");

    let timestamp = laravel::now().timestamp().as_second();
    let headers = |time: i64, body: &str| {
        format!(
            "t={time},v1={}",
            app::reach::sign(secret, &time.to_string(), body.as_bytes())
        )
    };
    for signature in [
        headers(timestamp, "tampered"),
        headers(timestamp - 301, &sms),
        format!("t={},v1=nope", i64::MIN),
    ] {
        app.post(&hook)
            .header("reach-signature", signature)
            .body(sms.clone())
            .await
            .assert_unauthorized();
    }
    let whatsapp = json!({
        "id":"event-2", "object":"event", "type":"message.received",
        "data":{
            "id":"018e2485-cd49-7276-b55e-b0ba6c659582", "channel":"whatsapp", "direction":"inbound",
            "from":"+254712345678", "text":"Please send pricing", "conversation_id":"conversation-2"
        }
    })
    .to_string();
    for payload in [&sms, &sms, &whatsapp] {
        app.post(&hook)
            .header("reach-signature", headers(timestamp, payload))
            .body(payload.to_owned())
            .await
            .assert_no_content();
    }
    reload(&workspace, async || {
        assert_eq!(Message::query().count().await?, 2);
        assert_eq!(Contact::query().count().await?, 1);
        assert_eq!(Consent::query().count().await?, 1);
        let consent = Consent::query().first_or_fail().await?;
        assert_eq!(consent.channel, "sms");
        assert_eq!(consent.status, "withdrawn");
        Ok(())
    })
    .await
}

#[laravel::test]
async fn reach_delivery_matches_provider_uuids_and_does_not_regress(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let secret = "whsec_delivery_test";
    app.put("/messaging")
        .acting_as(&owner)
        .json(json!({"reach_signing_secret":secret}))
        .await
        .assert_redirect();
    let provider_id = "018e2485-cd49-7276-b55e-b0ba6c659589";
    let message = reload(&workspace, async || {
        create!(Message {
            workspace_id: workspace.id,
            channel: Channel::Sms,
            direction: "outbound",
            provider: "reach",
            external_id: provider_id,
            status: MessageStatus::Queued,
            sent_at: laravel::now().timestamp(),
        })
        .await
    })
    .await?;
    let hook = format!("/hooks/reach/{}", workspace.id);
    let timestamp = laravel::now().timestamp().as_second().to_string();
    for (event, status) in [
        ("message.read", MessageStatus::Read),
        ("message.delivered", MessageStatus::Read),
        ("message.failed", MessageStatus::Read),
    ] {
        let body = json!({"type":event, "data":{"id":provider_id, "reference":null, "error_message":null}}).to_string();
        let signature = app::reach::sign(secret, &timestamp, body.as_bytes());
        app.post(&hook)
            .header("reach-signature", format!("t={timestamp},v1={signature}"))
            .body(body)
            .await
            .assert_no_content();
        let updated = reload(&workspace, async || Message::find_or_fail(message.id).await).await?;
        assert_eq!(updated.status, status);
    }
    Ok(())
}

fn with_reach_messages() -> Application {
    app::testing::configure()
        .with_envs([("REACH_URL", "https://reach.test"), ("REACH_KEY", "reach_test_key")])
        .create()
}

#[laravel::test(app = with_reach_messages)]
async fn outbound_text_checks_consent_and_links_the_provider_reference(app: Application) -> laravel::Result<()> {
    use app::actions::privacy::{ConsentEntry, record_consent};
    use laravel::http::client;

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let contact = support::contact(&workspace, "Customer", Some("customer@example.com")).await?;
    let send_path = format!("/records/contact/{}/messages", contact.id);
    let show_path = format!("/contacts/{}", contact.id);
    let http = client::fake().with(
        "reach.test/v1/messages",
        client::response().status(202).json(json!({
            "id":"provider-text-id", "status":"queued"
        })),
    );
    reload(&workspace, async || {
        record_consent(ConsentEntry {
            workspace_id: workspace.id,
            contact_id: contact.id,
            channel: "sms".to_owned(),
            status: "withdrawn".to_owned(),
            basis: "consent".to_owned(),
            source: "test".to_owned(),
            ..ConsentEntry::default()
        })
        .await
    })
    .await?;
    app.post(&send_path)
        .acting_as(&owner)
        .from(&show_path)
        .json(json!({"channel":"sms","to":"+254712345678","body":"Hello"}))
        .await
        .assert_invalid(&["channel"]);
    http.assert_sent_count(0);
    app.post(&send_path)
        .acting_as(&owner)
        .from(&show_path)
        .json(json!({"channel":"whatsapp","to":"+254712345678","body":"Hello {{ first_name }}"}))
        .await
        .assert_redirect_to(&show_path);
    let message = reload(&workspace, async || Message::query().first_or_fail().await).await?;
    assert_eq!(message.external_id.as_deref(), Some("provider-text-id"));
    assert_eq!(message.contact_id, Some(contact.id));
    assert_eq!(message.status, MessageStatus::Sent);
    http.assert_sent(|request| {
        request.data()["reference"] == message.id.to_string()
            && request.data()["channel"] == "whatsapp"
            && request.data()["text"] == "Hello Customer"
            && request.has_header("idempotency-key", &format!("crm:whatsapp:message-{}", message.id))
    });
    app.get(&show_path)
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("extras.messages", 1);
    Ok(())
}

#[laravel::test]
async fn gmail_send_reconciles_with_the_same_message_on_sync(app: Application) -> laravel::Result<()> {
    use app::mailboxes::SyncMailbox;
    use base64::Engine as _;
    use base64::engine::general_purpose::URL_SAFE_NO_PAD;
    use laravel::http::client;

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let contact = support::contact(&workspace, "Customer", Some("customer@example.com")).await?;
    let mailbox = reload(&workspace, async || {
        create!(MailboxConnection {
            workspace_id: workspace.id,
            user_id: owner.id,
            provider: "google",
            email: "owner@example.com",
            access_token: "access",
        })
        .await
    })
    .await?;
    let http = client::fake().with(
        "gmail.googleapis.com/gmail/v1/users/me/messages/send",
        json!({"id":"gmail-id"}),
    );
    let show_path = format!("/contacts/{}", contact.id);
    app.post(format!("/records/contact/{}/messages", contact.id))
        .acting_as(&owner)
        .from(&show_path)
        .json(json!({"channel":"email","subject":"Quote for {{ first_name }}","body":"Hello"}))
        .await
        .assert_redirect_to(&show_path);
    let sent = reload(&workspace, async || Message::query().first_or_fail().await).await?;
    assert_eq!(sent.status, MessageStatus::Sent);
    assert_eq!(sent.external_id.as_deref(), Some("gmail-id"));
    assert_eq!(sent.mailbox_connection_id, Some(mailbox.id));
    http.assert_sent(|request| {
        let data = request.data();
        let raw = URL_SAFE_NO_PAD.decode(data["raw"].as_str().unwrap()).unwrap();
        let raw = std::str::from_utf8(&raw).unwrap();
        raw.contains("To: customer@example.com\r\n")
            && raw.contains("Subject: Quote for Customer\r\n")
            && raw.contains(&format!("X-Noria-Message-Id: {}\r\n", sent.id))
    });

    let _http = client::fake()
        .with(
            "gmail.googleapis.com/gmail/v1/users/me/messages?*",
            json!({"messages":[{"id":"gmail-id"}]}),
        )
        .with(
            "gmail.googleapis.com/gmail/v1/users/me/messages/gmail-id?*",
            json!({
                "id":"gmail-id", "threadId":"gmail-thread", "internalDate":"1700000000000",
                "payload":{"headers":[
                    {"name":"From","value":"owner@example.com"},
                    {"name":"To","value":"customer@example.com"},
                    {"name":"X-Noria-Message-Id","value":sent.id},
                ]}
            }),
        )
        .with("www.googleapis.com/calendar/v3/calendars/primary/events?*", json!({}));
    app.job(SyncMailbox {
        workspace_id: workspace.id,
        connection_id: mailbox.id,
    })
    .await
    .assert_succeeded();
    reload(&workspace, async || {
        assert_eq!(Message::query().count().await?, 1);
        let current = Message::find_or_fail(sent.id).await?;
        assert_eq!(current.thread_key.as_deref(), Some("gmail-thread"));
        assert_eq!(current.contact_id, Some(contact.id));
        Ok(())
    })
    .await
}

#[laravel::test]
async fn phone_logging_completes_the_task_and_reuses_the_open_deal(app: Application) -> laravel::Result<()> {
    use app::models::{Activity, ActivityKind};
    use laravel::http::client;

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let contact = support::contact(&workspace, "Customer", Some("customer@example.com")).await?;
    let stage = support::stages(&workspace).await?.remove(0);
    let task = reload(&workspace, async || {
        create!(Activity {
            workspace_id: workspace.id,
            creator_id: owner.id,
            kind: ActivityKind::Task,
            subject: "Send proposal",
            contact_id: contact.id,
        })
        .await
    })
    .await?;
    let http = client::fake();
    let log = format!("/records/contact/{}/messages/phone", contact.id);
    let show = format!("/contacts/{}", contact.id);
    app.get("/settings/pipelines")
        .acting_as(&owner)
        .header("Accept", "application/json")
        .await
        .assert_ok()
        .assert_json_path("pipelines.0.stages.0.id", stage.id.to_string());
    app.post(&log)
        .acting_as(&owner)
        .from(&show)
        .json(json!({
            "channel":"sms","to":"+254712345678","body":"Hello {{ first_name }}",
            "stage_id": stage.id, "task_id":"018e2485-cd49-7276-b55e-b0ba6c659599",
        }))
        .await
        .assert_not_found();
    reload(&workspace, async || {
        assert_eq!(Message::query().count().await?, 0);
        assert_eq!(Deal::query().count().await?, 0);
        Ok(())
    })
    .await?;

    for body in ["Hello {{ first_name }}", "Following up"] {
        app.post(&log)
            .acting_as(&owner)
            .from(&show)
            .json(json!({
                "channel":"sms","to":"+254712345678","body":body,
                "stage_id": stage.id, "task_id": task.id,
            }))
            .await
            .assert_redirect_to(&show);
    }
    http.assert_sent_count(0);
    reload(&workspace, async || {
        assert_eq!(Deal::query().count().await?, 1);
        let deal = Deal::query().first_or_fail().await?;
        assert_eq!(deal.title, "Customer");
        assert_eq!(deal.pipeline_stage_id, stage.id);
        let messages = Message::query().order_by(Message::id).get().await?;
        assert_eq!(messages.len(), 2);
        assert!(messages.iter().all(|message| {
            message.deal_id == Some(deal.id) && message.provider == "phone" && message.status == MessageStatus::Sent
        }));
        assert_eq!(messages[0].body_text.as_deref(), Some("Hello Customer"));
        assert!(Activity::find_or_fail(task.id).await?.completed_at.is_some());
        Ok(())
    })
    .await
}
