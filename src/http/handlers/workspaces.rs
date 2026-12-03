use laravel::auth::{Auth, Authenticated};
use laravel::inertia::{self, Page, props};
use laravel::model::update;
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::validation::invalid;
use serde::Serialize;

use crate::actions;
use crate::models::{Invitation, Membership, Role, User, Workspace};
use crate::notifications;
use crate::tenancy::{self, Tenant};

#[laravel::input]
#[validate(authenticated)]
pub struct NewWorkspace {
    #[validate(required, max_length(128))]
    name: String,
    #[transform(uppercase)]
    #[validate(required, regex(r"\A[A-Z]{3}\z"))]
    currency: String,
}

#[laravel::query]
pub struct HomeQuery {
    #[default]
    all: bool,
}

#[laravel::auth::page(home)]
pub async fn index(
    Authenticated(user): Authenticated<User>,
    Query(query): Query<HomeQuery>,
) -> laravel::Result<Response> {
    let memberships = tenancy::as_user(user.id, async || {
        Membership::query()
            .with(Membership::workspace)
            .filter(Membership::user_id.eq(user.id) & Membership::is_live())
            .get()
            .await
    })
    .await?;

    if memberships.len() == 1 && !query.all {
        return Ok(Redirect::to(format!("/w/{}", memberships[0].workspace.slug)).into_response());
    }

    let workspaces: Vec<_> = memberships
        .iter()
        .map(|membership| {
            serde_json::json!({
                "slug": membership.workspace.slug,
                "name": membership.workspace.name,
                "currency": membership.workspace.currency,
                "role": membership.role,
            })
        })
        .collect();

    Ok(inertia::render("workspaces/Index", props! { workspaces }).into_response())
}

pub async fn store(
    Authenticated(user): Authenticated<User>,
    Valid(form): Valid<NewWorkspace>,
) -> laravel::Result<Redirect> {
    let workspace = actions::workspaces::create(&user, &form.name, &form.currency).await?;

    notifications::settle(notifications::welcome(&user, &workspace).await);

    Ok(Redirect::to(format!("/w/{}", workspace.slug)))
}

pub mod settings {
    use super::*;

    #[laravel::input]
    #[validate(authenticated)]
    pub struct WorkspaceSettings {
        #[validate(required, max_length(128))]
        name: String,
        #[validate(required, timezone, max_length(64))]
        timezone: String,
        #[validate(
            max_length(64),
            regex(r"\A(-?[0-9]{5,20}|@[A-Za-z0-9_]{5,32})\z"),
            label = "Telegram chat"
        )]
        telegram_chat: Option<String>,
    }

    #[derive(Serialize)]
    struct Member {
        id: Uuid,
        user_id: Uuid,
        name: String,
        email: String,
        role: Role,
        joined_at: laravel::time::Timestamp,
    }

    pub async fn show(tenant: Tenant) -> laravel::Result<Page> {
        let (workspace, members, invitations) = tenant
            .scope(async || {
                let workspace = Workspace::find_or_fail(tenant.workspace_id).await?;

                let members = Membership::query()
                    .with(Membership::user)
                    .filter(Membership::workspace_id.eq(tenant.workspace_id) & Membership::is_live())
                    .order_by(Membership::created_at)
                    .order_by(Membership::id)
                    .get()
                    .await?;

                let invitations = Invitation::query()
                    .with(Invitation::inviter)
                    .filter(Invitation::workspace_id.eq(tenant.workspace_id) & Invitation::is_pending())
                    .order_by(Invitation::created_at.desc())
                    .order_by(Invitation::id.desc())
                    .get()
                    .await?;

                Ok((workspace, members, invitations))
            })
            .await?;

        let members: Vec<Member> = members
            .iter()
            .map(|membership| Member {
                id: membership.id,
                user_id: membership.user_id,
                name: membership.user.name.clone(),
                email: membership.user.email.clone(),
                role: membership.role,
                joined_at: membership.created_at,
            })
            .collect();

        Ok(inertia::render(
            "settings/Workspace",
            props! { workspace, members, invitations },
        ))
    }

    pub async fn update(tenant: Tenant, Valid(form): Valid<WorkspaceSettings>) -> laravel::Result<Redirect> {
        tenant.require_manager()?;

        let mut workspace = Workspace::find_or_fail(tenant.workspace_id).await?;

        update!(workspace {
            name: &form.name,
            timezone: &form.timezone,
            telegram_chat: form.telegram_chat.clone(),
        })
        .await?;

        inertia::flash("toast", "Workspace settings saved.")?;

        Ok(Redirect::back())
    }
}

