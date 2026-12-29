package pipelines

import (
	"context"
	"fmt"
	"net/http"
	"slices"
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
	"app/ai"
	"app/handlers/lookups"
	"app/models"
	"app/tenancy"
)

type PipelineForm struct {
	Name string `json:"name"`
}

func (f *PipelineForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(128)),
	)
}

type StageForm struct {
	Name        string `json:"name"`
	Probability int16  `json:"probability"`
	RotDays     *int16 `json:"rot_days"`
}

func (f *StageForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(64)),
		rule.Field(&f.Probability, rule.Required, rule.Min(0), rule.Max(100)),
		rule.Field(&f.RotDays, rule.Min(1), rule.Max(365)).Label("days before a deal goes stale"),
	)
}

type StageOrder struct {
	StageIDs []uuid.UUID `json:"stage_ids"`
}

func (f *StageOrder) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.StageIDs,
			rule.Present.Message("The :attribute field is required."),
			rule.Min(1),
			rule.Max(64),
			rule.Func(func(ctx context.Context, field validation.Field) error {
				if hasDuplicates(f.StageIDs) {
					return field.Fail("The :attribute field has a duplicate value.")
				}

				return nil
			}),
		),
	)
}

type stageRow struct {
	models.PipelineStage
	OpenDeals int `json:"open_deals"`
}

type pipelineRow struct {
	ID     uuid.UUID  `json:"id"`
	Name   string     `json:"name"`
	Stages []stageRow `json:"stages"`
}

func Index(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	var reasons []models.CloseReason
	pipelines, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]pipelineRow, error) {
		var err error
		if reasons, err = lookups.CloseReasons(ctx, tenant); err != nil {
			return nil, err
		}
		choices, err := lookups.Pipelines(ctx, tenant)
		if err != nil {
			return nil, err
		}

		rows := make([]pipelineRow, 0, len(choices))
		for _, pipeline := range choices {
			stages := make([]stageRow, 0, len(pipeline.Stages))

			for _, stage := range pipeline.Stages {
				openDeals, err := model.Query[models.Deal]().
					WhereEq("workspace_id", tenant.WorkspaceID).
					WhereEq("pipeline_stage_id", stage.ID).
					Scope(models.OpenDeals).
					Count(ctx)
				if err != nil {
					return nil, err
				}

				stages = append(stages, stageRow{PipelineStage: stage, OpenDeals: openDeals})
			}

			rows = append(rows, pipelineRow{ID: pipeline.ID, Name: pipeline.Name, Stages: stages})
		}

		return rows, nil
	})
	if err != nil {
		return web.Fail(err)
	}

	if r.Header.Get("X-Inertia") == "" && strings.Contains(r.Header.Get("Accept"), "application/json") {
		return web.JSON(map[string]any{"pipelines": pipelines})
	}

	return inertia.Render("settings/Pipelines", inertia.Props{"pipelines": pipelines, "close_reasons": reasons, "ai_ready": ai.Ready(r, tenant.WorkspaceID) == nil})
}

type ReasonForm struct {
	Outcome models.DealStatus `json:"outcome"`
	Label   string            `json:"label"`
}

func (f *ReasonForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Outcome, rule.Required, rule.In(models.DealWon, models.DealLost)),
		rule.Field(&f.Label, rule.Required, rule.Max(128)),
	)
}

func StoreReason(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[ReasonForm]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		label := strings.TrimSpace(form.Label)
		taken, err := model.Query[models.CloseReason]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("outcome", form.Outcome).
			WhereRaw("lower(label) = lower(?)", label).Exists(ctx)
		if err != nil {
			return err
		}
		if taken {
			return lookups.Invalid("label", "That reason is already on the list.")
		}
		last, err := db.SelectOne[int32](ctx, "SELECT coalesce(max(position) + 1, 0) FROM close_reasons WHERE workspace_id = ? AND outcome = ?", tenant.WorkspaceID, form.Outcome)
		if err != nil {
			return err
		}
		reason := models.CloseReason{WorkspaceID: tenant.WorkspaceID, Outcome: form.Outcome, Label: label, Position: last}
		return model.Create(ctx, &reason)
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.Back()
}

func StoreUsualReasons(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		any, err := model.Query[models.CloseReason]().WhereEq("workspace_id", tenant.WorkspaceID).Exists(ctx)
		if err != nil || any {
			return err
		}
		return actions.SeedCloseReasons(ctx, tenant.WorkspaceID)
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.Back()
}

func DestroyReason(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "reason")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		deleted, err := db.Exec(ctx, "DELETE FROM close_reasons WHERE workspace_id = ? AND id = ?", tenant.WorkspaceID, id)
		if err != nil {
			return err
		}
		if rows, _ := deleted.RowsAffected(); rows == 0 {
			return &web.Error{Status: http.StatusNotFound}
		}
		return nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.Back()
}

func Store(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[PipelineForm]()
	if err != nil {
		return web.Fail(err)
	}

	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		count, err := model.Query[models.Pipeline]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			Count(ctx)
		if err != nil {
			return err
		}
		workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
		if err != nil {
			return err
		}
		if spec := workspace.PlanSpec(); spec.MaxPipelines > 0 && count >= spec.MaxPipelines {
			return lookups.Invalid("name", fmt.Sprintf("Your %s plan allows up to %d pipeline(s). Upgrade in Settings, Billing to add more.", spec.Name, spec.MaxPipelines))
		}

		pipeline, err := actions.SeedDefaultPipeline(ctx, tenant.WorkspaceID)
		if err != nil {
			return err
		}

		return model.Update(ctx, &pipeline, db.Values{"name": form.Name, "position": int32(count)})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", form.Name+" pipeline added with the default stages.")

	return web.Back()
}

