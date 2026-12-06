use laravel::db;
use laravel::mail;
use laravel::model::{create, update};
use laravel::notification;
use laravel::prelude::*;
use laravel::str::Uuid;
use laravel::time::{Timestamp, ToSpan};
use serde::{Deserialize, Serialize};

use crate::config::services::Reach as ReachConfig;
use crate::mail::{
    AccountDeletedEmail, CommissionApprovalEmail, CommissionPaidEmail, DealAssignedEmail, DealWonEmail,
    InvitationEmail, MemberJoinedEmail, NoticeEmail, PasswordChangedEmail, QuoteAcceptedEmail, ResetPasswordEmail,
    SignInCodeEmail, TaskDigestEmail, TaskLine, WelcomeEmail,
};
use crate::models::{
    Activity, AlertTopic, Commission, Company, Contact, Deal, Invitation, Membership, Notification,
    NotificationPreference, Partner, PipelineStage, Quote, Role, User, Workspace,
};
use crate::money;
use crate::reach::{self, Outgoing};
use crate::telegram::{self, Telegram, TelegramMessage};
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

pub async fn alert(workspace: &Workspace, topic: AlertTopic, message: TelegramMessage) -> laravel::Result<()> {
    if workspace
        .telegram_chat
        .as_deref()
        .is_none_or(|chat| chat.trim().is_empty())
    {
        return Ok(());
    }

    let message = message.in_topic(workspace.telegram_thread(topic));
    notification::to(workspace).queue(WorkspaceAlert { message }).await
}

