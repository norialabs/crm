package automations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/mail"
	"go.laravel.com/model"
	"go.laravel.com/workflow"

	"app/actions"
	"app/events"
	"app/handlers/messages"
	"app/handlers/records"
	"app/mails"
	"app/models"
	"app/notifications"
	"app/telegram"
	"app/tenancy"
)

func Dispatch(ctx context.Context, e events.Happened) error {
	if e.Source == events.SourceAutomation || !slices.Contains(models.AutomationTriggers, e.Type) {
		return nil
	}
	ctx = tenancy.Without(ctx)

	ids, err := tenancy.RunValue(ctx, e.WorkspaceID, func(ctx context.Context) ([]uuid.UUID, error) {
		return db.Select[uuid.UUID](ctx,
			"SELECT id FROM automations WHERE workspace_id = ? AND trigger = ? AND active AND deleted_at IS NULL ORDER BY created_at",
			e.WorkspaceID, e.Type)
	})
	if err != nil {
		return err
	}

	for _, id := range ids {
		job := RunAutomation{WorkspaceID: e.WorkspaceID, AutomationID: id, EventID: e.ID, Entity: e.Entity, RecordID: e.RecordID, Changes: e.Changes}
		if _, err := workflow.Start(ctx, job); err != nil {
			return err
		}
	}

	return nil
}

type RunAutomation struct {
	WorkspaceID  uuid.UUID       `json:"workspace_id"`
	AutomationID uuid.UUID       `json:"automation_id"`
	EventID      uuid.UUID       `json:"event_id"`
	Entity       models.Entity   `json:"entity"`
	RecordID     uuid.UUID       `json:"record_id"`
	Changes      []events.Change `json:"changes"`
}

func (RunAutomation) WorkflowName() string { return "automations.run" }

type automationEval struct {
	NoOp      bool        `json:"noop"`
	Skipped   bool        `json:"skipped"`
	Why       string      `json:"why"`
	Failed    string      `json:"failed"`
	ActionIDs []uuid.UUID `json:"action_ids"`
	Delays    []int32     `json:"delays"`
}

type actionResult struct {
	Failed string `json:"failed"`
}

func (j RunAutomation) Handle(run *workflow.Run) error {
	eval, err := run.Step("evaluate", j.evaluate,
		workflow.Tries(3),
		workflow.Backoff(30*time.Second, 5*time.Minute),
	)
	if err != nil {
		return err
	}
	if eval.NoOp {
		return nil
	}
	if eval.Skipped {
		return run.Do("record skipped", func(ctx context.Context) error {
			return j.recordStatus(ctx, "skipped", eval.Why)
		})
	}
	if eval.Failed != "" {
		return run.Do("record failed", func(ctx context.Context) error {
			return j.recordStatus(ctx, "failed", eval.Failed)
		})
	}

	type scheduledAction struct {
		id    uuid.UUID
		delay int32
	}
	var immediate []uuid.UUID
	var delayed []scheduledAction
	for i, actionID := range eval.ActionIDs {
		if eval.Delays[i] > 0 {
			delayed = append(delayed, scheduledAction{id: actionID, delay: eval.Delays[i]})
		} else {
			immediate = append(immediate, actionID)
		}
	}

	var failures []string
	for _, actionID := range immediate {
		result, err := run.Step(fmt.Sprintf("action %s", actionID), func(ctx context.Context) (actionResult, error) {
			if err := j.perform(ctx, actionID); err != nil {
				return actionResult{Failed: err.Error()}, nil
			}
			return actionResult{}, nil
		})
		if err != nil {
			return err
		}
		if result.Failed != "" {
			failures = append(failures, result.Failed)
		}
	}

	status, detail := "succeeded", ""
	if len(failures) > 0 {
		status, detail = "failed", strings.Join(failures, "; ")
	}
	if err := run.Do("record", func(ctx context.Context) error {
		return j.recordStatus(ctx, status, detail)
	}); err != nil {
		return err
	}

	slices.SortStableFunc(delayed, func(a, b scheduledAction) int {
		if a.delay < b.delay {
			return -1
		}
		if a.delay > b.delay {
			return 1
		}
		return 0
	})
	var delayedErr error
	for _, item := range delayed {
		target := run.StartedAt().Add(time.Duration(item.delay) * time.Minute)
		if err := run.SleepUntil(target, workflow.Named(fmt.Sprintf("delay %s", item.id))); err != nil {
			return err
		}
		if err := run.Do(fmt.Sprintf("action %s", item.id), func(ctx context.Context) error {
			return j.perform(ctx, item.id)
		}, workflow.Tries(3), workflow.Backoff(time.Minute, 10*time.Minute)); err != nil {
			delayedErr = errors.Join(delayedErr, err)
		}
	}

	return delayedErr
}

func (j RunAutomation) evaluate(ctx context.Context) (automationEval, error) {
	ctx = events.As(tenancy.Without(ctx), nil, events.SourceAutomation)

	automation, err := tenancy.RunValue(ctx, j.WorkspaceID, func(ctx context.Context) (models.Automation, error) {
		return model.Query[models.Automation]().
			WithQuery("conditions", func(q *model.Builder[models.AutomationCondition]) *model.Builder[models.AutomationCondition] {
				return q.OrderBy("position")
			}).
			WithQuery("actions", func(q *model.Builder[models.AutomationAction]) *model.Builder[models.AutomationAction] {
				return q.OrderBy("position").OrderBy("id")
			}).
			WhereEq("workspace_id", j.WorkspaceID).
			WhereEq("id", j.AutomationID).
			Scope(models.LiveAutomations).
			First(ctx)
	})
	if db.IsNotFound(err) {
		return automationEval{NoOp: true}, nil
	}
	if err != nil || !automation.Active {
		return automationEval{NoOp: true}, err
	}

	subject, err := Resolve(ctx, j.WorkspaceID, j.Entity, j.RecordID)
	if err != nil {
		return automationEval{Failed: err.Error()}, nil
	}

	if strings.HasPrefix(automation.Trigger, "call.") {
		for _, change := range j.Changes {
			if change.After != nil {
				subject.Fields[change.Field] = *change.After
			}
		}
	}
	if passed, why := Matches(subject, j.Changes, automation.Conditions); !passed {
		return automationEval{Skipped: true, Why: why}, nil
	}

	eval := automationEval{}
	for _, action := range automation.Actions {
		eval.ActionIDs = append(eval.ActionIDs, action.ID)
		eval.Delays = append(eval.Delays, action.DelayMinutes)
	}
	return eval, nil
}

