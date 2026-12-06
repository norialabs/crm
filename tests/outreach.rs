mod support;

use app::models::{Company, Deal, Discovery, DiscoverySearch, DiscoveryStatus, OutreachEntry, Role};
use laravel::http::client;
use laravel::model::update;
use laravel::testing::prelude::*;
use support::{company, member_of, owner_with_workspace, path, reload, stages};

#[laravel::test]
async fn website_check_and_archive_save_verified_details(app: Application) -> laravel::Result<()> {
    let _http = client::fake()
        .with(
            "web.archive.org/*",
            "<html><body>Email hello@broken.example.com or call +254 712 345 678</body></html>",
        )
        .with(
            "archive.org/*",
            json!({
                "archived_snapshots": {
                    "closest": {
                        "available": true,
                        "url": "http://web.archive.org/web/20250101120000/https://broken.example.com/",
                        "timestamp": "20250101120000"
                    }
                }
            }),
        )
        .with(
            "https://broken.example.com/*",
            client::response()
                .body("<html><body>This domain is for sale</body></html>")
                .header("content-type", "text/html"),
        );

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let mut target = company(&workspace, "Broken Co").await?;
    reload(&workspace, async || {
        update!(target {
            website: Some("https://broken.example.com"),
        })
        .await
    })
    .await?;

    let check = app
        .post(path(&workspace, &format!("/companies/{}/website-check", target.id)))
        .acting_as(&owner)
        .await;
    check.assert_ok();
    assert_eq!(check.json()["status"], "parked");

    let refreshed = reload(&workspace, async || Company::find_or_fail(target.id).await).await?;
    assert_eq!(refreshed.website_status.as_deref(), Some("parked"));

    let archive = app
        .post(path(&workspace, &format!("/companies/{}/website-archive", target.id)))
        .acting_as(&owner)
        .await;
    archive.assert_ok();
    assert_eq!(archive.json()["emails"][0], "hello@broken.example.com");
    assert_eq!(archive.json()["phones"][0], "+254712345678");

    app.post(path(
        &workspace,
        &format!("/companies/{}/website-archive/contact", target.id),
    ))
    .acting_as(&owner)
    .json(json!({ "field": "email", "value": "hello@broken.example.com" }))
    .await
    .assert_no_content();

    let saved = reload(&workspace, async || Company::find_or_fail(target.id).await).await?;
    assert_eq!(saved.email.as_deref(), Some("hello@broken.example.com"));
    assert!(saved.email_source_url.is_some());
    Ok(())
}

#[laravel::test]
async fn directory_discovery_saved_searches_and_outreach_flow_work(app: Application) -> laravel::Result<()> {
    let _http = client::fake().with(
        "overpass-api.de/api/interpreter*",
        json!({
            "elements": [
                {
                    "type": "node",
                    "id": 42,
                    "tags": {
                        "name": "Kilimani Dental",
                        "amenity": "dentist",
                        "phone": "+254 711 222 333",
                        "website": "https://kilimanidental.example.com"
                    }
                },
                {
                    "type": "node",
                    "id": 43,
                    "tags": {
                        "name": "Westlands Optics",
                        "shop": "optician"
                    }
                }
            ]
        }),
    );

    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let member = member_of(&workspace, Role::Member).await?;
    let pipeline_stages = stages(&workspace).await?;
    let first_stage = pipeline_stages[0].id;
    let reply_stage = pipeline_stages[1].id;

    app.put(path(&workspace, "/outreach/settings"))
        .acting_as(&member)
        .json(json!({ "follow_up_days": 3, "close_days": 14 }))
        .await
        .assert_forbidden();

    app.put(path(&workspace, "/outreach/settings"))
        .acting_as(&owner)
        .json(json!({
            "follow_up_days": 3,
            "close_days": 14,
            "lose_deals": true,
            "needs_consent": false,
            "opt_out_words": "stop\nacha"
        }))
        .await
        .assert_no_content();

    let found = app
        .post(path(&workspace, "/outreach/directory"))
        .acting_as(&owner)
        .json(json!({ "town": "Nairobi", "keyword": "dentist" }))
        .await;
    found.assert_ok();
    assert_eq!(found.json()["found"], 2);

    let discoveries = reload(&workspace, async || {
        Discovery::query()
            .filter(Discovery::workspace_id.eq(workspace.id))
            .order_by(Discovery::name)
            .get()
            .await
    })
    .await?;
    assert_eq!(discoveries.len(), 2);
    let dental = &discoveries[0];
    let optics = &discoveries[1];

    app.delete(path(&workspace, &format!("/outreach/discoveries/{}", optics.id)))
        .acting_as(&owner)
        .await
        .assert_no_content();
    assert_eq!(
        reload(&workspace, async || Discovery::find_or_fail(optics.id).await)
            .await?
            .status,
        DiscoveryStatus::Dismissed
    );

    let accepted = app
        .post(path(&workspace, &format!("/outreach/discoveries/{}/accept", dental.id)))
        .acting_as(&owner)
        .json(json!({
            "channel": "whatsapp",
            "draft": "Hi Kilimani Dental, quick note.",
            "first_stage_id": first_stage,
            "reply_stage_id": reply_stage,
        }))
        .await;
    accepted.assert_created();

    let entry = reload(&workspace, async || {
        OutreachEntry::query()
            .filter(OutreachEntry::workspace_id.eq(workspace.id))
            .first_or_fail()
            .await
    })
    .await?;

    let prep = app
        .post(path(&workspace, &format!("/outreach/{}/prepare", entry.id)))
        .acting_as(&owner)
        .await;
    prep.assert_ok();
    assert_eq!(prep.json()["phone"], "+254711222333");

    app.post(path(&workspace, &format!("/outreach/{}/sent", entry.id)))
        .acting_as(&owner)
        .json(json!({ "body": "Hi Kilimani Dental, quick note.", "follow_up": false }))
        .await
        .assert_no_content();

    let after_send = reload(&workspace, async || OutreachEntry::find_or_fail(entry.id).await).await?;
    assert!(after_send.sent_at.is_some());
    let deal_id = after_send.deal_id.expect("deal opened on send");

    app.post(path(&workspace, &format!("/outreach/{}/reply", entry.id)))
        .acting_as(&owner)
        .json(json!({ "body": "Yes, let us talk tomorrow", "opted_out": false }))
        .await
        .assert_no_content();

    let moved = reload(&workspace, async || Deal::find_or_fail(deal_id).await).await?;
    assert_eq!(moved.pipeline_stage_id, reply_stage);

    let created_search = app
        .post(path(&workspace, "/outreach/searches"))
        .acting_as(&owner)
        .json(json!({
            "town": "Nairobi",
            "keyword": "dentist",
            "every_days": 7,
            "site_filter": "any",
            "auto_add": false,
            "auto_queue": false,
            "channel": "whatsapp"
        }))
        .await;
    created_search.assert_created();
    let search_id = created_search.json()["id"].as_str().unwrap().to_owned();

    app.get(path(&workspace, "/outreach"))
        .acting_as(&owner)
        .await
        .assert_ok()
        .assert_inertia()
        .component("outreach/Index")
        .has_count("searches", 1);

    app.delete(path(&workspace, &format!("/outreach/searches/{search_id}")))
        .acting_as(&owner)
        .await
        .assert_no_content();
    assert_eq!(
        reload(&workspace, async || {
            DiscoverySearch::query()
                .filter(DiscoverySearch::workspace_id.eq(workspace.id) & DiscoverySearch::is_live())
                .count()
                .await
        })
        .await?,
        0
    );
    Ok(())
}
