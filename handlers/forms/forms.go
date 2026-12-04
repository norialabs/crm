package forms

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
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
	"app/handlers/lookups"
	"app/models"
	"app/notifications"
	"app/tenancy"
)

type FormView struct {
	models.Form
	Submissions int `json:"submissions"`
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
			views = append(views, FormView{Form: form, Submissions: count})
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
			"forms": views, "members": members, "pipelines": pipelines, "teams": teams,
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
	AskPhone        bool              `json:"ask_phone"`
	AskCompany      bool              `json:"ask_company"`
	AskMessage      bool              `json:"ask_message"`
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
		return model.Update(ctx, &created, values)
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
		return model.Update(ctx, &found, values)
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
	Title       string       `json:"title"`
	Intro       *string      `json:"intro"`
	AskPhone    bool         `json:"ask_phone"`
	AskCompany  bool         `json:"ask_company"`
	AskMessage  bool         `json:"ask_message"`
	ConsentText *string      `json:"consent_text"`
	Workspace   string       `json:"workspace"`
	Token       string       `json:"token"`
	Brand       models.Brand `json:"brand"`
}

func Show(r *web.Request) *web.Response {
	form, workspace, err := byToken(r, r.PathValue("token"))
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("forms/Public", inertia.Props{
		"form": PublicForm{Title: form.Title, Intro: form.Intro, AskPhone: form.AskPhone, AskCompany: form.AskCompany, AskMessage: form.AskMessage,
			ConsentText: form.ConsentText, Workspace: workspace.Name, Token: form.Token, Brand: workspace.Brand()},
		"embedded": r.URL.Query().Get("embed") == "1",
	})
}

type Submission struct {
	Name      string `json:"name"`
	Email     string `json:"email"`
	Phone     string `json:"phone"`
	Company   string `json:"company"`
	Message   string `json:"message"`
	Consented bool   `json:"consented"`
	PageURL   string `json:"page_url"`
	Website   string `json:"website"`
}

func (f *Submission) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(256)),
		rule.Field(&f.Email, rule.Required, rule.Email, rule.Max(256)),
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

	lead := actions.Lead{Name: submitted.Name, Email: submitted.Email, Company: submitted.Company, PageURL: submitted.PageURL,
		Consented: submitted.Consented && form.ConsentText != nil}
	if form.AskPhone {
		lead.Phone = submitted.Phone
	}
	if form.AskMessage {
		lead.Message = submitted.Message
	}
	if !form.AskCompany {
		lead.Company = ""
	}

	ctx := tenancy.Without(r)
	intake, err := tenancy.RunValue(ctx, workspace.ID, func(ctx context.Context) (actions.Intake, error) {
		return actions.TakeLead(ctx, form, lead)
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
		if _, err := queue.Dispatch(ctx, ai.QualifyJob{WorkspaceID: workspace.ID, ContactID: intake.Contact.ID, AssigneeID: intake.AssigneeID, Lead: description}); err != nil {
			return web.Fail(err)
		}
	}

	return respond(r, thanks)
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
		"ask_phone": form.AskPhone, "ask_company": form.AskCompany, "ask_message": form.AskMessage, "consent_text": form.ConsentText,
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