func (j RunAutomation) perform(ctx context.Context, actionID uuid.UUID) error {
	ctx = events.As(tenancy.Without(ctx), nil, events.SourceAutomation)

	var automation models.Automation
	var action models.AutomationAction
	err := tenancy.Run(ctx, j.WorkspaceID, func(ctx context.Context) error {
		var err error
		automation, err = model.Query[models.Automation]().WhereEq("workspace_id", j.WorkspaceID).WhereEq("id", j.AutomationID).Scope(models.LiveAutomations).First(ctx)
		if err != nil {
			return err
		}
		action, err = model.Query[models.AutomationAction]().WhereEq("workspace_id", j.WorkspaceID).WhereEq("id", actionID).First(ctx)

		return err
	})
	if db.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !automation.Active {
		return nil
	}

	subject, err := Resolve(ctx, j.WorkspaceID, j.Entity, j.RecordID)
	if err != nil {
		return err
	}

	return Perform(ctx, automation, action, subject)
}

func (j RunAutomation) recordStatus(ctx context.Context, status, detail string) error {
	ctx = events.As(tenancy.Without(ctx), nil, events.SourceAutomation)
	automation, err := tenancy.RunValue(ctx, j.WorkspaceID, func(ctx context.Context) (models.Automation, error) {
		return model.Query[models.Automation]().WhereEq("workspace_id", j.WorkspaceID).WhereEq("id", j.AutomationID).First(ctx)
	})
	if db.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return j.record(ctx, automation, status, detail)
}

func (j RunAutomation) record(ctx context.Context, automation models.Automation, status, detail string) error {
	return tenancy.Run(ctx, j.WorkspaceID, func(ctx context.Context) error {
		run := models.AutomationRun{
			WorkspaceID: j.WorkspaceID, AutomationID: automation.ID, RecordEventID: optionalID(j.EventID),
			Entity: j.Entity, RecordID: j.RecordID, Status: status, Detail: clip(detail, 1024), RanAt: date.Now(ctx),
		}
		if err := model.Create(ctx, &run); err != nil {
			return err
		}
		if status == "skipped" {
			return nil
		}

		return model.Update(ctx, &automation, db.Values{"run_count": automation.RunCount + 1, "last_run_at": date.Now(ctx)})
	})
}

type Subject struct {
	WorkspaceID uuid.UUID
	Entity      models.Entity
	RecordID    uuid.UUID
	Fields      map[string]string
	DealID      *uuid.UUID
	ContactID   *uuid.UUID
	CompanyID   *uuid.UUID
	PartnerID   *uuid.UUID
	OwnerID     *uuid.UUID
	Values      map[string]string
}

func Resolve(ctx context.Context, workspaceID uuid.UUID, entity models.Entity, id uuid.UUID) (Subject, error) {
	return tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (Subject, error) {
		subject := Subject{WorkspaceID: workspaceID, Entity: entity, RecordID: id, Values: map[string]string{}}

		row, err := db.SelectOne[string](ctx, "SELECT row_to_json(t)::text FROM "+entity.Table()+" t WHERE workspace_id = ? AND id = ?", workspaceID, id)
		if err != nil {
			return subject, err
		}
		subject.Fields = flatten(row)
		for key, value := range subject.Fields {
			subject.Values[string(entity)+"."+key] = value
		}

		pick := func(field string) *uuid.UUID {
			if parsed, err := uuid.Parse(subject.Fields[field]); err == nil {
				return &parsed
			}
			return nil
		}

		switch entity {
		case models.EntityDeal:
			subject.DealID = &id
			subject.ContactID, subject.CompanyID, subject.PartnerID, subject.OwnerID = pick("contact_id"), pick("company_id"), pick("partner_id"), pick("owner_id")
		case models.EntityContact:
			subject.ContactID, subject.CompanyID, subject.PartnerID, subject.OwnerID = &id, pick("company_id"), pick("partner_id"), pick("owner_id")
		case models.EntityCompany:
			subject.CompanyID, subject.OwnerID = &id, pick("owner_id")
		case models.EntityPartner:
			subject.PartnerID, subject.OwnerID = &id, pick("owner_id")
		case models.EntityActivity:
			subject.DealID, subject.ContactID, subject.CompanyID, subject.PartnerID = pick("deal_id"), pick("contact_id"), pick("company_id"), pick("partner_id")
			subject.OwnerID = pick("assignee_id")
		case models.EntityMessage, models.EntityQuote:
			subject.DealID, subject.ContactID, subject.CompanyID, subject.PartnerID = pick("deal_id"), pick("contact_id"), pick("company_id"), pick("partner_id")
		}

		if subject.DealID != nil && entity != models.EntityDeal {
			deal, err := model.Query[models.Deal]().WhereEq("workspace_id", workspaceID).WhereEq("id", *subject.DealID).First(ctx)
			if err == nil {
				if subject.ContactID == nil {
					subject.ContactID = deal.ContactID
				}
				if subject.CompanyID == nil {
					subject.CompanyID = deal.CompanyID
				}
				if subject.OwnerID == nil {
					subject.OwnerID = &deal.OwnerID
				}
				subject.Values["deal.title"] = deal.Title
			}
		}

		if subject.ContactID != nil {
			contact, err := model.Query[models.Contact]().WhereEq("workspace_id", workspaceID).WhereEq("id", *subject.ContactID).First(ctx)
			if err == nil {
				subject.Values["contact.first_name"] = contact.FirstName
				subject.Values["contact.name"] = contact.FullName()
				if subject.OwnerID == nil {
					subject.OwnerID = contact.OwnerID
				}
			}
		}
		if subject.CompanyID != nil {
			company, err := model.Query[models.Company]().WhereEq("workspace_id", workspaceID).WhereEq("id", *subject.CompanyID).First(ctx)
			if err == nil {
				subject.Values["company.name"] = company.Name
			}
		}
		if subject.OwnerID != nil {
			owner, err := model.Find[models.User](ctx, *subject.OwnerID)
			if err == nil {
				subject.Values["owner.name"] = owner.Name
				subject.Values["owner.first_name"] = strings.Fields(owner.Name + " ")[0]
			}
		}
		if entity == models.EntityDeal {
			subject.Values["deal.title"] = subject.Fields["title"]
		}

		return subject, nil
	})
}

