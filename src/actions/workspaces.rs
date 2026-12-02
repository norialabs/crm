use laravel::db;
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::str::{self, Uuid};
use sha2::{Digest, Sha256};

use crate::models::{Deal, Invitation, Membership, Pipeline, PipelineStage, Role, User, Workspace};
use crate::tenancy;

const DEFAULT_STAGES: &[(&str, i16)] = &[
    ("Lead", 10),
    ("Qualified", 25),
    ("Proposal", 50),
    ("Negotiation", 75),
    ("Commitment", 90),
];

const INVITATION_DAYS: i64 = 14;

pub async fn create(owner: &User, name: &str, currency: &str) -> laravel::Result<Workspace> {
    db::transaction(async |_| {
        let workspace = insert_with_free_slug(name, currency).await?;

        tenancy::run(workspace.id, async || {
            create!(Membership {
                workspace_id: workspace.id,
                user_id: owner.id,
                role: Role::Owner
            })
            .await?;
            seed_default_pipeline(workspace.id).await
        })
        .await?;

        Ok(workspace)
    })
    .await
}

pub async fn seed_default_pipeline(workspace_id: Uuid) -> laravel::Result<Pipeline> {
    let pipeline = create!(Pipeline {
        workspace_id,
        name: "Sales",
        position: 0
    })
    .await?;

    for (position, (name, probability)) in DEFAULT_STAGES.iter().enumerate() {
        create!(PipelineStage {
            workspace_id,
            pipeline_id: pipeline.id,
            name: *name,
            position: position as i32,
            probability: *probability,
        })
        .await?;
    }

    Ok(pipeline)
}

pub fn hash_token(token: &str) -> String {
    Sha256::digest(token.as_bytes())
        .iter()
        .map(|byte| format!("{byte:02x}"))
        .collect()
}

pub async fn invite(
    workspace_id: Uuid,
    inviter_id: Uuid,
    email: &str,
    role: Role,
) -> laravel::Result<(Invitation, String)> {
    let token = str::random(48);
    let token_hash = hash_token(&token);

    let invitation = tenancy::run(workspace_id, async || {
        Invitation::query()
            .filter(Invitation::workspace_id.eq(workspace_id) & Invitation::email.eq(email))
            .filter(Invitation::accepted_at.is_null())
            .delete()
            .await?;

        create!(Invitation {
            workspace_id,
            email,
            role,
            token_hash: &token_hash,
            inviter_id,
            expires_at: laravel::now().plus(INVITATION_DAYS.days()),
        })
        .await
    })
    .await?;

    Ok((invitation, token))
}

pub async fn find_invitation(token: &str) -> laravel::Result<Option<Invitation>> {
    let token_hash = hash_token(token);

    tenancy::by_invitation_token(&token_hash, async || {
        Invitation::query()
            .with(Invitation::workspace)
            .filter(Invitation::token_hash.eq(&token_hash) & Invitation::is_pending())
            .first()
            .await
    })
    .await
}

pub async fn accept(mut invitation: Invitation, user: &User) -> laravel::Result<()> {
    tenancy::run(invitation.workspace_id, async || {
        let seated = Membership::query()
            .filter(Membership::workspace_id.eq(invitation.workspace_id) & Membership::user_id.eq(user.id))
            .exists()
            .await?;

        if !seated {
            create!(Membership {
                workspace_id: invitation.workspace_id,
                user_id: user.id,
                role: invitation.role
            })
            .await?;
        }

        update!(invitation {
            accepted_at: laravel::now()
        })
        .await?;

        Ok(())
    })
    .await
}

pub async fn remove_member(workspace_id: Uuid, member: Membership, successor_id: Uuid) -> laravel::Result<()> {
    tenancy::run(workspace_id, async || {
        update!(Deal::query().filter(Deal::workspace_id.eq(workspace_id) & Deal::owner_id.eq(member.user_id)) {
            owner_id: successor_id,
        })
        .await?;

        member.delete().await?;

        Ok(())
    })
    .await
}

async fn insert_with_free_slug(name: &str, currency: &str) -> laravel::Result<Workspace> {
    let base: String = name.ascii().slug().chars().take(48).collect();
    let base = if base.is_empty() { "workspace".to_owned() } else { base };

    let mut slug = base.clone();

    for _ in 0..5 {
        let attempt = db::transaction(async |_| {
            create!(Workspace {
                name,
                slug: &slug,
                currency
            })
            .await
        })
        .await;

        match attempt {
            Err(error) if db::is_unique_violation(&error) => {
                slug = format!("{base}-{}", str::random(5).to_lowercase());
            }
            result => return result,
        }
    }

    Err(laravel::abort(409))
}