pub mod telegram_test {
    use super::*;
    use crate::telegram::{self, TelegramMessage};

    pub async fn store(tenant: Tenant) -> laravel::Result<Redirect> {
        tenant.require_manager()?;

        let workspace = Workspace::find_or_fail(tenant.workspace_id).await?;

        let Some(chat) = workspace.telegram_chat.clone() else {
            invalid!(telegram_chat => "Save a Telegram chat first.");
        };

        let message = TelegramMessage::titled("🔔", "Noria CRM is connected")
            .headline(&workspace.name)
            .line("Deals won and lost, new deals, commission and new team members will be posted here.")
            .button("Open pipeline", &laravel::url::to(&tenant.path("/deals")));

        if let Err(error) = telegram::send_now(&chat, &message).await {
            invalid!(telegram_chat => error.to_string());
        }

        inertia::flash("toast", "Test message sent to Telegram.")?;

        Ok(Redirect::back())
    }
}

pub mod members {
    use super::*;

    #[derive(serde::Deserialize)]
    pub struct MemberParams {
        member: Uuid,
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct MemberRole {
        role: Role,
    }

    pub async fn update(
        tenant: Tenant,
        Params(params): Params<MemberParams>,
        Valid(form): Valid<MemberRole>,
    ) -> laravel::Result<Redirect> {
        tenant.require_manager()?;

        if !tenant.role.can_grant(form.role) {
            laravel::abort!(403);
        }

        tenant
            .scope(async || {
                let mut member = find(&tenant, params.member).await?;

                if !tenant.role.can_grant(member.role) {
                    laravel::abort!(403);
                }

                if member.role == Role::Owner && form.role != Role::Owner && owner_count(&tenant).await? == 1 {
                    invalid!(role => "A workspace needs at least one owner.");
                }

                update!(member { role: form.role }).await?;

                Ok(())
            })
            .await?;

        inertia::flash("toast", "Role updated.")?;

        Ok(Redirect::back())
    }

    pub async fn destroy(tenant: Tenant, Params(params): Params<MemberParams>) -> laravel::Result<Redirect> {
        let member = tenant.scope(async || find(&tenant, params.member).await).await?;
        let leaving = member.user_id == tenant.user_id;

        if !leaving && !(tenant.role.can_manage_workspace() && tenant.role.can_grant(member.role)) {
            laravel::abort!(403);
        }

        if member.role == Role::Owner && tenant.scope(async || owner_count(&tenant).await).await? == 1 {
            invalid!(member => "A workspace needs at least one owner. Make someone else an owner first.");
        }

        let successor = if leaving {
            tenant
                .scope(async || any_owner_except(&tenant, member.user_id).await)
                .await?
        } else {
            tenant.user_id
        };

        actions::workspaces::remove_member(tenant.workspace_id, member, successor).await?;

        if leaving {
            return Ok(Redirect::to("/workspaces?all=1"));
        }

        inertia::flash("toast", "Member removed. Their deals are now yours.")?;

        Ok(Redirect::back())
    }

    async fn find(tenant: &Tenant, id: Uuid) -> laravel::Result<Membership> {
        Membership::query()
            .filter(Membership::workspace_id.eq(tenant.workspace_id) & Membership::id.eq(id))
            .filter(Membership::is_live())
            .first_or_fail()
            .await
    }

    async fn owner_count(tenant: &Tenant) -> laravel::Result<u64> {
        Membership::query()
            .filter(Membership::workspace_id.eq(tenant.workspace_id) & Membership::role.eq(Role::Owner))
            .filter(Membership::is_live())
            .count()
            .await
    }

    async fn any_owner_except(tenant: &Tenant, user_id: Uuid) -> laravel::Result<Uuid> {
        Membership::query()
            .filter(Membership::workspace_id.eq(tenant.workspace_id) & Membership::role.eq(Role::Owner))
            .filter(Membership::user_id.ne(user_id) & Membership::is_live())
            .order_by(Membership::created_at)
            .order_by(Membership::id)
            .value(Membership::user_id)
            .await?
            .ok_or_else(|| laravel::abort(409))
    }
}

pub mod invitations {
    use laravel::model::create;

    use super::*;

    #[derive(serde::Deserialize)]
    pub struct InvitationParams {
        invitation: Uuid,
    }