func Matches(subject Subject, changes []events.Change, conditions []models.AutomationCondition) (bool, string) {
	for _, condition := range conditions {
		field := strings.TrimSpace(condition.Field)
		actual, present := subject.Fields[field]
		if strings.Contains(field, ".") {
			actual, present = subject.Values[field]
		}
		expected := ""
		if condition.Value != nil {
			expected = strings.TrimSpace(*condition.Value)
		}

		changed, changedTo := false, ""
		for _, change := range changes {
			if change.Field == field {
				changed = true
				if change.After != nil {
					changedTo = *change.After
				}
			}
		}

		var ok bool
		switch condition.Operator {
		case "equals":
			ok = strings.EqualFold(actual, expected)
		case "not_equals":
			ok = !strings.EqualFold(actual, expected)
		case "contains":
			ok = strings.Contains(strings.ToLower(actual), strings.ToLower(expected))
		case "greater_than", "less_than":
			left, errLeft := strconv.ParseFloat(actual, 64)
			right, errRight := strconv.ParseFloat(expected, 64)
			ok = errLeft == nil && errRight == nil && ((condition.Operator == "greater_than" && left > right) || (condition.Operator == "less_than" && left < right))
		case "is_set":
			ok = present && actual != ""
		case "is_not_set":
			ok = !present || actual == ""
		case "changed":
			ok = changed
		case "changed_to":
			ok = changed && strings.EqualFold(changedTo, expected)
		}
		if !ok {
			return false, fmt.Sprintf("%s %s %s did not hold", field, condition.Operator, expected)
		}
	}

	return true, ""
}

var placeholder = regexp.MustCompile(`\{\{\s*([a-z_]+\.[a-z_]+)\s*\}\}`)

func Fill(text string, subject Subject) string {
	return placeholder.ReplaceAllStringFunc(text, func(match string) string {
		key := placeholder.FindStringSubmatch(match)[1]
		return subject.Values[key]
	})
}

var ErrNoRecipient = errors.New("there is no contact to send to")

func Perform(ctx context.Context, automation models.Automation, action models.AutomationAction, subject Subject) error {
	creator, user, err := tenancy.Member(ctx, subject.WorkspaceID, automation.CreatorID)
	if err != nil {
		return err
	}
	ctx = tenancy.ActAs(ctx, creator, &user, events.SourceAutomation)
	subject, err = Resolve(ctx, subject.WorkspaceID, subject.Entity, subject.RecordID)
	if err != nil {
		return err
	}
	actor := automation.CreatorID
	if subject.OwnerID != nil {
		actor = *subject.OwnerID
	}

	text := func(value *string) string {
		if value == nil {
			return ""
		}
		return Fill(*value, subject)
	}

	switch action.Kind {
	case "create_task":
		return tenancy.Run(ctx, subject.WorkspaceID, func(ctx context.Context) error {
			assignee := action.AssigneeID
			if assignee == nil {
				assignee = subject.OwnerID
			}
			days := int32(1)
			if action.DueInDays != nil {
				days = *action.DueInDays
			}
			due := date.Now(ctx).Add(time.Duration(days) * 24 * time.Hour)
			subjectLine := clipped(text(action.Subject), 256)
			if subjectLine == "" {
				subjectLine = "Follow up"
			}
			task := models.Activity{
				WorkspaceID: subject.WorkspaceID, Kind: models.ActivityTask, Subject: subjectLine, Body: optional(text(action.Body)),
				DueAt: &due, AssigneeID: assignee, CreatorID: automation.CreatorID,
				DealID: subject.DealID, CompanyID: subject.CompanyID, ContactID: subject.ContactID, PartnerID: subject.PartnerID,
			}
			return model.Create(ctx, &task)
		})
	case "create_object":
		if action.ObjectTypeID == nil {
			return errors.New("pick a record type to create")
		}
		return tenancy.Run(ctx, subject.WorkspaceID, func(ctx context.Context) error {
			kind, err := model.Query[models.ObjectType]().
				WhereEq("workspace_id", subject.WorkspaceID).
				WhereEq("id", *action.ObjectTypeID).
				Scope(models.ActiveObjectTypes).
				First(ctx)
			if err != nil {
				return err
			}
			if subject.DealID != nil {
				existing, err := model.Query[models.Object]().
					WhereEq("workspace_id", subject.WorkspaceID).
					WhereEq("object_type_id", kind.ID).
					WhereEq("deal_id", *subject.DealID).
					Scope(models.LiveObjects).Count(ctx)
				if err != nil {
					return err
				}
				if existing > 0 {
					return nil
				}
			}
			owner := action.AssigneeID
			if owner == nil {
				owner = subject.OwnerID
			}
			name := clipped(text(action.Subject), 256)
			if name == "" {
				label := strings.TrimSpace(subject.Values["deal.title"])
				if label == "" {
					label = strings.TrimSpace(subject.Fields["title"])
				}
				if label == "" {
					label = strings.TrimSpace(subject.Fields["name"])
				}
				if label != "" {
					name = clipped(kind.Singular+" - "+label, 256)
				} else {
					name = kind.Singular
				}
			}
			object := models.Object{
				WorkspaceID: subject.WorkspaceID, ObjectTypeID: kind.ID, Name: name, OwnerID: owner,
				CompanyID: subject.CompanyID, ContactID: subject.ContactID, DealID: subject.DealID, Notes: optional(text(action.Body)),
			}
			if err := model.Create(ctx, &object); err != nil {
				return err
			}
			return events.Record(ctx, subject.WorkspaceID, models.EntityObject, object.ID, "created")
		})
	case "send_email", "send_whatsapp", "send_sms":
		if subject.ContactID == nil {
			return ErrNoRecipient
		}
		tenant, err := tenancy.System(ctx, subject.WorkspaceID, actor)
		if err != nil {
			return err
		}
		channel := models.Channel(strings.TrimPrefix(action.Kind, "send_"))
		form := messages.Outgoing{Channel: channel, Body: text(action.Body)}
		if channel == models.ChannelEmail {
			form.Subject = optional(text(action.Subject))
		}
		if !consented(ctx, subject.WorkspaceID, *subject.ContactID, channel) {
			return fmt.Errorf("the contact has opted out of %s", channel)
		}
		_, err = messages.Send(ctx, tenant, models.EntityContact, *subject.ContactID, form)
		return err
	case "notify_owner":
		if subject.OwnerID == nil {
			return errors.New("the record has no owner")
		}
		owner, err := model.Find[models.User](ctx, *subject.OwnerID)
		if err != nil {
			return err
		}
		workspaceName := ""
		if workspace, err := model.Find[models.Workspace](ctx, subject.WorkspaceID); err == nil {
			workspaceName = workspace.Name
		}
		return mail.To(mail.Address{Name: owner.Name, Email: owner.Email}).Queue(ctx, mails.AutomationEmail{
			From: mails.From(ctx, workspaceName), Subject: clipped(text(action.Subject), 200), Body: text(action.Body), Automation: automation.Name, Workspace: workspaceName,
		})
	case "notify_team":
		workspace, err := model.Find[models.Workspace](ctx, subject.WorkspaceID)
		if err != nil {
			return err
		}
		return notifications.Alert(ctx, workspace, models.AlertAutomations, telegram.Titled("⚙️", automation.Name).Headline(text(action.Subject)).Line(text(action.Body)))
	case "assign_owner":
		return assign(ctx, subject, action)
	case "add_tag":
		if action.TagID == nil || !subject.Entity.Linkable() {
			return errors.New("pick a tag, on a deal, contact, company or partner")
		}
		tenant := creator
		return tenant.Scope(ctx, func(ctx context.Context) error {
			current, err := records.TagsByRecord(ctx, tenant, subject.Entity, []uuid.UUID{subject.RecordID})
			if err != nil {
				return err
			}
			wanted := []uuid.UUID{*action.TagID}
			for _, tag := range current[subject.RecordID.String()] {
				if tag.ID != *action.TagID {
					wanted = append(wanted, tag.ID)
				}
			}
			return records.SetTags(ctx, tenant, subject.Entity, subject.RecordID, wanted)
		})
	case "set_stage":
		if action.StageID == nil || subject.DealID == nil {
			return errors.New("set a stage, on a deal")
		}
		return tenancy.Run(ctx, subject.WorkspaceID, func(ctx context.Context) error {
			deal, err := model.Query[models.Deal]().WhereEq("workspace_id", subject.WorkspaceID).WhereEq("id", *subject.DealID).Scope(models.OpenDeals).First(ctx)
			if db.IsNotFound(err) {
				return nil
			}
			if err != nil {
				return err
			}
			stage, err := model.Query[models.PipelineStage]().WhereEq("workspace_id", subject.WorkspaceID).WhereEq("id", *action.StageID).Scope(models.ActiveStages).First(ctx)
			if err != nil {
				return err
			}
			_, err = actions.MoveToStage(ctx, deal, stage, automation.CreatorID)
			return err
		})
	case "set_field":
		if action.Field == nil || !subject.Entity.Linkable() {
			return errors.New("pick a field, on a deal, contact, company or partner")
		}
		tenant := creator
		return tenant.Scope(ctx, func(ctx context.Context) error {
			fields, err := records.ActiveFields(ctx, tenant, subject.Entity)
			if err != nil {
				return err
			}
			for _, field := range fields {
				if field.Key == *action.Field {
					return records.SaveValues(ctx, tenant, subject.Entity, subject.RecordID, map[string][]string{field.ID.String(): {text(action.Value)}})
				}
			}
			return fmt.Errorf("there is no %s field", *action.Field)
		})
	case "enroll_sequence":
		if action.SequenceID == nil || subject.ContactID == nil {
			return errors.New("pick a sequence, for a record with a contact")
		}
		_, err := Enroll(ctx, subject.WorkspaceID, *action.SequenceID, *subject.ContactID, subject.DealID, automation.CreatorID)
		if errors.Is(err, ErrAlreadyEnrolled) {
			return nil
		}
		return err
	case "ai_summary", "ai_draft":
		return Assist(ctx, automation, action, subject)
	}

	return fmt.Errorf("unknown action %s", action.Kind)
}

