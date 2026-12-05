package forecast

import (
	"context"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/numeric"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/handlers/lookups"
	"app/models"
	"app/money"
	"app/tenancy"
)

type Query struct {
	Month *string `json:"month"`
	Span  *string `json:"span"`
}

func (f *Query) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Month, lookups.Matches(`\A\d{4}-\d{2}\z`)),
		rule.Field(&f.Span, rule.In("month", "quarter")),
	)
}

type Row struct {
	UserID         uuid.UUID `json:"user_id"`
	Name           string    `json:"name"`
	QuotaMinor     int64     `json:"quota_minor"`
	WonMinor       int64     `json:"won_minor"`
	CommitMinor    int64     `json:"commit_minor"`
	BestCaseMinor  int64     `json:"best_case_minor"`
	PipelineMinor  int64     `json:"pipeline_minor"`
	WeightedMinor  int64     `json:"weighted_minor"`
	PredictedMinor int64     `json:"predicted_minor"`
	MonthQuota     int64     `json:"month_quota_minor"`
}

type Line struct {
	ID              uuid.UUID               `json:"id"`
	Title           string                  `json:"title"`
	OwnerID         uuid.UUID               `json:"owner_id"`
	ValueMinor      int64                   `json:"value_minor"`
	Currency        string                  `json:"currency"`
	ExpectedCloseOn *date.Date              `json:"expected_close_on"`
	Stage           string                  `json:"stage"`
	Probability     int16                   `json:"probability"`
	Category        models.ForecastCategory `json:"category"`
	Chosen          bool                    `json:"chosen"`
	Predicted       int16                   `json:"predicted"`
	PredictedWhy    string                  `json:"predicted_why"`
}

type Period struct {
	Start date.Date `json:"start"`
	End   date.Date `json:"end"`
	Month string    `json:"month"`
	Span  string    `json:"span"`
	Label string    `json:"label"`
}

func Show(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	query := Query{}
	if err := r.QueryInto(&query); err != nil {
		return web.Fail(err)
	}
	period := periodOf(r, tenant, query)

	props, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (inertia.Props, error) {
		rows, lines, err := Build(ctx, tenant, period)
		if err != nil {
			return nil, err
		}

		return inertia.Props{
			"period":     period,
			"rows":       rows,
			"deals":      lines,
			"categories": models.ForecastCategories,
			"can_manage": tenant.Role.CanManageWorkspace(),
		}, nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("forecast/Show", props)
}

func Build(ctx context.Context, tenant tenancy.Tenant, period Period) ([]Row, []Line, error) {
	members, err := lookups.Members(ctx, tenant)
	if err != nil {
		return nil, nil, err
	}

	rows := make([]Row, 0, len(members))
	index := map[uuid.UUID]int{}
	for position, member := range members {
		rows = append(rows, Row{UserID: member.ID, Name: member.Label})
		index[member.ID] = position
	}

	quotas, err := model.Query[models.Quota]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereBetween("period_on", period.Start, period.End).
		Get(ctx)
	if err != nil {
		return nil, nil, err
	}
	month, _ := date.Parse(period.Month + "-01")
	for _, quota := range quotas {
		if position, ok := index[quota.UserID]; ok {
			rows[position].QuotaMinor += quota.AmountMinor
			if quota.PeriodOn == month {
				rows[position].MonthQuota = quota.AmountMinor
			}
		}
	}

	zone := location(tenant.Timezone)
	from := time.Date(period.Start.Year, period.Start.Month, period.Start.Day, 0, 0, 0, 0, zone)
	until := time.Date(period.End.Year, period.End.Month, period.End.Day, 0, 0, 0, 0, zone).AddDate(0, 0, 1)

	type won struct {
		OwnerID uuid.UUID `json:"owner_id"`
		Total   int64     `json:"total"`
	}
	wins, err := db.Select[won](ctx, `SELECT owner_id, coalesce(sum(base_value_minor), 0)::bigint AS total FROM deals
        WHERE workspace_id = ? AND deleted_at IS NULL AND status = 'won' AND closed_at >= ? AND closed_at < ?
        GROUP BY owner_id`, tenant.WorkspaceID, from, until)
	if err != nil {
		return nil, nil, err
	}
	for _, win := range wins {
		if position, ok := index[win.OwnerID]; ok {
			rows[position].WonMinor = win.Total
		}
	}

	deals, err := model.Query[models.Deal]().
		With("pipeline_stage").
		WhereEq("workspace_id", tenant.WorkspaceID).
		Scope(models.OpenDeals).
		WhereBetween("expected_close_on", period.Start, period.End).
		OrderBy("expected_close_on").
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return nil, nil, err
	}

	records, err := actions.StageRecords(ctx, tenant.WorkspaceID)
	if err != nil {
		return nil, nil, err
	}
	today := date.Today(ctx)

	lines := make([]Line, 0, len(deals))
	for _, deal := range deals {
		probability := int16(0)
		stage := ""
		if deal.PipelineStage != nil {
			probability, stage = deal.PipelineStage.Probability, deal.PipelineStage.Name
		}
		category := models.CategoryFor(deal, probability)
		var predicted int16
		var why string
		if deal.PipelineStage != nil {
			predicted, why = actions.Predict(deal, *deal.PipelineStage, records[deal.PipelineStageID], today)
		}
		lines = append(lines, Line{
			Predicted: predicted, PredictedWhy: why,
			ID: deal.ID, Title: deal.Title, OwnerID: deal.OwnerID, ValueMinor: deal.ValueMinor, Currency: deal.Currency,
			ExpectedCloseOn: deal.ExpectedCloseOn, Stage: stage, Probability: probability,
			Category: category, Chosen: deal.ForecastCategory != nil,
		})

		position, ok := index[deal.OwnerID]
		if !ok || category == models.ForecastOmitted {
			continue
		}
		switch category {
		case models.ForecastCommit:
			rows[position].CommitMinor += deal.BaseValueMinor
		case models.ForecastBestCase:
			rows[position].BestCaseMinor += deal.BaseValueMinor
		default:
			rows[position].PipelineMinor += deal.BaseValueMinor
		}
		rows[position].WeightedMinor += models.Share(deal.BaseValueMinor, int32(probability)*100)
		rows[position].PredictedMinor += models.Share(deal.BaseValueMinor, int32(predicted)*100)
	}

	return rows, lines, nil
}

