package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/web"

	"app/ai"
	"app/events"
	"app/handlers/accounts"
	"app/handlers/activities"
	"app/handlers/deals"
	"app/models"
	"app/tenancy"
	"app/tools"
)

var ErrDecided = errors.New("this change was already dealt with")

type Reply struct {
	Answer  string   `json:"answer"`
	Actions []Action `json:"actions"`
}

type Action struct {
	ID       uuid.UUID           `json:"id"`
	Tool     string              `json:"tool"`
	Summary  string              `json:"summary"`
	Status   models.ActionStatus `json:"status"`
	Path     *string             `json:"path"`
	Undoable bool                `json:"undoable"`
	Error    *string             `json:"error"`
	Created  time.Time           `json:"created_at"`
}

func View(action models.AgentAction) Action {
	view := Action{
		ID: action.ID, Tool: action.Tool, Summary: action.Summary, Status: action.Status,
		Error: action.Error, Created: action.CreatedAt,
		Undoable: action.Status == models.ActionApplied && undoable(action),
	}
	if action.Entity != nil && action.RecordID != nil && action.Status != models.ActionUndone && action.Entity.Linkable() {
		path := "/" + action.Entity.Table() + "/" + action.RecordID.String()
		view.Path = &path
	}

	return view
}

func Converse(ctx context.Context, tenant tenancy.Tenant, user models.User, question string, history []ai.Turn) (Reply, error) {
	workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
	if err != nil {
		return Reply{}, err
	}

	var taken []models.AgentAction
	answer, err := ai.Converse(ctx, ai.Call{
		WorkspaceID: tenant.WorkspaceID,
		UserID:      &tenant.UserID,
		Feature:     "ask",
		System:      instructions(ctx, tenant, user),
		Prompt:      question,
	}, history, toolbox(tenant, workspace, &taken))
	if err != nil {
		return Reply{}, err
	}

	if len(taken) > 0 && answer.Model != "" {
		ids := make([]uuid.UUID, 0, len(taken))
		for _, action := range taken {
			ids = append(ids, action.ID)
		}
		_ = tenant.Scope(ctx, func(ctx context.Context) error {
			_, err := model.Query[models.AgentAction]().
				WhereEq("workspace_id", tenant.WorkspaceID).
				WhereIn("id", ids).
				Update(ctx, db.Values{"model": answer.Model})
			return err
		})
	}

	views := make([]Action, 0, len(taken))
	for _, action := range taken {
		views = append(views, View(action))
	}

	return Reply{Answer: answer.Text, Actions: views}, nil
}

func instructions(ctx context.Context, tenant tenancy.Tenant, user models.User) string {
	zone, err := time.LoadLocation(tenant.Timezone)
	if err != nil {
		zone = time.UTC
	}
	now := date.Now(ctx).In(zone)

	return fmt.Sprintf(`You are the assistant inside the %s workspace of a CRM, working for %s (%s). It is %s, %s.
Use the tools to look things up and to make changes. Look things up rather than guessing, and never invent an id: find records with search_crm or list_deals first.
Amounts are in %s. Dates for tools are YYYY-MM-DD and times are workspace local, YYYY-MM-DDTHH:MM.
Some changes wait for the person to confirm them. When a tool answers that a change is waiting for confirmation, it has not happened yet: say in one line what you proposed and do not propose it again.
When a later change needs the id of a record that is still waiting for confirmation, propose the first change only and say you will carry on once it is confirmed.
When you mention a record, link it as a markdown link with the path the tools return, like [Acme renewal](/deals/ID).
Keep answers short: a sentence or two, or a short list.`,
		tenant.Name, user.Name, tenant.Role, now.Format("Monday 2 January 2006, 15:04"), tenant.Timezone, tenant.Currency)
}

func toolbox(tenant tenancy.Tenant, workspace models.Workspace, taken *[]models.AgentAction) []ai.Tool {
	available := tools.Catalog(tenant)
	box := make([]ai.Tool, 0, len(available))
	for _, entry := range available {
		box = append(box, ai.Tool{
			Name: entry.Name, Description: entry.Description, Parameters: entry.InputSchema,
			Run: func(ctx context.Context, arguments json.RawMessage) (any, error) {
				if !entry.Writes() {
					return tools.Run(ctx, tenant, entry.Name, arguments)
				}

				action, err := propose(ctx, tenant, entry, arguments)
				if err != nil {
					return nil, err
				}
				if autonomous(workspace, entry.Effect) {
					action, err = apply(ctx, tenant, action, tenant.UserID)
					if err != nil {
						return nil, err
					}
				}
				*taken = append(*taken, action)

				return outcome(action), nil
			},
		})
	}

	return box
}