type Written struct {
	Stop      string
	HandedOff bool
	Applied   bool
	Failure   string
}

var WriteStep = func(ctx context.Context, enrollment models.SequenceEnrollment, sequence models.Sequence, step models.SequenceStep) (Written, error) {
	return Written{Stop: "The follow-up writer is off, and this step is written by it."}, nil
}

var Assist = func(ctx context.Context, automation models.Automation, action models.AutomationAction, subject Subject) error {
	return errors.New("AI actions are not available")
}

func assign(ctx context.Context, subject Subject, action models.AutomationAction) error {
	if !subject.Entity.Linkable() {
		return errors.New("only deals, contacts, companies and partners have owners")
	}

	return tenancy.Run(ctx, subject.WorkspaceID, func(ctx context.Context) error {
		owner := action.AssigneeID
		if owner == nil {
			next, err := db.SelectOne[uuid.UUID](ctx, `SELECT m.user_id FROM memberships m
                LEFT JOIN deals d ON d.workspace_id = m.workspace_id AND d.owner_id = m.user_id AND d.status = 'open' AND d.deleted_at IS NULL
                WHERE m.workspace_id = ? AND m.deleted_at IS NULL
                GROUP BY m.user_id ORDER BY count(d.id), m.user_id LIMIT 1`, subject.WorkspaceID)
			if err != nil {
				return err
			}
			owner = &next
		}

		switch subject.Entity {
		case models.EntityDeal:
			deal, err := model.Query[models.Deal]().WhereEq("workspace_id", subject.WorkspaceID).WhereEq("id", subject.RecordID).First(ctx)
			if err != nil {
				return err
			}
			return model.Update(ctx, &deal, db.Values{"owner_id": *owner})
		case models.EntityContact:
			contact, err := model.Query[models.Contact]().WhereEq("workspace_id", subject.WorkspaceID).WhereEq("id", subject.RecordID).First(ctx)
			if err != nil {
				return err
			}
			return model.Update(ctx, &contact, db.Values{"owner_id": *owner})
		case models.EntityCompany:
			company, err := model.Query[models.Company]().WhereEq("workspace_id", subject.WorkspaceID).WhereEq("id", subject.RecordID).First(ctx)
			if err != nil {
				return err
			}
			return model.Update(ctx, &company, db.Values{"owner_id": *owner})
		}

		partner, err := model.Query[models.Partner]().WhereEq("workspace_id", subject.WorkspaceID).WhereEq("id", subject.RecordID).First(ctx)
		if err != nil {
			return err
		}
		return model.Update(ctx, &partner, db.Values{"owner_id": *owner})
	})
}

var ErrAlreadyEnrolled = errors.New("the contact is already in this sequence")

var Workflows = []any{SequenceRun{}, RunAutomation{}}

type SequenceRun struct {
	WorkspaceID   uuid.UUID `json:"workspace_id"`
	EnrollmentID  uuid.UUID `json:"enrollment_id"`
	StartPosition int32     `json:"start_position"`
	Delay         int64     `json:"delay"`
}

type StepDecision struct {
	Approved bool   `json:"approved"`
	Failure  string `json:"failure"`
}

func StepDecisionFor(enrollmentID uuid.UUID, position int32) workflow.Token[StepDecision] {
	return workflow.Token[StepDecision](fmt.Sprintf("sequences.%s.%d.decision", enrollmentID, position))
}