pub async fn telegram_check(workspace: &Workspace, open_label: &str, open_url: &str) -> Result<(), (String, String)> {
    let Some(chat) = workspace.telegram_route() else {
        return Err(("telegram_chat".to_owned(), "Save a Telegram chat first.".to_owned()));
    };
    let routed = AlertTopic::ALL
        .iter()
        .any(|topic| workspace.telegram_thread(*topic).is_some());
    let line = if routed {
        "Each kind of alert is posted in its own topic; anything without one comes here."
    } else {
        "Deals won and lost, new deals, commission and new team members will be posted here."
    };
    let connected = TelegramMessage::titled("🔔", "Noria CRM is connected")
        .headline(&workspace.name)
        .line(line)
        .button(open_label, open_url);
    telegram::send_now(chat, &connected)
        .await
        .map_err(|error| ("telegram_chat".to_owned(), error.to_string()))?;

    for topic in AlertTopic::ALL {
        let Some(thread) = workspace.telegram_thread(topic) else {
            continue;
        };
        if !workspace.partners_enabled && topic.is_for_partners() {
            continue;
        }
        let message = TelegramMessage::titled("📌", "This topic gets Noria CRM alerts")
            .line(topic.describe())
            .in_topic(Some(thread));
        telegram::send_now(chat, &message)
            .await
            .map_err(|error| (topic.column(), error.to_string()))?;
    }
    Ok(())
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

pub async fn account_deleted(user: &User) -> laravel::Result<()> {
    mail::mailer("secure")
        .to(user)
        .queue(AccountDeletedEmail {
            name: first_name(&user.name),
            email: user.email.clone(),
            deleted_at: format!("{} UTC", laravel::now().timestamp().strftime("%-d %b %Y, %H:%M")),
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

pub async fn workspace_closing(
    workspace: &Workspace,
    requester: &User,
    purge_on: laravel::time::Timestamp,
) -> laravel::Result<()> {
    let workspace_id = workspace.id;
    let owners = tenancy::run(workspace_id, async || {
        Membership::query()
            .with(Membership::user)
            .filter(Membership::workspace_id.eq(workspace_id) & Membership::role.eq(Role::Owner))
            .filter(Membership::is_live())
            .get()
            .await
    })
    .await?;
    let purge_on = purge_on.in_tz("UTC")?.strftime("%-d %b %Y").to_string();
    for owner in owners {
        mail::to(&owner.user)
            .queue(crate::mail::WorkspaceClosingEmail {
                name: first_name(&owner.user.name),
                requester: requester.name.clone(),
                workspace: workspace.name.clone(),
                purge_on: purge_on.clone(),
                url: laravel::url::to("/workspaces?all=1"),
            })
            .await?;
    }
    Ok(())
}

pub async fn member_joined(workspace_id: Uuid, member: &User, role: Role, inviter_id: Uuid) -> laravel::Result<()> {
    let workspace = Workspace::find_or_fail(workspace_id).await?;
    let inviter = User::find(inviter_id).await?;

    if let Some(inviter) = inviter.filter(|inviter| inviter.id != member.id) {
        notify(
            &workspace,
            &inviter,
            Kind::MemberJoined,
            Notice::new(
                format!("{} joined {}", member.name, workspace.name),
                format!("As {}", role_name(role)),
                "/settings/workspace",
            ),
            Some(MemberJoinedEmail {
                name: first_name(&inviter.name),
                member: member.name.clone(),
                member_email: member.email.clone(),
                role: role_name(role).to_owned(),
                workspace: workspace.name.clone(),
                url: link(&workspace, "/settings/workspace"),
            }),
        )
        .await?;
    }

    alert(
        &workspace,
        AlertTopic::Team,
        TelegramMessage::titled("👋", "New team member")
            .headline(&member.name)
            .field("Role", role_name(role))
            .field("Email", &member.email)
            .button("View team", &link(&workspace, "/settings/workspace")),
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
        .line(context.company.as_deref().unwrap_or("No company yet"))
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

    alert(&workspace, AlertTopic::Deals, message.button("Open deal", &context.url)).await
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
        notify(
            &workspace,
            recipient,
            Kind::DealWon,
            Notice::new(
                format!("{} won {}", context.owner.name, context.deal.title),
                value.clone(),
                &format!("/deals/{}", context.deal.id),
            ),
            Some(DealWonEmail {
                name: first_name(&recipient.name),
                owner: context.owner.name.clone(),
                deal: context.deal.title.clone(),
                company: context.company.clone(),
                value: value.clone(),
                closed_on: closed_on.clone(),
                partner: context.partner.as_ref().map(|partner| partner.name.clone()),
                commission: commission_text.clone(),
                workspace: workspace.name.clone(),
                url: context.url.clone(),
            }),
        )
        .await?;
    }

    let mut message = TelegramMessage::titled("🏆", "Deal won")
        .headline(&context.deal.title)
        .line(context.company.as_deref().unwrap_or("No company"))
        .gap()
        .figure("Value", &value)
        .field("Owner", &context.owner.name);

    if let (Some(partner), Some(commission)) = (&context.partner, &commission_text) {
        message = message.field("Partner", &format!("{} (commission {commission})", partner.name));
    }

    alert(&workspace, AlertTopic::Deals, message.button("Open deal", &context.url)).await?;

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
        .line(context.company.as_deref().unwrap_or("No company"))
        .gap()
        .figure(
            "Value",
            &money::display(context.deal.value_minor, &context.deal.currency),
        )
        .field("Owner", &context.owner.name);

    if let Some(reason) = &context.deal.lost_reason {
        message = message.field("Reason", reason);
    }

    alert(&workspace, AlertTopic::Deals, message.button("Open deal", &context.url)).await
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
                company: context.company.clone(),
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
        AlertTopic::Commissions,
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
            .with((Activity::deal, Activity::company, Activity::contact, Activity::partner))
            .filter(Activity::workspace_id.eq(workspace.id) & Activity::is_open_task())
            .filter(Activity::due_at.lt(end_of_today))
            .order_by(Activity::due_at)
            .order_by(Activity::id)
            .get()
            .await?;

        let members = Membership::query()
            .with(Membership::user)
            .filter(Membership::workspace_id.eq(workspace.id) & Membership::is_live())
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

        if !preference_for(workspace.id, membership.user_id, Kind::TaskDigest)
            .await?
            .email
        {
            continue;
        }

        mail::to(&*membership.user)
            .queue(TaskDigestEmail {
                name: first_name(&membership.user.name),
                workspace: workspace.name.clone(),
                timezone: workspace.timezone.clone(),
                overdue,
                today,
                url: link(workspace, "/tasks"),
            })
            .await?;

        sent += 1;
    }

    Ok(sent)
}

struct DealContext {
    deal: Deal,
    owner: User,
    company: Option<String>,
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
                Deal::company,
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
        company: deal.company.as_ref().map(|company: &Company| company.name.clone()),
        contact: deal.contact.as_ref().map(Contact::full_name),
        partner: deal.partner.as_ref().cloned(),
        stage: deal.pipeline_stage.name.clone(),
        url: link(workspace, &format!("/deals/{}", deal.id)),
        deal,
    })
}

async fn assigned(workspace: &Workspace, context: &DealContext, actor: &User) -> laravel::Result<()> {
    let stage: &PipelineStage = &context.deal.pipeline_stage;
    let value = money::display(context.deal.value_minor, &context.deal.currency);

    notify(
        workspace,
        &context.owner,
        Kind::DealAssigned,
        Notice::new(
            format!("{} handed you {}", actor.name, context.deal.title),
            context.company.clone().unwrap_or_else(|| value.clone()),
            &format!("/deals/{}", context.deal.id),
        ),
        Some(DealAssignedEmail {
            name: first_name(&context.owner.name),
            assigner: actor.name.clone(),
            deal: context.deal.title.clone(),
            company: context.company.clone(),
            contact: context.contact.clone(),
            partner: context.partner.as_ref().map(|partner| partner.name.clone()),
            value: value.clone(),
            stage: format!("{} stage, {}% likely", stage.name, stage.probability),
            expected_close: context
                .deal
                .expected_close_on
                .map(|date| date.strftime("%-d %b %Y").to_string()),
            workspace: workspace.name.clone(),
            url: context.url.clone(),
        }),
    )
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
        notify(
            workspace,
            &manager,
            Kind::CommissionApproval,
            Notice::new(
                format!("{amount} commission for {} waits for approval", partner.name),
                context.deal.title.clone(),
                &format!("/commissions?partner={}", partner.id),
            ),
            Some(CommissionApprovalEmail {
                name: first_name(&manager.name),
                partner: partner.name.clone(),
                deal: context.deal.title.clone(),
                company: context.company.clone(),
                amount: amount.clone(),
                rate: money::display_bps(commission.rate_bps),
                base: money::display(commission.base_minor, &commission.currency),
                workspace: workspace.name.clone(),
                url: url.clone(),
            }),
        )
        .await?;
    }

    alert(
        workspace,
        AlertTopic::Commissions,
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
        .or_else(|| task.company.as_ref().map(|company| company.name.clone()))
        .or_else(|| task.contact.as_ref().map(Contact::full_name))
        .or_else(|| task.partner.as_ref().map(|partner| partner.name.clone()))
}

fn about_path(task: &Activity) -> String {
    match (task.deal_id, task.company_id, task.contact_id, task.partner_id) {
        (Some(id), ..) => format!("/deals/{id}"),
        (None, Some(id), ..) => format!("/companies/{id}"),
        (None, None, Some(id), _) => format!("/contacts/{id}"),
        (None, None, None, Some(id)) => format!("/partners/{id}"),
        _ => "/tasks".to_owned(),
    }
}

fn link(workspace: &Workspace, rest: &str) -> String {
    laravel::url::to(&crate::tenancy::link(workspace.id, rest))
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

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize, laravel::Enum)]
#[serde(rename_all = "snake_case")]
pub enum Kind {
    DealAssigned,
    DealWon,
    DealStalled,
    TaskOverdue,
    QuoteAnswered,
    CommissionApproval,
    MemberJoined,
    Mention,
    TaskDigest,
    Booking,
    DailyBrief,
    MeetingPrep,
    AgentReport,
    LeadReceived,
    QuoteApproval,
}