type CategoryChange struct {
	Category *models.ForecastCategory `json:"category"`
}

func (f *CategoryChange) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Category, rule.In(models.ForecastCategories...)))
}

func UpdateCategory(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "deal")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[CategoryChange]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		deal, err := model.Query[models.Deal]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("id", id).
			Scope(models.LiveDeals).
			First(ctx)
		if err != nil {
			return err
		}

		return model.Update(ctx, &deal, db.Values{"forecast_category": form.Category})
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.Back()
}

type QuotaForm struct {
	UserID uuid.UUID       `json:"user_id"`
	Month  string          `json:"month"`
	Amount numeric.Decimal `json:"amount"`
}

func (f *QuotaForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.UserID, rule.Required),
		rule.Field(&f.Month, rule.Required, lookups.Matches(`\A\d{4}-\d{2}\z`)),
		rule.Field(&f.Amount, rule.Min(0)),
	)
}

func UpdateQuota(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[QuotaForm]()
	if err != nil {
		return web.Fail(err)
	}

	month, err := date.Parse(form.Month + "-01")
	if err != nil {
		return web.Fail(lookups.Invalid("month", "Pick a month."))
	}
	amount, ok := money.FromDecimal(form.Amount, tenant.Currency)
	if !ok {
		return web.Fail(lookups.Invalid("amount", "Enter a valid amount."))
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		if err := lookups.EnsureMember(ctx, tenant, &form.UserID, "user_id"); err != nil {
			return err
		}

		_, err := db.Exec(ctx, `INSERT INTO quotas (id, workspace_id, user_id, period_on, amount_minor, currency, created_at, updated_at)
            VALUES (uuidv7(), ?, ?, ?, ?, ?, ?, ?)
            ON CONFLICT (workspace_id, user_id, period_on) DO UPDATE SET amount_minor = EXCLUDED.amount_minor, updated_at = EXCLUDED.updated_at`,
			tenant.WorkspaceID, form.UserID, month, amount.Minor, amount.Currency, date.Now(ctx), date.Now(ctx))

		return err
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Quota saved.")

	return web.Back()
}

func periodOf(ctx context.Context, tenant tenancy.Tenant, query Query) Period {
	today := date.TodayIn(ctx, location(tenant.Timezone))
	month := time.Date(today.Year, today.Month, 1, 0, 0, 0, 0, time.UTC)
	if query.Month != nil {
		if parsed, err := time.Parse("2006-01", *query.Month); err == nil {
			month = parsed
		}
	}

	span := "month"
	if query.Span != nil {
		span = *query.Span
	}

	start, end := month, month.AddDate(0, 1, -1)
	label := month.Format("January 2006")
	if span == "quarter" {
		first := time.Month((int(month.Month())-1)/3*3 + 1)
		start = time.Date(month.Year(), first, 1, 0, 0, 0, 0, time.UTC)
		end = start.AddDate(0, 3, -1)
		label = "Q" + string(rune('0'+(int(first)-1)/3+1)) + " " + start.Format("2006")
	}

	return Period{Start: date.Of(start), End: date.Of(end), Month: month.Format("2006-01"), Span: span, Label: label}
}

func location(name string) *time.Location {
	zone, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}

	return zone
}

func PeriodFor(ctx context.Context, tenant tenancy.Tenant, month, span string) Period {
	query := Query{Span: &span}
	if month != "" {
		query.Month = &month
	}

	return periodOf(ctx, tenant, query)
}
