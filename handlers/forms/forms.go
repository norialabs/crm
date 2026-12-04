package forms

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"
	"uuid"

	"go.laravel.com/config"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/queue"
	"go.laravel.com/rate"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/ai"
	"app/events"
	"app/handlers/lookups"
	"app/handlers/records"
	"app/models"
	"app/notifications"
	"app/tenancy"
)

type FormView struct {
	models.Form
	Submissions int                `json:"submissions"`
	Fields      []models.FormField `json:"fields"`
}

func Index(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	props, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (inertia.Props, error) {
		forms, err := model.Query[models.Form]().WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.LiveForms).OrderBy("created_at").Get(ctx)
		if err != nil {
			return nil, err
		}
		views := make([]FormView, 0, len(forms))
		for _, form := range forms {
			count, err := model.Query[models.FormSubmission]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("form_id", form.ID).Count(ctx)
			if err != nil {
				return nil, err
			}
			fields, err := fieldsOf(ctx, tenant.WorkspaceID, form.ID)
			if err != nil {
				return nil, err
			}
			views = append(views, FormView{Form: form, Submissions: count, Fields: fields})
		}
		questions := map[models.Entity][]models.CustomField{}
		for _, entity := range questionEntities {
			if questions[entity], err = records.ActiveFields(ctx, tenant, entity); err != nil {
				return nil, err
			}
		}
		members, err := lookups.Members(ctx, tenant)
		if err != nil {
			return nil, err
		}
		pipelines, err := lookups.Pipelines(ctx, tenant)
		if err != nil {
			return nil, err
		}
		teams, err := db.Select[lookups.Choice](ctx, "SELECT id, name AS label FROM teams WHERE workspace_id = ? AND deleted_at IS NULL ORDER BY name", tenant.WorkspaceID)
		if err != nil {
			return nil, err
		}
		workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
		return inertia.Props{
			"forms": views, "questions": questions, "standard": models.StandardFormFields, "members": members, "pipelines": pipelines, "teams": teams,
			"base_url": strings.TrimRight(config.From(ctx).App.URL, "/"), "ideal_customer": workspace.IdealCustomer,
			"ai_ready": ai.Ready(ctx, tenant.WorkspaceID) == nil,
		}, err
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("settings/Forms", props)
}

type FormInput struct {
	Name            string            `json:"name"`
	Title           string            `json:"title"`
	Intro           *string           `json:"intro"`
	Thanks          *string           `json:"thanks"`
	SubmitLabel     *string           `json:"submit_label"`
	Fields          []FieldInput      `json:"fields"`
	ConsentText     *string           `json:"consent_text"`
	CreatesDeal     bool              `json:"creates_deal"`
	PipelineStageID *uuid.UUID        `json:"pipeline_stage_id"`
	Assignment      models.Assignment `json:"assignment"`
	OwnerID         *uuid.UUID        `json:"owner_id"`
	TeamID          *uuid.UUID        `json:"team_id"`
	Active          bool              `json:"active"`
}

func (f *FormInput) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(128)),
		rule.Field(&f.Title, rule.Required, rule.Max(128)),
		rule.Field(&f.Intro, rule.Max(1024)),
		rule.Field(&f.Thanks, rule.Max(512)),
		rule.Field(&f.SubmitLabel, rule.Max(64)),
		rule.Field(&f.ConsentText, rule.Max(512)),
		rule.Field(&f.Assignment, rule.Required, rule.In(models.AssignFixed, models.AssignRoundRobin)),
		rule.Field(&f.OwnerID, rule.When(f.Assignment == models.AssignFixed, rule.Required)),
		rule.Field(&f.PipelineStageID, rule.When(f.CreatesDeal, rule.Required)),
	)
}

func Store(r *web.Request) *web.Response {
	tenant, form, err := managed(r)
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		values, err := formValues(ctx, tenant, form)
		if err != nil {
			return err
		}
		token := make([]byte, 12)
		if _, err := rand.Read(token); err != nil {
			return err
		}
		created := models.Form{WorkspaceID: tenant.WorkspaceID, Name: form.Name, Title: form.Title, Token: hex.EncodeToString(token)}
		if err := model.Create(ctx, &created); err != nil {
			return err
		}
		if err := model.Update(ctx, &created, values); err != nil {
			return err
		}
		return saveFields(ctx, tenant, created, form)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", form.Name+" is ready. Share its link or paste the embed code into your site.")

	return web.Back()
}