impl Kind {
    pub fn as_str(self) -> &'static str {
        match self {
            Kind::DealAssigned => "deal_assigned",
            Kind::DealWon => "deal_won",
            Kind::DealStalled => "deal_stalled",
            Kind::TaskOverdue => "task_overdue",
            Kind::QuoteAnswered => "quote_answered",
            Kind::CommissionApproval => "commission_approval",
            Kind::MemberJoined => "member_joined",
            Kind::Mention => "mention",
            Kind::TaskDigest => "task_digest",
            Kind::Booking => "booking",
            Kind::DailyBrief => "daily_brief",
            Kind::MeetingPrep => "meeting_prep",
            Kind::AgentReport => "agent_report",
            Kind::LeadReceived => "lead_received",
            Kind::QuoteApproval => "quote_approval",
        }
    }
}

#[derive(Clone, Copy, Debug, Serialize)]
pub struct KindInfo {
    pub kind: Kind,
    pub label: &'static str,
    pub offers_in_app: bool,
    pub offers_email: bool,
    pub offers_text: bool,
    #[serde(skip)]
    in_app: bool,
    #[serde(skip)]
    email: bool,
}

const fn kind(kind: Kind, label: &'static str, in_app: bool, email: bool) -> KindInfo {
    KindInfo {
        kind,
        label,
        offers_in_app: true,
        offers_email: true,
        offers_text: true,
        in_app,
        email,
    }
}

