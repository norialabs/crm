use laravel::axum::response::Html;
use laravel::mail::{Mailable, Message};
use laravel::prelude::*;

use crate::mail::*;

pub const PREVIEWS: &[&str] = &[
    "welcome",
    "invitation",
    "sign-in-code",
    "reset-password",
    "password-changed",
    "workspace-closing",
    "notice",
    "account-deleted",
    "member-joined",
    "deal-assigned",
    "deal-won",
    "commission-approval",
    "commission-paid",
    "task-digest",
];

#[derive(serde::Deserialize)]
pub struct PreviewParams {
    name: String,
}

pub async fn index() -> laravel::Result<Html<String>> {
    ensure_local()?;

    let links: String = PREVIEWS
        .iter()
        .map(|name| format!("<li><a href=\"/dev/mail/{name}\">{name}</a></li>"))
        .collect();

    Ok(Html(format!(
        "<!doctype html><title>Email previews</title><body style=\"font: 15px system-ui; padding: 32px\"><h1>Email previews</h1><ul>{links}</ul></body>"
    )))
}

pub async fn show(Params(params): Params<PreviewParams>) -> laravel::Result<Response> {
    ensure_local()?;
    Ok(sample(&params.name)?.into_response())
}

pub fn sample(name: &str) -> laravel::Result<Message> {
    let url = laravel::url::to("/");
    let deal_url = laravel::url::to("/deals/01a23759-402a-7a36-8431-5fd604676736");

    match name {
        "welcome" => WelcomeEmail {
            name: "Wanjiku".into(),
            email: "wanjiku@noria.co.ke".into(),
            workspace: "Noria Technologies".into(),
            url,
        }
        .build(),
        "invitation" => InvitationEmail {
            inviter: "Wanjiku Kamau".into(),
            workspace: "Noria Technologies".into(),
            role: "admin".into(),
            article: "an".into(),
            email: "baraka@noria.co.ke".into(),
            expires: "16 Dec 2026".into(),
            url: laravel::url::to("/invitations/preview-token"),
        }
        .build(),
        "sign-in-code" => SignInCodeEmail {
            code: "482913".into(),
            email: "wanjiku@noria.co.ke".into(),
            minutes: 10,
            url: laravel::url::to("/login/code?email=wanjiku%40noria.co.ke&code=482913"),
        }
        .build(),
        "reset-password" => ResetPasswordEmail {
            name: "Wanjiku".into(),
            email: "wanjiku@noria.co.ke".into(),
            minutes: 60,
            url: laravel::url::to("/reset-password/preview-token?email=wanjiku%40noria.co.ke"),
        }
        .build(),
        "password-changed" => PasswordChangedEmail {
            name: "Wanjiku".into(),
            change: "changed".into(),
            email: "wanjiku@noria.co.ke".into(),
            changed_at: "2 Dec 2026, 16:20 UTC".into(),
            reset_url: laravel::url::to("/forgot-password"),
        }
        .build(),
        "workspace-closing" => WorkspaceClosingEmail {
            name: "Wanjiku".into(),
            requester: "Baraka".into(),
            workspace: "Noria Technologies".into(),
            purge_on: "6 Jan 2027".into(),
            url: format!("{url}/workspaces"),
        }
        .build(),
        "notice" => NoticeEmail {
            name: "Wanjiku".into(),
            title: "A deal needs your attention".into(),
            body: "Review the new activity on your deal.".into(),
            workspace: "Noria Technologies".into(),
            url: deal_url.clone(),
        }
        .build(),
        "account-deleted" => AccountDeletedEmail {
            name: "Wanjiku".into(),
            email: "wanjiku@noria.co.ke".into(),
            deleted_at: "6 Dec 2026".into(),
        }
        .build(),
        "member-joined" => MemberJoinedEmail {
            name: "Wanjiku".into(),
            member: "Baraka Otieno".into(),
            member_email: "baraka@noria.co.ke".into(),
            role: "admin".into(),
            workspace: "Noria Technologies".into(),
            url: format!("{url}/settings"),
        }
        .build(),
        "deal-assigned" => DealAssignedEmail {
            name: "Baraka".into(),
            assigner: "Wanjiku Kamau".into(),
            deal: "NoriaPOS for 12 branches".into(),
            company: Some("Mwangaza Supermarkets".into()),
            contact: Some("Grace Wambui".into()),
            partner: Some("Savannah Systems".into()),
            value: "Ksh 540,000".into(),
            stage: "Proposal stage, 50% likely".into(),
            expected_close: Some("19 Dec 2026".into()),
            workspace: "Noria Technologies".into(),
            url: deal_url.clone(),
        }
        .build(),
        "deal-won" => DealWonEmail {
            name: "Wanjiku".into(),
            owner: "Baraka Otieno".into(),
            deal: "NoriaPOS for 12 branches".into(),
            company: Some("Mwangaza Supermarkets".into()),
            value: "Ksh 540,000".into(),
            closed_on: "2 Dec 2026".into(),
            partner: Some("Savannah Systems".into()),
            commission: Some("Ksh 81,000 at 15%".into()),
            workspace: "Noria Technologies".into(),
            url: deal_url.clone(),
        }
        .build(),
        "commission-approval" => CommissionApprovalEmail {
            name: "Wanjiku".into(),
            partner: "Savannah Systems".into(),
            deal: "NoriaPOS for 12 branches".into(),
            company: Some("Mwangaza Supermarkets".into()),
            amount: "Ksh 81,000".into(),
            rate: "15%".into(),
            base: "Ksh 540,000".into(),
            workspace: "Noria Technologies".into(),
            url: format!("{url}/commissions"),
        }
        .build(),
        "commission-paid" => CommissionPaidEmail {
            partner: "Savannah Systems".into(),
            workspace: "Noria Technologies".into(),
            deal: "NoriaPOS for 12 branches".into(),
            company: Some("Mwangaza Supermarkets".into()),
            amount: "Ksh 81,000".into(),
            reference: Some("MPESA-QX12K8L".into()),
            paid_on: "2 Dec 2026".into(),
        }
        .build(),
        "task-digest" => TaskDigestEmail {
            name: "Baraka".into(),
            workspace: "Noria Technologies".into(),
            timezone: "Africa/Nairobi".into(),
            overdue: vec![TaskLine {
                subject: "Send the revised proposal".into(),
                about: Some("Fresh foods POS rollout".into()),
                due: "1 Dec, 10:00".into(),
                url: deal_url.clone(),
            }],
            today: vec![
                TaskLine {
                    subject: "Call the finance lead".into(),
                    about: Some("NoriaPOS for 12 branches".into()),
                    due: "2 Dec, 11:30".into(),
                    url: deal_url.clone(),
                },
                TaskLine {
                    subject: "Demo for the branch managers".into(),
                    about: Some("Umoja Sacco".into()),
                    due: "2 Dec, 15:00".into(),
                    url: deal_url,
                },
            ],
            url: format!("{url}/activities"),
        }
        .build(),
        _ => laravel::abort!(404),
    }
}

fn ensure_local() -> laravel::Result<()> {
    if laravel::config().app.env.is_production() {
        laravel::abort!(404);
    }

    Ok(())
}
