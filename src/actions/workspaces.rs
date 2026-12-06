use laravel::db;
use laravel::model::{create, update};
use laravel::prelude::*;
use laravel::str::{self, Uuid};
use laravel::time::Timestamp;
use sha2::{Digest, Sha256};

use crate::models::{
    Activity, CloseOutcome, CloseReason, Company, Contact, Deal, Invitation, Membership, Partner, Pipeline,
    PipelineStage, Role, TeamMember, User, Workspace,
};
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
            seed_default_pipeline(workspace.id).await?;
            seed_close_reasons(workspace.id).await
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

pub async fn seed_close_reasons(workspace_id: Uuid) -> laravel::Result<()> {
    let defaults: [(CloseOutcome, &[&str]); 2] = [
        (
            CloseOutcome::Won,
            &["Price", "Product fit", "Relationship", "Speed", "Referral"],
        ),
        (
            CloseOutcome::Lost,
            &[
                "Price",
                "Went with a competitor",
                "No budget",
                "No decision",
                "Timing",
                "Not a fit",
            ],
        ),
    ];
    for (outcome, labels) in defaults {
        for (position, label) in labels.iter().enumerate() {
            create!(CloseReason {
                workspace_id,
                outcome,
                label: *label,
                position: position as i32
            })
            .await?;
        }
    }
    Ok(())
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
        update!(Invitation::query()
            .filter(Invitation::workspace_id.eq(workspace_id) & Invitation::email.eq(email))
            .filter(Invitation::accepted_at.is_null() & Invitation::deleted_at.is_null())
        {
            deleted_at: laravel::now()
        })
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
        let seat = Membership::query()
            .filter(Membership::workspace_id.eq(invitation.workspace_id) & Membership::user_id.eq(user.id))
            .first()
            .await?;

        match seat {
            None => {
                create!(Membership {
                    workspace_id: invitation.workspace_id,
                    user_id: user.id,
                    role: invitation.role
                })
                .await?;
            }
            Some(mut seat) if seat.deleted_at.is_some() => {
                update!(seat {
                    role: invitation.role,
                    deleted_at: None::<Timestamp>,
                })
                .await?;
            }
            Some(_) => {}
        }

        update!(invitation {
            accepted_at: laravel::now()
        })
        .await?;

        Ok(())
    })
    .await
}

