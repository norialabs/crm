mod support;

use app::actions::privacy;
use app::models::{Channel, Consent, Contact, Message, MessageStatus, Role};
use laravel::model::create;
use laravel::testing::prelude::*;
use support::{member_of, owner_with_workspace, reload};

async fn make_contact(workspace_id: laravel::str::Uuid) -> laravel::Result<Contact> {
    app::tenancy::run(workspace_id, async || {
        create!(Contact {
            workspace_id,
            first_name: "Neema",
            last_name: "Wanjiru",
            email: "neema@example.com",
            phone: "+254733444555",
            notes: "Private notes",
        })
        .await
    })
    .await
}

#[laravel::test]
async fn consent_controls_and_contact_data_requests_work_through_http(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let contact = make_contact(workspace.id).await?;
    let base = format!("/contacts/{}", contact.id);

    app.post(format!("{base}/consents"))
        .acting_as(&owner)
        .from(&base)
        .form([
            ("channel", "sms"),
            ("status", "withdrawn"),
            ("basis", "consent"),
            ("source", "Asked by phone"),
        ])
        .await
        .assert_redirect_back();
    let reachable = app::tenancy::run(workspace.id, async || {
        privacy::reachable(workspace.id, contact.id, Channel::Sms, false).await
    })
    .await?;
    assert!(reachable.is_err());

    let message_body = "My private reference is 12345678";
    app::tenancy::run(workspace.id, async || {
        create!(Message {
            workspace_id: workspace.id,
            contact_id: contact.id,
            channel: Channel::Email,
            direction: "inbound",
            provider: "test",
            body_text: message_body,
            status: MessageStatus::Received,
            sent_at: laravel::now(),
        })
        .await?;
        Ok(())
    })
    .await?;
    let exported = app.get(format!("{base}/personal-data")).acting_as(&member).await;
    exported
        .assert_ok()
        .assert_header_contains("content-disposition", "contact-");
    assert!(exported.text().contains(message_body));
    assert!(exported.text().contains("Wanjiru"));

    app.delete(format!("{base}/personal-data"))
        .acting_as(&member)
        .json(json!({"confirm": "ERASE"}))
        .await
        .assert_forbidden();
    app.delete(format!("{base}/personal-data"))
        .acting_as(&owner)
        .json(json!({"confirm": "yes"}))
        .await
        .assert_invalid(&["confirm"]);
    app.delete(format!("{base}/personal-data"))
        .acting_as(&owner)
        .json(json!({"confirm": "ERASE", "note": "Requested by email"}))
        .await
        .assert_redirect_to("/contacts");

    let erased = reload(&workspace, async || Contact::find_or_fail(contact.id).await).await?;
    assert_eq!(erased.first_name, "Erased contact");
    assert!(erased.email.is_none() && erased.phone.is_none() && erased.notes.is_none());
    let body = reload(&workspace, async || {
        Message::query()
            .filter(Message::workspace_id.eq(workspace.id) & Message::contact_id.eq(contact.id))
            .first_or_fail()
            .await
    })
    .await?;
    assert!(body.body_text.is_none());
    let requests = reload(&workspace, async || {
        app::models::DataRequest::query()
            .filter(app::models::DataRequest::workspace_id.eq(workspace.id))
            .get()
            .await
    })
    .await?;
    assert_eq!(requests.len(), 2);
    assert!(requests.iter().any(|request| request.kind == "access"));
    assert!(requests.iter().any(|request| request.kind == "erasure"));

    Ok(())
}

#[laravel::test]
async fn workspace_privacy_settings_and_retention_scrub_are_enforced(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let person = make_contact(workspace.id).await?;
    app.put("/privacy")
        .acting_as(&member)
        .json(json!({"outreach_needs_consent": true, "message_retention_days": 90}))
        .await
        .assert_forbidden();
    app.put("/privacy")
        .acting_as(&owner)
        .from("/settings/workspace")
        .json(json!({"outreach_needs_consent": true, "message_retention_days": 90}))
        .await
        .assert_redirect_back();

    app::tenancy::run(workspace.id, async || {
        create!(Consent {
            workspace_id: workspace.id,
            contact_id: person.id,
            channel: "sms",
            status: "granted",
            basis: "consent",
            source: "Test",
            recorded_at: laravel::now(),
        })
        .await?;
        create!(Message {
            workspace_id: workspace.id,
            contact_id: person.id,
            channel: Channel::Sms,
            direction: "inbound",
            provider: "test",
            body_text: "Expired body",
            status: MessageStatus::Received,
            sent_at: laravel::now().minus(100.days()),
        })
        .await?;
        Ok(())
    })
    .await?;
    app::http::handlers::privacy::purge_old_messages().await?;
    let reachable = app::tenancy::run(workspace.id, async || {
        privacy::reachable(workspace.id, person.id, Channel::Sms, true).await
    })
    .await?;
    assert!(reachable.is_ok());
    let messages = reload(&workspace, async || {
        Message::query()
            .filter(Message::workspace_id.eq(workspace.id) & Message::contact_id.eq(person.id))
            .get()
            .await
    })
    .await?;
    assert_eq!(messages.len(), 1);
    assert!(messages[0].body_text.is_none());

    let (other_owner, other_workspace) = owner_with_workspace("Outside").await?;
    let other = make_contact(other_workspace.id).await?;
    app.get(format!("/contacts/{}/personal-data", person.id))
        .acting_as(&other_owner)
        .await
        .assert_not_found();
    app.get(format!("/contacts/{}/personal-data", other.id))
        .acting_as(&owner)
        .await
        .assert_not_found();
    Ok(())
}