func Update(r *web.Request) *web.Response {
	tenant, form, err := managed(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "form")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		found, err := find(ctx, tenant, id)
		if err != nil {
			return err
		}
		values, err := formValues(ctx, tenant, form)
		if err != nil {
			return err
		}
		if err := model.Update(ctx, &found, values); err != nil {
			return err
		}
		return saveFields(ctx, tenant, found, form)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Form saved.")

	return web.Back()
}

func Destroy(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "form")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		found, err := find(ctx, tenant, id)
		if err != nil {
			return err
		}
		return model.Update(ctx, &found, db.Values{"deleted_at": date.Now(ctx), "active": false})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Form removed. Its link stops working.")

	return web.Back()
}

type PublicForm struct {
	Title       string        `json:"title"`
	Intro       *string       `json:"intro"`
	SubmitLabel string        `json:"submit_label"`
	Fields      []PublicField `json:"fields"`
	ConsentText *string       `json:"consent_text"`
	Workspace   string        `json:"workspace"`
	Token       string        `json:"token"`
	Brand       models.Brand  `json:"brand"`
}

type PublicField struct {
	ID          uuid.UUID            `json:"id"`
	Kind        models.FormFieldKind `json:"kind"`
	Input       models.FieldKind     `json:"input"`
	Label       string               `json:"label"`
	Placeholder *string              `json:"placeholder"`
	Required    bool                 `json:"required"`
	Options     []lookups.Choice     `json:"options"`
}

var standardInputs = map[models.FormFieldKind]models.FieldKind{
	models.FormName: models.FieldText, models.FormEmail: models.FieldEmail, models.FormPhone: models.FieldPhone,
	models.FormCompany: models.FieldText, models.FormMessage: models.FieldLongText,
}

var questionEntities = []models.Entity{models.EntityContact, models.EntityOrganization, models.EntityDeal}

type question struct {
	field  models.FormField
	custom *models.CustomField
}

func questionsOf(ctx context.Context, tenant tenancy.Tenant, form models.Form) ([]question, error) {
	fields, err := fieldsOf(ctx, form.WorkspaceID, form.ID)
	if err != nil {
		return nil, err
	}
	custom := map[uuid.UUID]models.CustomField{}
	for _, entity := range questionEntities {
		found, err := records.ActiveFields(ctx, tenant, entity)
		if err != nil {
			return nil, err
		}
		for _, field := range found {
			custom[field.ID] = field
		}
	}

	questions := make([]question, 0, len(fields))
	for _, field := range fields {
		if field.Kind != models.FormCustom {
			questions = append(questions, question{field: field})
			continue
		}
		if field.CustomFieldID == nil {
			continue
		}
		definition, ok := custom[*field.CustomFieldID]
		if !ok || definition.Entity == models.EntityDeal && !form.CreatesDeal {
			continue
		}
		questions = append(questions, question{field: field, custom: &definition})
	}

	return questions, nil
}

func publicFields(questions []question) []PublicField {
	shown := make([]PublicField, 0, len(questions))
	for _, item := range questions {
		field := PublicField{ID: item.field.ID, Kind: item.field.Kind, Input: standardInputs[item.field.Kind], Label: item.field.Label,
			Placeholder: item.field.Placeholder, Required: item.field.Required, Options: []lookups.Choice{}}
		if item.custom != nil {
			field.Input = item.custom.Kind
			for _, option := range item.custom.Options {
				field.Options = append(field.Options, lookups.Choice{ID: option.ID, Label: option.Label})
			}
		}
		shown = append(shown, field)
	}

	return shown
}

func publicTenant(ctx context.Context, form models.Form) (tenancy.Tenant, error) {
	workspace, err := model.Find[models.Workspace](ctx, form.WorkspaceID)

	return tenancy.Tenant{WorkspaceID: form.WorkspaceID, Currency: workspace.Currency, Timezone: workspace.Timezone, Partners: workspace.PartnersEnabled}, err
}