func autonomous(workspace models.Workspace, effect tools.Effect) bool {
	switch effect {
	case tools.Change:
		return workspace.AIAppliesChanges
	case tools.External:
		return workspace.AISendsMessages
	}

	return true
}

func outcome(action models.AgentAction) map[string]any {
	switch action.Status {
	case models.ActionProposed:
		return map[string]any{"status": "waiting for the person to confirm", "proposed": action.Summary}
	case models.ActionFailed:
		return map[string]any{"status": "failed", "error": action.Error}
	}

	result := map[string]any{"status": "done", "done": action.Summary}
	if view := View(action); view.Path != nil {
		result["id"], result["path"] = action.RecordID, *view.Path
	}

	return result
}

func propose(ctx context.Context, tenant tenancy.Tenant, entry tools.Tool, arguments json.RawMessage) (models.AgentAction, error) {
	if len(arguments) == 0 || string(arguments) == "null" {
		arguments = json.RawMessage("{}")
	}
	var fields map[string]any
	if err := json.Unmarshal(arguments, &fields); err != nil {
		return models.AgentAction{}, fmt.Errorf("the arguments don't fit this tool: %w", err)
	}

	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.AgentAction, error) {
		action := models.AgentAction{
			WorkspaceID: tenant.WorkspaceID,
			RequesterID: tenant.UserID,
			Tool:        entry.Name,
			Arguments:   db.JSON[json.RawMessage]{V: arguments},
			Summary:     summarize(ctx, tenant, entry, fields),
			Status:      models.ActionProposed,
		}
		entity, recordID := subject(entry.Name, fields)
		action.Entity, action.RecordID = entity, recordID

		return action, model.Create(ctx, &action)
	})
}

func Find(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.AgentAction, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.AgentAction, error) {
		action, err := model.Query[models.AgentAction]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("id", id).
			First(ctx)
		if db.IsNotFound(err) || err == nil && action.RequesterID != tenant.UserID && !tenant.Role.CanManageWorkspace() {
			return action, &web.Error{Status: http.StatusNotFound}
		}

		return action, err
	})
}

func Pending(ctx context.Context, tenant tenancy.Tenant) ([]models.AgentAction, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]models.AgentAction, error) {
		return model.Query[models.AgentAction]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("requester_id", tenant.UserID).
			WhereEq("status", models.ActionProposed).
			OrderByDesc("created_at").
			OrderByDesc("id").
			Limit(200).
			Get(ctx)
	})
}

func Apply(ctx context.Context, tenant tenancy.Tenant, action models.AgentAction) (models.AgentAction, error) {
	if action.Status != models.ActionProposed {
		return action, ErrDecided
	}

	return apply(ctx, tenant, action, tenant.UserID)
}

func apply(ctx context.Context, tenant tenancy.Tenant, action models.AgentAction, deciderID uuid.UUID) (models.AgentAction, error) {
	acting := events.As(ctx, &tenant.UserID, events.SourceAI)
	previous := before(acting, tenant, action)

	result, runErr := tools.Run(acting, tenant, action.Tool, action.Arguments.V)

	now := date.Now(ctx)
	values := db.Values{"decider_id": deciderID, "decided_at": now}
	if runErr != nil {
		message := tools.Describe(runErr)
		values["status"], values["error"] = models.ActionFailed, clip(message, 1024)
	} else {
		values["status"] = models.ActionApplied
		if entity, recordID := created(action.Tool, result); recordID != nil {
			values["entity"], values["record_id"] = entity, *recordID
		}
		if previous != nil {
			values["previous_value"] = *previous
		}
	}

	err := tenant.Scope(ctx, func(ctx context.Context) error {
		return model.Update(ctx, &action, values)
	})

	return action, err
}

func Dismiss(ctx context.Context, tenant tenancy.Tenant, action models.AgentAction) (models.AgentAction, error) {
	if action.Status != models.ActionProposed {
		return action, ErrDecided
	}

	err := tenant.Scope(ctx, func(ctx context.Context) error {
		return model.Update(ctx, &action, db.Values{
			"status": models.ActionDismissed, "decider_id": tenant.UserID, "decided_at": date.Now(ctx),
		})
	})

	return action, err
}

func Undo(ctx context.Context, tenant tenancy.Tenant, action models.AgentAction) (models.AgentAction, error) {
	if action.Status != models.ActionApplied || !undoable(action) {
		return action, ErrDecided
	}

	acting := events.As(ctx, &tenant.UserID, events.SourceAI)
	id := *action.RecordID
	var err error
	switch action.Tool {
	case "create_deal":
		err = deals.Remove(acting, tenant, id)
	case "create_organization":
		err = accounts.RemoveOrganization(acting, tenant, id)
	case "create_contact":
		err = accounts.RemoveContact(acting, tenant, id)
	case "log_activity", "create_task":
		err = activities.Remove(acting, tenant, id)
	case "close_deal":
		_, err = deals.Reopen(acting, tenant, id)
	case "move_deal":
		var stageID uuid.UUID
		if stageID, err = uuid.Parse(*action.Previous); err == nil {
			_, err = deals.Move(acting, tenant, id, stageID)
		}
	}
	if err != nil {
		return action, err
	}

	err = tenant.Scope(ctx, func(ctx context.Context) error {
		return model.Update(ctx, &action, db.Values{"status": models.ActionUndone})
	})

	return action, err
}

