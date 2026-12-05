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
	"go.laravel.com/queue"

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

var Jobs = []any{RunAutomation{}, RunAction{}}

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
		if _, err := queue.Dispatch(ctx, job); err != nil {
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

func (RunAutomation) JobName() string { return "automations.run" }

func (RunAutomation) JobOptions() queue.Options {
	return queue.Options{Tries: 3, Backoff: []time.Duration{30 * time.Second, 5 * time.Minute}}
}

func (j RunAutomation) Handle(ctx context.Context) error {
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
		return queue.Delete()
	}
	if err != nil || !automation.Active {
		return err
	}

	subject, err := Resolve(ctx, j.WorkspaceID, j.Entity, j.RecordID)
	if err != nil {
		return j.record(ctx, automation, "failed", err.Error())
	}

	if strings.HasPrefix(automation.Trigger, "call.") {
		for _, change := range j.Changes {
			if change.After != nil {
				subject.Fields[change.Field] = *change.After
			}
		}
	}
	if passed, why := Matches(subject, j.Changes, automation.Conditions); !passed {
		return j.record(ctx, automation, "skipped", why)
	}

	var failures []string
	for _, action := range automation.Actions {
		step := RunAction{WorkspaceID: j.WorkspaceID, AutomationID: automation.ID, ActionID: action.ID, Entity: j.Entity, RecordID: j.RecordID}
		if action.DelayMinutes > 0 {
			if _, err := queue.Delay(time.Duration(action.DelayMinutes)*time.Minute).Dispatch(ctx, step); err != nil {
				return err
			}
			continue
		}
		if err := Perform(ctx, automation, action, subject); err != nil {
			failures = append(failures, action.Kind+": "+err.Error())
		}
	}

	if len(failures) > 0 {
		return j.record(ctx, automation, "failed", strings.Join(failures, "; "))
	}

	return j.record(ctx, automation, "succeeded", "")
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

type RunAction struct {
	WorkspaceID  uuid.UUID     `json:"workspace_id"`
	AutomationID uuid.UUID     `json:"automation_id"`
	ActionID     uuid.UUID     `json:"action_id"`
	Entity       models.Entity `json:"entity"`
	RecordID     uuid.UUID     `json:"record_id"`
}

func (RunAction) JobName() string { return "automations.action" }

func (RunAction) JobOptions() queue.Options {
	return queue.Options{Tries: 3, Backoff: []time.Duration{time.Minute, 10 * time.Minute}}
}

func (j RunAction) Handle(ctx context.Context) error {
	ctx = events.As(tenancy.Without(ctx), nil, events.SourceAutomation)

	var automation models.Automation
	var action models.AutomationAction
	err := tenancy.Run(ctx, j.WorkspaceID, func(ctx context.Context) error {
		var err error
		automation, err = model.Query[models.Automation]().WhereEq("workspace_id", j.WorkspaceID).WhereEq("id", j.AutomationID).Scope(models.LiveAutomations).First(ctx)
		if err != nil {
			return err
		}
		action, err = model.Query[models.AutomationAction]().WhereEq("workspace_id", j.WorkspaceID).WhereEq("id", j.ActionID).First(ctx)

		return err
	})
	if db.IsNotFound(err) {
		return queue.Delete()
	}
	if err != nil {
		return err
	}
	if !automation.Active {
		return nil
	}

	subject, err := Resolve(ctx, j.WorkspaceID, j.Entity, j.RecordID)
	if err != nil {
		return queue.Fail(err)
	}

	return Perform(ctx, automation, action, subject)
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
		return mail.To(mail.Address{Name: owner.Name, Email: owner.Email}).Queue(ctx, mails.AutomationEmail{
			Subject: clipped(text(action.Subject), 200), Body: text(action.Body), Automation: automation.Name,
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

		return enrollment, model.Create(ctx, &enrollment)
	})
}

func AdvanceSequences(ctx context.Context) error {
	ctx = events.As(tenancy.Without(ctx), nil, events.SourceAutomation)

	workspaces, err := db.Select[uuid.UUID](ctx, "SELECT id FROM workspaces WHERE deletion_requested_at IS NULL AND suspended_at IS NULL ORDER BY id")
	if err != nil {
		return err
	}

	for _, workspaceID := range workspaces {
		if err := stopInterrupted(ctx, workspaceID); err != nil {
			return err
		}
		due, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) ([]models.SequenceEnrollment, error) {
			return model.Query[models.SequenceEnrollment]().
				WhereEq("workspace_id", workspaceID).
				WhereEq("status", "active").
				WhereLe("next_run_at", date.Now(ctx)).
				OrderBy("next_run_at").
				Limit(200).
				Get(ctx)
		})
		if err != nil {
			return err
		}
		for _, enrollment := range due {
			if err := advance(ctx, enrollment); err != nil {
				return err
			}
		}
	}

	return nil
}