pub const KINDS: [KindInfo; 15] = [
    kind(Kind::DealAssigned, "A deal is handed to you", true, true),
    kind(Kind::DealWon, "A deal is won", true, true),
    kind(Kind::DealStalled, "Your deal goes quiet in its stage", true, false),
    kind(Kind::TaskOverdue, "Your task is overdue", true, false),
    kind(Kind::QuoteAnswered, "A quote is accepted or declined", true, true),
    kind(Kind::CommissionApproval, "Commission waits for approval", true, true),
    kind(Kind::MemberJoined, "Someone you invited joins", true, true),
    kind(Kind::Mention, "Someone mentions you", true, true),
    kind(
        Kind::Booking,
        "Someone books, moves or cancels time with you",
        true,
        false,
    ),
    KindInfo {
        kind: Kind::TaskDigest,
        label: "Morning list of your tasks",
        offers_in_app: false,
        offers_email: true,
        offers_text: false,
        in_app: false,
        email: true,
    },
    kind(Kind::DailyBrief, "The assistant's morning brief", true, true),
    kind(Kind::MeetingPrep, "A brief before each of your meetings", true, false),
    kind(
        Kind::QuoteApproval,
        "A quote waits for approval, or yours is answered",
        true,
        true,
    ),
    kind(Kind::LeadReceived, "A new lead from a form is yours", true, true),
    kind(Kind::AgentReport, "An agent you run reports back", true, false),
];

#[derive(Clone, Debug, Serialize)]
pub struct Preference {
    #[serde(flatten)]
    pub info: KindInfo,
    pub in_app: bool,
    pub email: bool,
    pub sms: bool,
    pub whatsapp: bool,
    pub telegram: bool,
}

#[derive(Clone, Copy, Debug, Default)]
pub struct Choice {
    pub in_app: bool,
    pub email: bool,
    pub sms: bool,
    pub whatsapp: bool,
    pub telegram: bool,
}

#[derive(Clone, Copy, Debug, Serialize)]
pub struct TextChannels {
    pub sms: bool,
    pub whatsapp: bool,
    pub telegram: bool,
}

