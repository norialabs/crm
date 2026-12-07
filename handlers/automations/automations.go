package automations

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	engine "app/automations"
	"app/handlers/lookups"
	"app/handlers/records"
	"app/models"
	"app/tenancy"
)

func Index(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	props, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (inertia.Props, error) {
		automations, err := model.Query[models.Automation]().
			WithQuery("conditions", func(q *model.Builder[models.AutomationCondition]) *model.Builder[models.AutomationCondition] {
				return q.OrderBy("position")
			}).
			WithQuery("actions", func(q *model.Builder[models.AutomationAction]) *model.Builder[models.AutomationAction] {
				return q.OrderBy("position")
			}).
			WhereEq("workspace_id", tenant.WorkspaceID).
			Scope(models.LiveAutomations).
			OrderBy("created_at").
			Get(ctx)
		if err != nil {
			return nil, err
		}

		runs, err := model.Query[models.AutomationRun]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			OrderByDesc("ran_at").
			OrderByDesc("id").
			Limit(50).
			Get(ctx)
		if err != nil {
			return nil, err
		}

		sequences, err := model.Query[models.Sequence]().
			WithQuery("steps", func(q *model.Builder[models.SequenceStep]) *model.Builder[models.SequenceStep] {
				return q.OrderBy("position")
			}).
			WhereEq("workspace_id", tenant.WorkspaceID).
			Scope(models.LiveSequences).
			OrderBy("name").
			Get(ctx)
		if err != nil {
			return nil, err
		}

		type count struct {
			SequenceID uuid.UUID `json:"sequence_id"`
			Status     string    `json:"status"`
			Total      int64     `json:"total"`
		}
		counts, err := db.Select[count](ctx, `SELECT sequence_id, status, count(*) AS total FROM sequence_enrollments
            WHERE workspace_id = ? GROUP BY sequence_id, status`, tenant.WorkspaceID)
		if err != nil {
			return nil, err
		}

		choices, err := lookups.Load(ctx, tenant)
		if err != nil {
			return nil, err
		}
		tags, err := records.Tags(ctx, tenant)
		if err != nil {
			return nil, err
		}
		fields := []models.CustomField{}
		for _, entity := range models.LinkableEntities {
			found, err := records.ActiveFields(ctx, tenant, entity)
			if err != nil {
				return nil, err
			}
			fields = append(fields, found...)
		}

		return inertia.Props{
			"automations": automations,
			"runs":        runs,
			"sequences":   sequences,
			"counts":      counts,
			"triggers":    models.AutomationTriggers,
			"operators":   models.ConditionOperators,
			"kinds":       models.ActionKinds,
			"lookups":     choices,
			"tags":        tags,
			"fields":      fields,
			"can_manage":  tenant.Role.CanManageWorkspace(),
		}, nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("automations/Index", props)
}

type ConditionInput struct {
	Field    string  `json:"field"`
	Operator string  `json:"operator"`
	Value    *string `json:"value"`
}

func (f *ConditionInput) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Field, rule.Required, rule.Max(64)),
		rule.Field(&f.Operator, rule.Required, rule.In(models.ConditionOperators...)),
		rule.Field(&f.Value, rule.Max(1024)),
	)
}

type ActionInput struct {
	Kind         string     `json:"kind"`
	DelayMinutes int32      `json:"delay_minutes"`
	Subject      *string    `json:"subject"`
	Body         *string    `json:"body"`
	AssigneeID   *uuid.UUID `json:"assignee_id"`
	StageID      *uuid.UUID `json:"stage_id"`
	TagID        *uuid.UUID `json:"tag_id"`
	SequenceID   *uuid.UUID `json:"sequence_id"`
	ObjectTypeID *uuid.UUID `json:"object_type_id"`
	Field        *string    `json:"field"`
	Value        *string    `json:"value"`
	DueInDays    *int32     `json:"due_in_days"`
}

func (f *ActionInput) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Kind, rule.Required, rule.In(models.ActionKinds...)),
		rule.Field(&f.DelayMinutes, rule.Min(0), rule.Max(525600)),
		rule.Field(&f.Subject, rule.Max(256)),
		rule.Field(&f.Body, rule.Max(20000)),
		rule.Field(&f.Field, rule.Max(64)),
		rule.Field(&f.Value, rule.Max(1024)),
		rule.Field(&f.DueInDays, rule.Min(0), rule.Max(365)),
	)
}

