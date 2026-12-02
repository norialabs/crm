mod demo;

use laravel::console::{Console, command};
use laravel::prelude::*;
use laravel::schedule::{self, Schedule};

use crate::models::{Invitation, Workspace};
use crate::notifications;
use crate::telegram::{self, TelegramMessage};
use crate::tenancy;

#[schedule::tasks]
fn schedule(schedule: &mut Schedule) {
    schedule.command("invitations:prune").daily();
    schedule.command("tasks:digest").hourly();
}

/// Delete invitations that expired or were accepted more than a week ago...
#[command("invitations:prune")]
async fn prune_invitations(console: &mut Console) -> laravel::Result<()> {
    let pruned = prune_stale_invitations().await?;

    console.info(format!("Pruned {pruned} invitations."));

    Ok(())
}

pub async fn prune_stale_invitations() -> laravel::Result<u64> {
    let cutoff = laravel::now().minus(7.days()).timestamp();
    let mut pruned = 0;

    for workspace in Workspace::all().await? {
        pruned += tenancy::run(workspace.id, async || {
            Invitation::query()
                .filter(Invitation::workspace_id.eq(workspace.id))
                .filter(Invitation::expires_at.lt(laravel::now()) | Invitation::accepted_at.lt(cutoff))
                .delete()
                .await
        })
        .await?;
    }

    Ok(pruned)
}

/// Email each person their tasks due today, at 07:00 in their workspace's timezone...
#[command("tasks:digest")]
async fn digest(#[arg(long)] force: bool, console: &mut Console) -> laravel::Result<()> {
    let mut sent = 0;

    for workspace in Workspace::all().await? {
        let hour = laravel::now().in_tz(&workspace.timezone)?.hour();

        if force || hour == 7 {
            sent += notifications::task_digests(&workspace).await?;
        }
    }

    console.info(format!("Queued {sent} task digests."));

    Ok(())
}

/// Send a test message to the ops chat, or to a workspace's Telegram group...
#[command("telegram:test")]
async fn telegram_test(#[arg(long)] workspace: Option<String>, console: &mut Console) -> laravel::Result<()> {
    let message = TelegramMessage::titled("🔔", "Noria CRM is connected")
        .line("Messages from this app will arrive here.")
        .button("Open Noria CRM", &laravel::url::to("/"));

    let chat = match workspace {
        Some(slug) => Workspace::first_where(Workspace::slug.eq(&slug))
            .await?
            .and_then(|workspace| workspace.telegram_chat)
            .ok_or_else(|| laravel::abort_with(404, format!("No Telegram group is set for {slug}")))?,
        None => laravel::config()
            .section::<crate::config::services::Telegram>()
            .ops_chat
            .clone()
            .ok_or_else(|| laravel::abort_with(404, "TELEGRAM_OPS_CHAT is not set"))?,
    };

    telegram::deliver(&chat, &message).await?;
    console.success(format!("Sent to {chat}."));

    Ok(())
}
