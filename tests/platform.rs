mod support;

use app::models::{Membership, PlatformRole, Role, Workspace};
use laravel::model::update;
use laravel::testing::prelude::*;
use support::{member_of, owner_with_workspace, reload};

#[laravel::test]
async fn platform_owners_can_review_workspaces_people_and_manage_workspace_access(
    app: Application,
) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    app.get("/platform/workspaces")
        .acting_as(&owner)
        .await
        .assert_not_found();

    let mut platform_owner = owner.clone();
    update!(platform_owner {
        platform_role: Some(PlatformRole::Owner)
    })
    .await?;

    app.get("/platform/workspaces")
        .acting_as(&platform_owner)
        .await
        .assert_ok()
        .assert_inertia()
        .component("platform/Workspaces")
        .has_count("workspaces", 1)
        .equals("workspaces.0.name", "Acme")
        .equals("totals.seats", 1);
    app.get("/platform/people")
        .acting_as(&platform_owner)
        .await
        .assert_ok()
        .assert_inertia()
        .component("platform/People")
        .has_count("people", 1)
        .equals("people.0.two_factor", false);

    app.post(format!("/platform/workspaces/{}/suspension", workspace.id))
        .acting_as(&platform_owner)
        .from("/platform/workspaces")
        .await
        .assert_redirect_back_without_errors();
    app.get("/workspaces").acting_as(&owner).await.assert_ok();
    app.delete(format!("/platform/workspaces/{}/suspension", workspace.id))
        .acting_as(&platform_owner)
        .from("/platform/workspaces")
        .await
        .assert_redirect_back_without_errors();

    let member = member_of(&workspace, Role::Member).await?;
    let membership = reload(&workspace, async || {
        Membership::query()
            .filter(Membership::workspace_id.eq(workspace.id) & Membership::user_id.eq(member.id))
            .first_or_fail()
            .await
    })
    .await?;
    app.post(format!("/platform/workspaces/{}/owners", workspace.id))
        .acting_as(&platform_owner)
        .from("/platform/workspaces")
        .form([("membership_id", membership.id.to_string())])
        .await
        .assert_redirect_back_without_errors();
    let promoted = reload(&workspace, async || Membership::find_or_fail(membership.id).await).await?;
    assert_eq!(promoted.role, Role::Owner);

    app.put(format!("/platform/people/{}/role", member.id))
        .acting_as(&platform_owner)
        .from("/platform/people")
        .form([("role", "owner")])
        .await
        .assert_redirect_back_without_errors();
    app.put(format!("/platform/people/{}/role", member.id))
        .acting_as(&platform_owner)
        .from("/platform/people")
        .form([("role", "")])
        .await
        .assert_redirect_back_without_errors();
    app.put(format!("/platform/people/{}/role", platform_owner.id))
        .acting_as(&platform_owner)
        .from("/platform/people")
        .form([("role", "")])
        .await
        .assert_invalid(&["role"]);

    app.post(format!("/platform/workspaces/{}/deletion", workspace.id))
        .acting_as(&platform_owner)
        .from("/platform/workspaces")
        .form([("confirm", workspace.name.as_str())])
        .await
        .assert_redirect_back_without_errors();
    let closing = reload(&workspace, async || Workspace::find_or_fail(workspace.id).await).await?;
    assert!(closing.is_closing());
    app.delete(format!("/platform/workspaces/{}/deletion", workspace.id))
        .acting_as(&platform_owner)
        .from("/platform/workspaces")
        .await
        .assert_redirect_back_without_errors();
    let kept = reload(&workspace, async || Workspace::find_or_fail(workspace.id).await).await?;
    assert!(!kept.is_closing());

    Ok(())
}

#[laravel::test]
async fn platform_owner_command_is_idempotent_and_selects_the_workspace(app: Application) -> laravel::Result<()> {
    use app::models::{User, Workspace};

    let command =
        "platform:owner --name 'Admin' --email ADMIN@example.com --workspace 'CRM Admin' --phone +254711000625";
    for _ in 0..2 {
        app.command(command).await.assert_successful();
    }
    let user = User::first_where(User::email.eq("admin@example.com")).await?.unwrap();
    assert!(user.is_platform_owner());
    assert!(user.email_verified_at.is_some());
    assert_eq!(user.phone.as_deref(), Some("+254711000625"));
    let workspace = Workspace::find_or_fail(user.current_workspace_id.unwrap()).await?;
    assert_eq!(workspace.name, "CRM Admin");
    assert_eq!(
        Workspace::query()
            .filter(Workspace::name.eq("CRM Admin"))
            .count()
            .await?,
        1
    );
    Ok(())
}
