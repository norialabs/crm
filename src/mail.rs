use laravel::mail::Mailable;
use serde::Serialize;

#[derive(Mailable)]
#[mail(subject = "Welcome to Noria CRM", view = "mail.welcome")]
pub struct WelcomeEmail {
    pub name: String,
    pub email: String,
    pub workspace: String,
    pub url: String,
}

#[derive(Mailable)]
#[mail(
    subject = "{inviter} invited you to {workspace} on Noria CRM",
    view = "mail.invitation"
)]
pub struct InvitationEmail {
    pub inviter: String,
    pub workspace: String,
    pub role: String,
    pub article: String,
    pub email: String,
    pub expires: String,
    pub url: String,
}

#[derive(Mailable)]
#[mail(subject = "{code} is your Noria CRM sign-in code", view = "mail.sign-in-code")]
pub struct SignInCodeEmail {
    pub code: String,
    pub email: String,
    pub minutes: i64,
    pub url: String,
}

#[derive(Mailable)]
#[mail(subject = "Reset your Noria CRM password", view = "mail.reset-password")]
pub struct ResetPasswordEmail {
    pub name: String,
    pub email: String,
    pub minutes: i64,
    pub url: String,
}

#[derive(Mailable)]
#[mail(subject = "Your Noria CRM password was {change}", view = "mail.password-changed")]
pub struct PasswordChangedEmail {
    pub name: String,
    pub change: String,
    pub email: String,
    pub changed_at: String,
    pub reset_url: String,
}

#[derive(Mailable)]
#[mail(subject = "{member} joined {workspace}", view = "mail.member-joined")]
pub struct MemberJoinedEmail {
    pub name: String,
    pub member: String,
    pub member_email: String,
    pub role: String,
    pub workspace: String,
    pub url: String,
}

#[derive(Mailable)]
#[mail(subject = "You now own {deal}", view = "mail.deal-assigned")]
pub struct DealAssignedEmail {
    pub name: String,
    pub assigner: String,
    pub deal: String,
    pub organization: Option<String>,
    pub contact: Option<String>,
    pub partner: Option<String>,
    pub value: String,
    pub stage: String,
    pub expected_close: Option<String>,
    pub workspace: String,
    pub url: String,
}

#[derive(Mailable)]
#[mail(subject = "Won: {deal}", view = "mail.deal-won")]
pub struct DealWonEmail {
    pub name: String,
    pub owner: String,
    pub deal: String,
    pub organization: Option<String>,
    pub value: String,
    pub closed_on: String,
    pub partner: Option<String>,
    pub commission: Option<String>,
    pub workspace: String,
    pub url: String,
}

#[derive(Mailable)]
#[mail(subject = "Commission to approve for {partner}", view = "mail.commission-approval")]
pub struct CommissionApprovalEmail {
    pub name: String,
    pub partner: String,
    pub deal: String,
    pub organization: Option<String>,
    pub amount: String,
    pub rate: String,
    pub base: String,
    pub workspace: String,
    pub url: String,
}

#[derive(Mailable)]
#[mail(subject = "Commission paid: {amount}", view = "mail.commission-paid")]
pub struct CommissionPaidEmail {
    pub partner: String,
    pub workspace: String,
    pub deal: String,
    pub organization: Option<String>,
    pub amount: String,
    pub reference: Option<String>,
    pub paid_on: String,
}

#[derive(Clone, Debug, Serialize)]
pub struct TaskLine {
    pub subject: String,
    pub about: Option<String>,
    pub due: String,
    pub url: String,
}

#[derive(Mailable)]
#[mail(subject = "Your tasks today in {workspace}", view = "mail.task-digest")]
pub struct TaskDigestEmail {
    pub name: String,
    pub workspace: String,
    pub timezone: String,
    pub overdue: Vec<TaskLine>,
    pub today: Vec<TaskLine>,
    pub url: String,
}
