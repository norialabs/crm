use laravel::mail;
use laravel::notification;
use laravel::str::Uuid;
use laravel::time::Timestamp;

use crate::mail::{
    CommissionApprovalEmail, CommissionPaidEmail, DealAssignedEmail, DealWonEmail, InvitationEmail, MemberJoinedEmail,
    PasswordChangedEmail, ResetPasswordEmail, SignInCodeEmail, TaskDigestEmail, TaskLine, WelcomeEmail,
};
use crate::models::{
    Activity, Commission, Contact, Deal, Invitation, Membership, Organization, Partner, PipelineStage, Role, User,
    Workspace,
};
use crate::money;
use crate::telegram::{Telegram, TelegramMessage};
use crate::tenancy;

pub struct WorkspaceAlert {
    pub message: TelegramMessage,
}

#[notification]
impl WorkspaceAlert {
    #[via(Telegram)]
    fn telegram(&self, _workspace: &Workspace) -> TelegramMessage {
        self.message.clone()
    }
}

pub fn settle(result: laravel::Result<()>) {
    if let Err(error) = result {
        laravel::report(error);
    }
}

pub async fn alert(workspace: &Workspace, message: TelegramMessage) -> laravel::Result<()> {
    if workspace
        .telegram_chat
        .as_deref()
        .is_none_or(|chat| chat.trim().is_empty())
    {
        return Ok(());
    }

    notification::to(workspace).queue(WorkspaceAlert { message }).await
}

pub async fn welcome(user: &User, workspace: &Workspace) -> laravel::Result<()> {
    mail::to(user)
        .queue(WelcomeEmail {
            name: first_name(&user.name),
            email: user.email.clone(),
            workspace: workspace.name.clone(),
            url: link(workspace, ""),
        })
        .await
}

pub async fn invitation(
    invitation: &Invitation,
    token: &str,
    inviter: &User,
    workspace: &Workspace,
) -> laravel::Result<()> {
    let role = role_name(invitation.role);

    mail::mailer("secure")
        .to(invitation.email.as_str())
        .queue(InvitationEmail {
            inviter: inviter.name.clone(),
            workspace: workspace.name.clone(),
            article: if role.starts_with(['a', 'e', 'i', 'o', 'u']) {
                "an"
            } else {
                "a"
            }
            .to_owned(),
            role: role.to_owned(),
            email: invitation.email.clone(),
            expires: date(invitation.expires_at, &workspace.timezone),
            url: laravel::url::to(&format!("/invitations/{token}")),
        })
        .await
}

pub async fn sign_in_code(email: &str, code: &str, minutes: i64, url: String) -> laravel::Result<()> {
    mail::mailer("signin")
        .to(email)
        .queue(SignInCodeEmail {
            code: code.to_owned(),
            email: email.to_owned(),
            minutes,
            url,
        })
        .await
}

pub async fn reset_link(user: &User, url: String) -> laravel::Result<()> {
    mail::mailer("secure")
        .to(user)
        .queue(ResetPasswordEmail {
            name: first_name(&user.name),
            email: user.email.clone(),
            minutes: 60,
            url,
        })
        .await
}

pub async fn password_changed(user: &User, change: &str) -> laravel::Result<()> {
    mail::to(user)
        .queue(PasswordChangedEmail {
            name: first_name(&user.name),
            change: change.to_owned(),
            email: user.email.clone(),
            changed_at: format!("{} UTC", laravel::now().timestamp().strftime("%-d %b %Y, %H:%M")),
            reset_url: laravel::url::to("/forgot-password"),
        })
        .await
}

pub async fn member_joined(workspace_id: Uuid, member: &User, role: Role, inviter_id: Uuid) -> laravel::Result<()> {
    let workspace = Workspace::find_or_fail(workspace_id).await?;
    let inviter = User::find(inviter_id).await?;

    if let Some(inviter) = inviter.filter(|inviter| inviter.id != member.id) {
        mail::to(&inviter)
            .queue(MemberJoinedEmail {
                name: first_name(&inviter.name),
                member: member.name.clone(),
                member_email: member.email.clone(),
                role: role_name(role).to_owned(),
                workspace: workspace.name.clone(),
                url: link(&workspace, "/settings"),
            })
            .await?;
    }

    alert(
        &workspace,
        TelegramMessage::titled("👋", "New team member")
            .headline(&member.name)
            .field("Role", role_name(role))
            .field("Email", &member.email)
            .button("View team", &link(&workspace, "/settings")),
    )
    .await
}