pub struct Notice {
    pub title: String,
    pub body: String,
    pub path: String,
}

impl Notice {
    pub fn new(title: impl Into<String>, body: impl Into<String>, path: &str) -> Self {
        Self {
            title: title.into(),
            body: body.into(),
            path: path.to_owned(),
        }
    }
}

const READ_NOTIFICATION_DAYS: i64 = 90;

pub fn whatsapp_ready() -> bool {
    laravel::config()
        .section::<ReachConfig>()
        .alert_template
        .as_deref()
        .is_some_and(|template| !template.is_empty())
}

pub fn text_channels_for(workspace: &Workspace, user: &User) -> TextChannels {
    let has_phone = user.phone.as_deref().is_some_and(|phone| !phone.is_empty());
    TextChannels {
        sms: workspace.sms_alerts && has_phone,
        whatsapp: workspace.whatsapp_alerts && has_phone && whatsapp_ready(),
        telegram: user.telegram_chat.is_some(),
    }
}

pub async fn preferences_of(workspace_id: Uuid, user_id: Uuid) -> laravel::Result<Vec<Preference>> {
    let stored = tenancy::run(workspace_id, async || {
        NotificationPreference::query()
            .filter(NotificationPreference::workspace_id.eq(workspace_id))
            .filter(NotificationPreference::user_id.eq(user_id))
            .get()
            .await
    })
    .await?;

    Ok(KINDS
        .iter()
        .map(|info| {
            let mut preference = Preference {
                info: *info,
                in_app: info.in_app,
                email: info.email,
                sms: false,
                whatsapp: false,
                telegram: false,
            };
            if let Some(saved) = stored.iter().find(|saved| saved.kind == info.kind.as_str()) {
                preference.in_app = saved.in_app && info.offers_in_app;
                preference.email = saved.email && info.offers_email;
                preference.sms = saved.sms && info.offers_text;
                preference.whatsapp = saved.whatsapp && info.offers_text;
                preference.telegram = saved.telegram && info.offers_text;
            }
            preference
        })
        .collect())
}

async fn preference_for(workspace_id: Uuid, user_id: Uuid, kind: Kind) -> laravel::Result<Preference> {
    preferences_of(workspace_id, user_id)
        .await?
        .into_iter()
        .find(|preference| preference.info.kind == kind)
        .ok_or_else(|| laravel::abort_with(500, format!("unknown notification kind {}", kind.as_str())))
}

pub async fn save_preference(workspace_id: Uuid, user_id: Uuid, kind: Kind, choice: Choice) -> laravel::Result<()> {
    let info = KINDS
        .iter()
        .find(|info| info.kind == kind)
        .ok_or_else(|| laravel::abort_with(500, format!("unknown notification kind {}", kind.as_str())))?;
    let in_app = choice.in_app && info.offers_in_app;
    let email = choice.email && info.offers_email;
    let sms = choice.sms && info.offers_text;
    let whatsapp = choice.whatsapp && info.offers_text;
    let telegram = choice.telegram && info.offers_text;

    tenancy::run(workspace_id, async || {
        let saved = NotificationPreference::query()
            .filter(NotificationPreference::workspace_id.eq(workspace_id))
            .filter(NotificationPreference::user_id.eq(user_id))
            .filter(NotificationPreference::kind.eq(kind.as_str()))
            .first()
            .await?;
        match saved {
            Some(mut saved) => {
                update!(saved {
                    in_app: in_app,
                    email: email,
                    sms: sms,
                    whatsapp: whatsapp,
                    telegram: telegram,
                })
                .await
            }
            None => {
                create!(NotificationPreference {
                    workspace_id: workspace_id,
                    user_id: user_id,
                    kind: kind.as_str(),
                    in_app: in_app,
                    email: email,
                    sms: sms,
                    whatsapp: whatsapp,
                    telegram: telegram,
                })
                .await?;
                Ok(())
            }
        }
    })
    .await
}

