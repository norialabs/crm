package listeners

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"time"
	"uuid"

	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/queue"

	"app/agents"
	"app/ai"
	"app/automations"
	"app/events"
	"app/jobs"
	"app/models"
	"app/notifications"
	"app/prospecting"
	"app/tenancy"
)

var All = append(audits(),
	laravel.Listen(DeliverWebhooks),
	laravel.Listen(automations.Dispatch),
	laravel.Listen(ai.QueueTriage),
	laravel.Listen(agents.QueueReplyReview),
	laravel.Listen(agents.QueueWhatsAppReply),
	laravel.Listen(prospecting.IncomingReply),
	laravel.Listen(agents.QueueCapture),
	laravel.Listen(agents.QueueEvent),
	laravel.Listen(QueueCalendarPush),
	laravel.Listen(NotifyPeople),
)

func NotifyPeople(ctx context.Context, e events.Happened) error {
	switch e.Type {
	case "deal.rotting":
		notifications.Settle(ctx, notifications.DealStalled(ctx, e.WorkspaceID, e.RecordID))
	case "activity.overdue":
		notifications.Settle(ctx, notifications.TaskOverdue(ctx, e.WorkspaceID, e.RecordID))
	}

	return nil
}

var calendarFields = []string{"subject", "body", "due_at", "ends_at", "invite_contact", "contact_id", "kind", "deleted_at", "assignee_id"}

func QueueCalendarPush(ctx context.Context, e events.Happened) error {
	if e.Entity != models.EntityActivity || e.Source == events.SourceSync {
		return nil
	}
	if e.Type != "activity.created" && !slices.ContainsFunc(calendarFields, e.Changed) {
		return nil
	}

	_, err := queue.Dispatch(ctx, jobs.PushMeeting{WorkspaceID: e.WorkspaceID, ActivityID: e.RecordID})

	return err
}

type webhookPayload struct {
	ID         uuid.UUID       `json:"id"`
	Type       string          `json:"type"`
	OccurredAt time.Time       `json:"occurred_at"`
	Workspace  uuid.UUID       `json:"workspace_id"`
	Entity     models.Entity   `json:"entity"`
	RecordID   uuid.UUID       `json:"record_id"`
	ActorID    *uuid.UUID      `json:"actor_id"`
	Source     events.Source   `json:"source"`
	Changes    []events.Change `json:"changes"`
	Data       json.RawMessage `json:"data"`
}

func DeliverWebhooks(ctx context.Context, e events.Happened) error {
	ctx = tenancy.Without(ctx)

	return tenancy.Run(ctx, e.WorkspaceID, func(ctx context.Context) error {
		endpoints, err := model.Query[models.WebhookEndpoint]().
			WhereEq("workspace_id", e.WorkspaceID).
			Scope(models.LiveWebhooks).
			WhereNull("disabled_at").
			Get(ctx)
		if err != nil || len(endpoints) == 0 {
			return err
		}

		wanted := endpoints[:0]
		for _, endpoint := range endpoints {
			if endpoint.Wants(e.Type) {
				wanted = append(wanted, endpoint)
			}
		}
		if len(wanted) == 0 {
			return nil
		}

		data := json.RawMessage("null")
		if e.Entity != models.EntityMember && e.Entity != models.EntityWorkspace {
			row, err := db.SelectOne[string](ctx,
				"SELECT row_to_json(t)::text FROM "+e.Entity.Table()+" t WHERE workspace_id = ? AND id = ?", e.WorkspaceID, e.RecordID)
			if err == nil {
				data = json.RawMessage(row)
			} else if !db.IsNotFound(err) {
				return err
			}
		}

		changes := e.Changes
		if changes == nil {
			changes = []events.Change{}
		}
		payload, err := json.Marshal(webhookPayload{
			ID: e.ID, Type: e.Type, OccurredAt: e.OccurredAt, Workspace: e.WorkspaceID, Entity: e.Entity,
			RecordID: e.RecordID, ActorID: e.ActorID, Source: e.Source, Changes: changes, Data: data,
		})
		if err != nil {
			return err
		}

		for _, endpoint := range wanted {
			delivery := models.WebhookDelivery{
				WorkspaceID:       e.WorkspaceID,
				WebhookEndpointID: endpoint.ID,
				RecordEventID:     e.ID,
				EventType:         e.Type,
				Payload:           string(payload),
			}
			if err := model.Create(ctx, &delivery); err != nil {
				return err
			}
			if _, err := queue.Dispatch(ctx, jobs.DeliverWebhook{WorkspaceID: e.WorkspaceID, DeliveryID: delivery.ID}); err != nil {
				return err
			}
		}

		return nil
	})
}