type AutomationForm struct {
	Name       string           `json:"name"`
	Trigger    string           `json:"trigger"`
	Active     bool             `json:"active"`
	Conditions []ConditionInput `json:"conditions"`
	Actions    []ActionInput    `json:"actions"`
}

func (f *AutomationForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(128)),
		rule.Field(&f.Trigger, rule.Required, rule.In(models.AutomationTriggers...)),
		rule.Field(&f.Conditions, rule.Max(20)),
		rule.Field(&f.Actions, rule.Required, rule.Max(20)),
	)
}

func Store(r *web.Request) *web.Response {
	tenant, form, err := managerForm[AutomationForm](r)
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		automation := models.Automation{WorkspaceID: tenant.WorkspaceID, Name: strings.TrimSpace(form.Name), Trigger: form.Trigger, Active: form.Active, CreatorID: tenant.UserID}
		if err := model.Create(ctx, &automation); err != nil {
			return err
		}
		if !form.Active {
			if err := model.Update(ctx, &automation, db.Values{"active": false}); err != nil {
				return err
			}
		}

		return replaceSteps(ctx, tenant, automation, form)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Automation saved.")

	return web.Back()
}

func Update(r *web.Request) *web.Response {
	tenant, form, err := managerForm[AutomationForm](r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "automation")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		automation, err := findAutomation(ctx, tenant, id)
		if err != nil {
			return err
		}
		if err := model.Update(ctx, &automation, db.Values{"name": strings.TrimSpace(form.Name), "trigger": form.Trigger, "active": form.Active}); err != nil {
			return err
		}

		return replaceSteps(ctx, tenant, automation, form)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Automation saved.")

	return web.Back()
}

func Destroy(r *web.Request) *web.Response {
	tenant, err := manager(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "automation")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		automation, err := findAutomation(ctx, tenant, id)
		if err != nil {
			return err
		}

		return model.Update(ctx, &automation, db.Values{"deleted_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	lookups.Deleted(r, models.EntityAutomation, id, "Automation removed.")

	return web.Back()
}

type StepInput struct {
	WaitDays    int32   `json:"wait_days"`
	Channel     string  `json:"channel"`
	Subject     *string `json:"subject"`
	Body        string  `json:"body"`
	WrittenByAI bool    `json:"written_by_ai"`
}

func (f *StepInput) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.WaitDays, rule.Min(0), rule.Max(365)),
		rule.Field(&f.Channel, rule.Required, rule.In("email", "whatsapp", "sms", "task")),
		rule.Field(&f.Subject, rule.When(f.Channel == "email" && !f.WrittenByAI, rule.Required), rule.Max(256)),
		rule.Field(&f.Body, rule.Required, rule.Max(20000)),
	)
}

type SequenceForm struct {
	Name        string      `json:"name"`
	Active      bool        `json:"active"`
	StopOnReply bool        `json:"stop_on_reply"`
	Steps       []StepInput `json:"steps"`
}

func (f *SequenceForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(128)),
		rule.Field(&f.Steps, rule.Required, rule.Max(30)),
	)
}

func StoreSequence(r *web.Request) *web.Response {
	tenant, form, err := managerForm[SequenceForm](r)
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		sequence := models.Sequence{WorkspaceID: tenant.WorkspaceID, Name: strings.TrimSpace(form.Name), Active: true, StopOnReply: true, CreatorID: tenant.UserID}
		if err := model.Create(ctx, &sequence); err != nil {
			return err
		}
		if err := model.Update(ctx, &sequence, db.Values{"active": form.Active, "stop_on_reply": form.StopOnReply}); err != nil {
			return err
		}

		return replaceSequenceSteps(ctx, tenant, sequence, form.Steps)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Sequence saved.")

	return web.Back()
}