pub async fn deliver(workspace: &Workspace, user: &User, kind: Kind, notice: Notice) -> laravel::Result<()> {
    notify::<NoticeEmail>(workspace, user, kind, notice, None).await
}

async fn notify<M>(
    workspace: &Workspace,
    user: &User,
    kind: Kind,
    notice: Notice,
    email: Option<M>,
) -> laravel::Result<()>
where
    M: mail::Mailable + Send + Sync + 'static,
{
    let preference = preference_for(workspace.id, user.id, kind).await?;

    if preference.in_app {
        let title = clip(&notice.title, 256);
        let body = optional_text(clip(&notice.body, 512));
        let url = tenancy::link(workspace.id, &notice.path);
        tenancy::run(workspace.id, async || {
            create!(Notification {
                workspace_id: workspace.id,
                user_id: user.id,
                kind: kind.as_str(),
                title: &title,
                body: body.clone(),
                url: &url,
            })
            .await?;
            Ok(())
        })
        .await?;
    }

    if preference.email {
        match email {
            Some(email) => mail::to(user).queue(email).await?,
            None => {
                mail::to(user)
                    .queue(NoticeEmail {
                        name: first_name(&user.name),
                        title: notice.title.clone(),
                        body: notice.body.clone(),
                        workspace: workspace.name.clone(),
                        url: link(workspace, &notice.path),
                    })
                    .await?
            }
        }
    }

    text(workspace, user, &preference, &notice).await
}

async fn text(workspace: &Workspace, user: &User, preference: &Preference, notice: &Notice) -> laravel::Result<()> {
    let channels = text_channels_for(workspace, user);
    let url = link(workspace, &notice.path);
    let clipped = clip(&notice.body, 200);
    let details = if clipped.is_empty() {
        notice.title.clone()
    } else {
        clipped.clone()
    };

    if preference.sms
        && channels.sms
        && let Some(phone) = user.phone.as_deref()
    {
        let mut message = format!("{}: {}", workspace.name, notice.title);
        if !notice.body.is_empty() {
            message += &format!(" - {clipped}");
        }
        let key = format!("notify:{}", laravel::str::uuid7());
        reach::queue(Outgoing::sms(phone, &format!("{message}\n{url}"), &key)).await?;
    }

    if preference.telegram
        && channels.telegram
        && let Some(chat) = user.telegram_chat.as_deref()
    {
        let mut message = TelegramMessage::titled("", &format!("{}: {}", workspace.name, notice.title));
        if !notice.body.is_empty() {
            message = message.line(&clip(&notice.body, 3000));
        }
        reach::queue(Outgoing::telegram(chat, &message.line(&url))).await?;
    }

    if preference.whatsapp
        && channels.whatsapp
        && let Some(phone) = user.phone.as_deref()
    {
        let settings = laravel::config().section::<ReachConfig>().clone();
        let template = settings.alert_template.clone().unwrap_or_default();
        let heading = format!("{}: {}", workspace.name, notice.title);
        let key = format!("notify:{}", laravel::str::uuid7());
        reach::queue(Outgoing::whatsapp_template(
            phone,
            &template,
            &settings.alert_language,
            &[heading.as_str(), details.as_str(), url.as_str()],
            &key,
        ))
        .await?;
    }

    Ok(())
}

pub async fn unread(user_id: Uuid) -> laravel::Result<u64> {
    let mut total = 0;
    for seat in tenancy::seats_for(user_id).await? {
        if !seat.workspace.is_available() {
            continue;
        }
        let workspace_id = seat.workspace_id;
        total += tenancy::run(workspace_id, async || {
            Notification::query()
                .filter(Notification::workspace_id.eq(workspace_id) & Notification::user_id.eq(user_id))
                .filter(Notification::is_unread())
                .count()
                .await
        })
        .await?;
    }
    Ok(total)
}

