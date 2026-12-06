mod support;

use app::models::{Activity, Contact, MailboxConnection, Message, RecordEvent, Role};
use laravel::http::client;
use laravel::model::create;
use laravel::testing::prelude::*;
use support::{contact, member_of, owner_with_workspace, reload};

#[laravel::test]
async fn calendar_push_reuses_the_same_id_and_mailbox_after_reassignment(app: Application) -> laravel::Result<()> {
    use app::mailboxes::PushMeeting;
    use laravel::queue;

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let teammate = member_of(&workspace, Role::Member).await?;
    let guest = contact(&workspace, "Customer", Some("customer@example.com")).await?;
    let (mailbox, _) = reload(&workspace, async || {
        let primary = create!(MailboxConnection {
            workspace_id: workspace.id,
            user_id: owner.id,
            provider: "google",
            email: "owner@example.com",
            access_token: "original-token",
        })
        .await?;
        let other = create!(MailboxConnection {
            workspace_id: workspace.id,
            user_id: teammate.id,
            provider: "google",
            email: "other@example.com",
            access_token: "other-token",
        })
        .await?;
        Ok((primary, other))
    })
    .await?;
    let queue = queue::fake();
    app.post("/timeline")
        .acting_as(&owner)
        .from("/tasks")
        .json(json!({
            "kind": "meeting", "subject":"Demo", "due_at":"2027-02-03T10:00:00",
            "ends_at":"2027-02-03T10:30:00", "contact_id":guest.id, "invite_contact":true
        }))
        .await
        .assert_redirect_to("/tasks");
    let activity = reload(&workspace, async || Activity::query().first_or_fail().await).await?;
    queue.assert_pushed_where::<PushMeeting>(|job| job.activity_id == activity.id && job.workspace_id == workspace.id);

    let id = format!("crm{}", activity.id.to_string().replace('-', ""));
    let url = "www.googleapis.com/calendar/v3/calendars/primary/events";
    let http = client::fake()
        .with(
            format!("{url}/{id}?*").as_str(),
            client::sequence()
                .push(client::response().status(404))
                .push(json!({"id":id}))
                .push(json!({"id":id}))
                .push(client::response().status(204)),
        )
        .with(format!("{url}?*").as_str(), client::response().status(409));
    app.job(PushMeeting {
        workspace_id: workspace.id,
        activity_id: activity.id,
    })
    .await
    .assert_succeeded();
    http.assert_sent(|request| {
        request.url().contains("/events?sendUpdates=all")
            && request.data()["id"] == id
            && request.data()["attendees"][0]["email"] == "customer@example.com"
            && request.has_header("Authorization", "Bearer original-token")
    });

    let activity_path = format!("/timeline/{}", activity.id);
    app.put(&activity_path)
        .acting_as(&owner)
        .from("/tasks")
        .json(json!({
            "kind": "meeting", "subject":"Demo moved", "due_at":"2027-02-04T10:00:00",
            "ends_at":"2027-02-04T10:30:00", "contact_id":guest.id, "assignee_id":teammate.id
        }))
        .await
        .assert_redirect_to("/tasks");
    app.job(PushMeeting {
        workspace_id: workspace.id,
        activity_id: activity.id,
    })
    .await
    .assert_succeeded();
    http.assert_sent(|request| {
        request.url().contains(&id)
            && request.data()["summary"] == "Demo moved"
            && request.data()["attendees"] == json!([])
            && request.has_header("Authorization", "Bearer original-token")
    });
    app.delete(&activity_path)
        .acting_as(&owner)
        .from("/tasks")
        .await
        .assert_redirect_to("/tasks");
    app.job(PushMeeting {
        workspace_id: workspace.id,
        activity_id: activity.id,
    })
    .await
    .assert_succeeded();
    http.assert_sent(|request| {
        request.method().as_str() == "DELETE"
            && request.url().contains(&id)
            && request.has_header("Authorization", "Bearer original-token")
    });
    let activity = reload(&workspace, async || Activity::find_or_fail(activity.id).await).await?;
    assert_eq!(activity.calendar_mailbox_id, Some(mailbox.id));
    assert_eq!(activity.external_id.as_deref(), Some(id.as_str()));
    Ok(())
}