func UpdateSequence(r *web.Request) *web.Response {
	tenant, form, err := managerForm[SequenceForm](r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "sequence")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		sequence, err := findSequence(ctx, tenant, id)
		if err != nil {
			return err
		}
		if err := model.Update(ctx, &sequence, db.Values{"name": strings.TrimSpace(form.Name), "active": form.Active, "stop_on_reply": form.StopOnReply}); err != nil {
			return err
		}
		held, err := model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("sequence_id", sequence.ID).WhereEq("status", "active").WhereNull("next_run_at").Get(ctx)
		if err != nil {
			return err
		}
		reason := "The sequence was paused."
		if form.Active {
			reason = "The sequence changed while this step was held."
		}
		for _, enrollment := range held {
			if err := engine.CancelSequence(ctx, tenant.WorkspaceID, enrollment.ID, reason); err != nil {
				return err
			}
			if _, err := model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", enrollment.ID).
				WhereEq("status", "active").WhereNull("next_run_at").
				Update(ctx, db.Values{"status": "stopped", "next_run_at": nil, "stopped_reason": reason}); err != nil {
				return err
			}
		}
		return replaceSequenceSteps(ctx, tenant, sequence, form.Steps)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Sequence saved.")

	return web.Back()
}

func DestroySequence(r *web.Request) *web.Response {
	tenant, err := manager(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "sequence")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		sequence, err := findSequence(ctx, tenant, id)
		if err != nil {
			return err
		}
		active, err := model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("sequence_id", sequence.ID).WhereEq("status", "active").Get(ctx)
		if err != nil {
			return err
		}
		for _, enrollment := range active {
			if err := engine.CancelSequence(ctx, tenant.WorkspaceID, enrollment.ID, actions.StoppedByDeletion); err != nil {
				return err
			}
		}
		if _, err := db.Exec(ctx, `UPDATE sequence_enrollments SET status = 'stopped', next_run_at = NULL,
            stopped_reason = ?, updated_at = ? WHERE workspace_id = ? AND sequence_id = ? AND status = 'active'`,
			actions.StoppedByDeletion, date.Now(ctx), tenant.WorkspaceID, sequence.ID); err != nil {
			return err
		}

		return model.Update(ctx, &sequence, db.Values{"deleted_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	lookups.Deleted(r, models.EntitySequence, id, "Sequence removed.")

	return web.Back()
}

type Enrollment struct {
	ContactID uuid.UUID  `json:"contact_id"`
	DealID    *uuid.UUID `json:"deal_id"`
}

func (f *Enrollment) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.ContactID, rule.Required))
}

func StoreEnrollment(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "sequence")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Enrollment]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		contact, err := model.Query[models.Contact]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", form.ContactID).Scope(models.LiveContacts).First(ctx)
		if err != nil {
			return lookups.Invalid("contact_id", "Pick a contact in this workspace.")
		}

		_, err = engine.Enroll(ctx, tenant.WorkspaceID, id, contact.ID, form.DealID, tenant.UserID)
		if errors.Is(err, engine.ErrAlreadyEnrolled) {
			return lookups.Invalid("contact_id", "They are already in this sequence.")
		}
		if err != nil && !db.IsNotFound(err) {
			return lookups.Invalid("contact_id", err.Error())
		}

		return err
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Enrolled in the sequence.")

	return web.Back()
}

func DestroyEnrollment(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "enrollment")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		enrollment, err := model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).First(ctx)
		if err != nil {
			return err
		}
		if err := engine.CancelSequence(ctx, tenant.WorkspaceID, enrollment.ID, "Stopped by hand."); err != nil {
			return err
		}

		return model.Update(ctx, &enrollment, db.Values{"status": "stopped", "next_run_at": nil, "stopped_reason": "Stopped by hand."})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Sequence stopped for them.")

	return web.Back()
}

func ForContact(ctx context.Context, tenant tenancy.Tenant, contactID uuid.UUID) ([]models.Sequence, []models.SequenceEnrollment, error) {
	sequences, err := model.Query[models.Sequence]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		Scope(models.LiveSequences).
		WhereEq("active", true).
		OrderBy("name").
		Get(ctx)
	if err != nil {
		return nil, nil, err
	}

	enrollments, err := model.Query[models.SequenceEnrollment]().
		With("sequence").
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("contact_id", contactID).
		OrderByDesc("created_at").
		Get(ctx)

	return sequences, enrollments, err
}