pub async fn prune_notifications() -> laravel::Result<()> {
    let cutoff = laravel::now().minus((READ_NOTIFICATION_DAYS * 24).hours()).timestamp();
    for workspace in Workspace::all().await? {
        let workspace_id = workspace.id;
        tenancy::run(workspace_id, async || {
            db::query!("DELETE FROM notifications WHERE workspace_id = {workspace_id} AND read_at < {cutoff}")
                .statement()
                .await?;
            Ok(())
        })
        .await?;
    }
    Ok(())
}

pub async fn deal_stalled(workspace_id: Uuid, deal_id: Uuid) -> laravel::Result<()> {
    let workspace = Workspace::find_or_fail(workspace_id).await?;
    let context = deal_context(&workspace, deal_id).await?;
    deliver(
        &workspace,
        &context.owner,
        Kind::DealStalled,
        Notice::new(
            format!("{} has gone quiet in {}", context.deal.title, context.stage),
            context
                .company
                .clone()
                .unwrap_or_else(|| money::display(context.deal.value_minor, &context.deal.currency)),
            &format!("/deals/{}", context.deal.id),
        ),
    )
    .await
}

pub async fn task_overdue(workspace_id: Uuid, activity_id: Uuid) -> laravel::Result<()> {
    let workspace = Workspace::find_or_fail(workspace_id).await?;
    let task = tenancy::run(workspace_id, async || {
        Activity::query()
            .with((
                Activity::deal,
                Activity::company,
                Activity::contact,
                Activity::partner,
                Activity::assignee,
                Activity::creator,
            ))
            .filter(Activity::workspace_id.eq(workspace_id) & Activity::id.eq(activity_id))
            .first_or_fail()
            .await
    })
    .await?;
    let person = task
        .assignee
        .as_ref()
        .cloned()
        .unwrap_or_else(|| (*task.creator).clone());
    deliver(
        &workspace,
        &person,
        Kind::TaskOverdue,
        Notice::new(
            format!("Overdue: {}", task.subject),
            about(&task).unwrap_or_default(),
            &about_path(&task),
        ),
    )
    .await
}

async fn quote_context(
    workspace_id: Uuid,
    quote_id: Uuid,
) -> laravel::Result<(Workspace, Quote, DealContext, Vec<User>)> {
    let workspace = Workspace::find_or_fail(workspace_id).await?;
    let quote = tenancy::run(workspace_id, async || {
        Quote::query()
            .filter(Quote::workspace_id.eq(workspace_id) & Quote::id.eq(quote_id))
            .first_or_fail()
            .await
    })
    .await?;
    let context = deal_context(&workspace, quote.deal_id).await?;
    let mut recipients = managers(workspace_id).await?;
    if !recipients.iter().any(|user| user.id == context.owner.id) {
        recipients.push(context.owner.clone());
    }
    Ok((workspace, quote, context, recipients))
}

pub async fn quote_accepted(workspace_id: Uuid, quote_id: Uuid) -> laravel::Result<()> {
    let (workspace, quote, context, recipients) = quote_context(workspace_id, quote_id).await?;
    let total = money::display(quote.total_minor, &quote.currency);
    let signer = quote.accepted_name.clone().unwrap_or_default();
    let path = format!("/quotes/{}", quote.id);
    let url = link(&workspace, &path);

    for user in &recipients {
        notify(
            &workspace,
            user,
            Kind::QuoteAnswered,
            Notice::new(
                format!("{} for {} was accepted", quote.reference(), context.deal.title),
                format!("Signed by {}", if signer.is_empty() { "the buyer" } else { &signer }),
                &path,
            ),
            Some(QuoteAcceptedEmail {
                name: first_name(&user.name),
                reference: quote.reference(),
                deal: context.deal.title.clone(),
                total: total.clone(),
                signer: signer.clone(),
                workspace: workspace.name.clone(),
                url: url.clone(),
            }),
        )
        .await?;
    }

    alert(
        &workspace,
        AlertTopic::Deals,
        TelegramMessage::titled("✅", "Quote accepted")
            .headline(&format!("{} for {}", quote.reference(), context.deal.title))
            .figure("Total", &total)
            .field("Signed by", &signer)
            .button("Open quote", &url),
    )
    .await
}