#[laravel::test]
async fn calcom_connects_lists_links_and_reconciles_signed_booking_changes(app: Application) -> laravel::Result<()> {
    use app::models::BookingConnection;

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let teammate = member_of(&workspace, Role::Member).await?;
    let http = client::fake()
        .with("api.cal.com/v2/me", json!({"data":{"username":"owner"}}))
        .with("api.cal.com/v2/webhooks", json!({"data":{"id":42}}))
        .with("api.cal.com/v2/webhooks/42", client::response().status(200))
        .with(
            "api.cal.com/v2/event-types?*",
            json!({"data":[
                {"title":"Demo","lengthInMinutes":30,"bookingUrl":"https://cal.com/owner/demo"},
                {"title":"Hidden","hidden":true,"bookingUrl":"https://cal.com/owner/hidden"},
                {"title":"Invalid","bookingUrl":"javascript:alert(1)"}
            ]}),
        );
    app.post("/booking-connections")
        .acting_as(&owner)
        .from("/account")
        .json(json!({
            "api_key":"cal_test_key", "base_url":"https://localhost"
        }))
        .await
        .assert_invalid(&["base_url"]);
    http.assert_sent_count(0);
    app.post("/booking-connections")
        .acting_as(&owner)
        .from("/account")
        .json(json!({"api_key":"cal_test_key"}))
        .await
        .assert_redirect_to("/account");
    let connection = reload(&workspace, async || BookingConnection::query().first_or_fail().await).await?;
    assert_eq!(connection.status, "active");
    let hook = format!("/hooks/calcom/{}/{}", workspace.id, connection.id);
    http.assert_sent(|request| {
        request.url().ends_with("/v2/webhooks")
            && request.data()["subscriberUrl"]
                .as_str()
                .is_some_and(|url| url.ends_with(&hook))
            && request.has_header("Authorization", "Bearer cal_test_key")
    });
    app.get("/account")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("booking.username", "owner")
        .missing("booking.api_key")
        .missing("booking.webhook_secret");
    app.get("/booking-links")
        .acting_as(&teammate)
        .await
        .assert_json_path("connected", false);
    app.get("/booking-links")
        .acting_as(&owner)
        .await
        .assert_json_path("links.0.url", "https://cal.com/owner/demo")
        .assert_json_path("links.0.minutes", 30);
    app.delete("/booking-connections")
        .acting_as(&teammate)
        .await
        .assert_not_found();

    let created = json!({"triggerEvent":"BOOKING_CREATED","payload":{
        "uid":"original","title":"Demo","startTime":"2027-02-03T07:00:00Z","endTime":"2027-02-03T07:30:00Z",
        "organizer":{"email":"owner@example.com"},"attendees":[{"name":"Jane Buyer","email":"jane@example.com"}]
    }});
    let mut moved = created.clone();
    moved["triggerEvent"] = json!("BOOKING_RESCHEDULED");
    moved["payload"]["uid"] = json!("new-time");
    moved["payload"]["rescheduleUid"] = json!("original");
    moved["payload"]["startTime"] = json!("2027-02-03T08:00:00Z");
    moved["payload"]["endTime"] = json!("2027-02-03T08:30:00Z");
    let cancelled =
        json!({"triggerEvent":"BOOKING_CANCELLED","payload":{"uid":"new-time","cancellationReason":"Plans changed"}});
    app.post(&hook)
        .header("X-Cal-Signature-256", "invalid")
        .body(created.to_string())
        .await
        .assert_unauthorized();
    for event in [&created, &created, &moved, &moved, &created, &cancelled, &cancelled] {
        let payload = event.to_string();
        let signature = app::reach::hmac_hex(connection.webhook_secret.as_bytes(), &[payload.as_bytes()]);
        app.post(&hook)
            .header("X-Cal-Signature-256", format!("sha256={signature}"))
            .body(payload)
            .await
            .assert_ok()
            .assert_json_path("received", true);
    }
    reload(&workspace, async || {
        assert_eq!(Activity::query().count().await?, 1);
        assert_eq!(Contact::query().count().await?, 1);
        let meeting = Activity::query().first_or_fail().await?;
        assert_eq!(meeting.external_id.as_deref(), Some("new-time"));
        assert!(meeting.deleted_at.is_some());
        assert!(meeting.body.as_deref().unwrap().contains("Plans changed"));
        Ok(())
    })
    .await?;
    app.delete("/booking-connections")
        .acting_as(&owner)
        .await
        .assert_redirect_to("/account");
    app.post(&hook).body(created.to_string()).await.assert_not_found();
    http.assert_sent(|request| request.method().as_str() == "DELETE" && request.url().ends_with("/v2/webhooks/42"));
    Ok(())
}

