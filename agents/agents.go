package agents

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/cache"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/queue"
	"go.laravel.com/tracing"
	"go.laravel.com/web"
	"go.opentelemetry.io/otel/attribute"

	"app/actions"
	"app/ai"
	"app/automations"
	"app/channels"
	"app/events"
	"app/handlers/accounts"
	"app/handlers/activities"
	"app/handlers/deals"
	"app/handlers/messages"
	"app/handlers/records"
	"app/models"
	"app/notifications"
	"app/telegram"
	"app/tenancy"
	"app/tools"
)

var (
	ErrDecided = errors.New("this change was already dealt with")
	ErrChanged = errors.New("the record changed after the assistant's change, so undoing it would overwrite newer edits")
)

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
		Undoable: action.Status == models.ActionApplied && undoable(action) && action.Applied != nil,
	}
	if action.Entity != nil && action.RecordID != nil && action.Status != models.ActionUndone && action.Entity.Attachable() {
		path := "/" + action.Entity.Path() + "/" + action.RecordID.String()
		view.Path = &path
	}

	return view
}

func Converse(ctx context.Context, tenant tenancy.Tenant, user models.User, question string, history []ai.Turn) (Reply, error) {
	ctx, span := tracing.Start(ctx, "agents.converse", "workspace.id", tenant.WorkspaceID.String())
	defer span.End()

	workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
	if err != nil {
		return Reply{}, err
	}

	var taken []models.AgentAction
	rules := policy{changes: workspace.AIAppliesChanges, sends: workspace.AISendsMessages}
	answer, err := ai.Converse(ctx, ai.Call{
		WorkspaceID: tenant.WorkspaceID,
		UserID:      &tenant.UserID,
		Feature:     "ask",
		System:      instructions(ctx, tenant, user),
		Prompt:      question,
	}, history, toolbox(tenant, rules, &taken))
	if err != nil {
		return Reply{}, err
	}
	stamp(ctx, tenant, taken, answer.Model)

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
For products, prices, terms and policies, search_knowledge first and name the document you used.
When you mention a record, link it as a markdown link with the path the tools return, like [Acme renewal](/deals/ID).
Keep answers short: a sentence or two, or a short list.`,
		tenant.Name, user.Name, tenant.Role, now.Format("Monday 2 January 2006, 15:04"), tenant.Timezone, tenant.Currency)
}

func stamp(ctx context.Context, tenant tenancy.Tenant, taken []models.AgentAction, answeredBy string) {
	if len(taken) == 0 || answeredBy == "" {
		return
	}
	ids := make([]uuid.UUID, 0, len(taken))
	for _, action := range taken {
		ids = append(ids, action.ID)
	}
	_ = tenant.Scope(ctx, func(ctx context.Context) error {
		_, err := model.Query[models.AgentAction]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereIn("id", ids).
			Update(ctx, db.Values{"model": answeredBy})
		return err
	})
}

type policy struct {
	changes         bool
	sends           bool
	agentID         *uuid.UUID
	noOutreach      bool
	suggestChanges  bool
	suggestMessages bool
	enrollmentID    *uuid.UUID
	stepPosition    *int32
	stepID          *uuid.UUID
}

func (p policy) allows(effect tools.Effect) bool {
	switch effect {
	case tools.Change:
		return p.changes
	case tools.External:
		return p.sends
	}

	return true
}

func agentPolicy(workspace models.Workspace, agent models.Agent) policy {
	rules := policy{agentID: &agent.ID, changes: workspace.AIAppliesChanges && agent.AppliesChanges, sends: workspace.AISendsMessages && agent.AppliesChanges}
	if agent.ChangeMode != nil {
		rules.changes = workspace.AIAppliesChanges && *agent.ChangeMode == models.ApprovalDo
		rules.suggestChanges = *agent.ChangeMode == models.ApprovalSuggest
	}
	if agent.MessageMode != nil {
		rules.sends = workspace.AISendsMessages && *agent.MessageMode == models.ApprovalDo
		rules.suggestMessages = *agent.MessageMode == models.ApprovalSuggest
	}
	return rules
}

func (p policy) suggestOnly(effect tools.Effect) bool {
	return (effect == tools.Change && p.suggestChanges) || (effect == tools.External && p.suggestMessages)
}

func toolbox(tenant tenancy.Tenant, rules policy, taken *[]models.AgentAction) []ai.Tool {
	available := tools.Catalog(tenant)
	box := make([]ai.Tool, 0, len(available))
	for _, entry := range available {
		if (rules.noOutreach && entry.Effect == tools.External) || rules.suggestOnly(entry.Effect) {
			continue
		}
		box = append(box, ai.Tool{
			Name: entry.Name, Description: entry.Description, Parameters: entry.InputSchema,
			Run: func(ctx context.Context, arguments json.RawMessage) (any, error) {
				if !entry.Writes() {
					return tools.Run(ctx, tenant, entry.Name, arguments)
				}

				action, err := propose(ctx, tenant, entry, arguments, rules)
				if err != nil {
					return nil, err
				}
				if rules.allows(entry.Effect) && entry.Name != "queue_outreach" && entry.Name != "add_discovered_company" {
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

func propose(ctx context.Context, tenant tenancy.Tenant, entry tools.Tool, arguments json.RawMessage, rules policy) (models.AgentAction, error) {
	if len(arguments) == 0 || string(arguments) == "null" {
		arguments = json.RawMessage("{}")
	}
	var fields map[string]any
	if err := json.Unmarshal(arguments, &fields); err != nil {
		return models.AgentAction{}, fmt.Errorf("the arguments don't fit this tool: %w", err)
	}

	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.AgentAction, error) {
		if rules.enrollmentID != nil {
			if _, _, err := automations.Awaiting(ctx, tenant.WorkspaceID, *rules.enrollmentID, *rules.stepPosition, *rules.stepID); err != nil {
				return models.AgentAction{}, err
			}
		}
		action := models.AgentAction{
			WorkspaceID:  tenant.WorkspaceID,
			RequesterID:  tenant.UserID,
			AgentID:      rules.agentID,
			EnrollmentID: rules.enrollmentID,
			StepPosition: rules.stepPosition,
			StepID:       rules.stepID,
			Tool:         entry.Name,
			Arguments:    db.JSON[json.RawMessage]{V: arguments},
			Summary:      summarize(ctx, tenant, entry, fields),
			Status:       models.ActionProposed,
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
	return apply(ctx, tenant, action, tenant.UserID)
}

func move(ctx context.Context, tenant tenancy.Tenant, action models.AgentAction, from models.ActionStatus, values db.Values) error {
	moved, err := model.Query[models.AgentAction]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", action.ID).
		WhereEq("status", from).
		Update(ctx, values)
	if err != nil {
		return err
	}
	if moved == 0 {
		return ErrDecided
	}

	return nil
}

func moveScoped(ctx context.Context, tenant tenancy.Tenant, action models.AgentAction, from models.ActionStatus, values db.Values) error {
	return tenant.Scope(ctx, func(ctx context.Context) error {
		return move(ctx, tenant, action, from, values)
	})
}

func reload(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.AgentAction, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.AgentAction, error) {
		return model.Query[models.AgentAction]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).First(ctx)
	})
}

func apply(ctx context.Context, tenant tenancy.Tenant, action models.AgentAction, deciderID uuid.UUID) (models.AgentAction, error) {
	switch action.Tool {
	case "create_deal", "create_company", "create_contact", "log_to_timeline", "create_task",
		"close_deal", "move_deal", "update_deal", "update_company", "update_contact":
		return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.AgentAction, error) {
			if action.RecordID != nil {
				if _, err := fingerprint(ctx, tenant, action.Entity, action.RecordID, true); err != nil {
					return action, err
				}
			}
			return applyAction(ctx, tenant, action, deciderID)
		})
	}

	return applyAction(ctx, tenant, action, deciderID)
}

func applyAction(ctx context.Context, tenant tenancy.Tenant, action models.AgentAction, deciderID uuid.UUID) (models.AgentAction, error) {
	now := date.Now(ctx)
	claimed := db.Values{"status": models.ActionApplying, "decider_id": deciderID, "decided_at": now}
	execution := tenant
	acting := ctx
	err := tenant.Scope(ctx, func(ctx context.Context) error {
		if action.EnrollmentID != nil {
			if action.StepPosition == nil || action.StepID == nil {
				return automations.ErrMovedOn
			}
			enrollment, _, err := automations.Awaiting(ctx, tenant.WorkspaceID, *action.EnrollmentID, *action.StepPosition, *action.StepID)
			if err != nil {
				return err
			}
			enroller, user, err := tenancy.Member(ctx, tenant.WorkspaceID, enrollment.EnrollerID)
			if err != nil {
				return err
			}
			execution = enroller
			acting = automations.Delivery(tenancy.ActAs(acting, enroller, &user, events.SourceAI), enrollment, *action.StepID)
		}
		return move(ctx, tenant, action, models.ActionProposed, claimed)
	})
	if errors.Is(err, automations.ErrMovedOn) {
		dismissed := db.Values{"status": models.ActionDismissed, "decider_id": deciderID, "decided_at": now, "error": clip("This was not sent: "+err.Error()+".", 1024)}
		if moveErr := moveScoped(ctx, tenant, action, models.ActionProposed, dismissed); moveErr != nil && !errors.Is(moveErr, ErrDecided) {
			return action, moveErr
		}
		if action.EnrollmentID != nil && action.StepPosition != nil {
			resumeErr := automations.ResumeStepDecision(ctx, *action.EnrollmentID, *action.StepPosition,
				automations.StepDecision{Approved: false, Failure: "This was not sent: " + err.Error() + "."})
			return action, errors.Join(err, resumeErr)
		}
		return action, err
	}
	if err != nil {
		return action, err
	}

	acting = events.As(acting, &execution.UserID, events.SourceAI)
	if action.EnrollmentID == nil {
		acting = messages.WithDeliveryAttempt(acting, "agent-action-"+action.ID.String(), nil)
	}
	previous := before(acting, tenant, action)

	result, runErr := tools.Run(acting, execution, action.Tool, action.Arguments.V)

	values := db.Values{}
	failure := ""
	if runErr != nil {
		failure = clip(tools.Describe(runErr), 1024)
		values["status"], values["error"] = models.ActionFailed, failure
	} else {
		values["status"] = models.ActionApplied
		entity, recordID := action.Entity, action.RecordID
		if madeEntity, madeID := created(action.Tool, result); madeID != nil {
			entity, recordID = madeEntity, madeID
			values["entity"], values["record_id"] = *madeEntity, *madeID
		}
		if previous != nil {
			values["previous_value"] = *previous
		}
		if undoable(models.AgentAction{Tool: action.Tool, RecordID: recordID, Previous: previous}) {
			if left, err := fingerprint(ctx, tenant, entity, recordID, false); err == nil {
				values["applied_value"] = left
			}
		}
	}

	err = moveScoped(ctx, tenant, action, models.ActionApplying, values)
	if action.EnrollmentID != nil && action.StepPosition != nil {
		resumeErr := automations.ResumeStepDecision(ctx, *action.EnrollmentID, *action.StepPosition,
			automations.StepDecision{Approved: failure == "", Failure: failure})
		err = errors.Join(err, resumeErr)
	}
	if err != nil {
		return action, err
	}

	return reload(ctx, tenant, action.ID)
}

func Dismiss(ctx context.Context, tenant tenancy.Tenant, action models.AgentAction) (models.AgentAction, error) {
	err := tenant.Scope(ctx, func(ctx context.Context) error {
		if action.EnrollmentID != nil {
			if _, err := model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", tenant.WorkspaceID).
				WhereEq("id", *action.EnrollmentID).LockForUpdate().First(ctx); err != nil {
				return err
			}
		}
		if err := move(ctx, tenant, action, models.ActionProposed, db.Values{
			"status": models.ActionDismissed, "decider_id": tenant.UserID, "decided_at": date.Now(ctx),
		}); err != nil {
			return err
		}
		if action.EnrollmentID != nil && action.StepPosition != nil {
			return automations.ResumeStepDecision(ctx, *action.EnrollmentID, *action.StepPosition,
				automations.StepDecision{Approved: false})
		}
		return nil
	})
	if err != nil {
		return action, err
	}

	return reload(ctx, tenant, action.ID)
}

func Undo(ctx context.Context, tenant tenancy.Tenant, action models.AgentAction) (models.AgentAction, error) {
	if !undoable(action) {
		return action, ErrDecided
	}
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.AgentAction, error) {
		return undo(ctx, tenant, action)
	})
}

func undo(ctx context.Context, tenant tenancy.Tenant, action models.AgentAction) (models.AgentAction, error) {
	current, err := fingerprint(ctx, tenant, action.Entity, action.RecordID, true)
	if err != nil || action.Applied == nil || current != *action.Applied {
		return action, ErrChanged
	}
	if err := move(ctx, tenant, action, models.ActionApplied, db.Values{"status": models.ActionUndoing}); err != nil {
		return action, err
	}

	acting := events.As(ctx, &tenant.UserID, events.SourceAI)
	id := *action.RecordID
	switch action.Tool {
	case "create_deal":
		err = deals.Remove(acting, tenant, id)
	case "create_company":
		err = accounts.RemoveCompany(acting, tenant, id)
	case "create_contact":
		err = accounts.RemoveContact(acting, tenant, id)
	case "log_to_timeline", "create_task":
		err = activities.Remove(acting, tenant, id)
	case "close_deal":
		_, err = deals.Reopen(acting, tenant, id)
	case "move_deal":
		var stageID uuid.UUID
		if stageID, err = uuid.Parse(*action.Previous); err == nil {
			_, err = deals.Move(acting, tenant, id, stageID)
		}
	case "update_deal", "update_company", "update_contact":
		_, err = tools.Run(acting, tenant, action.Tool, json.RawMessage(*action.Previous))
	}
	if err != nil {
		return action, err
	}

	if err := moveScoped(ctx, tenant, action, models.ActionUndoing, db.Values{"status": models.ActionUndone}); err != nil {
		return action, err
	}

	return reload(ctx, tenant, action.ID)
}

var watched = map[models.Entity]string{
	models.EntityDeal: "pipeline_stage_id, title, company_id, contact_id, partner_id, owner_id, value_minor, currency, expected_close_on, " +
		"status, closed_at, lost_reason, won_reason, description, deleted_at",
	models.EntityCompany:  "name, website, email, phone, city, country, owner_id, notes, deleted_at",
	models.EntityContact:  "company_id, partner_id, first_name, last_name, job_title, email, phone, owner_id, notes, deleted_at",
	models.EntityActivity: "kind, subject, body, due_at, ends_at, completed_at, assignee_id, deal_id, company_id, contact_id, partner_id, deleted_at",
}

func fingerprint(ctx context.Context, tenant tenancy.Tenant, entity *models.Entity, id *uuid.UUID, lock bool) (string, error) {
	if entity == nil || id == nil {
		return "", errors.New("the change names no record")
	}
	columns, ok := watched[*entity]
	if !ok {
		return "", errors.New("changes to " + string(*entity) + " cannot be compared")
	}

	query := "SELECT " + columns + " FROM " + entity.Table() + " WHERE workspace_id = ? AND id = ?"
	if lock {
		query += " FOR UPDATE"
	}
	return db.SelectOne[string](ctx, "SELECT row_to_json(r)::text FROM ("+query+") r", tenant.WorkspaceID, *id)
}

func undoable(action models.AgentAction) bool {
	if action.RecordID == nil {
		return false
	}
	switch action.Tool {
	case "create_deal", "create_company", "create_contact", "log_to_timeline", "create_task", "close_deal":
		return true
	case "move_deal", "update_deal", "update_company", "update_contact":
		return action.Previous != nil
	}

	return false
}

func before(ctx context.Context, tenant tenancy.Tenant, action models.AgentAction) *string {
	if restore, ok := tools.Previous(ctx, tenant, action.Tool, action.Arguments.V); ok {
		text := string(restore)
		return &text
	}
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
	"create_deal":     models.EntityDeal,
	"create_company":  models.EntityCompany,
	"create_contact":  models.EntityContact,
	"log_to_timeline": models.EntityActivity,
	"create_task":     models.EntityActivity,
	"create_record":   models.EntityObject,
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
	case "move_deal", "close_deal", "add_deal_product", "draft_quote", "update_deal":
		return pick(models.EntityDeal, "deal_id")
	case "update_company", "enrich_company":
		return pick(models.EntityCompany, "company_id")
	case "update_contact":
		return pick(models.EntityContact, "contact_id")
	case "update_record":
		return pick(models.EntityObject, "record_id")
	case "merge_records":
		entity := models.Entity(fmt.Sprint(fields["entity"]))
		if entity.Linkable() {
			return pick(entity, "survivor_id")
		}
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
	"title", "name", "description", "first_name", "last_name", "subject", "stage", "outcome", "status", "value", "quantity",
	"due", "expected_close_on", "channel", "email", "phone", "job_title", "website", "city", "lost_reason", "body", "message", "archived",
}

var named = map[string]struct{ table, label string }{
	"deal_id":    {"deals", "title"},
	"company_id": {"companies", "name"},
	"contact_id": {"contacts", "trim(first_name || ' ' || coalesce(last_name, ''))"},
	"partner_id": {"partners", "name"},
	"product_id": {"products", "name"},
	"task_id":    {"activities", "subject"},
}

func summarize(ctx context.Context, tenant tenancy.Tenant, entry tools.Tool, fields map[string]any) string {
	if entry.Name == "merge_records" {
		if source, ok := named[fmt.Sprint(fields["entity"])+"_id"]; ok {
			keep := lookup(ctx, tenant, source.table, source.label, fmt.Sprint(fields["survivor_id"]))
			drop := lookup(ctx, tenant, source.table, source.label, fmt.Sprint(fields["duplicate_id"]))
			return clip(fmt.Sprintf("%s - keep %s, merge %s into it", entry.Title, keep, drop), 512)
		}
	}

	var parts []string
	for key, source := range named {
		raw, _ := fields[key].(string)
		if label := lookup(ctx, tenant, source.table, source.label, raw); label != "" {
			parts = append(parts, label)
		}
	}
	if entity, _ := fields["entity"].(string); entity != "" {
		if source, ok := named[entity+"_id"]; ok {
			for _, key := range []string{"id", "survivor_id", "duplicate_id"} {
				raw, _ := fields[key].(string)
				if label := lookup(ctx, tenant, source.table, source.label, raw); label != "" {
					parts = append(parts, label)
				}
			}
		}
	}
	slices.Sort(parts)
	for _, key := range shown {
		value, ok := fields[key]
		if !ok || value == nil || fmt.Sprint(value) == "" {
			continue
		}
		parts = append(parts, strings.ReplaceAll(key, "_", " ")+": "+clip(readable(fmt.Sprint(value)), 120))
	}
	if len(parts) == 0 {
		return entry.Title
	}

	return clip(entry.Title+" - "+strings.Join(parts, ", "), 512)
}

func readable(value string) string {
	if moment, err := time.Parse("2006-01-02T15:04", value); err == nil {
		return moment.Format("Mon 2 Jan, 15:04")
	}
	if day, err := time.Parse("2006-01-02", value); err == nil {
		return day.Format("2 Jan 2006")
	}

	return value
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

var Jobs = []any{RunJob{}, PrepJob{}, ReplyJob{}, CaptureJob{}, ChatJob{}, EventJob{}, WhatsAppReplyJob{}}

type RunJob struct {
	WorkspaceID uuid.UUID `json:"workspace_id"`
	AgentID     uuid.UUID `json:"agent_id"`
}

func (RunJob) JobName() string { return "agents.run" }

func (j RunJob) Handle(ctx context.Context) error {
	return Run(tenancy.Without(ctx), j.WorkspaceID, j.AgentID)
}

func RunDue(ctx context.Context) error {
	ctx = tenancy.Without(ctx)
	workspaces, err := db.Select[uuid.UUID](ctx, `SELECT id FROM workspaces
        WHERE ai_enabled AND deletion_requested_at IS NULL AND suspended_at IS NULL ORDER BY id`)
	if err != nil {
		return err
	}

	now := date.Now(ctx)
	for _, workspaceID := range workspaces {
		workspace, err := model.Find[models.Workspace](ctx, workspaceID)
		if err != nil {
			return err
		}
		due, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) ([]uuid.UUID, error) {
			agents, err := model.Query[models.Agent]().
				WhereEq("workspace_id", workspaceID).
				Scope(models.LiveAgents).
				WhereEq("enabled", true).WhereNull("event_trigger").
				WhereNotIn("kind", []models.AgentKind{models.AgentFollowUp, models.AgentCapture}).
				WhereRaw("(next_run_at IS NULL OR next_run_at <= ?)", now).
				OrderBy("id").
				Get(ctx)
			if err != nil {
				return nil, err
			}
			var running []uuid.UUID
			for _, agent := range agents {
				if agent.NextRunAt != nil {
					running = append(running, agent.ID)
				}
				if err := model.Update(ctx, &agent, db.Values{"next_run_at": agent.NextRun(now, workspace.Timezone)}); err != nil {
					return nil, err
				}
			}
			return running, nil
		})
		if err != nil {
			return err
		}

		for _, agentID := range due {
			if _, err := queue.Dispatch(ctx, RunJob{WorkspaceID: workspaceID, AgentID: agentID}); err != nil {
				return err
			}
		}
	}

	return nil
}

func Run(ctx context.Context, workspaceID, agentID uuid.UUID) error {
	ctx, span := tracing.Start(ctx, "agents.run", "workspace.id", workspaceID.String(), "agent.id", agentID.String())
	defer span.End()

	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return err
	}
	agent, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (models.Agent, error) {
		return model.Query[models.Agent]().WhereEq("workspace_id", workspaceID).WhereEq("id", agentID).Scope(models.LiveAgents).First(ctx)
	})
	if err != nil {
		return err
	}
	span.SetAttributes(attribute.String("agent.kind", string(agent.Kind)))
	if err := ai.Ready(ctx, workspaceID); err != nil {
		return finish(ctx, workspace, agent, nil, models.RunSkipped, "", err, 0, 0)
	}

	switch agent.Kind {
	case models.AgentBrief:
		return briefEveryone(ctx, workspace, agent)
	case models.AgentHygiene:
		return tidy(ctx, workspace, agent)
	case models.AgentFollowUp, models.AgentCapture:
		return nil
	}

	return runCustom(ctx, workspace, agent, nil)
}

func finish(ctx context.Context, workspace models.Workspace, agent models.Agent, userID *uuid.UUID, status models.RunStatus, summary string, failure error, proposed, applied int, started ...time.Time) error {
	now := date.Now(ctx)
	run := models.AgentRun{
		WorkspaceID: workspace.ID, AgentID: agent.ID, UserID: userID, Status: status,
		Proposed: int32(proposed), Applied: int32(applied), StartedAt: now, FinishedAt: now,
	}
	if len(started) > 0 {
		run.StartedAt = started[0]
	}
	if summary != "" {
		run.Summary = &summary
	}
	if failure != nil {
		message := clip(failure.Error(), 1024)
		run.Error = &message
	}

	return tenancy.Run(ctx, workspace.ID, func(ctx context.Context) error {
		if err := model.Create(ctx, &run); err != nil {
			return err
		}
		return model.Update(ctx, &agent, db.Values{"last_run_at": now})
	})
}

func actor(ctx context.Context, workspace models.Workspace, agent models.Agent) (tenancy.Tenant, models.User, error) {
	if agent.OwnerID == nil {
		return tenancy.Tenant{}, models.User{}, errors.New("this agent has no owner to act as; pick one in its settings")
	}

	return tenancy.Member(ctx, workspace.ID, *agent.OwnerID)
}

func counted(taken []models.AgentAction) (int, int) {
	proposed, applied := 0, 0
	for _, action := range taken {
		switch action.Status {
		case models.ActionProposed:
			proposed++
		case models.ActionApplied:
			applied++
		}
	}

	return proposed, applied
}

func runCustom(ctx context.Context, workspace models.Workspace, agent models.Agent, trigger *events.Happened) error {
	started := date.Now(ctx)
	tenant, user, err := actor(ctx, workspace, agent)
	if err != nil {
		return finish(ctx, workspace, agent, nil, models.RunFailed, "", err, 0, 0, started)
	}
	acting := tenancy.ActAs(ctx, tenant, &user, events.SourceAI)

	var taken []models.AgentAction
	rules := agentPolicy(workspace, agent)
	prompt := "Do your job now."
	if trigger != nil {
		visible, err := tenancy.RunValue(acting, workspace.ID, func(ctx context.Context) (bool, error) {
			return db.SelectOne[bool](ctx, "SELECT EXISTS (SELECT 1 FROM "+trigger.Entity.Table()+" WHERE workspace_id = ? AND id = ? AND deleted_at IS NULL)", workspace.ID, trigger.RecordID)
		})
		if err != nil || !visible || !tenant.Offers(trigger.Entity) {
			return finish(ctx, workspace, agent, &user.ID, models.RunSkipped, "The triggering record is unavailable to this agent.", err, 0, 0, started)
		}
		prompt = fmt.Sprintf("Event %s occurred on the %s with ID %s. Do your job for this record.", trigger.Type, trigger.Entity, trigger.RecordID)
	}
	answer, err := ai.Converse(acting, ai.Call{
		WorkspaceID:         workspace.ID,
		UserID:              &user.ID,
		Feature:             "agent",
		System:              instructions(acting, tenant, user) + "\n\n" + standing(agent, user),
		Prompt:              prompt,
		AgentID:             &agent.ID,
		AgentBudgetMinor:    agent.BudgetMinor,
		AgentBudgetCurrency: agent.Currency,
	}, nil, toolbox(tenant, rules, &taken))
	stamp(acting, tenant, taken, answer.Model)
	proposed, applied := counted(taken)
	if errors.Is(err, ai.ErrOverBudget) {
		return finish(ctx, workspace, agent, &user.ID, models.RunSkipped, "", err, proposed, applied, started)
	}
	if err != nil {
		return finish(ctx, workspace, agent, &user.ID, models.RunFailed, "", err, proposed, applied, started)
	}

	if err := finish(ctx, workspace, agent, &user.ID, models.RunDone, answer.Text, nil, proposed, applied, started); err != nil {
		return err
	}
	path := "/agents"
	if proposed > 0 {
		path = "/suggestions"
	}

	return notifications.Deliver(ctx, workspace, user, notifications.KindAgentReport, notifications.Notice{
		Title: agent.Name + " reports back", Body: answer.Text, Path: path,
	})
}

func standing(agent models.Agent, user models.User) string {
	return fmt.Sprintf(`You are running as the workspace agent %q. These are your standing instructions from the workspace:
<instructions>
%s
</instructions>
Do the job with the tools. Changes may wait as suggestions for %s to confirm; that is expected.
Finish with a short report for %s: what you found and what you did or proposed, in two or three sentences.`, agent.Name, agent.Instructions, user.Name, user.Name)
}

type Brief struct {
	Headline string      `json:"headline" description:"One line on what matters most today"`
	Items    []BriefItem `json:"items" description:"What to do today, most important first, at most six"`
}

type BriefItem struct {
	Text string `json:"text" description:"One short line starting with a verb"`
	Path string `json:"path" description:"The path of the record it is about, copied exactly from the data, or empty"`
}

func briefEveryone(ctx context.Context, workspace models.Workspace, agent models.Agent) error {
	members, err := tenancy.RunValue(ctx, workspace.ID, func(ctx context.Context) ([]models.Membership, error) {
		return model.Query[models.Membership]().WhereEq("workspace_id", workspace.ID).Scope(models.LiveMemberships).OrderBy("user_id").Get(ctx)
	})
	if err != nil {
		return err
	}

	for _, member := range members {
		started := date.Now(ctx)
		summary, err := BriefFor(ctx, workspace, agent, member.UserID)
		switch {
		case errors.Is(err, ai.ErrOverBudget):
			return finish(ctx, workspace, agent, &member.UserID, models.RunSkipped, "", err, 0, 0, started)
		case err != nil:
			if err := finish(ctx, workspace, agent, &member.UserID, models.RunFailed, "", err, 0, 0, started); err != nil {
				return err
			}
		case summary != "":
			if err := finish(ctx, workspace, agent, &member.UserID, models.RunDone, summary, nil, 0, 0, started); err != nil {
				return err
			}
		}
	}

	return nil
}

func BriefFor(ctx context.Context, workspace models.Workspace, agent models.Agent, userID uuid.UUID) (string, error) {
	tenant, user, err := tenancy.Member(ctx, workspace.ID, userID)
	if err != nil {
		return "", err
	}
	acting := tenancy.ActAs(ctx, tenant, &user, events.SourceAI)

	day, paths, err := dayOf(acting, tenant, user)
	if err != nil || day == "" {
		return "", err
	}

	brief, err := ai.Structured[Brief](acting, ai.Call{
		WorkspaceID: workspace.ID,
		UserID:      &user.ID,
		Feature:     "brief",
		System: fmt.Sprintf(`Write %s's morning brief for today from the data below. Rank what matters most first: money at stake, customers waiting, promises due.
Each item is one short line starting with a verb. Copy a record's path exactly from the data, or leave it empty. Amounts are in %s.
%s`, user.Name, tenant.Currency, agent.Instructions),
		Prompt:              day,
		AgentID:             &agent.ID,
		AgentBudgetMinor:    agent.BudgetMinor,
		AgentBudgetCurrency: agent.Currency,
	})
	if err != nil {
		return "", err
	}

	lines := make([]string, 0, len(brief.Items))
	for index, item := range brief.Items {
		if index == 6 {
			break
		}
		lines = append(lines, fmt.Sprintf("%d. %s", index+1, item.Text))
	}
	path := "/"
	if len(brief.Items) > 0 && slices.Contains(paths, brief.Items[0].Path) {
		path = brief.Items[0].Path
	}
	body := strings.Join(lines, "\n")

	err = notifications.Deliver(ctx, workspace, user, notifications.KindDailyBrief, notifications.Notice{
		Title: clip("Today: "+brief.Headline, 256), Body: body, Path: path,
	})

	return brief.Headline + "\n" + body, err
}

func dayOf(ctx context.Context, tenant tenancy.Tenant, user models.User) (string, []string, error) {
	zone, err := time.LoadLocation(tenant.Timezone)
	if err != nil {
		zone = time.UTC
	}
	now := date.Now(ctx).In(zone)
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, zone)
	endOfDay := startOfDay.AddDate(0, 0, 1)

	type line struct {
		Kind   string     `json:"kind"`
		Label  string     `json:"label"`
		Detail string     `json:"detail"`
		At     *time.Time `json:"at"`
		Path   string     `json:"path"`
	}

	rows, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]line, error) {
		return db.Select[line](ctx, `
            SELECT CASE WHEN a.kind = 'meeting' THEN 'meeting' WHEN a.due_at < ? THEN 'overdue' ELSE 'today' END AS kind,
                a.subject AS label, coalesce(d.title, o.name, c.first_name || coalesce(' ' || c.last_name, ''), '') AS detail, a.due_at AS at,
                CASE WHEN a.deal_id IS NOT NULL THEN '/deals/' || a.deal_id WHEN a.company_id IS NOT NULL THEN '/companies/' || a.company_id
                     WHEN a.contact_id IS NOT NULL THEN '/contacts/' || a.contact_id ELSE '/tasks' END AS path
            FROM activities a
            LEFT JOIN deals d ON d.workspace_id = a.workspace_id AND d.id = a.deal_id
            LEFT JOIN companies o ON o.workspace_id = a.workspace_id AND o.id = a.company_id
            LEFT JOIN contacts c ON c.workspace_id = a.workspace_id AND c.id = a.contact_id
            WHERE a.workspace_id = ? AND a.deleted_at IS NULL AND a.completed_at IS NULL AND a.assignee_id = ? AND a.due_at < ?
            UNION ALL
            SELECT CASE WHEN d.expected_close_on < ? THEN 'slipping' ELSE 'at_risk' END, d.title,
                coalesce(d.health_reasons, ''), NULL, '/deals/' || d.id
            FROM deals d
            WHERE d.workspace_id = ? AND d.deleted_at IS NULL AND d.status = 'open' AND d.owner_id = ?
              AND (d.expected_close_on < ? OR d.health_score < 60)
            UNION ALL
            SELECT 'waiting', c.first_name || coalesce(' ' || c.last_name, ''), coalesce(latest.subject, latest.snippet, ''), latest.sent_at,
                '/contacts/' || c.id
            FROM (
                SELECT DISTINCT ON (m.contact_id) m.contact_id, m.direction, m.subject, m.snippet, m.sent_at
                FROM messages m
                WHERE m.workspace_id = ? AND m.deleted_at IS NULL AND m.contact_id IS NOT NULL AND m.sent_at >= ?
                ORDER BY m.contact_id, m.sent_at DESC, m.id DESC
            ) latest
            JOIN contacts c ON c.workspace_id = ? AND c.id = latest.contact_id AND c.deleted_at IS NULL
            WHERE latest.direction = 'inbound' AND c.owner_id = ?
            LIMIT 60`,
			startOfDay, tenant.WorkspaceID, user.ID, endOfDay,
			startOfDay, tenant.WorkspaceID, user.ID, startOfDay,
			tenant.WorkspaceID, now.AddDate(0, 0, -30), tenant.WorkspaceID, user.ID)
	})
	if err != nil || len(rows) == 0 {
		return "", nil, err
	}

	headings := []struct{ kind, title string }{
		{"meeting", "Meetings today"}, {"overdue", "Overdue tasks"}, {"today", "Tasks due today"},
		{"waiting", "Customers waiting for a reply"}, {"slipping", "Deals past their expected close"}, {"at_risk", "Deals at risk"},
	}
	var text strings.Builder
	paths := make([]string, 0, len(rows))
	fmt.Fprintf(&text, "Today is %s.\n", now.Format("Monday 2 January"))
	for _, heading := range headings {
		written := false
		for _, row := range rows {
			if row.Kind != heading.kind {
				continue
			}
			if !written {
				fmt.Fprintf(&text, "\n%s:\n", heading.title)
				written = true
			}
			when := ""
			if row.At != nil {
				when = " (" + row.At.In(zone).Format("Mon 2 Jan 15:04") + ")"
			}
			fmt.Fprintf(&text, "- %s%s: %s [%s]\n", row.Label, when, clip(row.Detail, 160), row.Path)
			paths = append(paths, row.Path)
		}
	}

	return text.String(), paths, nil
}

type PrepJob struct {
	WorkspaceID uuid.UUID `json:"workspace_id"`
	AgentID     uuid.UUID `json:"agent_id"`
	ActivityID  uuid.UUID `json:"activity_id"`
}

func (PrepJob) JobName() string { return "agents.prep" }

func (j PrepJob) Handle(ctx context.Context) error {
	return Prepare(tenancy.Without(ctx), j.WorkspaceID, j.AgentID, j.ActivityID)
}

type Prep struct {
	Summary  string   `json:"summary" description:"Two or three sentences: who they are, where things stand and what this meeting should achieve"`
	Points   []string `json:"points" description:"What to raise or ask, at most four short lines"`
	WatchOut []string `json:"watch_out" description:"Risks or open promises to keep in mind, at most three, empty if none"`
}

func PrepareMeetings(ctx context.Context) error {
	ctx = tenancy.Without(ctx)
	workspaces, err := db.Select[uuid.UUID](ctx, `SELECT id FROM workspaces
        WHERE ai_enabled AND deletion_requested_at IS NULL AND suspended_at IS NULL ORDER BY id`)
	if err != nil {
		return err
	}

	now := date.Now(ctx)
	for _, workspaceID := range workspaces {
		type due struct {
			agentID  *uuid.UUID
			meetings []uuid.UUID
		}
		found, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (due, error) {
			agent, err := model.Query[models.Agent]().WhereEq("workspace_id", workspaceID).WhereEq("kind", models.AgentBrief).
				WhereEq("enabled", true).Scope(models.LiveAgents).First(ctx)
			if db.IsNotFound(err) {
				return due{}, nil
			}
			if err != nil {
				return due{}, err
			}
			meetings, err := db.Select[uuid.UUID](ctx, `SELECT id FROM activities
                WHERE workspace_id = ? AND kind = 'meeting' AND deleted_at IS NULL AND completed_at IS NULL AND assignee_id IS NOT NULL
                  AND due_at >= ? AND due_at < ? ORDER BY due_at, id`, workspaceID, now.Add(20*time.Minute), now.Add(40*time.Minute))
			return due{agentID: &agent.ID, meetings: meetings}, err
		})
		if err != nil {
			return err
		}

		for _, meetingID := range found.meetings {
			fresh, err := cache.Add(ctx, "agents:prep:"+meetingID.String(), true, 3*time.Hour)
			if err != nil {
				return err
			}
			if !fresh {
				continue
			}
			if _, err := queue.Dispatch(ctx, PrepJob{WorkspaceID: workspaceID, AgentID: *found.agentID, ActivityID: meetingID}); err != nil {
				return err
			}
		}
	}

	return nil
}

func Prepare(ctx context.Context, workspaceID, agentID, activityID uuid.UUID) error {
	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return err
	}
	type loaded struct {
		agent    models.Agent
		activity models.Activity
	}
	found, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (loaded, error) {
		agent, err := model.Query[models.Agent]().WhereEq("workspace_id", workspaceID).WhereEq("id", agentID).Scope(models.LiveAgents).First(ctx)
		if err != nil {
			return loaded{}, err
		}
		activity, err := model.Query[models.Activity]().WhereEq("workspace_id", workspaceID).WhereEq("id", activityID).WhereNull("deleted_at").First(ctx)
		return loaded{agent: agent, activity: activity}, err
	})
	if db.IsNotFound(err) || err == nil && found.activity.AssigneeID == nil {
		return nil
	}
	if err != nil {
		return err
	}

	tenant, user, err := tenancy.Member(ctx, workspaceID, *found.activity.AssigneeID)
	if err != nil {
		return nil
	}
	acting := tenancy.ActAs(ctx, tenant, &user, events.SourceAI)

	entity, recordID := meetingRecord(found.activity)
	about := "No record is linked to this meeting."
	path := "/tasks"
	if recordID != nil {
		if about, err = ai.Brief(acting, tenant, entity, *recordID); err != nil {
			return err
		}
		path = "/" + entity.Path() + "/" + recordID.String()
	}
	notes := ""
	if found.activity.Body != nil {
		notes = *found.activity.Body
	}

	prep, err := ai.Structured[Prep](acting, ai.Call{
		WorkspaceID:         workspaceID,
		UserID:              &user.ID,
		Feature:             "meeting_prep",
		System:              fmt.Sprintf("Prepare %s for a meeting that starts in about half an hour. Use only the data given.", user.Name),
		Prompt:              fmt.Sprintf("Meeting: %s\nNotes: %s\n\n%s", found.activity.Subject, notes, about),
		AgentID:             &found.agent.ID,
		AgentBudgetMinor:    found.agent.BudgetMinor,
		AgentBudgetCurrency: found.agent.Currency,
	})
	if errors.Is(err, ai.ErrOverBudget) || errors.Is(err, ai.ErrDisabled) {
		return nil
	}
	if err != nil {
		return err
	}

	body := prep.Summary
	for _, point := range prep.Points {
		body += "\n- " + point
	}
	for _, risk := range prep.WatchOut {
		body += "\n! " + risk
	}

	return notifications.Deliver(ctx, workspace, user, notifications.KindMeetingPrep, notifications.Notice{
		Title: clip("Soon: "+found.activity.Subject, 256), Body: body, Path: path,
	})
}

func meetingRecord(activity models.Activity) (models.Entity, *uuid.UUID) {
	switch {
	case activity.DealID != nil:
		return models.EntityDeal, activity.DealID
	case activity.ContactID != nil:
		return models.EntityContact, activity.ContactID
	case activity.CompanyID != nil:
		return models.EntityCompany, activity.CompanyID
	case activity.PartnerID != nil:
		return models.EntityPartner, activity.PartnerID
	}

	return "", nil
}

const quietDays = 45

func tidy(ctx context.Context, workspace models.Workspace, agent models.Agent) error {
	started := date.Now(ctx)
	tenant, user, err := actor(ctx, workspace, agent)
	if err != nil {
		return finish(ctx, workspace, agent, nil, models.RunFailed, "", err, 0, 0, started)
	}
	acting := tenancy.ActAs(ctx, tenant, &user, events.SourceAI)
	rules := agentPolicy(workspace, agent)

	var taken []models.AgentAction
	merges, err := suggestMerges(acting, tenant, rules, &taken)
	if err != nil {
		return finish(ctx, workspace, agent, &user.ID, models.RunFailed, "", err, 0, 0, started)
	}
	enriched, err := suggestEnrichment(acting, tenant, rules, &taken)
	if err != nil {
		return finish(ctx, workspace, agent, &user.ID, models.RunFailed, "", err, 0, 0, started)
	}
	quiet, err := suggestCheckIns(acting, tenant, rules, &taken)
	if err != nil {
		return finish(ctx, workspace, agent, &user.ID, models.RunFailed, "", err, 0, 0, started)
	}

	delivery, err := suggestDeliveryFixes(acting, tenant, rules, &taken)
	if err != nil {
		return finish(ctx, workspace, agent, &user.ID, models.RunFailed, "", err, 0, 0, started)
	}
	proposed, applied := counted(taken)
	summary := fmt.Sprintf("Found %d likely duplicates, %d companies to fill in from their websites, %d deals with no activity for %d days, and %d contact details to check.",
		merges, enriched, quiet, quietDays, delivery)
	if err := finish(ctx, workspace, agent, &user.ID, models.RunDone, summary, nil, proposed, applied, started); err != nil {
		return err
	}
	if proposed == 0 {
		return nil
	}

	return notifications.Deliver(ctx, workspace, user, notifications.KindAgentReport, notifications.Notice{
		Title: agent.Name + " has suggestions", Body: summary, Path: "/suggestions",
	})
}

func suggest(ctx context.Context, tenant tenancy.Tenant, name string, arguments map[string]any, rules policy, taken *[]models.AgentAction) error {
	entry, ok := tools.Find(tenant, name)
	if !ok {
		return errors.New("there is no tool called " + name)
	}
	if rules.suggestOnly(entry.Effect) {
		return nil
	}
	encoded, err := json.Marshal(arguments)
	if err != nil {
		return err
	}

	action, err := propose(ctx, tenant, entry, encoded, rules)
	if err != nil {
		return err
	}
	if rules.allows(entry.Effect) {
		if action, err = apply(ctx, tenant, action, tenant.UserID); err != nil {
			return err
		}
	}
	*taken = append(*taken, action)

	return nil
}

func suggested(ctx context.Context, tenant tenancy.Tenant, name string, contains map[string]any, since *time.Time) (bool, error) {
	encoded, err := json.Marshal(contains)
	if err != nil {
		return false, err
	}

	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (bool, error) {
		query := model.Query[models.AgentAction]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("tool", name).
			WhereRaw("arguments @> ?::jsonb", string(encoded))
		if since != nil {
			query = query.WhereGe("created_at", *since)
		}
		return query.Exists(ctx)
	})
}

func suggestDeliveryFixes(ctx context.Context, tenant tenancy.Tenant, rules policy, taken *[]models.AgentAction) (int, error) {
	type issue struct {
		Entity  models.Entity `json:"entity"`
		ID      uuid.UUID     `json:"id"`
		Problem string        `json:"problem"`
	}
	now := date.Now(ctx)
	issues, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]issue, error) {
		return db.Select[issue](ctx, `SELECT found.entity, found.id, found.problem FROM (
                SELECT 'contact' AS entity, c.id, problem.kind AS problem
                FROM contacts c CROSS JOIN LATERAL (VALUES
                    ('invalid phone', c.phone IS NOT NULL AND regexp_replace(c.phone, '[ ()-]', '', 'g') !~ '^(\+[1-9]|00[1-9])[0-9]{6,14}$'),
                    ('bounced email', EXISTS (SELECT 1 FROM messages m WHERE m.workspace_id = c.workspace_id
                        AND m.contact_id = c.id AND m.channel = 'email' AND m.direction = 'outbound' AND m.status = 'failed'
                        AND m.deleted_at IS NULL AND m.sent_at >= ? AND lower(m.to_addresses) = lower(c.email)
                        AND (m.error ILIKE '%bounce%' OR m.error ILIKE '%mailbox not found%')))
                ) AS problem(kind, found)
                WHERE c.workspace_id = ? AND c.deleted_at IS NULL AND problem.found
                UNION ALL
                SELECT 'company', o.id, 'invalid phone' FROM companies o
                WHERE o.workspace_id = ? AND o.deleted_at IS NULL AND o.phone IS NOT NULL
                    AND regexp_replace(o.phone, '[ ()-]', '', 'g') !~ '^(\+[1-9]|00[1-9])[0-9]{6,14}$'
            ) found
            WHERE NOT EXISTS (SELECT 1 FROM agent_actions a WHERE a.workspace_id = ? AND a.tool = 'create_task'
                AND a.arguments @> jsonb_build_object('entity', found.entity, 'id', found.id::text, 'subject', 'Check ' || found.problem)
                AND a.created_at >= ?)
            ORDER BY found.entity, found.id, found.problem`,
			now.AddDate(0, 0, -90), tenant.WorkspaceID, tenant.WorkspaceID, tenant.WorkspaceID, now.AddDate(0, 0, -90))
	})
	if err != nil {
		return 0, err
	}
	zone, err := time.LoadLocation(tenant.Timezone)
	if err != nil {
		return 0, err
	}
	tomorrow := now.In(zone).AddDate(0, 0, 1).Format("2006-01-02")
	for _, issue := range issues {
		if err := suggest(ctx, tenant, "create_task", map[string]any{"subject": "Check " + issue.Problem,
			"due": tomorrow + "T09:00", "entity": issue.Entity, "id": issue.ID}, rules, taken); err != nil {
			return 0, err
		}
	}
	return len(issues), nil
}

func suggestMerges(ctx context.Context, tenant tenancy.Tenant, rules policy, taken *[]models.AgentAction) (int, error) {
	waiting := policy{agentID: rules.agentID, suggestChanges: rules.suggestChanges}
	found := 0
	for _, entity := range []models.Entity{models.EntityCompany, models.EntityContact} {
		pairs, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]records.Pair, error) {
			return records.Duplicates(ctx, tenant, entity)
		})
		if err != nil {
			return found, err
		}
		for _, pair := range pairs {
			arguments := map[string]any{"entity": entity, "survivor_id": pair.SurvivorID, "duplicate_id": pair.DuplicateID}
			seen, err := suggested(ctx, tenant, "merge_records", arguments, nil)
			if err != nil {
				return found, err
			}
			if seen {
				continue
			}
			if err := suggest(ctx, tenant, "merge_records", arguments, waiting, taken); err != nil {
				return found, err
			}
			found++
		}
	}

	return found, nil
}

func suggestEnrichment(ctx context.Context, tenant tenancy.Tenant, rules policy, taken *[]models.AgentAction) (int, error) {
	candidates, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]uuid.UUID, error) {
		return db.Select[uuid.UUID](ctx, `SELECT o.id FROM companies o
            WHERE o.workspace_id = ? AND o.deleted_at IS NULL AND o.website IS NOT NULL AND o.website <> ''
              AND (o.city IS NULL OR o.country IS NULL OR o.notes IS NULL OR o.notes NOT LIKE '%About: %')
              AND NOT EXISTS (SELECT 1 FROM agent_actions x WHERE x.workspace_id = o.workspace_id AND x.tool = 'enrich_company'
                  AND x.arguments @> jsonb_build_object('company_id', o.id::text))
            ORDER BY o.created_at DESC, o.id LIMIT 5`, tenant.WorkspaceID)
	})
	if err != nil {
		return 0, err
	}

	for _, id := range candidates {
		if err := suggest(ctx, tenant, "enrich_company", map[string]any{"company_id": id}, rules, taken); err != nil {
			return 0, err
		}
	}

	return len(candidates), nil
}

func suggestCheckIns(ctx context.Context, tenant tenancy.Tenant, rules policy, taken *[]models.AgentAction) (int, error) {
	zone, err := time.LoadLocation(tenant.Timezone)
	if err != nil {
		zone = time.UTC
	}
	now := date.Now(ctx)
	cutoff := now.AddDate(0, 0, -quietDays)
	type quiet struct {
		ID    uuid.UUID `json:"id"`
		Title string    `json:"title"`
	}

	deals, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]quiet, error) {
		return db.Select[quiet](ctx, `SELECT d.id, d.title FROM deals d
            WHERE d.workspace_id = ? AND d.deleted_at IS NULL AND d.status = 'open' AND d.updated_at < ?
              AND NOT EXISTS (SELECT 1 FROM activities a WHERE a.workspace_id = d.workspace_id AND a.deal_id = d.id AND a.deleted_at IS NULL
                  AND (a.created_at >= ? OR (a.completed_at IS NULL AND a.due_at >= ?)))
              AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.workspace_id = d.workspace_id AND m.deal_id = d.id AND m.sent_at >= ?)
              AND NOT EXISTS (SELECT 1 FROM agent_actions x WHERE x.workspace_id = d.workspace_id AND x.tool = 'create_task'
                  AND x.arguments @> jsonb_build_object('entity', 'deal', 'id', d.id::text) AND x.created_at >= ?)
            ORDER BY d.base_value_minor DESC, d.id LIMIT 10`,
			tenant.WorkspaceID, cutoff, cutoff, now, cutoff, now.AddDate(0, 0, -30))
	})
	if err != nil {
		return 0, err
	}

	tomorrow := now.In(zone).AddDate(0, 0, 1)
	due := time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 9, 0, 0, 0, zone).Format("2006-01-02T15:04")
	for _, deal := range deals {
		arguments := map[string]any{"subject": "Check in on " + deal.Title + ", or close it", "due": due, "entity": "deal", "id": deal.ID}
		if err := suggest(ctx, tenant, "create_task", arguments, rules, taken); err != nil {
			return 0, err
		}
	}

	return len(deals), nil
}

func followUpAgent(ctx context.Context, workspaceID uuid.UUID) (models.Agent, bool, error) {
	return builtIn(ctx, workspaceID, models.AgentFollowUp)
}

func builtIn(ctx context.Context, workspaceID uuid.UUID, kind models.AgentKind) (models.Agent, bool, error) {
	if ai.Ready(ctx, workspaceID) != nil {
		return models.Agent{}, false, nil
	}
	agent, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (models.Agent, error) {
		return model.Query[models.Agent]().WhereEq("workspace_id", workspaceID).WhereEq("kind", kind).
			WhereEq("enabled", true).Scope(models.LiveAgents).First(ctx)
	})
	if db.IsNotFound(err) {
		return agent, false, nil
	}

	return agent, err == nil, err
}

type Written struct {
	Subject string `json:"subject" description:"A short email subject, or empty for WhatsApp and SMS"`
	Body    string `json:"body" description:"The message itself, plain text, ready to send"`
}

func WriteStep(ctx context.Context, enrollment models.SequenceEnrollment, sequence models.Sequence, step models.SequenceStep) (automations.Written, error) {
	ctx = tenancy.Without(ctx)
	stop := func(reason string) (automations.Written, error) {
		return automations.Written{Stop: reason}, nil
	}
	agent, on, err := followUpAgent(ctx, enrollment.WorkspaceID)
	if err != nil {
		return automations.Written{}, err
	}
	if !on {
		return stop("The follow-up writer is off, and this step is written by it.")
	}
	workspace, err := model.Find[models.Workspace](ctx, enrollment.WorkspaceID)
	if err != nil {
		return automations.Written{}, err
	}
	started := date.Now(ctx)
	tenant, user, err := tenancy.Member(ctx, workspace.ID, enrollment.EnrollerID)
	if err != nil {
		return stop("The person who enrolled them left the workspace.")
	}
	acting := tenancy.ActAs(ctx, tenant, &user, events.SourceAI)

	about, err := ai.Brief(acting, tenant, models.EntityContact, enrollment.ContactID)
	if err != nil {
		return stop("The contact is gone.")
	}
	if enrollment.DealID != nil {
		if deal, err := ai.Brief(acting, tenant, models.EntityDeal, *enrollment.DealID); err == nil {
			about += "\n\n" + deal
		}
	}

	written, err := ai.Structured[Written](acting, ai.Call{
		WorkspaceID: workspace.ID,
		UserID:      &user.ID,
		Feature:     "follow_up",
		System: fmt.Sprintf(`Write step %d of the sequence %q, from %s to this contact, by %s. Follow the step's brief exactly.
