package reports

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/ai"
	"app/handlers/assistant"
	"app/handlers/lookups"
	"app/models"
	engine "app/reports"
	"app/tenancy"
)

func Index(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	props, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (inertia.Props, error) {
		saved, err := visible(tenant).With("creator").OrderByDesc("updated_at").OrderByDesc("id").Get(ctx)
		if err != nil {
			return nil, err
		}
		members, err := lookups.Members(ctx, tenant)
		if err != nil {
			return nil, err
		}
		pipelines, err := lookups.Pipelines(ctx, tenant)
		return inertia.Props{"reports": saved, "members": members, "pipelines": pipelines}, err
	})
	if err != nil {
		return web.Fail(err)
	}
	props["ai_ready"] = ai.Ready(r, tenant.WorkspaceID) == nil

	return inertia.Render("reports/Index", props)
}

func Show(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "report")
	if err != nil {
		return web.Fail(err)
	}

	props, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (inertia.Props, error) {
		report, err := find(ctx, tenant, id)
		if err != nil {
			return nil, err
		}
		result, err := engine.Run(ctx, tenant, specOf(report))
		if err != nil {
			return nil, err
		}
		members, err := lookups.Members(ctx, tenant)
		if err != nil {
			return nil, err
		}
		pipelines, err := lookups.Pipelines(ctx, tenant)
		return inertia.Props{
			"report": report, "result": result, "members": members, "pipelines": pipelines,
			"editable": report.CreatorID == tenant.UserID || tenant.Role.CanManageWorkspace(),
		}, err
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("reports/Show", props)
}

type SpecRequest struct {
	Spec engine.Spec `json:"spec"`
}

func (f *SpecRequest) Rules() validation.Rules {
	return validation.For(f)
}

func Preview(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[SpecRequest]()
	if err != nil {
		return web.Fail(err)
	}

	result, err := run(r, tenant, form.Spec)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(result)
}

type Question struct {
	Question string `json:"question"`
}

func (f *Question) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Question, rule.Required, rule.Max(1000)))
}

func Plan(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[Question]()
	if err != nil {
		return web.Fail(err)
	}

	spec, err := Ask(r, tenant, form.Question)
	if err != nil {
		return web.Fail(assistant.Explain(err))
	}
	result, err := run(r, tenant, spec)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"spec": result.Spec, "result": result, "name": result.Title})
}

func Ask(ctx context.Context, tenant tenancy.Tenant, question string) (engine.Spec, error) {
	choices, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (string, error) {
		members, err := lookups.Members(ctx, tenant)
		if err != nil {
			return "", err
		}
		pipelines, err := lookups.Pipelines(ctx, tenant)
		if err != nil {
			return "", err
		}
		var lines []string
		for _, member := range members {
			lines = append(lines, "member "+member.Label+": "+member.ID.String())
		}
		for _, pipeline := range pipelines {
			lines = append(lines, "pipeline "+pipeline.Name+": "+pipeline.ID.String())
		}
		return strings.Join(lines, "\n"), nil
	})
	if err != nil {
		return engine.Spec{}, err
	}

	return ai.Structured[engine.Spec](ctx, ai.Call{
		WorkspaceID: tenant.WorkspaceID,
		UserID:      &tenant.UserID,
		Feature:     "report",
		Tier:        ai.TierQuick,
		System: `Turn a question about a CRM into a report spec. Pick the object, what to measure, how to group, which date and period, and a chart:
number for a single figure, column for months or weeks, bar for categories, table for long lists. Leave owner_id and pipeline_id empty unless the question names one; then use its id from this list:
` + choices,
		Prompt: question,
	})
}

type ReportForm struct {
	Name   string      `json:"name"`
	Spec   engine.Spec `json:"spec"`
	Shared bool        `json:"shared"`
	Pinned bool        `json:"pinned"`
}

func (f *ReportForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Name, rule.Required, rule.Max(128)))
}