#[laravel::test]
async fn message_templates_are_private_or_shared_and_only_editable_by_authorized_users(
    app: Application,
) -> laravel::Result<()> {
    use app::models::MessageTemplate;

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let author = member_of(&workspace, Role::Member).await?;
    let viewer = member_of(&workspace, Role::Member).await?;
    let mut template =
        json!({"name":"Private","channel":"email","subject":"Hi {{ first_name }}","body":"Hello","shared":false});
    app.post("/message-templates")
        .acting_as(&author)
        .from("/settings/templates")
        .json(template.clone())
        .await
        .assert_redirect_to("/settings/templates");
    template["name"] = json!("Shared");
    template["shared"] = json!(true);
    app.post("/message-templates")
        .acting_as(&author)
        .from("/settings/templates")
        .json(template.clone())
        .await
        .assert_redirect_to("/settings/templates");
    app.get("/settings/templates")
        .acting_as(&viewer)
        .await
        .assert_inertia()
        .component("settings/Templates")
        .has_count("templates", 1)
        .equals("templates.0.name", "Shared");
    app.get("/settings/templates")
        .acting_as(&author)
        .header("Accept", "application/json")
        .await
        .assert_json_path("templates.0.name", "Private")
        .assert_json_path("templates.1.name", "Shared");
    let shared = reload(&workspace, async || {
        MessageTemplate::first_where(MessageTemplate::shared.eq(true)).await
    })
    .await?
    .unwrap();
    let route = format!("/message-templates/{}", shared.id);
    app.put(&route)
        .acting_as(&viewer)
        .json(template.clone())
        .await
        .assert_forbidden();
    template["channel"] = json!("sms");
    app.put(&route)
        .acting_as(&owner)
        .from("/settings/templates")
        .json(template)
        .await
        .assert_redirect_to("/settings/templates");
    app.get("/settings/templates")
        .acting_as(&viewer)
        .header("Accept", "application/json")
        .await
        .assert_json_path("templates.0.channel", "sms")
        .assert_json_path("templates.0.subject", serde_json::Value::Null);
    app.delete(&route)
        .acting_as(&author)
        .from("/settings/templates")
        .await
        .assert_redirect_to("/settings/templates");
    app.get("/settings/templates")
        .acting_as(&viewer)
        .await
        .assert_inertia()
        .has_count("templates", 0);
    Ok(())
}

#[laravel::test]
async fn tracked_email_escapes_body_and_counts_only_valid_clicks(app: Application) -> laravel::Result<()> {
    use app::mail::CrmMessageEmail;
    use laravel::mail;

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let guest = contact(&workspace, "Customer", Some("customer@example.com")).await?;
    let mail = mail::fake();
    let record = format!("/contacts/{}", guest.id);
    let original = "https://example.com/proposal?a=1&b=2";
    app.post(format!("/records/contact/{}/messages", guest.id))
        .acting_as(&owner)
        .from(&record)
        .json(json!({
            "channel":"email","subject":"Proposal","body":format!("<b>hello</b> {original}.")
        }))
        .await
        .assert_redirect_to(&record);
    let message = reload(&workspace, async || Message::query().first_or_fail().await).await?;
    assert!(message.error.is_none(), "{:?}", message.error);
    let sent = mail.sent::<CrmMessageEmail>();
    let sent = sent.first().expect("fallback email");
    assert!(sent.mailable().html.contains("&lt;b&gt;hello&lt;/b&gt;"));
    assert!(sent.mailable().html.contains("open.gif"));
    let tracked = sent
        .mailable()
        .body
        .split_whitespace()
        .last()
        .unwrap()
        .trim_end_matches('.');
    let path = url::Url::parse(tracked).unwrap().path().to_owned();
    let message = reload(&workspace, async || Message::query().first_or_fail().await).await?;
    let token = message.tracking_token.as_deref().unwrap();
    let pixel = format!("/t/{}/{token}/open.gif", workspace.id);
    app.get(&pixel)
        .await
        .assert_ok()
        .assert_header("content-type", "image/gif")
        .assert_header("cache-control", "no-store");
    app.get(format!("{path}x")).await.assert_not_found();
    app.get(&path).await.assert_redirect_to(original);
    app.get(&path).await.assert_redirect_to(original);
    reload(&workspace, async || {
        let message = Message::find_or_fail(message.id).await?;
        assert_eq!(message.opens, 1);
        assert_eq!(message.clicks, 2);
        assert!(message.opened_at.is_some() && message.clicked_at.is_some());
        assert_eq!(
            RecordEvent::query()
                .filter(RecordEvent::kind.eq("contact.clicked"))
                .count()
                .await?,
            1
        );
        Ok(())
    })
    .await
}