pub async fn remove_member(workspace_id: Uuid, mut member: Membership, successor_id: Uuid) -> laravel::Result<()> {
    tenancy::run(workspace_id, async || {
        let (workspace, user) = (workspace_id, member.user_id);

        update!(Deal::query().filter(Deal::workspace_id.eq(workspace) & Deal::owner_id.eq(user)) {
            owner_id: successor_id,
        })
        .await?;

        update!(Company::query().filter(Company::workspace_id.eq(workspace) & Company::owner_id.eq(user)) {
            owner_id: None::<Uuid>,
        })
        .await?;

        update!(Contact::query().filter(Contact::workspace_id.eq(workspace) & Contact::owner_id.eq(user)) {
            owner_id: None::<Uuid>,
        })
        .await?;

        update!(Partner::query().filter(Partner::workspace_id.eq(workspace) & Partner::owner_id.eq(user)) {
            owner_id: None::<Uuid>,
        })
        .await?;

        update!(Activity::query().filter(Activity::workspace_id.eq(workspace) & Activity::assignee_id.eq(user)) {
            assignee_id: None::<Uuid>,
        })
        .await?;

        TeamMember::query()
            .filter(TeamMember::workspace_id.eq(workspace) & TeamMember::user_id.eq(user))
            .delete()
            .await?;

        let now = laravel::now();
        update!(member {
            deleted_at: now.clone()
        })
        .await?;

        db::query!(
            "UPDATE users SET current_workspace_id = NULL, updated_at = {now}
                WHERE id = {user} AND current_workspace_id = {workspace}"
        )
        .statement()
        .await?;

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

pub const GRACE_DAYS: i64 = 30;

pub fn purge_on(workspace: &Workspace) -> Option<Timestamp> {
    workspace
        .deletion_requested_at
        .and_then(|requested| requested.checked_add((GRACE_DAYS * 24).hours()).ok())
}

pub async fn schedule_deletion(workspace_id: Uuid) -> laravel::Result<()> {
    let now = laravel::now();
    db::query!(
        "UPDATE workspaces SET deletion_requested_at = {now}, updated_at = {now}
         WHERE id = {workspace_id} AND deletion_requested_at IS NULL"
    )
    .statement()
    .await?;
    Ok(())
}

pub async fn keep(workspace_id: Uuid) -> laravel::Result<()> {
    let now = laravel::now();
    db::query!("UPDATE workspaces SET deletion_requested_at = NULL, updated_at = {now} WHERE id = {workspace_id}")
        .statement()
        .await?;
    Ok(())
}

pub async fn purge_due_workspaces() -> laravel::Result<()> {
    purge_workspaces().await.map(|_| ())
}

pub async fn purge_workspaces() -> laravel::Result<usize> {
    let cutoff = laravel::now().minus((GRACE_DAYS * 24).hours()).timestamp();
    let due: Vec<Uuid> = db::query!("SELECT id FROM workspaces WHERE deletion_requested_at <= {cutoff} ORDER BY id")
        .select_as::<(Uuid,)>()
        .await?
        .into_iter()
        .map(|(id,)| id)
        .collect();

    for workspace_id in &due {
        let marker = workspace_id.to_string();
        db::transaction(async |tx| {
            db::query!(tx, "SELECT set_config('app.purging_workspace', {marker}, true)")
                .statement()
                .await?;
            db::query!(
                tx,
                "DELETE FROM workspaces WHERE id = {workspace_id} AND deletion_requested_at IS NOT NULL"
            )
            .statement()
            .await?;
            Ok(())
        })
        .await?;
        laravel::storage::delete_directory(&format!("attachments/{workspace_id}")).await?;
        laravel::storage::delete_directory(&format!("brand/{workspace_id}")).await?;
    }

    Ok(due.len())
}

pub async fn sole_owner_of(user_id: Uuid) -> laravel::Result<Vec<String>> {
    let seats = tenancy::seats_for(user_id).await?;
    let mut names = Vec::new();
    for seat in seats {
        if seat.role != Role::Owner || seat.workspace.is_closing() {
            continue;
        }
        let other_owners = tenancy::run(seat.workspace_id, async || {
            Membership::query()
                .filter(
                    Membership::workspace_id.eq(seat.workspace_id)
                        & Membership::is_live()
                        & Membership::role.eq(Role::Owner)
                        & Membership::user_id.ne(user_id),
                )
                .count()
                .await
        })
        .await?;
        if other_owners == 0 {
            names.push(seat.workspace.name.clone());
        }
    }
    Ok(names)
}

pub async fn last_platform_owner(user: &User) -> laravel::Result<bool> {
    if !user.is_platform_owner() {
        return Ok(false);
    }
    let others = User::query()
        .filter(
            User::platform_role.eq(crate::models::PlatformRole::Owner)
                & User::retired_at.is_null()
                & User::id.ne(user.id),
        )
        .count()
        .await?;
    Ok(others == 0)
}

pub async fn retire_user(mut user: User) -> laravel::Result<()> {
    let seats = tenancy::seats_for(user.id).await?;
    for seat in seats {
        let successor = tenancy::run(seat.workspace_id, async || {
            let other = Membership::query()
                .filter(
                    Membership::workspace_id.eq(seat.workspace_id)
                        & Membership::is_live()
                        & Membership::user_id.ne(user.id),
                )
                .order_by(Membership::created_at)
                .first()
                .await?;
            Ok(other.map_or(user.id, |member| member.user_id))
        })
        .await?;
        remove_member(seat.workspace_id, seat, successor).await?;
    }

    let user_id = user.id;
    db::query!("DELETE FROM passkeys WHERE user_id = {user_id}")
        .statement()
        .await?;
    db::query!("DELETE FROM user_identities WHERE user_id = {user_id}")
        .statement()
        .await?;
    db::query!("DELETE FROM sessions WHERE user_id = {user_id}")
        .statement()
        .await?;
    db::query!("UPDATE users SET current_workspace_id = NULL WHERE id = {user_id}")
        .statement()
        .await?;

    let fresh = User::find_or_fail(user_id).await?;
    if let Some(avatar_path) = fresh.avatar_path {
        let _ = laravel::storage::delete(&avatar_path).await;
    }

    let retired_email = format!("retired-{user_id}@users.invalid");
    update!(user {
        name: "Deleted user",
        avatar_path: None::<String>,
        email: retired_email.as_str(),
        password: None::<laravel::hash::PasswordHash>,
        remember_token: None::<laravel::auth::RememberToken>,
        two_factor_secret: None::<String>,
        two_factor_recovery_codes: None::<Vec<String>>,
        two_factor_confirmed_at: None::<Timestamp>,
        two_factor_last_step: None::<i64>,
        phone: None::<String>,
        platform_role: None::<crate::models::PlatformRole>,
        retired_at: Some(laravel::now().timestamp()),
    })
    .await
}