func Show(r *web.Request) *web.Response {
	form, workspace, err := byToken(r, r.PathValue("token"))
	if err != nil {
		return web.Fail(err)
	}
	tenant, err := publicTenant(r, form)
	if err != nil {
		return web.Fail(err)
	}
	questions, err := tenancy.RunValue(tenancy.Without(r), form.WorkspaceID, func(ctx context.Context) ([]question, error) {
		return questionsOf(ctx, tenant, form)
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("forms/Public", inertia.Props{
		"form": PublicForm{Title: form.Title, Intro: form.Intro, SubmitLabel: submitLabel(form), Fields: publicFields(questions),
			ConsentText: form.ConsentText, Workspace: workspace.Name, Token: form.Token, Brand: workspace.Brand()},
		"embedded": r.URL.Query().Get("embed") == "1",
	})
}

func submitLabel(form models.Form) string {
	if form.SubmitLabel != nil && strings.TrimSpace(*form.SubmitLabel) != "" {
		return strings.TrimSpace(*form.SubmitLabel)
	}

	return "Send message"
}

type Submission struct {
	Name      string              `json:"name"`
	Email     string              `json:"email"`
	Phone     string              `json:"phone"`
	Company   string              `json:"company"`
	Message   string              `json:"message"`
	Answers   map[string][]string `json:"answers"`
	Consented bool                `json:"consented"`
	PageURL   string              `json:"page_url"`
	Website   string              `json:"website"`
}

func (f *Submission) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required.Message("Please tell us your name."), rule.Max(256)),
		rule.Field(&f.Email, rule.Required.Message("Please add your email."), rule.Email.Message("Enter an email like name@company.com."), rule.Max(256)),
		rule.Field(&f.Phone, rule.Max(32)),
		rule.Field(&f.Company, rule.Max(256)),
		rule.Field(&f.Message, rule.Max(5000)),
		rule.Field(&f.PageURL, rule.Max(2048)),
	)
}

func Submit(r *web.Request) *web.Response {
	token := r.PathValue("token")
	if _, err := rate.Attempt(r, "forms:"+token+":"+r.IP(), rate.PerMinute(10)); err != nil {
		return web.Fail(err)
	}
	form, workspace, err := byToken(r, token)
	if err != nil {
		return web.Fail(err)
	}
	submitted, err := r.Validate[Submission]()
	if err != nil {
		return web.Fail(err)
	}
	thanks := "Thanks. We will be in touch soon."
	if form.Thanks != nil && *form.Thanks != "" {
		thanks = *form.Thanks
	}
	if submitted.Website != "" {
		return respond(r, thanks)
	}

	ctx := tenancy.Without(r)
	tenant, err := publicTenant(ctx, form)
	if err != nil {
		return web.Fail(err)
	}
	questions, err := tenancy.RunValue(ctx, form.WorkspaceID, func(ctx context.Context) ([]question, error) {
		return questionsOf(ctx, tenant, form)
	})
	if err != nil {
		return web.Fail(err)
	}

	lead := actions.Lead{Name: submitted.Name, Email: submitted.Email, PageURL: submitted.PageURL, Consented: submitted.Consented && form.ConsentText != nil}
	answers := map[models.Entity]map[string][]string{}
	problems := validation.Errors{}
	missing := func(field string) {
		problems = append(problems, validation.FieldError{Field: field, Messages: []string{"Please fill this in."}})
	}
	for _, item := range questions {
		switch item.field.Kind {
		case models.FormPhone, models.FormCompany, models.FormMessage:
			value := map[models.FormFieldKind]string{models.FormPhone: submitted.Phone, models.FormCompany: submitted.Company, models.FormMessage: submitted.Message}[item.field.Kind]
			if item.field.Required && strings.TrimSpace(value) == "" {
				missing(string(item.field.Kind))
			}
			switch item.field.Kind {
			case models.FormPhone:
				lead.Phone = value
			case models.FormCompany:
				lead.Company = value
			case models.FormMessage:
				lead.Message = value
			}
		case models.FormCustom:
			key := item.field.ID.String()
			values := submitted.Answers[key]
			if len(values) > 20 {
				values = values[:20]
			}
			filled := slices.ContainsFunc(values, func(value string) bool { return strings.TrimSpace(value) != "" })
			if !filled {
				if item.field.Required {
					missing("answers." + key)
				}
				continue
			}
			if err := records.CheckValue(tenant, *item.custom, values); err != nil {
				problems = append(problems, validation.FieldError{Field: "answers." + key, Messages: []string{err.Error()}})
				continue
			}
			if answers[item.custom.Entity] == nil {
				answers[item.custom.Entity] = map[string][]string{}
			}
			answers[item.custom.Entity][item.custom.ID.String()] = values
			lead.Details = append(lead.Details, item.field.Label+": "+strings.Join(answerText(*item.custom, values), ", "))
		}
	}
	if len(problems) > 0 {
		return web.Fail(&web.InputError{Fields: problems})
	}

	intake, err := tenancy.RunValue(ctx, workspace.ID, func(ctx context.Context) (actions.Intake, error) {
		intake, err := actions.TakeLead(ctx, form, lead)
		if err != nil {
			return intake, err
		}
		owner := tenant
		owner.UserID = intake.AssigneeID
		targets := map[models.Entity]*uuid.UUID{models.EntityContact: &intake.Contact.ID, models.EntityOrganization: intake.Contact.OrganizationID}
		if intake.Deal != nil {
			targets[models.EntityDeal] = &intake.Deal.ID
		}
		for entity, values := range answers {
			if id := targets[entity]; id != nil {
				if err := records.SaveValues(events.As(ctx, nil, events.SourcePublic), owner, entity, *id, values); err != nil {
					return intake, err
				}
			}
		}
		return intake, nil
	})
	if err != nil {
		return web.Fail(err)
	}

	assignee, err := model.Find[models.User](ctx, intake.AssigneeID)
	if err == nil {
		path := "/contacts/" + intake.Contact.ID.String()
		if intake.Deal != nil {
			path = "/deals/" + intake.Deal.ID.String()
		}
		body := submitted.Name + " <" + submitted.Email + ">"
		if lead.Company != "" {
			body += ", " + lead.Company
		}
		if lead.Message != "" {
			body += ": " + lead.Message
		}
		notifications.Settle(ctx, notifications.Deliver(ctx, workspace, assignee, notifications.KindLeadReceived, notifications.Notice{
			Title: "New lead from " + form.Name, Body: body, Path: path,
		}))
	}
	if workspace.AIEnabled && workspace.IdealCustomer != nil {
		description := "Name: " + submitted.Name + "\nEmail: " + submitted.Email + "\nCompany: " + lead.Company + "\nMessage: " + lead.Message
		if len(lead.Details) > 0 {
			description += "\n" + strings.Join(lead.Details, "\n")
		}
		if _, err := queue.Dispatch(ctx, ai.QualifyJob{WorkspaceID: workspace.ID, ContactID: intake.Contact.ID, AssigneeID: intake.AssigneeID, Lead: description}); err != nil {
			return web.Fail(err)
		}
	}

	return respond(r, thanks)
}