func sequenceRunKey(enrollmentID uuid.UUID) string {
	return "sequence-enrollment." + enrollmentID.String()
}

func (SequenceRun) WorkflowName() string { return "automations.sequence" }

func (s SequenceRun) Handle(run *workflow.Run) error {
	position := s.StartPosition
	for {
		waiting, err := run.Step(fmt.Sprintf("await %d", position), func(ctx context.Context) (seqWait, error) {
			return s.await(ctx, position)
		})
		if err != nil {
			return err
		}
		if waiting.Done {
			return nil
		}
		if waiting.WakeAt != nil && waiting.WakeAt.After(waiting.Now) {
			if err := run.SleepUntil(*waiting.WakeAt, workflow.Named(fmt.Sprintf("sleep %d", position))); err != nil {
				return err
			}
		}
		outcome, err := run.Step(fmt.Sprintf("send %d", position), func(ctx context.Context) (seqOutcome, error) {
			return s.send(ctx, position)
		})
		if err != nil {
			return err
		}
		if outcome.Done {
			return nil
		}
		if outcome.HandedOff {
			decision, err := run.WaitFor(StepDecisionFor(s.EnrollmentID, position))
			if err != nil {
				return err
			}
			if decision.Failure != "" || !decision.Approved {
				return run.Do("stop", func(ctx context.Context) error {
					return s.finish(ctx, position, decision)
				})
			}
		}
		if err := run.Do(fmt.Sprintf("advance %d", position), func(ctx context.Context) error {
			return s.advance(ctx, position)
		}); err != nil {
			return err
		}
		position++
	}
}