func audits() []laravel.Listener {
	return slices.Concat(
		audit(models.EntityDeal, func(m models.Deal) (uuid.UUID, uuid.UUID) { return m.WorkspaceID, m.ID }, dealKind),
		auditAs(models.EntityDeal, "line", func(m models.DealProduct) (uuid.UUID, uuid.UUID) { return m.WorkspaceID, m.DealID }),
		audit(models.EntityCompany, func(m models.Company) (uuid.UUID, uuid.UUID) { return m.WorkspaceID, m.ID }, lifecycleKind),
		audit(models.EntityContact, func(m models.Contact) (uuid.UUID, uuid.UUID) { return m.WorkspaceID, m.ID }, lifecycleKind),
		audit(models.EntityPartner, func(m models.Partner) (uuid.UUID, uuid.UUID) { return m.WorkspaceID, m.ID }, lifecycleKind),
		auditAs(models.EntityPartner, "product", func(m models.PartnerProduct) (uuid.UUID, uuid.UUID) { return m.WorkspaceID, m.PartnerID }),
		audit(models.EntityProduct, func(m models.Product) (uuid.UUID, uuid.UUID) { return m.WorkspaceID, m.ID }, archiveKind),
		audit(models.EntityActivity, func(m models.Activity) (uuid.UUID, uuid.UUID) { return m.WorkspaceID, m.ID }, activityKind),
		audit(models.EntityCommission, func(m models.Commission) (uuid.UUID, uuid.UUID) { return m.WorkspaceID, m.ID }, commissionKind),
		audit(models.EntityPipeline, func(m models.Pipeline) (uuid.UUID, uuid.UUID) { return m.WorkspaceID, m.ID }, archiveKind),
		auditAs(models.EntityPipeline, "stage", func(m models.PipelineStage) (uuid.UUID, uuid.UUID) { return m.WorkspaceID, m.PipelineID }),
		audit(models.EntityMember, func(m models.Membership) (uuid.UUID, uuid.UUID) { return m.WorkspaceID, m.UserID }, lifecycleKind),
		audit(models.EntityQuote, func(m models.Quote) (uuid.UUID, uuid.UUID) { return m.WorkspaceID, m.ID }, quoteKind),
		audit(models.EntityTeam, func(m models.Team) (uuid.UUID, uuid.UUID) { return m.WorkspaceID, m.ID }, lifecycleKind),
		audit(models.EntityAutomation, func(m models.Automation) (uuid.UUID, uuid.UUID) { return m.WorkspaceID, m.ID }, lifecycleKind),
		audit(models.EntitySequence, func(m models.Sequence) (uuid.UUID, uuid.UUID) { return m.WorkspaceID, m.ID }, lifecycleKind),
	)
}

type kindOf func(changes []events.Change) string

func audit[T any](entity models.Entity, key func(T) (uuid.UUID, uuid.UUID), kind kindOf) []laravel.Listener {
	return []laravel.Listener{
		laravel.ListenAtDispatch(func(ctx context.Context, e model.Created[T]) error {
			workspaceID, id := key(e.Model)

			return events.Record(ctx, workspaceID, entity, id, "created")
		}),
		laravel.ListenAtDispatch(func(ctx context.Context, e model.Updated[T]) error {
			changes := meaningful(e.Changes)
			if len(changes) == 0 {
				return nil
			}
			workspaceID, id := key(e.Model)

			return events.Record(ctx, workspaceID, entity, id, kind(changes), changes...)
		}),
	}
}

