use laravel::auth::Authenticated;
use laravel::http::{Next, middleware};
use laravel::inertia::{self, Page, props};
use laravel::model::update;
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::Timestamp;
use laravel::validation::invalid;
use serde::{Deserialize, Serialize};

use crate::actions::workspaces;
use crate::models::{Membership, PlatformRole, Role, User, Visibility, Workspace};
use crate::tenancy::{self, Tenant};

#[derive(Serialize)]
struct Person {
    id: Uuid,
    name: String,
    email: String,
}

#[derive(Serialize)]
struct Seat {
    membership_id: Uuid,
    person: Person,
    role: Role,
}

#[derive(Serialize)]
struct WorkspaceRow {
    id: Uuid,
    name: String,
    slug: String,
    currency: String,
    status: &'static str,
    suspended_at: Option<Timestamp>,
    purge_on: Option<Timestamp>,
    seats: Vec<Seat>,
    created_at: Timestamp,
}

#[derive(Serialize)]
struct PersonRow {
    id: Uuid,
    name: String,
    email: String,
    phone: Option<String>,
    verified: bool,
    two_factor: bool,
    platform_role: Option<PlatformRole>,
    workspaces: Vec<String>,
    created_at: Timestamp,
}

#[derive(Serialize)]
struct Totals {
    workspaces: usize,
    active: usize,
    suspended: usize,
    closing: usize,
    people: usize,
    seats: usize,
}

#[middleware]
pub async fn gate(Authenticated(user): Authenticated<User>, request: Request, next: Next) -> laravel::Result<Response> {
    if !user.is_platform_owner() {
        return Err(laravel::abort(404));
    }
    Ok(next.run(request).await)
}

pub async fn workspaces(Authenticated(actor): Authenticated<User>) -> laravel::Result<Page> {
    let (rows, people) = overview(actor.id).await?;
    let totals = totals(&rows, &people);
    Ok(inertia::render(
        "platform/Workspaces",
        props! { workspaces => rows, totals },
    ))
}

pub async fn people(Authenticated(actor): Authenticated<User>) -> laravel::Result<Page> {
    let (rows, people) = overview(actor.id).await?;
    let totals = totals(&rows, &people);
    Ok(inertia::render("platform/People", props! { people => people, totals }))
}

async fn overview(actor_id: Uuid) -> laravel::Result<(Vec<WorkspaceRow>, Vec<PersonRow>)> {
    let (workspaces, users, memberships) = tenancy::platform_scope(actor_id, async || {
        Ok((
            Workspace::query()
                .order_by(Workspace::created_at.desc())
                .order_by(Workspace::id)
                .get()
                .await?,
            User::query()
                .filter(User::retired_at.is_null())
                .order_by(User::name)
                .order_by(User::id)
                .get()
                .await?,
            Membership::query()
                .filter(Membership::is_live())
                .order_by(Membership::created_at)
                .order_by(Membership::id)
                .get()
                .await?,
        ))
    })
    .await?;

    let by_user: std::collections::HashMap<Uuid, User> = users.into_iter().map(|user| (user.id, user)).collect();
    let workspace_names: std::collections::HashMap<Uuid, String> = workspaces
        .iter()
        .map(|workspace| (workspace.id, workspace.name.clone()))
        .collect();

    let mut seats_by_workspace: std::collections::HashMap<Uuid, Vec<Seat>> = Default::default();
    let mut names_by_user: std::collections::HashMap<Uuid, Vec<String>> = Default::default();
    for membership in memberships {
        let Some(user) = by_user.get(&membership.user_id) else {
            continue;
        };
        seats_by_workspace
            .entry(membership.workspace_id)
            .or_default()
            .push(Seat {
                membership_id: membership.id,
                person: Person {
                    id: user.id,
                    name: user.name.clone(),
                    email: user.email.clone(),
                },
                role: membership.role,
            });
        if let Some(name) = workspace_names.get(&membership.workspace_id) {
            names_by_user.entry(user.id).or_default().push(name.clone());
        }
    }

    let mut rows = Vec::with_capacity(workspaces.len());
    for workspace in &workspaces {
        let mut seats = seats_by_workspace.remove(&workspace.id).unwrap_or_default();
        seats.sort_by_key(|seat| role_rank(seat.role));
        rows.push(WorkspaceRow {
            id: workspace.id,
            name: workspace.name.clone(),
            slug: workspace.slug.clone(),
            currency: workspace.currency.clone(),
            status: if workspace.is_closing() {
                "closing"
            } else if workspace.is_suspended() {
                "suspended"
            } else {
                "active"
            },
            suspended_at: workspace.suspended_at,
            purge_on: workspaces::purge_on(workspace),
            seats,
            created_at: workspace.created_at,
        });
    }

    let mut people = Vec::with_capacity(by_user.len());
    for user in by_user.into_values() {
        let mut held = names_by_user.remove(&user.id).unwrap_or_default();
        held.sort_by_key(|name| name.to_lowercase());
        let two_factor = user.has_two_factor();
        people.push(PersonRow {
            id: user.id,
            name: user.name,
            email: user.email,
            phone: user.phone,
            verified: user.email_verified_at.is_some(),
            two_factor,
            platform_role: user.platform_role,
            workspaces: held,
            created_at: user.created_at,
        });
    }
    people.sort_by(|a, b| a.name.to_lowercase().cmp(&b.name.to_lowercase()).then(a.id.cmp(&b.id)));
    Ok((rows, people))
}

fn role_rank(role: Role) -> usize {
    match role {
        Role::Owner => 0,
        Role::Admin => 1,
        Role::Member => 2,
    }
}

