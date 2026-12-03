package commands

import (
	"context"

	"go.laravel.com/schedule"
)

func Schedule(ctx context.Context, s *schedule.Schedule) {
	s.Command("invitations:prune").Daily()
	s.Command("tasks:digest").Hourly()
}
