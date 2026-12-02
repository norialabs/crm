mod support;

use app::models::{Membership, Pipeline, PipelineStage, Role, User, Workspace};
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

    app.get(&path(&workspace, "/settings"))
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
