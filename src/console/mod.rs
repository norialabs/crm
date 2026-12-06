mod demo;
mod support;

use std::time::Duration;

use laravel::console::{Console, command};
use laravel::http::client;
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
    schedule
        .call(crate::automations::advance_sequences)
        .name("sequences:advance")
        .every_five_minutes()
        .on_one_runner()
        .without_overlapping();
    schedule
        .call(crate::automations::rules::detect_stalled)
        .name("records:stalled")
        .every_fifteen_minutes()
        .on_one_runner()
        .without_overlapping();

    schedule
        .call(crate::mailboxes::queue_mailbox_syncs)
        .name("mailboxes:sync")
        .every_five_minutes()
        .on_one_runner()
        .without_overlapping();
    schedule
        .call(crate::actions::workspaces::purge_due_workspaces)
        .name("workspaces:purge")
        .daily_at("02:30")
        .without_overlapping();
    schedule
        .call(crate::http::handlers::privacy::purge_old_messages_task)
        .name("privacy:purge-old-messages")
        .daily_at("03:00")
        .without_overlapping();
    schedule
        .call(notifications::prune_notifications)
        .name("notifications:prune")
        .daily_at("02:45")
        .without_overlapping();
    schedule
        .call(crate::ai::score_deals)
        .name("deals:health")
        .daily_at("04:30")
        .without_overlapping();
    schedule
        .call(crate::actions::leads::score_records)
        .name("records:score")
        .daily_at("04:00")
        .without_overlapping();
    schedule
        .call(crate::ai::embed_changed)
        .name("search:embed")
        .every_five_minutes()
        .on_one_runner()
        .without_overlapping();
    schedule
        .call(crate::prospecting::queue_expiry)
        .name("outreach:expire")
        .hourly()
        .on_one_runner()
        .without_overlapping();
    schedule
        .call(crate::prospecting::queue_discovery)
        .name("outreach:discover")
        .hourly()
        .on_one_runner()
        .without_overlapping();
    schedule
        .call(crate::ai::refresh_knowledge)
        .name("knowledge:refresh")
        .every_fifteen_minutes()
        .on_one_runner()
        .without_overlapping();
    schedule
        .call(crate::agents::run_due)
        .name("agents:run")
        .every_five_minutes()
        .on_one_runner()
        .without_overlapping();
    schedule
        .call(crate::agents::prepare_meetings)
        .name("meetings:prep")
        .every_five_minutes()
        .on_one_runner()
        .without_overlapping();
}

/// Delete invitations that expired, or were accepted or revoked more than a week ago...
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
                .filter(
                    Invitation::expires_at.lt(laravel::now())
                        | Invitation::accepted_at.lt(cutoff)
                        | Invitation::deleted_at.lt(cutoff),
                )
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
        Some(slug) => {
            let chat = Workspace::first_where(Workspace::slug.eq(&slug))
                .await?
                .and_then(|workspace| workspace.telegram_chat)
                .ok_or_else(|| laravel::abort_with(404, format!("No Telegram group is set for {slug}")))?;
            telegram::send_now(&chat, &message).await?;
            chat
        }
        None => {
            let chat = laravel::config()
                .section::<crate::config::services::Telegram>()
                .ops_chat
                .clone()
                .ok_or_else(|| laravel::abort_with(404, "TELEGRAM_OPS_CHAT is not set"))?;
            telegram::deliver_direct(&chat, &message).await?;
            chat
        }
    };

    console.success(format!("Sent to {chat}."));

    Ok(())
}

/// Exit non-zero unless this container's server answers its health check...
#[command("health")]
async fn health(console: &mut Console) -> laravel::Result<()> {
    let port = laravel::config().section::<laravel::config::server::Server>().port;
    let app_url = laravel::config().app.url.to_string();
    let host = app_url
        .split("://")
        .nth(1)
        .unwrap_or(&app_url)
        .split('/')
        .next()
        .unwrap_or("localhost")
        .to_owned();

    let response = client::get(format!("http://127.0.0.1:{port}/up"))
        .header("host", host)
        .timeout(Duration::from_secs(3))
        .await
        .map_err(|_| laravel::abort_with(503, "the server is not answering"))?;

    if !response.status().is_success() {
        return Err(laravel::abort_with(
            503,
            format!("the health check answered {}", response.status()),
        ));
    }

    console.line("ok");

    Ok(())
}

/// Run the scheduler at the start of every minute, for containers without cron...
#[command("schedule:loop")]
async fn schedule_loop(console: &mut Console) -> laravel::Result<()> {
    let binary = std::env::current_exe()?;
    let mut terminate = tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate())?;
    console.info("Running the schedule every minute.");

    loop {
        let status = tokio::process::Command::new(&binary)
            .arg("schedule:run")
            .status()
            .await?;

        if !status.success() {
            tracing::warn!(%status, "schedule:run did not finish cleanly");
        }

        let second = u64::try_from(laravel::now().second()).unwrap_or(0);

        tokio::select! {
            _ = tokio::time::sleep(Duration::from_secs(60 - second.min(59))) => {}
            _ = terminate.recv() => return Ok(()),
            _ = tokio::signal::ctrl_c() => return Ok(()),
        }
    }
}