func Update(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	pipelineID, err := pathID(r, "pipeline")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[PipelineForm]()
	if err != nil {
		return web.Fail(err)
	}

	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		pipeline, err := findPipeline(ctx, tenant, pipelineID)
		if err != nil {
			return err
		}

		return model.Update(ctx, &pipeline, db.Values{"name": form.Name})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Pipeline renamed.")

	return web.Back()
}

func Destroy(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	pipelineID, err := pathID(r, "pipeline")
	if err != nil {
		return web.Fail(err)
	}

	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		pipeline, err := findPipeline(ctx, tenant, pipelineID)
		if err != nil {
			return err
		}

		active, err := model.Query[models.Pipeline]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			Scope(models.ActivePipelines).
			Count(ctx)
		if err != nil {
			return err
		}

		if active == 1 {
			return lookups.Invalid("pipeline", "A workspace needs at least one pipeline.")
		}

		open, err := model.Query[models.Deal]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("pipeline_id", pipeline.ID).
			Scope(models.OpenDeals).
			Count(ctx)
		if err != nil {
			return err
		}

		if open > 0 {
			return lookups.Invalid("pipeline", fmt.Sprintf("Move or close the %d open deals in this pipeline first.", open))
		}

		return model.Update(ctx, &pipeline, db.Values{"archived_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Pipeline archived.")

	return web.Back()
}

func StoreStage(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	pipelineID, err := pathID(r, "pipeline")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[StageForm]()
	if err != nil {
		return web.Fail(err)
	}

	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		pipeline, err := findPipeline(ctx, tenant, pipelineID)
		if err != nil {
			return err
		}

		position, err := model.Query[models.PipelineStage]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("pipeline_id", pipeline.ID).
			Count(ctx)
		if err != nil {
			return err
		}

		stage := models.PipelineStage{
			WorkspaceID: tenant.WorkspaceID,
			PipelineID:  pipeline.ID,
			Name:        form.Name,
			Position:    int32(position),
			Probability: form.Probability,
			RotDays:     form.RotDays,
		}

		return model.Create(ctx, &stage)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", form.Name+" stage added.")

	return web.Back()
}

func UpdateStage(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	stageID, err := pathID(r, "stage")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[StageForm]()
	if err != nil {
		return web.Fail(err)
	}

	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		stage, err := findStage(ctx, tenant, stageID)
		if err != nil {
			return err
		}

		return model.Update(ctx, &stage, db.Values{
			"name":        form.Name,
			"probability": form.Probability,
			"rot_days":    form.RotDays,
		})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Stage saved.")

	return web.Back()
}

func DestroyStage(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	stageID, err := pathID(r, "stage")
	if err != nil {
		return web.Fail(err)
	}

	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		stage, err := findStage(ctx, tenant, stageID)
		if err != nil {
			return err
		}

		siblings, err := model.Query[models.PipelineStage]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("pipeline_id", stage.PipelineID).
			Scope(models.ActiveStages).
			Count(ctx)
		if err != nil {
			return err
		}

		if siblings == 1 {
			return lookups.Invalid("stage", "A pipeline needs at least one stage.")
		}

		deals, err := model.Query[models.Deal]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("pipeline_stage_id", stage.ID).
			Scope(models.OpenDeals).
			Count(ctx)
		if err != nil {
			return err
		}

		if deals > 0 {
			return lookups.Invalid("stage", fmt.Sprintf("Move the %d open deals out of %s first.", deals, stage.Name))
		}

		return model.Update(ctx, &stage, db.Values{"archived_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Stage removed.")

	return web.Back()
}

func ReorderStages(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	pipelineID, err := pathID(r, "pipeline")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[StageOrder]()
	if err != nil {
		return web.Fail(err)
	}

	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		pipeline, err := findPipeline(ctx, tenant, pipelineID)
		if err != nil {
			return err
		}

		stages, err := model.Query[models.PipelineStage]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("pipeline_id", pipeline.ID).
			Scope(models.ActiveStages).
			Get(ctx)
		if err != nil {
			return err
		}

		existing := make([]uuid.UUID, 0, len(stages))
		for _, stage := range stages {
			existing = append(existing, stage.ID)
		}

		if !sameIDs(form.StageIDs, existing) {
			return lookups.Invalid("stage_ids", "The stage list is out of date. Reload and try again.")
		}

		for _, stage := range stages {
			position := max(slices.Index(form.StageIDs, stage.ID), 0)

			if err := model.Update(ctx, &stage, db.Values{"position": int32(position)}); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.Back()
}

func pathID(r *web.Request, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil {
		return uuid.UUID{}, &web.Error{Status: http.StatusNotFound}
	}

	return id, nil
}

func findPipeline(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Pipeline, error) {
	return model.Query[models.Pipeline]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		Scope(models.ActivePipelines).
		First(ctx)
}

func findStage(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.PipelineStage, error) {
	return model.Query[models.PipelineStage]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		Scope(models.ActiveStages).
		First(ctx)
}

func sameIDs(submitted, existing []uuid.UUID) bool {
	submitted = slices.SortedFunc(slices.Values(submitted), compareIDs)
	existing = slices.SortedFunc(slices.Values(existing), compareIDs)

	return slices.Equal(submitted, existing)
}

func hasDuplicates(ids []uuid.UUID) bool {
	sorted := slices.SortedFunc(slices.Values(ids), compareIDs)

	return len(slices.Compact(sorted)) < len(ids)
}

func compareIDs(a, b uuid.UUID) int {
	return slices.Compare(a[:], b[:])
}
