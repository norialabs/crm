mod demo;

use laravel::console::{Console, command};
use laravel::prelude::*;
use laravel::schedule::{self, Schedule};

use crate::models::{Invitation, Workspace};
use crate::tenancy;

#[schedule::tasks]
fn schedule(schedule: &mut Schedule) {
    schedule.command("invitations:prune").daily();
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