pub async fn quote_declined(workspace_id: Uuid, quote_id: Uuid) -> laravel::Result<()> {
    let (workspace, quote, context, recipients) = quote_context(workspace_id, quote_id).await?;
    let body = match quote.declined_reason.as_deref().map(str::trim) {
        Some(reason) if !reason.is_empty() => {
            format!("Reason: {}", quote.declined_reason.as_deref().unwrap_or_default())
        }
        _ => "No reason given.".to_owned(),
    };
    for user in &recipients {
        deliver(
            &workspace,
            user,
            Kind::QuoteAnswered,
            Notice::new(
                format!("{} for {} was declined", quote.reference(), context.deal.title),
                body.clone(),
                &format!("/quotes/{}", quote.id),
            ),
        )
        .await?;
    }
    Ok(())
}

pub async fn quote_approval(
    workspace_id: Uuid,
    quote_id: Uuid,
    recipient_id: Option<Uuid>,
    title: &str,
    body: &str,
) -> laravel::Result<()> {
    let workspace = Workspace::find_or_fail(workspace_id).await?;
    let recipients = match recipient_id {
        None => managers(workspace_id).await?,
        Some(id) => vec![User::find_or_fail(id).await?],
    };
    for user in &recipients {
        deliver(
            &workspace,
            user,
            Kind::QuoteApproval,
            Notice::new(title, body, &format!("/quotes/{quote_id}")),
        )
        .await?;
    }
    Ok(())
}

pub async fn mentioned(workspace_id: Uuid, task: &Activity, author: &User, mentioned: &[Uuid]) -> laravel::Result<()> {
    if mentioned.is_empty() {
        return Ok(());
    }
    let workspace = Workspace::find_or_fail(workspace_id).await?;
    let people = User::query().filter(User::id.is_in(mentioned.to_vec())).get().await?;
    let body = task.body.clone().unwrap_or_else(|| task.subject.clone());
    for person in &people {
        deliver(
            &workspace,
            person,
            Kind::Mention,
            Notice::new(
                format!("{} mentioned you", author.name),
                body.clone(),
                &about_path(task),
            ),
        )
        .await?;
    }
    Ok(())
}

pub async fn booking(
    workspace_id: Uuid,
    user_id: Uuid,
    activity: &Activity,
    guest: &str,
    change: &str,
) -> laravel::Result<()> {
    let workspace = Workspace::find_or_fail(workspace_id).await?;
    let user = User::find_or_fail(user_id).await?;
    let when = activity
        .due_at
        .map(|due| {
            due.in_tz(&workspace.timezone)
                .or_else(|_| due.in_tz("UTC"))
                .map(|zoned| zoned.strftime("%a %-d %b, %H:%M").to_string())
        })
        .transpose()?
        .unwrap_or_default();
    let who = if guest.is_empty() { "Someone" } else { guest };
    let title = match change {
        "booked" => format!("{who} booked {}", activity.subject),
        "rescheduled" => format!("{who} moved {}", activity.subject),
        _ => format!("{} was canceled", activity.subject),
    };
    deliver(
        &workspace,
        &user,
        Kind::Booking,
        Notice::new(title, when, &about_path(activity)),
    )
    .await
}

fn clip(text: &str, limit: usize) -> String {
    if text.chars().count() > limit {
        let kept: String = text.chars().take(limit - 3).collect();
        return format!("{kept}...");
    }
    text.to_owned()
}

fn optional_text(text: String) -> Option<String> {
    if text.trim().is_empty() { None } else { Some(text) }
}