func auditAs[T any](entity models.Entity, part string, key func(T) (uuid.UUID, uuid.UUID)) []laravel.Listener {
	return []laravel.Listener{
		laravel.ListenAtDispatch(func(ctx context.Context, e model.Created[T]) error {
			workspaceID, id := key(e.Model)

			return events.Record(ctx, workspaceID, entity, id, part+"_added", snapshot(e.Model)...)
		}),
		laravel.ListenAtDispatch(func(ctx context.Context, e model.Updated[T]) error {
			changes := meaningful(e.Changes)
			if len(changes) == 0 {
				return nil
			}
			workspaceID, id := key(e.Model)
			kind := part + "_changed"
			if becameSet(changes, "deleted_at") || becameSet(changes, "archived_at") {
				kind = part + "_removed"
			}

			return events.Record(ctx, workspaceID, entity, id, kind, changes...)
		}),
	}
}

func dealKind(changes []events.Change) string {
	if kind := lifecycleKind(changes); kind != "updated" {
		return kind
	}
	if status, ok := find(changes, "status"); ok && status.After != nil {
		switch models.DealStatus(*status.After) {
		case models.DealWon:
			return "won"
		case models.DealLost:
			return "lost"
		case models.DealOpen:
			return "reopened"
		}
	}
	if _, ok := find(changes, "pipeline_stage_id"); ok {
		return "stage_changed"
	}
	if _, ok := find(changes, "owner_id"); ok {
		return "reassigned"
	}

	return "updated"
}

func lifecycleKind(changes []events.Change) string {
	if becameSet(changes, "deleted_at") {
		return "deleted"
	}
	if becameCleared(changes, "deleted_at") {
		return "restored"
	}

	return "updated"
}

func archiveKind(changes []events.Change) string {
	if becameSet(changes, "archived_at") {
		return "archived"
	}
	if becameCleared(changes, "archived_at") {
		return "restored"
	}

	return "updated"
}

func activityKind(changes []events.Change) string {
	if becameSet(changes, "completed_at") {
		return "completed"
	}
	if becameCleared(changes, "completed_at") {
		return "reopened"
	}

	return lifecycleKind(changes)
}

func quoteKind(changes []events.Change) string {
	if kind := lifecycleKind(changes); kind != "updated" {
		return kind
	}
	if status, ok := find(changes, "status"); ok && status.After != nil {
		return *status.After
	}

	return "updated"
}

func commissionKind(changes []events.Change) string {
	if status, ok := find(changes, "status"); ok && status.After != nil {
		return *status.After
	}

	return "updated"
}

var unaudited = []string{"updated_at", "created_at", "stage_entered_at", "public_token", "token_hash", "accepted_ip", "rot_alerted_at", "overdue_alerted_at", "health_score", "health_reasons", "health_checked_at"}

func meaningful(changes []model.Change) []events.Change {
	result := make([]events.Change, 0, len(changes))
	for _, change := range changes {
		if slices.Contains(unaudited, change.Column) {
			continue
		}
		result = append(result, events.Change{Field: change.Column, Before: text(change.Old), After: text(change.New)})
	}

	return result
}

func snapshot(record any) []events.Change {
	return events.Diff(nil, record)
}

func find(changes []events.Change, field string) (events.Change, bool) {
	for _, change := range changes {
		if change.Field == field {
			return change, true
		}
	}

	return events.Change{}, false
}

func becameSet(changes []events.Change, field string) bool {
	change, ok := find(changes, field)

	return ok && change.Before == nil && change.After != nil
}

func becameCleared(changes []events.Change, field string) bool {
	change, ok := find(changes, field)

	return ok && change.Before != nil && change.After == nil
}

func text(value any) *string {
	reflected := reflect.ValueOf(value)
	if !reflected.IsValid() {
		return nil
	}
	if reflected.Kind() == reflect.Pointer {
		if reflected.IsNil() {
			return nil
		}
		value = reflected.Elem().Interface()
	}

	var formatted string
	switch typed := value.(type) {
	case time.Time:
		formatted = typed.UTC().Format(time.RFC3339)
	case fmt.Stringer:
		formatted = typed.String()
	default:
		formatted = fmt.Sprint(typed)
	}

	return &formatted
}