func advance(ctx context.Context, enrollment models.SequenceEnrollment) error {
	workspaceID := enrollment.WorkspaceID

	sequence, err := sequenceOf(ctx, enrollment)
	if err != nil {
		return err
	}

	due := enrollment.NextRunAt
	held, err := hold(ctx, enrollment)
	if err != nil || !held {
		return err
	}
	finish := func(status, reason string) error {
		return end(ctx, enrollment, status, reason)
	}

	if sequence.DeletedAt != nil || !sequence.Active {
		return finish("stopped", "The sequence was paused.")
	}
	if int(enrollment.StepPosition) >= len(sequence.Steps) {
		return finish("completed", "")
	}

	step := sequence.Steps[enrollment.StepPosition]
	tenant, user, err := tenancy.Member(ctx, workspaceID, enrollment.EnrollerID)
	if err != nil {
		return finish("stopped", "The person who enrolled them left the workspace.")
	}
	acting := tenancy.ActAs(ctx, tenant, &user, events.SourceAutomation)
	if err := tenant.Scope(acting, func(ctx context.Context) error {
		_, _, err := Awaiting(ctx, workspaceID, enrollment.ID, enrollment.StepPosition, step.ID)
		return err
	}); err != nil {
		if errors.Is(err, ErrMovedOn) {
			return finish("stopped", "The sequence changed before this step ran.")
		}
		return err
	}
	subject, err := Resolve(acting, workspaceID, models.EntityContact, enrollment.ContactID)
	if err != nil {
		return finish("stopped", "The contact is gone.")
	}
	if enrollment.DealID != nil {
		subject.DealID = enrollment.DealID
	}

	var stepErr error
	if step.WrittenByAI && step.Channel != "task" {
		if !consented(ctx, workspaceID, enrollment.ContactID, models.Channel(step.Channel)) {
			return finish("stopped", "The contact opted out of "+step.Channel+".")
		}
		written, err := WriteStep(ctx, enrollment, sequence, step)
		switch {
		case written.HandedOff:
			return err
		case err != nil:
			return errors.Join(err, release(ctx, enrollment, due))
		case written.Stop != "":
			return finish("stopped", written.Stop)
		}
	} else if step.Channel == "task" {
		stepErr = tenant.Scope(acting, func(ctx context.Context) error {
			if err := tenancy.LockMember(ctx, workspaceID, enrollment.EnrollerID); err != nil {
				return err
			}
			if _, _, err := Awaiting(ctx, workspaceID, enrollment.ID, enrollment.StepPosition, step.ID); err != nil {
				return err
			}
			due := date.Now(ctx)
			task := models.Activity{
				WorkspaceID: workspaceID, Kind: models.ActivityTask, Subject: clipped(Fill(valueOr(step.Subject, "Sequence step"), subject), 256),
				Body: optional(Fill(step.Body, subject)), DueAt: &due, AssigneeID: &enrollment.EnrollerID, CreatorID: enrollment.EnrollerID,
				ContactID: &enrollment.ContactID, DealID: enrollment.DealID, CompanyID: subject.CompanyID,
			}
			return model.Create(ctx, &task)
		})
	} else {
		channel := models.Channel(step.Channel)
		if !consented(ctx, workspaceID, enrollment.ContactID, channel) {
			return finish("stopped", "The contact opted out of "+step.Channel+".")
		}
		form := messages.Outgoing{Channel: channel, Body: Fill(step.Body, subject)}
		if channel == models.ChannelEmail {
			form.Subject = optional(Fill(valueOr(step.Subject, sequence.Name), subject))
		}
		delivery := Delivery(acting, enrollment, step.ID)
		_, stepErr = messages.Send(delivery, tenant, models.EntityContact, enrollment.ContactID, form)
	}
	if stepErr != nil {
		return finish("stopped", clipped(stepErr.Error(), 256))
	}

	return moveOn(ctx, enrollment, sequence)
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
			WhereNotNull("next_run_at").WhereLe("next_run_at", date.Now(ctx)).
			Update(ctx, db.Values{"next_run_at": nil})
		return held == 1, err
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

// A held step may already have gone out, so an interrupted one is stopped for a person to check, never run again.
func stopInterrupted(ctx context.Context, workspaceID uuid.UUID) error {
	return tenancy.Run(ctx, workspaceID, func(ctx context.Context) error {
		now := date.Now(ctx)
		_, err := db.Exec(ctx, `UPDATE sequence_enrollments e SET status = 'stopped', stopped_reason = ?, updated_at = ?
            WHERE e.workspace_id = ? AND e.status = 'active' AND e.next_run_at IS NULL AND e.updated_at < ?
              AND NOT EXISTS (SELECT 1 FROM agent_actions a WHERE a.workspace_id = e.workspace_id AND a.enrollment_id = e.id
                  AND a.step_id IS NOT NULL AND a.status = ?)`,
			"A step was interrupted. Check whether its message went out before enrolling them again.", now, workspaceID, now.Add(-interruptedAfter), models.ActionProposed)
		if err != nil {
			return err
		}
		_, err = db.Exec(ctx, `UPDATE agent_actions SET status = ?, error = ?, updated_at = ?
            WHERE workspace_id = ? AND status IN (?, ?) AND updated_at < ?`,
			models.ActionFailed, "The action was interrupted. Check its outcome before trying again.", now, workspaceID, models.ActionApplying, models.ActionUndoing, now.Add(-interruptedAfter))
		return err
	})
}

func Dismissed(ctx context.Context, workspaceID, enrollmentID uuid.UUID, position int32) error {
	return tenancy.Run(ctx, workspaceID, func(ctx context.Context) error {
		_, err := model.Query[models.SequenceEnrollment]().
			WhereEq("workspace_id", workspaceID).WhereEq("id", enrollmentID).
			WhereEq("status", "active").WhereEq("step_position", position).WhereNull("next_run_at").
			Update(ctx, db.Values{"status": "stopped", "stopped_reason": fmt.Sprintf("The message drafted for step %d was dismissed.", position+1)})
		return err
	})
}

func Delivered(ctx context.Context, workspaceID, enrollmentID uuid.UUID, position int32, failure string) error {
	ctx = events.As(tenancy.Without(ctx), nil, events.SourceAutomation)
	enrollment, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (models.SequenceEnrollment, error) {
		return model.Query[models.SequenceEnrollment]().
			WhereEq("workspace_id", workspaceID).WhereEq("id", enrollmentID).
			WhereEq("status", "active").WhereEq("step_position", position).WhereNull("next_run_at").
			First(ctx)
	})
	if db.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if failure != "" {
		return end(ctx, enrollment, "stopped", clipped(failure, 256))
	}
	sequence, err := sequenceOf(ctx, enrollment)
	if err != nil {
		return err
	}

	return moveOn(ctx, enrollment, sequence)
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