func answerText(field models.CustomField, values []string) []string {
	shown := make([]string, 0, len(values))
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			continue
		}
		label := strings.TrimSpace(value)
		for _, option := range field.Options {
			if option.ID.String() == label {
				label = option.Label
			}
		}
		if field.Kind == models.FieldBoolean {
			label = map[bool]string{true: "Yes", false: "No"}[label == "1" || label == "true"]
		}
		shown = append(shown, label)
	}

	return shown
}

func respond(r *web.Request, thanks string) *web.Response {
	if r.Header.Get("X-Inertia") == "" && strings.Contains(r.Header.Get("Accept"), "application/json") {
		return web.JSON(map[string]string{"message": thanks})
	}
	inertia.Flash(r, "thanks", thanks)

	return web.Back()
}

func byToken(ctx context.Context, token string) (models.Form, models.Workspace, error) {
	form, err := tenancy.ByTokenHash(tenancy.Without(ctx), token, func(ctx context.Context) (models.Form, error) {
		return model.Query[models.Form]().WhereEq("token", token).Scope(models.LiveForms).WhereEq("active", true).First(ctx)
	})
	if db.IsNotFound(err) {
		return form, models.Workspace{}, &web.Error{Status: http.StatusNotFound}
	}
	if err != nil {
		return form, models.Workspace{}, err
	}
	workspace, err := model.Find[models.Workspace](ctx, form.WorkspaceID)
	if err == nil && !workspace.Available() {
		return form, workspace, &web.Error{Status: http.StatusNotFound}
	}

	return form, workspace, err
}

func find(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Form, error) {
	return model.Query[models.Form]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).Scope(models.LiveForms).First(ctx)
}

func formValues(ctx context.Context, tenant tenancy.Tenant, form FormInput) (db.Values, error) {
	if form.OwnerID != nil {
		if err := lookups.EnsureMember(ctx, tenant, form.OwnerID, "owner_id"); err != nil {
			return nil, err
		}
	}
	if form.TeamID != nil {
		exists, err := db.SelectOne[bool](ctx, "SELECT EXISTS (SELECT 1 FROM teams WHERE workspace_id = ? AND id = ? AND deleted_at IS NULL)", tenant.WorkspaceID, *form.TeamID)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, lookups.Invalid("team_id", "That team is not in this workspace.")
		}
	}
	if form.CreatesDeal && form.PipelineStageID != nil {
		exists, err := db.SelectOne[bool](ctx, "SELECT EXISTS (SELECT 1 FROM pipeline_stages WHERE workspace_id = ? AND id = ? AND archived_at IS NULL)", tenant.WorkspaceID, *form.PipelineStageID)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, lookups.Invalid("pipeline_stage_id", "Pick a stage in this workspace.")
		}
	}
	if !form.CreatesDeal {
		form.PipelineStageID = nil
	}

	return db.Values{
		"name": strings.TrimSpace(form.Name), "title": strings.TrimSpace(form.Title), "intro": form.Intro, "thanks": form.Thanks,
		"submit_label": form.SubmitLabel, "consent_text": form.ConsentText,
		"creates_deal": form.CreatesDeal, "pipeline_stage_id": form.PipelineStageID, "assignment": form.Assignment,
		"owner_id": form.OwnerID, "team_id": form.TeamID, "active": form.Active,
	}, nil
}