func undoable(action models.AgentAction) bool {
	if action.RecordID == nil {
		return false
	}
	switch action.Tool {
	case "create_deal", "create_organization", "create_contact", "log_activity", "create_task", "close_deal":
		return true
	case "move_deal":
		return action.Previous != nil
	}

	return false
}

func before(ctx context.Context, tenant tenancy.Tenant, action models.AgentAction) *string {
	if action.Tool != "move_deal" || action.RecordID == nil {
		return nil
	}
	deal, err := deals.Find(ctx, tenant, *action.RecordID)
	if err != nil {
		return nil
	}
	stage := deal.PipelineStageID.String()

	return &stage
}

var creates = map[string]models.Entity{
	"create_deal":         models.EntityDeal,
	"create_organization": models.EntityOrganization,
	"create_contact":      models.EntityContact,
	"log_activity":        models.EntityActivity,
	"create_task":         models.EntityActivity,
}

func created(tool string, result any) (*models.Entity, *uuid.UUID) {
	entity, ok := creates[tool]
	if !ok {
		return nil, nil
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil, nil
	}
	var made struct {
		ID uuid.UUID `json:"id"`
	}
	if json.Unmarshal(encoded, &made) != nil || made.ID == (uuid.UUID{}) {
		return nil, nil
	}

	return &entity, &made.ID
}

func subject(tool string, fields map[string]any) (*models.Entity, *uuid.UUID) {
	pick := func(entity models.Entity, key string) (*models.Entity, *uuid.UUID) {
		raw, _ := fields[key].(string)
		id, err := uuid.Parse(raw)
		if err != nil {
			return nil, nil
		}
		return &entity, &id
	}

	switch tool {
	case "move_deal", "close_deal", "add_deal_product", "draft_quote":
		return pick(models.EntityDeal, "deal_id")
	case "complete_task", "update_task":
		return pick(models.EntityActivity, "task_id")
	case "send_message", "restore_record":
		entity := models.Entity(fmt.Sprint(fields["entity"]))
		if entity.Linkable() {
			return pick(entity, "id")
		}
	}

	return nil, nil
}

var shown = []string{
	"title", "name", "first_name", "last_name", "subject", "stage", "outcome", "status", "value", "quantity",
	"due", "expected_close_on", "channel", "email", "phone", "job_title", "website", "city", "lost_reason", "body", "message", "archived",
}

var named = map[string]struct{ table, label string }{
	"deal_id":         {"deals", "title"},
	"organization_id": {"organizations", "name"},
	"contact_id":      {"contacts", "trim(first_name || ' ' || coalesce(last_name, ''))"},
	"partner_id":      {"partners", "name"},
	"product_id":      {"products", "name"},
	"task_id":         {"activities", "subject"},
}

func summarize(ctx context.Context, tenant tenancy.Tenant, entry tools.Tool, fields map[string]any) string {
	var parts []string
	for key, source := range named {
		raw, _ := fields[key].(string)
		if label := lookup(ctx, tenant, source.table, source.label, raw); label != "" {
			parts = append(parts, label)
		}
	}
	if entity, _ := fields["entity"].(string); entity != "" {
		raw, _ := fields["id"].(string)
		if source, ok := named[entity+"_id"]; ok {
			if label := lookup(ctx, tenant, source.table, source.label, raw); label != "" {
				parts = append(parts, label)
			}
		}
	}
	slices.Sort(parts)
	for _, key := range shown {
		value, ok := fields[key]
		if !ok || value == nil || fmt.Sprint(value) == "" {
			continue
		}
		parts = append(parts, strings.ReplaceAll(key, "_", " ")+": "+clip(fmt.Sprint(value), 120))
	}
	if len(parts) == 0 {
		return entry.Title
	}

	return clip(entry.Title+" - "+strings.Join(parts, ", "), 512)
}

func lookup(ctx context.Context, tenant tenancy.Tenant, table, label, raw string) string {
	id, err := uuid.Parse(raw)
	if err != nil {
		return ""
	}
	found, err := db.Select[string](ctx, "SELECT "+label+" FROM "+table+" WHERE workspace_id = ? AND id = ?", tenant.WorkspaceID, id)
	if err != nil || len(found) == 0 {
		return ""
	}

	return found[0]
}

func clip(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}

	return string(runes[:limit-3]) + "..."
}
