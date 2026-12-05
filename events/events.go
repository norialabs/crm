package events

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/event"
	"go.laravel.com/model"

	"app/models"
)

type Source string

const (
	SourceWeb        Source = "web"
	SourceAPI        Source = "api"
	SourceMCP        Source = "mcp"
	SourceImport     Source = "import"
	SourceAutomation Source = "automation"
	SourceAI         Source = "ai"
	SourcePortal     Source = "portal"
	SourceSync       Source = "sync"
	SourceSystem     Source = "system"
	SourcePublic     Source = "public"
)

type Change struct {
	Field  string  `json:"field"`
	Before *string `json:"before"`
	After  *string `json:"after"`
}

type Happened struct {
	ID          uuid.UUID     `json:"id"`
	WorkspaceID uuid.UUID     `json:"workspace_id"`
	Type        string        `json:"type"`
	Entity      models.Entity `json:"entity"`
	RecordID    uuid.UUID     `json:"record_id"`
	ActorID     *uuid.UUID    `json:"actor_id"`
	Source      Source        `json:"source"`
	Changes     []Change      `json:"changes"`
	OccurredAt  time.Time     `json:"occurred_at"`
}

func (h Happened) Changed(field string) bool {
	return slices.ContainsFunc(h.Changes, func(change Change) bool { return change.Field == field })
}

type actorKey struct{}

type actor struct {
	userID *uuid.UUID
	source Source
}

func As(ctx context.Context, userID *uuid.UUID, source Source) context.Context {
	return context.WithValue(ctx, actorKey{}, actor{userID: userID, source: source})
}

func Actor(ctx context.Context) (*uuid.UUID, Source) {
	current, ok := ctx.Value(actorKey{}).(actor)
	if !ok {
		return nil, SourceSystem
	}

	return current.userID, current.source
}

func Record(ctx context.Context, workspaceID uuid.UUID, entity models.Entity, recordID uuid.UUID, kind string, changes ...Change) error {
	return RecordType(ctx, workspaceID, entity, recordID, string(entity)+"."+kind, changes...)
}

func RecordType(ctx context.Context, workspaceID uuid.UUID, entity models.Entity, recordID uuid.UUID, eventType string, changes ...Change) error {
	actorID, source := Actor(ctx)
	happened := Happened{
		WorkspaceID: workspaceID,
		Type:        eventType,
		Entity:      entity,
		RecordID:    recordID,
		ActorID:     actorID,
		Source:      source,
		Changes:     changes,
		OccurredAt:  date.Now(ctx),
	}

	recorded := models.RecordEvent{
		WorkspaceID: workspaceID,
		Entity:      entity,
		RecordID:    recordID,
		Type:        happened.Type,
		ActorID:     actorID,
		Source:      string(source),
		OccurredAt:  happened.OccurredAt,
	}
	if err := model.Create(ctx, &recorded); err != nil {
		return fmt.Errorf("record %s: %w", happened.Type, err)
	}
	happened.ID = recorded.ID

	if len(changes) > 0 {
		rows := make([]models.RecordEventChange, 0, len(changes))
		for _, change := range changes {
			rows = append(rows, models.RecordEventChange{
				WorkspaceID:   workspaceID,
				RecordEventID: recorded.ID,
				Field:         change.Field,
				BeforeValue:   clip(change.Before),
				AfterValue:    clip(change.After),
			})
		}
		if err := model.InsertMany(ctx, rows); err != nil {
			return fmt.Errorf("record %s changes: %w", happened.Type, err)
		}
	}

	return event.Dispatch(ctx, happened)
}

func Created(ctx context.Context, workspaceID uuid.UUID, entity models.Entity, recordID uuid.UUID) error {
	return Record(ctx, workspaceID, entity, recordID, "created")
}

func Updated(ctx context.Context, workspaceID uuid.UUID, entity models.Entity, recordID uuid.UUID, before, after any) error {
	changes := Diff(before, after)
	if len(changes) == 0 {
		return nil
	}

	return Record(ctx, workspaceID, entity, recordID, "updated", changes...)
}

func Deleted(ctx context.Context, workspaceID uuid.UUID, entity models.Entity, recordID uuid.UUID) error {
	return Record(ctx, workspaceID, entity, recordID, "deleted")
}

var ignoredFields = []string{"id", "workspace_id", "created_at", "updated_at", "deleted_at", "import_id"}

func Diff(before, after any) []Change {
	old, current := flatten(before), flatten(after)

	fields := make([]string, 0, len(current))
	for field := range current {
		if !slices.Contains(ignoredFields, field) {
			fields = append(fields, field)
		}
	}
	slices.Sort(fields)

	var changes []Change
	for _, field := range fields {
		was, is := old[field], current[field]
		if equal(was, is) {
			continue
		}
		changes = append(changes, Change{Field: field, Before: was, After: is})
	}

	return changes
}

func Value(value any) *string {
	if value == nil {
		return nil
	}
	text := fmt.Sprint(value)

	return &text
}

func flatten(record any) map[string]*string {
	encoded, err := json.Marshal(record)
	if err != nil {
		return nil
	}

	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	var fields map[string]any
	if err := decoder.Decode(&fields); err != nil {
		return nil
	}

	flat := make(map[string]*string, len(fields))
	for field, value := range fields {
		switch typed := value.(type) {
		case map[string]any, []any:
			continue
		case nil:
			flat[field] = nil
		case string:
			flat[field] = &typed
		default:
			text := fmt.Sprint(typed)
			flat[field] = &text
		}
	}

	return flat
}

func equal(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}

	return *a == *b
}

func clip(value *string) *string {
	if value == nil || len(*value) <= 4000 {
		return value
	}
	clipped := strings.ToValidUTF8((*value)[:4000], "")

	return &clipped
}
