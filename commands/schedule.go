package commands

import (
	"context"

	"go.laravel.com/schedule"

	"app/actions"
	"app/agents"
	"app/ai"
	"app/automations"
	"app/jobs"
	"app/notifications"
	"app/prospecting"
	"app/services"
)

func Schedule(ctx context.Context, s *schedule.Schedule) {
	s.Command("invitations:prune").Daily()
	s.Command("tasks:digest").Hourly()
	s.Command("workflow:recover").EveryFiveMinutes()
	s.Command("workflow:prune").Daily()
	s.Call("mailboxes:sync", jobs.QueueMailboxSyncs).EveryFiveMinutes().WithoutOverlapping()
	s.Call("records:stalled", automations.DetectStalled).EveryFifteenMinutes().WithoutOverlapping()
	s.Call("deals:health", ai.ScoreDeals).DailyAt("04:30").WithoutOverlapping()
	s.Call("records:score", actions.ScoreRecords).DailyAt("04:00").WithoutOverlapping()
	s.Call("search:embed", ai.EmbedChanged).EveryFiveMinutes().WithoutOverlapping()
	s.Call("outreach:expire", prospecting.EnsureExpiryRuns).Hourly().WithoutOverlapping()
	s.Call("outreach:discover", prospecting.QueueDiscovery).Hourly().WithoutOverlapping()
	s.Call("knowledge:refresh", ai.RefreshKnowledge).EveryFifteenMinutes().WithoutOverlapping()
	s.Call("agents:run", agents.RunDue).EveryFiveMinutes().WithoutOverlapping()
	s.Call("meetings:prep", agents.PrepareMeetings).EveryFiveMinutes().WithoutOverlapping()
	s.Call("messages:retention", actions.PurgeMessages).DailyAt("03:30").WithoutOverlapping()
	s.Call("workspaces:purge", actions.PurgeDueWorkspaces).DailyAt("02:30").WithoutOverlapping()
	s.Call("billing:enforce", actions.EnforceBillingLifecycle).Hourly().WithoutOverlapping()
	s.Call("notifications:prune", notifications.PruneNotifications).DailyAt("02:45").WithoutOverlapping()
	s.Call("status:probe", services.RecordStatusSample).EveryMinute().WithoutOverlapping()
	s.Call("status:prune", services.PruneStatusSamples).DailyAt("02:50").WithoutOverlapping()
}
