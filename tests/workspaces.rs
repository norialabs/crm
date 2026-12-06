mod support;

use app::models::{Company, Invitation, Membership, Pipeline, PipelineStage, Role, User, Workspace};
use app::tenancy;
use laravel::testing::prelude::*;
use support::{owner_with_workspace, path};

#[laravel::test]
async fn registering_creates_a_workspace_with_an_owner_and_a_pipeline(app: Application) -> laravel::Result<()> {
    app.post("/register")
        .with_session(json!({ "pending_sign_up": { "email": "wanjiku@example.com" } }))
        .form([
            ("name", "Wanjiku Kamau"),
            ("workspace", "Noria Technologies"),
            ("currency", "kes"),
        ])
        .await
        .assert_redirect_to("/");

    let user = User::first_where(User::email.eq("wanjiku@example.com"))
        .await?
        .expect("user");
    let workspace = Workspace::first_where(Workspace::slug.eq("noria-technologies"))
        .await?
        .expect("workspace");
    assert_eq!(workspace.currency, "KES");

    let (seats, stages) = tenancy::run(workspace.id, async || {
        let seats = Membership::query()
            .filter(Membership::workspace_id.eq(workspace.id))
            .get()
            .await?;
        let pipeline = Pipeline::first_where(Pipeline::workspace_id.eq(workspace.id))
            .await?
            .expect("pipeline");
        let stages = PipelineStage::query()
            .filter(PipelineStage::pipeline_id.eq(pipeline.id))
            .count()
            .await?;

        Ok((seats, stages))
    })
    .await?;

    assert_eq!(seats.len(), 1);
    assert_eq!(seats[0].user_id, user.id);
    assert_eq!(seats[0].role, Role::Owner);
    assert_eq!(stages, 5);

    Ok(())
}

#[laravel::test]
async fn a_second_workspace_with_the_same_name_gets_its_own_slug(app: Application) -> laravel::Result<()> {
    let (_, first) = owner_with_workspace("Acme").await?;
    let (_, second) = owner_with_workspace("Acme").await?;

    assert_eq!(first.slug, "acme");
    assert_ne!(second.slug, first.slug);
    assert!(second.slug.starts_with("acme-"));

    let _ = app;
    Ok(())
}

#[laravel::test]
async fn outsiders_cannot_open_a_workspace(app: Application) -> laravel::Result<()> {
    let (_, workspace) = owner_with_workspace("Acme").await?;
    let (outsider, _) = owner_with_workspace("Globex").await?;

    app.post(format!("/workspaces/{}/switch", workspace.id))
        .acting_as(&outsider)
        .await
        .assert_not_found();
    app.get(format!("/workspaces/{}/open?to=/settings", workspace.id))
        .acting_as(&outsider)
        .await
        .assert_not_found();
    app.get("/settings/workspace")
        .acting_as(&outsider)
        .await
        .assert_ok()
        .assert_inertia()
        .equals("tenant.name", "Globex");

    Ok(())
}

#[laravel::test]
async fn rows_are_invisible_without_a_workspace_in_scope(_app: Application) -> laravel::Result<()> {
    owner_with_workspace("Acme").await?;

    assert_eq!(Pipeline::query().count().await?, 0);
    assert_eq!(Membership::query().count().await?, 0);

    Ok(())
}

#[laravel::test]
async fn an_invited_person_joins_with_a_new_account(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;

    app.post(path(&workspace, "/invitations"))
        .acting_as(&owner)
        .header("referer", path(&workspace, "/settings/workspace"))
        .form([("email", "Baraka@Example.com"), ("role", "member")])
        .follow_redirects()
        .await
        .assert_inertia()
        .component("settings/Workspace")
        .has_flash("invitation_url")
        .has_count("invitations", 1)
        .equals("invitations.0.email", "baraka@example.com");

    let (_, token) =
        app::actions::workspaces::invite(workspace.id, owner.id, "baraka@example.com", Role::Member).await?;

    app.get(format!("/invitations/{token}"))
        .await
        .assert_inertia()
        .component("invitations/Accept")
        .equals("email", "baraka@example.com")
        .equals("workspace", "Acme");

    app.post(format!("/invitations/{token}"))
        .form([("name", "Baraka")])
        .await
        .assert_redirect_to(path(&workspace, ""));

    let joined = User::first_where(User::email.eq("baraka@example.com"))
        .await?
        .expect("user");
    let seat = tenancy::run(workspace.id, async || {
        Membership::query()
            .filter(Membership::workspace_id.eq(workspace.id) & Membership::user_id.eq(joined.id))
            .first()
            .await
    })
    .await?
    .expect("seat");
    assert_eq!(seat.role, Role::Member);

    app.get(format!("/invitations/{token}")).await.assert_not_found();

    Ok(())
}