    #[derive(serde::Deserialize)]
    pub struct TokenParams {
        token: String,
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct NewInvitation {
        #[transform(lowercase)]
        #[validate(required, email, max_length(256))]
        email: String,
        role: Role,
    }

    #[laravel::input]
    #[validate(anyone)]
    pub struct Acceptance {
        #[validate(max_length(128), required_without(signed_in))]
        name: Option<String>,
        #[serde(default)]
        signed_in: bool,
    }

    pub async fn store(tenant: Tenant, Valid(form): Valid<NewInvitation>) -> laravel::Result<Redirect> {
        tenant.require_manager()?;

        if !tenant.role.can_grant(form.role) {
            laravel::abort!(403);
        }

        let (invitation, token) = tenant
            .scope(async || {
                let seated = Membership::query()
                    .join("users", User::id.eq(Membership::user_id))
                    .filter(Membership::workspace_id.eq(tenant.workspace_id) & User::email.eq(&form.email))
                    .filter(Membership::is_live())
                    .exists()
                    .await?;

                if seated {
                    invalid!(email => "This person is already a member.");
                }

                actions::workspaces::invite(tenant.workspace_id, tenant.user_id, &form.email, form.role).await
            })
            .await?;

        let inviter = User::find_or_fail(tenant.user_id).await?;
        let workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
        notifications::settle(notifications::invitation(&invitation, &token, &inviter, &workspace).await);

        inertia::flash("invitation_url", laravel::url::to(&format!("/invitations/{token}")))?;
        inertia::flash("toast", format!("Invitation created for {}.", form.email))?;

        Ok(Redirect::back())
    }

    pub async fn destroy(tenant: Tenant, Params(params): Params<InvitationParams>) -> laravel::Result<Redirect> {
        tenant.require_manager()?;

        tenant
            .scope(async || {
                update!(Invitation::query()
                    .filter(Invitation::workspace_id.eq(tenant.workspace_id) & Invitation::id.eq(params.invitation))
                    .filter(Invitation::deleted_at.is_null())
                {
                    deleted_at: laravel::now()
                })
                .await
            })
            .await?;

        inertia::flash("toast", "Invitation revoked.")?;

        Ok(Redirect::back())
    }

    pub async fn show(
        auth: Auth<User>,
        session: Session,
        Params(params): Params<TokenParams>,
    ) -> laravel::Result<Page> {
        let invitation = actions::workspaces::find_invitation(&params.token)
            .await?
            .ok_or_else(|| laravel::abort(404))?;
        let user = auth.user().await?;

        if user.is_none() {
            // The framework's Redirect::intended reads this key after any sign-in.
            session.put(
                "url.intended",
                laravel::url::to(&format!("/invitations/{}", params.token)),
            );
        }

        Ok(inertia::render(
            "invitations/Accept",
            props! {
                token => params.token,
                workspace => invitation.workspace.name.clone(),
                email => invitation.email.clone(),
                role => invitation.role,
                signed_in_as => user.map(|user| user.email),
            },
        ))
    }

    pub async fn accept(
        auth: Auth<User>,
        Params(params): Params<TokenParams>,
        Valid(form): Valid<Acceptance>,
    ) -> laravel::Result<Redirect> {
        let invitation = actions::workspaces::find_invitation(&params.token)
            .await?
            .ok_or_else(|| laravel::abort(404))?;
        let slug = invitation.workspace.slug.clone();

        let user = match auth.user().await? {
            Some(user) if user.email == invitation.email => user,
            Some(_) => {
                invalid!(signed_in => "This invitation was sent to another address. Sign out and open the link again.")
            }
            None => {
                let existing = User::first_where(User::email.eq(&invitation.email)).await?;

                if existing.is_some() {
                    invalid!(signed_in => "You already have an account. Sign in, then open the link again.");
                }

                let user = create!(User {
                    name: form.name.clone().unwrap_or_else(|| invitation.email.clone()),
                    email: &invitation.email,
                    email_verified_at: laravel::now(),
                })
                .await?;

                auth.login(&user).await?;

                user
            }
        };

        let (workspace_id, role, inviter_id) = (invitation.workspace_id, invitation.role, invitation.inviter_id);

        actions::workspaces::accept(invitation, &user).await?;

        notifications::settle(notifications::member_joined(workspace_id, &user, role, inviter_id).await);

        Ok(Redirect::to(format!("/w/{slug}")))
    }
}