func replaceSteps(ctx context.Context, tenant tenancy.Tenant, automation models.Automation, form AutomationForm) error {
	if _, err := db.Exec(ctx, "DELETE FROM automation_conditions WHERE workspace_id = ? AND automation_id = ?", tenant.WorkspaceID, automation.ID); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, "DELETE FROM automation_actions WHERE workspace_id = ? AND automation_id = ?", tenant.WorkspaceID, automation.ID); err != nil {
		return err
	}

	for position, input := range form.Conditions {
		condition := models.AutomationCondition{
			WorkspaceID: tenant.WorkspaceID, AutomationID: automation.ID, Field: strings.TrimSpace(input.Field),
			Operator: input.Operator, Value: input.Value, Position: int32(position),
		}
		if err := model.Create(ctx, &condition); err != nil {
			return err
		}
	}

	for position, input := range form.Actions {
		if input.AssigneeID != nil {
			if err := lookups.EnsureMember(ctx, tenant, input.AssigneeID, "actions."+itoa(position)+".assignee_id"); err != nil {
				return err
			}
		}
		if input.Kind == "create_object" && input.ObjectTypeID == nil {
			return lookups.Invalid("actions."+itoa(position)+".object_type_id", "Pick a record type to create.")
		}
		action := models.AutomationAction{
			WorkspaceID: tenant.WorkspaceID, AutomationID: automation.ID, Kind: input.Kind, Position: int32(position),
			DelayMinutes: input.DelayMinutes, Subject: input.Subject, Body: input.Body, AssigneeID: input.AssigneeID,
			StageID: input.StageID, TagID: input.TagID, SequenceID: input.SequenceID, ObjectTypeID: input.ObjectTypeID,
			Field: input.Field, Value: input.Value, DueInDays: input.DueInDays,
		}
		for table, ref := range map[string]*uuid.UUID{"pipeline_stages": input.StageID, "tags": input.TagID, "sequences": input.SequenceID, "object_types": input.ObjectTypeID} {
			if ref == nil {
				continue
			}
			found, err := db.SelectOne[bool](ctx, "SELECT EXISTS (SELECT 1 FROM "+table+" WHERE workspace_id = ? AND id = ?)", tenant.WorkspaceID, *ref)
			if err != nil {
				return err
			}
			if !found {
				return lookups.Invalid("actions."+itoa(position), "Pick a stage, tag, sequence or record type in this workspace.")
			}
		}
		if err := model.Create(ctx, &action); err != nil {
			return err
		}
	}

	return nil
}

func replaceSequenceSteps(ctx context.Context, tenant tenancy.Tenant, sequence models.Sequence, steps []StepInput) error {
	if _, err := db.Exec(ctx, "DELETE FROM sequence_steps WHERE workspace_id = ? AND sequence_id = ?", tenant.WorkspaceID, sequence.ID); err != nil {
		return err
	}

	for position, input := range steps {
		step := models.SequenceStep{
			WorkspaceID: tenant.WorkspaceID, SequenceID: sequence.ID, Position: int32(position),
			WaitDays: input.WaitDays, Channel: input.Channel, Subject: input.Subject, Body: input.Body,
			WrittenByAI: input.WrittenByAI && input.Channel != "task",
		}
		if err := model.Create(ctx, &step); err != nil {
			return err
		}
	}

	return nil
}

func findAutomation(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Automation, error) {
	return model.Query[models.Automation]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).Scope(models.LiveAutomations).First(ctx)
}

func findSequence(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Sequence, error) {
	return model.Query[models.Sequence]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).Scope(models.LiveSequences).LockForUpdate().First(ctx)
}

func manager(r *web.Request) (tenancy.Tenant, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, err
	}

	return tenant, tenant.RequireManager()
}

func managerForm[T any](r *web.Request) (tenancy.Tenant, T, error) {
	var form T
	tenant, err := manager(r)
	if err != nil {
		return tenant, form, err
	}
	form, err = r.Validate[T]()

	return tenant, form, err
}

func itoa(n int) string {
	return strconv.Itoa(n)
}