func ResumeStepDecision(ctx context.Context, enrollmentID uuid.UUID, position int32, decision StepDecision) error {
	token := StepDecisionFor(enrollmentID, position)
	for _, wait := range []time.Duration{0, 50 * time.Millisecond, 150 * time.Millisecond, 300 * time.Millisecond} {
		if wait > 0 {
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		resumed, err := workflow.Resume(ctx, token, decision)
		if err != nil || resumed != workflow.ResumeNotFound {
			return err
		}
	}
	return nil
}

func (s SequenceRun) Failed(ctx context.Context, err error) error {
	ctx = events.As(tenancy.Without(ctx), nil, events.SourceAutomation)
	return tenancy.Run(ctx, s.WorkspaceID, func(ctx context.Context) error {
		_, err := model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", s.WorkspaceID).WhereEq("id", s.EnrollmentID).WhereEq("status", "active").
			Update(ctx, db.Values{"status": "stopped", "next_run_at": nil, "stopped_reason": clip("A step was interrupted. Check whether its message went out before enrolling them again.", 256)})
		return err
	})
}

type seqWait struct {
	Done   bool       `json:"done"`
	Now    time.Time  `json:"now"`
	WakeAt *time.Time `json:"wake_at,omitempty"`
}

type seqOutcome struct {
	Done      bool `json:"done"`
	HandedOff bool `json:"handed_off"`
}

func (s SequenceRun) await(ctx context.Context, position int32) (seqWait, error) {
	ctx = events.As(tenancy.Without(ctx), nil, events.SourceAutomation)
	return tenancy.RunValue(ctx, s.WorkspaceID, func(ctx context.Context) (seqWait, error) {
		enrollment, err := model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", s.WorkspaceID).WhereEq("id", s.EnrollmentID).First(ctx)
		if db.IsNotFound(err) {
			return seqWait{Done: true}, nil
		}
		if err != nil {
			return seqWait{}, err
		}
		if enrollment.Status != "active" {
			return seqWait{Done: true}, nil
		}
		sequence, err := sequenceOf(ctx, enrollment)
		if err != nil {
			return seqWait{}, err
		}
		if sequence.DeletedAt != nil || !sequence.Active {
			if err := stopAny(ctx, enrollment, "The sequence was paused."); err != nil {
				return seqWait{}, err
			}
			return seqWait{Done: true}, nil
		}
		if int(position) >= len(sequence.Steps) {
			if err := complete(ctx, enrollment); err != nil {
				return seqWait{}, err
			}
			return seqWait{Done: true}, nil
		}
		now := date.Now(ctx)
		wakeAt := enrollment.NextRunAt
		if wakeAt == nil && sequence.Steps[position].WaitDays > 0 {
			next := now.Add(time.Duration(sequence.Steps[position].WaitDays) * 24 * time.Hour)
			wakeAt = &next
		}
		return seqWait{Now: now, WakeAt: wakeAt}, nil
	})
}

func (s SequenceRun) send(ctx context.Context, position int32) (seqOutcome, error) {
	ctx = events.As(tenancy.Without(ctx), nil, events.SourceAutomation)
	return tenancy.RunValue(ctx, s.WorkspaceID, func(ctx context.Context) (seqOutcome, error) {
		enrollment, err := model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", s.WorkspaceID).WhereEq("id", s.EnrollmentID).First(ctx)
		if db.IsNotFound(err) {
			return seqOutcome{Done: true}, nil
		}
		if err != nil {
			return seqOutcome{}, err
		}
		if enrollment.Status != "active" {
			return seqOutcome{Done: true}, nil
		}
		sequence, err := sequenceOf(ctx, enrollment)
		if err != nil {
			return seqOutcome{}, err
		}
		if sequence.DeletedAt != nil || !sequence.Active {
			if err := stopAny(ctx, enrollment, "The sequence was paused."); err != nil {
				return seqOutcome{}, err
			}
			return seqOutcome{Done: true}, nil
		}
		if int(position) >= len(sequence.Steps) {
			if err := complete(ctx, enrollment); err != nil {
				return seqOutcome{}, err
			}
			return seqOutcome{Done: true}, nil
		}
		step := sequence.Steps[position]

		held, err := hold(ctx, enrollment)
		if err != nil || !held {
			return seqOutcome{Done: true}, err
		}

		tenant, user, err := tenancy.Member(ctx, s.WorkspaceID, enrollment.EnrollerID)
		if err != nil {
			if endErr := end(ctx, enrollment, "stopped", "The person who enrolled them left the workspace."); endErr != nil {
				return seqOutcome{}, endErr
			}
			return seqOutcome{Done: true}, nil
		}
		acting := tenancy.ActAs(ctx, tenant, &user, events.SourceAutomation)
		if err := tenant.Scope(acting, func(ctx context.Context) error {
			_, _, err := Awaiting(ctx, s.WorkspaceID, enrollment.ID, position, step.ID)
			return err
		}); err != nil {
			if errors.Is(err, ErrMovedOn) {
				if endErr := end(ctx, enrollment, "stopped", "The sequence changed before this step ran."); endErr != nil {
					return seqOutcome{}, endErr
				}
				return seqOutcome{Done: true}, nil
			}
			return seqOutcome{}, err
		}
		subject, err := Resolve(acting, s.WorkspaceID, models.EntityContact, enrollment.ContactID)
		if err != nil {
			if endErr := end(ctx, enrollment, "stopped", "The contact is gone."); endErr != nil {
				return seqOutcome{}, endErr
			}
			return seqOutcome{Done: true}, nil
		}
		if enrollment.DealID != nil {
			subject.DealID = enrollment.DealID
		}

		var stepErr error
		if step.WrittenByAI && step.Channel != "task" {
			if !consented(ctx, s.WorkspaceID, enrollment.ContactID, models.Channel(step.Channel)) {
				if endErr := end(ctx, enrollment, "stopped", "The contact opted out of "+step.Channel+"."); endErr != nil {
					return seqOutcome{}, endErr
				}
				return seqOutcome{Done: true}, nil
			}
			written, err := WriteStep(ctx, enrollment, sequence, step)
			switch {
			case written.HandedOff && !written.Applied:
				return seqOutcome{HandedOff: true}, err
			case err != nil:
				return seqOutcome{}, errors.Join(err, release(ctx, enrollment, dueOf(enrollment)))
			case written.Failure != "":
				if endErr := end(ctx, enrollment, "stopped", written.Failure); endErr != nil {
					return seqOutcome{}, endErr
				}
				return seqOutcome{Done: true}, nil
			case written.Stop != "":
				if endErr := end(ctx, enrollment, "stopped", written.Stop); endErr != nil {
					return seqOutcome{}, endErr
				}
				return seqOutcome{Done: true}, nil
			}
		} else if step.Channel == "task" {
			stepErr = tenant.Scope(acting, func(ctx context.Context) error {
				if err := tenancy.LockMember(ctx, s.WorkspaceID, enrollment.EnrollerID); err != nil {
					return err
				}
				if _, _, err := Awaiting(ctx, s.WorkspaceID, enrollment.ID, position, step.ID); err != nil {
					return err
				}
				due := date.Now(ctx)
				task := models.Activity{
					WorkspaceID: s.WorkspaceID, Kind: models.ActivityTask, Subject: clipped(Fill(valueOr(step.Subject, "Sequence step"), subject), 256),
					Body: optional(Fill(step.Body, subject)), DueAt: &due, AssigneeID: &enrollment.EnrollerID, CreatorID: enrollment.EnrollerID,
					ContactID: &enrollment.ContactID, DealID: enrollment.DealID, CompanyID: subject.CompanyID,
				}
				return model.Create(ctx, &task)
			})
		} else {
			channel := models.Channel(step.Channel)
			if !consented(ctx, s.WorkspaceID, enrollment.ContactID, channel) {
				if endErr := end(ctx, enrollment, "stopped", "The contact opted out of "+step.Channel+"."); endErr != nil {
					return seqOutcome{}, endErr
				}
				return seqOutcome{Done: true}, nil
			}
			form := messages.Outgoing{Channel: channel, Body: Fill(step.Body, subject)}
			if channel == models.ChannelEmail {
				form.Subject = optional(Fill(valueOr(step.Subject, sequence.Name), subject))
			}
			delivery := Delivery(acting, enrollment, step.ID)
			_, stepErr = messages.Send(delivery, tenant, models.EntityContact, enrollment.ContactID, form)
		}
		if stepErr != nil {
			if endErr := end(ctx, enrollment, "stopped", clipped(stepErr.Error(), 256)); endErr != nil {
				return seqOutcome{}, endErr
			}
			return seqOutcome{Done: true}, nil
		}

		return seqOutcome{}, nil
	})
}

func (s SequenceRun) finish(ctx context.Context, position int32, decision StepDecision) error {
	ctx = events.As(tenancy.Without(ctx), nil, events.SourceAutomation)
	return tenancy.Run(ctx, s.WorkspaceID, func(ctx context.Context) error {
		enrollment, err := model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", s.WorkspaceID).WhereEq("id", s.EnrollmentID).First(ctx)
		if err != nil {
			return err
		}
		reason := decision.Failure
		if reason == "" {
			reason = fmt.Sprintf("The message drafted for step %d was dismissed.", position+1)
		}
		return end(ctx, enrollment, "stopped", reason)
	})
}

func (s SequenceRun) advance(ctx context.Context, position int32) error {
	ctx = events.As(tenancy.Without(ctx), nil, events.SourceAutomation)
	return tenancy.Run(ctx, s.WorkspaceID, func(ctx context.Context) error {
		enrollment, err := model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", s.WorkspaceID).WhereEq("id", s.EnrollmentID).First(ctx)
		if err != nil {
			return err
		}
		if enrollment.Status != "active" {
			return nil
		}
		sequence, err := sequenceOf(ctx, enrollment)
		if err != nil {
			return err
		}
		return moveOn(ctx, enrollment, sequence)
	})
}

func dueOf(enrollment models.SequenceEnrollment) *time.Time {
	return enrollment.NextRunAt
}

func Enroll(ctx context.Context, workspaceID, sequenceID, contactID uuid.UUID, dealID *uuid.UUID, enrollerID uuid.UUID) (models.SequenceEnrollment, error) {
	return tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (models.SequenceEnrollment, error) {
		sequence, err := model.Query[models.Sequence]().
			WithQuery("steps", func(q *model.Builder[models.SequenceStep]) *model.Builder[models.SequenceStep] {
				return q.OrderBy("position")
			}).
			WhereEq("workspace_id", workspaceID).WhereEq("id", sequenceID).Scope(models.LiveSequences).First(ctx)
		if err != nil {
			return models.SequenceEnrollment{}, err
		}
		if !sequence.Active || len(sequence.Steps) == 0 {
			return models.SequenceEnrollment{}, errors.New("this sequence is paused or has no steps")
		}

		active, err := model.Query[models.SequenceEnrollment]().
			WhereEq("workspace_id", workspaceID).WhereEq("sequence_id", sequenceID).WhereEq("contact_id", contactID).WhereEq("status", "active").Exists(ctx)
		if err != nil {
			return models.SequenceEnrollment{}, err
		}
		if active {
			return models.SequenceEnrollment{}, ErrAlreadyEnrolled
		}

		next := date.Now(ctx).Add(time.Duration(sequence.Steps[0].WaitDays) * 24 * time.Hour)
		enrollment := models.SequenceEnrollment{
			WorkspaceID: workspaceID, SequenceID: sequenceID, ContactID: contactID, DealID: dealID,
			EnrollerID: enrollerID, NextRunAt: &next,
		}
		if err := model.Create(ctx, &enrollment); err != nil {
			return enrollment, err
		}

		return enrollment, startSequenceRun(ctx, enrollment, 0, 0)
	})
}