#[laravel::test]
async fn an_invitation_only_works_for_the_address_it_was_sent_to(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let (someone_else, _) = owner_with_workspace("Globex").await?;
    let (_, token) =
        app::actions::workspaces::invite(workspace.id, owner.id, "baraka@example.com", Role::Member).await?;

    app.post(format!("/invitations/{token}"))
        .acting_as(&someone_else)
        .form([("signed_in", "1")])
        .await
        .assert_invalid(&["signed_in"]);

    Ok(())
}

#[laravel::test]
async fn members_cannot_invite_or_change_roles(app: Application) -> laravel::Result<()> {
    let (_, workspace) = owner_with_workspace("Acme").await?;
    let seller = support::member_of(&workspace, Role::Member).await?;

    app.post(path(&workspace, "/invitations"))
        .acting_as(&seller)
        .form([("email", "x@example.com"), ("role", "member")])
        .await
        .assert_forbidden();

    Ok(())
}

#[laravel::test]
async fn admins_cannot_make_owners(app: Application) -> laravel::Result<()> {
    let (_, workspace) = owner_with_workspace("Acme").await?;
    let admin = support::member_of(&workspace, Role::Admin).await?;

    app.post(path(&workspace, "/invitations"))
        .acting_as(&admin)
        .form([("email", "x@example.com"), ("role", "owner")])
        .await
        .assert_forbidden();

    Ok(())
}

#[laravel::test]
async fn the_last_owner_cannot_step_down(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let seat = tenancy::run(workspace.id, async || {
        Membership::query()
            .filter(Membership::workspace_id.eq(workspace.id))
            .first_or_fail()
            .await
    })
    .await?;

    app.delete(path(&workspace, &format!("/members/{}", seat.id)))
        .acting_as(&owner)
        .await
        .assert_invalid(&["member"]);

    Ok(())
}

#[laravel::test]
async fn removing_a_member_hands_their_deals_to_whoever_removed_them(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let seller = support::member_of(&workspace, Role::Member).await?;
    let theirs = support::deal(&workspace, &seller, "Payroll", 1_000, None).await?;
    let seat = tenancy::run(workspace.id, async || {
        Membership::query()
            .filter(Membership::workspace_id.eq(workspace.id) & Membership::user_id.eq(seller.id))
            .first_or_fail()
            .await
    })
    .await?;

    app.delete(path(&workspace, &format!("/members/{}", seat.id)))
        .acting_as(&owner)
        .await
        .assert_redirect();

    let handed_over = tenancy::run(workspace.id, async || app::models::Deal::find_or_fail(theirs.id).await).await?;
    assert_eq!(handed_over.owner_id, owner.id);

    app.get("/deals")
        .acting_as(&seller)
        .await
        .assert_redirect_to("/workspaces");

    Ok(())
}