pub async fn deal_created(workspace_id: Uuid, deal_id: Uuid, actor_id: Uuid) -> laravel::Result<()> {
    let workspace = Workspace::find_or_fail(workspace_id).await?;
    let context = deal_context(&workspace, deal_id).await?;
    let actor = User::find_or_fail(actor_id).await?;

    if context.deal.owner_id != actor_id {
        assigned(&workspace, &context, &actor).await?;
    }

    let mut message = TelegramMessage::titled("📥", "New deal")
        .headline(&context.deal.title)
        .line(context.organization.as_deref().unwrap_or("No organization yet"))
        .gap()
        .figure(
            "Value",
            &money::display(context.deal.value_minor, &context.deal.currency),
        )
        .field("Stage", &context.stage)
        .field("Owner", &context.owner.name);

    if let Some(partner) = &context.partner {
        message = message.field("Sourced by", &partner.name);
    }

    alert(&workspace, message.button("Open deal", &context.url)).await
}

pub async fn deal_reassigned(workspace_id: Uuid, deal_id: Uuid, actor_id: Uuid) -> laravel::Result<()> {
    let workspace = Workspace::find_or_fail(workspace_id).await?;
    let context = deal_context(&workspace, deal_id).await?;

    if context.deal.owner_id == actor_id {
        return Ok(());
    }

    let actor = User::find_or_fail(actor_id).await?;

    assigned(&workspace, &context, &actor).await
}

pub async fn deal_won(workspace_id: Uuid, deal_id: Uuid, actor_id: Uuid) -> laravel::Result<()> {
    let workspace = Workspace::find_or_fail(workspace_id).await?;
    let context = deal_context(&workspace, deal_id).await?;

    let commission = tenancy::run(workspace_id, async || {
        Commission::query()
            .filter(Commission::workspace_id.eq(workspace_id) & Commission::deal_id.eq(deal_id))
            .filter(Commission::is_live())
            .order_by(Commission::created_at.desc())
            .order_by(Commission::id.desc())
            .first()
            .await
    })
    .await?;

    let value = money::display(context.deal.value_minor, &context.deal.currency);
    let commission_text = commission.as_ref().map(|commission| {
        format!(
            "{} at {}",
            money::display(commission.amount_minor, &commission.currency),
            money::display_bps(commission.rate_bps)
        )
    });
    let closed_on = date(
        context.deal.closed_at.unwrap_or_else(|| laravel::now().timestamp()),
        &workspace.timezone,
    );

    let mut recipients = managers(workspace_id).await?;
    if !recipients.iter().any(|user| user.id == context.owner.id) {
        recipients.push(context.owner.clone());
    }

    for recipient in recipients.iter().filter(|user| user.id != actor_id) {
        mail::to(recipient)
            .queue(DealWonEmail {
                name: first_name(&recipient.name),
                owner: context.owner.name.clone(),
                deal: context.deal.title.clone(),
                organization: context.organization.clone(),
                value: value.clone(),
                closed_on: closed_on.clone(),
                partner: context.partner.as_ref().map(|partner| partner.name.clone()),
                commission: commission_text.clone(),
                workspace: workspace.name.clone(),
                url: context.url.clone(),
            })
            .await?;
    }

    let mut message = TelegramMessage::titled("🏆", "Deal won")
        .headline(&context.deal.title)
        .line(context.organization.as_deref().unwrap_or("No organization"))
        .gap()
        .figure("Value", &value)
        .field("Owner", &context.owner.name);

    if let (Some(partner), Some(commission)) = (&context.partner, &commission_text) {
        message = message.field("Partner", &format!("{} (commission {commission})", partner.name));
    }

    alert(&workspace, message.button("Open deal", &context.url)).await?;

    if let Some(commission) = commission {
        commission_accrued(&workspace, &context, &commission).await?;
    }

    Ok(())
}

pub async fn deal_lost(workspace_id: Uuid, deal_id: Uuid) -> laravel::Result<()> {
    let workspace = Workspace::find_or_fail(workspace_id).await?;
    let context = deal_context(&workspace, deal_id).await?;

    let mut message = TelegramMessage::titled("🔻", "Deal lost")
        .headline(&context.deal.title)
        .line(context.organization.as_deref().unwrap_or("No organization"))
        .gap()
        .figure(
            "Value",
            &money::display(context.deal.value_minor, &context.deal.currency),
        )
        .field("Owner", &context.owner.name);

    if let Some(reason) = &context.deal.lost_reason {
        message = message.field("Reason", reason);
    }

    alert(&workspace, message.button("Open deal", &context.url)).await
}