func startSequenceRun(ctx context.Context, enrollment models.SequenceEnrollment, position int32, delay time.Duration) error {
	started, err := workflow.StartOnce(ctx, sequenceRunKey(enrollment.ID), SequenceRun{
		WorkspaceID: enrollment.WorkspaceID, EnrollmentID: enrollment.ID, StartPosition: position, Delay: int64(delay),
	})
	if err != nil {
		return err
	}
	runID, err := uuid.Parse(string(started.ID))
	if err != nil {
		return err
	}
	_, err = model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", enrollment.WorkspaceID).WhereEq("id", enrollment.ID).
		Update(ctx, db.Values{"workflow_run_id": runID})
	return err
}

func RestartSequence(ctx context.Context, enrollment models.SequenceEnrollment, position int32, delay time.Duration) error {
	return startSequenceRun(ctx, enrollment, position, delay)
}

func CancelSequence(ctx context.Context, workspaceID, enrollmentID uuid.UUID, reason string) error {
	enrollment, err := model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", workspaceID).WhereEq("id", enrollmentID).First(ctx)
	if err != nil || enrollment.WorkflowRunID == nil {
		return err
	}
	_, err = workflow.Cancel(ctx, workflow.RunID(enrollment.WorkflowRunID.String()), reason)
	return err
}

func complete(ctx context.Context, enrollment models.SequenceEnrollment) error {
	return tenancy.Run(ctx, enrollment.WorkspaceID, func(ctx context.Context) error {
		_, err := model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", enrollment.WorkspaceID).
			WhereEq("id", enrollment.ID).WhereEq("status", "active").
			Update(ctx, db.Values{"status": "completed", "next_run_at": nil})
		return err
	})
}

func AdvanceSequences(ctx context.Context) error {
	_, err := workflow.From(ctx).Recover(ctx)
	return err
}

func sequenceOf(ctx context.Context, enrollment models.SequenceEnrollment) (models.Sequence, error) {
	return tenancy.RunValue(ctx, enrollment.WorkspaceID, func(ctx context.Context) (models.Sequence, error) {
		return model.Query[models.Sequence]().
			WithQuery("steps", func(q *model.Builder[models.SequenceStep]) *model.Builder[models.SequenceStep] {
				return q.OrderBy("position").OrderBy("id")
			}).
			WhereEq("workspace_id", enrollment.WorkspaceID).WhereEq("id", enrollment.SequenceID).First(ctx)
	})
}

func hold(ctx context.Context, enrollment models.SequenceEnrollment) (bool, error) {
	return tenancy.RunValue(ctx, enrollment.WorkspaceID, func(ctx context.Context) (bool, error) {
		held, err := model.Query[models.SequenceEnrollment]().
			WhereEq("workspace_id", enrollment.WorkspaceID).WhereEq("id", enrollment.ID).
			WhereEq("status", "active").WhereEq("step_position", enrollment.StepPosition).
			WhereNotNull("next_run_at").
			Update(ctx, db.Values{"next_run_at": nil})
		return held == 1, err
	})
}

func stopAny(ctx context.Context, enrollment models.SequenceEnrollment, reason string) error {
	return tenancy.Run(ctx, enrollment.WorkspaceID, func(ctx context.Context) error {
		_, err := model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", enrollment.WorkspaceID).
			WhereEq("id", enrollment.ID).WhereEq("status", "active").
			Update(ctx, db.Values{"status": "stopped", "next_run_at": nil, "stopped_reason": optional(reason)})
		return err
	})
}

func release(ctx context.Context, enrollment models.SequenceEnrollment, due *time.Time) error {
	return tenancy.Run(ctx, enrollment.WorkspaceID, func(ctx context.Context) error {
		_, err := model.Query[models.SequenceEnrollment]().
			WhereEq("workspace_id", enrollment.WorkspaceID).WhereEq("id", enrollment.ID).
			WhereEq("status", "active").WhereEq("step_position", enrollment.StepPosition).WhereNull("next_run_at").
			Update(ctx, db.Values{"next_run_at": due})
		return err
	})
}

func end(ctx context.Context, enrollment models.SequenceEnrollment, status, reason string) error {
	return tenancy.Run(ctx, enrollment.WorkspaceID, func(ctx context.Context) error {
		_, err := model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", enrollment.WorkspaceID).
			WhereEq("id", enrollment.ID).WhereEq("status", "active").
			WhereEq("step_position", enrollment.StepPosition).WhereNull("next_run_at").
			Update(ctx, db.Values{"status": status, "next_run_at": nil, "stopped_reason": optional(reason)})
		return err
	})
}

func moveOn(ctx context.Context, enrollment models.SequenceEnrollment, sequence models.Sequence) error {
	nextPosition := enrollment.StepPosition + 1
	values := db.Values{"step_position": nextPosition, "status": "completed", "next_run_at": nil}
	if int(nextPosition) < len(sequence.Steps) {
		values["status"] = "active"
		values["next_run_at"] = date.Now(ctx).Add(time.Duration(sequence.Steps[nextPosition].WaitDays) * 24 * time.Hour)
	}

	return tenancy.Run(ctx, enrollment.WorkspaceID, func(ctx context.Context) error {
		_, err := model.Query[models.SequenceEnrollment]().
			WhereEq("workspace_id", enrollment.WorkspaceID).WhereEq("id", enrollment.ID).
			WhereEq("status", "active").WhereEq("step_position", enrollment.StepPosition).
			Update(ctx, values)
		return err
	})
}

var ErrMovedOn = errors.New("the sequence has moved on or stopped since this step was written")

func Delivery(ctx context.Context, enrollment models.SequenceEnrollment, stepID uuid.UUID) context.Context {
	return messages.WithDeliveryAttempt(ctx, fmt.Sprintf("sequence-%s-%d", enrollment.ID, enrollment.StepPosition), func(ctx context.Context) error {
		if err := tenancy.LockMember(ctx, enrollment.WorkspaceID, enrollment.EnrollerID); err != nil {
			return err
		}
		_, step, err := Awaiting(ctx, enrollment.WorkspaceID, enrollment.ID, enrollment.StepPosition, stepID)
		if err != nil {
			return err
		}
		allowed, reason, err := actions.Reachable(ctx, enrollment.WorkspaceID, enrollment.ContactID, models.Channel(step.Channel), true)
		if err == nil && !allowed {
			return errors.New(reason)
		}
		return err
	})
}