#[laravel::test]
async fn a_removed_member_keeps_their_seat_and_gets_it_back_when_invited_again(
    app: Application,
) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let seller = support::member_of(&workspace, Role::Admin).await?;
    let account = support::company(&workspace, "Globex").await?;
    let seat = tenancy::run(workspace.id, async || {
        let mut account = account.clone();
        laravel::model::update!(account { owner_id: seller.id }).await?;

        Membership::first_where(Membership::workspace_id.eq(workspace.id) & Membership::user_id.eq(seller.id)).await
    })
    .await?
    .expect("seat");

    app.delete(path(&workspace, &format!("/members/{}", seat.id)))
        .acting_as(&owner)
        .await
        .assert_redirect();

    let (removed, unowned) = tenancy::run(workspace.id, async || {
        Ok((
            Membership::find_or_fail(seat.id).await?,
            Company::find_or_fail(account.id).await?,
        ))
    })
    .await?;
    assert!(removed.deleted_at.is_some());
    assert_eq!(unowned.owner_id, None);

    app.get(path(&workspace, "/settings/workspace"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("members", 1);

    app.post(path(&workspace, "/invitations"))
        .acting_as(&owner)
        .form([("email", seller.email.as_str()), ("role", "member")])
        .await
        .assert_redirect();

    let (_, token) = app::actions::workspaces::invite(workspace.id, owner.id, &seller.email, Role::Member).await?;

    app.post(format!("/invitations/{token}"))
        .acting_as(&seller)
        .form([("signed_in", "1")])
        .await
        .assert_redirect_to(path(&workspace, ""));

    let restored = tenancy::run(workspace.id, async || Membership::find_or_fail(seat.id).await).await?;
    assert_eq!(restored.deleted_at, None);
    assert_eq!(restored.role, Role::Member);

    app.get(path(&workspace, "/deals")).acting_as(&seller).await.assert_ok();

    Ok(())
}

#[laravel::test]
async fn a_revoked_invitation_is_kept_but_no_longer_opens(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let (invitation, token) =
        app::actions::workspaces::invite(workspace.id, owner.id, "baraka@example.com", Role::Member).await?;

    app.delete(path(&workspace, &format!("/invitations/{}", invitation.id)))
        .acting_as(&owner)
        .await
        .assert_redirect();

    app.get(format!("/invitations/{token}")).await.assert_not_found();

    app.get(path(&workspace, "/settings/workspace"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("invitations", 0);

    let mut revoked = tenancy::run(workspace.id, async || Invitation::find_or_fail(invitation.id).await).await?;
    assert!(revoked.deleted_at.is_some());

    assert_eq!(app::console::prune_stale_invitations().await?, 0);

    tenancy::run(workspace.id, async || {
        laravel::model::update!(revoked {
            deleted_at: laravel::now().minus(8.days())
        })
        .await
    })
    .await?;

    assert_eq!(app::console::prune_stale_invitations().await?, 1);

    Ok(())
}

#[laravel::test]
async fn stale_invitations_are_pruned(_app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let (mut invitation, _) =
        app::actions::workspaces::invite(workspace.id, owner.id, "late@example.com", Role::Member).await?;

    tenancy::run(workspace.id, async || {
        laravel::model::update!(invitation {
            expires_at: laravel::now().minus(1.days())
        })
        .await
    })
    .await?;

    assert_eq!(app::console::prune_stale_invitations().await?, 1);

    Ok(())
}

#[laravel::test]
async fn switching_workspace_persists_the_choice_for_the_workspace_picker(app: Application) -> laravel::Result<()> {
    let (owner, first) = owner_with_workspace("First").await?;
    let second = app::actions::workspaces::create(&owner, "Second", "KES").await?;

    app.get("/workspaces")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .component("workspaces/Index")
        .has_count("workspaces", 2);

    app.post(format!("/workspaces/{}/switch", second.id))
        .acting_as(&owner)
        .header("X-Inertia", "true")
        .await
        .assert_status(409)
        .assert_header_contains("X-Inertia-Location", "/");

    let owner = User::find_or_fail(owner.id).await?;
    assert_eq!(owner.current_workspace_id, Some(second.id));
    app.get("/workspaces").acting_as(&owner).await.assert_redirect_to("/");
    app.get("/deals")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("tenant.name", "Second");
    app.post("/deals")
        .acting_as(&owner)
        .header("X-Workspace", first.id.to_string())
        .json(json!({"title": "Stale tab"}))
        .await
        .assert_status(409);
    for workspace in [&first, &second] {
        tenancy::run(workspace.id, async || {
            let count = app::models::Deal::query()
                .filter(app::models::Deal::title.eq("Stale tab"))
                .count()
                .await?;
            assert_eq!(count, 0);
            Ok(())
        })
        .await?;
    }

    app.post(format!("/workspaces/{}/switch", first.id))
        .acting_as(&owner)
        .await
        .assert_redirect_to("/");
    assert_eq!(User::find_or_fail(owner.id).await?.current_workspace_id, Some(first.id));

    app.get(format!("/workspaces/{}/open?to=/settings/workspace", second.id))
        .acting_as(&owner)
        .await
        .assert_redirect_to("/settings/workspace");
    app.get(format!("/workspaces/{}/open?to=//example.test", first.id))
        .acting_as(&owner)
        .await
        .assert_redirect_to("/");

    Ok(())
}

#[laravel::test]
async fn switching_ignores_inaccessible_and_unavailable_workspaces(app: Application) -> laravel::Result<()> {
    let (owner, first) = owner_with_workspace("First").await?;
    let (_, outside) = owner_with_workspace("Outside").await?;
    let mut paused = app::actions::workspaces::create(&owner, "Paused", "KES").await?;
    let mut closing = app::actions::workspaces::create(&owner, "Closing", "KES").await?;
    let now = laravel::now();
    laravel::model::update!(&mut paused {
        suspended_at: now.clone()
    })
    .await?;
    laravel::model::update!(&mut closing {
        deletion_requested_at: now
    })
    .await?;

    app.get("/workspaces").acting_as(&owner).await.assert_redirect_to("/");

    for workspace in [&outside, &paused, &closing] {
        app.post(format!("/workspaces/{}/switch", workspace.id))
            .acting_as(&owner)
            .await
            .assert_not_found();
        app.get(format!("/workspaces/{}/open?to=/settings", workspace.id))
            .acting_as(&owner)
            .await
            .assert_not_found();
    }

    assert_eq!(User::find_or_fail(owner.id).await?.current_workspace_id, Some(first.id));
    Ok(())
}

#[laravel::test]
async fn a_workspace_owner_can_hand_over_to_an_existing_member(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Handover").await?;
    let successor = support::member_of(&workspace, Role::Member).await?;
    let (owner_seat, successor_seat) = tenancy::run(workspace.id, async || {
        let owner_seat = Membership::query()
            .filter(Membership::user_id.eq(owner.id))
            .first_or_fail()
            .await?;
        let successor_seat = Membership::query()
            .filter(Membership::user_id.eq(successor.id))
            .first_or_fail()
            .await?;
        Ok((owner_seat, successor_seat))
    })
    .await?;

    let endpoint = path(&workspace, &format!("/members/{}/ownership", successor_seat.id));
    app.post(&endpoint).acting_as(&successor).await.assert_forbidden();

    let settings = path(&workspace, "/settings/workspace");
    app.post(&endpoint)
        .acting_as(&owner)
        .header("referer", &settings)
        .await
        .assert_redirect_to(&settings);
    app.post(&endpoint).acting_as(&owner).await.assert_forbidden();

    tenancy::run(workspace.id, async || {
        assert_eq!(Membership::find_or_fail(owner_seat.id).await?.role, Role::Admin);
        assert_eq!(Membership::find_or_fail(successor_seat.id).await?.role, Role::Owner);
        Ok(())
    })
    .await
}

#[laravel::test]
async fn a_workspace_only_takes_a_supported_currency(app: Application) -> laravel::Result<()> {
    let (owner, _) = owner_with_workspace("Acme").await?;

    app.post("/workspaces")
        .acting_as(&owner)
        .form([("name", "Kampala office"), ("currency", "UGX")])
        .await
        .assert_invalid(&["currency"]);

    app.get("/workspaces?all=1")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .equals("currencies.EUR", json!({ "symbol": "€", "exponent": 2 }))
        .equals("currencies.KES", json!({ "symbol": "Ksh", "exponent": 0 }))
        .equals("currencies.USD", json!({ "symbol": "$", "exponent": 2 }));
    Ok(())
}

#[laravel::test]
async fn a_member_leaves_and_their_deals_go_to_an_owner(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let seller = support::member_of(&workspace, Role::Member).await?;
    let theirs = support::deal(&workspace, &seller, "Payroll", 1_000, None).await?;
    let seat = support::reload(&workspace, async || {
        Membership::query()
            .filter(Membership::workspace_id.eq(workspace.id) & Membership::user_id.eq(seller.id))
            .first_or_fail()
            .await
    })
    .await?;

    app.delete(format!("/members/{}", seat.id))
        .acting_as(&seller)
        .from("/settings/workspace")
        .await
        .assert_redirect_to("/workspaces?all=1");

    app.get("/deals")
        .acting_as(&seller)
        .follow_redirects()
        .await
        .assert_ok()
        .assert_inertia()
        .component("workspaces/Index");
    let handed = support::reload(&workspace, async || app::models::Deal::find_or_fail(theirs.id).await).await?;
    assert_eq!(handed.owner_id, owner.id);
    Ok(())
}

#[laravel::test]
async fn a_deleted_workspace_locks_at_once_and_is_purged_after_its_grace(app: Application) -> laravel::Result<()> {
    use app::mail::WorkspaceClosingEmail;
    use laravel::mail;
    use laravel::model::create;

    let emails = mail::fake();
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let partner = support::member_of(&workspace, Role::Owner).await?;
    let member = support::member_of(&workspace, Role::Member).await?;
    let (globex_owner, globex) = owner_with_workspace("Globex").await?;
    support::reload(&globex, async || {
        create!(Membership {
            workspace_id: globex.id,
            user_id: owner.id,
            role: Role::Member,
        })
        .await
    })
    .await?;
    let kept = support::deal(&globex, &globex_owner, "Globex deal", 1_000, None).await?;
    let gone = support::deal(&workspace, &owner, "Acme deal", 1_000, None).await?;
    support::contact(&workspace, "Achieng", None).await?;
    tenancy::switch_to(owner.id, workspace.id).await?;

    app.delete("/workspace")
        .acting_as(&member)
        .json(json!({ "confirm": "Acme" }))
        .await
        .assert_forbidden();
    app.delete("/workspace")
        .acting_as(&owner)
        .from("/settings/workspace")
        .json(json!({ "confirm": "acme" }))
        .await
        .assert_invalid(&["confirm"]);
    app.delete("/workspace")
        .acting_as(&owner)
        .from("/settings/workspace")
        .json(json!({ "confirm": "Acme" }))
        .await
        .assert_redirect_to("/workspaces?all=1");
    for who in [&owner, &partner] {
        emails.assert_queued_where::<WorkspaceClosingEmail>(|email| {
            email.has_to(who.email.as_str()) && email.mailable().workspace == "Acme"
        });
    }
    emails.assert_queued_times::<WorkspaceClosingEmail>(2);

    app.get("/deals")
        .acting_as(&member)
        .follow_redirects()
        .await
        .assert_inertia()
        .component("workspaces/Index")
        .has_count("workspaces", 0);
    app.get("/workspaces?all=1")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("workspaces", 2)
        .satisfies("workspaces", |list: Vec<serde_json::Value>| {
            list.iter()
                .any(|entry| entry["name"] == "Acme" && !entry["purge_on"].is_null())
        });
    app.post(format!("/workspaces/{}/keeping", workspace.id))
        .acting_as(&member)
        .await
        .assert_not_found();

    app.post(format!("/workspaces/{}/keeping", workspace.id))
        .acting_as(&partner)
        .await
        .assert_redirect_to("/");
    app.get("/deals")
        .acting_as(&member)
        .await
        .assert_inertia()
        .component("deals/Index");

    app.get("/settings/workspace").acting_as(&owner).await;
    app.delete("/workspace")
        .acting_as(&owner)
        .from("/settings/workspace")
        .json(json!({ "confirm": "Acme" }))
        .await
        .assert_redirect_to("/workspaces?all=1");

    app.travel(29.days());
    assert_eq!(app::actions::workspaces::purge_workspaces().await?, 0);
    app.travel(2.days());
    assert_eq!(app::actions::workspaces::purge_workspaces().await?, 1);

    assert!(Workspace::find(workspace.id).await?.is_none());
    assert!(support::events(&workspace, gone.id).await?.is_empty());
    let found = support::reload(&globex, async || app::models::Deal::find_or_fail(kept.id).await).await?;
    assert_eq!(found.title, "Globex deal");
    app.get("/deals")
        .acting_as(&owner)
        .await
        .assert_inertia()
        .component("deals/Index")
        .equals("tenant.name", "Globex");
    Ok(())
}
