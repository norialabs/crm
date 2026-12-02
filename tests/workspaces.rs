mod support;

use app::models::{Invitation, Membership, Organization, Pipeline, PipelineStage, Role, User, Workspace};
use app::tenancy;
use laravel::testing::prelude::*;
use support::{owner_with_workspace, path};

#[laravel::test]
async fn registering_creates_a_workspace_with_an_owner_and_a_pipeline(app: Application) -> laravel::Result<()> {
    app.post("/register")
        .form([
            ("name", "Wanjiku Kamau"),
            ("email", "Wanjiku@Example.com"),
            ("password", "correct-horse-battery"),
            ("password_confirmation", "correct-horse-battery"),
            ("workspace", "Noria Labs"),
            ("currency", "kes"),
        ])
        .await
        .assert_redirect_to("/w/noria-labs");

    let user = User::first_where(User::email.eq("wanjiku@example.com"))
        .await?
        .expect("user");
    let workspace = Workspace::first_where(Workspace::slug.eq("noria-labs"))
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

    app.get(path(&workspace, "/settings"))
        .acting_as(&outsider)
        .await
        .assert_not_found();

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
        .header("referer", path(&workspace, "/settings"))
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
        .form([
            ("name", "Baraka"),
            ("password", "a-long-passphrase"),
            ("password_confirmation", "a-long-passphrase"),
        ])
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

    app.get(path(&workspace, "/deals"))
        .acting_as(&seller)
        .await
        .assert_not_found();

    Ok(())
}

#[laravel::test]
async fn a_removed_member_keeps_their_seat_and_gets_it_back_when_invited_again(
    app: Application,
) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let seller = support::member_of(&workspace, Role::Admin).await?;
    let account = support::organization(&workspace, "Globex").await?;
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
            Organization::find_or_fail(account.id).await?,
        ))
    })
    .await?;
    assert!(removed.deleted_at.is_some());
    assert_eq!(unowned.owner_id, None);

    app.get(path(&workspace, "/settings"))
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

    app.get(path(&workspace, "/settings"))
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