pub async fn commission_paid(workspace_id: Uuid, commission_id: Uuid) -> laravel::Result<()> {
    let workspace = Workspace::find_or_fail(workspace_id).await?;

    let commission = tenancy::run(workspace_id, async || {
        Commission::query()
            .with((Commission::partner, Commission::deal))
            .filter(Commission::workspace_id.eq(workspace_id) & Commission::id.eq(commission_id))
            .first_or_fail()
            .await
    })
    .await?;

    let context = deal_context(&workspace, commission.deal_id).await?;
    let amount = money::display(commission.amount_minor, &commission.currency);
    let paid_on = date(
        commission.paid_at.unwrap_or_else(|| laravel::now().timestamp()),
        &workspace.timezone,
    );

    if let Some(email) = commission.partner.email.as_deref() {
        mail::to((email, commission.partner.name.as_str()))
            .queue(CommissionPaidEmail {
                partner: commission.partner.name.clone(),
                workspace: workspace.name.clone(),
                deal: commission.deal.title.clone(),
                organization: context.organization.clone(),
                amount: amount.clone(),
                reference: commission.reference.clone(),
                paid_on,
            })
            .await?;
    }

    let mut message = TelegramMessage::titled("✅", "Commission paid")
        .headline(&commission.partner.name)
        .line(&commission.deal.title)
        .gap()
        .figure("Amount", &amount);

    if let Some(reference) = &commission.reference {
        message = message.field("Reference", reference);
    }

    alert(
        &workspace,
        message.button("Open commissions", &link(&workspace, "/commissions")),
    )
    .await
}

pub async fn task_digests(workspace: &Workspace) -> laravel::Result<usize> {
    let local = laravel::now().in_tz(&workspace.timezone)?;
    let end_of_today = local.tomorrow()?.start_of_day()?.timestamp();
    let start_of_today = local.start_of_day()?.timestamp();

    let (tasks, members) = tenancy::run(workspace.id, async || {
        let tasks = Activity::query()
            .with((
                Activity::deal,
                Activity::organization,
                Activity::contact,
                Activity::partner,
            ))
            .filter(Activity::workspace_id.eq(workspace.id) & Activity::is_open_task())
            .filter(Activity::due_at.lt(end_of_today))
            .order_by(Activity::due_at)
            .order_by(Activity::id)
            .get()
            .await?;

        let members = Membership::query()
            .with(Membership::user)
            .filter(Membership::workspace_id.eq(workspace.id))
            .get()
            .await?;

        Ok((tasks, members))
    })
    .await?;

    let mut sent = 0;

    for membership in members {
        let mine: Vec<&Activity> = tasks
            .iter()
            .filter(|task| task.assignee_id == Some(membership.user_id))
            .collect();

        if mine.is_empty() {
            continue;
        }

        let line = |task: &&Activity| TaskLine {
            subject: task.subject.clone(),
            about: about(task),
            due: task
                .due_at
                .map(|due| {
                    due.in_tz(&workspace.timezone)
                        .map(|zoned| zoned.strftime("%-d %b, %H:%M").to_string())
                })
                .transpose()
                .ok()
                .flatten()
                .unwrap_or_default(),
            url: link(workspace, &about_path(task)),
        };

        let overdue: Vec<TaskLine> = mine
            .iter()
            .filter(|task| task.due_at.is_some_and(|due| due < start_of_today))
            .map(line)
            .collect();
        let today: Vec<TaskLine> = mine
            .iter()
            .filter(|task| task.due_at.is_some_and(|due| due >= start_of_today))
            .map(line)
            .collect();

        mail::to(&*membership.user)
            .queue(TaskDigestEmail {
                name: first_name(&membership.user.name),
                workspace: workspace.name.clone(),
                timezone: workspace.timezone.clone(),
                overdue,
                today,
                url: link(workspace, "/activities"),
            })
            .await?;

        sent += 1;
    }

    Ok(sent)
}

struct DealContext {
    deal: Deal,
    owner: User,
    organization: Option<String>,
    contact: Option<String>,
    partner: Option<Partner>,
    stage: String,
    url: String,
}

async fn deal_context(workspace: &Workspace, deal_id: Uuid) -> laravel::Result<DealContext> {
    let workspace_id = workspace.id;

    let deal = tenancy::run(workspace_id, async || {
        Deal::query()
            .with((
                Deal::owner,
                Deal::organization,
                Deal::contact,
                Deal::partner,
                Deal::pipeline_stage,
            ))
            .filter(Deal::workspace_id.eq(workspace_id) & Deal::id.eq(deal_id))
            .first_or_fail()
            .await
    })
    .await?;

    Ok(DealContext {
        owner: (*deal.owner).clone(),
        organization: deal
            .organization
            .as_ref()
            .map(|organization: &Organization| organization.name.clone()),
        contact: deal.contact.as_ref().map(Contact::full_name),
        partner: deal.partner.as_ref().cloned(),
        stage: deal.pipeline_stage.name.clone(),
        url: link(workspace, &format!("/deals/{}", deal.id)),
        deal,
    })
}