func managed(r *web.Request) (tenancy.Tenant, FormInput, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, FormInput{}, err
	}
	if err := tenant.RequireManager(); err != nil {
		return tenant, FormInput{}, err
	}
	form, err := r.Validate[FormInput]()

	return tenant, form, err
}

type FieldInput struct {
	Kind          models.FormFieldKind `json:"kind"`
	CustomFieldID *uuid.UUID           `json:"custom_field_id"`
	Label         string               `json:"label"`
	Placeholder   *string              `json:"placeholder"`
	Required      bool                 `json:"required"`
}

func fieldsOf(ctx context.Context, workspaceID, formID uuid.UUID) ([]models.FormField, error) {
	return model.Query[models.FormField]().WhereEq("workspace_id", workspaceID).WhereEq("form_id", formID).OrderBy("position").OrderBy("id").Get(ctx)
}

func saveFields(ctx context.Context, tenant tenancy.Tenant, form models.Form, input FormInput) error {
	fields := input.Fields
	if len(fields) == 0 {
		if _, err := db.Exec(ctx, "DELETE FROM form_fields WHERE workspace_id = ? AND form_id = ?", tenant.WorkspaceID, form.ID); err != nil {
			return err
		}
		return actions.DefaultFormFields(ctx, tenant.WorkspaceID, form.ID)
	}
	if len(fields) > 30 {
		return lookups.Invalid("fields", "A form can ask at most 30 questions.")
	}

	custom := map[uuid.UUID]models.CustomField{}
	for _, entity := range questionEntities {
		found, err := records.ActiveFields(ctx, tenant, entity)
		if err != nil {
			return err
		}
		for _, field := range found {
			custom[field.ID] = field
		}
	}

	seen := map[string]bool{}
	rows := make([]models.FormField, 0, len(fields)+2)
	now := date.Now(ctx)
	for position, field := range fields {
		if !slices.Contains(models.FormFieldKinds, field.Kind) {
			return lookups.Invalid("fields", "That kind of question is not offered.")
		}
		label := strings.TrimSpace(field.Label)
		if label == "" || len([]rune(label)) > 128 {
			return lookups.Invalid("fields", "Every question needs a label of up to 128 characters.")
		}
		if field.Placeholder != nil && len([]rune(*field.Placeholder)) > 256 {
			return lookups.Invalid("fields", "Keep placeholders under 256 characters.")
		}
		key := string(field.Kind)
		var customID *uuid.UUID
		if field.Kind == models.FormCustom {
			if field.CustomFieldID == nil {
				return lookups.Invalid("fields", "Pick the field each question fills.")
			}
			definition, ok := custom[*field.CustomFieldID]
			if !ok {
				return lookups.Invalid("fields", "One of the questions uses a field that is no longer in use.")
			}
			if definition.Entity == models.EntityDeal && !input.CreatesDeal {
				return lookups.Invalid("fields", "\""+label+"\" fills a deal field, so the form has to create a deal.")
			}
			key, customID = definition.ID.String(), &definition.ID
		}
		if seen[key] {
			return lookups.Invalid("fields", "\""+label+"\" is on the form twice.")
		}
		seen[key] = true
		required := field.Required || field.Kind == models.FormName || field.Kind == models.FormEmail
		var placeholder *string
		if field.Placeholder != nil && strings.TrimSpace(*field.Placeholder) != "" {
			trimmed := strings.TrimSpace(*field.Placeholder)
			placeholder = &trimmed
		}
		rows = append(rows, models.FormField{WorkspaceID: tenant.WorkspaceID, FormID: form.ID, Position: int32(position), Kind: field.Kind,
			CustomFieldID: customID, Label: label, Placeholder: placeholder, Required: required, CreatedAt: now, UpdatedAt: now})
	}
	for _, kind := range []models.FormFieldKind{models.FormName, models.FormEmail} {
		if !seen[string(kind)] {
			return lookups.Invalid("fields", "Every form asks for a name and an email, so leads can be reached.")
		}
	}

	if _, err := db.Exec(ctx, "DELETE FROM form_fields WHERE workspace_id = ? AND form_id = ?", tenant.WorkspaceID, form.ID); err != nil {
		return err
	}

	return model.InsertMany(ctx, rows)
}
