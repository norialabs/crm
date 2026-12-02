#![allow(dead_code)]

use app::actions;
use app::models::{Membership, Role, User, Workspace};
use app::tenancy;
use laravel::model::create;

pub async fn owner_with_workspace(name: &str) -> laravel::Result<(User, Workspace)> {
    let user = User::factory().create().await?;
    let workspace = actions::workspaces::create(&user, name, "KES").await?;

    Ok((user, workspace))
}

pub async fn member_of(workspace: &Workspace, role: Role) -> laravel::Result<User> {
    let user = User::factory().create().await?;

    tenancy::run(workspace.id, async || {
        create!(Membership {
            workspace_id: workspace.id,
            user_id: user.id,
            role
        })
        .await
    })
    .await?;

    Ok(user)
}

pub fn path(workspace: &Workspace, rest: &str) -> String {
    format!("/w/{}{rest}", workspace.slug)
}