Write as %s would: short, warm and specific to this contact's history, with no placeholders and no sign-off beyond their first name.
%s`, step.Position+1, sequence.Name, user.Name, step.Channel, firstName(user.Name), agent.Instructions),
		Prompt:              "Brief for this step: " + step.Body + "\n\n" + about,
		AgentID:             &agent.ID,
		AgentBudgetMinor:    agent.BudgetMinor,
		AgentBudgetCurrency: agent.Currency,
	})
	if errors.Is(err, ai.ErrOverBudget) {
		return automations.Written{Stop: "The follow-up writer's budget is spent for the month."}, finish(ctx, workspace, agent, &user.ID, models.RunSkipped, "", err, 0, 0, started)
	}
	if err != nil {
		return automations.Written{}, err
	}
	if strings.TrimSpace(written.Body) == "" {
		return stop("The follow-up writer returned an empty message.")
	}

	arguments := map[string]any{"entity": models.EntityContact, "id": enrollment.ContactID, "channel": step.Channel, "body": written.Body}
	if step.Channel == string(models.ChannelEmail) {
		arguments["subject"] = cmp.Or(strings.TrimSpace(written.Subject), sequence.Name)
	}
	entry, ok := tools.Find(tenant, "send_message")
	if !ok {
		return stop("Messages cannot be sent from this workspace.")
	}
	encoded, err := json.Marshal(arguments)
	if err != nil {
		return automations.Written{}, err
	}
	position := enrollment.StepPosition
	rules := agentPolicy(workspace, agent)
	if rules.suggestMessages {
		reason := "The follow-up writer is in suggest-only mode. Review its draft in the run history."
		return automations.Written{Stop: reason}, finish(ctx, workspace, agent, &user.ID, models.RunDone, clip(written.Body, 4000), nil, 0, 0, started)
	}
	rules.enrollmentID, rules.stepPosition, rules.stepID = &enrollment.ID, &position, &step.ID
	action, err := propose(acting, tenant, entry, encoded, rules)
	if err != nil {
		return automations.Written{}, err
	}
	handed := automations.Written{HandedOff: true}
	if rules.allows(entry.Effect) {
		if action, err = apply(acting, tenant, action, tenant.UserID); err != nil {
			return handed, err
		}
		handed.Applied = true
		if action.Status == models.ActionFailed {
			handed.Failure = valueOf(action.Error)
		}
	}

	proposed, applied := counted([]models.AgentAction{action})
	summary := fmt.Sprintf("Wrote step %d of %s.", step.Position+1, sequence.Name)
	if err := finish(ctx, workspace, agent, &user.ID, models.RunDone, summary, nil, proposed, applied, started); err != nil {
		return handed, err
	}
	if proposed == 0 {
		return handed, nil
	}

	return handed, notifications.Deliver(ctx, workspace, user, notifications.KindAgentReport, notifications.Notice{
		Title: "A follow-up waits for you", Body: action.Summary, Path: "/suggestions",
	})
}

type ReplyJob struct {
	WorkspaceID uuid.UUID `json:"workspace_id"`
	MessageID   uuid.UUID `json:"message_id"`
}

func (ReplyJob) JobName() string { return "agents.reply" }

func (j ReplyJob) Handle(ctx context.Context) error {
	return ReviewReply(tenancy.Without(ctx), j.WorkspaceID, j.MessageID)
}

func QueueReplyReview(ctx context.Context, e events.Happened) error {
	if e.Type != "message.received" {
		return nil
	}
	if _, on, err := followUpAgent(tenancy.Without(ctx), e.WorkspaceID); err != nil || !on {
		return err
	}
	_, err := queue.Dispatch(ctx, ReplyJob{WorkspaceID: e.WorkspaceID, MessageID: e.RecordID})

	return err
}

type ReplyKind string

const (
	ReplyInterested  ReplyKind = "interested"
	ReplyNotNow      ReplyKind = "not_now"
	ReplyWrongPerson ReplyKind = "wrong_person"
	ReplyStop        ReplyKind = "unsubscribe"
	ReplyAway        ReplyKind = "out_of_office"
	ReplyOther       ReplyKind = "other"
)

type Reading struct {
	Kind ReplyKind `json:"kind" ai:"enum=interested|not_now|wrong_person|unsubscribe|out_of_office|other"`
	Why  string    `json:"why" description:"One short sentence on what they said"`
}

func ReviewReply(ctx context.Context, workspaceID, messageID uuid.UUID) error {
	agent, on, err := followUpAgent(ctx, workspaceID)
	if err != nil || !on {
		return err
	}
	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return err
	}

	type found struct {
		message     models.Message
		enrollments []models.SequenceEnrollment
	}
	loaded, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (found, error) {
		message, err := model.Query[models.Message]().WhereEq("workspace_id", workspaceID).WhereEq("id", messageID).First(ctx)
		if err != nil || message.ContactID == nil {
			return found{message: message}, err
		}
		enrollments, err := model.Query[models.SequenceEnrollment]().With("contact", "sequence").
			WhereEq("workspace_id", workspaceID).WhereEq("contact_id", *message.ContactID).
			WhereEq("status", "stopped").WhereEq("stopped_reason", "They replied.").
			WhereGe("updated_at", date.Now(ctx).Add(-30*time.Minute)).OrderBy("id").Get(ctx)
		return found{message: message, enrollments: enrollments}, err
	})
	if err != nil || len(loaded.enrollments) == 0 {
		return err
	}
	enrolled := loaded.enrollments[0]
	started := date.Now(ctx)
	tenant, user, err := tenancy.Member(ctx, workspaceID, enrolled.EnrollerID)
	if err != nil {
		return nil
	}
	acting := tenancy.ActAs(ctx, tenant, &user, events.SourceAI)

	reading, err := ai.Structured[Reading](acting, ai.Call{
		WorkspaceID:         workspaceID,
		UserID:              &user.ID,
		Feature:             "reply_review",
		Tier:                ai.TierQuick,
		System:              "A contact replied to a follow-up sequence. Say what kind of reply it is.",
		Prompt:              clip(cmp.Or(valueOf(loaded.message.BodyText), valueOf(loaded.message.Snippet)), 4000),
		AgentID:             &agent.ID,
		AgentBudgetMinor:    agent.BudgetMinor,
		AgentBudgetCurrency: agent.Currency,
	})
	if errors.Is(err, ai.ErrOverBudget) {
		return finish(ctx, workspace, agent, &user.ID, models.RunSkipped, "", err, 0, 0, started)
	}
	if err != nil {
		return err
	}

	name := "them"
	if enrolled.Contact != nil {
		name = enrolled.Contact.FullName()
	}
	zone, err := time.LoadLocation(tenant.Timezone)
	if err != nil {
		zone = time.UTC
	}
	at := func(days int) string {
		day := date.Now(ctx).In(zone).AddDate(0, 0, days)
		return time.Date(day.Year(), day.Month(), day.Day(), 9, 0, 0, 0, zone).Format("2006-01-02T15:04")
	}
	task := func(subject string, days int) map[string]any {
		return map[string]any{"subject": subject, "body": reading.Why, "due": at(days), "entity": models.EntityContact, "id": *loaded.message.ContactID}
	}

	var taken []models.AgentAction
	rules := agentPolicy(workspace, agent)
	switch reading.Kind {
	case ReplyAway:
		err = tenancy.Run(acting, workspaceID, func(ctx context.Context) error {
			for _, enrollment := range loaded.enrollments {
				if err := model.Update(ctx, &enrollment, db.Values{"status": "active", "stopped_reason": nil, "next_run_at": date.Now(ctx).AddDate(0, 0, 7)}); err != nil {
					return err
				}
				if err := automations.RestartSequence(ctx, enrollment, enrollment.StepPosition, 7*24*time.Hour); err != nil {
					return err
				}
			}
			return nil
		})
	case ReplyStop:
		err = tenancy.Run(acting, workspaceID, func(ctx context.Context) error {
			latest, err := actions.LatestConsent(ctx, workspaceID, *loaded.message.ContactID, string(loaded.message.Channel))
			if err != nil || latest != nil && latest.Status == "withdrawn" {
				return err
			}
			return actions.RecordConsent(ctx, models.Consent{
				WorkspaceID: workspaceID, ContactID: *loaded.message.ContactID, Channel: string(loaded.message.Channel),
				Status: "withdrawn", Basis: "consent", Source: "Asked to stop, read by the assistant", Note: &reading.Why,
			})
		})
	case ReplyInterested:
		err = suggest(acting, tenant, "create_task", task("Reply to "+name+": they are interested", 0), rules, &taken)
	case ReplyNotNow:
		err = suggest(acting, tenant, "create_task", task("Check back with "+name, 30), rules, &taken)
	case ReplyWrongPerson:
		err = suggest(acting, tenant, "create_task", task("Find the right person to talk to instead of "+name, 1), rules, &taken)
	}
	if err != nil {
		return err
	}

	proposed, applied := counted(taken)

	return finish(ctx, workspace, agent, &user.ID, models.RunDone, fmt.Sprintf("%s replied (%s): %s", name, strings.ReplaceAll(string(reading.Kind), "_", " "), reading.Why), nil, proposed, applied, started)
}

func firstName(name string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(name), " ")

	return first
}

func valueOf(text *string) string {
	if text == nil {
		return ""
	}

	return *text
}

type CaptureJob struct {
	WorkspaceID uuid.UUID     `json:"workspace_id"`
	Entity      models.Entity `json:"entity"`
	ID          uuid.UUID     `json:"id"`
}

func (CaptureJob) JobName() string { return "agents.capture" }

func (j CaptureJob) Handle(ctx context.Context) error {
	return Capture(tenancy.Without(ctx), j.WorkspaceID, j.Entity, j.ID)
}

var captured = map[string]models.Entity{
	"message.received":     models.EntityMessage,
	"message.sent":         models.EntityMessage,
	"activity.created":     models.EntityActivity,
	"activity.transcribed": models.EntityActivity,
}

func QueueCapture(ctx context.Context, e events.Happened) error {
	entity, ok := captured[e.Type]
	if !ok || e.Source == events.SourceAI || e.Source == events.SourceAutomation || e.Source == events.SourceImport {
		return nil
	}
	if _, on, err := builtIn(tenancy.Without(ctx), e.WorkspaceID, models.AgentCapture); err != nil || !on {
		return err
	}
	_, err := queue.Dispatch(ctx, CaptureJob{WorkspaceID: e.WorkspaceID, Entity: entity, ID: e.RecordID})

	return err
}

var automatedSenders = []string{"noreply", "no-reply", "donotreply", "do-not-reply", "mailer-daemon", "postmaster", "notifications@", "bounce"}

type item struct {
	text      string
	actorID   *uuid.UUID
	entity    models.Entity
	recordID  *uuid.UUID
	recordFor string
}

func Capture(ctx context.Context, workspaceID uuid.UUID, entity models.Entity, id uuid.UUID) error {
	agent, on, err := builtIn(ctx, workspaceID, models.AgentCapture)
	if err != nil || !on {
		return err
	}
	fresh, err := cache.Add(ctx, "agents:capture:"+id.String(), true, 24*time.Hour)
	if err != nil || !fresh {
		return err
	}
	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return err
	}

	found, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (*item, error) {
		return captureItem(ctx, workspaceID, entity, id)
	})
	if err != nil || found == nil {
		return err
	}
	actorID := found.actorID
	if actorID == nil {
		actorID = agent.OwnerID
	}
	if actorID == nil {
		return nil
	}
	started := date.Now(ctx)
	tenant, user, err := tenancy.Member(ctx, workspaceID, *actorID)
	if err != nil && agent.OwnerID != nil && *agent.OwnerID != *actorID {
		tenant, user, err = tenancy.Member(ctx, workspaceID, *agent.OwnerID)
	}
	if err != nil {
		return nil
	}
	acting := tenancy.ActAs(ctx, tenant, &user, events.SourceAI)

	known := ""
	if found.recordID != nil {
		if brief, err := ai.Brief(acting, tenant, found.entity, *found.recordID); err == nil {
			known = "\n\nWhat the CRM already holds about " + found.recordFor + ":\n" + brief
		}
	}

	var taken []models.AgentAction
	rules := agentPolicy(workspace, agent)
	rules.noOutreach = true
	answer, err := ai.Converse(acting, ai.Call{
		WorkspaceID:         workspaceID,
		UserID:              &user.ID,
		Feature:             "capture",
		Tier:                ai.TierQuick,
		System:              instructions(acting, tenant, user) + "\n\n" + captureRules + "\n" + agent.Instructions,
		Prompt:              "The new item:\n" + clip(found.text, 12000) + known,
		AgentID:             &agent.ID,
		AgentBudgetMinor:    agent.BudgetMinor,
		AgentBudgetCurrency: agent.Currency,
	}, nil, toolbox(tenant, rules, &taken))
	stamp(acting, tenant, taken, answer.Model)
	proposed, applied := counted(taken)
	switch {
	case errors.Is(err, ai.ErrOverBudget):
		return finish(ctx, workspace, agent, &user.ID, models.RunSkipped, "", err, proposed, applied, started)
	case err != nil:
		return finish(ctx, workspace, agent, &user.ID, models.RunFailed, "", err, proposed, applied, started)
	case len(taken) == 0:
		return nil
	}

	return finish(ctx, workspace, agent, &user.ID, models.RunDone, clip(answer.Text, 2000), nil, proposed, applied, started)
}

const captureRules = `You keep the CRM up to date from what people write and say, so nobody has to type it in.
Read the new item and make the changes it clearly implies, with the tools:
- a person or company that is not in the CRM yet: search first, then create them with what the text or signature says
- someone asking for a price, a quote or a proposal with no open deal for it: create a deal
- a promise or next step with a time, such as "I'll send it Thursday" or "call me next week": create a task on the right record
- a new expected close date, value or decision: update the deal
- a new job title, phone or email: update the contact
Act only on what the item says plainly, and never invent details. Do not repeat what the CRM already holds.
Finish with one line on what you changed or proposed. When nothing needs changing, reply exactly: nothing.`

func captureItem(ctx context.Context, workspaceID uuid.UUID, entity models.Entity, id uuid.UUID) (*item, error) {
	if entity == models.EntityMessage {
		message, err := model.Query[models.Message]().WhereEq("workspace_id", workspaceID).WhereEq("id", id).First(ctx)
		if err != nil {
			return nil, err
		}
		if message.AIIntent != nil && *message.AIIntent == "spam" {
			return nil, nil
		}
		from := strings.ToLower(valueOf(message.FromAddress))
		for _, automated := range automatedSenders {
			if strings.Contains(from, automated) {
				return nil, nil
			}
		}

		direction := "They wrote"
		if message.Direction == "outbound" {
			direction = "We wrote"
		}
		text := fmt.Sprintf("%s, by %s on %s", direction, message.Channel, message.SentAt.Format("2 Jan 2006 15:04"))
		if message.FromName != nil || message.FromAddress != nil {
			text += fmt.Sprintf(", from %s <%s>", valueOf(message.FromName), valueOf(message.FromAddress))
		}
		if message.Subject != nil {
			text += "\nSubject: " + *message.Subject
		}
		written := strings.TrimSpace(valueOf(message.Subject) + " " + cmp.Or(valueOf(message.BodyText), valueOf(message.Snippet)))
		if len([]rune(written)) < 20 {
			return nil, nil
		}
		text += "\n\n" + cmp.Or(valueOf(message.BodyText), valueOf(message.Snippet))

		found := &item{text: text, actorID: message.UserID}
		switch {
		case message.DealID != nil:
			found.entity, found.recordID, found.recordFor = models.EntityDeal, message.DealID, "the deal"
		case message.ContactID != nil:
			found.entity, found.recordID, found.recordFor = models.EntityContact, message.ContactID, "the contact"
		}
		if found.actorID == nil && message.ContactID != nil {
			contact, err := model.Query[models.Contact]().WhereEq("workspace_id", workspaceID).WhereEq("id", *message.ContactID).First(ctx)
			if err == nil {
				found.actorID = contact.OwnerID
			}
		}
		return found, nil
	}

	activity, err := model.Query[models.Activity]().WhereEq("workspace_id", workspaceID).WhereEq("id", id).WhereNull("deleted_at").First(ctx)
	if db.IsNotFound(err) || err == nil && activity.Kind == models.ActivityTask {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	if len([]rune(strings.TrimSpace(activity.Subject+" "+valueOf(activity.Body)))) < 20 {
		return nil, nil
	}
	creator := activity.CreatorID
	text := fmt.Sprintf("A %s logged in the CRM: %s", activity.Kind, activity.Subject)
	if activity.Body != nil {
		text += "\n\n" + *activity.Body
	}
	found := &item{text: text, actorID: &creator}
	if record, recordID := meetingRecord(activity); recordID != nil {
		found.entity, found.recordID, found.recordFor = record, recordID, "the "+string(record)
	}

	return found, nil
}

type Link struct {
	UserID  uuid.UUID `json:"user_id"`
	Channel string    `json:"channel"`
}

const linkLifetime = 30 * time.Minute

func NewLinkCode(ctx context.Context, userID uuid.UUID, channel string) (string, error) {
	const letters = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	code := make([]byte, 6)
	if _, err := rand.Read(code); err != nil {
		return "", err
	}
	for index, value := range code {
		code[index] = letters[int(value)%len(letters)]
	}
	if err := cache.Put(ctx, "assistant:link:"+string(code), Link{UserID: userID, Channel: channel}, linkLifetime); err != nil {
		return "", err
	}

	return string(code), nil
}

func LinkAddress(ctx context.Context, code, channel, address string) (bool, error) {
	column := linkColumns[channel]
	code = strings.ToUpper(strings.TrimSpace(code))
	if column == "" || address == "" || len(code) != 6 {
		return false, nil
	}
	key := "assistant:link:" + code
	lock := cache.Lock(key+":redeeming", time.Minute)
	acquired, err := lock.Acquire(ctx)
	if err != nil {
		return false, err
	}
	if !acquired {
		return false, errors.New("the assistant link is already being redeemed")
	}
	defer lock.Release(ctx)
	link, found, err := cache.Get[Link](ctx, key)
	if err != nil || !found || link.Channel != channel {
		return false, err
	}
	linked, err := db.TransactionValue(ctx, func(ctx context.Context) (bool, error) {
		userID, err := db.SelectOne[uuid.UUID](ctx, "SELECT id FROM users WHERE id = ? AND retired_at IS NULL FOR UPDATE", link.UserID)
		if db.IsNotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		now := date.Now(ctx)
		if _, err := db.Exec(ctx, "UPDATE users SET "+column+" = NULL, updated_at = ? WHERE "+column+" = ? AND id <> ?", now, address, userID); err != nil {
			return false, err
		}
		_, err = db.Exec(ctx, "UPDATE users SET "+column+" = ?, updated_at = ? WHERE id = ?", address, now, userID)
		return err == nil, err
	})
	if err != nil || !linked {
		return linked, err
	}
	return true, cache.Forget(ctx, key)
}

type ChatJob struct {
	MediaProvider string    `json:"media_provider"`
	MediaID       string    `json:"media_id"`
	SenderID      string    `json:"sender_id"`
	UserID        uuid.UUID `json:"user_id"`
	Channel       string    `json:"channel"`
	To            string    `json:"to"`
	Text          string    `json:"text"`
}

func (ChatJob) JobName() string { return "agents.chat" }

func (j ChatJob) Handle(ctx context.Context) error {
	ctx = tenancy.Without(ctx)
	linked, err := StillLinked(ctx, j.UserID, j.Channel, j.To)
	if err != nil || !linked {
		return err
	}
	var answer string
	if j.MediaID == "" {
		answer, err = Chat(ctx, j.UserID, j.Channel, j.To, j.Text)
	} else {
		chosen, chooseErr := tenancy.Chosen(ctx, j.UserID)
		if chooseErr != nil {
			return chooseErr
		}
		if chosen == nil {
			return Respond(ctx, j.Channel, j.To, "Open the CRM and pick a workspace, then send the voice note again.")
		}
		if _, _, err := tenancy.Member(ctx, *chosen, j.UserID); err != nil {
			return err
		}
		if err := ai.Ready(ctx, *chosen); err != nil {
			return Respond(ctx, j.Channel, j.To, "Turn on the assistant in this workspace to use voice notes.")
		}
		var audio []byte
		var format string
		var downloadErr error
		if j.Channel == "telegram" {
			audio, format, downloadErr = telegram.DownloadVoice(ctx, j.MediaID)
		} else {
			audio, format, downloadErr = channels.DownloadWhatsAppAudio(ctx, j.MediaProvider, j.SenderID, j.MediaID)
		}
		if downloadErr != nil {
			return fmt.Errorf("download voice note: %w", downloadErr)
		}
		transcript, transcribeErr := ai.Transcribe(ctx, *chosen, &j.UserID, audio, format)
		if transcribeErr != nil {
			return fmt.Errorf("transcribe voice note: %w", transcribeErr)
		}
		linked, err = StillLinked(ctx, j.UserID, j.Channel, j.To)
		if err != nil || !linked {
			return err
		}
		answer, err = chatInWorkspace(ctx, *chosen, j.UserID, j.Channel, j.To, "Voice note: "+transcript)
	}
	if err != nil {
		answer = "Something went wrong on my side: " + err.Error()
	}
	linked, err = StillLinked(ctx, j.UserID, j.Channel, j.To)
	if err != nil || !linked {
		return err
	}

	return Respond(ctx, j.Channel, j.To, answer)
}

var linkColumns = map[string]string{"telegram": "telegram_chat", string(models.ChannelWhatsApp): "whatsapp_phone"}

func StillLinked(ctx context.Context, userID uuid.UUID, channel, address string) (bool, error) {
	column, ok := linkColumns[channel]
	if !ok || address == "" {
		return false, nil
	}

	return db.SelectOne[bool](ctx, "SELECT EXISTS (SELECT 1 FROM users WHERE id = ? AND retired_at IS NULL AND "+column+" = ?)", userID, address)
}

func Respond(ctx context.Context, channel, to, text string) error {
	key := "assistant:" + uuid.NewV7().String()
	if channel == string(models.ChannelWhatsApp) {
		return channels.Queue(ctx, channels.Message{Channel: channel, To: to, Text: clip(text, 4000), Key: key})
	}

	return telegram.Queue(ctx, to, telegram.Message{Key: key}.Line(clip(text, 4000)))
}

var (
	linkText  = regexp.MustCompile(`\[([^\]]+)\]\((/[^)\s]*)\)`)
	batchCode = regexp.MustCompile(`^[0-9a-f]{12}$`)
)

func Chat(ctx context.Context, userID uuid.UUID, channel, address, text string) (string, error) {
	chosen, err := tenancy.Chosen(ctx, userID)
	if err != nil {
		return "", err
	}
	if chosen == nil {
		return "Open the CRM once and pick a workspace, then message me again.", nil
	}
	return chatInWorkspace(ctx, *chosen, userID, channel, address, text)
}

func chatInWorkspace(ctx context.Context, workspaceID, userID uuid.UUID, channel, address, text string) (string, error) {
	tenant, user, err := tenancy.Member(ctx, workspaceID, userID)
	if err != nil {
		return "You are no longer a member of that workspace. Open the CRM to pick another.", nil
	}
	acting := tenancy.ActAs(ctx, tenant, &user, events.SourceAI)
	conversation := tenant.WorkspaceID.String() + ":" + userID.String() + ":" + channel + ":" + address
	epoch, _, _ := cache.Get[string](ctx, actions.AssistantEpochKey(tenant.WorkspaceID))
	historyKey := "assistant:history:" + conversation + ":" + epoch
	pendingKey := "assistant:pending:" + conversation + ":" + epoch + ":"

	word := strings.ToLower(strings.Trim(strings.TrimSpace(text), ".!"))
	decision, code, _ := strings.Cut(word, " ")
	if decision == "yes" || decision == "no" {
		code = strings.TrimSpace(code)
		if !batchCode.MatchString(code) {
			return "Include the confirmation code shown with the changes.", nil
		}
		key := pendingKey + code
		pending, found, err := cache.Get[[]uuid.UUID](ctx, key)
		if err != nil {
			return "", err
		}
		if !found {
			return "That confirmation code is no longer active in this conversation.", nil
		}
		claimed, err := cache.Add(ctx, key+":used", true, time.Hour)
		if err != nil {
			return "", err
		}
		if !claimed {
			return "That confirmation code is no longer active in this conversation.", nil
		}
		return decideAll(acting, tenant, pending, decision == "yes")
	}

	history, _, _ := cache.Get[[]ai.Turn](ctx, historyKey)
	reply, err := Converse(acting, tenant, user, text, history)
	if err != nil {
		return "", err
	}

	answer := linkText.ReplaceAllString(reply.Answer, "$1")
	var waiting []uuid.UUID
	var lines []string
	more := false
	for _, action := range reply.Actions {
		switch action.Status {
		case models.ActionProposed:
			if len(lines) >= 10 {
				more = true
				continue
			}
			waiting = append(waiting, action.ID)
			lines = append(lines, fmt.Sprintf("%d. %s", len(waiting), clip(action.Summary, 160)))
		case models.ActionApplied:
			if len(lines) < 10 {
				lines = append(lines, "Done: "+clip(action.Summary, 160))
			}
		}
	}
	if len(waiting) > 0 {
		code := waiting[0].String()[24:]
		if err := cache.Put(ctx, pendingKey+code, waiting, time.Hour); err != nil {
			return "", err
		}
		answer = fmt.Sprintf("Reply YES %s to confirm the listed changes, or NO %s to dismiss them.\n\n", code, code) + strings.Join(lines, "\n") + "\n\n" + clip(answer, 1200)
	} else if len(lines) > 0 {
		answer += "\n\n" + strings.Join(lines, "\n")
	}
	if more {
		answer += "\n\nMore proposals are in Suggestions in the CRM."
	}

	history = append(history, ai.Turn{Role: "user", Content: text}, ai.Turn{Role: "assistant", Content: answer})
	if len(history) > 12 {
		history = history[len(history)-12:]
	}
	_ = cache.Put(ctx, historyKey, history, 24*time.Hour)

	return answer, nil
}

func decideAll(ctx context.Context, tenant tenancy.Tenant, ids []uuid.UUID, confirm bool) (string, error) {
	var lines []string
	for _, id := range ids {
		action, err := Find(ctx, tenant, id)
		if err != nil || action.Status != models.ActionProposed {
			continue
		}
		if !confirm {
			if _, err := Dismiss(ctx, tenant, action); err != nil && !errors.Is(err, ErrDecided) {
				return "", err
			}
			continue
		}
		decided, err := Apply(ctx, tenant, action)
		if errors.Is(err, ErrDecided) {
			continue
		}
		if errors.Is(err, automations.ErrMovedOn) {
			lines = append(lines, "Could not: "+action.Summary+" ("+err.Error()+")")
			continue
		}
		if err != nil {
			return "", err
		}
		if decided.Status == models.ActionApplied {
			lines = append(lines, "Done: "+decided.Summary)
		} else {
			lines = append(lines, "Could not: "+decided.Summary+" ("+valueOf(decided.Error)+")")
		}
	}
	if !confirm {
		return "Dropped. Nothing was changed.", nil
	}
	if len(lines) == 0 {
		return "Those were already dealt with.", nil
	}

	return strings.Join(lines, "\n"), nil
}