fn totals(rows: &[WorkspaceRow], people: &[PersonRow]) -> Totals {
    Totals {
        workspaces: rows.len(),
        active: rows.iter().filter(|row| row.status == "active").count(),
        suspended: rows.iter().filter(|row| row.status == "suspended").count(),
        closing: rows.iter().filter(|row| row.status == "closing").count(),
        people: people.len(),
        seats: rows.iter().map(|row| row.seats.len()).sum(),
    }
}

#[derive(Deserialize)]
pub struct WorkspaceParams {
    workspace: Uuid,
}

#[laravel::input]
#[validate(anyone)]
pub struct OwnerForm {
    membership_id: Uuid,
}

#[laravel::input]
#[validate(anyone)]
pub struct Deletion {
    #[validate(required, max_length(128))]
    confirm: String,
}

#[laravel::input]
#[validate(anyone)]
pub struct RoleForm {
    role: Option<PlatformRole>,
}

pub async fn suspend(
    Authenticated(actor): Authenticated<User>,
    Params(params): Params<WorkspaceParams>,
) -> laravel::Result<Redirect> {
    tenancy::platform_scope(actor.id, async || {
        let mut workspace = Workspace::find_or_fail(params.workspace).await?;
        update!(workspace {
            suspended_at: laravel::now()
        })
        .await
    })
    .await?;
    inertia::flash(
        "toast",
        "Workspace suspended. Its members are locked out until it is restored.",
    )?;
    Ok(Redirect::back())
}

pub async fn restore(
    Authenticated(actor): Authenticated<User>,
    Params(params): Params<WorkspaceParams>,
) -> laravel::Result<Redirect> {
    tenancy::platform_scope(actor.id, async || {
        let mut workspace = Workspace::find_or_fail(params.workspace).await?;
        update!(workspace {
            suspended_at: None::<Timestamp>
        })
        .await
    })
    .await?;
    inertia::flash("toast", "Workspace restored.")?;
    Ok(Redirect::back())
}

pub async fn schedule_deletion(
    Authenticated(actor): Authenticated<User>,
    Params(params): Params<WorkspaceParams>,
    Valid(form): Valid<Deletion>,
) -> laravel::Result<Redirect> {
    let (workspace, purge_on) = tenancy::platform_scope(actor.id, async || {
        let workspace = Workspace::find_or_fail(params.workspace).await?;
        if form.confirm.trim() != workspace.name {
            invalid!(confirm => "Type the workspace name exactly as it appears.");
        }
        workspaces::schedule_deletion(workspace.id).await?;
        let workspace = Workspace::find_or_fail(workspace.id).await?;
        let purge_on = workspaces::purge_on(&workspace).ok_or_else(|| laravel::abort(500))?;
        Ok((workspace, purge_on))
    })
    .await?;
    crate::notifications::settle(crate::notifications::workspace_closing(&workspace, &actor, purge_on).await);
    inertia::flash(
        "toast",
        format!(
            "{} will be deleted in {} days. Its owners can keep it until then.",
            workspace.name,
            workspaces::GRACE_DAYS
        ),
    )?;
    Ok(Redirect::back())
}

pub async fn keep_deletion(
    Authenticated(actor): Authenticated<User>,
    Params(params): Params<WorkspaceParams>,
) -> laravel::Result<Redirect> {
    tenancy::platform_scope(actor.id, async || {
        Workspace::find_or_fail(params.workspace).await?;
        workspaces::keep(params.workspace).await
    })
    .await?;
    inertia::flash("toast", "Workspace deletion cancelled.")?;
    Ok(Redirect::back())
}

pub async fn make_owner(
    Authenticated(actor): Authenticated<User>,
    Params(params): Params<WorkspaceParams>,
    Valid(form): Valid<OwnerForm>,
) -> laravel::Result<Redirect> {
    let (workspace, membership) = tenancy::platform_scope(actor.id, async || {
        let workspace = Workspace::find_or_fail(params.workspace).await?;
        let membership = Membership::query()
            .filter(Membership::workspace_id.eq(params.workspace) & Membership::id.eq(form.membership_id))
            .filter(Membership::is_live())
            .first_or_fail()
            .await?;
        Ok((workspace, membership))
    })
    .await?;
    let tenant = Tenant {
        workspace_id: workspace.id,
        slug: workspace.slug,
        name: workspace.name,
        currency: workspace.currency,
        timezone: workspace.timezone,
        user_id: actor.id,
        role: Role::Admin,
        visibility: Visibility::Everyone,
        partners: workspace.partners_enabled,
    };
    tenant
        .scope(async || {
            let mut membership = Membership::find_or_fail(membership.id).await?;
            update!(membership { role: Role::Owner }).await
        })
        .await?;
    inertia::flash("toast", "Member is now a workspace owner.")?;
    Ok(Redirect::back())
}

#[derive(Deserialize)]
pub struct UserParams {
    user: Uuid,
}

pub async fn update_role(
    Authenticated(actor): Authenticated<User>,
    Params(params): Params<UserParams>,
    Valid(form): Valid<RoleForm>,
) -> laravel::Result<Redirect> {
    tenancy::platform_scope(actor.id, async || {
        let mut user = User::query()
            .filter(User::id.eq(params.user) & User::retired_at.is_null())
            .first_or_fail()
            .await?;
        if form.role.is_some() && user.email_verified_at.is_none() {
            invalid!(role => "A platform owner must have a verified email address.");
        }
        if user.platform_role.is_some() && form.role.is_none() {
            let count = User::query()
                .filter(User::platform_role.eq(PlatformRole::Owner) & User::retired_at.is_null())
                .count()
                .await?;
            if count <= 1 {
                invalid!(role => "The platform needs at least one owner. Make someone else an owner first.");
            }
        }
        update!(user {
            platform_role: form.role
        })
        .await
    })
    .await?;
    inertia::flash("toast", "Platform role updated.")?;
    Ok(Redirect::back())
}
