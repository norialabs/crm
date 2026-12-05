package agents

import (
	"context"
	"slices"
	"time"
	"uuid"

	"go.laravel.com/cache"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/queue"

	"app/ai"
	"app/events"
	"app/models"
	"app/tenancy"
)

func QueueEvent(ctx context.Context, happened events.Happened) error {
	if happened.Source == events.SourceAI || happened.Source == events.SourceAutomation ||
		!slices.Contains(models.AgentEventTriggers, happened.Type) {
		return nil
	}
	ctx = tenancy.Without(ctx)
	ids, err := tenancy.RunValue(ctx, happened.WorkspaceID, func(ctx context.Context) ([]uuid.UUID, error) {
		return db.Select[uuid.UUID](ctx, `SELECT id FROM agents WHERE workspace_id = ? AND event_trigger = ?
            AND enabled AND kind = 'custom' AND deleted_at IS NULL ORDER BY id`, happened.WorkspaceID, happened.Type)
	})
	if err != nil {
		return err
	}
	happened.Changes = nil
	for _, id := range ids {
		if _, err := queue.Dispatch(ctx, EventJob{AgentID: id, Event: happened}); err != nil {
			return err
		}
	}
	return nil
}

type EventJob struct {
	AgentID uuid.UUID       `json:"agent_id"`
	Event   events.Happened `json:"event"`
}

func (EventJob) JobName() string { return "agents.event" }

func (j EventJob) Handle(ctx context.Context) error {
	ctx = tenancy.Without(ctx)
	workspace, err := model.Find[models.Workspace](ctx, j.Event.WorkspaceID)
	if db.IsNotFound(err) || (err == nil && !workspace.Available()) {
		return nil
	}
	if err != nil {
		return err
	}
	agent, err := tenancy.RunValue(ctx, workspace.ID, func(ctx context.Context) (models.Agent, error) {
		return model.Query[models.Agent]().WhereEq("workspace_id", workspace.ID).WhereEq("id", j.AgentID).
			WhereEq("kind", models.AgentCustom).WhereEq("enabled", true).
			WhereEq("event_trigger", j.Event.Type).Scope(models.LiveAgents).First(ctx)
	})
	if db.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	key := "agent:event:" + workspace.ID.String() + ":" + j.AgentID.String() + ":" + j.Event.ID.String()
	fresh, err := cache.Add(ctx, key, true, 7*24*time.Hour)
	if err != nil || !fresh {
		return err
	}
	if err := ai.Ready(ctx, workspace.ID); err != nil {
		return finish(ctx, workspace, agent, nil, models.RunSkipped, "", err, 0, 0)
	}
	return runCustom(ctx, workspace, agent, &j.Event)
}