func Awaiting(ctx context.Context, workspaceID, enrollmentID uuid.UUID, position int32, stepID uuid.UUID) (models.SequenceEnrollment, models.SequenceStep, error) {
	var step models.SequenceStep
	enrollment, err := model.Query[models.SequenceEnrollment]().
		WhereEq("workspace_id", workspaceID).WhereEq("id", enrollmentID).First(ctx)
	if err != nil {
		if db.IsNotFound(err) {
			err = ErrMovedOn
		}
		return enrollment, step, err
	}
	sequence, err := model.Query[models.Sequence]().WhereEq("workspace_id", workspaceID).
		WhereEq("id", enrollment.SequenceID).WhereEq("active", true).WhereNull("deleted_at").
		LockForUpdate().First(ctx)
	if err == nil {
		step, err = model.Query[models.SequenceStep]().WhereEq("workspace_id", workspaceID).
			WhereEq("sequence_id", sequence.ID).WhereEq("id", stepID).WhereEq("position", position).First(ctx)
	}
	if err != nil {
		if db.IsNotFound(err) {
			err = ErrMovedOn
		}
		return enrollment, step, err
	}
	enrollment, err = model.Query[models.SequenceEnrollment]().
		WhereEq("workspace_id", workspaceID).WhereEq("id", enrollmentID).
		WhereEq("status", "active").WhereEq("step_position", position).WhereNull("next_run_at").
		LockForUpdate().First(ctx)
	if db.IsNotFound(err) {
		err = ErrMovedOn
	}

	return enrollment, step, err
}

const interruptedAfter = time.Hour

func reapInterruptedAgentActions(ctx context.Context, workspaceID uuid.UUID) error {
	return tenancy.Run(ctx, workspaceID, func(ctx context.Context) error {
		now := date.Now(ctx)
		_, err := db.Exec(ctx, `UPDATE agent_actions SET status = ?, error = ?, updated_at = ?
            WHERE workspace_id = ? AND status IN (?, ?) AND updated_at < ?`,
			models.ActionFailed, "The action was interrupted. Check its outcome before trying again.", now, workspaceID, models.ActionApplying, models.ActionUndoing, now.Add(-interruptedAfter))
		return err
	})
}

func startOrphanedSequences(ctx context.Context, workspaceID uuid.UUID) error {
	return tenancy.Run(ctx, workspaceID, func(ctx context.Context) error {
		enrollments, err := model.Query[models.SequenceEnrollment]().
			WhereEq("workspace_id", workspaceID).WhereEq("status", "active").WhereNull("workflow_run_id").Limit(200).Get(ctx)
		if err != nil {
			return err
		}
		for _, enrollment := range enrollments {
			if err := startSequenceRun(ctx, enrollment, enrollment.StepPosition, 0); err != nil {
				return err
			}
		}
		return nil
	})
}

func DetectStalled(ctx context.Context) error {
	ctx = events.As(tenancy.Without(ctx), nil, events.SourceSystem)

	workspaces, err := db.Select[uuid.UUID](ctx, "SELECT id FROM workspaces WHERE deletion_requested_at IS NULL AND suspended_at IS NULL ORDER BY id")
	if err != nil {
		return err
	}

	for _, workspaceID := range workspaces {
		err := tenancy.Run(ctx, workspaceID, func(ctx context.Context) error {
			now := date.Now(ctx)
			stalled, err := db.Select[uuid.UUID](ctx, `SELECT d.id FROM deals d
                JOIN pipeline_stages s ON s.workspace_id = d.workspace_id AND s.id = d.pipeline_stage_id
                WHERE d.workspace_id = ? AND d.deleted_at IS NULL AND d.status = 'open' AND s.rot_days IS NOT NULL
                  AND d.stage_entered_at + make_interval(days => s.rot_days) < ? AND d.rot_alerted_at IS NULL
                LIMIT 500`, workspaceID, now)
			if err != nil {
				return err
			}
			for _, id := range stalled {
				if _, err := db.Exec(ctx, "UPDATE deals SET rot_alerted_at = ? WHERE workspace_id = ? AND id = ?", now, workspaceID, id); err != nil {
					return err
				}
				if err := events.Record(ctx, workspaceID, models.EntityDeal, id, "rotting"); err != nil {
					return err
				}
			}

			overdue, err := db.Select[uuid.UUID](ctx, `SELECT id FROM activities
                WHERE workspace_id = ? AND deleted_at IS NULL AND completed_at IS NULL AND due_at < ? AND overdue_alerted_at IS NULL
                LIMIT 500`, workspaceID, now)
			if err != nil {
				return err
			}
			for _, id := range overdue {
				if _, err := db.Exec(ctx, "UPDATE activities SET overdue_alerted_at = ? WHERE workspace_id = ? AND id = ?", now, workspaceID, id); err != nil {
					return err
				}
				if err := events.Record(ctx, workspaceID, models.EntityActivity, id, "overdue"); err != nil {
					return err
				}
			}

			return nil
		})
		if err != nil {
			return err
		}
		if err := reapInterruptedAgentActions(ctx, workspaceID); err != nil {
			return err
		}
		if err := startOrphanedSequences(ctx, workspaceID); err != nil {
			return err
		}
	}

	return nil
}

var Consented = func(ctx context.Context, workspaceID, contactID uuid.UUID, channel models.Channel) bool {
	return true
}

func consented(ctx context.Context, workspaceID, contactID uuid.UUID, channel models.Channel) bool {
	return Consented(ctx, workspaceID, contactID, channel)
}

func flatten(row string) map[string]string {
	var fields map[string]any
	decoder := json.NewDecoder(strings.NewReader(row))
	decoder.UseNumber()
	_ = decoder.Decode(&fields)

	flat := make(map[string]string, len(fields))
	for key, value := range fields {
		if value == nil {
			continue
		}
		flat[key] = fmt.Sprint(value)
	}

	return flat
}

func optional(text string) *string {
	if strings.TrimSpace(text) == "" {
		return nil
	}

	return &text
}

func optionalID(id uuid.UUID) *uuid.UUID {
	if id == (uuid.UUID{}) {
		return nil
	}

	return &id
}

func clip(text string, limit int) *string {
	if text == "" {
		return nil
	}
	clipped := clipped(text, limit)

	return &clipped
}

func clipped(text string, limit int) string {
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit])
	}

	return text
}

func valueOr(text *string, fallback string) string {
	if text == nil || strings.TrimSpace(*text) == "" {
		return fallback
	}

	return *text
}
