use laravel::auth::{Auth, Authenticated};
use laravel::inertia::{self, Page, props};
use laravel::model::update;
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::validation::invalid;
use serde::{Deserialize, Serialize};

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
    #[validate(required, one_of("EUR", "KES", "USD"))]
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
    let memberships = tenancy::seats_for(user.id).await?;
    let available: Vec<_> = memberships
        .iter()
        .filter(|seat| seat.workspace.is_available())
        .collect();
    if !query.all {
        let chosen = available
            .iter()
            .find(|seat| Some(seat.workspace_id) == user.current_workspace_id)
            .copied()
            .or(match available.as_slice() {
                [only] => Some(*only),
                _ => None,
            });
        if let Some(seat) = chosen {
            tenancy::switch_to(user.id, seat.workspace_id).await?;
            return Ok(Redirect::to("/").into_response());
        }
    }

    let workspaces: Vec<_> = memberships
        .iter()
        .filter(|seat| !seat.workspace.is_closing() || seat.role == Role::Owner)
        .map(|membership| {
            serde_json::json!({
                "id": membership.workspace_id,
                "slug": membership.workspace.slug,
                "name": membership.workspace.name,
                "currency": membership.workspace.currency,
                "role": membership.role,
                "purge_on": actions::workspaces::purge_on(&membership.workspace),
                "suspended": membership.workspace.is_suspended(),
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

    tenancy::switch_to(user.id, workspace.id).await?;
    notifications::settle(notifications::welcome(&user, &workspace).await);

    Ok(Redirect::to("/"))
}

#[derive(Deserialize)]
pub struct WorkspaceSelection {
    workspace: Uuid,
}

pub async fn switch(
    Authenticated(user): Authenticated<User>,
    Params(selection): Params<WorkspaceSelection>,
) -> laravel::Result<Response> {
    tenancy::switch_to(user.id, selection.workspace).await?;
    Ok(inertia::location("/")?.into_response())
}

pub async fn keep(
    Authenticated(user): Authenticated<User>,
    Params(selection): Params<WorkspaceSelection>,
) -> laravel::Result<Redirect> {
    let workspace_id = selection.workspace;
    let owner = tenancy::run(workspace_id, async || {
        Membership::query()
            .filter(Membership::workspace_id.eq(workspace_id) & Membership::user_id.eq(user.id))
            .filter(Membership::role.eq(Role::Owner) & Membership::is_live())
            .exists()
            .await
    })
    .await?;
    if !owner {
        laravel::abort!(404);
    }

    actions::workspaces::keep(workspace_id).await?;
    tenancy::switch_to(user.id, workspace_id).await?;

    inertia::flash("toast", "The workspace stays. Nothing was deleted.")?;

    Ok(Redirect::to("/"))
}

#[laravel::query]
pub struct WorkspaceDestination {
    to: Option<String>,
}

pub async fn open(
    Authenticated(user): Authenticated<User>,
    Params(selection): Params<WorkspaceSelection>,
    Query(destination): Query<WorkspaceDestination>,
) -> laravel::Result<Redirect> {
    tenancy::switch_to(user.id, selection.workspace).await?;
    let target = destination.to.as_deref().filter(|path| {
        path.starts_with('/')
            && !path.starts_with("//")
            && !path.contains('\\')
            && path.parse::<laravel::axum::http::Uri>().is_ok()
    });
    Ok(Redirect::to(target.unwrap_or("/")))
}

pub mod settings {
    use laravel::numeric::Decimal;
    use laravel::validation::Sometimes;

    use super::*;
    use crate::models::{AlertTopic, DataRequest};
    use crate::{ai, money, telegram};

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
        #[validate(max_length(512), label = "Deals topic")]
        telegram_deals_topic: Sometimes<Option<String>>,
        #[validate(max_length(512), label = "Partners topic")]
        telegram_partners_topic: Sometimes<Option<String>>,
        #[validate(max_length(512), label = "Commissions topic")]
        telegram_commissions_topic: Sometimes<Option<String>>,
        #[validate(max_length(512), label = "Team topic")]
        telegram_team_topic: Sometimes<Option<String>>,
        #[validate(max_length(512), label = "Automations topic")]
        telegram_automations_topic: Sometimes<Option<String>>,
        #[validate(between(0, 100))]
        tax_percent: Sometimes<Option<Decimal>>,
        #[validate(max_length(20000))]
        quote_terms: Sometimes<Option<String>>,
        #[validate(between(0, 100), label = "Approval above")]
        quote_approval_percent: Sometimes<Option<Decimal>>,
    }

    impl WorkspaceSettings {
        fn topic(&self, topic: AlertTopic) -> &Sometimes<Option<String>> {
            match topic {
                AlertTopic::Deals => &self.telegram_deals_topic,
                AlertTopic::Partners => &self.telegram_partners_topic,
                AlertTopic::Commissions => &self.telegram_commissions_topic,
                AlertTopic::Team => &self.telegram_team_topic,
                AlertTopic::Automations => &self.telegram_automations_topic,
            }
        }
    }

    #[derive(Serialize)]
    struct Member {
        id: Uuid,
        user_id: Uuid,
        name: String,
        email: String,
        phone: Option<String>,
        avatar: Option<String>,
        role: Role,
        joined_at: laravel::time::Timestamp,
    }

    pub async fn show(tenant: Tenant) -> laravel::Result<Page> {
        let (workspace, members, invitations, rates, requests) = tenant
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

                let rates = crate::http::handlers::exchange_rates::list(&tenant).await?;
                let requests = DataRequest::query()
                    .with(DataRequest::handler)
                    .filter(DataRequest::workspace_id.eq(tenant.workspace_id))
                    .order_by(DataRequest::completed_at.desc())
                    .limit(50)
                    .get()
                    .await?;
                Ok((workspace, members, invitations, rates, requests))
            })
            .await?;

        let members: Vec<Member> = members
            .into_iter()
            .map(|membership| Member {
                id: membership.id,
                user_id: membership.user_id,
                name: membership.user.name.clone(),
                email: membership.user.email.clone(),
                phone: membership.user.phone.clone(),
                avatar: membership.user.avatar_path.clone(),
                role: membership.role,
                joined_at: membership.created_at,
            })
            .collect();
        let usage = ai::month_usage(&tenant).await?;
        let reach = laravel::config().section::<crate::config::services::Reach>().clone();
        let privacy = serde_json::json!({
            "message_retention_days": workspace.message_retention_days,
            "outreach_needs_consent": workspace.outreach_needs_consent,
            "requests": requests,
        });
        let ai = serde_json::json!({
            "configured": ai::connected(&workspace),
            "provider": workspace.ai_provider,
            "providers": ai::providers(&workspace),
            "enabled": workspace.ai_enabled,
            "model": workspace.ai_model,
            "quick_model": workspace.ai_quick_model,
            "applies_changes": workspace.ai_applies_changes,
            "sends_messages": workspace.ai_sends_messages,
            "budget_minor": workspace.ai_budget_minor,
            "models": ai::catalog_for(&workspace, workspace.ai_provider).await,
            "usage": usage,
        });
        let messaging = serde_json::json!({
            "reach_hook": laravel::url::to(&format!("/hooks/reach/{}", workspace.id)),
            "has_reach_secret": workspace.reach_signing_secret.is_some(),
            "whatsapp_ready": reach.alert_template.as_deref().is_some_and(|template| !template.is_empty()),
        });
        let brand = workspace.brand();
        let currencies = money::codes();

        Ok(inertia::render(
            "settings/Workspace",
            props! { rates, currencies, privacy, ai, messaging, workspace, brand, members, invitations },
        ))
    }

    pub async fn update(tenant: Tenant, Valid(form): Valid<WorkspaceSettings>) -> laravel::Result<Redirect> {
        tenant.require_manager()?;

        tenant
            .scope(async || {
                let mut workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
                let chat = form.telegram_chat.as_deref().map(str::trim).unwrap_or_default();
                let mut topics = std::collections::HashMap::new();
                for topic in AlertTopic::ALL {
                    if !telegram::is_group(chat) {
                        topics.insert(topic, None);
                    } else if let Some(raw) = form.topic(topic).present() {
                        match telegram::topic_from(raw.as_deref().unwrap_or_default(), chat) {
                            Ok(thread) => topics.insert(topic, thread),
                            Err(message) => invalid!(topic.column() => message),
                        };
                    }
                }
                let topic = |topic: AlertTopic, current: Option<i32>| topics.get(&topic).copied().unwrap_or(current);
                let mut tax_bps = workspace.tax_bps;
                if let Some(Some(percent)) = form.tax_percent.present() {
                    let Some(bps) = money::bps_from_percent(percent) else {
                        invalid!(tax_percent => "Enter a tax rate between 0 and 100.");
                    };
                    tax_bps = bps;
                }
                let mut quote_approval_bps = workspace.quote_approval_bps;
                if let Some(percent) = form.quote_approval_percent.present() {
                    quote_approval_bps = match percent {
                        None => None,
                        Some(percent) => match money::bps_from_percent(percent) {
                            Some(bps) => Some(bps),
                            None => invalid!(quote_approval_percent => "Enter a discount between 0 and 100."),
                        },
                    };
                }
                let quote_terms = match form.quote_terms.present() {
                    Some(terms) => terms.clone(),
                    None => workspace.quote_terms.clone(),
                };

                update!(workspace {
                    name: &form.name,
                    timezone: &form.timezone,
                    telegram_chat: form.telegram_chat.clone(),
                    telegram_deals_topic: topic(AlertTopic::Deals, workspace.telegram_deals_topic),
                    telegram_partners_topic: topic(AlertTopic::Partners, workspace.telegram_partners_topic),
                    telegram_commissions_topic: topic(AlertTopic::Commissions, workspace.telegram_commissions_topic),
                    telegram_team_topic: topic(AlertTopic::Team, workspace.telegram_team_topic),
                    telegram_automations_topic: topic(AlertTopic::Automations, workspace.telegram_automations_topic),
                    tax_bps: tax_bps,
                    quote_terms: quote_terms,
                    quote_approval_bps: quote_approval_bps,
                })
                .await
            })
            .await?;

        inertia::flash("toast", "Workspace settings saved.")?;

        Ok(Redirect::back())
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct Features {
        partners: Option<bool>,
    }

    pub async fn update_features(tenant: Tenant, Valid(form): Valid<Features>) -> laravel::Result<Redirect> {
        tenant.require_manager()?;
        let Some(partners) = form.partners else {
            return Ok(Redirect::back());
        };

        tenant
            .scope(async || {
                let mut workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
                update!(workspace {
                    partners_enabled: partners
                })
                .await
            })
            .await?;

        inertia::flash(
            "toast",
            if partners {
                "Partners and commission are on."
            } else {
                "Partners and commission are off. Nothing was deleted."
            },
        )?;

        Ok(Redirect::back())
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct BrandForm {
        #[validate(regex(r"\A#[0-9a-fA-F]{6}\z"), label = "Brand color")]
        brand_color: Option<String>,
        #[validate(extensions("png", "jpg", "jpeg", "webp"), max_kilobytes(1024), label = "Logo")]
        logo: Option<laravel::http::UploadedFile>,
        #[serde(default)]
        remove_logo: bool,
    }

    pub async fn update_brand(tenant: Tenant, Valid(form): Valid<BrandForm>) -> laravel::Result<Redirect> {
        tenant.require_manager()?;

        tenant
            .scope(async || {
                let mut workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
                let mut logo_path = workspace.logo_path.clone();
                if (form.logo.is_some() || form.remove_logo)
                    && let Some(old) = logo_path.take()
                {
                    let _ = laravel::storage::delete(&old).await;
                }
                if let Some(logo) = &form.logo {
                    logo_path = Some(logo.store(format!("brand/{}", tenant.workspace_id)).await?);
                }
                update!(workspace {
                    brand_color: form.brand_color.as_deref().map(str::to_lowercase),
                    logo_path: logo_path,
                })
                .await
            })
            .await?;

        inertia::flash("toast", "Brand saved. Your forms, quotes and portal use it now.")?;

        Ok(Redirect::back())
    }

    #[derive(Deserialize)]
    pub struct LogoParams {
        workspace: Uuid,
    }

    pub async fn logo(Params(params): Params<LogoParams>) -> laravel::Result<Response> {
        let workspace = Workspace::find(params.workspace).await?;
        let Some(path) = workspace.and_then(|workspace| workspace.logo_path) else {
            laravel::abort!(404);
        };
        Ok(laravel::storage::response(&path)?
            .into_response()
            .with_header("cache-control", "public, max-age=31536000, immutable"))
    }

    #[laravel::input]
    #[validate(authenticated)]
    pub struct Deletion {
        #[validate(required, max_length(128), label = "workspace name")]
        confirm: String,
    }

    pub async fn destroy(
        tenant: Tenant,
        Authenticated(user): Authenticated<User>,
        Valid(form): Valid<Deletion>,
    ) -> laravel::Result<Redirect> {
        if tenant.role != Role::Owner {
            laravel::abort!(403);
        }
        if form.confirm.trim() != tenant.name {
            invalid!(confirm => "Type the workspace name exactly as it appears.");
        }

        actions::workspaces::schedule_deletion(tenant.workspace_id).await?;
        let workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
        if let Some(purge_on) = actions::workspaces::purge_on(&workspace) {
            notifications::settle(notifications::workspace_closing(&workspace, &user, purge_on).await);
        }

        inertia::flash(
            "toast",
            format!(
                "{} will be deleted in {} days. Any owner can keep it until then.",
                tenant.name,
                actions::workspaces::GRACE_DAYS
            ),
        )?;

        Ok(Redirect::to("/workspaces?all=1"))
    }
}

pub mod telegram_test {
    use super::*;

    pub async fn store(tenant: Tenant) -> laravel::Result<Redirect> {
        tenant.require_manager()?;

        let workspace = Workspace::find_or_fail(tenant.workspace_id).await?;
        let open = laravel::url::to(&crate::tenancy::link(tenant.workspace_id, "/deals"));

        if let Err((field, message)) = notifications::telegram_check(&workspace, "Open pipeline", &open).await {
            invalid!(field.as_str() => message);
        }

        inertia::flash("toast", "Test messages sent to Telegram.")?;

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
        tenant
            .scope(async || {
                let actor = tenant.lock_actor().await?;
                let mut member = find(&tenant, params.member).await?;

                if !actor.role.can_manage_workspace()
                    || !actor.role.can_grant(form.role)
                    || !actor.role.can_grant(member.role)
                {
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
        let leaving = tenant
            .scope(async || {
                let actor = tenant.lock_actor().await?;
                let member = find(&tenant, params.member).await?;
                let leaving = member.user_id == actor.user_id;

                if !leaving && !(actor.role.can_manage_workspace() && actor.role.can_grant(member.role)) {
                    laravel::abort!(403);
                }

                if member.role == Role::Owner && owner_count(&tenant).await? == 1 {
                    invalid!(member => "A workspace needs at least one owner. Make someone else an owner first.");
                }

                let successor = if leaving {
                    any_owner_except(&tenant, member.user_id).await?
                } else {
                    actor.user_id
                };
                actions::workspaces::remove_member(tenant.workspace_id, member, successor).await?;
                Ok(leaving)
            })
            .await?;

        if leaving {
            return Ok(Redirect::to("/workspaces?all=1"));
        }

        inertia::flash("toast", "Member removed. Their deals are now yours.")?;

        Ok(Redirect::back())
    }

    pub async fn hand_over(tenant: Tenant, Params(params): Params<MemberParams>) -> laravel::Result<Redirect> {
        tenant
            .scope(async || {
                let mut owner = tenant.lock_actor().await?;
                if owner.role != Role::Owner {
                    laravel::abort!(403);
                }

                let mut successor = find(&tenant, params.member).await?;
                if successor.user_id == owner.user_id {
                    invalid!(member => "Pick someone else to hand the workspace to.");
                }

                update!(successor { role: Role::Owner }).await?;
                update!(owner { role: Role::Admin }).await?;
                Ok(())
            })
            .await?;

        inertia::flash("toast", "Ownership handed over. You are an admin now.")?;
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
        #[serde(rename = "invitation")]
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
        tenancy::switch_to(user.id, workspace_id).await?;

        notifications::settle(notifications::member_joined(workspace_id, &user, role, inviter_id).await);

        Ok(Redirect::to("/"))
    }
}