func Store(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[ReportForm]()
	if err != nil {
		return web.Fail(err)
	}
	spec, err := engine.Normalize(form.Spec)
	if err != nil {
		return web.Fail(lookups.Invalid("spec", err.Error()))
	}

	report, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.Report, error) {
		report := models.Report{
			WorkspaceID: tenant.WorkspaceID, Name: strings.TrimSpace(form.Name), Spec: db.JSON[models.ReportSpec]{V: flatten(spec)},
			CreatorID: tenant.UserID, Shared: form.Shared, Pinned: form.Pinned,
		}
		return report, model.Create(ctx, &report)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Report saved.")

	return web.Redirect(tenant.Path("/reports/" + report.ID.String()))
}

func Update(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "report")
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[ReportForm]()
	if err != nil {
		return web.Fail(err)
	}
	spec, err := engine.Normalize(form.Spec)
	if err != nil {
		return web.Fail(lookups.Invalid("spec", err.Error()))
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		report, err := editable(ctx, tenant, id)
		if err != nil {
			return err
		}
		return model.Update(ctx, &report, db.Values{
			"name": strings.TrimSpace(form.Name), "spec": db.JSON[models.ReportSpec]{V: flatten(spec)}, "shared": form.Shared, "pinned": form.Pinned,
		})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Report saved.")

	return web.Back()
}

func Destroy(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "report")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		report, err := editable(ctx, tenant, id)
		if err != nil {
			return err
		}
		return model.Update(ctx, &report, db.Values{"deleted_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Report deleted.")

	return web.Redirect(tenant.Path("/reports"))
}

type Pinned struct {
	ID     uuid.UUID     `json:"id"`
	Name   string        `json:"name"`
	Result engine.Result `json:"result"`
}

func PinnedFor(ctx context.Context, tenant tenancy.Tenant) ([]Pinned, error) {
	saved, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]models.Report, error) {
		return model.Query[models.Report]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("creator_id", tenant.UserID).
			WhereEq("pinned", true).Scope(models.LiveReports).OrderBy("created_at").OrderBy("id").Limit(8).Get(ctx)
	})
	if err != nil {
		return nil, err
	}

	pinned := make([]Pinned, 0, len(saved))
	for _, report := range saved {
		result, err := engine.Run(ctx, tenant, specOf(report))
		if err != nil {
			continue
		}
		pinned = append(pinned, Pinned{ID: report.ID, Name: report.Name, Result: result})
	}

	return pinned, nil
}

func run(ctx context.Context, tenant tenancy.Tenant, spec engine.Spec) (engine.Result, error) {
	if _, err := engine.Normalize(spec); err != nil {
		return engine.Result{}, lookups.Invalid("spec", err.Error())
	}

	return engine.Run(ctx, tenant, spec)
}

func visible(tenant tenancy.Tenant) *model.Builder[models.Report] {
	return model.Query[models.Report]().WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.LiveReports).
		WhereRaw("(creator_id = ? OR shared)", tenant.UserID)
}

func find(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Report, error) {
	report, err := visible(tenant).With("creator").WhereEq("id", id).First(ctx)
	if db.IsNotFound(err) {
		return report, &web.Error{Status: http.StatusNotFound}
	}

	return report, err
}

func editable(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Report, error) {
	report, err := find(ctx, tenant, id)
	if err == nil && report.CreatorID != tenant.UserID && !tenant.Role.CanManageWorkspace() {
		return report, &web.Error{Status: http.StatusForbidden}
	}

	return report, err
}

func specOf(report models.Report) engine.Spec {
	var spec engine.Spec
	encoded, _ := json.Marshal(report.Spec.V)
	_ = json.Unmarshal(encoded, &spec)

	return spec
}

func flatten(spec engine.Spec) models.ReportSpec {
	var flat models.ReportSpec
	encoded, _ := json.Marshal(spec)
	_ = json.Unmarshal(encoded, &flat)

	return flat
}