async fn assigned(workspace: &Workspace, context: &DealContext, actor: &User) -> laravel::Result<()> {
    let stage: &PipelineStage = &context.deal.pipeline_stage;

    mail::to(&context.owner)
        .queue(DealAssignedEmail {
            name: first_name(&context.owner.name),
            assigner: actor.name.clone(),
            deal: context.deal.title.clone(),
            organization: context.organization.clone(),
            contact: context.contact.clone(),
            partner: context.partner.as_ref().map(|partner| partner.name.clone()),
            value: money::display(context.deal.value_minor, &context.deal.currency),
            stage: format!("{} stage, {}% likely", stage.name, stage.probability),
            expected_close: context
                .deal
                .expected_close_on
                .map(|date| date.strftime("%-d %b %Y").to_string()),
            workspace: workspace.name.clone(),
            url: context.url.clone(),
        })
        .await
}

async fn commission_accrued(
    workspace: &Workspace,
    context: &DealContext,
    commission: &Commission,
) -> laravel::Result<()> {
    let Some(partner) = &context.partner else {
        return Ok(());
    };

    let amount = money::display(commission.amount_minor, &commission.currency);
    let url = link(workspace, &format!("/commissions?partner={}", partner.id));

    for manager in managers(workspace.id).await? {
        mail::to(&manager)
            .queue(CommissionApprovalEmail {
                name: first_name(&manager.name),
                partner: partner.name.clone(),
                deal: context.deal.title.clone(),
                organization: context.organization.clone(),
                amount: amount.clone(),
                rate: money::display_bps(commission.rate_bps),
                base: money::display(commission.base_minor, &commission.currency),
                workspace: workspace.name.clone(),
                url: url.clone(),
            })
            .await?;
    }

    alert(
        workspace,
        TelegramMessage::titled("💰", "Commission accrued")
            .headline(&partner.name)
            .line(&context.deal.title)
            .gap()
            .figure("Commission", &amount)
            .field(
                "Rate",
                &format!(
                    "{} of {}",
                    money::display_bps(commission.rate_bps),
                    money::display(commission.base_minor, &commission.currency)
                ),
            )
            .muted("Waiting for an owner or admin to approve it")
            .button("Review commissions", &url),
    )
    .await
}

async fn managers(workspace_id: Uuid) -> laravel::Result<Vec<User>> {
    let memberships = tenancy::run(workspace_id, async || {
        Membership::query()
            .with(Membership::user)
            .filter(Membership::workspace_id.eq(workspace_id) & Membership::is_live())
            .filter(Membership::role.is_in([Role::Owner, Role::Admin]))
            .order_by(Membership::created_at)
            .order_by(Membership::id)
            .get()
            .await
    })
    .await?;

    Ok(memberships
        .into_iter()
        .map(|membership| (*membership.user).clone())
        .collect())
}

fn about(task: &Activity) -> Option<String> {
    task.deal
        .as_ref()
        .map(|deal| deal.title.clone())
        .or_else(|| task.organization.as_ref().map(|organization| organization.name.clone()))
        .or_else(|| task.contact.as_ref().map(Contact::full_name))
        .or_else(|| task.partner.as_ref().map(|partner| partner.name.clone()))
}

fn about_path(task: &Activity) -> String {
    match (task.deal_id, task.organization_id, task.contact_id, task.partner_id) {
        (Some(id), ..) => format!("/deals/{id}"),
        (None, Some(id), ..) => format!("/organizations/{id}"),
        (None, None, Some(id), _) => format!("/contacts/{id}"),
        (None, None, None, Some(id)) => format!("/partners/{id}"),
        _ => "/activities".to_owned(),
    }
}

fn link(workspace: &Workspace, rest: &str) -> String {
    laravel::url::to(&format!("/w/{}{rest}", workspace.slug))
}

fn date(timestamp: Timestamp, timezone: &str) -> String {
    timestamp
        .in_tz(timezone)
        .map(|zoned| zoned.strftime("%-d %b %Y").to_string())
        .unwrap_or_else(|_| timestamp.strftime("%-d %b %Y").to_string())
}

fn first_name(name: &str) -> String {
    name.split_whitespace().next().unwrap_or(name).to_owned()
}

fn role_name(role: Role) -> &'static str {
    match role {
        Role::Owner => "owner",
        Role::Admin => "admin",
        Role::Member => "member",
    }
}
